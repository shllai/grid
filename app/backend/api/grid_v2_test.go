package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func loadGridV2Fixture(t *testing.T, name string, dst any) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "configs", "fixtures", "grid-v2", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode fixture %s: %v", path, err)
	}
}

func assertNoForbiddenKeys(t *testing.T, endpoint string, raw []byte, forbidden []string) {
	t.Helper()
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("%s: invalid JSON: %v (%s)", endpoint, err, string(raw))
	}
	forbSet := make(map[string]struct{}, len(forbidden))
	for _, k := range forbidden {
		forbSet[k] = struct{}{}
	}
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				if _, bad := forbSet[k]; bad {
					t.Errorf("%s: forbidden private key %q leaked at %s.%s", endpoint, k, path, k)
				}
				walk(val, path+"."+k)
			}
		case []any:
			for _, item := range x {
				walk(item, path+"[]")
			}
		}
	}
	walk(parsed, "$")
}

func doV2Req(t *testing.T, baseURL, method, path string, headers map[string]string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, baseURL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func TestGridV2Handler_APIVersionFixtureMatrix(t *testing.T) {
	var fixture struct {
		RequestCases []struct {
			Name           string   `json:"name"`
			Method         string   `json:"method"`
			Path           string   `json:"path"`
			Headers        []string `json:"headers"`
			ExpectedStatus int      `json:"expected_status"`
			ExpectedCode   string   `json:"expected_code"`
		} `json:"request_cases"`
	}
	loadGridV2Fixture(t, "api-version.json", &fixture)

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "ver-host"})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	defer func() { _ = svc.Close() }()

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{}))
	defer srv.Close()

	for _, tc := range fixture.RequestCases {
		t.Run(tc.Name, func(t *testing.T) {
			var body io.Reader
			if tc.Method == http.MethodPost {
				// Valid create-tab solo body so allowed cases return 200 OK.
				doc, _ := st.ReadWorkspace(context.Background())
				raw, _ := json.Marshal(gridv2.CreateTabReq{
					ExpectedRev: doc.Rev,
					Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementSolo, PageTitle: "Solo"},
					Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Settings"},
				})
				body = bytes.NewReader(raw)
			}
			req, err := http.NewRequest(tc.Method, srv.URL+tc.Path, body)
			if err != nil {
				t.Fatal(err)
			}
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			for _, v := range tc.Headers {
				req.Header.Add(gridv2.HeaderAPIVersion, v)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			rawResp, _ := io.ReadAll(resp.Body)

			if tc.ExpectedStatus == 0 {
				// Allowed by version guard (200 or 405 for OPTIONS without CORS).
				if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUpgradeRequired {
					t.Fatalf("expected request allowed, got %d: %s", resp.StatusCode, string(rawResp))
				}
				return
			}
			if resp.StatusCode != tc.ExpectedStatus {
				t.Fatalf("status = %d, want %d (body: %s)", resp.StatusCode, tc.ExpectedStatus, string(rawResp))
			}
			var apiErr gridv2.APIError
			if err := json.Unmarshal(rawResp, &apiErr); err != nil {
				t.Fatalf("decode APIError: %v (%s)", err, string(rawResp))
			}
			if string(apiErr.Code) != tc.ExpectedCode {
				t.Fatalf("error code = %q, want %q", apiErr.Code, tc.ExpectedCode)
			}
			if apiErr.API == nil || apiErr.API.Current != 2 || apiErr.API.Min != 2 || apiErr.API.Max != 2 {
				t.Fatalf("expected api version range 2..2 in error, got %+v", apiErr.API)
			}
		})
	}
}

