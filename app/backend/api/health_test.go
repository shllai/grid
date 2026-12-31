package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"grid/internal/buildid"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/portpolicy"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

func TestHealthEndpoint(t *testing.T) {
	isolateSettings(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	router := NewTestRouter(logger, nil, nil, "test-host")

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	ct := rec.Header().Get("Content-Type")
	if ct != "application/json" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/json")
	}

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if body["status"] != "ok" {
		t.Errorf("body.status = %q, want %q", body["status"], "ok")
	}

	if body["hostname"] != "test-host" {
		t.Errorf("body.hostname = %q, want %q", body["hostname"], "test-host")
	}
}

func TestHealthEndpointEmptyHostname(t *testing.T) {
	isolateSettings(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	router := NewTestRouter(logger, nil, nil, "")

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if body["status"] != "ok" {
		t.Errorf("body.status = %q, want %q", body["status"], "ok")
	}

	if body["hostname"] != "" {
		t.Errorf("body.hostname = %q, want %q", body["hostname"], "")
	}
}

// The optional sshHost field rides the health response, resolved per request
// from the `ssh_host` setting — the ONLY source: an GRID_SSH_HOST env value is
// ignored, and the field is absent (not empty-valued) when the setting is
// unset.
func TestHealthEndpointSSHHost(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("present when the setting is set", func(t *testing.T) {
		isolateSettings(t)
		host := "devbox"
		if err := settings.SetSSHHost(&host); err != nil {
			t.Fatalf("SetSSHHost: %v", err)
		}
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if body["sshHost"] != "devbox" {
			t.Errorf("body.sshHost = %q, want %q", body["sshHost"], "devbox")
		}
	})

	t.Run("absent when unset", func(t *testing.T) {
		isolateSettings(t)
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if _, present := body["sshHost"]; present {
			t.Errorf("body.sshHost present (%q), want absent", body["sshHost"])
		}
	})

	t.Run("GRID_SSH_HOST env is ignored", func(t *testing.T) {
		isolateSettings(t)
		t.Setenv("GRID_SSH_HOST", "envbox")
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if _, present := body["sshHost"]; present {
			t.Errorf("body.sshHost present (%q) with only GRID_SSH_HOST set, want absent", body["sshHost"])
		}
	})

	t.Run("absent after the setting is cleared", func(t *testing.T) {
		isolateSettings(t)
		host := "uibox"
		if err := settings.SetSSHHost(&host); err != nil {
			t.Fatalf("SetSSHHost: %v", err)
		}
		if err := settings.SetSSHHost(nil); err != nil {
			t.Fatalf("SetSSHHost clear: %v", err)
		}
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if _, present := body["sshHost"]; present {
			t.Errorf("body.sshHost present (%q) after clear, want absent", body["sshHost"])
		}
	})
}

// The optional instanceName field (config.yaml `instance_name`, the display
// name override) rides the health response: present when set, absent (not
// empty-valued) when unset.
func TestHealthEndpointInstanceName(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("present when set", func(t *testing.T) {
		isolateSettings(t)
		name := "my-box"
		if err := settings.SetInstanceName(&name); err != nil {
			t.Fatalf("SetInstanceName: %v", err)
		}
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if body["instanceName"] != "my-box" {
			t.Errorf("body.instanceName = %q, want %q", body["instanceName"], "my-box")
		}
		if body["hostname"] != "test-host" {
			t.Errorf("body.hostname = %q, want %q (real hostname stays)", body["hostname"], "test-host")
		}
	})

	t.Run("absent when unset", func(t *testing.T) {
		isolateSettings(t)
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if _, present := body["instanceName"]; present {
			t.Errorf("body.instanceName present (%q), want absent", body["instanceName"])
		}
	})
}

// The derived sshUser field (os/user.Current at startup) rides the health
// response beside sshHost: present when the lookup succeeded, absent (not
// empty-valued) when it failed — remote clients derive
// `${sshUser}@${location.hostname}` when the ssh_host setting is unset.
func TestHealthEndpointSSHUser(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("present when derived", func(t *testing.T) {
		isolateSettings(t)
		s := &Server{logger: logger, hostname: "test-host"}
		s.SetSSHUser("sahil")
		router := s.buildRouter()

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if body["sshUser"] != "sahil" {
			t.Errorf("body.sshUser = %q, want %q", body["sshUser"], "sahil")
		}
	})

	t.Run("absent when the lookup failed (empty)", func(t *testing.T) {
		isolateSettings(t)
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if _, present := body["sshUser"]; present {
			t.Errorf("body.sshUser present (%q), want absent", body["sshUser"])
		}
	})
}

// The tunnel field advertises the WebSocket tunnel endpoint's capability: it
// is the daemon's listen port (the desktop's probe targets the tunnel at this
// host's own listen port), a JSON number seeded at startup so it always
// matches the bound listener, ALWAYS present on this build — its absence
// marks an older server.
func TestHealthEndpointTunnel(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("carries the GRID_PORT listen port as a number", func(t *testing.T) {
		isolateSettings(t)
		t.Setenv("GRID_PORT", "3001")
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		port, ok := body["tunnel"].(float64)
		if !ok {
			t.Fatalf("body.tunnel = %v (%T), want a JSON number", body["tunnel"], body["tunnel"])
		}
		if port != 3001 {
			t.Errorf("body.tunnel = %v, want 3001", port)
		}
		if _, present := body["forwardProxy"]; present {
			t.Errorf("body.forwardProxy present (%v), want absent", body["forwardProxy"])
		}
	})

	t.Run("always present, defaulting to the policy default", func(t *testing.T) {
		isolateSettings(t)
		t.Setenv("GRID_PORT", "")
		router := NewTestRouter(logger, nil, nil, "test-host")

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		port, ok := body["tunnel"].(float64)
		if !ok {
			t.Fatalf("body.tunnel absent or non-numeric (%v), want present", body["tunnel"])
		}
		if port != float64(portpolicy.DaemonDefault) {
			t.Errorf("body.tunnel = %v, want %d (policy default)", port, portpolicy.DaemonDefault)
		}
		if _, present := body["forwardProxy"]; present {
			t.Errorf("body.forwardProxy present (%v), want absent", body["forwardProxy"])
		}
	})
}

// The os field is the daemon's runtime.GOOS — derived, always present, so the
// desktop shell's host nameplate can label the machine without configuration.
func TestHealthEndpointOS(t *testing.T) {
	isolateSettings(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	router := NewTestRouter(logger, nil, nil, "test-host")

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body["os"] != runtime.GOOS {
		t.Errorf("body.os = %v, want %q", body["os"], runtime.GOOS)
	}
}

func TestHealthEndpointCanonicalURL(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("omitted when tailnet unwired or local-only", func(t *testing.T) {
		isolateSettings(t)
		router := NewTestRouter(logger, nil, nil, "test-host")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if _, present := body["canonicalUrl"]; present {
			t.Errorf("body.canonicalUrl = %v, want omitted", body["canonicalUrl"])
		}
	})

	t.Run("prefers tsnet ready URL over host tailscale serve URL", func(t *testing.T) {
		isolateSettings(t)
		_, s := NewTestRouterAndServer(logger, nil, nil, "test-host")
		tc := &mockTailnetController{
			status: tailnet.Status{
				State:                 tailnet.StateReady,
				Enabled:               true,
				URL:                   "https://hk-loom2.tail1234.ts.net",
				HostTailscaleServeURL: "https://loom2.tail1234.ts.net",
				CanonicalURL:          "https://hk-loom2.tail1234.ts.net",
			},
		}
		s.SetTailnet(tc)
		router := s.buildRouter()

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["canonicalUrl"] != "https://hk-loom2.tail1234.ts.net" {
			t.Errorf("canonicalUrl = %v, want https://hk-loom2.tail1234.ts.net", body["canonicalUrl"])
		}

		// When tsnet drops to off, host tailscale serve fallback surfaces.
		tc.status = tailnet.Status{
			State:                 tailnet.StateOff,
			HostTailscaleServeURL: "https://loom2.tail1234.ts.net",
			CanonicalURL:          "https://loom2.tail1234.ts.net",
		}
		rec2 := httptest.NewRecorder()
		router.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body2 map[string]any
		if err := json.NewDecoder(rec2.Body).Decode(&body2); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body2["canonicalUrl"] != "https://loom2.tail1234.ts.net" {
			t.Errorf("canonicalUrl fallback = %v, want https://loom2.tail1234.ts.net", body2["canonicalUrl"])
		}
	})
}

func TestHealthEndpointVersion(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("present when SetVersion wired", func(t *testing.T) {
		isolateSettings(t)
		_, s := NewTestRouterAndServer(logger, nil, nil, "test-host")
		s.SetVersion("v3.25.0", "boot-1", false, 1000, 6123)
		router := s.buildRouter()

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["version"] != "v3.25.0" {
			t.Errorf("body.version = %v, want %q", body["version"], "v3.25.0")
		}
	})

	t.Run("omitted when empty", func(t *testing.T) {
		isolateSettings(t)
		router := NewTestRouter(logger, nil, nil, "test-host")

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if _, present := body["version"]; present {
			t.Errorf("body.version = %v, want omitted", body["version"])
		}
	})
}

func TestHealthEndpointInstanceColor(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("present when instance_color is set", func(t *testing.T) {
		isolateSettings(t)
		color := "blue-2"
		if err := settings.SetInstanceColor(&color); err != nil {
			t.Fatalf("SetInstanceColor: %v", err)
		}
		router := NewTestRouter(logger, nil, nil, "test-host")

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["instanceColor"] != "blue-2" {
			t.Errorf("body.instanceColor = %v, want %q", body["instanceColor"], "blue-2")
		}
	})

	t.Run("omitted when unset", func(t *testing.T) {
		isolateSettings(t)
		router := NewTestRouter(logger, nil, nil, "test-host")

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if _, present := body["instanceColor"]; present {
			t.Errorf("body.instanceColor = %v, want omitted", body["instanceColor"])
		}
	})
}

func TestHealthEndpointProduct(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	isolateSettings(t)
	router := NewTestRouter(logger, nil, nil, "test-host")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["product"] != "Grid" {
		t.Errorf("body.product = %v, want %q", body["product"], "Grid")
	}
}

func TestHealthEndpointRuntimeCapabilities(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	t.Run("includes gmux and tmux capabilities", func(t *testing.T) {
		isolateSettings(t)

		origGmux := probeHealthGmuxFn
		origTmux := probeHealthTmuxFn
		t.Cleanup(func() {
			probeHealthGmuxFn = origGmux
			probeHealthTmuxFn = origTmux
		})

		probeHealthGmuxFn = func(context.Context) HealthGmuxCapability {
			return HealthGmuxCapability{
				Available: true,
				Version:   "gmuxd version v0.1.3",
				Running:   2,
			}
		}
		probeHealthTmuxFn = func(context.Context) HealthTmuxCapability {
			return HealthTmuxCapability{
				Available: false,
				Optional:  true,
			}
		}

		router := NewTestRouter(logger, nil, nil, "test-host")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			Status  string               `json:"status"`
			Product string               `json:"product"`
			Gmux    HealthGmuxCapability `json:"gmux"`
			Tmux    HealthTmuxCapability `json:"tmux"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Product != "Grid" {
			t.Errorf("product = %q, want Grid", body.Product)
		}
		if !body.Gmux.Available || body.Gmux.Version != "gmuxd version v0.1.3" || body.Gmux.Running != 2 {
			t.Errorf("gmux = %+v", body.Gmux)
		}
		if body.Tmux.Available || !body.Tmux.Optional {
			t.Errorf("tmux = %+v, want available=false optional=true", body.Tmux)
		}
	})

	t.Run("real probe counts sockets under MuxDir without spawning", func(t *testing.T) {
		isolateSettings(t)
		stateHome := t.TempDir()
		t.Setenv("XDG_STATE_HOME", stateHome)
		muxSocketDir := filepath.Join(stateHome, buildid.Current().HomeName, "mux", "ws_1")
		if err := os.MkdirAll(muxSocketDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(muxSocketDir, "gmux.sock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}

		router := NewTestRouter(logger, nil, nil, "test-host")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

		var body struct {
			Gmux HealthGmuxCapability `json:"gmux"`
			Tmux HealthTmuxCapability `json:"tmux"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Gmux.Running != 1 {
			t.Errorf("gmux.running = %d, want 1", body.Gmux.Running)
		}
		if !body.Tmux.Optional {
			t.Errorf("tmux.optional = false on standalone Grid, want true")
		}
	})
}

func TestHealthEndpointNegotiationPayload(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	origGmux := probeHealthGmuxFn
	origTmux := probeHealthTmuxFn
	origCB := probeHealthCodeBridgeFn
	t.Cleanup(func() {
		probeHealthGmuxFn = origGmux
		probeHealthTmuxFn = origTmux
		probeHealthCodeBridgeFn = origCB
	})

	probeHealthGmuxFn = func(context.Context) HealthGmuxCapability {
		return HealthGmuxCapability{Available: true, Version: "gmuxd v0.1.3", Running: 1}
	}
	probeHealthTmuxFn = func(context.Context) HealthTmuxCapability {
		return HealthTmuxCapability{Available: false, Optional: true}
	}
	probeHealthCodeBridgeFn = func() bool { return true }

	for _, tc := range []struct {
		name         string
		mode         ServerMode
		withMCP      bool
		wantHeadless bool
		wantUI       bool
	}{
		{name: "headless gridd", mode: ServerModeHeadless, withMCP: true, wantHeadless: true, wantUI: false},
		{name: "transition grid serve", mode: ServerModeTransition, withMCP: false, wantHeadless: false, wantUI: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateSettings(t)
			instName := "box-01"
			if err := settings.SetInstanceName(&instName); err != nil {
				t.Fatal(err)
			}

			store := gridpages.NewIntegratedStore(filepath.Join(t.TempDir(), "grid"), gridpages.StoreOptions{DefaultName: "test-host"})
			t.Cleanup(func() { _ = store.Close() })
			wantHostID, err := store.HostID(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			sv := gridpages.NewService(store, nil, gridpages.ServiceOptions{})

			router, srv := NewTestRouterAndServerWithOptions(logger, nil, nil, "test-host", RouterOptions{
				ServerMode: tc.mode,
			})
			srv.SetGridService(sv)
			if tc.withMCP {
				srv.SetMCPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
			}

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}

			var body struct {
				Status       string             `json:"status"`
				ServerMode   string             `json:"serverMode"`
				API          HealthAPIVersion   `json:"api"`
				Host         HealthHostIdentity `json:"host"`
				Store        HealthStoreInfo    `json:"store"`
				Capabilities HealthCapabilities `json:"capabilities"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if body.ServerMode != tc.mode.String() {
				t.Errorf("serverMode = %q, want %q", body.ServerMode, tc.mode.String())
			}
			if body.API.Current != APIVersionCurrent || body.API.Min != APIVersionMin || body.API.Max != APIVersionMax || body.API.Header != HeaderAPIVersion {
				t.Errorf("api = %+v", body.API)
			}
			if body.Host.ID != wantHostID || body.Host.Hostname != "test-host" || body.Host.OS != runtime.GOOS || body.Host.Arch != runtime.GOARCH || body.Host.InstanceName != "box-01" {
				t.Errorf("host = %+v (want id=%q)", body.Host, wantHostID)
			}
			if body.Store.SchemaVersion != gridv2.SchemaVersionCurrent || !body.Store.SoleWriter {
				t.Errorf("store = %+v, want schemaVersion=%d soleWriter=true", body.Store, gridv2.SchemaVersionCurrent)
			}
			if body.Capabilities.Headless != tc.wantHeadless ||
				body.Capabilities.UI != tc.wantUI ||
				!body.Capabilities.GridStore ||
				!body.Capabilities.SoleWriter ||
				!body.Capabilities.Gmux ||
				body.Capabilities.Tmux ||
				body.Capabilities.MCP != tc.withMCP ||
				!body.Capabilities.Tunnel ||
				!body.Capabilities.CodeBridge ||
				!body.Capabilities.APINegotiation {
				t.Errorf("capabilities = %+v", body.Capabilities)
			}
		})
	}
}

func TestHealthEndpointExecutionCapabilities(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	origGmux := probeHealthGmuxFn
	origTmux := probeHealthTmuxFn
	origCB := probeHealthCodeBridgeFn
	origHop := probeHealthHopFn
	origBin := probeHealthBinaryFn
	origLinear := probeHealthLinearAuthFn
	t.Cleanup(func() {
		probeHealthGmuxFn = origGmux
		probeHealthTmuxFn = origTmux
		probeHealthCodeBridgeFn = origCB
		probeHealthHopFn = origHop
		probeHealthBinaryFn = origBin
		probeHealthLinearAuthFn = origLinear
	})

	probeHealthGmuxFn = func(context.Context) HealthGmuxCapability { return HealthGmuxCapability{} }
	probeHealthTmuxFn = func(context.Context) HealthTmuxCapability { return HealthTmuxCapability{Optional: true} }
	probeHealthCodeBridgeFn = func() bool { return false }

	t.Run("injectable probes populate hop git gh wt fab linearAuth", func(t *testing.T) {
		isolateSettings(t)
		probeHealthHopFn = func(_ context.Context, _ HopOps) bool { return true }
		probeHealthBinaryFn = func(_ context.Context, name string) bool {
			return name == "git" || name == "wt" || name == "fab"
		}
		probeHealthLinearAuthFn = func(*Server) bool { return true }

		router := NewTestRouter(logger, nil, nil, "test-host")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			Capabilities HealthCapabilities `json:"capabilities"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		c := body.Capabilities
		if !c.Hop || !c.Git || c.GH || !c.WT || !c.Fab || !c.LinearAuth {
			t.Fatalf("unexpected capabilities: %+v", c)
		}
	})

	t.Run("default hop and linear probes reflect server state", func(t *testing.T) {
		isolateSettings(t)
		probeHealthHopFn = probeHealthHop
		probeHealthLinearAuthFn = func(s *Server) bool { return s.planConfigured() }
		probeHealthBinaryFn = func(context.Context, string) bool { return false }

		_, s := NewTestRouterAndServer(logger, nil, nil, "test-host")
		s.hop = &mockHopOps{listRes: hop.ListResult{Status: hop.StatusReady, Repos: []hop.Repo{{Name: "grid"}}}}
		s.SetPlanLinear(func() (PlanLinear, error) { return nil, nil })
		router := s.buildRouter()

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		var body struct {
			Capabilities HealthCapabilities `json:"capabilities"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !body.Capabilities.Hop || !body.Capabilities.LinearAuth {
			t.Fatalf("expected hop=true and linearAuth=true, got %+v", body.Capabilities)
		}

		s.hop = &mockHopOps{listRes: hop.ListResult{Status: hop.StatusUnconfigured}}
		s.SetPlanLinear(nil)
		rec2 := httptest.NewRecorder()
		router.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		var body2 struct {
			Capabilities HealthCapabilities `json:"capabilities"`
		}
		if err := json.NewDecoder(rec2.Body).Decode(&body2); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body2.Capabilities.Hop || body2.Capabilities.LinearAuth {
			t.Fatalf("expected hop=false and linearAuth=false, got %+v", body2.Capabilities)
		}
	})

	t.Run("default fast LookPath + config stat avoids spawning hop or fab subprocesses", func(t *testing.T) {
		isolateSettings(t)
		probeHealthHopFn = probeHealthHop
		probeHealthBinaryFn = probeHealthBinary
		probeHealthLinearAuthFn = func(s *Server) bool { return s.planConfigured() }

		binDir := t.TempDir()
		invokedMarker := filepath.Join(t.TempDir(), "invoked")
		for _, tool := range []string{"hop", "fab", "git", "wt"} {
			script := filepath.Join(binDir, tool)
			body := "#!/bin/sh\necho invoked >> " + invokedMarker + "\nexit 0\n"
			if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		hopCfg := filepath.Join(t.TempDir(), "hop.yaml")
		if err := os.WriteFile(hopCfg, []byte("repos: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", binDir)
		t.Setenv("HOP_CONFIG", hopCfg)

		router := NewTestRouter(logger, nil, nil, "test-host")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			Capabilities HealthCapabilities `json:"capabilities"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !body.Capabilities.Hop || !body.Capabilities.Git || body.Capabilities.GH || !body.Capabilities.WT || !body.Capabilities.Fab {
			t.Fatalf("unexpected LookPath/config capabilities: %+v", body.Capabilities)
		}
		if _, err := os.Stat(invokedMarker); !os.IsNotExist(err) {
			t.Fatalf("GET /api/health must not execute stub hop/fab binaries on hot path")
		}
	})
}
