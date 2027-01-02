package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
)

func bindRealTerminalForCallerTest(t *testing.T, svc *gridpages.Service, muxMgr *gridpages.MuxManager, pageTitle, tabTitle string) (pageID, tabID string, termID uint64, sockPath string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsDoc, err := svc.Store().ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       pageTitle,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: tabTitle,
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  t.TempDir(),
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage(%s): %v", pageTitle, err)
	}
	binding, _, err := svc.Store().ReadTabTerminalBinding(ctx, created.Tab.ID)
	if err != nil || binding.TerminalID == 0 {
		t.Fatalf("ReadTabTerminalBinding(%s) = (%+v, %v)", created.Tab.ID, binding, err)
	}
	sock, err := muxMgr.SocketPath()
	if err != nil {
		t.Fatalf("muxMgr.SocketPath: %v", err)
	}
	return created.Page.ID, created.Tab.ID, binding.TerminalID, sock
}

func stubCallerSeams(t *testing.T, termID uint64, envSock, expectedSock string, store *gridpages.Store) {
	t.Helper()
	origEnv, origSock, origStore := callerGmuxEnvFn, callerGmuxSocketPathFn, callerGridStoreFn
	t.Cleanup(func() {
		callerGmuxEnvFn = origEnv
		callerGmuxSocketPathFn = origSock
		callerGridStoreFn = origStore
	})
	callerGmuxEnvFn = func() (string, string) {
		if termID == 0 {
			return "", envSock
		}
		return strconv.FormatUint(termID, 10), envSock
	}
	callerGmuxSocketPathFn = func() (string, error) { return expectedSock, nil }
	callerGridStoreFn = func() (*gridpages.Store, error) { return store, nil }
}