func TestGridV2Handler_AuthAndIncompatibleSchema(t *testing.T) {
	// 1. Bearer token auth enforcement.
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "auth-host"})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	defer func() { _ = svc.Close() }()

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{APIToken: "secret-v2-token"}))
	defer srv.Close()

	// Health is exempt from token auth.
	status, _ := doV2Req(t, srv.URL, http.MethodGet, gridv2.PathHealth, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200", status)
	}
	// Missing token -> 401 unauthorized.
	status, raw := doV2Req(t, srv.URL, http.MethodGet, gridv2.PathWorkspace, map[string]string{
		gridv2.HeaderAPIVersion: "2",
	}, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401 (%s)", status, string(raw))
	}
	var ae gridv2.APIError
	_ = json.Unmarshal(raw, &ae)
	if ae.Code != gridv2.ErrCodeUnauthorized {
		t.Fatalf("code = %q, want unauthorized", ae.Code)
	}
	// Valid token -> 200 OK.
	status, _ = doV2Req(t, srv.URL, http.MethodGet, gridv2.PathWorkspace, map[string]string{
		gridv2.HeaderAPIVersion: "2",
		"Authorization":         "Bearer secret-v2-token",
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200", status)
	}

	// 2. Incompatible schema v2 DB -> 426 incompatible_schema_version.
	v2Dir := t.TempDir()
	rawDB, err := sql.Open("sqlite", filepath.Join(v2Dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = rawDB.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`)
	_, _ = rawDB.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', '2');`)
	_ = rawDB.Close()

	badSt := gridpages.NewStore(v2Dir, gridpages.StoreOptions{})
	badSvc := gridpages.NewService(badSt, nil, gridpages.ServiceOptions{})
	defer func() { _ = badSvc.Close() }()
	badSrv := httptest.NewServer(NewGridV2Handler(badSvc, GridV2HandlerOptions{}))
	defer badSrv.Close()

	status, raw = doV2Req(t, badSrv.URL, http.MethodGet, gridv2.PathWorkspace, map[string]string{
		gridv2.HeaderAPIVersion: "2",
	}, nil)
	if status != http.StatusUpgradeRequired {
		t.Fatalf("incompatible schema status = %d, want 426 (%s)", status, string(raw))
	}
	var schemaAE gridv2.APIError
	_ = json.Unmarshal(raw, &schemaAE)
	if schemaAE.Code != gridv2.ErrCodeIncompatibleSchemaVersion ||
		schemaAE.StoredSchemaVersion == nil || *schemaAE.StoredSchemaVersion != 2 ||
		schemaAE.SupportedSchemaVersion == nil || *schemaAE.SupportedSchemaVersion != 3 {
		t.Fatalf("unexpected schema error envelope: %+v", schemaAE)
	}
}

func TestGridV2Handler_LayoutOperationsFixturesAndPrivateKeyAudit(t *testing.T) {
	var wsFixture struct {
		ForbiddenPrivateKeys []string `json:"forbidden_private_keys"`
	}
	loadGridV2Fixture(t, "workspace.json", &wsFixture)
	forbidden := wsFixture.ForbiddenPrivateKeys

	cleaner := gridv2.TabBindingCleanerFunc(func(_ context.Context, _ gridv2.SQLTx, tabID string) (gridv2.TabBindingCleanupResult, error) {
		return gridv2.TabBindingCleanupResult{
			ClearedOperatorPlanKeys: []string{"shllai:960a9fcf1722"},
			DeletedIssueLinks:       1,
		}, nil
	})
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "aws-01",
		CanonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
		BindingCleaner:  cleaner,
	})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	defer func() { _ = svc.Close() }()

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{}))
	defer srv.Close()

	v2Headers := map[string]string{gridv2.HeaderAPIVersion: "2"}

	// GET /api/grid/workspace
	status, raw := doV2Req(t, srv.URL, http.MethodGet, gridv2.PathWorkspace, v2Headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET workspace = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "GET /api/grid/workspace", raw, forbidden)
	var rec gridv2.ReconciledWorkspace
	_ = json.Unmarshal(raw, &rec)
	hostID := rec.Workspace.HostID
	rev := rec.Workspace.Rev

	// POST /api/grid/workspace/update
	newName := "aws-01-prod"
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathWorkspaceUpdate, v2Headers, gridv2.UpdateWorkspaceReq{
		ExpectedRev: rev,
		OpID:        "op_http_ws_update",
		Name:        &newName,
	})
	if status != http.StatusOK {
		t.Fatalf("workspace update = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/workspace/update", raw, forbidden)
	var wsMut gridv2.WorkspaceMutationResp
	_ = json.Unmarshal(raw, &wsMut)
	rev = wsMut.Workspace.Rev

	// GET /api/grid/ops/{opId} -> committed
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.OpLookupPath("op_http_ws_update"), v2Headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET op lookup = %d: %s", status, string(raw))
	}
	var opResp gridv2.OpLookupResp
	_ = json.Unmarshal(raw, &opResp)
	if opResp.Status != gridv2.OpStatusCommitted || opResp.Rev == nil || *opResp.Rev != rev {
		t.Fatalf("unexpected op lookup: %+v", opResp)
	}

	// POST /api/grid/pages (solo Page with webview Tab)
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathPages, v2Headers, gridv2.CreatePageReq{
		ExpectedRev: rev,
		OpID:        "op_http_page_1",
		Title:       "Release",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Preview",
			Webview: &gridv2.WebviewTabSpec{URL: "https://hk-aws-01.bat-ordinal.ts.net/present/mock.html"},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("POST pages = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/pages", raw, forbidden)
	var p1 gridv2.CreatePageResp
	_ = json.Unmarshal(raw, &p1)
	rev = p1.Workspace.Rev

	// POST /api/grid/tabs/{tabId}/split (Plan Tab)
	ratio := 0.45
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabSplitPath(p1.Tab.ID), v2Headers, gridv2.SplitTabReq{
		ExpectedRev: rev,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Ratio:       &ratio,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Grid Pages",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport:   &gridv2.PlanTabViewport{Mode: gridv2.PlanViewportDAG, Zoom: 1.0},
			},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("POST split = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{tabId}/split", raw, forbidden)
	var sp1 gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &sp1)
	rev = sp1.Workspace.Rev

	// POST /api/grid/pages/{pageId}/layout/weights
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PageLayoutWeightsPath(p1.Page.ID), v2Headers, gridv2.SetSplitWeightsReq{
		ExpectedRev: rev,
		Path:        []int{},
		Weights:     []float64{0.6, 0.4},
	})
	if status != http.StatusOK {
		t.Fatalf("POST weights = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/pages/{pageId}/layout/weights", raw, forbidden)
	var pgMut gridv2.PageMutationResp
	_ = json.Unmarshal(raw, &pgMut)
	rev = pgMut.Workspace.Rev

	// POST /api/grid/tabs/{tabId}/update (update plan viewport; kind immutable)
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabUpdatePath(sp1.Tab.ID), v2Headers, gridv2.UpdateTabReq{
		ExpectedRev: rev,
		Viewport:    &gridv2.PlanTabViewport{Mode: gridv2.PlanViewportList, Zoom: 1.25},
	})
	if status != http.StatusOK {
		t.Fatalf("POST tab update = %d: %s", status, string(raw))
	}
	var tabMut gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &tabMut)
	rev = tabMut.Workspace.Rev

	// Cross-host move -> 422 cross_host_move_forbidden
	otherHost := "host_9p3n7xq2k4m8"
	if otherHost == hostID {
		otherHost = "host_2bc4df6gh8jk"
	}
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabMovePath(sp1.Tab.ID), v2Headers, gridv2.MoveTabReq{
		ExpectedRev:  rev,
		TargetHostID: otherHost,
		Target:       gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage, PageTitle: "Nope"},
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("cross-host move status = %d, want 422 (%s)", status, string(raw))
	}
	var chErr gridv2.APIError
	_ = json.Unmarshal(raw, &chErr)
	if chErr.Code != gridv2.ErrCodeCrossHostMoveForbidden || chErr.HostID != hostID || chErr.TargetHostID != otherHost {
		t.Fatalf("unexpected cross-host error: %+v", chErr)
	}

	// Same-host move -> new_page
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabMovePath(sp1.Tab.ID), v2Headers, gridv2.MoveTabReq{
		ExpectedRev:  rev,
		TargetHostID: hostID,
		Target:       gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage, PageTitle: "Plan Solo"},
	})
	if status != http.StatusOK {
		t.Fatalf("same-host move = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{tabId}/move", raw, forbidden)
	var mvResp gridv2.MoveTabResp
	_ = json.Unmarshal(raw, &mvResp)
	rev = mvResp.Workspace.Rev

	// GET /api/grid/resolve with canonical URL
	canonURL := "https://hk-aws-01.bat-ordinal.ts.net/" + sp1.Tab.ID
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.PathResolve+"?target="+url.QueryEscape(canonURL), v2Headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET resolve = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "GET /api/grid/resolve", raw, forbidden)
	var resTab gridv2.ResolvedTab
	_ = json.Unmarshal(raw, &resTab)
	if resTab.TabID != sp1.Tab.ID || resTab.PageID != mvResp.TargetPageID || resTab.CanonicalURL != canonURL {
		t.Fatalf("unexpected resolved tab: %+v", resTab)
	}

	// POST /api/grid/tabs/{tabId}/close -> retires ID and reports binding_cleanup
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabClosePath(sp1.Tab.ID), v2Headers, gridv2.CloseTabReq{
		ExpectedRev: rev,
		OpID:        "op_http_close_tab",
	})
	if status != http.StatusOK {
		t.Fatalf("POST tab close = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{tabId}/close", raw, forbidden)
	var closeResp gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeResp)
	if closeResp.ClosedTabID != sp1.Tab.ID || closeResp.ClosedPageID != mvResp.TargetPageID || closeResp.BindingCleanup.DeletedIssueLinks != 1 {
		t.Fatalf("unexpected close resp: %+v", closeResp)
	}

	// Replay close with same op_id (even with old expected_rev) -> 200 OK idempotent_replay=true
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabClosePath(sp1.Tab.ID), v2Headers, gridv2.CloseTabReq{
		ExpectedRev: rev,
		OpID:        "op_http_close_tab",
	})
	if status != http.StatusOK {
		t.Fatalf("replay close status = %d: %s", status, string(raw))
	}
	var closeReplay gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeReplay)
	if !closeReplay.IdempotentReplay {
		t.Fatalf("expected idempotent_replay=true on retry")
	}

	// GET /api/grid/tabs/{retired} -> 404 not_found with retired=true
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.TabGetPath(sp1.Tab.ID), v2Headers, nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET retired tab status = %d, want 404 (%s)", status, string(raw))
	}
	var nfErr gridv2.APIError
	_ = json.Unmarshal(raw, &nfErr)
	if nfErr.Code != gridv2.ErrCodeNotFound || !nfErr.Retired || nfErr.TabID != sp1.Tab.ID {
		t.Fatalf("unexpected retired tab 404 envelope: %+v", nfErr)
	}
}

