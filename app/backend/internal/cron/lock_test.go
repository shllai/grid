package cron

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"grid/internal/filelock"
)

// TestLockContention: a held lock makes the second acquisition fail with the
// ErrTickHeld sentinel — the contention no-op (R14).
func TestLockContention(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".lock")
	release, err := acquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	if _, err := acquireLock(path); !errors.Is(err, ErrTickHeld) {
		t.Errorf("second acquire = %v, want ErrTickHeld", err)
	}

	release()
	release2, err := acquireLock(path)
	if err != nil {
		t.Fatalf("acquire after release = %v", err)
	}
	release2()
}

func TestLockFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".lock")
	release, err := acquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != fileMode {
		t.Errorf("lock mode = %o, want %o", st.Mode().Perm(), fileMode)
	}
}

func TestAcquireProcessOwnerBlocksExternalAndAllowsInProcess(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cron")

	tickHeld, entriesHeld, err := ProbeLocks(dir)
	if err != nil || tickHeld || entriesHeld {
		t.Fatalf("ProbeLocks before = (%v, %v, %v), want (false, false, nil)", tickHeld, entriesHeld, err)
	}

	release, err := AcquireProcessOwner(dir)
	if err != nil {
		t.Fatalf("AcquireProcessOwner: %v", err)
	}
	t.Cleanup(release)

	tickHeld, entriesHeld, err = ProbeLocks(dir)
	if err != nil || !tickHeld || !entriesHeld {
		t.Fatalf("ProbeLocks during = (%v, %v, %v), want (true, true, nil)", tickHeld, entriesHeld, err)
	}

	// External tick lock attempt fails with ErrTickHeld.
	if _, err := acquireLock(LockPath(dir)); !errors.Is(err, ErrTickHeld) {
		t.Fatalf("external acquireLock = %v, want ErrTickHeld", err)
	}

	// External entry dir flock fails with filelock.ErrBusy.
	df, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := filelock.TryExclusive(df); !errors.Is(err, filelock.ErrBusy) {
		_ = df.Close()
		t.Fatalf("external dir TryExclusive = %v, want filelock.ErrBusy", err)
	}
	_ = df.Close()

	// Concurrent in-process entry mutations and Tick succeed without self-contention or deadlock.
	const slug = "ws-alpha"
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			created, err := Add(dir, slug, Entry{
				Name:     "job",
				Schedule: Schedule{Kind: ScheduleEvery, Interval: Duration{time.Hour}},
				Target:   Target{Kind: TargetRole, Role: RoleOperator},
				Payload:  "check status",
			})
			if err != nil {
				t.Errorf("in-process Add %d: %v", idx, err)
				return
			}
			if _, _, err := Update(dir, slug, created.ID, func(e *Entry) { e.Name = "edited" }); err != nil {
				t.Errorf("in-process Update %d: %v", idx, err)
			}
			if _, err := SetMuted(dir, slug, created.ID, true); err != nil {
				t.Errorf("in-process SetMuted %d: %v", idx, err)
			}
			if _, err := SetMuteLease(dir, slug, created.ID, time.Now().Add(time.Minute).Unix()); err != nil {
				t.Errorf("in-process SetMuteLease %d: %v", idx, err)
			}
			if _, err := SetPinned(dir, slug, created.ID, true); err != nil {
				t.Errorf("in-process SetPinned %d: %v", idx, err)
			}
		}(i)
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := Tick(context.Background(), Deps{
				Dir:         dir,
				ListServers: func(context.Context) ([]string, error) { return []string{}, nil },
			})
			if err != nil {
				t.Errorf("in-process Tick: %v", err)
			} else if res.Held {
				t.Errorf("in-process Tick returned Held=true under ProcessOwner")
			}
		}()
	}
	wg.Wait()

	entries, diags := LoadEntries(filepath.Join(dir, slug+".yaml"))
	if len(diags) != 0 || len(entries) != 6 {
		t.Fatalf("entries = %d, diags = %+v, want 6 entries and 0 diags", len(entries), diags)
	}

	// In-process Edit (both name-only and schedule-changing) must succeed under ProcessOwner.
	targetID := entries[0].ID
	edited, found, err := Edit(dir, slug, targetID, time.Unix(1700000100, 0), func(e *Entry) {
		e.Schedule = Schedule{Kind: ScheduleEvery, Interval: Duration{2 * time.Hour}}
	})
	if err != nil || !found || edited.Schedule.Interval.Duration != 2*time.Hour {
		t.Fatalf("in-process Edit under ProcessOwner = (%+v, %v, %v)", edited, found, err)
	}
	if lines := ReadLog(filepath.Join(dir, slug+".log")); len(lines) != 1 || lines[0].Outcome != "rescheduled" {
		t.Fatalf("Edit log lines = %+v, want 1 rescheduled line", lines)
	}

	release()
	tickHeld, entriesHeld, err = ProbeLocks(dir)
	if err != nil || tickHeld || entriesHeld {
		t.Fatalf("ProbeLocks after release = (%v, %v, %v), want (false, false, nil)", tickHeld, entriesHeld, err)
	}
}
