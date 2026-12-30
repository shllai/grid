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
	"grid/internal/gridstore"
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
	remoteStore := gridstore.NewStore(t.TempDir())
	t.Cleanup(func() { _ = remoteStore.Close() })
	remoteMux := gridstore.NewMuxManager(muxDir, gmuxdBin)
	remoteRouter, remoteSrv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"remote-vm-host",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	remoteSvc := gridstore.NewService(remoteStore, remoteMux, gridstore.ServiceOptions{
		Viewers: apiViewerAdapter{srv: remoteSrv},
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

	// 1. Register remote VM, set default, inspect default.
	if _, _, err := runRootArgs(t, "hosts", "add", remoteTS.URL, "--name", "vm-prod", "--json"); err != nil {
		t.Fatalf("hosts add: %v", err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", "vm-prod", "--json"); err != nil {
		t.Fatalf("hosts default set: %v", err)
	}
	defOut, _, err := runRootArgs(t, "hosts", "default")
	if err != nil || !strings.Contains(defOut, "vm-prod") {
		t.Fatalf("hosts default inspect = (%q, %v)", defOut, err)
	}

	// 2. Operate remote workspace end-to-end with no --host flag.
	wsOut, _, err := runRootArgs(t, "grid", "workspace", "create", "prod-ws", "--name", "Prod", "--ephemeral", "--json")
	if err != nil {
		t.Fatalf("workspace create: %v (%s)", err, wsOut)
	}
	var wsEnv struct {
		Result struct {
			Host      gridstore.HostDoc      `json:"host"`
			Workspace gridstore.WorkspaceDoc `json:"workspace"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(wsOut), &wsEnv); err != nil {
		t.Fatal(err)
	}
	ws := wsEnv.Result.Workspace
	t.Cleanup(func() { remoteMux.StopForTest(ws.ID) })
	if !strings.HasPrefix(ws.ID, gridstore.PrefixWorkspace) || ws.MuxID != ws.ID {
		t.Fatalf("unexpected workspace IDs: id=%q mux=%q", ws.ID, ws.MuxID)
	}

	// Verify consistent host_* ID via /api/health.
	healthOut, _, err := runRootArgs(t, "grid", "host", "--json")
	if err != nil || !strings.Contains(healthOut, ws.ID) {
		t.Fatalf("grid host = %q, err=%v", healthOut, err)
	}

	// Create terminal tab on remote host.
	tabOut, _, err := runRootArgs(t, "grid", "tab", "create", "prod-ws", "--title", "worker", "--kind", "terminal", "--cwd", t.TempDir(), "--cmd", "/bin/sh", "--json")
	if err != nil {
		t.Fatalf("tab create: %v (%s)", err, tabOut)
	}
	var tabEnv struct {
		Result struct {
			Workspace gridstore.WorkspaceDoc `json:"workspace"`
			Tab       gridstore.Tab          `json:"tab"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(tabOut), &tabEnv)
	tab := tabEnv.Result.Tab
	sfcID := gridstore.DFSSurfaces(tab.Layout)[0]
	resID := tabEnv.Result.Workspace.Surfaces[sfcID].ResourceID
	if !strings.HasPrefix(tab.ID, gridstore.PrefixTab) ||
		!strings.HasPrefix(tab.FocusedStackID, gridstore.PrefixStack) ||
		!strings.HasPrefix(sfcID, gridstore.PrefixSurface) ||
		!strings.HasPrefix(resID, gridstore.PrefixResource) {
		t.Fatalf("inconsistent Grid IDs: tab=%q stk=%q sfc=%q res=%q", tab.ID, tab.FocusedStackID, sfcID, resID)
	}

	// Address resolution + terminal control on remote VM.
	resOut, _, err := runRootArgs(t, "grid", "resolve", "prod-ws/"+tab.ID+"#tty", "--json")
	if err != nil || !strings.Contains(resOut, sfcID) {
		t.Fatalf("grid resolve = %q, err=%v", resOut, err)
	}
	if _, _, err := runRootArgs(t, "mux", "send", sfcID, "echo STANDALONE_OK"); err != nil {
		t.Fatalf("mux send: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		capOut, _, cerr := runRootArgs(t, "mux", "capture", sfcID, "--raw")
		if cerr == nil && strings.Contains(capOut, "STANDALONE_OK") {
			found = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !found {
		t.Fatal("mux capture never observed STANDALONE_OK")
	}

	// Undo history: close tab -> closed list -> reopen -> tab restored.
	if _, _, err := runRootArgs(t, "grid", "tab", "close", "prod-ws", tab.ID, "--mode", "terminate", "--json"); err != nil {
		t.Fatalf("tab close: %v", err)
	}
	closedOut, _, err := runRootArgs(t, "grid", "closed", "list", "prod-ws", "--json")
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
	if _, _, err := runRootArgs(t, "grid", "closed", "reopen", "prod-ws", closedEnv.Result.Entries[0].ID, "--json"); err != nil {
		t.Fatalf("closed reopen: %v", err)
	}
	docNow, err := remoteSvc.Store().ReadWorkspace(ws.ID)
	if err != nil || len(docNow.TabOrder) != 1 {
		t.Fatalf("expected reopened tab in remote workspace, got %v (err=%v)", docNow.TabOrder, err)
	}

	// Clear default host.
	if _, _, err := runRootArgs(t, "hosts", "default", "--clear", "--json"); err != nil {
		t.Fatalf("hosts default --clear: %v", err)
	}
}

func TestHostAPI_TwoHostsAndLocalServerPrecedenceAndFailClosed(t *testing.T) {
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())

	// Local running server + two remote hosts (vm-dead unreachable, vm-live reachable).
	localTS, _, localSvc, _, _ := startTestGridAPIServer(t)
	liveTS, _, liveSvc, _, _ := startTestGridAPIServer(t)
	deadURL := closedMCPHost(t)
	pointConfigAt(t, localTS.URL)

	if _, _, err := runRootArgs(t, "hosts", "add", deadURL, "--name", "vm-dead", "--no-probe"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "hosts", "add", liveTS.URL, "--name", "vm-live", "--no-probe"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", "vm-dead"); err != nil {
		t.Fatal(err)
	}

	// 1. Default host unreachable -> fails closed naming vm-dead + remedy, zero local mutation!
	out, stderr, err := runRootArgs(t, "grid", "workspace", "create", "should-fail", "--json")
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("expected fail-closed exit 1, got err=%v out=%q stderr=%q", err, out, stderr)
	}
	if !strings.Contains(out, "vm-dead") || !strings.Contains(out, "grid hosts default --clear") {
		t.Fatalf("error missing selected host or remedy: %s", out)
	}
	if ids, _ := localSvc.Store().ListWorkspaceIDs(); len(ids) != 0 {
		t.Fatalf("unreachable default leaked mutation to local server: %v", ids)
	}

	// 2. Explicit --host vm-live overrides unreachable default_host vm-dead.
	if _, _, err := runRootArgs(t, "grid", "workspace", "create", "live-ws", "--host", "vm-live", "--json"); err != nil {
		t.Fatalf("--host override failed: %v", err)
	}
	if ids, _ := liveSvc.Store().ListWorkspaceIDs(); len(ids) != 1 {
		t.Fatalf("expected 1 workspace on vm-live, got %v", ids)
	}
	if ids, _ := localSvc.Store().ListWorkspaceIDs(); len(ids) != 0 {
		t.Fatalf("expected 0 workspaces on local server, got %v", ids)
	}

	// 3. Clearing default_host restores local targeting.
	if _, _, err := runRootArgs(t, "hosts", "default", "--clear"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "grid", "workspace", "create", "local-ws", "--json"); err != nil {
		t.Fatalf("local target after clear failed: %v", err)
	}
	if ids, _ := localSvc.Store().ListWorkspaceIDs(); len(ids) != 1 {
		t.Fatalf("expected 1 workspace on local server, got %v", ids)
	}
}

func TestHostAPI_AuthenticatedRemoteTargetAndCompatibilityNegotiation(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)

	const secret = "tok-remote-auth-999"
	authTS, authSrv, authSvc, _, _ := startTestGridAPIServer(t)
	authSrv.SetAPIToken(secret)

	if _, _, err := runRootArgs(t, "hosts", "add", authTS.URL, "--name", "vm-auth"); err != nil {
		t.Fatalf("hosts add on auth server (/api/health open) failed: %v", err)
	}

	// Missing token -> fails closed 401 before mutation, never leaks secret.
	t.Setenv(gridclient.EnvAPIToken, "")
	outUnauth, _, err := runRootArgs(t, "grid", "workspace", "create", "blocked", "--host", "vm-auth", "--json")
	if err == nil || exitCode(err) != 1 || !strings.Contains(outUnauth, "vm-auth") || !strings.Contains(outUnauth, "GRID_API_TOKEN") {
		t.Fatalf("expected auth failure naming vm-auth & GRID_API_TOKEN, got err=%v out=%s", err, outUnauth)
	}
	if ids, _ := authSvc.Store().ListWorkspaceIDs(); len(ids) != 0 {
		t.Fatalf("unauthenticated request mutated store: %v", ids)
	}

	// Matching token -> succeeds, and hosts.yaml remains credential-free.
	t.Setenv(gridclient.EnvAPIToken, secret)
	if _, _, err := runRootArgs(t, "grid", "workspace", "create", "authed-ws", "--host", "vm-auth", "--json"); err != nil {
		t.Fatalf("authenticated create failed: %v", err)
	}
	rawHosts, _ := os.ReadFile(filepath.Join(configDir, hosts.FileName))
	if strings.Contains(string(rawHosts), secret) {
		t.Fatalf("hosts.yaml leaked token!")
	}

	// Compatible older server (no api block on /api/health) vs incompatible 426 server.
	olderSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "hostname": "legacy-v1"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"store_state": "ok",
			"host":        map[string]any{"rev": 1},
			"workspaces":  []any{},
		})
	}))
	defer olderSrv.Close()

	c := gridclient.New(gridclient.Options{
		Target:       gridclient.Target{Source: gridclient.TargetSourceFlag, Name: "legacy", Origin: olderSrv.URL},
		ClientAPIMin: 1,
		ClientAPIMax: 2,
	})
	if _, err := c.GetHost(t.Context()); err != nil {
		t.Fatalf("newer client against compatible older server failed: %v", err)
	}

	// Incompatible 426 server fails closed before mutation.
	incompatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    map[string]any{"current": 1, "min": 1, "max": 1, "header": "X-Grid-Api-Version"},
			})
			return
		}
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "incompatible client API version",
			"code":  "incompatible_api_version",
		})
	}))
	defer incompatSrv.Close()

	out426, _, err := runRootArgs(t, "grid", "workspace", "create", "w426", "--host", incompatSrv.URL, "--json")
	if err == nil || exitCode(err) != 1 || !strings.Contains(out426, "incompatible") {
		t.Fatalf("expected 426 fail-closed error, got err=%v out=%s", err, out426)
	}
}

