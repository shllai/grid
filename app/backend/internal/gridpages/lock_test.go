package gridpages

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAcquireWriterLockLifecycleAndProbe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grid")

	// Non-mutating probe on absent directory/lock.
	status, err := ProbeWriterLock(dir)
	if err != nil {
		t.Fatalf("ProbeWriterLock absent: %v", err)
	}
	if status.Exists || status.Held || status.Owner != nil {
		t.Fatalf("unexpected absent status: %+v", status)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ProbeWriterLock must not create %s (err=%v)", dir, err)
	}

	lock, err := AcquireWriterLock(dir, WriterLockOwner{
		HostID:     "host_y8m4k2qx7n3p",
		ServerMode: "headless",
		Version:    "v0.2.0",
		BindAddr:   "127.0.0.1:6133",
	})
	if err != nil {
		t.Fatalf("AcquireWriterLock: %v", err)
	}

	info, err := os.Stat(lock.Path())
	if err != nil {
		t.Fatalf("stat server.lock: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("server.lock mode = %#o, want 0600", perm)
	}

	// Second acquisition must fail fast with *WriterLockError naming owner metadata.
	_, err2 := AcquireWriterLock(dir, WriterLockOwner{ServerMode: "transition", BindAddr: "127.0.0.1:6134"})
	var wle *WriterLockError
	if !errors.As(err2, &wle) {
		t.Fatalf("expected *WriterLockError, got %v", err2)
	}
	if !errors.Is(err2, ErrWriterLockHeld) {
		t.Fatalf("expected ErrWriterLockHeld unwrap, got %v", err2)
	}
	if wle.Owner == nil || wle.Owner.PID != os.Getpid() || wle.Owner.ServerMode != "headless" || wle.Owner.BindAddr != "127.0.0.1:6133" {
		t.Fatalf("unexpected WriterLockError owner: %+v", wle.Owner)
	}
	if !strings.Contains(wle.Error(), lock.Path()) || !strings.Contains(wle.Error(), "127.0.0.1:6133") {
		t.Fatalf("unexpected WriterLockError message: %q", wle.Error())
	}

	// Probe observes live held lock.
	liveStatus, err := ProbeWriterLock(dir)
	if err != nil {
		t.Fatalf("ProbeWriterLock held: %v", err)
	}
	if !liveStatus.Exists || !liveStatus.Held || liveStatus.Owner == nil || liveStatus.Owner.HostID != "host_y8m4k2qx7n3p" {
		t.Fatalf("unexpected held status: %+v", liveStatus)
	}

	// UpdateOwner updates metadata in place while keeping lock held.
	if err := lock.UpdateOwner(WriterLockOwner{BindAddr: "127.0.0.1:7777"}); err != nil {
		t.Fatalf("UpdateOwner: %v", err)
	}
	updatedStatus, err := ProbeWriterLock(dir)
	if err != nil {
		t.Fatalf("ProbeWriterLock after UpdateOwner: %v", err)
	}
	if updatedStatus.Owner == nil || updatedStatus.Owner.BindAddr != "127.0.0.1:7777" || updatedStatus.Owner.HostID != "host_y8m4k2qx7n3p" {
		t.Fatalf("unexpected updated owner: %+v", updatedStatus.Owner)
	}

	// Release clears owner metadata and unlocks; subsequent acquire succeeds.
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	releasedStatus, err := ProbeWriterLock(dir)
	if err != nil {
		t.Fatalf("ProbeWriterLock after release: %v", err)
	}
	if releasedStatus.Held || releasedStatus.Owner != nil {
		t.Fatalf("expected released unowned lock status, got %+v", releasedStatus)
	}

	reacquired, err := AcquireWriterLock(dir, WriterLockOwner{ServerMode: "transition"})
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	if err := reacquired.Release(); err != nil {
		t.Fatalf("reacquired Release: %v", err)
	}
}

func TestAcquireWriterLockConcurrentRace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grid")
	const workers = 16

	var (
		wg       sync.WaitGroup
		acquired atomic.Int32
		rejected atomic.Int32
		mu       sync.Mutex
		heldLock *WriterLock
	)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			l, err := AcquireWriterLock(dir, WriterLockOwner{
				ServerMode: "headless",
				BindAddr:   "127.0.0.1:6133",
			})
			if err == nil {
				acquired.Add(1)
				mu.Lock()
				heldLock = l
				mu.Unlock()
				return
			}
			var wle *WriterLockError
			if !errors.As(err, &wle) {
				t.Errorf("worker %d unexpected error: %v", idx, err)
				return
			}
			rejected.Add(1)
		}(i)
	}
	close(start)
	wg.Wait()

	if acquired.Load() != 1 {
		t.Fatalf("expected exactly 1 winner, got %d", acquired.Load())
	}
	if rejected.Load() != workers-1 {
		t.Fatalf("expected %d rejections, got %d", workers-1, rejected.Load())
	}
	if heldLock == nil {
		t.Fatal("missing heldLock")
	}
	if err := heldLock.Release(); err != nil {
		t.Fatalf("heldLock.Release: %v", err)
	}
}

func TestProbeWriterLockStaleMetadata(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grid")
	if err := os.MkdirAll(dir, dirMode); err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(dir, WriterLockFileName)
	staleJSON := `{"lock_version":1,"pid":999999,"server_mode":"headless","started_at":"2026-12-30T00:00:00Z"}`
	if err := os.WriteFile(stalePath, []byte(staleJSON), fileMode); err != nil {
		t.Fatal(err)
	}

	status, err := ProbeWriterLock(dir)
	if err != nil {
		t.Fatalf("ProbeWriterLock stale: %v", err)
	}
	if !status.Exists || status.Held || status.Owner == nil || status.Owner.PID != 999999 {
		t.Fatalf("expected unheld stale owner metadata, got %+v", status)
	}

	// Next AcquireWriterLock succeeds and overwrites stale metadata.
	lock, err := AcquireWriterLock(dir, WriterLockOwner{ServerMode: "headless"})
	if err != nil {
		t.Fatalf("AcquireWriterLock over stale file: %v", err)
	}
	defer func() { _ = lock.Release() }()
	if lock.Owner().PID != os.Getpid() {
		t.Fatalf("owner PID = %d, want %d", lock.Owner().PID, os.Getpid())
	}
}
