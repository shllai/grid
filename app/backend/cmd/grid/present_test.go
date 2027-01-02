package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"grid/api"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/present"
)

func startPresentTestServer(t *testing.T) (*httptest.Server, *gridpages.Service, string, string) {
	t.Helper()
	dir := t.TempDir()
	store := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{
		DefaultName: "present-test-host",
	})
	t.Cleanup(func() { _ = store.Close() })
	ws, err := store.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}

	router, srv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"present-test-host",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{})
	srv.SetGridService(svc)
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return ts, svc, dir, ws.HostID
}

func runPresentCLI(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	origHostsPath := hostsPathFn
	hostsPathFn = func() (string, error) { return filepath.Join(t.TempDir(), "hosts.yaml"), nil }
	t.Cleanup(func() { hostsPathFn = origHostsPath })

	root := newRootCmd()
	var outBuf, errBuf bytes.Buffer
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	root.SetArgs(args)
	err = root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func stubPresentEnv(t *testing.T, origin string) {
	t.Helper()
	u := strings.TrimPrefix(origin, "http://")
	host, port, _ := strings.Cut(u, ":")
	t.Setenv("GRID_HOST", host)
	t.Setenv("GRID_PORT", port)
	origNow := presentNowFn
	presentNowFn = func() int64 { return 1700000000 }
	t.Cleanup(func() { presentNowFn = origNow })
}

func TestPresentFileDirPortAndURL(t *testing.T) {
	ts, svc, _, hostID := startPresentTestServer(t)
	stubPresentEnv(t, ts.URL)

	origProbe := presentProbeFn
	presentProbeFn = func(context.Context, int) error { return nil }
	t.Cleanup(func() { presentProbeFn = origProbe })

	// Seed an initial Page so implicit placement has a target Page.
	pgResp, err := svc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Seed", Webview: &gridv2.WebviewTabSpec{URL: "https://seed.example"}},
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}

	// 1. Present a local HTML file — attaches webview Tab with PresentRoot and
	// serves the file live over GET /present/<host_id>/<hash>/<file>.
	fileDir := t.TempDir()
	htmlPath := filepath.Join(fileDir, "report.html")
	if err := os.WriteFile(htmlPath, []byte("<html>report-body</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runPresentCLI(t, "present", htmlPath)
	if err != nil {
		t.Fatalf("present file: %v (stderr=%s)", err, stderr)
	}
	gotURL := strings.TrimSpace(stdout)
	wantPrefix := "/present/" + hostID + "/" + present.RootHash(fileDir) + "/report.html?v=1700000000"
	if gotURL != wantPrefix {
		t.Fatalf("present file stdout = %q, want %q", gotURL, wantPrefix)
	}
	// Verify the live /present/* HTTP route serves the file using PresentRoot!
	httpResp, err := http.Get(ts.URL + gotURL)
	if err != nil {
		t.Fatalf("GET %s: %v", gotURL, err)
	}
	body, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK || !strings.Contains(string(body), "report-body") {
		t.Fatalf("GET /present/* = %d %q, want 200 report-body", httpResp.StatusCode, string(body))
	}

	// 2. Re-presenting the exact same file on the same Page reuses the webview Tab
	// idempotently instead of creating a duplicate.
	stdout, stderr, err = runPresentCLI(t, "present", htmlPath, "--json")
	if err != nil {
		t.Fatalf("re-present file --json: %v (stderr=%s)", err, stderr)
	}
	var env struct {
		OK     bool           `json:"ok"`
		Result presentReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode present JSON: %v (raw=%s)", err, stdout)
	}
	if !env.OK || !env.Result.Reused || env.Result.PageID != pgResp.Page.ID || env.Result.HostID != hostID {
		t.Fatalf("unexpected re-present receipt: %+v", env)
	}

	// 3. Present a local port (:5173) -> /proxy/5173/
	stdout, stderr, err = runPresentCLI(t, "present", ":5173")
	if err != nil {
		t.Fatalf("present :5173: %v (stderr=%s)", err, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "/proxy/5173/" {
		t.Fatalf("present :5173 stdout = %q, want /proxy/5173/", got)
	}

	// 4. Present an external URL with --solo -> creates a new Page, never reuses Work.
	stdout, stderr, err = runPresentCLI(t, "present", "https://example.com/docs", "--solo", "--title", "Docs", "--json")
	if err != nil {
		t.Fatalf("present --solo: %v (stderr=%s)", err, stderr)
	}
	env = struct {
		OK     bool           `json:"ok"`
		Result presentReceipt `json:"result"`
	}{}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode solo JSON: %v", err)
	}
	if !env.OK || env.Result.Reused || env.Result.PageID == pgResp.Page.ID || env.Result.URL != "https://example.com/docs" {
		t.Fatalf("unexpected solo receipt: %+v", env)
	}

	// 5. --notify sends Web Push (fail-silent) with default message.
	var notifyMsg, notifyLink string
	origNotify := presentNotifyFn
	presentNotifyFn = func(_ context.Context, _, msg, link string) bool {
		notifyMsg, notifyLink = msg, link
		return true
	}
	t.Cleanup(func() { presentNotifyFn = origNotify })

	if _, stderr, err = runPresentCLI(t, "present", "https://notify.example", "--notify"); err != nil {
		t.Fatalf("present --notify: %v (stderr=%s)", err, stderr)
	}
	if notifyMsg != "presenting notify.example" || !strings.HasPrefix(notifyLink, "/tab_") {
		t.Fatalf("notify = (%q, %q), want (presenting notify.example, /tab_...)", notifyMsg, notifyLink)
	}
}

func TestPresentPlacementCallerPageAndCrossHostIsolation(t *testing.T) {
	// Local host has 2 Pages: Page A (selected) and Page B (caller's live terminal Tab).
	localTS, _, localSvc, localMux, _ := startTestGridAPIServer(t)
	stubPresentEnv(t, localTS.URL)

	pageA, err := localSvc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Page A",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "A", Webview: &gridv2.WebviewTabSpec{URL: "https://a.example"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pageBID, _, termID, sockPath := bindRealTerminalForCallerTest(t, localSvc, localMux, "Page B", "Caller")

	// Select Page A so SelectedPageID != caller Page B!
	wsDoc, err := localSvc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localSvc.Select(t.Context(), gridv2.SelectReq{
		ExpectedRev: wsDoc.Rev,
		PageID:      pageA.Page.ID,
		TabID:       pageA.Tab.ID,
	}); err != nil {
		t.Fatal(err)
	}

	stubCallerSeams(t, termID, sockPath, sockPath, localSvc.Store())

	// 1. Implicit local present lands on caller Page B (NOT selected Page A).
	stdout, stderr, err := runPresentCLI(t, "present", "https://caller-page.example", "--json")
	if err != nil {
		t.Fatalf("local present: %v (stderr=%s)", err, stderr)
	}
	var env struct {
		OK     bool           `json:"ok"`
		Result presentReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode local JSON: %v", err)
	}
	if env.Result.PageID != pageBID {
		t.Fatalf("implicit local present PageID = %q, want caller Page %q", env.Result.PageID, pageBID)
	}

	// 2. Explicit --page Page A overrides caller Page B.
	stdout, stderr, err = runPresentCLI(t, "present", "https://explicit-page.example", "--page", pageA.Page.ID, "--json")
	if err != nil {
		t.Fatalf("explicit --page present: %v (stderr=%s)", err, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode explicit JSON: %v", err)
	}
	if env.Result.PageID != pageA.Page.ID {
		t.Fatalf("explicit --page PageID = %q, want %q", env.Result.PageID, pageA.Page.ID)
	}

	// 3. Remote --host target NEVER leaks local caller Page B across hosts!
	remoteTS, remoteSvc, _, remoteHostID := startPresentTestServer(t)
	remotePage, err := remoteSvc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Remote Page",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "R", Webview: &gridv2.WebviewTabSpec{URL: "https://r.example"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err = runPresentCLI(t, "present", "https://remote-target.example", "--host", remoteTS.URL, "--json")
	if err != nil {
		t.Fatalf("remote --host present: %v (stderr=%s)", err, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode remote JSON: %v", err)
	}
	if env.Result.HostID != remoteHostID || env.Result.PageID != remotePage.Page.ID {
		t.Fatalf("remote present landed on (%q, %q), want (%q, %q)", env.Result.HostID, env.Result.PageID, remoteHostID, remotePage.Page.ID)
	}
}

func TestPresentOpenRefusesUnsafeSchemes(t *testing.T) {
	origExec := browseExec
	browseExec = func(string, []string, []string) error {
		t.Fatal("unsafe scheme must never reach platform opener")
		return nil
	}
	t.Cleanup(func() { browseExec = origExec })

	for _, args := range [][]string{
		{"present", "open", "javascript:alert(1)"},
		{"present", "open", " \tJaVa\nScRiPt:alert(1)"},
		{"present", "open", "data:text/html,<h1>x</h1>"},
		{"present", "open", "-a", "Safari", "javascript:alert(1)"},
	} {
		if _, _, err := runPresentCLI(t, args...); err == nil {
			t.Errorf("present open %v succeeded, want scheme refusal", args)
		}
	}
}

func TestPresentOpenInVerifiedTerminalAndFallback(t *testing.T) {
	ts, _, svc, muxMgr, _ := startTestGridAPIServer(t)
	stubPresentEnv(t, ts.URL)

	pageID, _, termID, sockPath := bindRealTerminalForCallerTest(t, svc, muxMgr, "Work", "Shell")

	// 1. Inside a verified Grid terminal -> attaches webview Tab on caller Page!
	stubCallerSeams(t, termID, sockPath, sockPath, svc.Store())

	var execCalled bool
	origExec := browseExec
	browseExec = func(string, []string, []string) error {
		execCalled = true
		return nil
	}
	t.Cleanup(func() { browseExec = origExec })

	if _, stderr, err := runPresentCLI(t, "present", "open", "https://opened-in-grid.example/path"); err != nil {
		t.Fatalf("present open in verified terminal: %v (stderr=%s)", err, stderr)
	}
	if execCalled {
		t.Fatal("present open unexpectedly fell back to platform opener inside verified terminal")
	}
	ws, err := svc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	foundWeb := false
	for _, tab := range ws.Tabs {
		if tab.Kind == gridv2.TabWebview && tab.PageID == pageID && tab.Webview != nil && tab.Webview.URL == "https://opened-in-grid.example/path" {
			foundWeb = true
		}
	}
	if !foundWeb {
		t.Fatalf("webview Tab not created on caller Page %s; tabs=%+v", pageID, ws.Tabs)
	}

	// 2. Outside a Grid terminal -> falls back to platform opener with BROWSER stripped.
	stubCallerSeams(t, 0, "", sockPath, svc.Store())
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := rkShimsDir(home)
	moved := t.TempDir()
	realDir := t.TempDir()
	writeStub(t, dir, xdgOpenName, browserShimScript("/bin/grid", xdgOpenMarker, false), 0o755)
	writeStub(t, moved, xdgOpenName, browserShimScript("/bin/grid", browserMarker, false), 0o755)
	realXdg := writeStub(t, realDir, xdgOpenName, "#!/bin/sh\n", 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+moved+string(os.PathListSeparator)+realDir)
	t.Setenv("BROWSER", browserShimName)

	var gotPath string
	var gotArgv, gotEnv []string
	browseExec = func(path string, argv, env []string) error {
		gotPath, gotArgv, gotEnv = path, argv, env
		return nil
	}

	if _, _, err := runPresentCLI(t, "present", "open", "https://fallback.example"); err != nil {
		t.Fatalf("present open fallback: %v", err)
	}
	wantPath := realXdg
	if runtime.GOOS == "darwin" {
		wantPath = macOpener
	}
	if gotPath != wantPath || !slices.Equal(gotArgv, []string{wantPath, "https://fallback.example"}) {
		t.Fatalf("fallback exec = (%q, %v), want (%q, [%q https://fallback.example])", gotPath, gotArgv, wantPath, wantPath)
	}
	if slices.Contains(gotEnv, "BROWSER="+browserShimName) {
		t.Fatalf("fallback env still contains BROWSER=%s", browserShimName)
	}

	// 3. Multi-arg / flag browser invocation passes straight through to platform opener.
	gotPath, gotArgv = "", nil
	stubCallerSeams(t, termID, sockPath, sockPath, svc.Store())
	if _, _, err := runPresentCLI(t, "present", "open", "--new-window", "https://multi.example"); err != nil {
		t.Fatalf("present open multi-arg: %v", err)
	}
	if !slices.Equal(gotArgv, []string{wantPath, "--new-window", "https://multi.example"}) {
		t.Fatalf("multi-arg fallback = %v, want [%s --new-window https://multi.example]", gotArgv, wantPath)
	}
}

func TestPresentOpenErrorPropagates(t *testing.T) {
	stubCallerContext(t, "", "", "", "")
	origExec := browseExec
	browseExec = func(string, []string, []string) error { return errors.New("exec boom") }
	t.Cleanup(func() { browseExec = origExec })
	if runtime.GOOS != "darwin" {
		realDir := t.TempDir()
		writeStub(t, realDir, xdgOpenName, "#!/bin/sh\n", 0o755)
		t.Setenv("PATH", realDir)
	}
	if _, _, err := runPresentCLI(t, "present", "open", "https://example.com"); err == nil || !strings.Contains(err.Error(), "exec boom") {
		t.Fatalf("present open error = %v, want exec boom", err)
	}
}
