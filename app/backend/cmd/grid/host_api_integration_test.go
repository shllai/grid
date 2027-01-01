package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gmux"
	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/mcp"
	"grid/internal/riff"
	"grid/internal/tmux"
)

func TestHostAPI_StandaloneRemoteCLIWithoutLocalDaemonGmuxOrTmux(t *testing.T) {
	gmuxdBin, err := exec.LookPath("gmuxd")
	if err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	// Remote headless gridd host (carries its own gmuxd binary path so clearing
	// the client's PATH below accurately models a standalone client machine).
	muxDir, err := os.MkdirTemp("", "cli-remote-vm-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	remoteStore := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "remote-vm-host",
		CanonicalOrigin: "https://vm-prod.example.org",
	})
	t.Cleanup(func() { _ = remoteStore.Close() })
	remoteMux := gridpages.NewMuxManager(muxDir, gmuxdBin)
	t.Cleanup(func() { remoteMux.StopForTest() })
	remoteRouter, remoteSrv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"remote-vm-host",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	remoteSvc := gridpages.NewService(remoteStore, remoteMux, gridpages.ServiceOptions{
		Viewers: remoteSrv.GmuxViewers().GridV2Lookup(),
	})
	remoteSrv.SetGridService(remoteSvc)
	remoteTS := httptest.NewServer(remoteRouter)
	t.Cleanup(remoteTS.Close)

	// Simulate standalone client machine: empty PATH (no gmuxd, no tmux, no wt),
	// no local server, isolated HOME / GRID_CONFIG_DIR / XDG_STATE_HOME.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TMUX", "")
	origTMUX := tmux.OriginalTMUX
	tmux.OriginalTMUX = ""
	t.Cleanup(func() { tmux.OriginalTMUX = origTMUX })
	pointConfigAt(t, closedMCPHost(t))

	routeTestHTTPS(t, map[string]string{
		"https://vm-prod.example.org": remoteTS.URL,
	})

	// 1. Register remote VM (verified host_id), set default, inspect default.
	if _, _, err := runRootArgs(t, "hosts", "add", "https://vm-prod.example.org", "--json"); err != nil {
		t.Fatalf("hosts add: %v", err)
	}
	remoteHostID, err := remoteSvc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", remoteHostID, "--json"); err != nil {
		t.Fatalf("hosts default set: %v", err)
	}
	defOut, _, err := runRootArgs(t, "hosts", "default")
	if err != nil || !strings.Contains(defOut, remoteHostID) {
		t.Fatalf("hosts default inspect = (%q, %v)", defOut, err)
	}

	// 2. Operate remote host Workspace end-to-end with no --host flag.
	wsOut, _, err := runRootArgs(t, "grid", "workspace", "show", "--json")
	if err != nil {
		t.Fatalf("workspace show: %v (%s)", err, wsOut)
	}
	var wsEnv struct {
		Result gridv2.ReconciledWorkspace `json:"result"`
	}
	if err := json.Unmarshal([]byte(wsOut), &wsEnv); err != nil {
		t.Fatal(err)
	}
	if wsEnv.Result.Workspace == nil || gridv2.ValidateHostID(wsEnv.Result.Workspace.HostID) != nil {
		t.Fatalf("unexpected host workspace: %+v", wsEnv.Result)
	}

	// Create terminal Page + Tab on remote host.
	pgOut, _, err := runRootArgs(t, "grid", "page", "create", "--title", "Prod", "--tab-title", "worker", "--kind", "terminal", "--cwd", t.TempDir(), "--cmd", "/bin/sh", "--json")
	if err != nil {
		t.Fatalf("page create: %v (%s)", err, pgOut)
	}
	var pgEnv struct {
		Result gridv2.CreatePageResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(pgOut), &pgEnv); err != nil {
		t.Fatal(err)
	}
	tab := pgEnv.Result.Tab
	if gridv2.ValidatePageID(pgEnv.Result.Page.ID) != nil || gridv2.ValidateTabID(tab.ID) != nil {
		t.Fatalf("invalid Grid Pages IDs: page=%q tab=%q", pgEnv.Result.Page.ID, tab.ID)
	}
	wantCanon := "https://vm-prod.example.org/" + tab.ID
	if tab.CanonicalURL != wantCanon {
		t.Fatalf("canonical_url = %q, want %q", tab.CanonicalURL, wantCanon)
	}

	// Address resolution + terminal control on remote VM.
	resOut, _, err := runRootArgs(t, "grid", "resolve", tab.ID, "--json")
	if err != nil || !strings.Contains(resOut, wantCanon) {
		t.Fatalf("grid resolve = %q, err=%v", resOut, err)
	}
	if _, _, err := runRootArgs(t, "mux", "send", tab.ID, "echo STANDALONE_OK"); err != nil {
		t.Fatalf("mux send: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		capOut, _, cerr := runRootArgs(t, "mux", "capture", tab.ID, "--raw")
		if cerr == nil && strings.Contains(capOut, "STANDALONE_OK") {
			found = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !found {
		t.Fatal("mux capture never observed STANDALONE_OK")
	}

	// Explicit close terminates and retires Tab ID durably (no undo/closed history).
	if _, _, err := runRootArgs(t, "grid", "tab", "close", tab.ID, "--confirm-active-work", "--json"); err != nil {
		t.Fatalf("tab close: %v", err)
	}
	docNow, err := remoteSvc.Store().ReadWorkspace(t.Context())
	if err != nil || len(docNow.Tabs) != 0 {
		t.Fatalf("expected 0 tabs after explicit close, got %v (err=%v)", docNow.Tabs, err)
	}
	retired, err := remoteSvc.Store().IsIDRetired(t.Context(), gridv2.PublicIDTab, tab.ID)
	if err != nil || !retired {
		t.Fatalf("expected %s durably retired: (%v, %v)", tab.ID, retired, err)
	}

	// Clear default host.
	if _, _, err := runRootArgs(t, "hosts", "default", "--clear", "--json"); err != nil {
		t.Fatalf("hosts default --clear: %v", err)
	}
}

func TestHostAPI_TwoHostsAndLocalServerPrecedenceAndFailClosed(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", cfgDir)

	localTS, _, localSvc, _, _ := startTestGridAPIServer(t)
	liveTS, _, liveSvc, _, _ := startTestGridAPIServer(t)
	deadURL := closedMCPHost(t)
	pointConfigAt(t, localTS.URL)

	liveHostID, err := liveSvc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const deadHostID = "host_dddddddddddd"
	routeTestHTTPS(t, map[string]string{
		"https://vm-dead.tail1234.ts.net": deadURL,
		"https://vm-live.tail1234.ts.net": liveTS.URL,
	})
	if err := hosts.Save(filepath.Join(cfgDir, hosts.FileName), hosts.File{
		DefaultHost: deadHostID,
		Hosts: []hosts.Host{
			{URL: "https://vm-dead.tail1234.ts.net", HostID: deadHostID},
			{URL: "https://vm-live.tail1234.ts.net", HostID: liveHostID},
		},
		Cache: map[string]hosts.CacheEntry{
			deadHostID: {Name: "vm-dead"},
			liveHostID: {Name: "vm-live"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Default host unreachable -> fails closed naming vm-dead + remedy, zero local mutation!
	out, stderr, err := runRootArgs(t, "grid", "page", "create", "--title", "ShouldFail", "--kind", "webview", "--url", "https://example.org", "--json")
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("expected fail-closed exit 1, got err=%v out=%q stderr=%q", err, out, stderr)
	}
	if !strings.Contains(out, "vm-dead") || !strings.Contains(out, "grid hosts default --clear") {
		t.Fatalf("error missing selected host or remedy: %s", out)
	}
	if doc, _ := localSvc.Store().ReadWorkspace(t.Context()); len(doc.PageOrder) != 0 {
		t.Fatalf("unreachable default leaked mutation to local server: %v", doc.PageOrder)
	}

	// 2. Explicit --host vm-live overrides unreachable default_host vm-dead.
	if _, _, err := runRootArgs(t, "grid", "page", "create", "--title", "LivePage", "--kind", "webview", "--url", "https://example.org", "--host", "vm-live", "--json"); err != nil {
		t.Fatalf("--host override failed: %v", err)
	}
	if doc, _ := liveSvc.Store().ReadWorkspace(t.Context()); len(doc.PageOrder) != 1 {
		t.Fatalf("expected 1 page on vm-live, got %v", doc.PageOrder)
	}
	if doc, _ := localSvc.Store().ReadWorkspace(t.Context()); len(doc.PageOrder) != 0 {
		t.Fatalf("expected 0 pages on local server, got %v", doc.PageOrder)
	}

	// 3. Clearing default_host restores local targeting.
	if _, _, err := runRootArgs(t, "hosts", "default", "--clear"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "grid", "page", "create", "--title", "LocalPage", "--kind", "webview", "--url", "https://example.org", "--json"); err != nil {
		t.Fatalf("local target after clear failed: %v", err)
	}
	if doc, _ := localSvc.Store().ReadWorkspace(t.Context()); len(doc.PageOrder) != 1 {
		t.Fatalf("expected 1 page on local server, got %v", doc.PageOrder)
	}
}

func TestHostAPI_AuthenticatedRemoteTargetAndCompatibilityNegotiation(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)

	const secret = "tok-remote-auth-999"
	authTS, authSrv, authSvc, _, _ := startTestGridAPIServer(t)
	authSrv.SetAPIToken(secret)
	routeTestHTTPS(t, map[string]string{
		"https://vm-auth.tail1234.ts.net": authTS.URL,
	})

	if _, _, err := runRootArgs(t, "hosts", "add", "https://vm-auth.tail1234.ts.net"); err != nil {
		t.Fatalf("hosts add on auth server (/api/health open) failed: %v", err)
	}
	authHostID, err := authSvc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	// Missing token -> fails closed 401 before mutation, never leaks secret.
	t.Setenv(gridclient.EnvAPIToken, "")
	outUnauth, _, err := runRootArgs(t, "grid", "page", "create", "--title", "Blocked", "--kind", "webview", "--url", "https://example.org", "--host", authHostID, "--json")
	if err == nil || exitCode(err) != 1 || !strings.Contains(outUnauth, "vm-auth") || !strings.Contains(outUnauth, "GRID_API_TOKEN") {
		t.Fatalf("expected auth failure naming vm-auth & GRID_API_TOKEN, got err=%v out=%s", err, outUnauth)
	}
	if doc, _ := authSvc.Store().ReadWorkspace(t.Context()); len(doc.PageOrder) != 0 {
		t.Fatalf("unauthenticated request mutated store: %v", doc.PageOrder)
	}

	// Matching token -> succeeds, and hosts.yaml remains credential-free.
	t.Setenv(gridclient.EnvAPIToken, secret)
	if _, _, err := runRootArgs(t, "grid", "page", "create", "--title", "AuthedPage", "--kind", "webview", "--url", "https://example.org", "--host", authHostID, "--json"); err != nil {
		t.Fatalf("authenticated create failed: %v", err)
	}
	rawHosts, _ := os.ReadFile(filepath.Join(configDir, hosts.FileName))
	if strings.Contains(string(rawHosts), secret) {
		t.Fatalf("hosts.yaml leaked token!")
	}

	// Legacy v1 server (api 1..1) is rejected fail-closed BEFORE mutation!
	incompatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    map[string]any{"current": 1, "min": 1, "max": 1, "header": "X-Grid-Api-Version"},
			})
			return
		}
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(gridv2.APIError{
			Code:  gridv2.ErrCodeIncompatibleAPIVersion,
			Error: "incompatible client API version",
		})
	}))
	defer incompatSrv.Close()

	out426, _, err := runRootArgs(t, "grid", "page", "create", "--title", "W426", "--kind", "webview", "--url", "https://example.org", "--host", incompatSrv.URL, "--json")
	if err == nil || exitCode(err) != 1 || !strings.Contains(out426, "incompatible") {
		t.Fatalf("expected 426 fail-closed error, got err=%v out=%s", err, out426)
	}
}

