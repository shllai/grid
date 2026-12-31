package operator

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestHostWakePath(t *testing.T) {
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	p, err := HostWakePath()
	if err != nil {
		t.Fatalf("HostWakePath: %v", err)
	}
	want := filepath.Join(stateHome, "grid", "operator", "host.wake")
	if p != want {
		t.Errorf("HostWakePath = %q, want %q", p, want)
	}
}

func TestWriteReadConsumeHostWake(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator", "host.wake")
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	if got, err := ConsumeHostWake(path); err != nil || got != nil {
		t.Fatalf("absent ConsumeHostWake = (%v, %v), want (nil, nil)", got, err)
	}

	if err := WriteHostWake(path, "work", "note:a", now); err != nil {
		t.Fatalf("WriteHostWake work: %v", err)
	}
	if err := WriteHostWake(path, "", "pr:o/r#9:check_suite", now.Add(5*time.Second)); err != nil {
		t.Fatalf("WriteHostWake host: %v", err)
	}
	// Newer write to same workspace wins without clobbering _rk-host.
	if err := WriteHostWake(path, "work", "  ", now.Add(10*time.Second)); err != nil {
		t.Fatalf("WriteHostWake work overwrite: %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat host.wake: %v", err)
	}
	if mode := fi.Mode().Perm(); mode != fileMode {
		t.Errorf("host.wake mode = %o, want %o", mode, fileMode)
	}

	read, err := ReadHostWake(path)
	if err != nil {
		t.Fatalf("ReadHostWake: %v", err)
	}
	if len(read) != 2 || read["work"].Reason != DefaultWakeReason || read[HostScope].Reason != "pr:o/r#9:check_suite" {
		t.Fatalf("ReadHostWake = %+v", read)
	}

	got, err := ConsumeHostWake(path)
	if err != nil {
		t.Fatalf("ConsumeHostWake: %v", err)
	}
	if len(got) != 2 || got["work"].Reason != DefaultWakeReason || got[HostScope].Reason != "pr:o/r#9:check_suite" {
		t.Fatalf("ConsumeHostWake = %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("host.wake should be deleted after ConsumeHostWake, stat err = %v", err)
	}
	if second, err := ConsumeHostWake(path); err != nil || second != nil {
		t.Fatalf("second ConsumeHostWake = (%v, %v), want (nil, nil)", second, err)
	}
}

func TestWriteHostWakeRejectsBadInputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.wake")
	now := time.Now()
	if err := WriteHostWake(path, "../bad", "manual", now); err == nil {
		t.Error("expected error for invalid workspace")
	}
	if err := WriteHostWake(path, "work", "bad\nline", now); err == nil {
		t.Error("expected error for control chars in reason")
	}
	long := ""
	for i := 0; i < MaxWakeReasonRunes+1; i++ {
		long += "a"
	}
	if err := WriteHostWake(path, "work", long, now); err == nil {
		t.Error("expected error for overlong reason")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("invalid writes must not create host.wake")
	}
}

func TestConsumeHostWakeRecoversCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.wake")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ConsumeHostWake(path)
	if err != nil {
		t.Fatalf("ConsumeHostWake corrupt: %v", err)
	}
	if len(got) != 1 || got[HostScope].Reason != DefaultWakeReason {
		t.Fatalf("ConsumeHostWake corrupt = %+v, want single HostScope manual", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("corrupt host.wake should be removed, err = %v", err)
	}
}

func TestHostWakeConcurrentWritersRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.wake")
	now := time.Now()
	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ws := fmt.Sprintf("ws-%d", idx)
			if err := WriteHostWake(path, ws, "manual", now); err != nil {
				t.Errorf("WriteHostWake(%s): %v", ws, err)
			}
		}(i)
	}
	wg.Wait()

	got, err := ConsumeHostWake(path)
	if err != nil {
		t.Fatalf("ConsumeHostWake: %v", err)
	}
	if len(got) != workers {
		t.Fatalf("got %d triggers after concurrent writes, want %d: %+v", len(got), workers, got)
	}
}

func TestHostWakePlanScopedTriggersCoexistWithWorkspaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.wake")
	now := time.Now()
	planA := PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}

	if err := WriteHostWake(path, "aws-01", "manual", now); err != nil {
		t.Fatal(err)
	}
	if err := WriteHostWake(path, PlanWakeScope(planA), "plan-answer:SHL-1", now); err != nil {
		t.Fatal(err)
	}
	if err := WriteHostWake(path, PlanWakeScope(planB), "plan-tick:org-b:bbbb2222bbbb", now); err != nil {
		t.Fatal(err)
	}
	got, err := ConsumeHostWake(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d triggers, want 3: %+v", len(got), got)
	}
	if got["aws-01"].Reason != "manual" || got[PlanWakeScope(planA)].Reason != "plan-answer:SHL-1" || got[PlanWakeScope(planB)].Reason != "plan-tick:org-b:bbbb2222bbbb" {
		t.Fatalf("unexpected triggers: %+v", got)
	}
}
