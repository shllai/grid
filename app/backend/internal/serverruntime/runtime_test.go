package serverruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/gigfacts"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/settings"
	"grid/internal/snapshot"
)

type fakeServerBridge struct {
	svc      *gridpages.Service
	pb       *planbindings.Service
	origin   string
	changed  []string
	notified []string
	facts    gigfacts.Snapshot
}

func (f *fakeServerBridge) GridService() *gridpages.Service    { return f.svc }
func (f *fakeServerBridge) PlanBindings() *planbindings.Service { return f.pb }
func (f *fakeServerBridge) PlanRouter() (*linear.MultiHostCache, error) {
	return nil, errors.New("unconfigured")
}
func (f *fakeServerBridge) PlanCache() *linear.HostCache { return nil }
func (f *fakeServerBridge) PlanChanged(slug string)      { f.changed = append(f.changed, slug) }
func (f *fakeServerBridge) SetPlanKick(_ context.Context, _ func(context.Context, string, operator.PlanKey)) {
}
func (f *fakeServerBridge) CanonicalOrigin() string { return f.origin }
func (f *fakeServerBridge) Notify(_ context.Context, title, body, _ string) {
	f.notified = append(f.notified, title+":"+body)
}
func (f *fakeServerBridge) GigFactsSnapshot() gigfacts.Snapshot { return f.facts }

func TestBuildGridPlanMachineEnvRequiresSingletonService(t *testing.T) {
	if _, err := BuildGridPlanMachineEnv(context.Background(), GridPlanEnvOptions{Workspace: "host_y8m4k2qx7n3p"}); err == nil {
		t.Fatal("expected error when Service is nil")
	}
}

func TestRuntimeUsesSingletonGridServiceAndPlanBindings(t *testing.T) {
	tmp := t.TempDir()
	gridDir := filepath.Join(tmp, "grid")
	store := gridpages.NewIntegratedStore(gridDir, gridpages.StoreOptions{DefaultName: "Alpha"})
	t.Cleanup(func() { _ = store.Close() })

	ctx := context.Background()
	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pb := planbindings.NewService(gridpages.NewPlanBindingsCoordinator(store))
	if _, err := pb.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: wsDoc.Rev,
		PlanKey:     "shllai:proj-1",
	}); err != nil {
		t.Fatal(err)
	}

	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{})
	statePath := filepath.Join(tmp, "operator", "state.yaml")
	cronDir := filepath.Join(tmp, "cron")

	rt := New(Options{
		ResolveSelf:    func() (string, error) { return "/usr/local/bin/gridd", nil },
		StatePathFn:    func() (string, error) { return statePath, nil },
		CronDirFn:      func() (string, error) { return cronDir, nil },
		HostWakePathFn: func() (string, error) { return filepath.Join(tmp, "operator", "host.wake"), nil },
	})
	bridge := &fakeServerBridge{svc: svc, pb: pb, origin: "https://grid.example.org"}
	rt.AttachServer(ctx, bridge)

	hl, ok := rt.BuildHostOperatorLoop(snapshot.NewStore(filepath.Join(tmp, "snapshots")))
	if !ok || hl == nil {
		t.Fatalf("BuildHostOperatorLoop = (%v, %v), want non-nil true", hl, ok)
	}

	hosts, err := rt.ListGridWorkspaces(ctx)
	if err != nil || len(hosts) != 1 || hosts[0] != wsDoc.HostID {
		t.Fatalf("ListGridWorkspaces = (%v, %v), want [%s]", hosts, err, wsDoc.HostID)
	}
	targets, err := rt.ListBoundPlanTargets(ctx, hosts)
	if err != nil || len(targets) != 1 || targets[0].PlanKey.String() != "shllai:proj-1" {
		t.Fatalf("ListBoundPlanTargets = (%+v, %v)", targets, err)
	}

	// Unbound workspace autopilot step runs cleanly over singleton Grid service.
	pass, err := rt.RunUnboundWorkspaceAutopilotStep(ctx, wsDoc.HostID)
	if err != nil || pass == nil || pass.Busy {
		t.Fatalf("RunUnboundWorkspaceAutopilotStep = (%+v, %v)", pass, err)
	}
	if st, err := operator.Load(statePath); err != nil || len(st.Attempts) != 0 {
		t.Fatalf("unexpected operator state: (%+v, %v)", st, err)
	}

	// Unresolvable binary disables HostLoop gracefully.
	disabledRT := New(Options{ResolveSelf: func() (string, error) { return "", errors.New("missing") }})
	if hl2, ok2 := disabledRT.BuildHostOperatorLoop(nil); ok2 || hl2 != nil {
		t.Fatalf("expected disabled HostLoop, got (%v, %v)", hl2, ok2)
	}
}

