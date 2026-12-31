package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/gridstore"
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

func setupCmdGridRiffFixture(t *testing.T) (*httptest.Server, *gridstore.Store, string, string) {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	t.Setenv("TMUX", "")
	origTMUX := tmux.OriginalTMUX
	tmux.OriginalTMUX = ""
	t.Cleanup(func() { tmux.OriginalTMUX = origTMUX })

	ts, srv, svc, muxMgr, _ := startTestGridAPIServer(t)
	store := svc.Store()

	_, wsPrimaryDoc, _, err := svc.CreateWorkspace(context.Background(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "hexokit",
		Name:        "HexoKit",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wsPrimary := wsPrimaryDoc.ID
	t.Cleanup(func() { muxMgr.StopForTest() })

	_, wsDottedDoc, _, err := svc.CreateWorkspace(context.Background(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 1,
		Slug:        "ws.dotted",
		Name:        "Dotted",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wsDotted := wsDottedDoc.ID

	_, _, _, err = svc.CreateWorkspace(context.Background(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 2,
		Slug:        "operator-sys",
		Name:        "Operator",
		Protected:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	wtPath := t.TempDir()
	srv.SetRiffGridSpawnFn(func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error) {
		opts.WtCreateFn = func(context.Context, riff.GridOptions) (string, string, error) {
			return wtPath, "feat/cmd-grid", nil
		}
		return riff.SpawnGrid(ctx, opts)
	})

	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	pointConfigAt(t, ts.URL)

	return ts, store, wsPrimary, wsDotted
}

func TestChannelGridRiffDefaultsWithoutTMUXAndEmitsCanonicalURL(t *testing.T) {
	ts, store, wsPrimary, wsDotted := setupCmdGridRiffFixture(t)
	repo := initTestGitRepo(t)

	// 1. Default workspace + --cmd + --json without $TMUX.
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
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("decode json receipt: %v\nstdout=%s", err, stdout.String())
	}
	if !env.OK || env.Result.WorkspaceID != wsPrimary || env.Result.WorkspaceSlug != "hexokit" {
		t.Fatalf("unexpected receipt: %+v", env)
	}
	urlPattern := regexp.MustCompile(`^http://[^/]+/workspace/hexokit/tab_[0-9A-Z]{26}#sfc_[0-9A-Z]{26}$`)
	if !urlPattern.MatchString(env.Result.URL) {
		t.Fatalf("unexpected canonical Grid URL %q", env.Result.URL)
	}

	// 2. -L alias in Grid mode targeting dotted workspace slug + text output.
	stdout.Reset()
	stderr.Reset()
	root2 := newRootCmd()
	root2.SetOut(&stdout)
	root2.SetErr(&stderr)
	root2.SetArgs([]string{"riff", "-L", "ws.dotted", "--cmd", "sleep 30", "--repo", repo})
	if err := root2.Execute(); err != nil {
		t.Fatalf("grid riff -L ws.dotted failed: %v\nstderr=%s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "/workspace/ws.dotted/tab_") {
		t.Fatalf("expected canonical URL in text output, got %q", stdout.String())
	}

	// 3. GMUX_SOCKET + GMUX_TERMINAL_ID resolves owning workspace via state.db when --workspace/-L is omitted.
	// Seed a terminal surface in wsDotted inside XDG_STATE_HOME's state.db.
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	roSeed := gridstore.NewStore(filepath.Join(stateHome, "grid", "grid"))
	t.Cleanup(func() { _ = roSeed.Close() })
	dotTabID := gridstore.NewTabID()
	dotStkID := gridstore.NewStackID()
	dotSfcID := gridstore.NewSurfaceID()
	dotResID := gridstore.NewResourceID()
	if _, _, _, err := roSeed.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		ID:            wsDotted,
		Slug:          "ws.dotted",
		Name:          "Dotted",
		TabOrder:      []string{dotTabID},
		Tabs: map[string]gridstore.Tab{
			dotTabID: {
				ID:             dotTabID,
				Title:          "dot",
				FocusedStackID: dotStkID,
				Layout: &gridstore.LayoutNode{
					Type:            gridstore.LayoutStack,
					ID:              dotStkID,
					ActiveSurfaceID: dotSfcID,
					SurfaceIDs:      []string{dotSfcID},
				},
			},
		},
		Surfaces: map[string]gridstore.Surface{
			dotSfcID: {ID: dotSfcID, Kind: gridstore.SurfaceTerminal, ResourceID: dotResID},
		},
		Resources: map[string]gridstore.Resource{
			dotResID: {
				ID:       dotResID,
				Kind:     gridstore.SurfaceTerminal,
				Terminal: &gridstore.TerminalResource{TerminalID: 77, LastIncarnation: 1},
			},
		},
	}, 0, gridstore.OpSpec{}); err != nil {
		t.Fatal(err)
	}
	_ = roSeed.Close()

	t.Setenv("GMUX_SOCKET", filepath.Join(stateHome, "grid", "mux", "gmux.sock"))
	t.Setenv("GMUX_TERMINAL_ID", "77")
	stdout.Reset()
	stderr.Reset()
	root3 := newRootCmd()
	root3.SetOut(&stdout)
	root3.SetErr(&stderr)
	root3.SetArgs([]string{"riff", "--cmd", "sleep 30", "--repo", repo, "--json"})
	if err := root3.Execute(); err != nil {
		t.Fatalf("grid riff with GMUX_SOCKET+GMUX_TERMINAL_ID failed: %v", err)
	}
	var env3 struct {
		Result riff.GridResult `json:"result"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env3); err != nil {
		t.Fatal(err)
	}
	if env3.Result.WorkspaceID != wsDotted {
		t.Fatalf("expected GMUX_SOCKET+GMUX_TERMINAL_ID to select wsDotted (%s), got %s", wsDotted, env3.Result.WorkspaceID)
	}

	// 4. Remote --host from non-git local cwd with remote --repo succeeds.
	nonGitCwd := t.TempDir()
	origCwd, _ := os.Getwd()
	if err := os.Chdir(nonGitCwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origCwd) })

	stdout.Reset()
	stderr.Reset()
	rootRemote := newRootCmd()
	rootRemote.SetOut(&stdout)
	rootRemote.SetErr(&stderr)
	rootRemote.SetArgs([]string{"riff", "--host", ts.URL, "--workspace", "hexokit", "--cmd", "sleep 30", "--repo", repo, "--json"})
	if err := rootRemote.Execute(); err != nil {
		t.Fatalf("remote grid riff failed: %v\nstderr=%s", err, stderr.String())
	}

	// 5. Protected workspace is refused cleanly (exit 1).
	stdout.Reset()
	stderr.Reset()
	root4 := newRootCmd()
	root4.SetOut(&stdout)
	root4.SetErr(&stderr)
	root4.SetArgs([]string{"riff", "--workspace", "operator-sys", "--cmd", "echo hi", "--repo", repo})
	err4 := root4.Execute()
	if err4 == nil || exitCode(err4) != 1 || !strings.Contains(err4.Error(), "protected") {
		t.Fatalf("expected protected workspace exit 1 refusal, got %v (exit %d)", err4, exitCode(err4))
	}

	// Verify store recorded the 2 tabs in wsPrimary.
	doc, err := store.ReadWorkspace(wsPrimary)
	if err != nil || len(doc.TabOrder) != 2 {
		t.Fatalf("expected 2 tabs in wsPrimary, got %v (err=%v)", doc.TabOrder, err)
	}
}

func TestChannelGridRiff_TimeoutReconciliationProducesOneWorker(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	t.Setenv("TMUX", "")
	origTMUX := tmux.OriginalTMUX
	tmux.OriginalTMUX = ""
	t.Cleanup(func() { tmux.OriginalTMUX = origTMUX })

	ts, srv, svc, muxMgr, _ := startTestGridAPIServer(t)
	_, wsDoc, _, err := svc.CreateWorkspace(context.Background(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "reconcile",
		Name:        "Reconcile",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { muxMgr.StopForTest() })

	repo := initTestGitRepo(t)
	wtPath := t.TempDir()
	var spawnCount atomic.Int32
	srv.SetRiffGridSpawnFn(func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error) {
		spawnCount.Add(1)
		time.Sleep(150 * time.Millisecond)
		opts.WtCreateFn = func(context.Context, riff.GridOptions) (string, string, error) {
			return wtPath, "feat/reconcile", nil
		}
		return riff.SpawnGrid(ctx, opts)
	})

	origTimeout := gridClientTimeoutFn
	gridClientTimeoutFn = func() time.Duration { return 60 * time.Millisecond }
	t.Cleanup(func() { gridClientTimeoutFn = origTimeout })

	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	stdout, stderr, err := runRootArgs(t, "riff", "--host", ts.URL, "--workspace", "reconcile", "--cmd", "sleep 30", "--repo", repo, "--json")
	if err != nil {
		t.Fatalf("riff timeout reconciliation failed: %v\nstderr=%s\nstdout=%s", err, stderr, stdout)
	}
	if spawnCount.Load() != 1 {
		t.Fatalf("expected exactly 1 spawn on timeout reconciliation, got %d", spawnCount.Load())
	}
	docNow, err := svc.Store().ReadWorkspace(wsDoc.ID)
	if err != nil || len(docNow.TabOrder) != 1 {
		t.Fatalf("expected 1 tab in workspace, got %v (err=%v)", docNow.TabOrder, err)
	}
}
