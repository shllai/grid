package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/gridstore"
	_ "modernc.org/sqlite"
)

func TestCheckAPIVersionCompatibility(t *testing.T) {
	srv := HealthAPIVersion{Current: 1, Min: 1, Max: 1, Header: HeaderAPIVersion}

	if err := CheckAPIVersionCompatibility(1, 1, srv); err != nil {
		t.Fatalf("1..1 vs 1..1 failed: %v", err)
	}
	if err := CheckAPIVersionCompatibility(1, 2, HealthAPIVersion{Current: 2, Min: 2, Max: 3}); err != nil {
		t.Fatalf("1..2 vs 2..3 failed: %v", err)
	}
	if err := CheckAPIVersionCompatibility(2, 2, srv); err == nil {
		t.Fatal("2..2 vs 1..1 succeeded, want incompatible error")
	}
	if err := CheckAPIVersionCompatibility(1, 1, HealthAPIVersion{}); err != nil {
		t.Fatalf("1..1 vs legacy empty server failed: %v", err)
	}
	if err := CheckAPIVersionCompatibility(2, 3, HealthAPIVersion{}); err == nil {
		t.Fatal("2..3 vs legacy server succeeded, want incompatible error")
	}
	if err := CheckAPIVersionCompatibility(0, 1, srv); err == nil {
		t.Fatal("0..1 client range succeeded, want invalid error")
	}
	if err := CheckAPIVersionCompatibility(1, 1, HealthAPIVersion{Min: 3, Max: 1}); err == nil {
		t.Fatal("3..1 server range succeeded, want invalid error")
	}
}

func newGuardTestServer(t *testing.T) (http.Handler, *Server, *gridstore.Store) {
	t.Helper()
	store := gridstore.NewStore(filepath.Join(t.TempDir(), "grid"))
	t.Cleanup(func() { _ = store.Close() })
	sv := gridstore.NewService(store, nil, gridstore.ServiceOptions{})
	router, srv := NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		&mockSessionFetcher{},
		&mockTmuxOps{},
		"guard-host",
		RouterOptions{ServerMode: ServerModeHeadless},
	)
	srv.SetGridService(sv)
	return router, srv, store
}

func TestAPIVersionGuardMiddleware(t *testing.T) {
	router, _, store := newGuardTestServer(t)

	// 1. Absent header is allowed (transition compatibility).
	req := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", strings.NewReader(`{"expected_rev":0,"slug":"alpha","name":"Alpha"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("absent header status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 2. Compatible header X-Grid-Api-Version: 1 succeeds.
	req = httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", strings.NewReader(`{"expected_rev":1,"slug":"beta","name":"Beta"}`))
	req.Header.Set(HeaderAPIVersion, "1")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("version 1 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	beforeHost, err := store.ReadHost()
	if err != nil {
		t.Fatal(err)
	}

	// 3. Malformed headers return 400 invalid_api_version without mutating store.
	for _, bad := range []string{"0", "-1", "abc", "+1", "1.5", "9999999999999999999999999"} {
		r := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", strings.NewReader(`{"expected_rev":2,"slug":"bad","name":"Bad"}`))
		r.Header.Set(HeaderAPIVersion, bad)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("header %q: status = %d, want 400", bad, w.Code)
		}
		var body map[string]any
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatalf("header %q: decode: %v", bad, err)
		}
		if body["code"] != "invalid_api_version" {
			t.Errorf("header %q: code = %v, want invalid_api_version", bad, body["code"])
		}
	}

	// Multiple X-Grid-Api-Version headers also return 400.
	multiReq := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", strings.NewReader(`{"expected_rev":2,"slug":"multi","name":"Multi"}`))
	multiReq.Header.Add(HeaderAPIVersion, "1")
	multiReq.Header.Add(HeaderAPIVersion, "2")
	multiRec := httptest.NewRecorder()
	router.ServeHTTP(multiRec, multiReq)
	if multiRec.Code != http.StatusBadRequest {
		t.Errorf("multiple headers status = %d, want 400", multiRec.Code)
	}

	// 4. Out-of-range integer versions return 426 Upgrade Required without mutating store.
	for _, ver := range []string{"2", "99"} {
		r := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", strings.NewReader(`{"expected_rev":2,"slug":"future","name":"Future"}`))
		r.Header.Set(HeaderAPIVersion, ver)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusUpgradeRequired {
			t.Errorf("version %s: status = %d, want 426", ver, w.Code)
		}
		var body struct {
			Code             string           `json:"code"`
			ClientAPIVersion int              `json:"clientApiVersion"`
			API              HealthAPIVersion `json:"api"`
		}
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatalf("version %s: decode: %v", ver, err)
		}
		if body.Code != "incompatible_api_version" || body.API.Min != 1 || body.API.Max != 1 {
			t.Errorf("version %s: body = %+v", ver, body)
		}
	}

	afterHost, err := store.ReadHost()
	if err != nil {
		t.Fatal(err)
	}
	if afterHost.Rev != beforeHost.Rev || len(afterHost.Workspaces) != len(beforeHost.Workspaces) {
		t.Fatalf("store mutated on rejected writes: before=%+v after=%+v", beforeHost, afterHost)
	}

	// 5. GET /api/health is never blocked even with incompatible X-Grid-Api-Version.
	healthReq := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	healthReq.Header.Set(HeaderAPIVersion, "99")
	healthRec := httptest.NewRecorder()
	router.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Errorf("GET /api/health with version 99: status = %d, want 200", healthRec.Code)
	}
}

