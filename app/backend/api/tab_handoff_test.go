package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/tailnet"
)

func newTestHeadlessRouter(t *testing.T, tailnetOrigin string, storeOrigin string) (http.Handler, *Server) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router, srv := NewTestRouterAndServerWithOptions(
		logger,
		&mockSessionFetcher{},
		&mockTmuxOps{},
		"test-host",
		RouterOptions{ServerMode: ServerModeHeadless},
	)
	if tailnetOrigin != "" {
		srv.SetTailnet(&mockTailnetController{
			status: tailnet.Status{State: tailnet.StateReady, Enabled: true, CanonicalURL: tailnetOrigin},
		})
	}
	if storeOrigin != "" {
		st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
			DefaultName:     "test-host",
			CanonicalOrigin: storeOrigin,
		})
		svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
		t.Cleanup(func() { _ = svc.Close() })
		srv.SetGridService(svc)
	}
	return router, srv
}

func TestHeadlessTabHandoff_ServesMinimalHTMLWithTrustedOrigin(t *testing.T) {
	router, _ := newTestHeadlessRouter(t, "HTTPS://Grid.Example.ORG:443", "")

	req := httptest.NewRequest(http.MethodGet, "/tab_7kf3m9x2qp4d", nil)
	// Spoofed Host / X-Forwarded-Host must never influence the launch target.
	req.Host = "evil.example.com"
	req.Header.Set("X-Forwarded-Host", "evil-proxy.example.com")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("Content-Security-Policy = %q, want strict CSP", csp)
	}

	wantCanonical := "https://grid.example.org/tab_7kf3m9x2qp4d"
	wantLaunch := `href="grid://open?url=https%3A%2F%2Fgrid.example.org%2Ftab_7kf3m9x2qp4d"`
	wantDownload := `href="https://github.com/shllai/grid/releases/latest"`

	if !strings.Contains(body, wantCanonical) {
		t.Errorf("body missing canonical URL %q", wantCanonical)
	}
	if !strings.Contains(body, wantLaunch) {
		t.Errorf("body missing trusted launch href %s\nbody:\n%s", wantLaunch, body)
	}
	if !strings.Contains(body, wantDownload) {
		t.Errorf("body missing Download Grid href %s", wantDownload)
	}
	if !strings.Contains(body, "Open in Grid") || !strings.Contains(body, "Download Grid") {
		t.Errorf("body missing Open in Grid / Download Grid labels")
	}
	if strings.Contains(body, "evil.example.com") || strings.Contains(body, "evil-proxy.example.com") {
		t.Errorf("spoofed Host / X-Forwarded-Host leaked into response")
	}
}

func TestHeadlessTabHandoff_NonDefaultPortAndStoreOriginFallback(t *testing.T) {
	router, srv := newTestHeadlessRouter(t, "", "https://hk-aws-01.bat-ordinal.ts.net:8443")

	// Seed a private Tab title in the store and enable GRID_API_TOKEN to prove
	// browser GET /tab_<12> neither requires auth nor leaks private Tab metadata.
	srv.SetAPIToken("super-secret-token")
	svc := srv.GridService()
	doc, err := svc.Store().ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: doc.Rev,
		Title:       "TopSecretPage",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabSettings,
			Title: "TopSecretTabTitle",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/"+created.Tab.ID, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	wantLaunch := "grid://open?url=https%3A%2F%2Fhk-aws-01.bat-ordinal.ts.net%3A8443%2F" + created.Tab.ID
	if !strings.Contains(body, wantLaunch) {
		t.Errorf("body missing nondefault-port launch href %q", wantLaunch)
	}
	if strings.Contains(body, "TopSecretTabTitle") || strings.Contains(body, "TopSecretPage") {
		t.Errorf("handoff HTML leaked private Tab/Page metadata")
	}
}

func TestHeadlessTabHandoff_RejectsQueryAndRedirectParams(t *testing.T) {
	router, _ := newTestHeadlessRouter(t, "https://grid.example.org", "")

	for _, target := range []string{
		"/tab_7kf3m9x2qp4d?redirect=https://evil.example.com",
		"/tab_7kf3m9x2qp4d?url=javascript:alert(1)",
		"/tab_7kf3m9x2qp4d?",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s: status = %d, want 400 (%s)", target, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "evil.example.com") || strings.Contains(rec.Body.String(), "javascript:") {
			t.Errorf("GET %s: echoed query payload in response", target)
		}
	}
}

func TestHeadlessTabHandoff_FailsClosedWithoutRegisteredOrigin(t *testing.T) {
	router, _ := newTestHeadlessRouter(t, "", "")

	req := httptest.NewRequest(http.MethodGet, "/tab_7kf3m9x2qp4d", nil)
	req.Host = "forged.example.org"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 when no canonical HTTPS origin exists", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "grid://") || strings.Contains(body, "forged.example.org") {
		t.Errorf("forged origin or grid:// link emitted without registered HTTPS origin: %s", body)
	}
}

func TestHeadlessTabHandoff_InvalidPathsAndUnrelatedRoutes(t *testing.T) {
	router, _ := newTestHeadlessRouter(t, "https://grid.example.org", "")

	for _, badPath := range []string{
		"/tab_short",
		"/tab_INVALID12345",
		"/tab_7kf3m9x2qp4d/",
		"/tab_7kf3m9x2qp4d/extra",
		"/_grid/tab_7kf3m9x2qp4d",
		"/pg_3mx8k4qp9w2d",
		"/workspace/default",
		"/%74ab_7kf3m9x2qp4d",
	} {
		req := httptest.NewRequest(http.MethodGet, badPath, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status = %d, want 404", badPath, rec.Code)
		}
		var errBody map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
			t.Errorf("GET %s: expected JSON headless_server 404, got %q", badPath, rec.Body.String())
		} else if errBody["code"] != "headless_server" {
			t.Errorf("GET %s: code = %q, want headless_server", badPath, errBody["code"])
		}
	}

	// Unrelated /api/health route remains unaffected.
	healthReq := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	healthRec := httptest.NewRecorder()
	router.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200", healthRec.Code)
	}
}

func TestTransitionMode_ServesSPAOnCanonicalTabPath(t *testing.T) {
	_, cleanup := setupSPADir(t)
	defer cleanup()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router, srv := NewTestRouterAndServerWithOptions(
		logger,
		&mockSessionFetcher{},
		&mockTmuxOps{},
		"test-host",
		RouterOptions{ServerMode: ServerModeTransition},
	)
	srv.SetTailnet(&mockTailnetController{
		status: tailnet.Status{State: tailnet.StateReady, Enabled: true, CanonicalURL: "https://grid.example.org"},
	})

	req := httptest.NewRequest(http.MethodGet, "/tab_7kf3m9x2qp4d", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "<html>SPA</html>" {
		t.Errorf("transition mode body = %q, want SPA index.html", rec.Body.String())
	}
}
