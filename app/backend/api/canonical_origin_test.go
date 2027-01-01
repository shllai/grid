package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

func newOriginLifecycleTestHarness(t *testing.T, initialStoreOrigin string) (http.Handler, *Server, string) {
	t.Helper()
	isolateSettings(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router, srv := NewTestRouterAndServerWithOptions(
		logger,
		&mockSessionFetcher{},
		&mockTmuxOps{},
		"origin-host",
		RouterOptions{ServerMode: ServerModeHeadless},
	)
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "origin-host",
		CanonicalOrigin: initialStoreOrigin,
	})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	t.Cleanup(func() { _ = svc.Close() })
	srv.SetGridService(svc)

	ctx := context.Background()
	doc, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	created, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: doc.Rev,
		Title:       "Work",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Prefs"},
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	return router, srv, created.Tab.ID
}

func assertConsistentHostOrigin(t *testing.T, router http.Handler, srv *Server, tabID, wantOrigin string, wantSource CanonicalOriginSource) {
	t.Helper()

	gotOrigin, gotSource := srv.CanonicalOriginWithSource()
	if gotOrigin != wantOrigin || gotSource != wantSource {
		t.Fatalf("CanonicalOriginWithSource() = (%q, %q), want (%q, %q)", gotOrigin, gotSource, wantOrigin, wantSource)
	}

	// 1. GET /api/health (with spoofed headers that must be ignored)
	hReq := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	hReq.Host = "spoofed.example.com"
	hReq.Header.Set("X-Forwarded-Host", "evil-proxy.example.com")
	hReq.Header.Set("X-Forwarded-Proto", "https")
	hReq.Header.Set("Forwarded", "host=evil.example.com;proto=https")
	hRec := httptest.NewRecorder()
	router.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK {
		t.Fatalf("/api/health status = %d", hRec.Code)
	}
	var health map[string]any
	if err := json.NewDecoder(hRec.Body).Decode(&health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if wantOrigin == "" {
		if _, ok := health["canonicalUrl"]; ok {
			t.Fatalf("health.canonicalUrl = %v, want omitted", health["canonicalUrl"])
		}
		if _, ok := health["canonical_url"]; ok {
			t.Fatalf("health.canonical_url = %v, want omitted", health["canonical_url"])
		}
	} else {
		if health["canonicalUrl"] != wantOrigin || health["canonical_url"] != wantOrigin {
			t.Fatalf("health canonical = (%v, %v), want %q", health["canonicalUrl"], health["canonical_url"], wantOrigin)
		}
		if health["canonicalOriginSource"] != string(wantSource) {
			t.Fatalf("health canonicalOriginSource = %v, want %q", health["canonicalOriginSource"], wantSource)
		}
	}

	// 2. GET /api/tailscale/status
	tsRec := httptest.NewRecorder()
	router.ServeHTTP(tsRec, httptest.NewRequest(http.MethodGet, "/api/tailscale/status", nil))
	if tsRec.Code != http.StatusOK {
		t.Fatalf("/api/tailscale/status = %d", tsRec.Code)
	}
	var tsStatus tailnet.Status
	if err := json.NewDecoder(tsRec.Body).Decode(&tsStatus); err != nil {
		t.Fatalf("decode tailscale status: %v", err)
	}
	if tsStatus.CanonicalURL != wantOrigin {
		t.Fatalf("/api/tailscale/status canonicalUrl = %q, want %q", tsStatus.CanonicalURL, wantOrigin)
	}

	// 3. GET /api/grid/workspace & storage
	wsReq := httptest.NewRequest(http.MethodGet, "/api/grid/workspace", nil)
	wsReq.Header.Set(HeaderAPIVersion, "2")
	wsRec := httptest.NewRecorder()
	router.ServeHTTP(wsRec, wsReq)
	if wsRec.Code != http.StatusOK {
		t.Fatalf("/api/grid/workspace = %d (%s)", wsRec.Code, wsRec.Body.String())
	}
	var wsResp gridv2.ReconciledWorkspace
	if err := json.NewDecoder(wsRec.Body).Decode(&wsResp); err != nil {
		t.Fatalf("decode workspace: %v", err)
	}
	if wsResp.Workspace == nil || wsResp.Workspace.CanonicalOrigin != wantOrigin {
		t.Fatalf("workspace.canonical_origin = %q, want %q", wsResp.Workspace.CanonicalOrigin, wantOrigin)
	}
	tab := wsResp.Workspace.Tabs[tabID]
	wantTabURL := ""
	if wantOrigin != "" {
		wantTabURL = wantOrigin + "/" + tabID
	}
	if tab.CanonicalURL != wantTabURL {
		t.Fatalf("tab.canonical_url = %q, want %q", tab.CanonicalURL, wantTabURL)
	}

	// 4. GET /tab_<12> headless handoff (with spoofed headers)
	hoReq := httptest.NewRequest(http.MethodGet, "/"+tabID, nil)
	hoReq.Host = "evil.example.com"
	hoReq.Header.Set("X-Forwarded-Host", "evil.example.com")
	hoRec := httptest.NewRecorder()
	router.ServeHTTP(hoRec, hoReq)
	if wantOrigin == "" {
		if hoRec.Code != http.StatusNotFound {
			t.Fatalf("GET /%s without origin status = %d, want 404", tabID, hoRec.Code)
		}
	} else {
		if hoRec.Code != http.StatusOK {
			t.Fatalf("GET /%s status = %d, want 200", tabID, hoRec.Code)
		}
		wantHref := `href="grid://open?url=` + url.QueryEscape(wantTabURL) + `"`
		if !strings.Contains(hoRec.Body.String(), wantHref) {
			t.Fatalf("handoff HTML missing %s", wantHref)
		}
		if strings.Contains(hoRec.Body.String(), "evil.example.com") {
			t.Fatalf("handoff HTML leaked spoofed Host header")
		}
	}

	// 5. GET /api/grid/resolve
	if wantTabURL != "" {
		resReq := httptest.NewRequest(http.MethodGet, "/api/grid/resolve?target="+url.QueryEscape(wantTabURL), nil)
		resReq.Header.Set(HeaderAPIVersion, "2")
		resRec := httptest.NewRecorder()
		router.ServeHTTP(resRec, resReq)
		if resRec.Code != http.StatusOK {
			t.Fatalf("resolve(%q) status = %d, want 200 (%s)", wantTabURL, resRec.Code, resRec.Body.String())
		}
	}
	// Bare ID always resolves.
	bareReq := httptest.NewRequest(http.MethodGet, "/api/grid/resolve?target="+url.QueryEscape(tabID), nil)
	bareReq.Header.Set(HeaderAPIVersion, "2")
	bareRec := httptest.NewRecorder()
	router.ServeHTTP(bareRec, bareReq)
	if bareRec.Code != http.StatusOK {
		t.Fatalf("resolve(bare %q) status = %d, want 200", tabID, bareRec.Code)
	}
}

func assertResolveRejected(t *testing.T, router http.Handler, rawURL string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/grid/resolve?target="+url.QueryEscape(rawURL), nil)
	req.Header.Set(HeaderAPIVersion, "2")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("resolve(%q) status = %d, want 404 (%s)", rawURL, rec.Code, rec.Body.String())
	}
}

