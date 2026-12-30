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
	"grid/internal/gridstore"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/snapshot"
)

type fakeServerBridge struct {
	svc      *gridstore.Service
	origin   string
	changed  []string
	notified []string
	facts    gigfacts.Snapshot
}

func (f *fakeServerBridge) GridService() *gridstore.Service { return f.svc }
func (f *fakeServerBridge) PlanRouter() (*linear.MultiHostCache, error) {
	return nil, errors.New("unconfigured")
}
func (f *fakeServerBridge) PlanCache() *linear.HostCache { return nil }
func (f *fakeServerBridge) PlanChanged(slug string)      { f.changed = append(f.changed, slug) }
func (f *fakeServerBridge) SetPlanKick(_ context.Context, _ func(context.Context, string)) {
}
func (f *fakeServerBridge) CanonicalOrigin() string { return f.origin }
func (f *fakeServerBridge) Notify(_ context.Context, title, body, _ string) {
	f.notified = append(f.notified, title+":"+body)
}
func (f *fakeServerBridge) GigFactsSnapshot() gigfacts.Snapshot { return f.facts }

func TestBuildGridPlanMachineEnvRequiresSingletonService(t *testing.T) {
	if _, err := BuildGridPlanMachineEnv(context.Background(), GridPlanEnvOptions{Workspace: "ws"}); err == nil {
		t.Fatal("expected error when Service is nil")
	}
}

func TestRuntimeUsesSingletonGridService(t *testing.T) {
	tmp := t.TempDir()
	gridDir := filepath.Join(tmp, "grid")
	store := gridstore.NewStore(gridDir)
	t.Cleanup(func() { _ = store.Close() })

	wsID := gridstore.NewWorkspaceID()
	_, _, _, err := store.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		Rev:           1,
		UpdatedAt:     time.Now().UTC(),
		ID:            wsID,
		Slug:          "alpha-ws",
		Name:          "Alpha",
		MuxID:         wsID,
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPlanProject("alpha-ws", "proj-1"); err != nil {
		t.Fatal(err)
	}

	svc := gridstore.NewService(store, nil, gridstore.ServiceOptions{})
	statePath := filepath.Join(tmp, "operator", "state.yaml")
	cronDir := filepath.Join(tmp, "cron")

	rt := New(Options{
		ResolveSelf:  func() (string, error) { return "/usr/local/bin/gridd", nil },
		StatePathFn:  func() (string, error) { return statePath, nil },
		CronDirFn:    func() (string, error) { return cronDir, nil },
		HostWakePathFn: func() (string, error) { return filepath.Join(tmp, "operator", "host.wake"), nil },
	})
	bridge := &fakeServerBridge{svc: svc, origin: "http://127.0.0.1:6133"}
	rt.AttachServer(context.Background(), bridge)

	hl, ok := rt.BuildHostOperatorLoop(snapshot.NewStore(filepath.Join(tmp, "snapshots")))
	if !ok || hl == nil {
		t.Fatalf("BuildHostOperatorLoop = (%v, %v), want non-nil true", hl, ok)
	}

	slugs, err := rt.ListGridWorkspaces(context.Background())
	if err != nil || len(slugs) != 1 || slugs[0] != "alpha-ws" {
		t.Fatalf("ListGridWorkspaces = (%v, %v), want [alpha-ws]", slugs, err)
	}
	proj, err := rt.GetGridWorkspacePlanProject(context.Background(), "alpha-ws")
	if err != nil || proj != "proj-1" {
		t.Fatalf("GetGridWorkspacePlanProject = (%q, %v), want proj-1", proj, err)
	}

	// Unbound workspace autopilot step runs cleanly over singleton Grid service.
	pass, err := rt.RunUnboundWorkspaceAutopilotStep(context.Background(), "alpha-ws")
	if err != nil || pass == nil || pass.Busy {
		t.Fatalf("RunUnboundWorkspaceAutopilotStep = (%+v, %v)", pass, err)
	}
	// Verify state.yaml was untouched on empty workspace.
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
	store := gridstore.NewStore(filepath.Join(tmp, "grid"))
	t.Cleanup(func() { _ = store.Close() })
	muxDir, err := os.MkdirTemp("", "gmux-sr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	agentDir := filepath.Join(tmp, "agent-state")
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{AgentStateDir: agentDir})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, ws, _, err := svc.CreateWorkspace(ctx, gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "snap-ws",
		Name:        "Snap WS",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { muxMgr.StopForTest(ws.MuxID) })

	ws, tab, _, err := svc.CreateTab(ctx, ws.ID, gridstore.CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "Worker",
		Surface: &gridstore.SurfaceSpec{
			Kind: gridstore.SurfaceTerminal,
			Terminal: &gridstore.TerminalSpawnSpec{
				Cwd:  t.TempDir(),
				Argv: []string{"/bin/sh", "-c", "sleep 30"},
				Cols: 80,
				Rows: 24,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sfcID := gridstore.DFSSurfaces(tab.Layout)[0]
	termID := ws.Resources[ws.Surfaces[sfcID].ResourceID].Terminal.TerminalID
	epoch := time.Now().Add(-2 * time.Minute).Unix()
	if err := gridstore.WriteAgentState(agentDir, gridstore.AgentStateSidecar{
		MuxID:      ws.MuxID,
		TerminalID: termID,
		State:      "idle",
		StateAt:    epoch,
		PID:        os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}

	got, err := GridSnapshotPanes(ctx, svc, "snap-ws")
	if err != nil {
		t.Fatalf("GridSnapshotPanes: %v", err)
	}
	p, ok := got[sfcID]
	if !ok {
		t.Fatalf("missing surface %s in %+v", sfcID, got)
	}
	if p.WindowID != tab.ID || p.AgentState != "idle" || p.AgentStateEpoch != epoch {
		t.Fatalf("PaneInfo = %+v, want WindowID=%s AgentState=idle AgentStateEpoch=%d", p, tab.ID, epoch)
	}
}
