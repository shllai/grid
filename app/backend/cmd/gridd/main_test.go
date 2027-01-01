package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"grid/api"
	"grid/internal/apphome"
	"grid/internal/daemon/autostart"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/serverboot"
	"grid/internal/settings"
	"grid/internal/tmux"
)

func TestGriddZeroFrontendEmbedDependency(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	for _, pkg := range []string{".", "../grid"} {
		cmd := exec.CommandContext(ctx, "go", "list", "-deps", pkg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list -deps %s: %v\n%s", pkg, err, out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "grid/build/frontendembed" || strings.HasSuffix(trimmed, "/frontendembed") {
				t.Fatalf("%s must not depend on any embedded SPA package (deps included %q)", pkg, line)
			}
		}
	}
}

func TestGriddVersionAndHelp(t *testing.T) {
	origVer := version
	t.Cleanup(func() { version = origVer })

	version = "1.2.3"
	var out, errBuf bytes.Buffer
	if code := runArgs(t.Context(), []string{"--version"}, &out, &errBuf, "", serverboot.Hooks{}); code != 0 {
		t.Fatalf("--version exit = %d, stderr=%s", code, errBuf.String())
	}
	if strings.TrimSpace(out.String()) != "gridd version v1.2.3" {
		t.Errorf("--version stdout = %q, want %q", out.String(), "gridd version v1.2.3\n")
	}

	out.Reset()
	errBuf.Reset()
	version = "dev"
	if code := runArgs(t.Context(), []string{"-v"}, &out, &errBuf, "", serverboot.Hooks{}); code != 0 {
		t.Fatalf("-v exit = %d, stderr=%s", code, errBuf.String())
	}
	if strings.TrimSpace(out.String()) != "gridd version dev" {
		t.Errorf("-v stdout = %q, want %q", out.String(), "gridd version dev\n")
	}

	out.Reset()
	errBuf.Reset()
	if code := runArgs(t.Context(), []string{"--help"}, &out, &errBuf, "", serverboot.Hooks{}); code != 0 {
		t.Fatalf("--help exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "headless foreground Grid server") {
		t.Errorf("--help output missing description: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runArgs(t.Context(), []string{"unexpected-arg"}, &out, &errBuf, "", serverboot.Hooks{}); code != 2 {
		t.Fatalf("unexpected arg exit = %d, want 2", code)
	}
}

func TestGriddStoreFailureExitStatus(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv(settings.ConfigDirEnv, filepath.Join(tmp, "config"))
	t.Setenv("TMUX_TMPDIR", filepath.Join(tmp, "tmux"))
	t.Setenv("PATH", t.TempDir())

	gridDir, err := apphome.GridDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gridDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(gridDir, "state.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta VALUES ('schema_version', '2')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// A held writer lock can clear, so it keeps the retryable status even
	// though the store behind it is unusable.
	lock, err := gridpages.AcquireWriterLock(gridDir, gridpages.WriterLockOwner{ServerMode: "headless"})
	if err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := runArgs(t.Context(), nil, &out, &errBuf, "127.0.0.1:0", serverboot.Hooks{}); code != 1 {
		t.Fatalf("held lock exit = %d, want 1 (stderr=%s)", code, errBuf.String())
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}

	errBuf.Reset()
	if code := runArgs(t.Context(), nil, &out, &errBuf, "127.0.0.1:0", serverboot.Hooks{}); code != autostart.GriddExitStoreUnusable {
		t.Fatalf("incompatible store exit = %d, want %d (stderr=%s)", code, autostart.GriddExitStoreUnusable, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "schema version 2") || !strings.Contains(errBuf.String(), "daemon supervise diagnose") {
		t.Errorf("stderr lacks the cause or next step: %s", errBuf.String())
	}
	if after, err := os.ReadFile(dbPath); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("gridd changed the refused state.db (err=%v)", err)
	}
}

func TestGriddStartupStateContinuityAndIncompatibleWriteRefusal(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv(settings.ConfigDirEnv, filepath.Join(tmp, "config"))
	t.Setenv("TMUX_TMPDIR", filepath.Join(tmp, "tmux"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GRID_PORT", "")
	t.Setenv("GRID_HOST", "127.0.0.1")

	// 1. Start headless gridd in isolation.
	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()

	ready1 := make(chan string, 1)
	done1 := make(chan int, 1)
	go func() {
		var out, errBuf bytes.Buffer
		done1 <- runArgs(ctx1, nil, &out, &errBuf, "127.0.0.1:0", serverboot.Hooks{
			TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
			OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
				ready1 <- addr
			},
		})
	}()

	var addr1 string
	select {
	case addr1 = <-ready1:
	case code := <-done1:
		t.Fatalf("gridd exited early with %d", code)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for gridd startup")
	}
	baseURL1 := "http://" + addr1

	// Browser UI routes must fail with JSON 404 headless_server.
	for _, path := range []string{"/", "/manifest.json"} {
		resp, err := http.Get(baseURL1 + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		var errBody map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || errBody["code"] != "headless_server" {
			t.Fatalf("GET %s = %d %v, want 404 headless_server", path, resp.StatusCode, errBody)
		}
	}

	// /api/health reports headless mode, API range, host.id, and capabilities.
	hResp, err := http.Get(baseURL1 + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	var health1 struct {
		Status     string `json:"status"`
		ServerMode string `json:"serverMode"`
		API        struct {
			Current int    `json:"current"`
			Min     int    `json:"min"`
			Max     int    `json:"max"`
			Header  string `json:"header"`
		} `json:"api"`
		Host struct {
			ID string `json:"id"`
		} `json:"host"`
		Capabilities struct {
			Headless       bool `json:"headless"`
			UI             bool `json:"ui"`
			GridStore      bool `json:"gridStore"`
			APINegotiation bool `json:"apiNegotiation"`
		} `json:"capabilities"`
	}
	if err := json.NewDecoder(hResp.Body).Decode(&health1); err != nil {
		t.Fatal(err)
	}
	hResp.Body.Close()
	if health1.Status != "ok" || health1.ServerMode != "headless" || !health1.Capabilities.Headless || health1.Capabilities.UI || !health1.Capabilities.GridStore || !health1.Capabilities.APINegotiation {
		t.Fatalf("unexpected gridd /api/health: %+v", health1)
	}
	if err := gridv2.ValidateHostID(health1.Host.ID); err != nil {
		t.Fatalf("unexpected host.id: %q (%v)", health1.Host.ID, err)
	}
	if health1.API.Current != 2 || health1.API.Min != 2 || health1.API.Max != 2 || health1.API.Header != "X-Grid-Api-Version" {
		t.Fatalf("unexpected api block: %+v", health1.API)
	}

	// Create Page + initial Tab with compatible X-Grid-Api-Version: 2.
	createPageReq, _ := http.NewRequest(http.MethodPost, baseURL1+gridv2.PathPages, strings.NewReader(`{"expected_rev":1,"title":"Demo Page","tab":{"kind":"webview","title":"Main","webview":{"url":"https://example.org"}}}`))
	createPageReq.Header.Set("Content-Type", "application/json")
	createPageReq.Header.Set(api.HeaderAPIVersion, "2")
	createPageResp, err := http.DefaultClient.Do(createPageReq)
	if err != nil {
		t.Fatal(err)
	}
	var pageCreated gridv2.CreatePageResp
	if err := json.NewDecoder(createPageResp.Body).Decode(&pageCreated); err != nil {
		t.Fatal(err)
	}
	createPageResp.Body.Close()
	if createPageResp.StatusCode != http.StatusOK || gridv2.ValidatePageID(pageCreated.Page.ID) != nil || gridv2.ValidateTabID(pageCreated.Tab.ID) != nil {
		t.Fatalf("create page = %d %+v", createPageResp.StatusCode, pageCreated)
	}

	// Incompatible write (X-Grid-Api-Version: 1 and 99) fails closed with HTTP 426 and zero mutation.
	for _, badVer := range []string{"1", "99"} {
		badReq, _ := http.NewRequest(http.MethodPost, baseURL1+gridv2.PathPages, strings.NewReader(`{"expected_rev":2,"title":"Blocked","tab":{"kind":"webview","title":"B","webview":{"url":"https://example.org"}}}`))
		badReq.Header.Set("Content-Type", "application/json")
		badReq.Header.Set(api.HeaderAPIVersion, badVer)
		badResp, err := http.DefaultClient.Do(badReq)
		if err != nil {
			t.Fatal(err)
		}
		var badBody map[string]any
		_ = json.NewDecoder(badResp.Body).Decode(&badBody)
		badResp.Body.Close()
		if badResp.StatusCode != http.StatusUpgradeRequired || badBody["code"] != "incompatible_api_version" {
			t.Fatalf("incompatible write v%s = %d %v, want 426 incompatible_api_version", badVer, badResp.StatusCode, badBody)
		}
	}

	// Stop gridd cleanly.
	cancel1()
	select {
	case code := <-done1:
		if code != 0 {
			t.Fatalf("gridd shutdown code = %d, want 0", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for gridd shutdown")
	}

	// 2. Start transition server (grid serve equivalent) against the SAME state home.
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	ready2 := make(chan string, 1)
	err2 := make(chan error, 1)
	go func() {
		err2 <- serverboot.Run(ctx2, serverboot.Options{
			Version:    "dev",
			ServerMode: api.ServerModeTransition,
			SPAFS: fstest.MapFS{
				"frontend/index.html": {Data: []byte("<html>grid-serve</html>")},
			},
			BindAddr: "127.0.0.1:0",
			Hooks: serverboot.Hooks{
				TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
				OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
					ready2 <- addr
				},
			},
		})
	}()

	var addr2 string
	select {
	case addr2 = <-ready2:
	case err := <-err2:
		t.Fatalf("transition server exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for transition server startup")
	}
	baseURL2 := "http://" + addr2

	// Transition server serves browser SPA on /.
	spaResp, err := http.Get(baseURL2 + "/")
	if err != nil {
		t.Fatal(err)
	}
	spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK {
		t.Fatalf("transition GET / = %d, want 200", spaResp.StatusCode)
	}

	// Identical host.id and preserved workspace/tab IDs.
	h2Resp, err := http.Get(baseURL2 + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var health2 struct {
		ServerMode string `json:"serverMode"`
		Host       struct {
			ID string `json:"id"`
		} `json:"host"`
		Capabilities struct {
			Headless bool `json:"headless"`
			UI       bool `json:"ui"`
		} `json:"capabilities"`
	}
	if err := json.NewDecoder(h2Resp.Body).Decode(&health2); err != nil {
		t.Fatal(err)
	}
	h2Resp.Body.Close()
	if health2.ServerMode != "transition" || health2.Capabilities.Headless || !health2.Capabilities.UI {
		t.Fatalf("unexpected transition /api/health: %+v", health2)
	}
	if health2.Host.ID != health1.Host.ID {
		t.Fatalf("host.id changed across gridd -> grid serve switch: %q != %q", health2.Host.ID, health1.Host.ID)
	}

	wsGetResp, err := http.Get(baseURL2 + gridv2.PathWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	var wsGot gridv2.ReconciledWorkspace
	if err := json.NewDecoder(wsGetResp.Body).Decode(&wsGot); err != nil {
		t.Fatal(err)
	}
	wsGetResp.Body.Close()
	if wsGot.Workspace == nil || wsGot.Workspace.HostID != health1.Host.ID ||
		len(wsGot.Workspace.PageOrder) != 1 ||
		wsGot.Workspace.PageOrder[0] != pageCreated.Page.ID ||
		wsGot.Workspace.Tabs[pageCreated.Tab.ID].ID != pageCreated.Tab.ID {
		t.Fatalf("workspace/page/tab identity lost across gridd -> grid serve switch: %+v", wsGot.Workspace)
	}

	cancel2()
	if err := <-err2; err != nil {
		t.Fatalf("transition server shutdown error: %v", err)
	}
}

func TestGriddReleaseCandidateSmoke_CliAndResourceEndpointsAcrossRestart(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH — skipping live gmuxd smoke test")
	}

	// Use short temp dir under /tmp so gmuxd Unix socket paths stay well below
	// the 104-108 byte sun_path limit on macOS/Linux.
	tmp, err := os.MkdirTemp("", "gridd-rc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })

	stateHome := filepath.Join(tmp, "st")
	cfgDir := filepath.Join(tmp, "cfg")
	tmuxDir := filepath.Join(tmp, "tx")
	workDir := filepath.Join(tmp, "ws")
	for _, d := range []string{stateHome, cfgDir, tmuxDir, workDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(tmp, ".zshrc"), []byte("PS1='$ '\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, ".bashrc"), []byte("PS1='$ '\n"), 0o644)

	t.Setenv("GRID_HOST", "127.0.0.1")
	t.Setenv("GRID_PORT", "")
	if csLn, csErr := net.Listen("tcp", "127.0.0.1:0"); csErr == nil {
		csPort := strings.TrimPrefix(csLn.Addr().String(), "127.0.0.1:")
		_ = csLn.Close()
		t.Setenv("GRID_CODE_SERVER_PORT", csPort)
	}

	// Build standalone `grid` CLI binary BEFORE overriding HOME so Go reuses
	// the warm GOCACHE instead of rebuilding all dependencies from scratch.
	gridBin := filepath.Join(tmp, "grid")
	buildCtx, buildCancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer buildCancel()
	if out, berr := exec.CommandContext(buildCtx, "go", "build", "-o", gridBin, "../grid").CombinedOutput(); berr != nil {
		t.Fatalf("go build ../grid: %v\n%s", berr, out)
	}

	t.Setenv("HOME", tmp)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv(settings.ConfigDirEnv, cfgDir)
	t.Setenv("TMUX_TMPDIR", tmuxDir)

	startGridd := func(bind string) (string, context.CancelFunc, <-chan int) {
		ctx, cancel := context.WithCancel(t.Context())
		ready := make(chan string, 1)
		done := make(chan int, 1)
		go func() {
			var out, errBuf bytes.Buffer
			done <- runArgs(ctx, nil, &out, &errBuf, bind, serverboot.Hooks{
				TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
				OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
					ready <- addr
				},
			})
		}()
		select {
		case addr := <-ready:
			return addr, cancel, done
		case code := <-done:
			cancel()
			t.Fatalf("gridd exited early with %d", code)
			return "", cancel, done
		case <-time.After(15 * time.Second):
			cancel()
			t.Fatal("timed out waiting for gridd startup")
			return "", cancel, done
		}
	}

	addr1, cancel1, done1 := startGridd("127.0.0.1:0")
	t.Cleanup(func() { cancel1() })
	_, portStr, err := net.SplitHostPort(addr1)
	if err != nil {
		t.Fatal(err)
	}
	base1 := "http://" + addr1

	runCLI := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, gridBin, args...)
		cmd.Env = append(os.Environ(), "GRID_HOST=127.0.0.1", "GRID_PORT="+portStr)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("grid %v failed: %v\n%s", args, cerr, out)
		}
		return string(out)
	}

	// 1. CLI creates a Page + live gmuxd terminal Tab via headless gridd.
	pageOut := runCLI("grid", "page", "create", "--title", "RC Page", "--tab-title", "Shell", "--kind", "terminal", "--cwd", workDir, "--json")
	var pageEnv struct {
		OK     bool                  `json:"ok"`
		Result gridv2.CreatePageResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(pageOut), &pageEnv); err != nil || !pageEnv.OK || pageEnv.Result.Page.ID == "" || pageEnv.Result.Tab.ID == "" {
		t.Fatalf("cli page create = %s (%v)", pageOut, err)
	}
	pageID := pageEnv.Result.Page.ID
	tabID := pageEnv.Result.Tab.ID

	// 2. Capture live host gmuxd engine PID and terminal identity before restart.
	muxDir := filepath.Join(stateHome, "grid", "mux")
	enginePIDBefore, err := gridpages.ReadMuxPID(muxDir)
	if err != nil || enginePIDBefore <= 0 {
		t.Fatalf("ReadMuxPID(%s) = (%d, %v)", muxDir, enginePIDBefore, err)
	}
	t.Cleanup(func() {
		if enginePIDBefore > 1 {
			_ = syscall.Kill(enginePIDBefore, syscall.SIGTERM)
		}
	})

	fetchTerminals := func(base string) []gridv2.ReconciledTab {
		t.Helper()
		resp, gerr := http.Get(base + gridv2.PathTerminals)
		if gerr != nil {
			t.Fatalf("GET /api/grid/terminals: %v", gerr)
		}
		defer resp.Body.Close()
		raw, rerr := io.ReadAll(resp.Body)
		if rerr != nil {
			t.Fatalf("read terminals: %v", rerr)
		}
		for _, forbidden := range []string{"mux_id", "terminal_id", "incarnation"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("GET /api/grid/terminals leaked %q: %s", forbidden, string(raw))
			}
		}
		var body struct {
			Terminals []gridv2.ReconciledTab `json:"terminals"`
		}
		if derr := json.Unmarshal(raw, &body); derr != nil {
			t.Fatalf("decode terminals: %v", derr)
		}
		return body.Terminals
	}

	termsBefore := fetchTerminals(base1)
	if len(termsBefore) != 1 || termsBefore[0].Tab.ID != tabID {
		t.Fatalf("termsBefore = %+v, want 1 live tab %s", termsBefore, tabID)
	}

	// 3. Verify preserved resource endpoints on headless gridd (never return headless_server 404).
	for _, ep := range []string{
		"/present/default/00000000/missing.html",
		"/code/",
		"/proxy/65530/",
		"/api/plans/nonexistent/artifacts/a.md",
	} {
		resp, rerr := http.Get(base1 + ep)
		if rerr != nil {
			t.Fatalf("GET %s: %v", ep, rerr)
		}
		var errBody map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		resp.Body.Close()
		if errBody["code"] == "headless_server" {
			t.Fatalf("GET %s hit headless_server catch-all instead of preserved resource handler", ep)
		}
	}

	// 4. Stop gridd cleanly and restart against the same state home.
	cancel1()
	if code := <-done1; code != 0 {
		t.Fatalf("first gridd exit code = %d, want 0", code)
	}

	// Engine process must still be alive while gridd is down.
	if kerr := syscall.Kill(enginePIDBefore, 0); kerr != nil {
		t.Fatalf("gmuxd engine PID %d died during gridd stop: %v", enginePIDBefore, kerr)
	}

	addr2, cancel2, done2 := startGridd("127.0.0.1:" + portStr)
	defer func() {
		cancel2()
		<-done2
	}()
	base2 := "http://" + addr2

	// 5. After gridd restart: same engine PID, same terminal identity, and CLI sees same Page + Tab.
	enginePIDAfter, err := gridpages.ReadMuxPID(muxDir)
	if err != nil || enginePIDAfter != enginePIDBefore {
		t.Fatalf("engine PID changed across gridd restart: before=%d after=%d (err=%v)", enginePIDBefore, enginePIDAfter, err)
	}
	termsAfter := fetchTerminals(base2)
	if len(termsAfter) != 1 ||
		termsAfter[0].Tab.ID != termsBefore[0].Tab.ID ||
		termsAfter[0].Terminal == nil ||
		termsAfter[0].Terminal.State != gridv2.TerminalLive {
		t.Fatalf("terminal identity changed across gridd restart: before=%+v after=%+v", termsBefore, termsAfter)
	}

	pgListOut := runCLI("grid", "page", "list", "--json")
	if !strings.Contains(pgListOut, pageID) || !strings.Contains(pgListOut, "RC Page") {
		t.Fatalf("CLI page list after gridd restart missing page %s: %s", pageID, pgListOut)
	}
}
