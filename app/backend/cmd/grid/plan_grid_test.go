package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/fabconfig"
	"grid/internal/gridstore"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
	"grid/internal/riff"
	"grid/internal/serverruntime"
)

func TestChannelGridPlanBindShowListUnbindAndChartURL(t *testing.T) {
	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		q, _ := body["query"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "bySlug:"):
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{"id":"p1","slugId":"6b716d6d3be3","name":"Pure Gmux","description":"","content":"## Policy\n* **authority:** build\n","state":"started","url":"https://linear.app/shl/project/p1","updatedAt":"2026-12-25T20:00:00Z","teams":{"nodes":[{"id":"t1","key":"SHL","name":"Shll"}]}}]}}}`))
		case strings.Contains(q, "issues(filter:"):
			_, _ = w.Write([]byte(`{"data":{"issues":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}`))
		case strings.Contains(q, "projects("):
			_, _ = w.Write([]byte(`{"data":{"projects":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"id":"p1","slugId":"6b716d6d3be3","name":"Pure Gmux","state":"started","url":"https://linear.app/shl/project/p1"}]}}}`))
		case strings.Contains(q, "projectUpdate"):
			_, _ = w.Write([]byte(`{"data":{"projectUpdate":{"success":true}}}`))
		case strings.Contains(q, "workflowStates"):
			_, _ = w.Write([]byte(`{"data":{"team":{"id":"t1","key":"SHL","states":{"nodes":[{"id":"s1","name":"Ready","type":"unstarted"}]},"labels":{"nodes":[]}}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	})
	if err := linear.WriteKey(keyPath, "lin_api_test_grid_12345"); err != nil {
		t.Fatal(err)
	}

	// Replace work-ws with hexokit + protected operator-sys on the active rig store.
	store := activePlanRig.store
	if wsID, err := store.ResolveWorkspaceID("work-ws"); err == nil {
		host, _ := store.ReadHost()
		_, _, _ = store.DeleteWorkspace(wsID, host.Rev, true, gridstore.OpSpec{})
	}
	seedGridWorkspace(t, store, "hexokit")
	host, _ := store.ReadHost()
	protID := gridstore.NewWorkspaceID()
	if _, _, _, err := store.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		ID:            protID,
		Slug:          "operator-sys",
		Name:          "Operator",
		Protected:     true,
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, host.Rev, gridstore.OpSpec{}); err != nil {
		t.Fatal(err)
	}

	// Protected workspace cannot be bound.
	if _, err := runPlanCLI(t, "", "bind", "6b716d6d3be3", "--workspace", "operator-sys"); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("expected protected workspace refusal, got %v", err)
	}

	// Bind single user workspace without --workspace flag.
	out, err := runPlanCLI(t, "", "bind", "6b716d6d3be3", "--json")
	if err != nil {
		t.Fatalf("grid plan bind failed: %v (%s)", err, out)
	}
	var bindEnv struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &bindEnv); err != nil {
		t.Fatal(err)
	}
	if !bindEnv.OK || bindEnv.Result["store"] != "grid_sqlite" || bindEnv.Result["workspace"] != "hexokit" {
		t.Fatalf("unexpected Grid bind receipt: %+v", bindEnv)
	}
	if got, gerr := store.GetPlanProject("hexokit"); gerr != nil || got != "6b716d6d3be3" {
		t.Fatalf("state.db binding = (%q, %v), want 6b716d6d3be3", got, gerr)
	}

	// List shows bound Grid workspace.
	listOut, err := runPlanCLI(t, "", "list", "--json")
	if err != nil {
		t.Fatalf("grid plan list failed: %v (%s)", err, listOut)
	}
	if !strings.Contains(listOut, `"hexokit"`) {
		t.Fatalf("expected hexokit in plan list output, got %s", listOut)
	}

	// Show resolves bound plan from state.db with no argument.
	showOut, err := runPlanCLI(t, "", "show", "--json")
	if err != nil {
		t.Fatalf("grid plan show failed: %v (%s)", err, showOut)
	}
	if !strings.Contains(showOut, `"6b716d6d3be3"`) {
		t.Fatalf("expected project slug in plan show output, got %s", showOut)
	}

	// Chart emits canonical /workspace/{ws}/{tab_id}#{sfc_id} URL.
	tabID := gridstore.NewTabID()
	sfcID := gridstore.NewSurfaceID()
	origHandler := activePlanRig.apiTS.Config.Handler
	chartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chart") {
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"workspace":"hexokit"`) {
				t.Errorf("expected workspace in chart body, got %s", raw)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"server":     "hexokit",
				"workspace":  "hexokit",
				"window_id":  tabID,
				"tab_id":     tabID,
				"surface_id": sfcID,
				"created":    true,
			})
			return
		}
		origHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(chartSrv.Close)
	setGridOriginEnv(t, chartSrv.URL)
	chartOut, err := runPlanCLI(t, "", "chart", "SHL-105")
	if err != nil {
		t.Fatalf("grid plan chart failed: %v (%s)", err, chartOut)
	}
	if !strings.Contains(chartOut, "/workspace/hexokit/"+tabID+"#"+sfcID) {
		t.Fatalf("expected canonical Grid URL in chart output, got %q", chartOut)
	}

	// Unbind clears state.db cleanly via real server.
	setGridOriginEnv(t, activePlanRig.apiTS.URL)
	unbindOut, err := runPlanCLI(t, "", "unbind", "--json")
	if err != nil {
		t.Fatalf("grid plan unbind failed: %v (%s)", err, unbindOut)
	}
	if got, gerr := store.GetPlanProject("hexokit"); gerr != nil || got != "" {
		t.Fatalf("expected empty plan binding after unbind, got (%q, %v)", got, gerr)
	}
}

type fakeGridLinearClient struct {
	mu       sync.Mutex
	graph    *linear.PlanGraph
	schema   linear.TeamSchema
	comments []string
}

func (f *fakeGridLinearClient) GetProjectGraph(context.Context, string) (*linear.PlanGraph, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.graph, nil
}
func (f *fakeGridLinearClient) GetTeamSchema(context.Context, string) (linear.TeamSchema, error) {
	return f.schema, nil
}
func (f *fakeGridLinearClient) GetIssue(_ context.Context, keyOrID string) (linear.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, iss := range f.graph.Issues {
		if iss.Identifier == keyOrID || iss.ID == keyOrID {
			return iss, nil
		}
	}
	return linear.Issue{}, errors.New("issue not found")
}
func (f *fakeGridLinearClient) UpdateIssueState(_ context.Context, issueID, stateID string) (linear.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.graph.Issues {
		if f.graph.Issues[i].ID == issueID {
			for _, st := range f.schema.States {
				if st.ID == stateID {
					f.graph.Issues[i].StateName = st.Name
					f.graph.Issues[i].CanonicalState = st.Name
					break
				}
			}
			return f.graph.Issues[i], nil
		}
	}
	return linear.Issue{}, errors.New("issue not found")
}
func (f *fakeGridLinearClient) CreateComment(_ context.Context, _ string, body string) (linear.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, body)
	return linear.Comment{ID: "c1", Body: body}, nil
}
func (f *fakeGridLinearClient) UpdateProjectStatus(context.Context, string, linear.ProjectStatusType) error {
	return nil
}

type fakeWtRunner struct {
	wtPath string
	branch string
}

func (r fakeWtRunner) Run(ctx context.Context, dir string, argv ...string) (string, error) {
	if len(argv) >= 2 && argv[0] == "wt" && argv[1] == "create" {
		b, _ := json.Marshal(map[string]any{
			"ok": true,
			"result": map[string]any{
				"path":     r.wtPath,
				"branch":   r.branch,
				"base_sha": "deadbeef",
			},
		})
		return string(b), nil
	}
	return autopilot.ExecRunner{}.Run(ctx, dir, argv...)
}

func TestChannelGridPlanTickDispatchesIntoGmuxdAndStampsCanonicalURL(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	store := gridstore.NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	muxDir, err := os.MkdirTemp("", "xk-pg-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{})

	repoRoot := initTestGitRepo(t)
	_ = os.MkdirAll(filepath.Join(repoRoot, "fab"), 0o755)
	wtDir := initTestGitRepo(t)
	_ = os.MkdirAll(filepath.Join(wtDir, "fab"), 0o755)

	wsID := gridstore.NewWorkspaceID()
	t.Cleanup(func() { muxMgr.StopForTest() })
	if _, _, _, err := store.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		ID:            wsID,
		Slug:          "hexokit",
		Name:          "HexoKit",
		OperatorRoot:  repoRoot,
		Ephemeral:     true,
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPlanProject("hexokit", "6b716d6d3be3"); err != nil {
		t.Fatal(err)
	}

	fl := &fakeGridLinearClient{
		graph: &linear.PlanGraph{
			Project: linear.Project{ID: "p1", SlugID: "6b716d6d3be3", Name: "Pure Gmux", Policy: linear.DefaultPolicy()},
			Issues: []linear.Issue{{
				ID: "iss-40", Identifier: "SHL-40", Title: "Grid dispatch test",
				Kind: linear.KindBuild, Actor: linear.ActorAI,
				StateName: linear.StateReady, CanonicalState: linear.StateReady, TeamID: "t1",
			}},
		},
		schema: linear.TeamSchema{
			TeamID: "t1", TeamKey: "SHL",
			States: []linear.WorkflowState{
				{ID: "s0", Name: linear.StateBacklog, Type: "backlog"},
				{ID: "s1", Name: linear.StateReady, Type: "unstarted"},
				{ID: "s2", Name: linear.StateInProgress, Type: "started"},
				{ID: "s3", Name: linear.StateInReview, Type: "started"},
				{ID: "s4", Name: linear.StateDone, Type: "completed"},
				{ID: "s5", Name: linear.StateCanceled, Type: "canceled"},
			},
		},
	}

	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	env, err := serverruntime.BuildGridPlanMachineEnv(ctx, serverruntime.GridPlanEnvOptions{
		Service:   svc,
		Workspace: "hexokit",
		PlanKey:   operator.PlanKey{Org: "shllai", Project: "6b716d6d3be3"},
		StatePath: statePath,
		Origin:    "https://hk.example.test",
		Linear:    fl,
		Run:       fakeWtRunner{wtPath: wtDir, branch: "feat/shl-40"},
		ResolveArgv: func(context.Context, riff.PaneSpec, string, string) ([]string, error) {
			return []string{"/bin/sh", "-c", "sleep 30"}, nil
		},
	})
	if err != nil {
		t.Fatalf("BuildGridPlanMachineEnv: %v", err)
	}
	env.HasFab = func(p string) bool { return fabconfig.IsFabProject(p) || p == repoRoot || p == wtDir }

	tickRes, err := planmachine.Tick(ctx, env, "6b716d6d3be3", planmachine.TickOptions{})
	if err != nil {
		t.Fatalf("planmachine.Tick: %v", err)
	}
	if !tickRes.Changed || len(tickRes.Actions) != 1 || tickRes.Actions[0].Kind != planmachine.ActionDispatch {
		t.Fatalf("unexpected TickResult: %+v", tickRes)
	}

	urlPattern := regexp.MustCompile(`^https://hk\.example\.test/workspace/hexokit/tab_[0-9A-Z]{26}#sfc_[0-9A-Z]{26}$`)
	if !urlPattern.MatchString(tickRes.Actions[0].TabURL) {
		t.Fatalf("expected canonical Grid TabURL, got %q", tickRes.Actions[0].TabURL)
	}
	if len(fl.comments) == 0 || !strings.Contains(fl.comments[0], tickRes.Actions[0].TabURL) {
		t.Fatalf("expected dispatch comment to carry canonical Grid URL %q, got %v", tickRes.Actions[0].TabURL, fl.comments)
	}

	links, err := store.ListPlanIssueTabs("hexokit")
	if err != nil || len(links) != 1 || links[0].IssueKey != "SHL-40" {
		t.Fatalf("expected SHL-40 stamped in plan_issue_links, got %+v (err=%v)", links, err)
	}
}

