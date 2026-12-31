package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/api"
	"grid/internal/autopilot"
	"grid/internal/cron"
	"grid/internal/filelock"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/riff"
	"grid/internal/serverboot"
)

func isolateSoleWriterEnv(t *testing.T) (stateHome, gridDir, opDir, cronDir string) {
	t.Helper()
	stateHome = t.TempDir()
	cfgDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("GRID_CONFIG_DIR", cfgDir)
	t.Setenv("GRID_HOST", "127.0.0.1")
	t.Setenv("GRID_PORT", "")
	t.Setenv("GRID_API_TOKEN", "")
	gridDir = filepath.Join(stateHome, "grid", "grid")
	opDir = filepath.Join(stateHome, "grid", "operator")
	cronDir = filepath.Join(stateHome, "grid", "cron")
	return stateHome, gridDir, opDir, cronDir
}

func startBootServerForE2E(t *testing.T, mode api.ServerMode) (addr string, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	readyCh := make(chan string, 1)
	doneCh := make(chan error, 1)

	go func() {
		doneCh <- serverboot.Run(ctx, serverboot.Options{
			Version:    "dev",
			ServerMode: mode,
			BindAddr:   "127.0.0.1:0",
			Hooks: serverboot.Hooks{
				OnServerReady: func(_ context.Context, listenAddr string, _ *api.Server) {
					select {
					case readyCh <- listenAddr:
					default:
					}
				},
			},
		})
	}()

	select {
	case addr = <-readyCh:
		t.Cleanup(func() {
			cancel()
			select {
			case <-doneCh:
			case <-time.After(10 * time.Second):
			}
		})
		return addr, cancel, doneCh
	case err := <-doneCh:
		cancel()
		t.Fatalf("serverboot.Run exited early: %v", err)
		return "", cancel, doneCh
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for serverboot.Run ready")
		return "", cancel, doneCh
	}
}

