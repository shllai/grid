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

	"grid/internal/hosts"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

func TestResolvePeerName_EmbeddedOnlyNoSystemCLI(t *testing.T) {
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	// Put a trap `tailscale` executable on PATH to prove resolvePeerName NEVER
	// invokes the system Tailscale CLI.
	trapDir := t.TempDir()
	trapMarker := filepath.Join(trapDir, "invoked")
	if err := os.WriteFile(filepath.Join(trapDir, "tailscale"), []byte("#!/bin/sh\necho invoked > "+trapMarker+"\nexit 99\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", trapDir)

	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	newSrv := func(t *testing.T, hostname string, hostsPath string) *Server {
		t.Helper()
		_, s := NewTestRouterAndServer(discardLogger, &mockSessionFetcher{}, &mockTmuxOps{}, hostname)
		s.hostsPathFn = func() (string, error) { return hostsPath, nil }
		return s
	}

	t.Run("embedded tsnet CallerIdentity resolves ComputedName with zero subprocesses", func(t *testing.T) {
		s := newSrv(t, "ws-02", filepath.Join(t.TempDir(), "hosts.yaml"))

		var got string
		mw := tailnet.WhoIsMiddleware(
			func(context.Context, string) (*tailnet.CallerIdentity, error) {
				return &tailnet.CallerIdentity{
					UserID:       100,
					ComputedName: "iphone183",
					NodeName:     "iphone183.bat-ordinal.ts.net",
				}, nil
			},
			func() tailnet.SelfIdentity { return tailnet.SelfIdentity{UserID: 100} },
			func() bool { return false },
			discardLogger,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = s.resolvePeerName(r)
				w.WriteHeader(http.StatusOK)
			}),
		)

		req := httptest.NewRequest(http.MethodGet, "/ws/terminals", nil)
		req.RemoteAddr = "100.114.140.79:55555"
		mw.ServeHTTP(httptest.NewRecorder(), req)

		if got != "iphone183" {
			t.Errorf("resolvePeerName = %q, want iphone183", got)
		}
	})

	t.Run("hosts.yaml friendly name overrides embedded tsnet ComputedName on FQDN match", func(t *testing.T) {
		hPath := filepath.Join(t.TempDir(), "hosts.yaml")
		if err := hosts.Save(hPath, hosts.File{
			Version: hosts.StoreVersion,
			Hosts: []hosts.Host{
				{
					URL:    "https://macbook-pro.bat-ordinal.ts.net",
					HostID: "host_111111111111",
				},
			},
			Cache: map[string]hosts.CacheEntry{
				"host_111111111111": {Name: "work-mbp"},
			},
		}); err != nil {
			t.Fatalf("hosts.Save: %v", err)
		}
		s := newSrv(t, "ws-02", hPath)

		var got string
		mw := tailnet.WhoIsMiddleware(
			func(context.Context, string) (*tailnet.CallerIdentity, error) {
				return &tailnet.CallerIdentity{
					UserID:       100,
					ComputedName: "macbook-pro",
					NodeName:     "macbook-pro.bat-ordinal.ts.net",
				}, nil
			},
			func() tailnet.SelfIdentity { return tailnet.SelfIdentity{UserID: 100} },
			func() bool { return false },
			discardLogger,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = s.resolvePeerName(r)
				w.WriteHeader(http.StatusOK)
			}),
		)

		req := httptest.NewRequest(http.MethodGet, "/ws/terminals", nil)
		req.RemoteAddr = "100.93.110.119:54321"
		mw.ServeHTTP(httptest.NewRecorder(), req)

		if got != "work-mbp" {
			t.Errorf("resolvePeerName = %q, want work-mbp", got)
		}
	})

	t.Run("Tailscale IP without tsnet context falls back to raw IP without invoking system CLI", func(t *testing.T) {
		s := newSrv(t, "ws-02", filepath.Join(t.TempDir(), "hosts.yaml"))
		for _, ip := range []string{"100.93.110.119", "fd7a:115c:a1e0::b334:b54"} {
			req := httptest.NewRequest(http.MethodGet, "/ws/terminals", nil)
			req.Header.Set("X-Forwarded-For", ip)
			if got := s.resolvePeerName(req); got != ip {
				t.Errorf("resolvePeerName(%s) = %q, want raw IP %q", ip, got, ip)
			}
		}
	})

	t.Run("loopback resolves to instance_name or short hostname", func(t *testing.T) {
		s := newSrv(t, "dev-box.internal", filepath.Join(t.TempDir(), "hosts.yaml"))
		req := httptest.NewRequest(http.MethodGet, "/ws/terminals", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		if got := s.resolvePeerName(req); got != "dev-box" {
			t.Errorf("loopback without instance_name = %q, want dev-box", got)
		}
		if err := settings.Update(func(st *settings.Settings) (bool, error) {
			st.InstanceName = "Studio"
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		if got := s.resolvePeerName(req); got != "Studio" {
			t.Errorf("loopback with instance_name = %q, want Studio", got)
		}
	})

	if _, err := os.Stat(trapMarker); err == nil {
		t.Fatal("system tailscale CLI was unexpectedly invoked by peer_resolver")
	}
}