func TestGridV2Handler_LiveDisposableGmuxTerminalsAndPrivateKeyAudit(t *testing.T) {
	bin, err := exec.LookPath("gmuxd")
	if err != nil {
		t.Skipf("gmuxd binary not on PATH (%v); run via scripts/test-backend-race.sh", err)
	}

	var wsFixture struct {
		ForbiddenPrivateKeys []string `json:"forbidden_private_keys"`
	}
	loadGridV2Fixture(t, "workspace.json", &wsFixture)
	forbidden := wsFixture.ForbiddenPrivateKeys

	muxDir, err := os.MkdirTemp("", "gp-api-mux-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })

	muxMgr := gridpages.NewMuxManager(muxDir, bin)
	muxMgr.SetSpawnMode(gridpages.MuxSpawnDirect)
	t.Cleanup(func() { _ = muxMgr.Stop() })

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "http-gmux-host",
		CanonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
	})
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{AgentStateDir: t.TempDir()})
	defer func() { _ = svc.Close() }()

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{}))
	defer srv.Close()

	v2Headers := map[string]string{gridv2.HeaderAPIVersion: "2"}

	// Create terminal Tab via HTTP POST /api/grid/pages.
	status, raw := doV2Req(t, srv.URL, http.MethodPost, gridv2.PathPages, v2Headers, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Shell",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Shell",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  "/tmp",
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("create terminal page = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/pages (terminal)", raw, forbidden)
	var p1 gridv2.CreatePageResp
	_ = json.Unmarshal(raw, &p1)

	// GET /api/grid/terminals
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.PathTerminals, v2Headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/grid/terminals = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "GET /api/grid/terminals", raw, forbidden)

	// POST /api/grid/terminals/send
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTerminalsSend, v2Headers, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  "echo HTTP_V2_TERM_OK",
	})
	if status != http.StatusOK {
		t.Fatalf("POST send = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/terminals/send", raw, forbidden)

	// POST /api/grid/terminals/capture (poll briefly for echo output)
	deadline := time.Now().Add(6 * time.Second)
	var captured string
	for time.Now().Before(deadline) {
		status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTerminalsCapture, v2Headers, gridpages.CaptureTerminalReq{
			TabID: p1.Tab.ID,
			Lines: 40,
		})
		if status == http.StatusOK {
			assertNoForbiddenKeys(t, "POST /api/grid/terminals/capture", raw, forbidden)
			var capResp gridpages.CaptureTerminalResp
			_ = json.Unmarshal(raw, &capResp)
			captured = capResp.Content
			if strings.Contains(captured, "HTTP_V2_TERM_OK") {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(captured, "HTTP_V2_TERM_OK") {
		t.Fatalf("capture missing expected output; got:\n%s", captured)
	}

	// POST /api/grid/terminals/await (file condition)
	markerFile := filepath.Join(t.TempDir(), "done.flag")
	if err := os.WriteFile(markerFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTerminalsAwait, v2Headers, gridpages.AwaitTerminalReq{
		TabID:   p1.Tab.ID,
		File:    markerFile,
		Timeout: 2,
	})
	if status != http.StatusOK {
		t.Fatalf("POST await = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/terminals/await", raw, forbidden)

	// POST /api/grid/terminals/kill -> POST /api/grid/tabs/{tabId}/respawn -> POST /api/grid/tabs/{tabId}/close
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTerminalsKill, v2Headers, gridpages.KillTerminalReq{
		TabID: p1.Tab.ID,
		Force: true,
	})
	if status != http.StatusOK {
		t.Fatalf("POST kill = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/terminals/kill", raw, forbidden)

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabRespawnPath(p1.Tab.ID), v2Headers, gridv2.RespawnTabReq{
		ExpectedRev: p1.Workspace.Rev,
		OpID:        "op_http_respawn",
		Cols:        120,
		Rows:        36,
	})
	if status != http.StatusOK {
		t.Fatalf("POST respawn = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{tabId}/respawn", raw, forbidden)
	var respawnResp gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &respawnResp)

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabClosePath(p1.Tab.ID), v2Headers, gridv2.CloseTabReq{
		ExpectedRev:       respawnResp.Workspace.Rev,
		ConfirmActiveWork: true,
	})
	if status != http.StatusOK {
		t.Fatalf("POST close = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{tabId}/close (terminal)", raw, forbidden)
}

func TestGridV2Handler_AllRemainingLayoutRoutesAndErrorEnvelopes(t *testing.T) {
	var wsFixture struct {
		ForbiddenPrivateKeys []string `json:"forbidden_private_keys"`
	}
	loadGridV2Fixture(t, "workspace.json", &wsFixture)
	forbidden := wsFixture.ForbiddenPrivateKeys

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "full-routes"})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	defer func() { _ = svc.Close() }()
	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{}))
	defer srv.Close()

	h := map[string]string{gridv2.HeaderAPIVersion: "2"}

	// Create solo Tab via POST /api/grid/tabs (PlacementSolo)
	status, raw := doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: 1,
		OpID:        "op_r_solo1",
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementSolo, PageTitle: "Page1"},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Hosts", Settings: &gridv2.SettingsTabSpec{Section: "hosts"}},
	})
	if status != http.StatusOK {
		t.Fatalf("create solo1 = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs (solo)", raw, forbidden)
	var t1 gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &t1)

	// Create second solo Page
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathPages, h, gridv2.CreatePageReq{
		ExpectedRev: t1.Workspace.Rev,
		Title:       "Page2",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Web", Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"}},
	})
	if status != http.StatusOK {
		t.Fatalf("create page2 = %d: %s", status, string(raw))
	}
	var p2 gridv2.CreatePageResp
	_ = json.Unmarshal(raw, &p2)

	// Reorder pages: [Page2, Page1]
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathPagesOrder, h, gridv2.ReorderPagesReq{
		ExpectedRev: p2.Workspace.Rev,
		PageOrder:   []string{p2.Page.ID, t1.Page.ID},
	})
	if status != http.StatusOK {
		t.Fatalf("reorder pages = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/pages/order", raw, forbidden)
	var wsMut gridv2.WorkspaceMutationResp
	_ = json.Unmarshal(raw, &wsMut)
	if wsMut.Workspace.PageOrder[0] != p2.Page.ID {
		t.Fatalf("unexpected page_order: %v", wsMut.Workspace.PageOrder)
	}

	// Update page title
	renamed := "Page2 Renamed"
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PageUpdatePath(p2.Page.ID), h, gridv2.UpdatePageReq{
		ExpectedRev: wsMut.Workspace.Rev,
		Title:       &renamed,
	})
	if status != http.StatusOK {
		t.Fatalf("update page = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/pages/{pageId}/update", raw, forbidden)
	var pgMut gridv2.PageMutationResp
	_ = json.Unmarshal(raw, &pgMut)

	// Create tab via tab_pane placement
	idx0 := 0
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: pgMut.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: t1.Tab.ID, Index: &idx0},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabPlan, Title: "Plan1", Plan: &gridv2.PlanTabSpec{ProjectRef: "shllai:960a9fcf1722"}},
	})
	if status != http.StatusOK {
		t.Fatalf("create tab_pane = %d: %s", status, string(raw))
	}
	var t3 gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &t3)

	// Select page2 via POST /api/grid/workspace/select
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathWorkspaceSelect, h, gridv2.SelectReq{
		ExpectedRev: t3.Workspace.Rev,
		PageID:      p2.Page.ID,
	})
	if status != http.StatusOK {
		t.Fatalf("select page2 = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/workspace/select", raw, forbidden)
	_ = json.Unmarshal(raw, &wsMut)
	if wsMut.Selection.SelectedPageID != p2.Page.ID {
		t.Fatalf("selected_page_id = %s, want %s", wsMut.Selection.SelectedPageID, p2.Page.ID)
	}

	// Move t3 to page2 top-left
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabMovePath(t3.Tab.ID), h, gridv2.MoveTabReq{
		ExpectedRev: wsMut.Workspace.Rev,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MovePageTopLeft, TargetPageID: p2.Page.ID},
	})
	if status != http.StatusOK {
		t.Fatalf("move page_top_left = %d: %s", status, string(raw))
	}
	var mv gridv2.MoveTabResp
	_ = json.Unmarshal(raw, &mv)

	// CAS mismatch -> 409 rev_conflict
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PageClosePath(p2.Page.ID), h, gridv2.ClosePageReq{
		ExpectedRev: 1,
	})
	if status != http.StatusConflict {
		t.Fatalf("CAS conflict status = %d, want 409 (%s)", status, string(raw))
	}
	var ae gridv2.APIError
	_ = json.Unmarshal(raw, &ae)
	if ae.Code != gridv2.ErrCodeRevConflict || ae.CurrentRev == nil || *ae.CurrentRev != mv.Workspace.Rev {
		t.Fatalf("unexpected rev_conflict envelope: %+v", ae)
	}

	// Idempotency conflict -> 409 idempotency_conflict
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: mv.Workspace.Rev,
		OpID:        "op_r_solo1",
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementSolo, PageTitle: "DifferentPayload"},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Other"},
	})
	if status != http.StatusConflict {
		t.Fatalf("idempotency conflict status = %d, want 409 (%s)", status, string(raw))
	}
	_ = json.Unmarshal(raw, &ae)
	if ae.Code != gridv2.ErrCodeIdempotencyConflict || ae.OpID != "op_r_solo1" {
		t.Fatalf("unexpected idempotency_conflict envelope: %+v", ae)
	}

	// Close page2 via POST /api/grid/pages/{pageId}/close
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PageClosePath(p2.Page.ID), h, gridv2.ClosePageReq{
		ExpectedRev: mv.Workspace.Rev,
	})
	if status != http.StatusOK {
		t.Fatalf("close page2 = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/pages/{pageId}/close", raw, forbidden)
	var cp gridv2.ClosePageResp
	_ = json.Unmarshal(raw, &cp)
	if cp.ClosedPageID != p2.Page.ID || len(cp.ClosedTabIDs) != 2 {
		t.Fatalf("unexpected close page resp: %+v", cp)
	}

	// Unknown op lookup -> status "unknown"
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.OpLookupPath("op_never_seen_123"), h, nil)
	if status != http.StatusOK {
		t.Fatalf("unknown op lookup = %d: %s", status, string(raw))
	}
	var opResp gridv2.OpLookupResp
	_ = json.Unmarshal(raw, &opResp)
	if opResp.Status != gridv2.OpStatusUnknown {
		t.Fatalf("op status = %q, want unknown", opResp.Status)
	}
}

