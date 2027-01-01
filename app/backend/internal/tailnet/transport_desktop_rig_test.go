package tailnet

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type desktopRigHost struct {
	fqdn         string
	hostID       string
	name         string
	bearerToken  string
	cookieValue  string
	dialAddr     string
	srv          *httptest.Server
	outage       atomic.Bool
	sawProxyAuth atomic.Bool
	lastSNI      atomic.Value

	mu              sync.Mutex
	workers         map[string]int // target -> live worker count (created once per target)
	subscribeCount  int
	wsConnections   int
	receivedInputs  []string
	authRejections  int
	resourceLoads   int
	workspaceFetches int
}

func newDesktopRigHost(
	t *testing.T,
	pki *testPKI,
	fqdn string,
	certDNS string,
	hostID string,
	name string,
	bearerToken string,
	cookieValue string,
	tabs []map[string]any,
	reconciledTabs map[string]any,
	pageLayout map[string]any,
	focusedTabID string,
	visibleTabIDs []string,
) *desktopRigHost {
	t.Helper()
	h := &desktopRigHost{
		fqdn:        fqdn,
		hostID:      hostID,
		name:        name,
		bearerToken: bearerToken,
		cookieValue: cookieValue,
		workers:     make(map[string]int),
	}
	h.lastSNI.Store("")

	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}

	mux := http.NewServeMux()

	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		if h.bearerToken == "" {
			return true
		}
		got := strings.TrimSpace(r.Header.Get("Authorization"))
		if got == "Bearer "+h.bearerToken {
			return true
		}
		h.mu.Lock()
		h.authRejections++
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":  "unauthorized",
			"error": "Bearer token required",
		})
		return false
	}

	origin := "https://" + fqdn

	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "ok",
			"host_id":       h.hostID,
			"hostname":      h.name,
			"instanceName":  h.name,
			"canonicalUrl":  origin,
			"canonical_url": origin,
			"version":       "2.0.0-rig",
			"os":            "linux",
			"api": map[string]any{
				"current": 2,
				"min":     2,
				"max":     2,
				"header":  "X-Grid-Api-Version",
			},
			"host": map[string]any{
				"id":            h.hostID,
				"hostname":      h.name,
				"instanceName":  h.name,
				"canonicalUrl":  origin,
				"canonical_url": origin,
				"os":            "linux",
			},
		})
	})

	tabsMap := make(map[string]any, len(tabs))
	for _, tb := range tabs {
		id, _ := tb["id"].(string)
		tabsMap[id] = tb
	}

	buildWorkspaceResp := func() map[string]any {
		pageID := "pg_" + h.hostID[len("host_"):]
		return map[string]any{
			"store_state": "ok",
			"workspace": map[string]any{
				"schema_version":   3,
				"host_id":          h.hostID,
				"rev":              1,
				"updated_at":       "2027-01-01T00:00:00Z",
				"name":             h.name,
				"canonical_origin": origin,
				"default_cwd":      "/home/ubuntu",
				"selected_page_id": pageID,
				"page_order":       []string{pageID},
				"pages": map[string]any{
					pageID: map[string]any{
						"id":              pageID,
						"title":           h.name + " Page",
						"focused_pane_id": "pane_01JXYZ00000000000000000001",
						"focused_tab_id":  focusedTabID,
						"layout":          pageLayout,
						"created_at":      "2027-01-01T00:00:00Z",
						"updated_at":      "2027-01-01T00:00:00Z",
					},
				},
				"tabs":          tabsMap,
				"plan_bindings": []any{},
			},
			"tabs": reconciledTabs,
			"selection": map[string]any{
				"selected_page_id": pageID,
				"focused_tab_id":   focusedTabID,
				"visible_tab_ids":  visibleTabIDs,
			},
		}
	}

	mux.HandleFunc("/api/grid/workspace", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		h.mu.Lock()
		h.workspaceFetches++
		resp := buildWorkspaceResp()
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/api/grid/resolve", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if _, ok := tabsMap[target]; !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "tab_not_found", "error": "Tab not found"})
			return
		}
		pageID := "pg_" + h.hostID[len("host_"):]
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"host_id":       h.hostID,
			"page_id":       pageID,
			"tab_id":        target,
			"canonical_url": origin + "/" + target,
		})
	})

	var setActiveTabInLayout func(node map[string]any, tabID string) bool
	setActiveTabInLayout = func(node map[string]any, tabID string) bool {
		if node["type"] == "pane" {
			if ids, ok := node["tab_ids"].([]string); ok {
				for _, id := range ids {
					if id == tabID {
						node["active_tab_id"] = tabID
						return true
					}
				}
			}
			return false
		}
		if children, ok := node["children"].([]any); ok {
			for _, c := range children {
				if cm, ok := c.(map[string]any); ok && setActiveTabInLayout(cm, tabID) {
					return true
				}
			}
		}
		return false
	}

	var collectVisibleTabs func(node map[string]any) []string
	collectVisibleTabs = func(node map[string]any) []string {
		if node["type"] == "pane" {
			if id, ok := node["active_tab_id"].(string); ok && id != "" {
				return []string{id}
			}
			return nil
		}
		var out []string
		if children, ok := node["children"].([]any); ok {
			for _, c := range children {
				if cm, ok := c.(map[string]any); ok {
					out = append(out, collectVisibleTabs(cm)...)
				}
			}
		}
		return out
	}

	mux.HandleFunc("/api/grid/workspace/select", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		var req struct {
			PageID string `json:"page_id"`
			TabID  string `json:"tab_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		h.mu.Lock()
		if req.TabID != "" {
			focusedTabID = req.TabID
			setActiveTabInLayout(pageLayout, req.TabID)
			visibleTabIDs = collectVisibleTabs(pageLayout)
		}
		resp := buildWorkspaceResp()
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/api/cookie-check", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		gotCookie := ""
		if c, err := r.Cookie("grid_host"); err == nil {
			gotCookie = c.Value
		}
		http.SetCookie(w, &http.Cookie{
			Name:     "grid_host",
			Value:    h.cookieValue,
			Path:     "/",
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteNoneMode,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"host_id":         h.hostID,
			"fqdn":            h.fqdn,
			"sni":             r.TLS.ServerName,
			"cookie":          gotCookie,
			"saw_auth_header": strings.TrimSpace(r.Header.Get("Authorization")) != "",
			"saw_proxy_auth":  strings.TrimSpace(r.Header.Get("Proxy-Authorization")) != "",
		})
	})

	mux.HandleFunc("/present/doc.html", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		h.mu.Lock()
		h.resourceLoads++
		h.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>Bound Resource %s</title></head><body><div id="bound-resource-marker">BOUND_RESOURCE_OK:%s</div><script>window.__boundOrigin=window.location.origin;if(window.parent!==window){window.parent.postMessage({type:"bound-resource-loaded",fqdn:%q,origin:window.location.origin},"*");}</script></body></html>`, h.fqdn, h.fqdn, h.fqdn)
	})

	mux.HandleFunc("/ws/grid/terminals", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		h.mu.Lock()
		h.wsConnections++
		h.mu.Unlock()

		var eventSeq int64
		for {
			msgType, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if msgType != websocket.TextMessage {
				continue
			}
			var ctrl struct {
				Op       string `json:"op"`
				ID       int    `json:"id"`
				Target   string `json:"target"`
				Priority string `json:"priority"`
				Text     string `json:"text"`
				Key      string `json:"key"`
				Ts       int64  `json:"ts"`
			}
			if err := json.Unmarshal(data, &ctrl); err != nil {
				continue
			}
			switch ctrl.Op {
			case "ping":
				_ = conn.WriteJSON(map[string]any{"op": "pong", "ts": ctrl.Ts})
			case "subscribe":
				h.mu.Lock()
				h.subscribeCount++
				// Re-attaching to an existing target reuses the single remote worker (never duplicates).
				if h.workers[ctrl.Target] == 0 {
					h.workers[ctrl.Target] = 1
				}
				h.mu.Unlock()
				_ = conn.WriteJSON(map[string]any{
					"op":              "subscribed",
					"id":              ctrl.ID,
					"target":          ctrl.Target,
					"priority":        ctrl.Priority,
					"effectiveMaxFps": 60,
					"isOwner":         true,
				})
			case "inputText":
				h.mu.Lock()
				h.receivedInputs = append(h.receivedInputs, ctrl.Text)
				h.mu.Unlock()
				eventSeq++
				_ = conn.WriteJSON(map[string]any{
					"op":       "terminalEvent",
					"id":       ctrl.ID,
					"eventSeq": eventSeq,
					"event": map[string]any{
						"type":  "titleChanged",
						"title": "echo:" + ctrl.Text,
					},
				})
			case "inputKey":
				h.mu.Lock()
				h.receivedInputs = append(h.receivedInputs, "KEY:"+ctrl.Key)
				h.mu.Unlock()
				eventSeq++
				_ = conn.WriteJSON(map[string]any{
					"op":       "terminalEvent",
					"id":       ctrl.ID,
					"eventSeq": eventSeq,
					"event": map[string]any{
						"type":  "titleChanged",
						"title": "key:" + ctrl.Key,
					},
				})
			}
		}
	})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && r.TLS.ServerName != "" {
			h.lastSNI.Store(r.TLS.ServerName)
		}
		if strings.TrimSpace(r.Header.Get("Proxy-Authorization")) != "" {
			h.sawProxyAuth.Store(true)
		}
		if originHdr := r.Header.Get("Origin"); originHdr != "" {
			w.Header().Set("Access-Control-Allow-Origin", originHdr)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Grid-Api-Version")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})

	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{pki.issueLeaf(t, []string{certDNS}, nil)},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	h.srv = srv
	h.dialAddr = srv.Listener.Addr().String()
	return h
}

