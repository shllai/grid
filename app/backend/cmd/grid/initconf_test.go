package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/tmux"
)

// withTempConfigPath points the init-conf scaffold target at a temp dir for
// the test's duration, returning the config path.
func withTempConfigPath(t *testing.T) string {
	t.Helper()
	orig := tmux.DefaultConfigPath
	dest := filepath.Join(t.TempDir(), ".rk", "tmux.conf")
	tmux.DefaultConfigPath = dest
	t.Cleanup(func() { tmux.DefaultConfigPath = orig })
	return dest
}

// TestInitConfScaffoldsConfigAndDropIn pins the scaffold behavior on a fresh
// instance: both files land, the report prints via the cmd writer, a rerun
// without --force refuses, and --force overwrites.
func TestInitConfScaffoldsConfigAndDropIn(t *testing.T) {
	dest := withTempConfigPath(t)
	cmd := newInitConfCmd("init-conf", false)

	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("init-conf run error: %v", err)
	}
	if !strings.Contains(buf.String(), "Wrote "+dest) {
		t.Errorf("report must print via the cmd writer, got: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "Overrides: "+filepath.Join(filepath.Dir(dest), "tmux.d", "user.conf")) {
		t.Errorf("overrides line missing, got: %q", buf.String())
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	if !bytes.Equal(data, tmux.ManagedConfigBytes(tmux.DefaultConfigBytes())) {
		t.Error("written config must be the embedded default with the managed header stamp")
	}
	if fi, err := os.Stat(filepath.Join(filepath.Dir(dest), "tmux.d")); err != nil || !fi.IsDir() {
		t.Errorf("tmux.d/ drop-in dir not created: %v", err)
	}
	userConf := filepath.Join(filepath.Dir(dest), "tmux.d", "user.conf")
	if _, err := os.Stat(userConf); err != nil {
		t.Errorf("user.conf starter not scaffolded: %v", err)
	}

	// Rerun without --force refuses; with --force overwrites.
	if err := cmd.RunE(cmd, nil); err == nil {
		t.Error("rerun without --force must refuse to overwrite")
	}
	if err := cmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Errorf("--force rerun error: %v", err)
	}
}


// TestMuxInitConfRejectsExplicitServerFlag pins the -L guard: an explicitly-set
// inherited --server is a usage error (exit 2) and NOTHING is written.
func TestMuxInitConfRejectsExplicitServerFlag(t *testing.T) {
	dest := withTempConfigPath(t)

	_, _, err := runRootArgs(t, "mux", "-L", "zzz-nope", "init-conf")
	if err == nil {
		t.Fatal("xk mux -L zzz-nope init-conf: expected a usage error, got nil")
	}
	if got := exitCode(err); got != exitUsage {
		t.Errorf("exit code = %d, want %d (usage)", got, exitUsage)
	}
	if !strings.Contains(err.Error(), "--server") {
		t.Errorf("error must name --server, got: %v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Error("the guard must fire before any write — config file must not exist")
	}
}