func TestSoleWriterE2E_DuplicateStartupRejectedAndLockRecovery(t *testing.T) {
	_, gridDir, _, _ := isolateSoleWriterEnv(t)

	addr1, cancel1, done1 := startBootServerForE2E(t, api.ServerModeHeadless)

	// 1. Verify /api/health advertises soleWriter + Schema v3 + API v2.
	resp, err := http.Get("http://" + addr1 + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	defer resp.Body.Close()
	var health struct {
		Status       string `json:"status"`
		ServerMode   string `json:"serverMode"`
		API          gridv2.HealthAPIVersion `json:"api"`
		Capabilities struct {
			SoleWriter bool `json:"soleWriter"`
		} `json:"capabilities"`
		Store struct {
			SchemaVersion int  `json:"schemaVersion"`
			SoleWriter    bool `json:"soleWriter"`
		} `json:"store"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode /api/health: %v", err)
	}
	if !health.Capabilities.SoleWriter || !health.Store.SoleWriter || health.Store.SchemaVersion != 3 || health.API.Current != 2 {
		t.Fatalf("unexpected health payload: %+v", health)
	}

	// 2. Second startup against the same state dir fails fast with *gridpages.WriterLockError.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	err2 := serverboot.Run(ctx2, serverboot.Options{
		Version:    "dev",
		ServerMode: api.ServerModeTransition,
		BindAddr:   "127.0.0.1:0",
	})
	var lockErr *gridpages.WriterLockError
	if !errors.As(err2, &lockErr) {
		t.Fatalf("second startup err = %v, want *gridpages.WriterLockError", err2)
	}
	if lockErr.Owner.PID != os.Getpid() {
		t.Fatalf("lock owner PID = %d, want %d", lockErr.Owner.PID, os.Getpid())
	}

	// 3. Shutdown first server and confirm a fresh server recovers cleanly.
	cancel1()
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("first server exit err: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("first server did not exit cleanly")
	}

	st, err := gridpages.ProbeWriterLock(gridDir)
	if err != nil || st.Held {
		t.Fatalf("ProbeWriterLock after clean stop = (%+v, %v), want Held=false", st, err)
	}

	addr3, cancel3, done3 := startBootServerForE2E(t, api.ServerModeTransition)
	if addr3 == "" {
		t.Fatal("expected non-empty listen addr after recovery")
	}
	cancel3()
	<-done3
}

func TestSoleWriterE2E_OlderWritersBlocked(t *testing.T) {
	_, gridDir, opDir, cronDir := isolateSoleWriterEnv(t)

	_, cancel, done := startBootServerForE2E(t, api.ServerModeHeadless)

	opStatePath := filepath.Join(opDir, "state.yaml")
	if held, err := operator.ProbeStateLock(opStatePath); err != nil || !held {
		t.Fatalf("ProbeStateLock while server runs = (%v, %v), want held=true", held, err)
	}
	opLockFile, err := os.OpenFile(opStatePath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open state.yaml.lock: %v", err)
	}
	defer func() { _ = opLockFile.Close() }()
	if err := filelock.TryExclusive(opLockFile); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("external TryExclusive on state.yaml.lock = %v, want filelock.ErrBusy", err)
	}

	tickHeld, entriesHeld, err := cron.ProbeLocks(cronDir)
	if err != nil || !tickHeld || !entriesHeld {
		t.Fatalf("cron.ProbeLocks = (%v, %v, %v), want (true, true, nil)", tickHeld, entriesHeld, err)
	}
	cronLockFile, err := os.OpenFile(filepath.Join(cronDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open cron/.lock: %v", err)
	}
	defer func() { _ = cronLockFile.Close() }()
	if err := filelock.TryExclusive(cronLockFile); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("external TryExclusive on cron/.lock = %v, want filelock.ErrBusy", err)
	}
	cronDirLockFile, err := os.Open(cronDir)
	if err != nil {
		t.Fatalf("open cron dir lock: %v", err)
	}
	defer func() { _ = cronDirLockFile.Close() }()
	if err := filelock.TryExclusive(cronDirLockFile); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("external TryExclusive on cronDir = %v, want filelock.ErrBusy", err)
	}

	cancel()
	<-done

	ro := gridpages.OpenReadOnlyStore(gridDir, gridpages.StoreOptions{})
	meta, err := ro.ReadMetaInfo(context.Background())
	_ = ro.Close()
	if err != nil || meta.SchemaVersion != gridv2.SchemaVersionCurrent || !meta.SoleWriter {
		t.Fatalf("ReadMetaInfo after stop = (%+v, %v), want schema v3 sole_writer", meta, err)
	}
	roWrite := gridpages.OpenReadOnlyStore(gridDir, gridpages.StoreOptions{})
	defer func() { _ = roWrite.Close() }()
	if _, err := roWrite.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "ro-blocked",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "W", Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"}},
	}, gridpages.TerminalBinding{}); !errors.Is(err, gridpages.ErrReadOnly) {
		t.Fatalf("read-only mutation err = %v, want ErrReadOnly", err)
	}

	db, err := sql.Open("sqlite", filepath.Join(gridDir, "state.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = db.Close() }()
	var ver int
	if err := db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).Scan(&ver); err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if ver != gridv2.SchemaVersionCurrent {
		t.Fatalf("schema_version = %d, want %d", ver, gridv2.SchemaVersionCurrent)
	}
}

type e2eNoopSpawner struct {
	mu    sync.Mutex
	calls int
}

func (s *e2eNoopSpawner) Spawn(_ context.Context, _ autopilot.SpawnRequest) (autopilot.SpawnResult, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return autopilot.SpawnResult{PaneID: "unexpected-duplicate"}, nil
}

func (s *e2eNoopSpawner) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type e2eGridPanes struct {
	live map[string]operator.PaneInfo
}

func (p e2eGridPanes) Snapshot(context.Context) (map[string]operator.PaneInfo, error) {
	out := make(map[string]operator.PaneInfo, len(p.live))
	for k, v := range p.live {
		out[k] = v
	}
	return out, nil
}

func (p e2eGridPanes) PID(_ context.Context, paneID string) (int, error) {
	if _, ok := p.live[paneID]; !ok {
		return 0, errors.New("not live")
	}
	return os.Getpid(), nil
}

func TestSoleWriterE2E_RestartDuringDispatchSingleAttempt(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	gridDir := filepath.Join(tmp, "grid")
	store := gridpages.NewIntegratedStore(gridDir, gridpages.StoreOptions{DefaultName: "e2e-repo"})
	t.Cleanup(func() { _ = store.Close() })
	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{})

	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	wtPath := filepath.Join(tmp, "wt-task-1")
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		t.Fatal(err)
	}

	created, err := store.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "t-1",
			Owner:    "operator",
			Terminal: &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: wtPath}},
		},
	}, gridpages.TerminalBinding{TerminalID: 42, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	tabID := created.Tab.ID
	resJSON, err := json.Marshal(gridpages.OperatorTabResult{
		HostID: wsDoc.HostID,
		PageID: created.Page.ID,
		TabID:  tabID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordExternalOp(ctx, gridpages.OpSpec{OpID: opID}, resJSON); err != nil {
		t.Fatalf("RecordExternalOp: %v", err)
	}

	statePath := filepath.Join(tmp, "operator", "state.yaml")
	spawner := &e2eNoopSpawner{}
	e2ePlanKey := operator.PlanKey{Org: "shllai", Project: "e2e-plan"}
	attemptID := operator.AttemptID(e2ePlanKey, "SHL-174-E2E")
	env := autopilot.Env{
		Server:      wsDoc.HostID,
		PlanKey:     e2ePlanKey,
		StatePath:   statePath,
		GridService: svc,
		Spawn:       spawner,
		Panes: e2eGridPanes{
			live: map[string]operator.PaneInfo{
				tabID: {PaneID: tabID, WindowID: tabID, Cwd: wtPath, Command: "sh"},
			},
		},
		Session: func(context.Context, string) (string, error) { return "proj", nil },
	}

	if err := operator.Mutate(statePath, func(st *operator.State) error {
		st.Attempts = append(st.Attempts, operator.Attempt{
			ID:               attemptID,
			Workspace:        wsDoc.HostID,
			PlanKey:          e2ePlanKey,
			IssueKey:         "SHL-174-E2E",
			Repo:             tmp,
			Base:             "main",
			BaseSHA:          "0000000000000000000000000000000000000000",
			Task:             "build task",
			Plain:            true,
			Spawning:         time.Now().UTC().Format(time.RFC3339),
			DispatchOpID:     opID,
			SpawningWorktree: wtPath,
			SpawningBranch:   "feat/t-1",
		})
		return nil
	}); err != nil {
		t.Fatalf("seed operator state: %v", err)
	}

	res, err := autopilot.Step(ctx, env)
	if err != nil {
		t.Fatalf("autopilot.Step error: %v", err)
	}
	if spawner.Calls() != 0 || len(res.Escalations) != 0 {
		t.Fatalf("expected 0 duplicate spawns and 0 escalations, got calls=%d esc=%+v", spawner.Calls(), res.Escalations)
	}
	stAfter, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	a := stAfter.Attempts[0]
	if a.Pane != tabID || a.Spawning != "" || a.DispatchOpID != "" || a.Worktree != wtPath || a.Branch != "feat/t-1" {
		t.Fatalf("resumed attempt = %+v, want Pane=%s Spawning='' Worktree=%s", a, tabID, wtPath)
	}
}

type e2eFakePlanLinear struct {
	mu      sync.Mutex
	slug    string
	content string
}

func (f *e2eFakePlanLinear) ListProjects(context.Context) ([]linear.ProjectSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []linear.ProjectSummary{{ID: "proj-id", SlugID: f.slug, Name: "E2E Plan", URL: "https://linear.app/shllai/project/" + f.slug}}, nil
}

func (f *e2eFakePlanLinear) ListProjectsByLabel(context.Context, string) ([]linear.ProjectSummary, error) {
	return nil, nil
}

func (f *e2eFakePlanLinear) AddProjectLabel(_ context.Context, _ string, _ string, _ string) (linear.Project, bool, error) {
	p, err := f.GetProject(context.Background(), f.slug)
	return p, false, err
}

func (f *e2eFakePlanLinear) RemoveProjectLabel(_ context.Context, _ string, _ string) (linear.Project, bool, error) {
	p, err := f.GetProject(context.Background(), f.slug)
	return p, false, err
}

func (f *e2eFakePlanLinear) GetProject(_ context.Context, _ string) (linear.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return linear.Project{
		ID:      "proj-id",
		SlugID:  f.slug,
		Name:    "E2E Plan",
		URL:     "https://linear.app/shllai/project/" + f.slug,
		Content: f.content,
		Policy:  linear.ParseProjectPolicy(f.content),
	}, nil
}

func (f *e2eFakePlanLinear) GetProjectGraph(_ context.Context, _ string) (*linear.PlanGraph, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	proj := linear.Project{
		ID:      "proj-id",
		SlugID:  f.slug,
		Name:    "E2E Plan",
		URL:     "https://linear.app/shllai/project/" + f.slug,
		Content: f.content,
		Policy:  linear.ParseProjectPolicy(f.content),
	}
	return &linear.PlanGraph{Project: proj}, nil
}

func (f *e2eFakePlanLinear) GetProjectRevision(context.Context, string) (time.Time, error) {
	return time.Now().UTC(), nil
}

func (f *e2eFakePlanLinear) GetTeamSchema(context.Context, string) (linear.TeamSchema, error) {
	return linear.TeamSchema{}, nil
}

func (f *e2eFakePlanLinear) GetIssue(context.Context, string) (linear.Issue, error) {
	return linear.Issue{}, errors.New("not found")
}

func (f *e2eFakePlanLinear) CreateComment(context.Context, string, string) (linear.Comment, error) {
	return linear.Comment{}, nil
}

func (f *e2eFakePlanLinear) UpdateProjectContent(_ context.Context, _ string, content string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.content = content
	return nil
}

func (f *e2eFakePlanLinear) UpdateIssueState(context.Context, string, string) (linear.Issue, error) {
	return linear.Issue{}, nil
}

func TestSoleWriterE2E_ExternalLinearEditPreservedAndOwnerHostFenced(t *testing.T) {
	_, gridDir, _, _ := isolateSoleWriterEnv(t)

	store := gridpages.NewIntegratedStore(gridDir, gridpages.StoreOptions{DefaultName: "plan-ws"})
	t.Cleanup(func() { _ = store.Close() })

	fake := &e2eFakePlanLinear{
		slug:    "e2e-plan",
		content: "## Goal\nExternal edit from Linear UI.\n\n## Policy\n- authority: build\n- review_cap: 1\n- owner_host: other-host\n",
	}

	router, apiSrv := api.NewTestRouterAndServer(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, "localhost")
	apiSrv.InitGridService(store, nil)
	apiSrv.SetPlanLinear(func() (api.PlanLinear, error) { return fake, nil })
	httpSrv := httptest.NewServer(router)
	defer httpSrv.Close()

	u, _ := url.Parse(httpSrv.URL)
	t.Setenv("GRID_HOST", u.Hostname())
	t.Setenv("GRID_PORT", u.Port())

	// 1. Cross-host bind without --takeover fails closed (HTTP 409) without mutating binding or Linear.
	bindFailCmd := newRootCmd()
	var out, errBuf bytes.Buffer
	bindFailCmd.SetOut(&out)
	bindFailCmd.SetErr(&errBuf)
	bindFailCmd.SetArgs([]string{"plan", "bind", "e2e-plan", "--server", "plan-ws", "--json"})
	if err := bindFailCmd.Execute(); err == nil {
		t.Fatalf("expected cross-host bind without --takeover to fail; stdout=%s", out.String())
	}
	if listed, _ := apiSrv.PlanBindingsService().List(context.Background()); len(listed.Bindings) != 0 {
		t.Fatalf("cross-host bind mutated state.db: %+v", listed.Bindings)
	}

	// 2. Policy mutation via CLI preserves external Linear Goal edit.
	out.Reset()
	errBuf.Reset()
	polCmd := newRootCmd()
	polCmd.SetOut(&out)
	polCmd.SetErr(&errBuf)
	polCmd.SetArgs([]string{"plan", "policy", "e2e-plan", "--review-cap", "3", "--json"})
	if err := polCmd.Execute(); err != nil {
		t.Fatalf("plan policy via CLI failed: %v (stderr=%s)", err, errBuf.String())
	}
	fake.mu.Lock()
	afterPolicy := fake.content
	fake.mu.Unlock()
	if !strings.Contains(afterPolicy, "External edit from Linear UI.") || !strings.Contains(afterPolicy, "**review_cap:** `3`") {
		t.Fatalf("policy mutation did not preserve external edit or update review_cap:\n%s", afterPolicy)
	}

	// 3. Bind with --takeover preserves external edit.
	out.Reset()
	errBuf.Reset()
	bindOKCmd := newRootCmd()
	bindOKCmd.SetOut(&out)
	bindOKCmd.SetErr(&errBuf)
	bindOKCmd.SetArgs([]string{"plan", "bind", "e2e-plan", "--server", "plan-ws", "--takeover", "--json"})
	if err := bindOKCmd.Execute(); err != nil {
		t.Fatalf("plan bind --takeover failed: %v (stderr=%s)", err, errBuf.String())
	}
	if listed, err := apiSrv.PlanBindingsService().List(context.Background()); err != nil || len(listed.Bindings) != 1 || listed.Bindings[0].ProjectSlug != "e2e-plan" {
		t.Fatalf("bound projects = %+v (err=%v), want e2e-plan", listed.Bindings, err)
	}

	// Non-nil riff.SpawnGrid Store guard remains enforced.
	if _, err := riff.SpawnGrid(context.Background(), riff.GridOptions{}); err == nil {
		t.Fatal("expected riff.SpawnGrid with nil Store to fail")
	}
}

func TestSoleWriterE2E_PreflightCLIReportsObsoleteAndClean(t *testing.T) {
	stateHome, gridDir, _, cronDir := isolateSoleWriterEnv(t)

	origPreflight := soleWriterPreflightFn
	soleWriterPreflightFn = defaultSoleWriterPreflight
	t.Cleanup(func() { soleWriterPreflightFn = origPreflight })
	t.Cleanup(func() { _ = os.MkdirAll(stateHome, 0o755) })

	origGridDirFn := gridStoreDirFn
	gridStoreDirFn = func() (string, error) { return gridDir, nil }
	t.Cleanup(func() { gridStoreDirFn = origGridDirFn })

	// 1. Seed legacy cron entry (`run: operator-loop`) -> doctor --json fails with obsolete_writers_detected.
	if err := os.MkdirAll(cronDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cronDir, "default.yaml"), []byte("entries:\n  - id: old1\n    run: operator-loop\n    schedule:\n      kind: every\n      interval: 5m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newDoctorCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err == nil {
		t.Fatalf("doctor --json unexpectedly succeeded with legacy cron operator-loop: %s", out.String())
	}
	if !strings.Contains(out.String(), `"obsolete_writers_detected"`) || !strings.Contains(out.String(), `"legacy_cron_operator_loop"`) {
		t.Fatalf("doctor --json output missing obsolete writer classification: %s", out.String())
	}

	// 2. Remove legacy entry and start live Schema v3 server -> doctor --json reports clean!
	_ = os.Remove(filepath.Join(cronDir, "default.yaml"))
	addr, cancel, done := startBootServerForE2E(t, api.ServerModeHeadless)
	u, _ := url.Parse("http://" + addr)
	t.Setenv("GRID_HOST", u.Hostname())
	t.Setenv("GRID_PORT", u.Port())

	out.Reset()
	errBuf.Reset()
	cleanCmd := newDoctorCmd()
	cleanCmd.SetOut(&out)
	cleanCmd.SetErr(&errBuf)
	cleanCmd.SetArgs([]string{"--json"})
	if err := cleanCmd.Execute(); err != nil {
		t.Fatalf("doctor --json failed against live v3 server: %v (%s)", err, out.String())
	}
	if !strings.Contains(out.String(), `"clean"`) || !strings.Contains(out.String(), `"sole_writer_active": true`) {
		t.Fatalf("doctor --json output missing clean preflight: %s", out.String())
	}
	cancel()
	<-done
}