func TestHostAPI_OwnershipStaleTargetOneWorkerRiffSendNeverReplayAndMCPIsolation(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	t.Setenv("TMUX", "")
	origTMUX := tmux.OriginalTMUX
	tmux.OriginalTMUX = ""
	t.Cleanup(func() { tmux.OriginalTMUX = origTMUX })

	ts, srv, svc, muxMgr, _ := startTestGridAPIServer(t)
	_, wsDoc, _, err := svc.CreateWorkspace(context.Background(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "proof-ws",
		Name:        "Proof",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { muxMgr.StopForTest(wsDoc.ID) })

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
	riffOut, _, err := runRootArgs(t, "riff", "--host", ts.URL, "--workspace", "proof-ws", "--cmd", "/bin/sh", "--repo", repo, "--json")
	gridClientTimeoutFn = origTimeout
	if err != nil || spawnCalls.Load() != 1 {
		t.Fatalf("riff timeout reconciliation err=%v spawnCalls=%d out=%s", err, spawnCalls.Load(), riffOut)
	}
	var riffEnv struct {
		Result riff.GridResult `json:"result"`
	}
	_ = json.Unmarshal([]byte(riffOut), &riffEnv)
	sfcID := riffEnv.Result.SurfaceIDs[0]
	termID := riffEnv.Result.TerminalIDs[0]

	// 2. Ownership reporting via GmuxViewers() + stale incarnation rejection.
	srv.GmuxViewers().Upsert(api.GmuxViewer{
		ClientID:    "desktop-owner-9",
		MuxID:       wsDoc.ID,
		TerminalID:  termID,
		Incarnation: 1,
		IsOwner:     true,
		Priority:    gmux.PriorityHigh,
	})
	resOut, _, err := runRootArgs(t, "grid", "resolve", "proof-ws/"+riffEnv.Result.TabID+"#"+sfcID, "--host", ts.URL, "--json")
	if err != nil || !strings.Contains(resOut, "desktop-owner-9") {
		t.Fatalf("resolve ownership = %q, err=%v", resOut, err)
	}
	if _, _, err := runRootArgs(t, "mux", "send", sfcID, "echo STALE", "--expected-incarnation", "99", "--host", ts.URL); err == nil {
		t.Fatal("expected stale incarnation error on mux send")
	}

	// 3. Terminal send NEVER replays on ambiguous timeout.
	var sendHits atomic.Int32
	slowSendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
			return
		}
		if r.URL.Path == "/api/grid/terminals/send" {
			sendHits.Add(1)
			time.Sleep(150 * time.Millisecond)
		}
	}))
	defer slowSendSrv.Close()

	gridClientTimeoutFn = func() time.Duration { return 50 * time.Millisecond }
	sendErrOut, _, sendErr := runRootArgs(t, "mux", "send", sfcID, "echo NO_REPLAY", "--host", slowSendSrv.URL, "--json")
	gridClientTimeoutFn = origTimeout
	if sendErr == nil || sendHits.Load() != 1 || !strings.Contains(sendErrOut, "NOT replayed") {
		t.Fatalf("expected 1 send hit + NOT replayed error, got err=%v hits=%d out=%s", sendErr, sendHits.Load(), sendErrOut)
	}

	// 4. MCP isolation with default_host set: tool child ignores default_host & explicit mcp tools stays local.
	var remoteHits atomic.Int32
	deadRemote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer deadRemote.Close()
	if _, _, err := runRootArgs(t, "hosts", "add", deadRemote.URL, "--name", "remote-def", "--no-probe"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", "remote-def"); err != nil {
		t.Fatal(err)
	}
	pointConfigAt(t, ts.URL)

	outChild := (inProcessMCPRunner{}).Run(t.Context(), []string{"grid", "host", "--json"}, "", mcp.ToolTimeoutCap)
	if outChild.ExitCode != 0 || remoteHits.Load() != 0 || !strings.Contains(string(outChild.Stdout), "proof-ws") {
		t.Fatalf("MCP child grid host = exit %d remoteHits=%d stdout=%s stderr=%s", outChild.ExitCode, remoteHits.Load(), outChild.Stdout, outChild.Stderr)
	}
	outChildHost := (inProcessMCPRunner{}).Run(t.Context(), []string{"mux", "panes", "--host", "remote-def", "--json"}, "", mcp.ToolTimeoutCap)
	if outChildHost.ExitCode != exitUsage || remoteHits.Load() != 0 {
		t.Fatalf("MCP child --host exit=%d remoteHits=%d", outChildHost.ExitCode, remoteHits.Load())
	}

	// Explicit mcp tools without --host hits local /mcp, NOT default_host.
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
	if err != nil || remoteHits.Load() != 0 || !strings.Contains(toolsOut, `"panes"`) {
		t.Fatalf("explicit local mcp tools = (%q, %v) remoteHits=%d", toolsOut, err, remoteHits.Load())
	}
}
