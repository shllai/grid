package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gigfacts"
	"grid/internal/gigfacts/gigfactstest"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/mcp"
	"grid/internal/tmux"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectInProcessMCP(t *testing.T) *mcpsdk.ClientSession {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := mcp.New(mcp.Config{
		Root:         newRootCmd(),
		Runner:       inProcessMCPRunner{},
		Version:      "v-test",
		Instructions: "test instructions",
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	srv := httptest.NewServer(s.HTTPHandler(mcp.NewOriginPolicy(nil), logger))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "concurrent-test"}, nil)
	cs, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// TestMCPConcurrentInProcess exercises 24 concurrent MCP tool calls across
// mixed read and write verbs with distinct flags and arguments under -race,
// verifying zero races, zero flag bleeding, and zero stdout/stderr cross-talk.
func TestMCPConcurrentInProcess(t *testing.T) {
	facts, err := gigfacts.Parse(gigfactstest.ClisFullT(t))
	if err != nil {
		t.Fatal(err)
	}
	origGigLoad := gigFactsLoadFn
	gigFactsLoadFn = func(context.Context) (gigfacts.Facts, error) { return facts, nil }
	t.Cleanup(func() { gigFactsLoadFn = origGigLoad })

	cronRoot := t.TempDir()
	apiRouter, apiSrv := api.NewTestRouterAndServer(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, "localhost")
	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "mcp-concurrent-host",
		CanonicalOrigin: "https://mcp-concurrent.example.org",
	})
	t.Cleanup(func() { _ = store.Close() })
	apiSrv.InitGridService(store, nil)
	apiSrv.SetCronDirFn(func() (string, error) { return cronRoot, nil })
	apiHTTP := httptest.NewServer(apiRouter)
	t.Cleanup(apiHTTP.Close)

	apiURL, err := url.Parse(apiHTTP.URL)
	if err != nil {
		t.Fatalf("parse api server URL: %v", err)
	}
	t.Setenv("GRID_HOST", apiURL.Hostname())
	t.Setenv("GRID_PORT", apiURL.Port())
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())

	// Seed one Page so grid_workspace / grid_resolve / panes have data.
	wsDoc, err := store.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/docs"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}
	tabID := created.Tab.ID

	cs := connectInProcessMCP(t)

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := context.Background()
			switch i % 4 {
			case 0:
				res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
					Name:      "grid_workspace",
					Arguments: map[string]any{},
				})
				if err != nil {
					errs <- fmt.Errorf("worker %d grid_workspace: %w", i, err)
					return
				}
				if res.IsError {
					errs <- fmt.Errorf("worker %d grid_workspace IsError: %v", i, res.Content)
					return
				}
				text := res.Content[0].(*mcpsdk.TextContent).Text
				if !strings.Contains(text, "mcp-concurrent-host") {
					errs <- fmt.Errorf("worker %d grid_workspace missing host name: %s", i, text)
				}

			case 1:
				res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
					Name:      "grid_resolve",
					Arguments: map[string]any{"target": tabID},
				})
				if err != nil {
					errs <- fmt.Errorf("worker %d grid_resolve: %w", i, err)
					return
				}
				if res.IsError {
					errs <- fmt.Errorf("worker %d grid_resolve IsError: %v", i, res.Content)
					return
				}
				text := res.Content[0].(*mcpsdk.TextContent).Text
				var doc gridv2.ResolvedTab
				if err := json.Unmarshal([]byte(text), &doc); err != nil {
					errs <- fmt.Errorf("worker %d grid_resolve json: %w (%s)", i, err, text)
					return
				}
				if doc.TabID != tabID {
					errs <- fmt.Errorf("worker %d grid_resolve tab_id = %q, want %q", i, doc.TabID, tabID)
				}

			case 2:
				res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
					Name:      "panes",
					Arguments: map[string]any{},
				})
				if err != nil {
					errs <- fmt.Errorf("worker %d panes: %w", i, err)
					return
				}
				if res.IsError {
					errs <- fmt.Errorf("worker %d panes IsError: %v", i, res.Content)
					return
				}
				text := res.Content[0].(*mcpsdk.TextContent).Text
				var rows []termListRow
				if err := json.Unmarshal([]byte(text), &rows); err != nil {
					errs <- fmt.Errorf("worker %d panes json: %w (%s)", i, err, text)
					return
				}

			case 3:
				srv := fmt.Sprintf("crn-%d", i)
				prompt := fmt.Sprintf("check-%d", i)
				addRes, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
					Name: "cron_add",
					Arguments: map[string]any{
						"server": srv,
						"prompt": prompt,
						"every":  "5m",
						"role":   "operator",
					},
				})
				if err != nil || addRes.IsError {
					errs <- fmt.Errorf("worker %d cron_add: err=%v res=%v", i, err, addRes)
					return
				}
				listRes, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
					Name:      "cron_list",
					Arguments: map[string]any{"server": srv},
				})
				if err != nil || listRes.IsError {
					errs <- fmt.Errorf("worker %d cron_list: err=%v res=%v", i, err, listRes)
					return
				}
				text := listRes.Content[0].(*mcpsdk.TextContent).Text
				if !strings.Contains(text, prompt) {
					errs <- fmt.Errorf("worker %d cron_list = %s, missing %q", i, text, prompt)
				}
			}
		}(i)
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestMCPInProcessRunnerIsolation verifies that inProcessMCPRunner blocks
// --host pivots with exit 2 and suppresses ambient $GMUX_* / $TMUX / $TMUX_PANE
// across MCP-reachable readers.
func TestMCPInProcessRunnerIsolation(t *testing.T) {
	origCronTMUX := cronOriginalTMUXFn
	origOwnTMUX := ownTabOriginalTMUXFn
	origOpTMUX := operatorOriginalTMUXFn
	origOriginTMUX := originOriginalTMUXFn
	origTmuxOrig := tmux.OriginalTMUX
	t.Cleanup(func() {
		cronOriginalTMUXFn = origCronTMUX
		ownTabOriginalTMUXFn = origOwnTMUX
		operatorOriginalTMUXFn = origOpTMUX
		originOriginalTMUXFn = origOriginTMUX
		tmux.OriginalTMUX = origTmuxOrig
	})

	ambient := "/tmp/tmux-1000/ambient-srv,123,0"
	cronOriginalTMUXFn = func() string { return ambient }
	ownTabOriginalTMUXFn = func() string { return ambient }
	operatorOriginalTMUXFn = func() string { return ambient }
	originOriginalTMUXFn = func() string { return ambient }
	tmux.OriginalTMUX = ambient
	t.Setenv("TMUX_PANE", "%99")
	t.Setenv("GRID_HOST", "")
	t.Setenv("GRID_PORT", "")

	runner := inProcessMCPRunner{}

	t.Run("host flag refused with exit 2", func(t *testing.T) {
		out := runner.Run(context.Background(), []string{"status", "--host", "http://127.0.0.1:9999", "--json"}, "", 5*time.Second)
		if out.ExitCode != 2 {
			t.Fatalf("exit = %d, want 2 (stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
		if !strings.Contains(string(out.Stdout)+string(out.Stderr), "--host is not available inside an MCP tool call") {
			t.Errorf("unexpected output: stdout=%s stderr=%s", out.Stdout, out.Stderr)
		}
	})

	t.Run("term capture ignores ambient GMUX caller env under ToolChild", func(t *testing.T) {
		t.Setenv("GMUX_TERMINAL_ID", "42")
		t.Setenv("GMUX_SOCKET", "/tmp/fake-gmux.sock")
		out := runner.Run(context.Background(), []string{"term", "capture", "--json"}, "", 5*time.Second)
		if out.ExitCode != 2 {
			t.Fatalf("exit = %d, want 2 (stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
	})

	t.Run("cron add ignores ambient $TMUX_PANE", func(t *testing.T) {
		cronRoot := t.TempDir()
		origCronDir := cronDirFn
		cronDirFn = func() (string, error) { return cronRoot, nil }
		t.Cleanup(func() { cronDirFn = origCronDir })

		out := runner.Run(context.Background(), []string{"cron", "add", "hello", "--every", "5m", "--json"}, "", 5*time.Second)
		if out.ExitCode != 2 {
			t.Fatalf("exit = %d, want 2 (stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
		if !strings.Contains(string(out.Stdout)+string(out.Stderr), "$TMUX_PANE is unset") {
			t.Errorf("output = stdout=%s stderr=%s, want $TMUX_PANE unset error", out.Stdout, out.Stderr)
		}
	})

	t.Run("operator ignores ambient $TMUX and probes daemon", func(t *testing.T) {
		tmpSockDir, err := os.MkdirTemp("/tmp", "rk-mcp-op-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(tmpSockDir) })
		t.Setenv("TMUX_TMPDIR", tmpSockDir)
		t.Setenv("GRID_HOST", "127.0.0.1")
		t.Setenv("GRID_PORT", "1")
		t.Setenv("GRID_CONFIG_DIR", t.TempDir())

		out := runner.Run(context.Background(), []string{"operator", "--json"}, "", 5*time.Second)
		if out.ExitCode != 1 {
			t.Fatalf("exit = %d, want 1 (stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
		if !strings.Contains(string(out.Stdout), `"code": "operational"`) || !strings.Contains(string(out.Stdout), "grid daemon start") {
			t.Errorf("stdout = %s, want operational envelope naming grid daemon start", out.Stdout)
		}
	})

	t.Run("resolveOrigin ignores ambient $TMUX under ToolChild", func(t *testing.T) {
		origOriginRun := originRunOutputFn
		originRunOutputFn = func(context.Context, []string) ([]byte, error) {
			t.Fatal("originRunOutputFn must not be called under mcp.WithToolChild")
			return nil, nil
		}
		t.Cleanup(func() { originRunOutputFn = origOriginRun })

		got := resolveOrigin(mcp.WithToolChild(context.Background()))
		if got != "http://127.0.0.1:6133" {
			t.Errorf("resolveOrigin = %q, want http://127.0.0.1:6133", got)
		}
	})
}

// TestMCPInProcessRunnerTimeoutAndPanic verifies deadline cancellation and
// panic containment inside inProcessMCPRunner.
func TestMCPInProcessRunnerTimeoutAndPanic(t *testing.T) {
	runner := inProcessMCPRunner{}

	t.Run("timeout sets TimedOut", func(t *testing.T) {
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer slowSrv.Close()
		u, _ := url.Parse(slowSrv.URL)
		t.Setenv("GRID_HOST", u.Hostname())
		t.Setenv("GRID_PORT", u.Port())

		start := time.Now()
		out := runner.Run(context.Background(), []string{"workspace", "show", "--json"}, "", 80*time.Millisecond)
		if !out.TimedOut {
			t.Errorf("TimedOut = false, want true (exit=%d stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
		if out.ExitCode == 0 {
			t.Errorf("ExitCode = 0, want non-zero on timeout")
		}
		if time.Since(start) > time.Second {
			t.Errorf("timeout took %s, want < 1s", time.Since(start))
		}
	})

	t.Run("panic contained with ExitCode 1", func(t *testing.T) {
		origHTTP := gridHTTPClientFn
		t.Cleanup(func() { gridHTTPClientFn = origHTTP })
		gridHTTPClientFn = func() *http.Client {
			panic("boom inside verb")
		}

		out := runner.Run(context.Background(), []string{"workspace", "show", "--json"}, "", 5*time.Second)
		if out.ExitCode != 1 {
			t.Errorf("ExitCode = %d, want 1", out.ExitCode)
		}
		if !strings.Contains(string(out.Stderr), "boom inside verb") {
			t.Errorf("stderr = %q, want panic diagnostic", out.Stderr)
		}
	})

	t.Run("riff exit code 2 preserved without os.Exit", func(t *testing.T) {
		out := runner.Run(context.Background(), []string{"riff", "--repo", "/nonexistent/rk-mcp-runner-test", "--json"}, "", 5*time.Second)
		if out.ExitCode != 2 {
			t.Errorf("ExitCode = %d, want 2 (stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
	})

	t.Run("term send with empty stdin never touches os.Stdin", func(t *testing.T) {
		origStdin := os.Stdin
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.WriteString("should-never-be-read")
		_ = w.Close()
		os.Stdin = r
		t.Cleanup(func() {
			os.Stdin = origStdin
			_ = r.Close()
		})

		out := runner.Run(context.Background(), []string{"term", "send", "tab_7kf3m9x2qp4d", "-", "--json"}, "", 5*time.Second)
		if out.ExitCode != 2 {
			t.Errorf("ExitCode = %d, want 2 (empty message rejected; stdout=%s stderr=%s)", out.ExitCode, out.Stdout, out.Stderr)
		}
	})
}

var _ mcp.Runner = inProcessMCPRunner{}
var _ = hosts.HealthInfo{}
