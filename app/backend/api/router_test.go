package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"grid/internal/config"
	"grid/internal/prstatus"
	"grid/internal/settings"
)

// Proves callers cannot construct a production router without an explicit
// PR-nudge actuation decision.
func TestNewRouterRequiresPRNudgeGate(t *testing.T) {
	var _ func(context.Context, *slog.Logger, config.Config, bool) chi.Router = NewRouter
}

// TestNewRouterAndServer_UsesInjectedConfigSnapshot proves the constructor
// seeds its startup ports from the cfg the CALLER resolved, never from a
// second config.Load(): the serve process binds its listener from the cfg it
// loaded at startup, so a config.yaml that disagrees with the injected
// snapshot must not move listenPort/codeServerPort — the advertised tunnel
// port and the /code/ target have to match the bound listener.
func TestNewRouterAndServer_UsesInjectedConfigSnapshot(t *testing.T) {
	// On-disk config says 6001; the caller's snapshot (e.g. its GRID_PORT rung
	// won) says 6123. The constructor must honor the snapshot.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("port: 6001\n"), 0o644); err != nil {
		t.Fatalf("writing config.yaml: %v", err)
	}
	t.Setenv(settings.ConfigDirEnv, dir)
	t.Setenv(config.PortEnvVar, "")
	t.Setenv(config.CodeServerPortEnvVar, "")

	cfg := config.Load()
	cfg.Port = 6123
	cfg.CodeServerPort = 0 // convention: resolved port + 2

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	_, s := NewRouterAndServer(ctx, logger, cfg, false)
	if s.listenPort != 6123 {
		t.Errorf("listenPort = %d, want 6123 (the caller's snapshot, not the on-disk 6001)", s.listenPort)
	}
	if s.codeServerPort != 6125 {
		t.Errorf("codeServerPort = %d, want 6125 (snapshot port + 2)", s.codeServerPort)
	}
}

func TestPRDetectorSourceMergesObservedURLEntries(t *testing.T) {
	const a = "https://github.com/o/r/pull/1"
	const b = "https://github.com/o/r/pull/2"
	const c = "https://github.com/o/r/pull/3"
	const closed = "https://github.com/o/r/pull/4"
	branchEntries := []prstatus.SeedBranchPR{
		{PR: prstatus.BranchPR{URL: a, State: "MERGED"}},
		{PR: prstatus.BranchPR{URL: b, State: "OPEN"}},
	}
	urlEntries := []prstatus.BranchPR{
		{URL: a, State: "OPEN"},
		{URL: c, State: "OPEN"},
		{URL: closed, State: "CLOSED"},
	}
	snapshot := map[string]prstatus.PRStatus{
		a: {URL: a, State: "open"},
		c: {URL: c, State: "merged"},
	}
	got := prDetectorSource(branchEntries, urlEntries, snapshot)
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("prDetectorSource = %v, want [%s %s]", got, a, b)
	}
}

func TestRetiredLegacyRoutesNotDispatched(t *testing.T) {
	router := NewTestRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), &mockSessionFetcher{}, &mockTmuxOps{}, "test-host")
	cases := []struct {
		method   string
		path     string
		wantCode int
	}{
		{http.MethodGet, "/api/keybindings", http.StatusNotFound},
		{http.MethodGet, "/api/recovery", http.StatusNotFound},
		{http.MethodPost, "/api/recovery/restore", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/recovery/dismiss", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/layout/borrow", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/layout/return", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/windows/@1/options", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/windows/@1/kill", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/windows/@1/fork", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/windows/@1/chat-export", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/windows/@1/code-workspace", http.StatusNotFound},
		{http.MethodGet, "/api/windows/@1/code-bridge", http.StatusNotFound},
		{http.MethodPost, "/api/windows/@1/code-open", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/windows/closed", http.StatusNotFound},
		{http.MethodPost, "/api/windows/move-block", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/sessions", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/sessions/order", http.StatusNotFound},
		{http.MethodPost, "/api/sessions/order", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/servers", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/servers/kill", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/servers/order", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/servers/protect", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/servers/agent-preset", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/servers/adopt", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/hop/clone-workspace", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/riff", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/git/wt-targets", http.StatusNotFound},
		{http.MethodGet, "/api/open-apps", http.StatusNotFound},
		{http.MethodPost, "/api/open", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/tmux/reload-config", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/tmux/init-conf", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/status/refresh", http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set(HeaderAPIVersion, "2")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.wantCode)
		}
	}
}