type recordingRollbackRunner struct {
	wtPath    string
	branch    string
	wtDeletes []string
}

func (r *recordingRollbackRunner) Run(ctx context.Context, dir string, argv ...string) (string, error) {
	if len(argv) >= 2 && argv[0] == "wt" && argv[1] == "create" {
		b, _ := json.Marshal(map[string]any{
			"ok": true,
			"result": map[string]any{"path": r.wtPath, "branch": r.branch, "base_sha": "deadbeef"},
		})
		return string(b), nil
	}
	if len(argv) >= 3 && argv[0] == "wt" && argv[1] == "delete" {
		r.wtDeletes = append(r.wtDeletes, argv[2])
		return "", nil
	}
	return autopilot.ExecRunner{}.Run(ctx, dir, argv...)
}

func TestGridPlanSpawnerRollsBackNewWorktreeOnPostCreateFailure(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	store := gridstore.NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	muxDir, err := os.MkdirTemp("", "xk-rb-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{})

	wsID := gridstore.NewWorkspaceID()
	t.Cleanup(func() { muxMgr.StopForTest() })
	if _, _, _, err := store.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		ID:            wsID,
		Slug:          "hexokit",
		Name:          "HexoKit",
		Ephemeral:     true,
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{}); err != nil {
		t.Fatal(err)
	}

	repoRoot := initTestGitRepo(t)
	wtDir := initTestGitRepo(t)
	runner := &recordingRollbackRunner{wtPath: wtDir, branch: "feat/rollback-test"}

	spawner := serverruntime.GridPlanSpawner{
		Service:   svc,
		Workspace: "hexokit",
		Run:       runner,
		ResolveArgv: func(context.Context, riff.PaneSpec, string, string) ([]string, error) {
			return []string{"/bin/sh", "-c", "sleep 30"}, nil
		},
	}

	injectedErr := errors.New("opened persistence failed")
	_, err = spawner.Spawn(context.Background(), autopilot.SpawnRequest{
		Repo:    repoRoot,
		Session: "hexokit",
		Prompt:  "/fab-discuss",
		Opened: func(autopilot.SpawnResult) error {
			return injectedErr
		},
	})
	if !errors.Is(err, injectedErr) {
		t.Fatalf("expected injected Opened error, got %v", err)
	}
	if len(runner.wtDeletes) != 1 || runner.wtDeletes[0] != wtDir {
		t.Fatalf("expected wt delete %q on post-wt-create failure, got %v", wtDir, runner.wtDeletes)
	}
	if doc, rerr := store.ReadWorkspace(wsID); rerr != nil || len(doc.TabOrder) != 0 {
		t.Fatalf("expected 0 committed tabs after rollback, got %v (err=%v)", doc.TabOrder, rerr)
	}
}