func (h *desktopRigHost) stats() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	workersCopy := make(map[string]int, len(h.workers))
	totalWorkers := 0
	for k, v := range h.workers {
		workersCopy[k] = v
		totalWorkers += v
	}
	inputsCopy := append([]string(nil), h.receivedInputs...)
	return map[string]any{
		"fqdn":             h.fqdn,
		"hostId":           h.hostID,
		"sni":              h.lastSNI.Load(),
		"sawProxyAuth":     h.sawProxyAuth.Load(),
		"workers":          workersCopy,
		"totalWorkers":     totalWorkers,
		"subscribeCount":   h.subscribeCount,
		"wsConnections":    h.wsConnections,
		"receivedInputs":   inputsCopy,
		"authRejections":   h.authRejections,
		"resourceLoads":    h.resourceLoads,
		"workspaceFetches": h.workspaceFetches,
	}
}

// TestTailnetDesktopIntegrationRig is an opt-in isolated rig
// (GRID_RUN_DESKTOP_RIG=1) driven by `app/desktop/tests/e2e/tailnet-desktop-integration.spec.ts`.
// It runs a real Go tailnet.Manager + TransportServer + local loopback control
// API (zero local terminal engines), two tailnet Grid v2 hosts (Host A with
// concurrent terminals + bound resource + unread state; Host B with host-scoped
// Bearer auth + isolated outage control), one direct independent HTTPS host,
// and one bad-cert tailnet host.
func TestTailnetDesktopIntegrationRig(t *testing.T) {
	if os.Getenv("GRID_RUN_DESKTOP_RIG") != "1" {
		t.Skip("set GRID_RUN_DESKTOP_RIG=1 to run the SHL-230 desktop integration rig")
	}

	pki := newTestPKI(t)

	hostA := newDesktopRigHost(
		t,
		pki,
		"vm-a.tail1234.ts.net",
		"vm-a.tail1234.ts.net",
		"host_aaaaaaaaaaaa",
		"VM Alpha",
		"",
		"cookie-alpha",
		[]map[string]any{
			{
				"id":            "tab_aaaaaaaaaaa1",
				"page_id":       "pg_aaaaaaaaaaaa",
				"kind":          "terminal",
				"title":         "Alpha Shell 1",
				"canonical_url": "https://vm-a.tail1234.ts.net/tab_aaaaaaaaaaa1",
				"terminal":      map[string]any{"spawn": map[string]any{"cwd": "/home/ubuntu", "cols": 100, "rows": 30}},
				"created_at":    "2027-01-01T00:00:00Z",
				"updated_at":    "2027-01-01T00:00:00Z",
			},
			{
				"id":            "tab_aaaaaaaaaaa2",
				"page_id":       "pg_aaaaaaaaaaaa",
				"kind":          "terminal",
				"title":         "Alpha Shell 2",
				"canonical_url": "https://vm-a.tail1234.ts.net/tab_aaaaaaaaaaa2",
				"terminal":      map[string]any{"spawn": map[string]any{"cwd": "/home/ubuntu", "cols": 100, "rows": 30}},
				"created_at":    "2027-01-01T00:00:00Z",
				"updated_at":    "2027-01-01T00:00:00Z",
			},
			{
				"id":            "tab_aaaaaaaaaaa3",
				"page_id":       "pg_aaaaaaaaaaaa",
				"kind":          "webview",
				"title":         "Alpha Docs",
				"canonical_url": "https://vm-a.tail1234.ts.net/tab_aaaaaaaaaaa3",
				"webview":       map[string]any{"url": "https://vm-a.tail1234.ts.net/present/doc.html"},
				"created_at":    "2027-01-01T00:00:00Z",
				"updated_at":    "2027-01-01T00:00:00Z",
			},
		},
		map[string]any{
			"tab_aaaaaaaaaaa1": map[string]any{
				"tab_id": "tab_aaaaaaaaaaa1",
				"kind":   "terminal",
				"state":  "live",
				"terminal": map[string]any{
					"cwd":             "/home/ubuntu",
					"foreground_comm": "zsh",
					"active_work":     false,
				},
			},
			"tab_aaaaaaaaaaa2": map[string]any{
				"tab_id": "tab_aaaaaaaaaaa2",
				"kind":   "terminal",
				"state":  "live",
				"terminal": map[string]any{
					"cwd":             "/home/ubuntu",
					"foreground_comm": "claude",
					"active_work":     true,
					"agent": map[string]any{
						"state":         "waiting",
						"agent_session": "claude:alpha-unread",
					},
				},
			},
			"tab_aaaaaaaaaaa3": map[string]any{
				"tab_id": "tab_aaaaaaaaaaa3",
				"kind":   "webview",
				"state":  "live",
			},
		},
		map[string]any{
			"type":    "split",
			"dir":     "h",
			"weights": []float64{0.5, 0.5},
			"children": []any{
				map[string]any{
					"type":          "pane",
					"id":            "pane_01JXYZ00000000000000000001",
					"active_tab_id": "tab_aaaaaaaaaaa1",
					"tab_ids":       []string{"tab_aaaaaaaaaaa1", "tab_aaaaaaaaaaa3"},
				},
				map[string]any{
					"type":          "pane",
					"id":            "pane_01JXYZ00000000000000000002",
					"active_tab_id": "tab_aaaaaaaaaaa2",
					"tab_ids":       []string{"tab_aaaaaaaaaaa2"},
				},
			},
		},
		"tab_aaaaaaaaaaa1",
		[]string{"tab_aaaaaaaaaaa1", "tab_aaaaaaaaaaa2"},
	)

	hostB := newDesktopRigHost(
		t,
		pki,
		"vm-b.tail1234.ts.net",
		"vm-b.tail1234.ts.net",
		"host_bbbbbbbbbbbb",
		"VM Beta",
		"secret-host-b",
		"cookie-beta",
		[]map[string]any{
			{
				"id":            "tab_bbbbbbbbbbbb",
				"page_id":       "pg_bbbbbbbbbbbb",
				"kind":          "terminal",
				"title":         "Beta Build",
				"canonical_url": "https://vm-b.tail1234.ts.net/tab_bbbbbbbbbbbb",
				"terminal":      map[string]any{"spawn": map[string]any{"cwd": "/srv/build", "cols": 100, "rows": 30}},
				"created_at":    "2027-01-01T00:00:00Z",
				"updated_at":    "2027-01-01T00:00:00Z",
			},
		},
		map[string]any{
			"tab_bbbbbbbbbbbb": map[string]any{
				"tab_id": "tab_bbbbbbbbbbbb",
				"kind":   "terminal",
				"state":  "live",
				"terminal": map[string]any{
					"cwd":             "/srv/build",
					"foreground_comm": "bash",
					"active_work":     false,
				},
			},
		},
		map[string]any{
			"type":          "pane",
			"id":            "pane_01JXYZ00000000000000000001",
			"active_tab_id": "tab_bbbbbbbbbbbb",
			"tab_ids":       []string{"tab_bbbbbbbbbbbb"},
		},
		"tab_bbbbbbbbbbbb",
		[]string{"tab_bbbbbbbbbbbb"},
	)

	badCertHost := newDesktopRigHost(
		t,
		pki,
		"badcert.tail1234.ts.net",
		"wrong-name.tail1234.ts.net",
		"host_dddddddddddd",
		"Bad Cert VM",
		"",
		"cookie-bad",
		nil,
		map[string]any{},
		map[string]any{},
		"",
		nil,
	)

	// Independently reachable direct HTTPS host (works with ZERO local gridd).
	directHTTPS := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":       "ok",
			"host_id":      "host_cccccccccccc",
			"hostname":     "direct-https",
			"instanceName": "Direct HTTPS",
			"version":      "2.0.0-rig",
			"api":          map[string]any{"current": 2, "min": 2, "max": 2, "header": "X-Grid-Api-Version"},
		})
	}))
	directHTTPS.TLS = &tls.Config{
		Certificates: []tls.Certificate{pki.issueLeaf(t, []string{"direct.grid.test"}, []net.IP{net.ParseIP("127.0.0.1")})},
	}
	directHTTPS.StartTLS()
	defer directHTTPS.Close()
	_, directPort, _ := net.SplitHostPort(directHTTPS.Listener.Addr().String())
	directHTTPSOrigin := fmt.Sprintf("https://direct.grid.test:%s", directPort)

	var approvalCalls atomic.Int32
	var localEnginesStarted atomic.Int32

	mgr := NewManager(ManagerOptions{
		StateDir:   filepath.Join(t.TempDir(), "tsnet"),
		OSHostname: "client-mac",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewBackend: func(opts BackendOptions) Backend {
			fb := newFakeBackend(opts)
			fb.snap = BackendSnapshot{
				BackendState: "Running",
				FQDN:         "grid-client.tail1234.ts.net.",
				Tailnet:      "tail1234.ts.net",
				CertDomains:  []string{"grid-client.tail1234.ts.net"},
				SelfUserID:   42,
			}
			fb.dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
				switch addr {
				case "vm-a.tail1234.ts.net:443":
					if hostA.outage.Load() {
						return nil, fmt.Errorf("simulated outage for %s", addr)
					}
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, hostA.dialAddr)
				case "vm-b.tail1234.ts.net:443":
					if hostB.outage.Load() {
						return nil, fmt.Errorf("simulated outage for %s", addr)
					}
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, hostB.dialAddr)
				case "badcert.tail1234.ts.net:443":
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, badCertHost.dialAddr)
				default:
					return nil, fmt.Errorf("remote tailnet DNS NXDOMAIN for %s", addr)
				}
			}
			return fb
		},
	})
	defer func() { _ = mgr.Close(context.Background()) }()
	mgr.Start(context.Background(), Config{Enabled: true})
	waitForState(t, mgr, StateReady)

	tmpDir := t.TempDir()
	caPath := filepath.Join(tmpDir, "ca.pem")
	if err := os.WriteFile(caPath, pki.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(tmpDir, "config")
	stateDir := filepath.Join(tmpDir, "state")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "grid"), 0o700); err != nil {
		t.Fatal(err)
	}
	hostsPath := filepath.Join(configDir, "hosts.yaml")
	hostsYaml := fmt.Sprintf(`version: 2
hosts:
  - url: https://vm-a.tail1234.ts.net
    host_id: host_aaaaaaaaaaaa
  - url: https://vm-b.tail1234.ts.net
    host_id: host_bbbbbbbbbbbb
  - url: %s
    host_id: host_cccccccccccc
default_host: host_aaaaaaaaaaaa
cache:
  host_aaaaaaaaaaaa:
    name: VM Alpha
    instance_color: blue-3
  host_bbbbbbbbbbbb:
    name: VM Beta
    instance_color: green-3
  host_cccccccccccc:
    name: Direct HTTPS
    instance_color: amber-3
`, directHTTPSOrigin)
	if err := os.WriteFile(hostsPath, []byte(hostsYaml), 0o644); err != nil {
		t.Fatal(err)
	}
	descPath := filepath.Join(stateDir, "grid", "tailnet-transport.json")

	policy := NewDestinationPolicy(DestinationPolicyOptions{
		HostsPath:     hostsPath,
		TailnetSuffix: func() string { return mgr.Status().Tailnet },
	})

	var mu sync.Mutex
	var activeSrv *TransportServer

	// Headless local gridd control server (zero local terminal engines).
	localControlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		srv := activeSrv
		mu.Unlock()
		switch r.URL.Path {
		case "/api/tailscale/transport/status":
			w.Header().Set("Content-Type", "application/json")
			if srv == nil {
				_ = json.NewEncoder(w).Encode(TransportServerStatus{
					Available:       false,
					Protocol:        TransportProtocolHTTPConnect,
					Ready:           false,
					CanReachHosts:   false,
					CanReceiveLinks: false,
					TailscaleState:  "off",
				})
				return
			}
			st := srv.Status()
			st.CanReceiveLinks = false
			_ = json.NewEncoder(w).Encode(st)
		case "/api/tailscale/transport/approve":
			if srv == nil || !srv.ValidateControlToken(strings.TrimSpace(r.Header.Get(TransportTokenHeader))) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Origin     string `json:"origin"`
				Purpose    string `json:"purpose"`
				TTLSeconds int    `json:"ttl_seconds"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			purpose, err := ParseApprovalPurpose(req.Purpose)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			grant, err := policy.Approve(req.Origin, purpose, time.Duration(req.TTLSeconds)*time.Second)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			approvalCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(grant)
		case "/api/tailscale/transport/revoke":
			if srv == nil || !srv.ValidateControlToken(strings.TrimSpace(r.Header.Get(TransportTokenHeader))) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Origin string `json:"origin"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"revoked": policy.Revoke(req.Origin)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer localControlSrv.Close()

	startTransport := func() (TransportDescriptor, error) {
		mu.Lock()
		defer mu.Unlock()
		srv := NewTransportServer(TransportServerOptions{
			Dialer:         mgr,
			Policy:         policy,
			DescriptorPath: descPath,
			DaemonOrigin:   localControlSrv.URL,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		desc, err := srv.Start()
		if err != nil {
			return TransportDescriptor{}, err
		}
		activeSrv = srv
		return desc, nil
	}
	stopTransport := func() error {
		mu.Lock()
		srv := activeSrv
		activeSrv = nil
		mu.Unlock()
		if srv == nil {
			return nil
		}
		return srv.Close(context.Background())
	}

	desc, err := startTransport()
	if err != nil {
		t.Fatalf("startTransport: %v", err)
	}
	defer func() { _ = stopTransport() }()

	emit := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(os.Stdout, "RIG_EVENT %s\n", string(b))
		_ = os.Stdout.Sync()
	}

	emit(map[string]any{
		"event":          "ready",
		"configDir":      configDir,
		"stateDir":       stateDir,
		"descriptorPath": descPath,
		"descriptor":     desc,
		"caPath":         caPath,
		"hostA":          "https://vm-a.tail1234.ts.net",
		"hostB":          "https://vm-b.tail1234.ts.net",
		"directHttpsUrl": directHTTPSOrigin,
		"badCertHost":    "https://badcert.tail1234.ts.net",
	})

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		cmd := strings.TrimSpace(scanner.Text())
		switch cmd {
		case "outage_host_b":
			hostB.outage.Store(true)
			hostB.srv.CloseClientConnections()
			emit(map[string]any{"event": "host_b_outage"})
		case "restore_host_b":
			hostB.outage.Store(false)
			emit(map[string]any{"event": "host_b_restored"})
		case "stop_transport":
			_ = stopTransport()
			emit(map[string]any{"event": "transport_stopped"})
		case "start_transport":
			nextDesc, serr := startTransport()
			if serr != nil {
				emit(map[string]any{"event": "error", "error": serr.Error()})
				continue
			}
			emit(map[string]any{"event": "transport_started", "descriptor": nextDesc})
		case "stats":
			emit(map[string]any{
				"event":               "stats",
				"hostA":               hostA.stats(),
				"hostB":               hostB.stats(),
				"approvalCalls":       approvalCalls.Load(),
				"localEnginesStarted": localEnginesStarted.Load(),
			})
		case "quit":
			emit(map[string]any{"event": "bye"})
			return
		}
	}
}
