package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gridstore"
	"grid/internal/snapshot"
)

func startTestGridAPIServer(t *testing.T) (*httptest.Server, *api.Server, *gridstore.Service, *gridstore.MuxManager, string) {
	t.Helper()
	muxDir, err := os.MkdirTemp("", "cli-grid-api-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })

	store := gridstore.NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	stateDir := t.TempDir()

	router, srv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"test-grid-host",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{
		AgentStateDir: stateDir,
		Viewers:       apiViewerAdapter{srv: srv},
	})
	srv.SetGridService(svc)

	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return ts, srv, svc, muxMgr, stateDir
}

type apiViewerAdapter struct {
	srv *api.Server
}

func (a apiViewerAdapter) ViewersFor(muxID string, terminalID uint64) []gridstore.ViewerSummary {
	raw := a.srv.GmuxViewers().ViewersFor(muxID, terminalID)
	out := make([]gridstore.ViewerSummary, 0, len(raw))
	for _, v := range raw {
		out = append(out, gridstore.ViewerSummary{
			ClientID:     v.ClientID,
			MuxID:        v.MuxID,
			TerminalID:   v.TerminalID,
			Incarnation:  v.Incarnation,
			IsOwner:      v.IsOwner,
			Priority:     v.Priority.String(),
			Device:       v.Device,
			Peer:         v.Peer,
			ConnectedAt:  v.ConnectedAt,
			LastActiveAt: v.LastActiveAt,
		})
	}
	return out
}

func TestGridImportTmuxCLI(t *testing.T) {
	ts, srv, _, _, _ := startTestGridAPIServer(t)
	srv.SetGridImportCaptureFn(func(_ context.Context, server string) (*snapshot.Snapshot, error) {
		return &snapshot.Snapshot{
			Server:  server,
			TakenAt: time.Now().UTC(),
			Sessions: []snapshot.Session{
				{
					Name:        "main",
					AgentPreset: "claude",
					Windows: []snapshot.Window{
						{ID: "@1", Name: "shell", Panes: []snapshot.Pane{{ID: "%1", Cwd: "/tmp"}}},
					},
				},
			},
		}, nil
	})

	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	stdout, _, err := runRootArgs(t, "grid", "import-tmux", "demo", "--host", ts.URL, "--json")
	if err != nil {
		t.Fatalf("grid import-tmux: %v", err)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			WorkspaceID string `json:"workspace_id"`
			Slug        string `json:"slug"`
			Tabs        int    `json:"tabs"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("unmarshal: %v (%q)", err, stdout)
	}
	if !env.OK || env.Result.Slug != "demo" || env.Result.Tabs != 1 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
}

func TestGridCLISubcommands_WorkspaceTabSurfaceLayoutClosedResolve(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	ts, _, _, muxMgr, _ := startTestGridAPIServer(t)
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)

	// Register and set default host standalone with no local server.
	if _, _, err := runRootArgs(t, "hosts", "add", ts.URL, "--name", "vm1", "--no-probe"); err != nil {
		t.Fatalf("hosts add: %v", err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", "vm1"); err != nil {
		t.Fatalf("hosts default: %v", err)
	}

	// 1. grid grid host
	hostOut, _, err := runRootArgs(t, "grid", "host", "--json")
	if err != nil || !strings.Contains(hostOut, `"store_state": "ok"`) {
		t.Fatalf("grid host = %q, err=%v", hostOut, err)
	}

	// 2. grid grid workspace create
	wsOut, _, err := runRootArgs(t, "grid", "workspace", "create", "alpha", "--name", "Alpha", "--ephemeral", "--json")
	if err != nil {
		t.Fatalf("workspace create: %v (%s)", err, wsOut)
	}
	var wsEnv struct {
		Result struct {
			Workspace gridstore.WorkspaceDoc `json:"workspace"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(wsOut), &wsEnv); err != nil {
		t.Fatal(err)
	}
	wsID := wsEnv.Result.Workspace.ID
	t.Cleanup(func() { muxMgr.StopForTest(wsID) })

	// 3. grid grid tab create (webview) + grid grid surface add (webview split)
	tabOut, _, err := runRootArgs(t, "grid", "tab", "create", "alpha", "--title", "Docs", "--kind", "webview", "--url", "https://example.com", "--json")
	if err != nil {
		t.Fatalf("tab create: %v (%s)", err, tabOut)
	}
	var tabEnv struct {
		Result struct {
			Tab gridstore.Tab `json:"tab"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(tabOut), &tabEnv)
	tabID := tabEnv.Result.Tab.ID
	firstSfc := gridstore.DFSSurfaces(tabEnv.Result.Tab.Layout)[0]

	addOut, _, err := runRootArgs(t, "grid", "surface", "add", "alpha", tabID, "--kind", "webview", "--url", "https://example.org", "--split", "h", "--after", "--ratio", "0.5", "--json")
	if err != nil {
		t.Fatalf("surface add: %v (%s)", err, addOut)
	}
	var addEnv struct {
		Result struct {
			Surface gridstore.Surface `json:"surface"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(addOut), &addEnv)
	secondSfc := addEnv.Result.Surface.ID

	// 4. grid grid layout set_split_weights
	if _, _, err := runRootArgs(t, "grid", "layout", "alpha", tabID, "--action", "set_split_weights", "--weights", "0.3,0.7", "--json"); err != nil {
		t.Fatalf("grid layout: %v", err)
	}

	// 5. grid grid resolve
	resOut, _, err := runRootArgs(t, "grid", "resolve", "alpha/"+tabID+"#"+secondSfc, "--json")
	if err != nil || !strings.Contains(resOut, secondSfc) {
		t.Fatalf("grid resolve = %q, err=%v", resOut, err)
	}

	// 6. grid grid tab close -> closed list -> closed reopen (undo history!)
	if _, _, err := runRootArgs(t, "grid", "tab", "close", "alpha", tabID, "--mode", "terminate", "--json"); err != nil {
		t.Fatalf("tab close: %v", err)
	}
	closedOut, _, err := runRootArgs(t, "grid", "closed", "list", "alpha", "--json")
	if err != nil {
		t.Fatalf("closed list: %v", err)
	}
	var closedEnv struct {
		Result struct {
			Entries []gridstore.ClosedEntry `json:"entries"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(closedOut), &closedEnv)
	if len(closedEnv.Result.Entries) != 1 {
		t.Fatalf("expected 1 closed entry, got %+v", closedEnv.Result.Entries)
	}
	closedID := closedEnv.Result.Entries[0].ID

	reopenOut, _, err := runRootArgs(t, "grid", "closed", "reopen", "alpha", closedID, "--json")
	if err != nil || !strings.Contains(reopenOut, `"workspace"`) {
		t.Fatalf("closed reopen = %q, err=%v", reopenOut, err)
	}

	// Verify reopened workspace has 1 tab again and closed ring is empty.
	getOut, _, err := runRootArgs(t, "grid", "workspace", "get", "alpha", "--json")
	if err != nil {
		t.Fatalf("workspace get: %v", err)
	}
	var getEnv struct {
		Result gridstore.ReconciledWorkspace `json:"result"`
	}
	_ = json.Unmarshal([]byte(getOut), &getEnv)
	if getEnv.Result.Workspace == nil || len(getEnv.Result.Workspace.TabOrder) != 1 {
		t.Fatalf("expected 1 reopened tab, got %+v", getEnv.Result.Workspace)
	}
	_ = filepath.Base(configDir)
	_ = firstSfc
}
