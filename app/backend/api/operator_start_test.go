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
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/sessions"
)

func newOperatorStartTestServer(t *testing.T) (*Server, *gridpages.Service, *gridpages.Store) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	st := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "op-host",
		CanonicalOrigin: "https://op.example.org",
	})
	t.Cleanup(func() { _ = st.Close() })
	sv := gridpages.NewService(st, nil, gridpages.ServiceOptions{AgentStateDir: t.TempDir()})
	s := &Server{
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		sessions: &mockSessionFetcher{result: []sessions.ProjectSession{{Name: "s1"}}},
		tmux:     &mockTmuxOps{},
		hostname: "op-host",
	}
	s.SetGridService(sv)
	return s, sv, st
}

func operatorStartReq(body string) (*httptest.ResponseRecorder, *http.Request) {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	return httptest.NewRecorder(), newV2TestRequest(http.MethodPost, "/api/operator/start", rdr)
}

func TestOperatorStart_SpawnsGridTabAndBindsHostOperator(t *testing.T) {
	s, _, st := newOperatorStartTestServer(t)

	prevSpawn := operatorStartSpawnFn
	t.Cleanup(func() { operatorStartSpawnFn = prevSpawn })

	var spawnedDir string
	operatorStartSpawnFn = func(ctx context.Context, _ *gridpages.Service, dir string, _ *gridv2.WorkspaceDoc) (gridpages.OperatorTabResult, error) {
		spawnedDir = dir
		ws, err := st.ReadWorkspace(ctx)
		if err != nil {
			return gridpages.OperatorTabResult{}, err
		}
		created, err := st.CreatePage(ctx, gridv2.CreatePageReq{
			ExpectedRev: ws.Rev,
			Title:       "Host Operator",
			Tab: gridv2.NewTabSpec{
				Kind:  gridv2.TabTerminal,
				Title: "Host Operator",
				Terminal: &gridv2.TerminalTabSpec{
					Spawn: &gridv2.TerminalSpawnSpec{Cwd: dir},
				},
			},
		}, gridpages.TerminalBinding{TerminalID: 301, LastIncarnation: 1})
		if err != nil {
			return gridpages.OperatorTabResult{}, err
		}
		return gridpages.OperatorTabResult{
			HostID:       created.Workspace.HostID,
			PageID:       created.Page.ID,
			TabID:        created.Tab.ID,
			CanonicalURL: created.Tab.CanonicalURL,
		}, nil
	}

	dir := filepath.Join(os.Getenv("HOME"), "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec, req := operatorStartReq(`{"dir":"` + dir + `"}`)
	s.buildRouter().ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	tabID, _ := body["tab_id"].(string)
	if err := gridv2.ValidateTabID(tabID); err != nil {
		t.Fatalf("invalid tab_id %q: %v", tabID, err)
	}
	if body["created"] != true || body["dir_rung"] != "explicit" || spawnedDir != dir {
		t.Fatalf("unexpected start payload: %+v (spawnedDir=%q)", body, spawnedDir)
	}

	ws, err := st.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ws.HostOperatorTabID != tabID {
		t.Fatalf("HostOperatorTabID = %q, want %q", ws.HostOperatorTabID, tabID)
	}

	// Second start returns 409 operator_exists pointing to the bound Tab.
	rec2, req2 := operatorStartReq(`{}`)
	s.buildRouter().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("second start status = %d, want 409; body=%s", rec2.Code, rec2.Body.String())
	}
	var errBody map[string]string
	_ = json.Unmarshal(rec2.Body.Bytes(), &errBody)
	if errBody["code"] != "operator_exists" || errBody["tab_id"] != tabID {
		t.Fatalf("unexpected 409 body: %+v", errBody)
	}
}

func TestOperatorStart_ValidationAndExistingTab(t *testing.T) {
	s, _, st := newOperatorStartTestServer(t)
	ctx := context.Background()
	ws, _ := st.ReadWorkspace(ctx)

	// Create a non-terminal Tab and a terminal Tab.
	webPage, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws.Rev,
		Title:       "Web",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Web",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}
	termTab, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: webPage.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: webPage.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Shell"},
	}, gridpages.TerminalBinding{TerminalID: 302, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}

	// Malformed JSON -> 400.
	rec, req := operatorStartReq(`{"dir":`)
	s.buildRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON = %d, want 400", rec.Code)
	}

	// Non-existent directory -> 400.
	rec, req = operatorStartReq(`{"dir":"` + filepath.Join(t.TempDir(), "missing") + `"}`)
	s.buildRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing dir = %d, want 400", rec.Code)
	}

	// Non-terminal tab_id -> 400 invalid_request.
	rec, req = operatorStartReq(`{"tab_id":"` + webPage.Tab.ID + `"}`)
	s.buildRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-terminal tab_id = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}

	// Valid terminal tab_id -> 202 and binds host_operator_tab_id.
	rec, req = operatorStartReq(`{"tab_id":"` + termTab.Tab.ID + `"}`)
	s.buildRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid tab_id = %d, want 202; body=%s", rec.Code, rec.Body.String())
	}
	wsAfter, _ := st.ReadWorkspace(ctx)
	if wsAfter.HostOperatorTabID != termTab.Tab.ID {
		t.Fatalf("HostOperatorTabID = %q, want %q", wsAfter.HostOperatorTabID, termTab.Tab.ID)
	}

	// Empty state dir works when body is empty and HostOperator is cleared.
	if _, err := st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{ExpectedRev: wsAfter.Rev, OperatorTabID: ""}); err != nil {
		t.Fatal(err)
	}
	prevSpawn := operatorStartSpawnFn
	t.Cleanup(func() { operatorStartSpawnFn = prevSpawn })
	operatorStartSpawnFn = func(ctx context.Context, _ *gridpages.Service, dir string, _ *gridv2.WorkspaceDoc) (gridpages.OperatorTabResult, error) {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected state dir %s to be created: %v", dir, err)
		}
		cur, _ := st.ReadWorkspace(ctx)
		res, err := st.CreateTab(ctx, gridv2.CreateTabReq{
			ExpectedRev: cur.Rev,
			Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: webPage.Page.ID},
			Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Host Operator"},
		}, gridpages.TerminalBinding{TerminalID: 303, LastIncarnation: 1})
		if err != nil {
			return gridpages.OperatorTabResult{}, err
		}
		return gridpages.OperatorTabResult{HostID: res.Workspace.HostID, PageID: res.Page.ID, TabID: res.Tab.ID}, nil
	}
	rec, req = operatorStartReq("")
	s.buildRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("empty body start = %d, want 202; body=%s", rec.Code, rec.Body.String())
	}
}