func TestCORSAllowsAPIVersionHeaderAndPreservesMethods(t *testing.T) {
	router, _, _ := newGuardTestServer(t)

	req := httptest.NewRequest(http.MethodOptions, "/api/grid/workspaces", nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", HeaderAPIVersion)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 200/204", rec.Code)
	}
	allowHeaders := rec.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(strings.ToLower(allowHeaders), strings.ToLower(HeaderAPIVersion)) {
		t.Errorf("Access-Control-Allow-Headers = %q, want %s included", allowHeaders, HeaderAPIVersion)
	}

	// PUT remains rejected by CORS preflight (Constitution IX: [GET, POST, OPTIONS]).
	putReq := httptest.NewRequest(http.MethodOptions, "/api/grid/workspaces", nil)
	putReq.Header.Set("Origin", "https://example.com")
	putReq.Header.Set("Access-Control-Request-Method", "PUT")
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if got := putRec.Header().Get("Access-Control-Allow-Methods"); strings.Contains(got, "PUT") {
		t.Errorf("Access-Control-Allow-Methods = %q, must not allow PUT", got)
	}
}

func TestGridStoreIncompatibleSchemaReturns426(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grid")
	seed := gridstore.NewStore(dir)
	if _, _, _, err := seed.CreateWorkspace(gridstore.WorkspaceDoc{
		ID:        gridstore.NewWorkspaceID(),
		Slug:      "seed-ws",
		Name:      "Seed",
		TabOrder:  []string{},
		Tabs:      map[string]gridstore.Tab{},
		Surfaces:  map[string]gridstore.Surface{},
		Resources: map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{}); err != nil {
		t.Fatal(err)
	}
	// Bump schema_version to 2 directly in state.db and close.
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	futureVer := gridstore.SchemaVersionCurrent + 1
	db, err := sql.Open("sqlite", seed.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = ? WHERE key = 'schema_version'`, fmt.Sprintf("%d", futureVer)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	rolledBack := gridstore.NewStore(dir)
	t.Cleanup(func() { _ = rolledBack.Close() })
	sv := gridstore.NewService(rolledBack, nil, gridstore.ServiceOptions{})
	router, srv := NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		&mockSessionFetcher{},
		&mockTmuxOps{},
		"guard-host",
		RouterOptions{ServerMode: ServerModeHeadless},
	)
	srv.SetGridService(sv)

	// Read still works for diagnostics.
	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/grid/host", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/host on future schema = %d, want 200 (%s)", getRec.Code, getRec.Body.String())
	}

	// Write must fail closed with HTTP 426 incompatible_schema_version.
	postReq := httptest.NewRequest(http.MethodPost, "/api/grid/workspaces", strings.NewReader(`{"expected_rev":1,"slug":"new-ws","name":"New"}`))
	postRec := httptest.NewRecorder()
	router.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusUpgradeRequired {
		t.Fatalf("POST /api/grid/workspaces on future schema = %d, want 426 (%s)", postRec.Code, postRec.Body.String())
	}
	var body struct {
		Code                   string `json:"code"`
		StoredSchemaVersion    int    `json:"storedSchemaVersion"`
		SupportedSchemaVersion int    `json:"supportedSchemaVersion"`
	}
	if err := json.NewDecoder(postRec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != "incompatible_schema_version" || body.StoredSchemaVersion != futureVer || body.SupportedSchemaVersion != gridstore.SchemaVersionCurrent {
		t.Fatalf("unexpected 426 body: %+v", body)
	}

	// State remains untouched.
	hostAfter, err := rolledBack.ReadHost()
	if err != nil {
		t.Fatal(err)
	}
	if hostAfter.Rev != 1 || len(hostAfter.Workspaces) != 1 {
		t.Fatalf("state mutated after schema refusal: %+v", hostAfter)
	}
}
