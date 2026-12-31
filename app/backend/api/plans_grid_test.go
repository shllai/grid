package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/planbindings"
	"grid/internal/prstatus"
	"grid/internal/riff"
	"grid/internal/tmux"
)

type panicOnTmuxOps struct {
	*mockTmuxOps
	t *testing.T
}

func (p panicOnTmuxOps) ListServers(context.Context) ([]string, error) {
	p.t.Fatal("tmux ListServers must not be called in Grid mode")
	return nil, nil
}
func (p panicOnTmuxOps) ResolveWindowSession(context.Context, string, string) (string, error) {
	p.t.Fatal("tmux ResolveWindowSession must not be called in Grid mode")
	return "", nil
}
func (p panicOnTmuxOps) SelectWindowInSession(string, string, string) error {
	p.t.Fatal("tmux SelectWindowInSession must not be called in Grid mode")
	return nil
}

type gridPlanRig struct {
	router   chi.Router
	srv      *Server
	linear   *fakeLinearAPI
	store    *gridpages.Store
	muxMgr   *gridpages.MuxManager
	svc      *gridpages.Service
	pb       *planbindings.Service
	agentDir string
	hostID   string
	repoRoot string
	logs     *syncBuffer
}

func newGridPlanRig(t *testing.T) *gridPlanRig {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	t.Setenv("TMUX", "")

	repoRoot := t.TempDir()
	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "Grid Workspace",
		DefaultCwd:  repoRoot,
	})
	t.Cleanup(func() { _ = store.Close() })

	wsDoc, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateWorkspace(context.Background(), gridv2.UpdateWorkspaceReq{
		ExpectedRev:  wsDoc.Rev,
		OperatorRoot: &repoRoot,
	}); err != nil {
		t.Fatal(err)
	}

	muxDir, err := os.MkdirTemp("", "api-gp-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	agentDir := t.TempDir()
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{AgentStateDir: agentDir})

	fl := newFakeLinearAPI()
	gql := httptest.NewServer(fl)
	t.Cleanup(gql.Close)

	logs := &syncBuffer{}
	ops := panicOnTmuxOps{mockTmuxOps: &mockTmuxOps{}, t: t}
	router, srv := NewTestRouterWithRiffAndServer(
		slog.New(slog.NewTextHandler(logs, nil)),
		&mockSessionFetcher{},
		ops,
		&planSpawner{},
		"test-host",
	)
	srv.SetGridService(svc)
	pb := srv.PlanBindingsService()
	cronDir := t.TempDir()
	srv.cronDirFn = func() (string, error) { return cronDir, nil }
	srv.hostWakePathFn = func() (string, error) { return filepath.Join(cronDir, "host.wake"), nil }
	srv.plans.cronTicker = func() bool { return true }
	srv.hop = planHop{}
	srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient(planKey, linear.WithEndpoint(gql.URL))
	})
	srv.plans.prs = prstatus.NewCollector(time.Hour)
	srv.plans.spawnGrid = func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error) {
		opts.ResolveArgvFn = func(_ context.Context, _ riff.PaneSpec, _ string, _ string) ([]string, error) {
			return []string{"/bin/sh", "-c", "printf 'CHART_PACKET_OK\\n'; sleep 30"}, nil
		}
		return riff.SpawnGrid(ctx, opts)
	}

	return &gridPlanRig{
		router:   router,
		srv:      srv,
		linear:   fl,
		store:    store,
		muxMgr:   muxMgr,
		svc:      svc,
		pb:       pb,
		agentDir: agentDir,
		hostID:   wsDoc.HostID,
		repoRoot: repoRoot,
		logs:     logs,
	}
}