func TestCallerContext_TabCreatePlacementPrecedenceAndIsolation(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	// Local host with Page A (containing verified caller terminal) and Page B (SelectedPageID).
	localTS, _, localSvc, localMux, _ := startTestGridAPIServer(t)
	cfgDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", cfgDir)
	pointConfigAt(t, localTS.URL)

	pageAID, callerTabID, callerTermID, localSock := bindRealTerminalForCallerTest(t, localSvc, localMux, "PageA-Caller", "CallerTerm")

	// Split Page A so top-left pane != focused right pane (proves default vs --focused on caller Page).
	wsDoc, err := localSvc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	splitA, err := localSvc.SplitTab(t.Context(), callerTabID, gridv2.SplitTabReq{
		ExpectedRev: wsDoc.Rev,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "PageA-Right",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/a-right"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rightTabOnA := splitA.Tab.ID

	// Create Page B and explicitly make Page B the workspace's SelectedPageID!
	pageBResp, err := localSvc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: splitA.Workspace.Rev,
		Title:       "PageB-Selected",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "B-Main",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/b"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pageBID := pageBResp.Page.ID
	tabOnBID := pageBResp.Tab.ID
	if _, err := localSvc.Select(t.Context(), gridv2.SelectReq{
		ExpectedRev: pageBResp.Workspace.Rev,
		PageID:      pageBID,
		TabID:       tabOnBID,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Verified caller on Page A while SelectedPageID == Page B:
	//    Implicit `grid tab create` prefers caller Page A (top-left pane), NOT selected Page B!
	stubCallerSeams(t, callerTermID, localSock, localSock, localSvc.Store())

	out, _, err := runRootArgs(t, "tab", "create", "--title", "OnCallerTopLeft", "--kind", "webview", "--url", "https://example.org/tl", "--json")
	if err != nil {
		t.Fatalf("implicit tab create (caller Page): %v", err)
	}
	var env gridv2.TabMutationResp
	var wrap struct {
		OK     bool                   `json:"ok"`
		Result gridv2.TabMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &wrap); err != nil || !wrap.OK {
		t.Fatalf("decode tab create: %v (%s)", err, out)
	}
	env = wrap.Result
	if env.Page.ID != pageAID {
		t.Fatalf("implicit tab create landed on page %s, want caller page %s (selected was %s)", env.Page.ID, pageAID, pageBID)
	}
	if tl := gridv2.TopLeftPane(env.Page.Layout); tl == nil || !slices.Contains(tl.TabIDs, env.Tab.ID) {
		t.Fatalf("implicit tab create did not land in caller Page's top-left pane: %+v", env.Page.Layout)
	}

	// 2. Implicit `grid tab create --focused` also prefers caller Page A, placing in Page A's focused pane (right pane)!
	wsNow, err := localSvc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localSvc.Select(t.Context(), gridv2.SelectReq{
		ExpectedRev: wsNow.Rev,
		PageID:      pageAID,
		TabID:       rightTabOnA,
	}); err != nil {
		t.Fatal(err)
	}
	// Restore workspace SelectedPageID to Page B while Page A's FocusedTabID remains rightTabOnA.
	wsNow2, err := localSvc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localSvc.Select(t.Context(), gridv2.SelectReq{
		ExpectedRev: wsNow2.Rev,
		PageID:      pageBID,
		TabID:       tabOnBID,
	}); err != nil {
		t.Fatal(err)
	}

	outFocused, _, err := runRootArgs(t, "tab", "create", "--focused", "--title", "OnCallerFocused", "--kind", "webview", "--url", "https://example.org/foc", "--json")
	if err != nil {
		t.Fatalf("tab create --focused: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	if err := json.Unmarshal([]byte(outFocused), &wrap); err != nil || !wrap.OK {
		t.Fatalf("decode tab create --focused: %v (%s)", err, outFocused)
	}
	if wrap.Result.Page.ID != pageAID {
		t.Fatalf("tab create --focused landed on page %s, want caller page %s", wrap.Result.Page.ID, pageAID)
	}
	if tl := gridv2.TopLeftPane(wrap.Result.Page.Layout); tl != nil && slices.Contains(tl.TabIDs, wrap.Result.Tab.ID) {
		t.Fatalf("tab create --focused landed in top-left pane instead of focused right pane: %+v", wrap.Result.Page.Layout)
	}

	// 3. Explicit overrides (--page, --solo, --anchor) always win over caller Page.
	outExplicitPage, _, err := runRootArgs(t, "tab", "create", "--page", pageBID, "--title", "ExplicitPageB", "--kind", "webview", "--url", "https://example.org/pb", "--json")
	if err != nil {
		t.Fatalf("tab create --page B: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outExplicitPage), &wrap)
	if wrap.Result.Page.ID != pageBID {
		t.Fatalf("--page override landed on %s, want %s", wrap.Result.Page.ID, pageBID)
	}

	outSolo, _, err := runRootArgs(t, "tab", "create", "--solo", "--title", "SoloTab", "--kind", "webview", "--url", "https://example.org/solo", "--json")
	if err != nil {
		t.Fatalf("tab create --solo: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outSolo), &wrap)
	if wrap.Result.Page.ID == pageAID || wrap.Result.Page.ID == pageBID {
		t.Fatalf("--solo unexpectedly reused existing page %s", wrap.Result.Page.ID)
	}

	outAnchor, _, err := runRootArgs(t, "tab", "create", "--anchor", tabOnBID, "--title", "AnchoredOnB", "--kind", "webview", "--url", "https://example.org/anc", "--json")
	if err != nil {
		t.Fatalf("tab create --anchor: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outAnchor), &wrap)
	if wrap.Result.Page.ID != pageBID {
		t.Fatalf("--anchor on Page B tab landed on %s, want %s", wrap.Result.Page.ID, pageBID)
	}

	// Contradictory placement flags fail closed with exit 2.
	for _, bad := range [][]string{
		{"tab", "create", "--solo", "--page", pageBID, "--kind", "webview", "--url", "https://example.org"},
		{"tab", "create", "--solo", "--anchor", tabOnBID, "--kind", "webview", "--url", "https://example.org"},
		{"tab", "create", "--solo", "--focused", "--kind", "webview", "--url", "https://example.org"},
		{"tab", "create", "--anchor", tabOnBID, "--page", pageBID, "--kind", "webview", "--url", "https://example.org"},
		{"tab", "create", "--anchor", tabOnBID, "--focused", "--kind", "webview", "--url", "https://example.org"},
	} {
		if _, _, berr := runRootArgs(t, bad...); berr == nil || exitCode(berr) != exitUsage {
			t.Fatalf("conflicting placement %v: err=%v exit=%d, want exit 2", bad, berr, exitCode(berr))
		}
	}

	// Re-select Page B before testing fallback cases.
	wsCur, _ := localSvc.Store().ReadWorkspace(t.Context())
	_, _ = localSvc.Select(t.Context(), gridv2.SelectReq{ExpectedRev: wsCur.Rev, PageID: pageBID, TabID: tabOnBID})

	// 4. Stale socket (missing path) -> falls back to SelectedPageID (Page B), NOT caller Page A!
	stubCallerSeams(t, callerTermID, filepath.Join(t.TempDir(), "missing.sock"), localSock, localSvc.Store())
	outStale, _, err := runRootArgs(t, "tab", "create", "--title", "StaleFallback", "--kind", "webview", "--url", "https://example.org/stale", "--json")
	if err != nil {
		t.Fatalf("stale socket tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outStale), &wrap)
	if wrap.Result.Page.ID != pageBID {
		t.Fatalf("stale socket leaked caller page %s; want selected page %s", wrap.Result.Page.ID, pageBID)
	}

	// 5. Unrelated socket (a real live Unix socket at a different path) -> falls back to SelectedPageID (Page B)!
	unrelatedSock := filepath.Join(t.TempDir(), "other-gmux.sock")
	ln, err := net.Listen("unix", unrelatedSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	stubCallerSeams(t, callerTermID, unrelatedSock, localSock, localSvc.Store())
	outUnrel, _, err := runRootArgs(t, "tab", "create", "--title", "UnrelatedFallback", "--kind", "webview", "--url", "https://example.org/unrel", "--json")
	if err != nil {
		t.Fatalf("unrelated socket tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outUnrel), &wrap)
	if wrap.Result.Page.ID != pageBID {
		t.Fatalf("unrelated socket leaked caller page %s; want selected page %s", wrap.Result.Page.ID, pageBID)
	}

	// 6. Regular file (non-socket) at expected socket path -> rejected, falls back to SelectedPageID!
	fakeFile := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(fakeFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	stubCallerSeams(t, callerTermID, fakeFile, fakeFile, localSvc.Store())
	outFile, _, err := runRootArgs(t, "tab", "create", "--title", "FileFallback", "--kind", "webview", "--url", "https://example.org/file", "--json")
	if err != nil {
		t.Fatalf("non-socket file tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outFile), &wrap)
	if wrap.Result.Page.ID != pageBID {
		t.Fatalf("non-socket file leaked caller page %s; want selected page %s", wrap.Result.Page.ID, pageBID)
	}

	// 7. No caller env -> falls back to SelectedPageID (Page B).
	stubCallerSeams(t, 0, "", localSock, localSvc.Store())
	outNoCaller, _, err := runRootArgs(t, "tab", "create", "--title", "NoCallerFallback", "--kind", "webview", "--url", "https://example.org/none", "--json")
	if err != nil {
		t.Fatalf("no caller tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outNoCaller), &wrap)
	if wrap.Result.Page.ID != pageBID {
		t.Fatalf("no caller landed on %s, want selected page %s", wrap.Result.Page.ID, pageBID)
	}

	// 8. Empty workspace -> implicit tab create (and --focused) creates a solo Page!
	emptyTS, _, _, _, _ := startTestGridAPIServer(t)
	stubCallerSeams(t, callerTermID, localSock, localSock, localSvc.Store()) // local caller exists, but different host_id!
	outEmpty, _, err := runRootArgs(t, "tab", "create", "--host", emptyTS.URL, "--title", "FirstOnEmpty", "--kind", "webview", "--url", "https://example.org/empty", "--json")
	if err != nil {
		t.Fatalf("empty workspace tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outEmpty), &wrap)
	if wrap.Result.Page.ID == "" || wrap.Result.Page.ID == pageAID {
		t.Fatalf("empty workspace tab create leaked local page or failed: %+v", wrap.Result)
	}

	// 9. Remote host via explicit --host AND via default_host:
	//    Local caller env is VALID and LIVE, yet MUST NEVER leak into remote commands!
	remoteTS, _, remoteSvc, _, _ := startTestGridAPIServer(t)
	remoteHostID, err := remoteSvc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	remoteWS, err := remoteSvc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	remotePage1, err := remoteSvc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: remoteWS.Rev,
		Title:       "RemotePage1",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "R1",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/r1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	remotePage2, err := remoteSvc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: remotePage1.Workspace.Rev,
		Title:       "RemotePage2-Selected",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "R2",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/r2"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remoteSvc.Select(t.Context(), gridv2.SelectReq{
		ExpectedRev: remotePage2.Workspace.Rev,
		PageID:      remotePage2.Page.ID,
		TabID:       remotePage2.Tab.ID,
	}); err != nil {
		t.Fatal(err)
	}

	routeTestHTTPS(t, map[string]string{"https://remote-vm.example.org": remoteTS.URL})
	if err := hosts.Save(filepath.Join(cfgDir, hosts.FileName), hosts.File{
		Hosts: []hosts.Host{{URL: "https://remote-vm.example.org", HostID: remoteHostID}},
		Cache: map[string]hosts.CacheEntry{remoteHostID: {Name: "remote-vm"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Active local caller seams still point at localSvc / localSock / callerTermID!
	stubCallerSeams(t, callerTermID, localSock, localSock, localSvc.Store())

	// 9a. Explicit remote --host: tab create lands on remote's selected Page; tab url & term capture refuse without target.
	outRemExplicit, _, err := runRootArgs(t, "tab", "create", "--host", "remote-vm", "--title", "RemExplicit", "--kind", "webview", "--url", "https://example.org/re", "--json")
	if err != nil {
		t.Fatalf("explicit remote tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outRemExplicit), &wrap)
	if wrap.Result.Page.ID != remotePage2.Page.ID {
		t.Fatalf("explicit remote tab create landed on %s, want remote selected page %s", wrap.Result.Page.ID, remotePage2.Page.ID)
	}
	if _, _, err := runRootArgs(t, "tab", "url", "--host", "remote-vm"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("explicit remote tab url (no target) must refuse exit 2, got err=%v exit=%d", err, exitCode(err))
	}
	if _, _, err := runRootArgs(t, "term", "capture", "--host", "remote-vm"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("explicit remote term capture (no target) must refuse exit 2, got err=%v exit=%d", err, exitCode(err))
	}

	// 9b. Remote default_host: tab create lands on remote's selected Page; tab url & term capture refuse without target.
	if err := hosts.Save(filepath.Join(cfgDir, hosts.FileName), hosts.File{
		DefaultHost: remoteHostID,
		Hosts:       []hosts.Host{{URL: "https://remote-vm.example.org", HostID: remoteHostID}},
		Cache:       map[string]hosts.CacheEntry{remoteHostID: {Name: "remote-vm"}},
	}); err != nil {
		t.Fatal(err)
	}
	outRemDefault, _, err := runRootArgs(t, "tab", "create", "--title", "RemDefault", "--kind", "webview", "--url", "https://example.org/rd", "--json")
	if err != nil {
		t.Fatalf("remote default_host tab create: %v", err)
	}
	wrap.Result = gridv2.TabMutationResp{}
	_ = json.Unmarshal([]byte(outRemDefault), &wrap)
	if wrap.Result.Page.ID != remotePage2.Page.ID {
		t.Fatalf("remote default_host tab create landed on %s, want remote selected page %s", wrap.Result.Page.ID, remotePage2.Page.ID)
	}
	if _, _, err := runRootArgs(t, "tab", "url"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("remote default_host tab url (no target) must refuse exit 2, got err=%v exit=%d", err, exitCode(err))
	}
	if _, _, err := runRootArgs(t, "term", "capture"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("remote default_host term capture (no target) must refuse exit 2, got err=%v exit=%d", err, exitCode(err))
	}
}

func TestCallerContext_TabURLAndTermCaptureUnambiguousAndDestructiveNeverInfer(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	localTS, _, localSvc, localMux, _ := startTestGridAPIServer(t)
	cfgDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", cfgDir)
	pointConfigAt(t, localTS.URL)

	_, callerTabID, callerTermID, localSock := bindRealTerminalForCallerTest(t, localSvc, localMux, "LocalPage", "LocalTerm")

	// Verified caller: `grid tab url` and `grid term capture` infer caller Tab unambiguously.
	stubCallerSeams(t, callerTermID, localSock, localSock, localSvc.Store())

	urlOut, _, err := runRootArgs(t, "tab", "url")
	if err != nil || urlOut != "https://grid.example.org/"+callerTabID+"\n" {
		t.Fatalf("verified caller tab url = (%q, %v), want https://grid.example.org/%s", urlOut, err, callerTabID)
	}

	capOut, _, err := runRootArgs(t, "term", "capture", "--json")
	if err != nil || !strings.Contains(capOut, callerTabID) {
		t.Fatalf("verified caller term capture = (%q, %v), want tab %s", capOut, err, callerTabID)
	}

	// Destructive / mutating terminal & tab verbs NEVER infer a target (even with a verified caller!).
	for _, argv := range [][]string{
		{"term", "kill"},
		{"term", "send"},
		{"term", "respawn"},
		{"term", "await"},
		{"tab", "close"},
	} {
		if _, _, err := runRootArgs(t, argv...); err == nil || exitCode(err) != exitUsage {
			t.Fatalf("destructive/explicit verb %v without target: err=%v exit=%d, want exit 2", argv, err, exitCode(err))
		}
	}

	// Unverified caller (no env / stale socket / unrelated socket) -> tab url and term capture require a target.
	stubCallerSeams(t, 0, "", localSock, localSvc.Store())
	if _, _, err := runRootArgs(t, "tab", "url"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("no-caller tab url: err=%v exit=%d, want exit 2", err, exitCode(err))
	}
	if _, _, err := runRootArgs(t, "term", "capture"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("no-caller term capture: err=%v exit=%d, want exit 2", err, exitCode(err))
	}

	// Conflicting canonical URL vs --host is rejected with exit 2 across tab & term verbs.
	otherTS, _, otherSvc, _, _ := startTestGridAPIServer(t)
	otherHostID, _ := otherSvc.HostID(t.Context())
	routeTestHTTPS(t, map[string]string{"https://other.example.org": otherTS.URL})
	if err := hosts.Save(filepath.Join(cfgDir, hosts.FileName), hosts.File{
		Hosts: []hosts.Host{{URL: "https://other.example.org", HostID: otherHostID}},
		Cache: map[string]hosts.CacheEntry{otherHostID: {Name: "other"}},
	}); err != nil {
		t.Fatal(err)
	}
	canonOnLocal := "https://grid.example.org/" + callerTabID
	for _, argv := range [][]string{
		{"tab", "url", canonOnLocal, "--host", "other"},
		{"tab", "show", canonOnLocal, "--host", "other"},
		{"tab", "resolve", canonOnLocal, "--host", "other"},
		{"tab", "close", canonOnLocal, "--host", "other"},
		{"term", "capture", canonOnLocal, "--host", "other"},
		{"term", "send", canonOnLocal, "hi", "--host", "other"},
		{"term", "kill", canonOnLocal, "--host", "other"},
		{"term", "respawn", canonOnLocal, "--host", "other"},
	} {
		if _, _, err := runRootArgs(t, argv...); err == nil || exitCode(err) != exitUsage {
			t.Fatalf("conflicting URL + --host for %v: err=%v exit=%d, want exit 2", argv, err, exitCode(err))
		}
	}
}

func TestHiddenOpCommand_ExcludedFromRootHelpButDirectlyInvocableAndTargetedHelp(t *testing.T) {
	ts, _, _, _, _ := startTestGridAPIServer(t)
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	pointConfigAt(t, ts.URL)

	// 1. Root help Available Commands excludes `op`, `grid`, and `mux`, and lists promoted `workspace`, `page`, `tab`, `term`.
	rootHelp, _, err := runRootArgs(t, "--help")
	if err != nil {
		t.Fatalf("grid --help: %v", err)
	}
	_, availSection, hasAvail := strings.Cut(rootHelp, "Available Commands:")
	if !hasAvail {
		t.Fatalf("root --help missing Available Commands section:\n%s", rootHelp)
	}
	availSection, _, _ = strings.Cut(availSection, "\n\nFlags:")
	for _, want := range []string{"workspace", "page", "tab", "term"} {
		if !strings.Contains(availSection, "\n  "+want+" ") {
			t.Errorf("root --help Available Commands missing promoted command %q:\n%s", want, availSection)
		}
	}
	for _, hiddenOrRetired := range []string{"op", "grid", "mux"} {
		if strings.Contains(availSection, "\n  "+hiddenOrRetired+" ") {
			t.Errorf("root --help Available Commands must not list %q:\n%s", hiddenOrRetired, availSection)
		}
	}

	// 2. Targeted help `grid op --help` works and explains receipt lookup.
	opHelp, _, err := runRootArgs(t, "op", "--help")
	if err != nil {
		t.Fatalf("grid op --help: %v", err)
	}
	if !strings.Contains(opHelp, "op <op_id>") || !strings.Contains(opHelp, "durable receipt") {
		t.Fatalf("unexpected `grid op --help` output:\n%s", opHelp)
	}

	// 3. Direct invocation: commit a mutation with explicit --op-id, then inspect via `grid op <op_id> [--json]`.
	const opID = "op_hidden_receipt_check_1"
	if _, _, err := runRootArgs(t, "page", "create", "--title", "OpCheck", "--kind", "webview", "--url", "https://example.org", "--op-id", opID, "--json"); err != nil {
		t.Fatalf("page create with op-id: %v", err)
	}

	opText, _, err := runRootArgs(t, "op", opID)
	if err != nil || !strings.Contains(opText, opID) || !strings.Contains(opText, "committed") {
		t.Fatalf("grid op %s = (%q, %v), want committed", opID, opText, err)
	}

	opJSON, _, err := runRootArgs(t, "op", opID, "--json", "--host", ts.URL)
	if err != nil {
		t.Fatalf("grid op %s --json --host headless: %v", opID, err)
	}
	var env struct {
		OK     bool                `json:"ok"`
		Result gridv2.OpLookupResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(opJSON), &env); err != nil || !env.OK || env.Result.OpID != opID || env.Result.Status != gridv2.OpStatusCommitted {
		t.Fatalf("unexpected grid op --json envelope: %s (%v)", opJSON, err)
	}

	// Unknown op_id returns status=unknown; malformed op_id fails exit 2.
	unkOut, _, err := runRootArgs(t, "op", "op_does_not_exist_99", "--json")
	if err != nil || !strings.Contains(unkOut, `"unknown"`) {
		t.Fatalf("grid op unknown = (%q, %v)", unkOut, err)
	}
	if _, _, err := runRootArgs(t, "op", "bad op/id"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("invalid op_id: err=%v exit=%d, want exit 2", err, exitCode(err))
	}
}
