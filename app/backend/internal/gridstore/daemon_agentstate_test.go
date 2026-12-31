package gridstore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAgentStateSidecarReadWriteUpdateAndCorruptTolerance(t *testing.T) {
	base := t.TempDir()

	// Missing returns (nil, nil)
	got, err := ReadAgentState(base, 42)
	if err != nil || got != nil {
		t.Fatalf("missing sidecar = (%+v, %v), want (nil, nil)", got, err)
	}

	// Update preserves fields across fires
	if err := UpdateAgentState(base, 42, func(sc *AgentStateSidecar) {
		sc.Incarnation = 9
		sc.AgentSession = "claude:abc"
		sc.State = "active"
		sc.StateAt = 100
	}); err != nil {
		t.Fatalf("UpdateAgentState 1: %v", err)
	}
	if err := UpdateAgentState(base, 42, func(sc *AgentStateSidecar) {
		sc.State = "waiting"
		sc.StateAt = 105
	}); err != nil {
		t.Fatalf("UpdateAgentState 2: %v", err)
	}

	// Verify flat path <base>/42.json
	path, err := AgentStatePath(base, 42)
	if err != nil {
		t.Fatalf("AgentStatePath: %v", err)
	}
	if path != filepath.Join(base, "42.json") {
		t.Fatalf("AgentStatePath = %q, want %q", path, filepath.Join(base, "42.json"))
	}

	got, err = ReadAgentState(base, 42)
	if err != nil || got == nil {
		t.Fatalf("ReadAgentState: (%+v, %v)", got, err)
	}
	if got.TerminalID != 42 || got.Incarnation != 9 || got.AgentSession != "claude:abc" || got.State != "waiting" || got.StateAt != 105 {
		t.Fatalf("unexpected sidecar: %+v", got)
	}

	// Public JSON marshaling of AgentStateSidecar must omit terminal_id/incarnation/mux_id.
	pubJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal(AgentStateSidecar): %v", err)
	}
	for _, forbidden := range []string{"mux_id", "terminal_id", "incarnation"} {
		if strings.Contains(string(pubJSON), forbidden) {
			t.Fatalf("public JSON leaked %q: %s", forbidden, string(pubJSON))
		}
	}

	all := ReadAllAgentStates(base)
	if len(all) != 1 || all[42].State != "waiting" {
		t.Fatalf("ReadAllAgentStates = %+v", all)
	}

	// Corrupt JSON degrades silently
	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotCorrupt, err := ReadAgentState(base, 42)
	if err != nil || gotCorrupt != nil {
		t.Fatalf("corrupt sidecar = (%+v, %v), want (nil, nil)", gotCorrupt, err)
	}
	if all2 := ReadAllAgentStates(base); len(all2) != 0 {
		t.Fatalf("corrupt sidecar should be ignored in ReadAllAgentStates, got %+v", all2)
	}

	// Zero terminalID rejected
	if _, err := AgentStatePath(base, 0); err == nil {
		t.Fatal("expected error for zero terminal_id")
	}
}

func TestMuxManagerDialExistingDoesNotSpawn(t *testing.T) {
	muxDir := filepath.Join(t.TempDir(), "mux")
	mgr := NewMuxManager(muxDir, "")

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if mgr.IsSocketPresent() {
		t.Fatal("expected IsSocketPresent false before any socket exists")
	}
	if _, err := mgr.DialExisting(ctx); err == nil {
		t.Fatal("expected DialExisting error when socket absent")
	}
	if _, err := os.Stat(muxDir); !os.IsNotExist(err) {
		t.Fatalf("DialExisting must not create mux dir %s", muxDir)
	}
}

func TestMuxManagerStopEdgeCases(t *testing.T) {
	// Missing gmuxd.pid with stale socket cleans socket and returns nil
	muxDir1 := filepath.Join(t.TempDir(), "mux")
	mgr1 := NewMuxManager(muxDir1, "")
	if err := os.MkdirAll(muxDir1, 0o700); err != nil {
		t.Fatal(err)
	}
	sock1 := filepath.Join(muxDir1, "gmux.sock")
	if err := os.WriteFile(sock1, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr1.Stop(); err != nil {
		t.Fatalf("Stop missing pid: %v", err)
	}
	if _, err := os.Stat(sock1); !os.IsNotExist(err) {
		t.Fatalf("expected stale socket removed, got err=%v", err)
	}

	// SIGTERM-resistant process escalates to SIGKILL and cleans pid/sock
	muxDir2 := filepath.Join(t.TempDir(), "mux")
	mgr2 := NewMuxManager(muxDir2, "")
	if err := os.MkdirAll(muxDir2, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	readyFile := filepath.Join(muxDir2, "trap.ready")
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `trap '' TERM; printf ready > "$1"; sleep 30`, "_", readyFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start stubborn process: %v", err)
	}
	pid := cmd.Process.Pid
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// Wait until /bin/sh has installed its SIGTERM trap so Stop deterministically exercises SIGKILL escalation.
	readyDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(readyDeadline) {
		if _, rerr := os.Stat(readyFile); rerr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, rerr := os.Stat(readyFile); rerr != nil {
		t.Fatalf("stubborn process did not become ready: %v", rerr)
	}

	pidFile2 := filepath.Join(muxDir2, "gmuxd.pid")
	sockFile2 := filepath.Join(muxDir2, "gmux.sock")
	if err := os.WriteFile(pidFile2, []byte(fmt.Sprintf("%d\n", pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockFile2, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := mgr2.Stop(); err != nil {
		t.Fatalf("Stop stubborn process: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("process %d did not exit after Stop SIGKILL escalation", pid)
	}
	if _, err := os.Stat(pidFile2); !os.IsNotExist(err) {
		t.Fatalf("expected pid file removed, got err=%v", err)
	}
	if _, err := os.Stat(sockFile2); !os.IsNotExist(err) {
		t.Fatalf("expected sock file removed, got err=%v", err)
	}
}