func doPlanReq(t *testing.T, router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set(HeaderAPIVersion, "2")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestGridPlansBindListDetailStuckTailAndChartDedupe(t *testing.T) {
	rig := newGridPlanRig(t)
	ctx := context.Background()

	// 1. Unknown workspace fails with 404.
	missRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"missing-ws"}`)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("missing bind status = %d, want 404: %s", missRec.Code, missRec.Body.String())
	}

	// 2. Bind succeeds on host workspace.
	bindRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"`+rig.hostID+`"}`)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind status = %d: %s", bindRec.Code, bindRec.Body.String())
	}

	// 3. GET /api/plans lists bound plan with host_id (zero tmux calls).
	listRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/plans status = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listBody struct {
		Configured bool `json:"configured"`
		Plans      []struct {
			SlugID     string   `json:"slug_id"`
			Workspaces []string `json:"workspaces"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	if !listBody.Configured || len(listBody.Plans) != 1 || listBody.Plans[0].SlugID != planSlug ||
		len(listBody.Plans[0].Workspaces) != 1 || listBody.Plans[0].Workspaces[0] != rig.hostID {
		t.Fatalf("unexpected GET /api/plans body: %+v", listBody)
	}

	// 4. Create a live stuck_agent Grid terminal linked to SHL-2 on gmuxd.
	rig.linear.setState("SHL-2", "Needs Input")
	rig.srv.planCache().InvalidateGraph(planSlug)
	wsDoc, err := rig.store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	created, err := rig.svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "stuck-worker",
			PlanIssue: "SHL-2",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  rig.repoRoot,
					Argv: []string{"/bin/sh", "-c", "printf 'STUCK_GRID_LINE\\n'; sleep 30"},
					Cols: 80,
					Rows: 24,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stuckTab := created.Tab
	binding, _, err := rig.store.ReadTabTerminalBinding(ctx, stuckTab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(rig.agentDir, binding.TerminalID, binding.LastIncarnation, gridv2.AgentStateSidecar{
		State:   "waiting",
		StateAt: time.Now().Add(-5 * time.Minute).Unix(),
		PID:     1234,
	}); err != nil {
		t.Fatal(err)
	}

	// Wait until gmuxd terminal prints STUCK_GRID_LINE, then verify GET /api/plans/{id}.
	var detailBody struct {
		Workspaces []string `json:"workspaces"`
		Issues     []struct {
			Identifier string        `json:"identifier"`
			Tabs       []planTabView `json:"tabs"`
		} `json:"issues"`
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		detRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
		if detRec.Code != http.StatusOK {
			t.Fatalf("GET /api/plans/{id} status = %d: %s", detRec.Code, detRec.Body.String())
		}
		if err := json.Unmarshal(detRec.Body.Bytes(), &detailBody); err != nil {
			t.Fatal(err)
		}
		foundTail := false
		for _, iss := range detailBody.Issues {
			if iss.Identifier == "SHL-2" && len(iss.Tabs) == 1 && strings.Contains(iss.Tabs[0].PaneTail, "STUCK_GRID_LINE") {
				foundTail = true
				tab := iss.Tabs[0]
				if tab.Workspace != rig.hostID || tab.TabID != stuckTab.ID || tab.URL != stuckTab.ID ||
					tab.AgentState != tmux.AgentStateWaiting || tab.IdleDuration == "" {
					t.Fatalf("unexpected Grid plan tab view: %+v", tab)
				}
			}
		}
		if foundTail {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	var shl2Tail string
	for _, iss := range detailBody.Issues {
		if iss.Identifier == "SHL-2" && len(iss.Tabs) > 0 {
			shl2Tail = iss.Tabs[0].PaneTail
		}
	}
	if !strings.Contains(shl2Tail, "STUCK_GRID_LINE") {
		t.Fatalf("expected STUCK_GRID_LINE in pane_tail, got %q", shl2Tail)
	}

	// 5. POST /api/plans/{id}/issues/SHL-1/chart spawns checkout Grid Tab, and second call dedupes.
	chartRec1 := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-1/chart", `{"workspace":"`+rig.hostID+`"}`)
	if chartRec1.Code != http.StatusOK {
		t.Fatalf("chart #1 status = %d: %s", chartRec1.Code, chartRec1.Body.String())
	}
	var c1 planChartResponse
	if err := json.Unmarshal(chartRec1.Body.Bytes(), &c1); err != nil {
		t.Fatal(err)
	}
	if !c1.Created || c1.Workspace != rig.hostID || gridv2.ValidateTabID(c1.TabID) != nil || c1.URL != c1.TabID {
		t.Fatalf("unexpected chart #1 response: %+v", c1)
	}

	chartRec2 := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-1/chart", `{}`)
	if chartRec2.Code != http.StatusOK {
		t.Fatalf("chart #2 status = %d: %s", chartRec2.Code, chartRec2.Body.String())
	}
	var c2 planChartResponse
	if err := json.Unmarshal(chartRec2.Body.Bytes(), &c2); err != nil {
		t.Fatal(err)
	}
	if c2.Created || c2.TabID != c1.TabID || c2.URL != c1.URL {
		t.Fatalf("expected chart #2 to focus existing Grid tab without spawning: c1=%+v c2=%+v", c1, c2)
	}
}

func TestGridPlanWatcherEmitsEventsAndOfflineTailDegradesGracefully(t *testing.T) {
	rig := newGridPlanRig(t)
	ctx := context.Background()

	wsDoc, err := rig.store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bResp, err := rig.pb.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: wsDoc.Rev,
		PlanKey:     "x:" + planSlug,
	})
	if err != nil {
		t.Fatal(err)
	}

	created, err := rig.svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: bResp.Rev,
		Title:       "Offline",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "offline-worker",
			PlanIssue: "SHL-2",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  rig.repoRoot,
					Argv: []string{"/bin/sh", "-c", "sleep 30"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rig.muxMgr.StopForTest()
	rig.linear.setState("SHL-2", "Needs Input")

	// Offline gmuxd degrades silently to empty pane_tail and HTTP 200.
	detRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	if detRec.Code != http.StatusOK {
		t.Fatalf("GET /api/plans/{id} with offline gmuxd status = %d: %s", detRec.Code, detRec.Body.String())
	}

	// Watcher pass detects Grid tabs & links without tmux and pushes plans frames to /ws/state.
	rig.srv.initSSEHub()
	httpSrv := httptest.NewServer(rig.router)
	t.Cleanup(httpSrv.Close)
	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dialCancel()
	wsConn, _, err := websocket.DefaultDialer.DialContext(dialCtx, "ws"+strings.TrimPrefix(httpSrv.URL, "http")+"/ws/state", nil)
	if err != nil {
		t.Fatalf("dial /ws/state: %v", err)
	}
	t.Cleanup(func() { _ = wsConn.Close() })
	for _, msg := range []clientMsg{{Op: opHello, Conn: "grid-plans-ws"}, {Op: opPing}} {
		if err := wsConn.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var m map[string]json.RawMessage
		if err := wsConn.ReadJSON(&m); err != nil {
			t.Fatal(err)
		}
		if rawStr(m, "op") == "pong" {
			break
		}
	}
	_ = wsConn.SetReadDeadline(time.Time{})

	events := make(chan plansFrame, 8)
	go func() {
		for {
			var m map[string]json.RawMessage
			if err := wsConn.ReadJSON(&m); err != nil {
				return
			}
			var f plansFrame
			if rawStr(m, "type") == "plans" && json.Unmarshal(m["data"], &f) == nil {
				events <- f
			}
		}
	}()

	w := newPlanWatcher(rig.srv)
	w.pass(ctx)
	select {
	case f := <-events:
		if len(f.Projects) == 0 || f.Projects[0] != planSlug {
			t.Fatalf("unexpected plans frame on initial pass: %+v", f)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial Grid plans event")
	}

	// Second pass with no changes -> no new broadcast.
	w.pass(ctx)
	select {
	case f := <-events:
		t.Fatalf("unexpected plans event on unchanged pass: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}

	// Adding a plan_issue_link triggers watcher broadcast.
	if _, _, _, err := rig.pb.LinkIssueTab(ctx, created.Workspace.Rev, "", gridv2.PlanIssueLink{
		PlanKey:  "x:" + planSlug,
		IssueKey: "SHL-1",
		TabID:    created.Tab.ID,
		Role:     "worker",
	}); err != nil {
		t.Fatal(err)
	}
	w.pass(ctx)
	select {
	case f := <-events:
		if len(f.Projects) == 0 || f.Projects[0] != planSlug {
			t.Fatalf("unexpected plans frame after link update: %+v", f)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-link-change Grid plans event")
	}
}

type snapshotOnlyPRSource struct {
	snapshot map[string]prstatus.PRStatus
}

func (s snapshotOnlyPRSource) Snapshot() map[string]prstatus.PRStatus { return s.snapshot }
func (s snapshotOnlyPRSource) FindByIssueKey(string) (prstatus.PRStatus, bool) {
	return prstatus.PRStatus{}, false
}

func initGridTestRepoWithWorktree(t *testing.T) (mainRepo, linkedWT string) {
	t.Helper()
	base := t.TempDir()
	mainRepo = filepath.Join(base, "repo")
	linkedWT = filepath.Join(base, "repo.worktrees", "feat-grid-pr")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(mainRepo, "init", "-q")
	run(mainRepo, "config", "user.email", "test@example.com")
	run(mainRepo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(mainRepo, "add", "README.md")
	run(mainRepo, "commit", "-q", "-m", "init")
	run(mainRepo, "worktree", "add", "-b", "feat/grid-pr", linkedWT)
	return mainRepo, linkedWT
}

func writeFabStatusWithPR(t *testing.T, root, changeName, prURL string) {
	t.Helper()
	changeDir := filepath.Join(root, "fab", "changes", changeName)
	if err := os.MkdirAll(changeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	statusPath := filepath.Join(changeDir, ".status.yaml")
	content := "progress:\n  intake: done\n  apply: active\nprs:\n  - " + prURL + "\n"
	if err := os.WriteFile(statusPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, ".fab-status.yaml")
	relTarget := filepath.Join("fab", "changes", changeName, ".status.yaml")
	if err := os.Symlink(relTarget, linkPath); err != nil {
		t.Fatal(err)
	}
}

func TestGridPlansLinkedWorktreePRResolutionAndCheckoutExclusion(t *testing.T) {
	rig := newGridPlanRig(t)
	ctx := context.Background()

	wsDoc, err := rig.store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bResp, err := rig.pb.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: wsDoc.Rev,
		PlanKey:     "x:" + planSlug,
	})
	if err != nil {
		t.Fatal(err)
	}

	mainRepo, linkedWT := initGridTestRepoWithWorktree(t)
	linkedPR := "https://github.com/shllai/hexokit/pull/991"
	mainPR := "https://github.com/shllai/hexokit/pull/992"
	writeFabStatusWithPR(t, linkedWT, "261229-grid-wt", linkedPR)
	writeFabStatusWithPR(t, mainRepo, "261229-main-co", mainPR)

	rig.srv.plans.prs = snapshotOnlyPRSource{
		snapshot: map[string]prstatus.PRStatus{
			linkedPR: {
				Number:         991,
				URL:            linkedPR,
				State:          "OPEN",
				Checks:         "pass",
				ReviewDecision: "approved",
			},
			mainPR: {
				Number:         992,
				URL:            mainPR,
				State:          "OPEN",
				Checks:         "pass",
				ReviewDecision: "approved",
			},
		},
	}

	wtSubdir := filepath.Join(linkedWT, "sub")
	if err := os.MkdirAll(wtSubdir, 0o755); err != nil {
		t.Fatal(err)
	}
	p1, err := rig.svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: bResp.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "build-wt",
			PlanIssue: "SHL-2",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  wtSubdir,
					Argv: []string{"/bin/sh", "-c", "sleep 30"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = rig.svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "checkout-tab",
			PlanIssue: "SHL-3",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  mainRepo,
					Argv: []string{"/bin/sh", "-c", "sleep 30"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	rig.muxMgr.StopForTest()

	detRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	if detRec.Code != http.StatusOK {
		t.Fatalf("GET /api/plans/{id} status = %d: %s", detRec.Code, detRec.Body.String())
	}
	var detail struct {
		Issues []struct {
			Identifier string      `json:"identifier"`
			PR         *planPRView `json:"pr"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(detRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}

	byID := make(map[string]*planPRView, len(detail.Issues))
	for _, iss := range detail.Issues {
		byID[iss.Identifier] = iss.PR
	}
	shl2PR := byID["SHL-2"]
	if shl2PR == nil || shl2PR.Number != 991 || shl2PR.URL != linkedPR || shl2PR.Checks != "pass" || shl2PR.Review != "approved" {
		t.Fatalf("expected SHL-2 linked-worktree PR #991 with snapshot overlay, got %+v", shl2PR)
	}
	if shl3PR := byID["SHL-3"]; shl3PR != nil {
		t.Fatalf("expected non-worktree checkout tab SHL-3 to have nil PR, got %+v", shl3PR)
	}
}

func TestGridPlanMultiAccountQualifiedBinding(t *testing.T) {
	rig := newGridPlanRig(t)
	mock := newMultiOrgMockLinear()
	gqlSrv := httptest.NewServer(http.HandlerFunc(mock.ServeGraphQL))
	t.Cleanup(gqlSrv.Close)

	accStore := linear.NewAccountStore(filepath.Join(t.TempDir(), "linear-accounts.json"))
	if _, err := accStore.UpsertAccount(linear.AccountEntry{
		OrgID:    "org-acm-1",
		OrgSlug:  "acme",
		OrgName:  "Acme Corp",
		AuthKind: linear.AccountAuthKindAPIKey,
		APIKey:   "lin_api_acme_secret_222",
	}); err != nil {
		t.Fatal(err)
	}
	rig.srv.SetLinearAccountStore(accStore)
	rig.srv.SetLinearEndpoints(gqlSrv.URL, "", "")

	bindRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/acme:a1b2c3d4e5f6/bind", `{"server":"`+rig.hostID+`"}`)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("grid bind status = %d: %s", bindRec.Code, bindRec.Body.String())
	}
	b, ok, err := rig.pb.GetBinding(context.Background(), "acme:a1b2c3d4e5f6")
	if err != nil || !ok || b.PlanKey != "acme:a1b2c3d4e5f6" {
		t.Fatalf("expected qualified binding acme:a1b2c3d4e5f6 in state.db, got (%+v, %v, %v)", b, ok, err)
	}

	listRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("grid GET /api/plans = %d: %s", listRec.Code, listRec.Body.String())
	}
	var list struct {
		Configured bool `json:"configured"`
		Plans      []struct {
			SlugID     string   `json:"slug_id"`
			OrgSlug    string   `json:"org_slug"`
			OrgName    string   `json:"org_name"`
			Workspaces []string `json:"workspaces"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if !list.Configured || len(list.Plans) != 1 || list.Plans[0].SlugID != "a1b2c3d4e5f6" || list.Plans[0].OrgSlug != "acme" || list.Plans[0].OrgName != "Acme Corp" {
		t.Fatalf("unexpected grid multi-account plan list: %+v", list)
	}
}
