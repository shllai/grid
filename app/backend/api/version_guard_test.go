package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	_ "modernc.org/sqlite"
)

func TestCheckAPIVersionCompatibility(t *testing.T) {
	srv := CurrentAPIVersionInfo()

	if err := CheckAPIVersionCompatibility(2, 2, srv); err != nil {
		t.Fatalf("2..2 vs 2..2 failed: %v", err)
	}
	if err := CheckAPIVersionCompatibility(1, 2, srv); err != nil {
		t.Fatalf("1..2 vs 2..2 failed: %v", err)
	}
	if err := CheckAPIVersionCompatibility(1, 1, srv); err == nil {
		t.Fatal("1..1 vs 2..2 succeeded, want incompatible error")
	}
	if err := CheckAPIVersionCompatibility(2, 2, HealthAPIVersion{}); err == nil {
		t.Fatal("2..2 vs legacy empty server succeeded, want incompatible error")
	}
	if err := CheckAPIVersionCompatibility(0, 2, srv); err == nil {
		t.Fatal("0..2 client range succeeded, want invalid error")
	}
	if err := CheckAPIVersionCompatibility(2, 2, HealthAPIVersion{Min: 3, Max: 1}); err == nil {
		t.Fatal("3..1 server range succeeded, want invalid error")
	}
}

func newGuardTestServer(t *testing.T) (http.Handler, *Server, *gridpages.Store) {
	t.Helper()
	store := gridpages.NewIntegratedStore(filepath.Join(t.TempDir(), "grid"), gridpages.StoreOptions{DefaultName: "guard-host"})
	t.Cleanup(func() { _ = store.Close() })
	sv := gridpages.NewService(store, nil, gridpages.ServiceOptions{})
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

	pageBody := `{"expected_rev":1,"title":"Alpha","tab":{"kind":"webview","title":"W","webview":{"url":"https://example.org"}}}`

	// 1. Missing X-Grid-Api-Version header on mutating /api/* returns 426 incompatible_api_version.
	req := httptest.NewRequest(http.MethodPost, gridv2.PathPages, strings.NewReader(pageBody))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("missing header status = %d, want 426 (%s)", rec.Code, rec.Body.String())
	}

	// 2. Compatible header X-Grid-Api-Version: 2 succeeds.
	req = httptest.NewRequest(http.MethodPost, gridv2.PathPages, strings.NewReader(pageBody))
	req.Header.Set(HeaderAPIVersion, "2")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("version 2 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	beforeWS, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// 3. Malformed or empty headers return 400 invalid_api_version without mutating store.
	for _, bad := range []string{"", "0", "-1", "abc", "+2", "2.5", "9999999999999999999999999"} {
		r := httptest.NewRequest(http.MethodPost, gridv2.PathPages, strings.NewReader(pageBody))
		r.Header.Set(HeaderAPIVersion, bad)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("header %q: status = %d, want 400", bad, w.Code)
		}
		var body gridv2.APIError
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatalf("header %q: decode: %v", bad, err)
		}
		if body.Code != gridv2.ErrCodeInvalidAPIVersion {
			t.Errorf("header %q: code = %v, want %s", bad, body.Code, gridv2.ErrCodeInvalidAPIVersion)
		}
	}

	// Multiple X-Grid-Api-Version headers also return 400.
	multiReq := httptest.NewRequest(http.MethodPost, gridv2.PathPages, strings.NewReader(pageBody))
	multiReq.Header.Add(HeaderAPIVersion, "2")
	multiReq.Header.Add(HeaderAPIVersion, "2")
	multiRec := httptest.NewRecorder()
	router.ServeHTTP(multiRec, multiReq)
	if multiRec.Code != http.StatusBadRequest {
		t.Errorf("multiple headers status = %d, want 400", multiRec.Code)
	}

	// 4. Out-of-range integer versions (1, 3, 99) return 426 Upgrade Required without mutating store.
	for _, ver := range []string{"1", "3", "99"} {
		r := httptest.NewRequest(http.MethodPost, gridv2.PathPages, strings.NewReader(pageBody))
		r.Header.Set(HeaderAPIVersion, ver)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusUpgradeRequired {
			t.Errorf("version %s: status = %d, want 426", ver, w.Code)
		}
		var body gridv2.APIError
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatalf("version %s: decode: %v", ver, err)
		}
		if body.Code != gridv2.ErrCodeIncompatibleAPIVersion || body.API == nil || body.API.Min != 2 || body.API.Max != 2 {
			t.Errorf("version %s: body = %+v", ver, body)
		}
	}

	afterWS, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if afterWS.Rev != beforeWS.Rev || len(afterWS.PageOrder) != len(beforeWS.PageOrder) {
		t.Fatalf("store mutated on rejected writes: before=%d after=%d", beforeWS.Rev, afterWS.Rev)
	}

	// 5. GET /api/health is never blocked even with incompatible X-Grid-Api-Version.
	healthReq := httptest.NewRequest(http.MethodGet, gridv2.PathHealth, nil)
	healthReq.Header.Set(HeaderAPIVersion, "99")
	healthRec := httptest.NewRecorder()
	router.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Errorf("GET /api/health with version 99: status = %d, want 200", healthRec.Code)
	}
}

