package gmux

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCountActiveSockets(t *testing.T) {
	t.Run("missing dir returns zero", func(t *testing.T) {
		got := CountActiveSockets(filepath.Join(t.TempDir(), "does-not-exist"))
		if got != 0 {
			t.Fatalf("CountActiveSockets(missing) = %d, want 0", got)
		}
	})

	t.Run("counts sockets with live or absent pid and skips stale pid", func(t *testing.T) {
		muxDir := t.TempDir()

		// Live PID (current test process) + socket -> counted
		liveDir := filepath.Join(muxDir, "ws-live")
		if err := os.MkdirAll(liveDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(liveDir, "gmux.sock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(liveDir, "gmuxd.pid"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
			t.Fatal(err)
		}

		// Socket without pid file -> counted
		noPidDir := filepath.Join(muxDir, "ws-nopid")
		if err := os.MkdirAll(noPidDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(noPidDir, "gmux.sock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}

		// Stale PID + socket -> skipped
		staleDir := filepath.Join(muxDir, "ws-stale")
		if err := os.MkdirAll(staleDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staleDir, "gmux.sock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staleDir, "gmuxd.pid"), []byte("99999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Directory without socket -> skipped
		emptyDir := filepath.Join(muxDir, "ws-empty")
		if err := os.MkdirAll(emptyDir, 0o755); err != nil {
			t.Fatal(err)
		}

		got := CountActiveSockets(muxDir)
		if got != 2 {
			t.Fatalf("CountActiveSockets = %d, want 2", got)
		}
	})
}