func TestGridV2Handler_PlanReadManyViewportsCloseWithoutStoppingAndSettingsSections(t *testing.T) {
	var wsFixture struct {
		ForbiddenPrivateKeys []string `json:"forbidden_private_keys"`
	}
	loadGridV2Fixture(t, "workspace.json", &wsFixture)
	forbidden := wsFixture.ForbiddenPrivateKeys

	st := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "aws-01",
		CanonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
	})
	pbSvc := planbindings.NewService(gridpages.NewPlanBindingsCoordinator(st))
	pbHandler := NewPlanBindingsHandler(pbSvc)

	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	defer func() { _ = svc.Close() }()

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{
		MountExtraRoutes: func(r chi.Router) {
			pbHandler.RegisterRoutes(r)
		},
	}))
	defer srv.Close()

	h := map[string]string{gridv2.HeaderAPIVersion: "2"}

	// Seed Operator Page + Terminal Tab directly in the store (no live gmuxd required for Plan/Settings HTTP Tab tests).
	opPage, err := st.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Ops",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Operator",
			Role:  "operator",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"},
			},
		},
	}, gridpages.TerminalBinding{TerminalID: 301, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("seed operator page: %v", err)
	}

	// Bind plan to Operator Tab via HTTP POST /api/grid/plan-bindings/bind.
	status, raw := doV2Req(t, srv.URL, http.MethodPost, gridv2.PathPlanBindingsBind, h, gridv2.BindPlanReq{
		ExpectedRev:   opPage.Workspace.Rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: opPage.Tab.ID,
		OperatorRoot:  "/tmp/grid",
	})
	if status != http.StatusOK {
		t.Fatalf("bind plan = %d: %s", status, string(raw))
	}
	var bindResp gridv2.PlanBindingMutationResp
	_ = json.Unmarshal(raw, &bindResp)

	// Split Operator with Plan Tab A, and create Plan Tab B in the same Pane (read-many).
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabSplitPath(opPage.Tab.ID), h, gridv2.SplitTabReq{
		ExpectedRev: bindResp.Rev,
		Dir:         gridv2.SplitHorizontal,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Plan View A",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport:   &gridv2.PlanTabViewport{Mode: gridv2.PlanViewportDAG, PanX: 10, PanY: 20, Zoom: 1.0},
			},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("split plan A = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{id}/split (plan)", raw, forbidden)
	var planA gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &planA)

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: planA.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: planA.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Plan View B",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport:   &gridv2.PlanTabViewport{Mode: gridv2.PlanViewportDAG, PanX: -50, PanY: 60, Zoom: 0.8},
			},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("create plan B = %d: %s", status, string(raw))
	}
	var planB gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &planB)

	// Update Plan View A independently.
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabUpdatePath(planA.Tab.ID), h, gridv2.UpdateTabReq{
		ExpectedRev: planB.Workspace.Rev,
		Viewport: &gridv2.PlanTabViewport{
			Mode:    gridv2.PlanViewportList,
			PanX:    180,
			PanY:    -30,
			Zoom:    1.2,
			Filters: map[string]string{"bucket": "HITL_ACTIONABLE", "show_canceled": "true"},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("update plan A viewport = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/{id}/update (viewport)", raw, forbidden)
	var updA gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &updA)

	if updA.Workspace.Tabs[planB.Tab.ID].Plan.Viewport.Mode != gridv2.PlanViewportDAG ||
		updA.Workspace.Tabs[planB.Tab.ID].Plan.Viewport.Zoom != 0.8 {
		t.Fatalf("plan B viewport leaked from plan A update: %+v", updA.Workspace.Tabs[planB.Tab.ID].Plan.Viewport)
	}

	// Close ALL Plan Tabs without confirm_active_work; verify bindings & Operator remain intact.
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabClosePath(planA.Tab.ID), h, gridv2.CloseTabReq{
		ExpectedRev: updA.Workspace.Rev,
	})
	if status != http.StatusOK {
		t.Fatalf("close plan A = %d: %s", status, string(raw))
	}
	var closeA gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeA)

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabClosePath(planB.Tab.ID), h, gridv2.CloseTabReq{
		ExpectedRev: closeA.Workspace.Rev,
	})
	if status != http.StatusOK {
		t.Fatalf("close plan B = %d: %s", status, string(raw))
	}
	var closeB gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeB)

	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.PathPlanBindings, h, nil)
	if status != http.StatusOK {
		t.Fatalf("GET plan-bindings = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "GET /api/grid/plan-bindings", raw, forbidden)
	var listed gridv2.ListPlanBindingsResp
	_ = json.Unmarshal(raw, &listed)
	if len(listed.Bindings) != 1 || listed.Bindings[0].OperatorTabID != opPage.Tab.ID {
		t.Fatalf("expected binding and operator preserved after closing all plan tabs, got %+v", listed.Bindings)
	}

	// Create Settings Tab, cycle all 6 canonical sections, and close cleanly.
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: closeB.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementFocused, PageID: opPage.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabSettings,
			Title:    "Settings",
			Settings: &gridv2.SettingsTabSpec{Section: "general"},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("create settings tab = %d: %s", status, string(raw))
	}
	var settingsResp gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &settingsResp)
	rev := settingsResp.Workspace.Rev

	for _, sec := range []string{"general", "appearance", "agents", "hosts", "shortcuts", "all"} {
		secVal := sec
		status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabUpdatePath(settingsResp.Tab.ID), h, gridv2.UpdateTabReq{
			ExpectedRev: rev,
			Section:     &secVal,
		})
		if status != http.StatusOK {
			t.Fatalf("update settings section %q = %d: %s", sec, status, string(raw))
		}
		assertNoForbiddenKeys(t, "POST /api/grid/tabs/{id}/update (settings)", raw, forbidden)
		var secMut gridv2.TabMutationResp
		_ = json.Unmarshal(raw, &secMut)
		if secMut.Tab.Settings == nil || secMut.Tab.Settings.Section != sec {
			t.Fatalf("section = %+v, want %q", secMut.Tab.Settings, sec)
		}
		rev = secMut.Workspace.Rev
	}

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.TabClosePath(settingsResp.Tab.ID), h, gridv2.CloseTabReq{
		ExpectedRev: rev,
	})
	if status != http.StatusOK {
		t.Fatalf("close settings tab = %d: %s", status, string(raw))
	}
}

