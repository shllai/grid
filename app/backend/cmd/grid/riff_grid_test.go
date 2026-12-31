package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/riff"
	"grid/internal/tmux"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "init")
	return dir
}

func setupCmdGridRiffFixture(t *testing.T) (*httptest.Server, *gridpages.Store, *gridpages.Service) {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	t.Setenv("TMUX", "")
	origTMUX := tmux.OriginalTMUX
	tmux.OriginalTMUX = ""
	t.Cleanup(func() { tmux.OriginalTMUX = origTMUX })

	ts, srv, svc, _, _ := startTestGridAPIServer(t)
	store := svc.Store()

	wtPath := t.TempDir()
	srv.SetRiffGridSpawnFn(func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error) {
		opts.WtCreateFn = func(context.Context, riff.GridOptions) (string, string, error) {
			return wtPath, "feat/cmd-grid", nil
		}
		return riff.SpawnGrid(ctx, opts)
	})

	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	pointConfigAt(t, ts.URL)

	return ts, store, svc
}

func TestChannelGridRiffDefaultsWithoutTMUXAndEmitsCanonicalURL(t *testing.T) {
	_, store, _ := setupCmdGridRiffFixture(t)
	repo := initTestGitRepo(t)

	// 1. Default host Workspace + --cmd + --json without $TMUX.
	var stdout, stderr bytes.Buffer
	root := newRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"riff", "--cmd", "sleep 30", "--repo", repo, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("grid riff failed: %v\nstderr=%s", err, stderr.String())
	}

	var env struct {
		OK     bool            `json:"ok"`
		Result riff.GridResult `json:"result"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || !env.OK {
		t.Fatalf("riff envelope = %q (%v)", stdout.String(), err)
	}
	if err := gridv2.ValidateHostID(env.Result.HostID); err != nil {
		t.Fatalf("invalid host_id: %+v", env.Result)
	}
	if err := gridv2.ValidatePageID(env.Result.PageID); err != nil {
		t.Fatalf("invalid page_id: %+v", env.Result)
	}
	if err := gridv2.ValidateTabID(env.Result.TabID); err != nil {
		t.Fatalf("invalid tab_id: %+v", env.Result)
	}
	wantURL := "https://grid.example.org/" + env.Result.TabID
	if env.Result.URL != wantURL {
		t.Fatalf("result.URL = %q, want %q", env.Result.URL, wantURL)
	}

	// 2. Verify op_id deduplication across repeated CLI calls with fixed op_id.
	origOp := riffNewOpIDFn
	fixedOp := "op_fixed_riff_cli_test"
	riffNewOpIDFn = func() string { return fixedOp }
	t.Cleanup(func() { riffNewOpIDFn = origOp })

	var calls atomic.Int32
	docBefore, err := store.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tabsBefore := len(docBefore.Tabs)

	for i := range 2 {
		stdout.Reset()
		stderr.Reset()
		r := newRootCmd()
		r.SetOut(&stdout)
		r.SetErr(&stderr)
		r.SetArgs([]string{"riff", "--cmd", "sleep 30", "--repo", repo, "--json"})
		if err := r.Execute(); err != nil {
			t.Fatalf("riff attempt %d: %v (%s)", i, err, stderr.String())
		}
		calls.Add(1)
	}
	docAfter, err := store.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(docAfter.Tabs) != tabsBefore+1 {
		t.Fatalf("expected idempotent op_id to add exactly 1 tab (%d -> %d)", tabsBefore, len(docAfter.Tabs))
	}
	if !strings.Contains(stdout.String(), `"tab_id"`) {
		t.Fatalf("expected tab_id in JSON output: %s", stdout.String())
	}
}
