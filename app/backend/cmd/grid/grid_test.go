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
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gridclient"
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

	hostID, err := svc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	routeTestHTTPS(t, map[string]string{"https://grid.example.org": ts.URL})

	// Configure default_host -> https://grid.example.org routed to ts.URL.
	hPath := filepath.Join(configDir, "hosts.yaml")
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: hostID,
		Hosts: []hosts.Host{
			{URL: "https://grid.example.org", HostID: hostID},
		},
		Cache: map[string]hosts.CacheEntry{
			hostID: {Name: "vm-test"},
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
	mvResp := decodeMoveTabCLIEnvelope(t, mvOut)
	if mvResp.Tab.ID != tab1ID || mvResp.Tab.CanonicalURL != wantCanonURL || mvResp.SourcePageID != page1ID || mvResp.SourcePageRemoved || mvResp.TargetPageID == "" || mvResp.TargetPageID == page1ID || mvResp.Tab.PageID != mvResp.TargetPageID {
		t.Fatalf("tab move result = %+v (raw=%s)", mvResp, mvOut)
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

	prodHostID, err := svc1.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const localSpyID = "host_111111111111"
	routeTestHTTPS(t, map[string]string{
		"https://local.example.org": localSpy.URL,
		prodOrigin:                  ts1.URL,
	})

	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)
	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: localSpyID,
		Hosts: []hosts.Host{
			{URL: "https://local.example.org", HostID: localSpyID},
			{URL: prodOrigin, HostID: prodHostID},
		},
		Cache: map[string]hosts.CacheEntry{
			localSpyID: {Name: "local"},
			prodHostID: {Name: "prod"},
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
	mvResp := decodeMoveTabCLIEnvelope(t, mvOut)
	movedPageID := mvResp.TargetPageID
	if movedPageID == "" || movedPageID == created.Page.ID || mvResp.SourcePageID != created.Page.ID || !mvResp.SourcePageRemoved || mvResp.Tab.ID != tabID || mvResp.Tab.PageID != movedPageID {
		t.Fatalf("expected tab to move to a new page removing source, got %+v (mvOut=%s)", mvResp, mvOut)
	}

	ts1.Close()
	_ = svc1.Close()

	st2, svc2, ts2 := newProdRouter()
	defer ts2.Close()
	defer func() { _ = svc2.Close() }()
	_ = st2

	routeTestHTTPS(t, map[string]string{
		"https://local.example.org": localSpy.URL,
		prodOrigin:                  ts2.URL,
	})
	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: localSpyID,
		Hosts: []hosts.Host{
			{URL: "https://local.example.org", HostID: localSpyID},
			{URL: prodOrigin, HostID: prodHostID},
		},
		Cache: map[string]hosts.CacheEntry{
			localSpyID: {Name: "local"},
			prodHostID: {Name: "prod"},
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

// decodeMoveTabCLIEnvelope unmarshals a `grid grid tab move --json` envelope,
// asserting that result carries the exact MoveTabResp wire keys and never
// fabricates an empty "page" object.
func decodeMoveTabCLIEnvelope(t *testing.T, raw string) gridv2.MoveTabResp {
	t.Helper()
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil || !env.OK {
		t.Fatalf("tab move envelope = %s (%v)", raw, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(env.Result, &fields); err != nil {
		t.Fatalf("tab move result object = %s (%v)", string(env.Result), err)
	}
	if _, fabricated := fields["page"]; fabricated {
		t.Fatalf("tab move result fabricated unexpected \"page\" field: %s", string(env.Result))
	}
	for _, wantKey := range []string{
		"workspace",
		"source_page_id",
		"source_page_removed",
		"target_page_id",
		"tab",
		"selection",
		"idempotent_replay",
	} {
		if _, ok := fields[wantKey]; !ok {
			t.Fatalf("tab move result missing required key %q: %s", wantKey, string(env.Result))
		}
	}
	var resp gridv2.MoveTabResp
	if err := json.Unmarshal(env.Result, &resp); err != nil {
		t.Fatalf("decode MoveTabResp = %s (%v)", string(env.Result), err)
	}
	return resp
}

func TestGridCLITabMove_ResponseContractPreservedRemovedAndReplay(t *testing.T) {
	ts, _, svc, _, _ := startTestGridAPIServer(t)
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)
	moveHostID, err := svc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	routeTestHTTPS(t, map[string]string{"https://grid.example.org": ts.URL})
	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: moveHostID,
		Hosts: []hosts.Host{
			{URL: "https://grid.example.org", HostID: moveHostID},
		},
		Cache: map[string]hosts.CacheEntry{
			moveHostID: {Name: "vm-test"},
		},
	}); err != nil {
		t.Fatalf("hosts save: %v", err)
	}

	client := gridclient.New(gridclient.Options{
		Target: gridclient.Target{Source: gridclient.TargetSourceFlag, Name: "vm-test", Origin: ts.URL},
	})

	// Seed Page 1 with two Tabs (tabA, tabB) and Page 2 with one Tab (tabC).
	ws, err := client.GetWorkspace(t.Context())
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	p1, err := client.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: ws.Workspace.Rev,
		Title:       "SourcePage",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "TabA",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/a"},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}
	page1ID := p1.Page.ID
	tabAID := p1.Tab.ID

	tB, err := client.CreateTab(t.Context(), gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: page1ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "TabB",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/b"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab B: %v", err)
	}
	tabBID := tB.Tab.ID

	p2, err := client.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: tB.Workspace.Rev,
		Title:       "DestPage",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "TabC",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/c"},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 2: %v", err)
	}
	page2ID := p2.Page.ID
	tabCID := p2.Tab.ID

	// 1. CLI --json move preserving source Page (tabA moves from page1 -> page2; tabB stays on page1).
	preserveExpectedRev := p2.Workspace.Rev
	preserveOpID := "op_move_preserve_source"
	mv1Out, _, err := runRootArgs(t,
		"grid", "tab", "move", tabAID,
		"--mode", "page_top_left",
		"--page", page2ID,
		"--expected-rev", strconv.FormatInt(preserveExpectedRev, 10),
		"--op-id", preserveOpID,
		"--json",
	)
	if err != nil {
		t.Fatalf("grid tab move (preserve): %v", err)
	}
	mv1 := decodeMoveTabCLIEnvelope(t, mv1Out)
	if mv1.SourcePageID != page1ID || mv1.SourcePageRemoved || mv1.TargetPageID != page2ID {
		t.Fatalf("preserve move pages = (source=%q removed=%v target=%q), want (%q, false, %q)",
			mv1.SourcePageID, mv1.SourcePageRemoved, mv1.TargetPageID, page1ID, page2ID)
	}
	if mv1.Tab.ID != tabAID || mv1.Tab.PageID != page2ID || mv1.Tab.CanonicalURL != "https://grid.example.org/"+tabAID {
		t.Fatalf("preserve move tab = %+v", mv1.Tab)
	}
	if mv1.IdempotentReplay {
		t.Fatalf("initial preserve move reported idempotent_replay=true")
	}
	if _, stillExists := mv1.Workspace.Pages[page1ID]; !stillExists {
		t.Fatalf("source page %s disappeared despite remaining sibling tab %s", page1ID, tabBID)
	}

	// 2. Idempotent replay of the source-preserving move via CLI --json AND Go client.
	mv1ReplayOut, _, err := runRootArgs(t,
		"grid", "tab", "move", tabAID,
		"--mode", "page_top_left",
		"--page", page2ID,
		"--expected-rev", strconv.FormatInt(preserveExpectedRev, 10),
		"--op-id", preserveOpID,
		"--json",
	)
	if err != nil {
		t.Fatalf("grid tab move (preserve replay): %v", err)
	}
	mv1Replay := decodeMoveTabCLIEnvelope(t, mv1ReplayOut)
	if !mv1Replay.IdempotentReplay || mv1Replay.SourcePageID != page1ID || mv1Replay.SourcePageRemoved || mv1Replay.TargetPageID != page2ID || mv1Replay.Tab.ID != tabAID || mv1Replay.Workspace.Rev != mv1.Workspace.Rev {
		t.Fatalf("preserve replay mismatch: got %+v, original %+v", mv1Replay, mv1)
	}
	goReplay1, err := client.MoveTab(t.Context(), tabAID, gridv2.MoveTabReq{
		ExpectedRev: preserveExpectedRev,
		OpID:        preserveOpID,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MovePageTopLeft, TargetPageID: page2ID},
	})
	if err != nil {
		t.Fatalf("client.MoveTab preserve replay: %v", err)
	}
	if !goReplay1.IdempotentReplay || goReplay1.SourcePageID != page1ID || goReplay1.SourcePageRemoved || goReplay1.TargetPageID != page2ID || goReplay1.Tab.ID != tabAID || goReplay1.Workspace.Rev != mv1.Workspace.Rev {
		t.Fatalf("Go client preserve replay mismatch: got %+v", goReplay1)
	}

	// 3. CLI --json move removing the emptied source Page (tabB is the last tab on page1).
	removeExpectedRev := mv1.Workspace.Rev
	removeOpID := "op_move_remove_source"
	mv2Out, _, err := runRootArgs(t,
		"grid", "tab", "move", tabBID,
		"--mode", "page_top_left",
		"--page", page2ID,
		"--expected-rev", strconv.FormatInt(removeExpectedRev, 10),
		"--op-id", removeOpID,
		"--json",
	)
	if err != nil {
		t.Fatalf("grid tab move (remove): %v", err)
	}
	mv2 := decodeMoveTabCLIEnvelope(t, mv2Out)
	if mv2.SourcePageID != page1ID || !mv2.SourcePageRemoved || mv2.TargetPageID != page2ID {
		t.Fatalf("remove move pages = (source=%q removed=%v target=%q), want (%q, true, %q)",
			mv2.SourcePageID, mv2.SourcePageRemoved, mv2.TargetPageID, page1ID, page2ID)
	}
	if mv2.Tab.ID != tabBID || mv2.Tab.PageID != page2ID || mv2.Tab.CanonicalURL != "https://grid.example.org/"+tabBID {
		t.Fatalf("remove move tab = %+v", mv2.Tab)
	}
	if mv2.IdempotentReplay {
		t.Fatalf("initial remove move reported idempotent_replay=true")
	}
	if _, stillExists := mv2.Workspace.Pages[page1ID]; stillExists {
		t.Fatalf("emptied source page %s still present in workspace pages", page1ID)
	}
	retired, err := svc.Store().IsIDRetired(t.Context(), gridv2.PublicIDPage, page1ID)
	if err != nil || !retired {
		t.Fatalf("expected emptied source page %s to be durably retired: (%v, %v)", page1ID, retired, err)
	}

	// 4. Idempotent replay of the source-removing move via CLI --json AND Go client.
	mv2ReplayOut, _, err := runRootArgs(t,
		"grid", "tab", "move", tabBID,
		"--mode", "page_top_left",
		"--page", page2ID,
		"--expected-rev", strconv.FormatInt(removeExpectedRev, 10),
		"--op-id", removeOpID,
		"--json",
	)
	if err != nil {
		t.Fatalf("grid tab move (remove replay): %v", err)
	}
	mv2Replay := decodeMoveTabCLIEnvelope(t, mv2ReplayOut)
	if !mv2Replay.IdempotentReplay || mv2Replay.SourcePageID != page1ID || !mv2Replay.SourcePageRemoved || mv2Replay.TargetPageID != page2ID || mv2Replay.Tab.ID != tabBID || mv2Replay.Workspace.Rev != mv2.Workspace.Rev {
		t.Fatalf("remove replay mismatch: got %+v, original %+v", mv2Replay, mv2)
	}
	goReplay2, err := client.MoveTab(t.Context(), tabBID, gridv2.MoveTabReq{
		ExpectedRev: removeExpectedRev,
		OpID:        removeOpID,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MovePageTopLeft, TargetPageID: page2ID},
	})
	if err != nil {
		t.Fatalf("client.MoveTab remove replay: %v", err)
	}
	if !goReplay2.IdempotentReplay || goReplay2.SourcePageID != page1ID || !goReplay2.SourcePageRemoved || goReplay2.TargetPageID != page2ID || goReplay2.Tab.ID != tabBID || goReplay2.Workspace.Rev != mv2.Workspace.Rev {
		t.Fatalf("Go client remove replay mismatch: got %+v", goReplay2)
	}

	// 5. Direct Go client live move (page2 -> new page3; page2 retains tabB and tabC).
	mv3, err := client.MoveTab(t.Context(), tabAID, gridv2.MoveTabReq{
		ExpectedRev: mv2.Workspace.Rev,
		OpID:        "op_go_move_new_page",
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage, PageTitle: "PageThree"},
	})
	if err != nil {
		t.Fatalf("client.MoveTab new_page: %v", err)
	}
	page3ID := mv3.TargetPageID
	if mv3.SourcePageID != page2ID || mv3.SourcePageRemoved || page3ID == "" || page3ID == page2ID || mv3.Tab.ID != tabAID || mv3.Tab.PageID != page3ID || mv3.IdempotentReplay {
		t.Fatalf("Go client live MoveTab = %+v", mv3)
	}

	// 6. Normal (non-JSON) CLI output: source preserved, source removed, and replay.
	txtPreserved, _, err := runRootArgs(t, "grid", "tab", "move", tabBID, "--mode", "page_top_left", "--page", page3ID)
	if err != nil {
		t.Fatalf("grid tab move (normal text, preserved): %v", err)
	}
	if !strings.Contains(txtPreserved, tabBID) || !strings.Contains(txtPreserved, page2ID+" -> "+page3ID) || strings.Contains(txtPreserved, "(removed)") {
		t.Fatalf("unexpected normal CLI output (source preserved): %q", txtPreserved)
	}

	txtRemoveRev := mv3.Workspace.Rev + 1
	txtRemoved, _, err := runRootArgs(t,
		"grid", "tab", "move", tabCID,
		"--mode", "page_top_left",
		"--page", page3ID,
		"--expected-rev", strconv.FormatInt(txtRemoveRev, 10),
		"--op-id", "op_text_remove",
	)
	if err != nil {
		t.Fatalf("grid tab move (normal text, removed): %v", err)
	}
	if !strings.Contains(txtRemoved, tabCID) || !strings.Contains(txtRemoved, page2ID+" (removed) -> "+page3ID) {
		t.Fatalf("unexpected normal CLI output (source removed): %q", txtRemoved)
	}

	txtReplay, _, err := runRootArgs(t,
		"grid", "tab", "move", tabCID,
		"--mode", "page_top_left",
		"--page", page3ID,
		"--expected-rev", strconv.FormatInt(txtRemoveRev, 10),
		"--op-id", "op_text_remove",
	)
	if err != nil {
		t.Fatalf("grid tab move (normal text, replay): %v", err)
	}
	if !strings.Contains(txtReplay, page2ID+" (removed) -> "+page3ID) || !strings.Contains(txtReplay, "replay") {
		t.Fatalf("unexpected normal CLI output (replay): %q", txtReplay)
	}
}

