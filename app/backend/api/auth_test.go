package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func TestAPIAuthMiddleware(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router, srv := NewTestRouterAndServer(logger, nil, nil, "auth-test-host")
	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "auth-host"})
	t.Cleanup(func() { _ = store.Close() })
	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{})
	srv.SetGridService(svc)

	// Unconfigured: requests succeed without token.
	t.Setenv(EnvAPIToken, "")
	req := httptest.NewRequest(http.MethodGet, gridv2.PathWorkspace, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unconfigured GET %s = %d, want 200", gridv2.PathWorkspace, rec.Code)
	}

	// Configured via GRID_API_TOKEN: /api/health stays readable, /api/grid/* requires Bearer token.
	const token = "super-secret-grid-token-42"
	t.Setenv(EnvAPIToken, token)

	healthReq := httptest.NewRequest(http.MethodGet, gridv2.PathHealth, nil)
	healthRec := httptest.NewRecorder()
	router.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("GET /api/health with auth configured = %d, want 200", healthRec.Code)
	}

	// Missing token -> 401 before mutation.
	createBody := []byte(`{"expected_rev":1,"title":"Unauth","tab":{"kind":"webview","title":"W","webview":{"url":"https://example.org"}}}`)
	unauthReq := httptest.NewRequest(http.MethodPost, gridv2.PathPages, bytes.NewReader(createBody))
	unauthReq.Header.Set(HeaderAPIVersion, "2")
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST = %d, want 401", unauthRec.Code)
	}
	var errBody map[string]string
	if err := json.Unmarshal(unauthRec.Body.Bytes(), &errBody); err != nil || errBody["code"] != "unauthorized" {
		t.Fatalf("401 body = %s, want code=unauthorized", unauthRec.Body.String())
	}

	// Wrong token -> 401 before mutation.
	wrongReq := httptest.NewRequest(http.MethodPost, gridv2.PathPages, bytes.NewReader(createBody))
	wrongReq.Header.Set("Authorization", "Bearer wrong-token")
	wrongReq.Header.Set(HeaderAPIVersion, "2")
	wrongRec := httptest.NewRecorder()
	router.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token POST = %d, want 401", wrongRec.Code)
	}

	// Verify state.db was NOT mutated by rejected requests.
	wsDoc, err := store.ReadWorkspace(context.Background())
	if err != nil || len(wsDoc.PageOrder) != 0 {
		t.Fatalf("expected 0 pages after rejected requests, got %v (err=%v)", wsDoc.PageOrder, err)
	}

	// Valid token + API v2 header -> 200 and mutates store.
	okReq := httptest.NewRequest(http.MethodPost, gridv2.PathPages, bytes.NewReader(createBody))
	okReq.Header.Set("Authorization", "Bearer "+token)
	okReq.Header.Set(HeaderAPIVersion, "2")
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid token POST = %d (%s), want 200", okRec.Code, okRec.Body.String())
	}
	wsDoc, err = store.ReadWorkspace(context.Background())
	if err != nil || len(wsDoc.PageOrder) != 1 {
		t.Fatalf("expected 1 page after valid request, got %v (err=%v)", wsDoc.PageOrder, err)
	}

	// GET /api/grid/workspace also requires valid token.
	getNoTok := httptest.NewRequest(http.MethodGet, gridv2.PathWorkspace, nil)
	getNoTokRec := httptest.NewRecorder()
	router.ServeHTTP(getNoTokRec, getNoTok)
	if getNoTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET %s = %d, want 401", gridv2.PathWorkspace, getNoTokRec.Code)
	}
}
