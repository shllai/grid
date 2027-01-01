package apphome

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigAndStateDirStandaloneGrid(t *testing.T) {
	home := t.TempDir()
	xdgState := filepath.Join(t.TempDir(), "state")
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", xdgState)

	// Even if legacy run-kit or stable hexokit dirs exist, Grid stays isolated under "grid".
	for _, foreign := range []string{
		filepath.Join(home, ".config", "run-kit"),
		filepath.Join(home, ".config", "hexokit"),
		filepath.Join(xdgState, "run-kit"),
		filepath.Join(xdgState, "hexokit"),
	} {
		if err := os.MkdirAll(foreign, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfg, err := ConfigDir()
	if err != nil {
		t.Fatalf("ConfigDir: %v", err)
	}
	if want := filepath.Join(home, ".config", "grid"); cfg != want {
		t.Errorf("ConfigDir = %q, want %q", cfg, want)
	}

	st, err := StateDir()
	if err != nil {
		t.Fatalf("StateDir: %v", err)
	}
	if want := filepath.Join(xdgState, "grid"); st != want {
		t.Errorf("StateDir = %q, want %q", st, want)
	}

	mux, err := MuxDir()
	if err != nil {
		t.Fatalf("MuxDir: %v", err)
	}
	if want := filepath.Join(xdgState, "grid", "mux"); mux != want {
		t.Errorf("MuxDir = %q, want %q", mux, want)
	}

	uploads, err := UploadsDir()
	if err != nil {
		t.Fatalf("UploadsDir: %v", err)
	}
	if want := filepath.Join(xdgState, "grid", "uploads"); uploads != want {
		t.Errorf("UploadsDir = %q, want %q", uploads, want)
	}

	linAccts, err := LinearAccountsPath()
	if err != nil {
		t.Fatalf("LinearAccountsPath: %v", err)
	}
	if want := filepath.Join(xdgState, "grid", "linear-accounts.json"); linAccts != want {
		t.Errorf("LinearAccountsPath = %q, want %q", linAccts, want)
	}

	lock, err := LockStateHome(context.Background())
	if err != nil {
		t.Fatalf("LockStateHome: %v", err)
	}
	defer lock.Close()
	if want := filepath.Join(xdgState, ".grid.lock"); lock.Name() != want {
		t.Errorf("LockStateHome path = %q, want %q", lock.Name(), want)
	}
}

func TestStateDirFallsBackToHomeLocalState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")

	st, err := StateDir()
	if err != nil {
		t.Fatalf("StateDir: %v", err)
	}
	if want := filepath.Join(home, ".local", "state", "grid"); st != want {
		t.Errorf("StateDir = %q, want %q", st, want)
	}
}