func TestGridV2Handler_RespawnTabsBatchAndRestoreMetadata(t *testing.T) {
	bin, err := exec.LookPath("gmuxd")
	if err != nil {
		t.Skipf("gmuxd binary not on PATH (%v)", err)
	}
	var wsFx struct {
		ForbiddenPrivateKeys []string `json:"forbidden_private_keys"`
	}
	loadGridV2Fixture(t, "workspace.json", &wsFx)
	forbidden := wsFx.ForbiddenPrivateKeys

	muxDir, err := os.MkdirTemp("", "api-v2-restore-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })

	rootDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(rootDir); err == nil {
		rootDir = resolved
	}
	agentDir := t.TempDir()

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "restore-api",
		DefaultCwd:  rootDir,
	})
	muxMgr := gridpages.NewMuxManager(muxDir, bin)
	muxMgr.SetSpawnMode(gridpages.MuxSpawnDirect)
	t.Cleanup(func() { _ = muxMgr.Stop() })

	var wsChangedCalls int
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: agentDir,
		CanResumeCLI:  func(cli string) bool { return cli == "claude" },
	})
	t.Cleanup(func() { _ = svc.Close() })

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{
		OnWorkspaceChanged: func() { wsChangedCalls++ },
	}))
	defer srv.Close()

	h := map[string]string{gridv2.HeaderAPIVersion: "2"}

	// Create 2 terminal tabs + 1 webview tab.
	status, raw := doV2Req(t, srv.URL, http.MethodPost, gridv2.PathPages, h, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "T1",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: rootDir, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("create p1 = %d: %s", status, string(raw))
	}
	var p1 gridv2.CreatePageResp
	_ = json.Unmarshal(raw, &p1)

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "T2",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: rootDir, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("create t2 = %d: %s", status, string(raw))
	}
	var t2 gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &t2)

	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabs, h, gridv2.CreateTabReq{
		ExpectedRev: t2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("create web = %d: %s", status, string(raw))
	}
	var web gridv2.TabMutationResp
	_ = json.Unmarshal(raw, &web)

	// Attach agent-state sidecar to T1.
	b1, _, err := st.ReadTabTerminalBinding(context.Background(), p1.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, b1.TerminalID, b1.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "claude:http-sess-1",
	}); err != nil {
		t.Fatal(err)
	}

	// Probe live workspace and SIGKILL gmuxd.
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.PathWorkspace, h, nil)
	if status != http.StatusOK {
		t.Fatalf("GET workspace live = %d: %s", status, string(raw))
	}
	var wsLive gridv2.ReconciledWorkspace
	_ = json.Unmarshal(raw, &wsLive)
	if wsLive.LostTerminalCount != 0 {
		t.Fatalf("live lost_terminal_count = %d, want 0", wsLive.LostTerminalCount)
	}

	_ = syscall.Kill(wsLive.Engine.PID, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(wsLive.Engine.PID, 0); err != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// GET /api/grid/workspace exposes lost_terminal_count, restorable, last_cwd, resumable_agent, zero private keys.
	status, raw = doV2Req(t, srv.URL, http.MethodGet, gridv2.PathWorkspace, h, nil)
	if status != http.StatusOK {
		t.Fatalf("GET workspace after SIGKILL = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "GET /api/grid/workspace (after SIGKILL)", raw, forbidden)
	var wsLost gridv2.ReconciledWorkspace
	_ = json.Unmarshal(raw, &wsLost)
	if wsLost.LostTerminalCount != 2 {
		t.Fatalf("lost_terminal_count = %d, want 2", wsLost.LostTerminalCount)
	}
	t1Term := wsLost.Tabs[p1.Tab.ID].Terminal
	if t1Term == nil || !t1Term.Restorable || t1Term.LastCwd != rootDir ||
		t1Term.ResumableAgent == nil || t1Term.ResumableAgent.SessionRef != "claude:http-sess-1" {
		t.Fatalf("unexpected T1 restore metadata: %+v", t1Term)
	}

	// Missing X-Grid-Api-Version header MUST fail closed with 426.
	status, _ = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabsRespawnBatch, nil, gridv2.RespawnTabsBatchReq{
		ExpectedRev: web.Workspace.Rev,
		TabIDs:      []string{p1.Tab.ID},
	})
	if status != http.StatusUpgradeRequired {
		t.Fatalf("missing version header status = %d, want 426", status)
	}

	// Empty tab_ids MUST fail with 400 invalid_request.
	status, _ = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabsRespawnBatch, h, gridv2.RespawnTabsBatchReq{
		ExpectedRev: web.Workspace.Rev,
		TabIDs:      []string{},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("empty tab_ids status = %d, want 400", status)
	}

	// Stale expected_rev MUST fail with 409 rev_conflict.
	status, _ = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabsRespawnBatch, h, gridv2.RespawnTabsBatchReq{
		ExpectedRev: web.Workspace.Rev - 1,
		TabIDs:      []string{p1.Tab.ID},
	})
	if status != http.StatusConflict {
		t.Fatalf("stale rev status = %d, want 409", status)
	}

	// Batch respawn T1 + T2 + Web + unknown tab with op_id.
	batchReq := gridv2.RespawnTabsBatchReq{
		ExpectedRev: web.Workspace.Rev,
		OpID:        "op_http_batch_1",
		TabIDs:      []string{p1.Tab.ID, web.Tab.ID, "tab_222222222222", t2.Tab.ID},
	}
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabsRespawnBatch, h, batchReq)
	if status != http.StatusOK {
		t.Fatalf("POST respawn-batch = %d: %s", status, string(raw))
	}
	assertNoForbiddenKeys(t, "POST /api/grid/tabs/respawn-batch", raw, forbidden)
	var batchResp gridv2.RespawnTabsBatchResp
	_ = json.Unmarshal(raw, &batchResp)
	if batchResp.IdempotentReplay || len(batchResp.Results) != 4 {
		t.Fatalf("unexpected batchResp: %+v", batchResp)
	}
	if batchResp.Results[0].Status != gridv2.BatchRespawnRespawned ||
		batchResp.Results[1].Status != gridv2.BatchRespawnSkipped ||
		batchResp.Results[2].Status != gridv2.BatchRespawnError ||
		batchResp.Results[3].Status != gridv2.BatchRespawnRespawned {
		t.Fatalf("unexpected per-tab statuses: %+v", batchResp.Results)
	}
	if wsChangedCalls != 1 {
		t.Fatalf("OnWorkspaceChanged calls = %d, want 1", wsChangedCalls)
	}

	// Replay same op_id -> IdempotentReplay == true and does not re-fire OnWorkspaceChanged.
	status, raw = doV2Req(t, srv.URL, http.MethodPost, gridv2.PathTabsRespawnBatch, h, batchReq)
	if status != http.StatusOK {
		t.Fatalf("POST respawn-batch replay = %d: %s", status, string(raw))
	}
	var replayResp gridv2.RespawnTabsBatchResp
	_ = json.Unmarshal(raw, &replayResp)
	if !replayResp.IdempotentReplay || replayResp.Workspace.Rev != batchResp.Workspace.Rev {
		t.Fatalf("unexpected replayResp: %+v", replayResp)
	}
	if wsChangedCalls != 1 {
		t.Fatalf("OnWorkspaceChanged calls after replay = %d, want 1", wsChangedCalls)
	}
}