func TestCORSAllowsAPIVersionHeaderAndPreservesMethods(t *testing.T) {
	router, _, _ := newGuardTestServer(t)

	req := httptest.NewRequest(http.MethodOptions, gridv2.PathPages, nil)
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
	putReq := httptest.NewRequest(http.MethodOptions, gridv2.PathPages, nil)
	putReq.Header.Set("Origin", "https://example.com")
	putReq.Header.Set("Access-Control-Request-Method", "PUT")
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if got := putRec.Header().Get("Access-Control-Allow-Methods"); strings.Contains(got, "PUT") {
		t.Errorf("Access-Control-Allow-Methods = %q, must not allow PUT", got)
	}
}

func TestGridPagesIncompatibleSchemaReturns426WithoutMutatingDB(t *testing.T) {
	for _, storedVer := range []int{1, 2, gridv2.SchemaVersionCurrent + 1} {
		t.Run(fmt.Sprintf("v%d", storedVer), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "grid")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			dbPath := filepath.Join(dir, "state.db")
			db, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta VALUES ('schema_version', ?);`, fmt.Sprintf("%d", storedVer)); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			beforeRaw, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			beforeSum := sha256.Sum256(beforeRaw)

			store := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{})
			t.Cleanup(func() { _ = store.Close() })
			sv := gridpages.NewService(store, nil, gridpages.ServiceOptions{})
			router, srv := NewTestRouterAndServerWithOptions(
				slog.New(slog.NewTextHandler(io.Discard, nil)),
				&mockSessionFetcher{},
				&mockTmuxOps{},
				"guard-host",
				RouterOptions{ServerMode: ServerModeHeadless},
			)
			srv.SetGridService(sv)

			// Both read and write on non-v3 state.db fail closed with HTTP 426 incompatible_schema_version.
			getRec := httptest.NewRecorder()
			router.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, gridv2.PathWorkspace, nil))
			if getRec.Code != http.StatusUpgradeRequired {
				t.Fatalf("GET /api/grid/workspace on v%d = %d, want 426 (%s)", storedVer, getRec.Code, getRec.Body.String())
			}

			postReq := httptest.NewRequest(http.MethodPost, gridv2.PathPages, strings.NewReader(`{"expected_rev":1,"title":"Blocked","tab":{"kind":"webview","title":"W","webview":{"url":"https://example.org"}}}`))
			postReq.Header.Set(HeaderAPIVersion, "2")
			postRec := httptest.NewRecorder()
			router.ServeHTTP(postRec, postReq)
			if postRec.Code != http.StatusUpgradeRequired {
				t.Fatalf("POST /api/grid/pages on v%d = %d, want 426 (%s)", storedVer, postRec.Code, postRec.Body.String())
			}
			var body gridv2.APIError
			if err := json.NewDecoder(postRec.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if body.Code != gridv2.ErrCodeIncompatibleSchemaVersion ||
				body.StoredSchemaVersion == nil || *body.StoredSchemaVersion != storedVer ||
				body.SupportedSchemaVersion == nil || *body.SupportedSchemaVersion != gridv2.SchemaVersionCurrent {
				t.Fatalf("unexpected 426 body: %+v", body)
			}

			// File bytes MUST be strictly unmodified.
			afterRaw, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if sha256.Sum256(afterRaw) != beforeSum {
				t.Fatalf("incompatible state.db was modified on refusal!")
			}
		})
	}
}
