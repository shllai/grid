package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"grid/api"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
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

	// Configure default_host -> ts.URL with its registered canonical_url.
	hPath := filepath.Join(configDir, "hosts.yaml")
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: "vm-test",
		Hosts: []hosts.Host{
			{Name: "vm-test", URL: ts.URL, CanonicalURL: "https://grid.example.org"},
		},
	}); err != nil {
		t.Fatalf("hosts save: %v", err)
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

func TestGridCLICanonicalTabURLResolution_StrictNoFallbackAndRestartSurvival(t *testing.T) {
	// Spy server acting as default_host "local" — must NEVER be called for unregistered origins.
	var localHits atomic.Int32
	localSpy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		http.NotFound(w, r)
	}))
	defer localSpy.Close()

	// Real "prod" server with persistent stateDir so we can verify restart survival.
	stateDir := t.TempDir()
	muxDir := t.TempDir()
	agentDir := t.TempDir()
	const prodOrigin = "https://prod.example.org"

	newProdRouter := func() (*gridpages.Store, *gridpages.Service, *httptest.Server) {
		st := gridpages.NewIntegratedStore(stateDir, gridpages.StoreOptions{
			DefaultName:     "prod",
			CanonicalOrigin: prodOrigin,
		})
		muxMgr := gridpages.NewMuxManager(muxDir, "")
		router, srv := api.NewTestRouterAndServerWithOptions(
			slog.New(slog.NewTextHandler(io.Discard, nil)),
			nil,
			nil,
			"prod",
			api.RouterOptions{ServerMode: api.ServerModeHeadless},
		)
		svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
			AgentStateDir: agentDir,
			Viewers:       srv.GmuxViewers().GridV2Lookup(),
		})
		srv.SetGridService(svc)
		ts := httptest.NewServer(router)
		return st, svc, ts
	}

	st1, svc1, ts1 := newProdRouter()
	wsDoc, err := st1.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc1.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "PageOne",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/docs"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tabID := created.Tab.ID
	canonURL := prodOrigin + "/" + tabID

	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)
	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: "local",
		Hosts: []hosts.Host{
			{Name: "local", URL: localSpy.URL, CanonicalURL: "https://local.example.org"},
			{Name: "prod", URL: ts1.URL, CanonicalURL: prodOrigin},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Canonical URL resolves directly against prod even though default_host is local.
	resOut, _, err := runRootArgs(t, "grid", "resolve", canonURL, "--json")
	if err != nil {
		t.Fatalf("grid resolve %s: %v", canonURL, err)
	}
	var resEnv struct {
		OK     bool               `json:"ok"`
		Result gridv2.ResolvedTab `json:"result"`
	}
	if err := json.Unmarshal([]byte(resOut), &resEnv); err != nil || !resEnv.OK || resEnv.Result.PageID != created.Page.ID {
		t.Fatalf("resolve envelope = %s (%v)", resOut, err)
	}
	if localHits.Load() != 0 {
		t.Fatalf("local default_host received %d requests, want 0", localHits.Load())
	}

	// 2. Unregistered origin fails visibly without calling local default_host.
	if _, _, err := runRootArgs(t, "grid", "resolve", "https://unknown.example.org/"+tabID); err == nil {
		t.Fatalf("expected unregistered origin to fail")
	}
	if localHits.Load() != 0 {
		t.Fatalf("unregistered origin unexpectedly called local default_host (%d hits)", localHits.Load())
	}

	// 3. Conflicting --host and non-canonical URLs / grid:// are rejected.
	for _, badArgs := range [][]string{
		{"grid", "resolve", canonURL, "--host", "local"},
		{"grid", "resolve", "grid://open?url=https%3A%2F%2Fprod.example.org%2F" + tabID},
		{"grid", "resolve", "http://prod.example.org/" + tabID},
		{"grid", "resolve", "https://prod.example.org/_grid/" + tabID},
		{"grid", "resolve", "https://short/" + tabID},
	} {
		if _, _, berr := runRootArgs(t, badArgs...); berr == nil {
			t.Fatalf("expected failure for %v", badArgs)
		}
	}
	if localHits.Load() != 0 {
		t.Fatalf("invalid/conflicting calls touched local (%d hits)", localHits.Load())
	}

	// 4. Bare tab_<12> resolves with unambiguous --host prod.
	if _, _, err := runRootArgs(t, "grid", "resolve", tabID, "--host", "prod", "--json"); err != nil {
		t.Fatalf("bare tab ID with --host prod failed: %v", err)
	}

	// 5. Move tab to a new Page, then simulate gridd restart (close store + reopen on new port).
	mvOut, _, err := runRootArgs(t, "grid", "tab", "move", canonURL, "--mode", "new_page", "--page-title", "PageTwo", "--json")
	if err != nil {
		t.Fatalf("grid tab move: %v", err)
	}
	var mvEnv struct {
		OK     bool                   `json:"ok"`
		Result gridv2.TabMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(mvOut), &mvEnv); err != nil || !mvEnv.OK {
		t.Fatalf("move envelope = %s (%v)", mvOut, err)
	}
	movedPageID := mvEnv.Result.Tab.PageID
	if movedPageID == "" || movedPageID == created.Page.ID {
		t.Fatalf("expected tab to move to a new page, stayed on %s (mvOut=%s)", movedPageID, mvOut)
	}

	ts1.Close()
	_ = svc1.Close()

	st2, svc2, ts2 := newProdRouter()
	defer ts2.Close()
	defer func() { _ = svc2.Close() }()
	_ = st2

	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: "local",
		Hosts: []hosts.Host{
			{Name: "local", URL: localSpy.URL, CanonicalURL: "https://local.example.org"},
			{Name: "prod", URL: ts2.URL, CanonicalURL: prodOrigin},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Exact same canonical URL resolves to the new Page after restart!
	afterOut, _, err := runRootArgs(t, "grid", "resolve", canonURL, "--json")
	if err != nil {
		t.Fatalf("resolve after restart failed: %v", err)
	}
	var afterEnv struct {
		OK     bool               `json:"ok"`
		Result gridv2.ResolvedTab `json:"result"`
	}
	if err := json.Unmarshal([]byte(afterOut), &afterEnv); err != nil || !afterEnv.OK || afterEnv.Result.PageID != movedPageID {
		t.Fatalf("resolve after restart = %s, want page_id=%s (%v)", afterOut, movedPageID, err)
	}
}
