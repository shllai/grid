package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"grid/api"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func startTestGridAPIServer(t *testing.T) (*httptest.Server, *api.Server, *gridpages.Service, *gridpages.MuxManager, string) {
	t.Helper()
	muxDir, err := os.MkdirTemp("", "cli-grid-api-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })

	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "test-grid-host",
		CanonicalOrigin: "https://grid.example.org",
	})
	t.Cleanup(func() { _ = store.Close() })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	stateDir := t.TempDir()

	router, srv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"test-grid-host",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: stateDir,
		Viewers:       srv.GmuxViewers().GridV2Lookup(),
	})
	srv.SetGridService(svc)

	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return ts, srv, svc, muxMgr, stateDir
}

func TestGridCLISubcommands_WorkspacePageTabTopLeftMoveCloseResolve(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	ts, _, svc, _, _ := startTestGridAPIServer(t)
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)

	// Configure default_host -> ts.URL.
	if _, _, err := runRootArgs(t, "hosts", "add", ts.URL, "--name", "vm-test", "--no-probe"); err != nil {
		t.Fatalf("hosts add: %v", err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", "vm-test"); err != nil {
		t.Fatalf("hosts default: %v", err)
	}

	// 1. grid grid workspace show --json
	wsOut, _, err := runRootArgs(t, "grid", "workspace", "show", "--json")
	if err != nil {
		t.Fatalf("grid workspace show: %v", err)
	}
	var wsEnv struct {
		OK     bool                       `json:"ok"`
		Result gridv2.ReconciledWorkspace `json:"result"`
	}
	if err := json.Unmarshal([]byte(wsOut), &wsEnv); err != nil || !wsEnv.OK || wsEnv.Result.Workspace == nil {
		t.Fatalf("workspace show envelope = %s (%v)", wsOut, err)
	}
	if err := gridv2.ValidateHostID(wsEnv.Result.Workspace.HostID); err != nil {
		t.Fatalf("invalid host_id: %q (%v)", wsEnv.Result.Workspace.HostID, err)
	}

	// 2. grid grid page create --title Release --kind terminal --cwd <tmp> --json
	p1Out, _, err := runRootArgs(t, "grid", "page", "create", "--title", "Release", "--tab-title", "LeftTerm", "--kind", "terminal", "--cwd", t.TempDir(), "--json")
	if err != nil {
		t.Fatalf("grid page create: %v", err)
	}
	var p1Env struct {
		OK     bool                  `json:"ok"`
		Result gridv2.CreatePageResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(p1Out), &p1Env); err != nil || !p1Env.OK {
		t.Fatalf("page create envelope = %s (%v)", p1Out, err)
	}
	page1ID := p1Env.Result.Page.ID
	tab1ID := p1Env.Result.Tab.ID
	wantCanonURL := "https://grid.example.org/" + tab1ID
	if p1Env.Result.Tab.CanonicalURL != wantCanonURL {
		t.Fatalf("canonical_url = %q, want %q", p1Env.Result.Tab.CanonicalURL, wantCanonURL)
	}

	// 3. Split tab1 horizontally -> focuses RIGHT pane!
	splitOut, _, err := runRootArgs(t, "grid", "tab", "split", tab1ID, "--dir", "h", "--side", "after", "--title", "RightWeb", "--kind", "webview", "--url", "https://example.org/right", "--json")
	if err != nil {
		t.Fatalf("grid tab split: %v", err)
	}
	var splitEnv struct {
		OK     bool                   `json:"ok"`
		Result gridv2.TabMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(splitOut), &splitEnv); err != nil || !splitEnv.OK {
		t.Fatalf("tab split envelope = %s (%v)", splitOut, err)
	}
	if splitEnv.Result.Page.FocusedTabID != splitEnv.Result.Tab.ID {
		t.Fatalf("expected right tab focused after split, got %q", splitEnv.Result.Page.FocusedTabID)
	}

	// 4. Verify CLI `grid grid tab create --page <page1ID>` lands deterministically in TOP-LEFT pane (NOT focused right pane)!
	tlOut, _, err := runRootArgs(t, "grid", "tab", "create", "--page", page1ID, "--title", "CLITopLeft", "--kind", "webview", "--url", "https://example.org/tl", "--json")
	if err != nil {
		t.Fatalf("grid tab create: %v", err)
	}
	var tlEnv struct {
		OK     bool                   `json:"ok"`
		Result gridv2.TabMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(tlOut), &tlEnv); err != nil || !tlEnv.OK {
		t.Fatalf("tab create envelope = %s (%v)", tlOut, err)
	}
	tlPane := gridv2.TopLeftPane(tlEnv.Result.Page.Layout)
	if tlPane == nil || !slices.Contains(tlPane.TabIDs, tlEnv.Result.Tab.ID) {
		t.Fatalf("CLI launch did not land in top-left pane: tlPane=%+v tab=%s", tlPane, tlEnv.Result.Tab.ID)
	}

	// 5. Resolve by bare tab_<12> AND by canonical HTTPS URL!
	for _, ref := range []string{tab1ID, wantCanonURL} {
		resOut, _, rerr := runRootArgs(t, "grid", "resolve", ref, "--json")
		if rerr != nil {
			t.Fatalf("grid resolve %s: %v", ref, rerr)
		}
		var resEnv struct {
			OK     bool               `json:"ok"`
			Result gridv2.ResolvedTab `json:"result"`
		}
		if err := json.Unmarshal([]byte(resOut), &resEnv); err != nil || !resEnv.OK || resEnv.Result.TabID != tab1ID || resEnv.Result.CanonicalURL != wantCanonURL {
			t.Fatalf("resolve %s envelope = %s (%v)", ref, resOut, err)
		}
	}

	// 6. Legacy ws_/stk_/sfc_/res_/pane_ IDs are strictly rejected!
	for _, bad := range []string{"ws_01JTEST", "stk_01JTEST", "sfc_01JTEST", "res_01JTEST", "pane_01JTEST"} {
		if _, _, berr := runRootArgs(t, "grid", "resolve", bad); berr == nil {
			t.Fatalf("expected legacy/internal ID %q to be rejected", bad)
		}
	}

	// 7. Move tab1 to a new Page preserving tab_<12> and canonical URL.
	mvOut, _, err := runRootArgs(t, "grid", "tab", "move", tab1ID, "--mode", "new_page", "--page-title", "Moved", "--json")
	if err != nil {
		t.Fatalf("grid tab move: %v", err)
	}
	var mvEnv struct {
		OK     bool                   `json:"ok"`
		Result gridv2.TabMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(mvOut), &mvEnv); err != nil || !mvEnv.OK || mvEnv.Result.Tab.ID != tab1ID || mvEnv.Result.Tab.CanonicalURL != wantCanonURL {
		t.Fatalf("tab move envelope = %s (%v)", mvOut, err)
	}

	// 8. Close tab1 explicitly and verify durable retirement.
	closeOut, _, err := runRootArgs(t, "grid", "tab", "close", tab1ID, "--confirm-active-work", "--json")
	if err != nil {
		t.Fatalf("grid tab close: %v", err)
	}
	if !strings.Contains(closeOut, tab1ID) {
		t.Fatalf("close output missing tab id: %s", closeOut)
	}
	retired, err := svc.Store().IsIDRetired(t.Context(), gridv2.PublicIDTab, tab1ID)
	if err != nil || !retired {
		t.Fatalf("expected %s to be durably retired: (%v, %v)", tab1ID, retired, err)
	}
}