func TestHostAPI_OwnershipOneWorkerRiffSendNeverReplayAndMCPIsolation(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	t.Setenv("TMUX", "")
	origTMUX := tmux.OriginalTMUX
	tmux.OriginalTMUX = ""
	t.Cleanup(func() { tmux.OriginalTMUX = origTMUX })

	ts, srv, svc, _, _ := startTestGridAPIServer(t)
	wsDoc, err := svc.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	repo := initTestGitRepo(t)
	wtPath := t.TempDir()
	var spawnCalls atomic.Int32
	srv.SetRiffGridSpawnFn(func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error) {
		spawnCalls.Add(1)
		time.Sleep(140 * time.Millisecond)
		opts.WtCreateFn = func(context.Context, riff.GridOptions) (string, string, error) {
			return wtPath, "feat/proof", nil
		}
		return riff.SpawnGrid(ctx, opts)
	})

	// 1. Retried/timed-out riff launch produces exactly ONE worker.
	origTimeout := gridClientTimeoutFn
	gridClientTimeoutFn = func() time.Duration { return 55 * time.Millisecond }
	riffOut, _, err := runRootArgs(t, "riff", "--host", ts.URL, "--cmd", "/bin/sh", "--repo", repo, "--json")
	gridClientTimeoutFn = origTimeout
	if err != nil || spawnCalls.Load() != 1 {
		t.Fatalf("riff timeout reconciliation err=%v spawnCalls=%d out=%s", err, spawnCalls.Load(), riffOut)
	}
	var riffEnv struct {
		Result riff.GridResult `json:"result"`
	}
	_ = json.Unmarshal([]byte(riffOut), &riffEnv)
	tabID := riffEnv.Result.TabID

	// 2. Ownership reporting via GmuxViewers() on reconciled Tab + numeric target rejection.
	srv.GmuxViewers().Upsert(api.GmuxViewer{
		ClientID: "desktop-owner-9",
		TargetID: tabID,
		IsOwner:  true,
		Priority: gmux.PriorityHigh,
	})
	tabShowOut, _, err := runRootArgs(t, "grid", "tab", "show", tabID, "--host", ts.URL, "--json")
	if err != nil || !strings.Contains(tabShowOut, "desktop-owner-9") {
		t.Fatalf("tab show ownership = %q, err=%v", tabShowOut, err)
	}
	if _, _, err := runRootArgs(t, "mux", "send", "1", "echo NUMERIC", "--host", ts.URL); err == nil {
		t.Fatal("expected numeric target error on mux send")
	}

	// 3. Terminal send NEVER replays on ambiguous timeout.
	var sendHits atomic.Int32
	slowSendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		if r.URL.Path == gridv2.PathTerminalsSend {
			sendHits.Add(1)
			time.Sleep(150 * time.Millisecond)
		}
	}))
	defer slowSendSrv.Close()

	gridClientTimeoutFn = func() time.Duration { return 50 * time.Millisecond }
	sendErrOut, _, sendErr := runRootArgs(t, "mux", "send", tabID, "echo NO_REPLAY", "--host", slowSendSrv.URL, "--json")
	gridClientTimeoutFn = origTimeout
	if sendErr == nil || sendHits.Load() != 1 || !strings.Contains(sendErrOut, "never auto-replayed") {
		t.Fatalf("expected 1 send hit + never auto-replayed error, got err=%v hits=%d out=%s", sendErr, sendHits.Load(), sendErrOut)
	}

	// 4. MCP isolation with default_host set: tool child ignores default_host & explicit mcp tools stays local.
	var remoteHits atomic.Int32
	deadRemote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer deadRemote.Close()
	const remoteDefID = "host_eeeeeeeeeeee"
	routeTestHTTPS(t, map[string]string{
		"https://remote-def.tail1234.ts.net": deadRemote.URL,
	})
	hPath, err := hostsPathFn()
	if err != nil {
		t.Fatal(err)
	}
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: remoteDefID,
		Hosts:       []hosts.Host{{URL: "https://remote-def.tail1234.ts.net", HostID: remoteDefID}},
		Cache:       map[string]hosts.CacheEntry{remoteDefID: {Name: "remote-def"}},
	}); err != nil {
		t.Fatal(err)
	}
	pointConfigAt(t, ts.URL)

	outChild := (inProcessMCPRunner{}).Run(t.Context(), []string{"grid", "workspace", "show", "--json"}, "", mcp.ToolTimeoutCap)
	if outChild.ExitCode != 0 || remoteHits.Load() != 0 || !strings.Contains(string(outChild.Stdout), wsDoc.HostID) {
		t.Fatalf("MCP child grid workspace show = exit %d remoteHits=%d stdout=%s stderr=%s", outChild.ExitCode, remoteHits.Load(), outChild.Stdout, outChild.Stderr)
	}
	outChildHost := (inProcessMCPRunner{}).Run(t.Context(), []string{"mux", "panes", "--host", "remote-def", "--json"}, "", mcp.ToolTimeoutCap)
	if outChildHost.ExitCode != exitUsage || remoteHits.Load() != 0 {
		t.Fatalf("MCP child --host exit=%d remoteHits=%d", outChildHost.ExitCode, remoteHits.Load())
	}

	// Explicit mcp tools without --host hits local /mcp, NOT default_host, and exposes new Grid Pages tools.
	mcpLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mcpRouter, mcpSrv := api.NewTestRouterAndServer(mcpLogger, nil, nil, "mcp-local")
	mcpHandler, err := mcp.New(mcp.Config{Root: newRootCmd(), Runner: inProcessMCPRunner{}, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	mcpSrv.SetMCPHandler(mcpHandler.HTTPHandler(mcp.OriginPolicy{}, mcpLogger))
	mcpTS := httptest.NewServer(mcpRouter)
	defer mcpTS.Close()
	pointConfigAt(t, mcpTS.URL)

	toolsOut, _, err := runRootArgs(t, "mcp", "tools", "--json")
	if err != nil || remoteHits.Load() != 0 || !strings.Contains(toolsOut, `"grid_workspace"`) || !strings.Contains(toolsOut, `"grid_tab_move"`) {
		t.Fatalf("explicit local mcp tools = (%q, %v) remoteHits=%d", toolsOut, err, remoteHits.Load())
	}
}