func postSettingsJSON(t *testing.T, router http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderAPIVersion, "2")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestCanonicalOriginLifecyclePrecedenceFallbackAndStaleClear(t *testing.T) {
	// Seed state.db with a stale persisted origin from a previous run.
	router, srv, tabID := newOriginLifecycleTestHarness(t, "https://stale-prev.example.org")

	// Startup sync with Tailscale off and no explicit override clears stale value immediately.
	srv.SetTailscaleStatus(tailnet.Status{State: tailnet.StateOff})
	assertConsistentHostOrigin(t, router, srv, tabID, "", OriginSourceNone)
	assertResolveRejected(t, router, "https://stale-prev.example.org/"+tabID)

	// Host tailscale serve becomes available while embedded tsnet is starting -> fallback active.
	srv.SetTailscaleStatus(tailnet.Status{
		State:                 tailnet.StateStarting,
		Enabled:               true,
		HostTailscaleServeURL: "https://serve.tail1234.ts.net",
		CanonicalURL:          "https://serve.tail1234.ts.net",
	})
	assertConsistentHostOrigin(t, router, srv, tabID, "https://serve.tail1234.ts.net", OriginSourceTailscaleServe)

	// Delayed embedded tsnet readiness overrides host tailscale serve; old serve URL rejected.
	srv.SetTailscaleStatus(tailnet.Status{
		State:                 tailnet.StateReady,
		Enabled:               true,
		URL:                   "https://hk-box.tail1234.ts.net",
		HostTailscaleServeURL: "https://serve.tail1234.ts.net",
		CanonicalURL:          "https://hk-box.tail1234.ts.net",
	})
	assertConsistentHostOrigin(t, router, srv, tabID, "https://hk-box.tail1234.ts.net", OriginSourceTSNet)
	assertResolveRejected(t, router, "https://serve.tail1234.ts.net/"+tabID)

	// Explicit canonical_origin via POST /api/settings overrides ready tsnet (with nondefault port).
	rec := postSettingsJSON(t, router, `{"canonical_origin":"https://custom.example.org:8443"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/settings valid canonical_origin = %d (%s)", rec.Code, rec.Body.String())
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "https://custom.example.org:8443", OriginSourceConfigured)
	assertResolveRejected(t, router, "https://hk-box.tail1234.ts.net/"+tabID)

	// Invalid explicit canonical_origin fails visibly with 400 and preserves current valid override.
	badRec := postSettingsJSON(t, router, `{"canonical_origin":"http://custom.example.org:8443"}`)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/settings invalid canonical_origin = %d, want 400", badRec.Code)
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "https://custom.example.org:8443", OriginSourceConfigured)

	// Removing explicit override returns cleanly to ready tsnet discovery!
	clearRec := postSettingsJSON(t, router, `{"canonical_origin":null}`)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("POST /api/settings clear canonical_origin = %d (%s)", clearRec.Code, clearRec.Body.String())
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "https://hk-box.tail1234.ts.net", OriginSourceTSNet)
	assertResolveRejected(t, router, "https://custom.example.org:8443/"+tabID)

	// Tailscale rename transitions through waiting_cert (falls back to remaining valid host serve!) -> ready on new FQDN.
	srv.SetTailscaleStatus(tailnet.Status{
		State:                 tailnet.StateWaitingCert,
		Enabled:               true,
		HostTailscaleServeURL: "https://serve.tail1234.ts.net",
		CanonicalURL:          "https://serve.tail1234.ts.net",
	})
	assertConsistentHostOrigin(t, router, srv, tabID, "https://serve.tail1234.ts.net", OriginSourceTailscaleServe)
	assertResolveRejected(t, router, "https://hk-box.tail1234.ts.net/"+tabID)

	srv.SetTailscaleStatus(tailnet.Status{
		State:                 tailnet.StateReady,
		Enabled:               true,
		URL:                   "https://hk-renamed.tail1234.ts.net",
		HostTailscaleServeURL: "https://serve.tail1234.ts.net",
		CanonicalURL:          "https://hk-renamed.tail1234.ts.net",
	})
	assertConsistentHostOrigin(t, router, srv, tabID, "https://hk-renamed.tail1234.ts.net", OriginSourceTSNet)
	assertResolveRejected(t, router, "https://hk-box.tail1234.ts.net/"+tabID)

	// Disabling tsnet while host tailscale serve remains respects the remaining valid origin.
	srv.SetTailscaleStatus(tailnet.Status{
		State:                 tailnet.StateOff,
		Enabled:               false,
		HostTailscaleServeURL: "https://serve.tail1234.ts.net",
		CanonicalURL:          "https://serve.tail1234.ts.net",
	})
	assertConsistentHostOrigin(t, router, srv, tabID, "https://serve.tail1234.ts.net", OriginSourceTailscaleServe)
	assertResolveRejected(t, router, "https://hk-renamed.tail1234.ts.net/"+tabID)

	// When host tailscale serve also disappears, host drops cleanly to ID-only.
	srv.SetTailscaleStatus(tailnet.Status{State: tailnet.StateOff, Enabled: false})
	assertConsistentHostOrigin(t, router, srv, tabID, "", OriginSourceNone)
	assertResolveRejected(t, router, "https://serve.tail1234.ts.net/"+tabID)
}

func TestCanonicalOriginInvalidFileReloadFailsClosed(t *testing.T) {
	router, srv, tabID := newOriginLifecycleTestHarness(t, "")
	srv.SetTailscaleStatus(tailnet.Status{
		State:        tailnet.StateReady,
		Enabled:      true,
		URL:          "https://hk-live.tail1234.ts.net",
		CanonicalURL: "https://hk-live.tail1234.ts.net",
	})
	assertConsistentHostOrigin(t, router, srv, tabID, "https://hk-live.tail1234.ts.net", OriginSourceTSNet)

	// Out-of-band invalid config.yaml edit fails closed (does not trust bad origin or silently fall back).
	bad := settings.ParseBytes([]byte("canonical_origin: \"https://127.0.0.1:8443\"\n"))
	if bad.CanonicalOriginError == "" {
		t.Fatal("expected CanonicalOriginError for IP literal")
	}
	if err := srv.ApplyCanonicalOriginSettings(bad); err != nil {
		t.Fatalf("ApplyCanonicalOriginSettings: %v", err)
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "", OriginSourceNone)
	assertResolveRejected(t, router, "https://hk-live.tail1234.ts.net/"+tabID)

	// Removing invalid config.yaml line returns cleanly to Tailscale discovery.
	if err := srv.ApplyCanonicalOriginSettings(settings.Default()); err != nil {
		t.Fatalf("ApplyCanonicalOriginSettings(default): %v", err)
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "https://hk-live.tail1234.ts.net", OriginSourceTSNet)
}

func TestCanonicalOriginConcurrentReconfigurationAndEventRaces(t *testing.T) {
	router, srv, tabID := newOriginLifecycleTestHarness(t, "")
	srv.SetTailscaleStatus(tailnet.Status{State: tailnet.StateOff})

	var wg sync.WaitGroup

	// Writer 1: rapid Tailscale status transitions.
	wg.Add(1)
	go func() {
		defer wg.Done()
		states := []tailnet.Status{
			{State: tailnet.StateStarting, Enabled: true},
			{State: tailnet.StateReady, Enabled: true, URL: "https://race-a.tail1234.ts.net"},
			{State: tailnet.StateWaitingCert, Enabled: true, HostTailscaleServeURL: "https://serve-race.tail1234.ts.net"},
			{State: tailnet.StateReady, Enabled: true, URL: "https://race-b.tail1234.ts.net", HostTailscaleServeURL: "https://serve-race.tail1234.ts.net"},
			{State: tailnet.StateOff, Enabled: false},
		}
		for i := 0; i < 20; i++ {
			srv.SetTailscaleStatus(states[i%len(states)])
		}
	}()

	// Writer 2: concurrent explicit settings patches (set, change, invalid, clear).
	wg.Add(1)
	go func() {
		defer wg.Done()
		patches := []string{
			`{"canonical_origin":"https://override-1.example.org:8443"}`,
			`{"canonical_origin":"http://invalid.example.org"}`,
			`{"canonical_origin":"https://override-2.example.org"}`,
			`{"canonical_origin":null}`,
		}
		for i := 0; i < 20; i++ {
			_ = postSettingsJSON(t, router, patches[i%len(patches)])
		}
	}()

	// Reader: concurrent health, workspace, handoff, and resolve requests.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			hRec := httptest.NewRecorder()
			router.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
			if hRec.Code != http.StatusOK {
				t.Errorf("/api/health status = %d", hRec.Code)
			}

			wsReq := httptest.NewRequest(http.MethodGet, "/api/grid/workspace", nil)
			wsReq.Header.Set(HeaderAPIVersion, "2")
			wsRec := httptest.NewRecorder()
			router.ServeHTTP(wsRec, wsReq)
			if wsRec.Code != http.StatusOK {
				t.Errorf("/api/grid/workspace status = %d", wsRec.Code)
			}

			hoRec := httptest.NewRecorder()
			router.ServeHTTP(hoRec, httptest.NewRequest(http.MethodGet, "/"+tabID, nil))
			if hoRec.Code != http.StatusOK && hoRec.Code != http.StatusNotFound {
				t.Errorf("/%s status = %d", tabID, hoRec.Code)
			}
		}
	}()

	wg.Wait()

	// After all concurrent transitions settle, pin final state and verify 100% consistency.
	srv.SetTailscaleStatus(tailnet.Status{
		State:        tailnet.StateReady,
		Enabled:      true,
		URL:          "https://final-ts.tail1234.ts.net",
		CanonicalURL: "https://final-ts.tail1234.ts.net",
	})
	rec := postSettingsJSON(t, router, `{"canonical_origin":"https://final-explicit.example.org:9443"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("final POST /api/settings = %d", rec.Code)
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "https://final-explicit.example.org:9443", OriginSourceConfigured)

	// Clear explicit override -> converges cleanly onto final Tailscale origin.
	rec = postSettingsJSON(t, router, `{"canonical_origin":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("final clear POST /api/settings = %d", rec.Code)
	}
	assertConsistentHostOrigin(t, router, srv, tabID, "https://final-ts.tail1234.ts.net", OriginSourceTSNet)
	assertResolveRejected(t, router, "https://final-explicit.example.org:9443/"+tabID)
}
