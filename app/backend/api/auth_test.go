package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"grid/internal/gridstore"
)

func TestAPIAuthMiddleware(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router, srv := NewTestRouterAndServer(logger, nil, nil, "auth-test-host")
	store := gridstore.NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	svc := gridstore.NewService(store, nil, gridstore.ServiceOptions{})
	srv.SetGridService(svc)

	// Unconfigured: requests succeed without token.
	t.Setenv(EnvAPIToken, "")
	req := httptest.NewRequest(http.MethodGet, "/api/grid/host", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unconfigured GET /api/grid/host = %d, want 200", rec.Code)
	}

	// Configured via GRID_API_TOKEN: /api/health stays readable, /api/grid/* requires Bearer token.
	const token = "super-secret-grid-token-42"
	t.Setenv(EnvAPIToken, token)

	healthReq := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	healthRec := httptest.NewRecorder()
	router.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("GET /api/health with auth configured = %d, want 200", healthRec.Code)
	}

	// Missing token -> 401 before mutation.
	createBody := []byte(`{"expected_rev":0,"slug":"ws-unauth","name":"Unauth"}`)
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", bytes.NewReader(createBody))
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
	wrongReq := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", bytes.NewReader(createBody))
	wrongReq.Header.Set("Authorization", "Bearer wrong-token")
	wrongRec := httptest.NewRecorder()
	router.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token POST = %d, want 401", wrongRec.Code)
	}

	// Verify state.db was NOT mutated by rejected requests.
	ids, err := store.ListWorkspaceIDs()
	if err != nil || len(ids) != 0 {
		t.Fatalf("expected 0 workspaces after rejected requests, got %v (err=%v)", ids, err)
	}

	// Valid token -> 200 and mutates store.
	okReq := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", bytes.NewReader(createBody))
	okReq.Header.Set("Authorization", "Bearer "+token)
	okReq.Header.Set(HeaderAPIVersion, "1")
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid token POST = %d (%s), want 200", okRec.Code, okRec.Body.String())
	}
	ids, err = store.ListWorkspaceIDs()
	if err != nil || len(ids) != 1 {
		t.Fatalf("expected 1 workspace after valid request, got %v (err=%v)", ids, err)
	}

	// GET /api/grid/host also requires valid token.
	getNoTok := httptest.NewRequest(http.MethodGet, "/api/grid/host", nil)
	getNoTokRec := httptest.NewRecorder()
	router.ServeHTTP(getNoTokRec, getNoTok)
	if getNoTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/grid/host = %d, want 401", getNoTokRec.Code)
	}
}