func TestGridSnapshotPanesCarriesWindowIDAndAgentStateEpoch(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	tmp := t.TempDir()
	store := gridpages.NewIntegratedStore(filepath.Join(tmp, "grid"), gridpages.StoreOptions{DefaultName: "Snap WS"})
	t.Cleanup(func() { _ = store.Close() })
	muxDir, err := os.MkdirTemp("", "gmux-sr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	agentDir := filepath.Join(tmp, "agent-state")
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{AgentStateDir: agentDir})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Worker",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  t.TempDir(),
					Argv: []string{"/bin/sh", "-c", "sleep 30"},
					Cols: 80,
					Rows: 24,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := store.ReadTabTerminalBinding(ctx, created.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	epoch := time.Now().Add(-2 * time.Minute).Unix()
	if err := gridpages.WriteAgentState(agentDir, binding.TerminalID, binding.LastIncarnation, gridv2.AgentStateSidecar{
		State:   "idle",
		StateAt: epoch,
		PID:     os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}

	got, err := GridSnapshotPanes(ctx, svc)
	if err != nil {
		t.Fatalf("GridSnapshotPanes: %v", err)
	}
	p, ok := got[created.Tab.ID]
	if !ok {
		t.Fatalf("missing tab %s in %+v", created.Tab.ID, got)
	}
	if p.WindowID != created.Tab.ID || p.AgentState != "idle" || p.AgentStateEpoch != epoch {
		t.Fatalf("PaneInfo = %+v, want WindowID=%s AgentState=idle AgentStateEpoch=%d", p, created.Tab.ID, epoch)
	}
}

func TestRunPlanTickReadsLivePlanMaxWorkersSetting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(settings.ConfigDirEnv, "")

	tmp := t.TempDir()
	store := gridpages.NewIntegratedStore(filepath.Join(tmp, "grid"), gridpages.StoreOptions{DefaultName: "LiveCap"})
	t.Cleanup(func() { _ = store.Close() })

	ctx := context.Background()
	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pb := planbindings.NewService(gridpages.NewPlanBindingsCoordinator(store))
	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{})

	rt := New(Options{
		StatePathFn:    func() (string, error) { return filepath.Join(tmp, "operator", "state.yaml"), nil },
		HostWakePathFn: func() (string, error) { return filepath.Join(tmp, "operator", "host.wake"), nil },
	})
	rt.AttachServer(ctx, &fakeServerBridge{svc: svc, pb: pb, origin: "https://grid.example.org"})
	rt.resolvePlanLinearFn = func(context.Context, string, string) (planmachine.LinearClient, error) {
		return nil, nil
	}

	var seenMaxWorkers []int
	rt.planTickFn = func(_ context.Context, _ planmachine.Env, _ string, opts planmachine.TickOptions) (planmachine.TickResult, error) {
		seenMaxWorkers = append(seenMaxWorkers, opts.MaxWorkers)
		return planmachine.TickResult{}, nil
	}

	target := operatorloop.PlanTarget{
		Workspace: wsDoc.HostID,
		PlanKey:   operator.PlanKey{Org: "shllai", Project: "proj-1"},
	}

	// Default config.yaml absent -> reads default plan.max_workers (3).
	if _, err := rt.RunPlanTick(ctx, target, "timer"); err != nil {
		t.Fatalf("RunPlanTick default: %v", err)
	}

	// Live update config.yaml via settings.Update without recreating Runtime.
	if err := settings.Update(func(s *settings.Settings) (bool, error) {
		s.PlanMaxWorkers = 6
		return true, nil
	}); err != nil {
		t.Fatalf("settings.Update(6): %v", err)
	}
	if _, err := rt.RunPlanTick(ctx, target, "wake"); err != nil {
		t.Fatalf("RunPlanTick after live update to 6: %v", err)
	}

	// Live lower to 1.
	if err := settings.Update(func(s *settings.Settings) (bool, error) {
		s.PlanMaxWorkers = 1
		return true, nil
	}); err != nil {
		t.Fatalf("settings.Update(1): %v", err)
	}
	if _, err := rt.RunPlanTick(ctx, target, "wake"); err != nil {
		t.Fatalf("RunPlanTick after live update to 1: %v", err)
	}

	want := []int{3, 6, 1}
	if len(seenMaxWorkers) != len(want) {
		t.Fatalf("seenMaxWorkers = %v, want %v", seenMaxWorkers, want)
	}
	for i := range want {
		if seenMaxWorkers[i] != want[i] {
			t.Fatalf("seenMaxWorkers[%d] = %d, want %d (all=%v)", i, seenMaxWorkers[i], want[i], seenMaxWorkers)
		}
	}
}