func TestGridTabRestoreCLI(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd binary not on PATH")
	}
	ts, _, svc, _, _ := startTestGridAPIServer(t)
	defer ts.Close()

	workDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
		workDir = resolved
	}

	// Usage validation errors (exit code 2).
	if _, _, err := runRootArgs(t, "grid", "tab", "restore", "--host", ts.URL); err == nil {
		t.Fatal("expected usage error when neither --all nor tab IDs provided")
	}
	if _, _, err := runRootArgs(t, "grid", "tab", "restore", "--all", "tab_7kf3m9x2qp4d", "--host", ts.URL); err == nil {
		t.Fatal("expected usage error when both --all and tab IDs provided")
	}
	if _, _, err := runRootArgs(t, "grid", "tab", "restore", "ws_legacy123456", "--host", ts.URL); err == nil {
		t.Fatal("expected usage error for forbidden legacy ws_ ID")
	}

	// Create 2 terminal tabs.
	p1, err := svc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Shell1",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: workDir, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := svc.CreateTab(t.Context(), gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Shell2",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: workDir, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// --all when nothing is lost -> clean no-op.
	noopOut, _, err := runRootArgs(t, "grid", "tab", "restore", "--all", "--host", ts.URL)
	if err != nil {
		t.Fatalf("grid tab restore --all (noop): %v", err)
	}
	if !strings.Contains(noopOut, "no lost terminals to restore") {
		t.Fatalf("unexpected noop output: %q", noopOut)
	}

	// Simulate gmuxd death via SIGKILL.
	recLive, err := svc.ReconcileWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(recLive.Engine.PID, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(recLive.Engine.PID, 0); err != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Restore only p1 explicitly via human-readable table output.
	oneOut, _, err := runRootArgs(t, "grid", "tab", "restore", p1.Tab.ID, "--host", ts.URL)
	if err != nil {
		t.Fatalf("grid tab restore <tab>: %v", err)
	}
	if !strings.Contains(oneOut, p1.Tab.ID) || !strings.Contains(oneOut, "respawned") {
		t.Fatalf("unexpected single restore output:\n%s", oneOut)
	}

	// Restore remaining lost tab via --all --resume --json.
	allJSON, _, err := runRootArgs(t, "grid", "tab", "restore", "--all", "--resume", "--json", "--host", ts.URL)
	if err != nil {
		t.Fatalf("grid tab restore --all --resume --json: %v", err)
	}
	var env struct {
		OK     bool                        `json:"ok"`
		Result gridv2.RespawnTabsBatchResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(allJSON), &env); err != nil || !env.OK {
		t.Fatalf("decode restore --all envelope (%v): %s", err, allJSON)
	}
	if len(env.Result.Results) != 1 || env.Result.Results[0].TabID != t2.Tab.ID ||
		env.Result.Results[0].Status != gridv2.BatchRespawnRespawned || env.Result.Results[0].Cwd != workDir {
		t.Fatalf("unexpected --all restore results: %+v", env.Result.Results)
	}

	// Verify 0 lost terminals remain.
	recAfter, err := svc.ReconcileWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if recAfter.LostTerminalCount != 0 {
		t.Fatalf("LostTerminalCount after CLI restore = %d, want 0", recAfter.LostTerminalCount)
	}
}
