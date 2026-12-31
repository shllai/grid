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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/apphome"
	"grid/internal/config"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/riff"
)

func newOperatorHandoffTestRig(t *testing.T) (*Server, *gridpages.Service, *gridpages.Store, string, string) {
	t.Helper()
	stateRoot := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	agentDir := filepath.Join(stateRoot, apphome.Name, "agent-state")
	statePath := filepath.Join(stateRoot, apphome.Name, "operator", "state.yaml")

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, srvObj := NewRouterAndServerWithOptions(ctx, logger, config.Config{
		Host: "127.0.0.1",
		Port: 0,
	}, false, RouterOptions{ServerMode: ServerModeHeadless})

	st := gridpages.NewIntegratedStore(filepath.Join(stateRoot, apphome.Name, "grid"), gridpages.StoreOptions{
		DefaultName:     "handoff-host",
		CanonicalOrigin: "https://handoff.example.org",
	})
	t.Cleanup(func() { _ = st.Close() })

	muxMgr := gridpages.NewDefaultMuxManager()
	sv := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: agentDir,
		Viewers:       srvObj.GmuxViewers().GridV2Lookup(),
	})
	srvObj.SetGridService(sv)
	return srvObj, sv, st, agentDir, statePath
}

func TestOperatorTakeover_HandoffDeliveryIdleVsBusyAndCloseReconciliation(t *testing.T) {
	srvObj, sv, st, agentDir, statePath := newOperatorHandoffTestRig(t)
	ctx := context.Background()

	// Seed 2 live gmuxd terminal Tabs (via real pinned gmuxd) + 1 plan Tab.
	ws0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := sv.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Ops",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Op Old",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/cat"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	opOld := p1.Tab.ID
	t.Cleanup(func() {
		if ws, rerr := st.ReadWorkspace(context.Background()); rerr == nil {
			_, _ = sv.CloseTab(context.Background(), opOld, gridv2.CloseTabReq{ExpectedRev: ws.Rev, ConfirmActiveWork: true})
		}
	})

	tNew, err := sv.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Op New",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	opNew := tNew.Tab.ID
	t.Cleanup(func() {
		if ws, rerr := st.ReadWorkspace(context.Background()); rerr == nil {
			_, _ = sv.CloseTab(context.Background(), opNew, gridv2.CloseTabReq{ExpectedRev: ws.Rev, ConfirmActiveWork: true})
		}
	})

	tWorker, err := sv.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tNew.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "SHL-101 Worker",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	workerTab := tWorker.Tab.ID
	t.Cleanup(func() {
		if ws, rerr := st.ReadWorkspace(context.Background()); rerr == nil {
			_, _ = sv.CloseTab(context.Background(), workerTab, gridv2.CloseTabReq{ExpectedRev: ws.Rev, ConfirmActiveWork: true})
		}
	})

	planView, err := sv.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tWorker.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Demo Plan",
			Plan:  &gridv2.PlanTabSpec{ProjectRef: "shllai:demo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed operator/state.yaml with an active worker attempt and an escalated item.
	pk, _ := operator.NewPlanKey("shllai", "demo")
	if err := operator.Mutate(statePath, func(stYAML *operator.State) error {
		stYAML.MigratedLegacy = true
		stYAML.Attempts = []operator.Attempt{
			{
				ID:        operator.AttemptID(pk, "SHL-101"),
				Workspace: ws0.HostID,
				PlanKey:   pk,
				IssueKey:  "SHL-101",
				TabID:     workerTab,
				Pane:      workerTab,
				Stage:     "apply",
				Escalated: map[string]interface{}{"needs_input": "2026-12-31T12:00:00Z"},
				AddedAt:   "2026-12-31T12:00:00Z",
				UpdatedAt: "2026-12-31T12:00:00Z",
			},
			{
				ID:            operator.AttemptID(pk, "SHL-102"),
				Workspace:     ws0.HostID,
				PlanKey:       pk,
				IssueKey:      "SHL-102",
				OperatorTabID: opNew,
				Stage:         "review",
				Escalated:     map[string]interface{}{},
				AddedAt:       "2026-12-31T12:05:00Z",
				UpdatedAt:     "2026-12-31T12:05:00Z",
			},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srvObj.buildRouter())
	defer ts.Close()
	v2H := map[string]string{gridv2.HeaderAPIVersion: "2"}

	// Bind plan shllai:demo with opOld.
	stCode, raw := doV2Req(t, ts.URL, http.MethodPost, gridv2.PathPlanBindingsBind, v2H, gridv2.BindPlanReq{
		ExpectedRev:   planView.Workspace.Rev,
		PlanKey:       "shllai:demo",
		OperatorTabID: opOld,
	})
	if stCode != http.StatusOK {
		t.Fatalf("bind plan = %d: %s", stCode, string(raw))
	}
	var bindResp gridv2.PlanBindingMutationResp
	_ = json.Unmarshal(raw, &bindResp)

	// Mark opNew agent state as "active" -> takeover must commit atomically with Delivered == false!
	opNewBinding, _, err := st.ReadTabTerminalBinding(ctx, opNew)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, opNewBinding.TerminalID, opNewBinding.LastIncarnation, gridv2.AgentStateSidecar{
		State: "active",
	}); err != nil {
		t.Fatal(err)
	}

	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.PathPlanBindingsOperator, v2H, gridv2.SetPlanOperatorReq{
		ExpectedRev:           bindResp.Rev,
		PlanKey:               "shllai:demo",
		OperatorTabID:         opNew,
		ExpectedOperatorTabID: &opOld,
		HandoffNote:           "Busy target takeover",
		DeliverHandoff:        true,
	})
	if stCode != http.StatusOK {
		t.Fatalf("busy takeover = %d: %s", stCode, string(raw))
	}
	var takeoverBusy gridv2.PlanBindingMutationResp
	_ = json.Unmarshal(raw, &takeoverBusy)
	if takeoverBusy.Binding.OperatorTabID != opNew ||
		takeoverBusy.PreviousOperatorTabID != opOld ||
		takeoverBusy.HandoffSummary == nil ||
		takeoverBusy.HandoffSummary.Delivered ||
		!strings.Contains(takeoverBusy.HandoffSummary.Text, "Busy target takeover") ||
		takeoverBusy.HandoffSummary.NeedsYouCount != 1 {
		t.Fatalf("unexpected busy takeover resp: %+v", takeoverBusy)
	}

	// Verify opOld was demoted WITHOUT being killed!
	rtOld, err := sv.ReconcileTab(ctx, opOld)
	if err != nil || rtOld.Terminal == nil || rtOld.Terminal.State != gridv2.TerminalLive {
		t.Fatalf("prior operator tab %s should stay live after takeover: (%+v, %v)", opOld, rtOld, err)
	}

	// Now mark opOld as "idle" and take over Host Operator from opNew -> opOld with deliver_handoff=true.
	opOldBinding, _, err := st.ReadTabTerminalBinding(ctx, opOld)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, opOldBinding.TerminalID, opOldBinding.LastIncarnation, gridv2.AgentStateSidecar{
		State: "idle",
	}); err != nil {
		t.Fatal(err)
	}

	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.PathWorkspaceOperator, v2H, gridv2.SetHostOperatorReq{
		ExpectedRev:   takeoverBusy.Rev,
		OperatorTabID: opNew,
	})
	if stCode != http.StatusOK {
		t.Fatalf("assign host op = %d: %s", stCode, string(raw))
	}
	var hostAssign gridv2.SetHostOperatorResp
	_ = json.Unmarshal(raw, &hostAssign)

	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.PathWorkspaceOperator, v2H, gridv2.SetHostOperatorReq{
		ExpectedRev:           hostAssign.Workspace.Rev,
		OperatorTabID:         opOld,
		ExpectedOperatorTabID: &opNew,
		HandoffNote:           "Host handoff to idle tab",
		DeliverHandoff:        true,
	})
	if stCode != http.StatusOK {
		t.Fatalf("idle host takeover = %d: %s", stCode, string(raw))
	}
	var hostTakeover gridv2.SetHostOperatorResp
	_ = json.Unmarshal(raw, &hostTakeover)
	if hostTakeover.Workspace.HostOperatorTabID != opOld ||
		hostTakeover.PreviousOperatorTabID != opNew ||
		hostTakeover.HandoffSummary == nil ||
		!hostTakeover.HandoffSummary.Delivered ||
		!strings.Contains(hostTakeover.HandoffSummary.Text, "Host handoff to idle tab") {
		t.Fatalf("unexpected idle host takeover resp: %+v", hostTakeover)
	}

	// Verify handoff text actually reached opOld's terminal scrollback.
	deadline := time.Now().Add(4 * time.Second)
	var sawHandoff bool
	for time.Now().Before(deadline) {
		if capRes, cerr := sv.CaptureTerminal(ctx, gridpages.CaptureTerminalReq{TabID: opOld, Lines: 30}); cerr == nil {
			if strings.Contains(capRes.Content, "Host handoff to idle tab") {
				sawHandoff = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !sawHandoff {
		t.Fatalf("expected delivered handoff summary in idle operator tab %s", opOld)
	}

	// Closing planView Tab leaves plan binding, Plan Operator, Host Operator, and worker attempts untouched!
	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.TabClosePath(planView.Tab.ID), v2H, gridv2.CloseTabReq{
		ExpectedRev: hostTakeover.Workspace.Rev,
	})
	if stCode != http.StatusOK {
		t.Fatalf("close planView = %d: %s", stCode, string(raw))
	}
	var closePlanResp gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closePlanResp)

	// Closing workerTab triggers ReconcileTabClose via TabCloseHook -> SHL-101 interrupted, DoneAt==nil!
	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.TabClosePath(workerTab), v2H, gridv2.CloseTabReq{
		ExpectedRev:       closePlanResp.Workspace.Rev,
		ConfirmActiveWork: true,
	})
	if stCode != http.StatusOK {
		t.Fatalf("close workerTab = %d: %s", stCode, string(raw))
	}
	var closeWorkerResp gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeWorkerResp)

	stAfterWorker, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !stAfterWorker.Attempts[0].Interrupted || stAfterWorker.Attempts[0].IsDone() || stAfterWorker.Attempts[0].TabID != "" {
		t.Fatalf("worker attempt not properly reconciled on tab close: %+v", stAfterWorker.Attempts[0])
	}

	// Closing opNew (Plan Operator) clears plan binding's operator_tab_id AND releases SHL-102's OperatorTabID claim!
	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.TabClosePath(opNew), v2H, gridv2.CloseTabReq{
		ExpectedRev:       closeWorkerResp.Workspace.Rev,
		ConfirmActiveWork: true,
	})
	if stCode != http.StatusOK {
		t.Fatalf("close opNew = %d: %s", stCode, string(raw))
	}
	var closeOpResp gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeOpResp)
	if len(closeOpResp.BindingCleanup.ClearedOperatorPlanKeys) != 1 || closeOpResp.BindingCleanup.ClearedOperatorPlanKeys[0] != "shllai:demo" {
		t.Fatalf("expected cleared shllai:demo on opNew close, got %+v", closeOpResp.BindingCleanup)
	}

	stAfterOp, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if stAfterOp.Attempts[1].OperatorTabID != "" || stAfterOp.Attempts[1].IsDone() {
		t.Fatalf("operator claim on SHL-102 not released on opNew close: %+v", stAfterOp.Attempts[1])
	}

	// Closing opOld (Host Operator) clears host_operator_tab_id atomically.
	stCode, raw = doV2Req(t, ts.URL, http.MethodPost, gridv2.TabClosePath(opOld), v2H, gridv2.CloseTabReq{
		ExpectedRev:       closeOpResp.Workspace.Rev,
		ConfirmActiveWork: true,
	})
	if stCode != http.StatusOK {
		t.Fatalf("close opOld = %d: %s", stCode, string(raw))
	}
	var closeHostOpResp gridv2.CloseTabResp
	_ = json.Unmarshal(raw, &closeHostOpResp)
	if !closeHostOpResp.BindingCleanup.ClearedHostOperator || closeHostOpResp.Workspace.HostOperatorTabID != "" {
		t.Fatalf("expected ClearedHostOperator=true on opOld close, got %+v", closeHostOpResp.BindingCleanup)
	}
}

func TestGridFixTabName_HeadlessChoreZeroInputToInteractiveOperators(t *testing.T) {
	srvObj, sv, st, agentDir, statePath := newOperatorHandoffTestRig(t)
	ctx := context.Background()

	ws0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Create Plan Operator, Host Operator, and a Subject terminal Tab.
	p1, err := sv.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Plan OP",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	planOp := p1.Tab.ID
	t.Cleanup(func() {
		if ws, rerr := st.ReadWorkspace(context.Background()); rerr == nil {
			_, _ = sv.CloseTab(context.Background(), planOp, gridv2.CloseTabReq{ExpectedRev: ws.Rev, ConfirmActiveWork: true})
		}
	})

	tHost, err := sv.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Host OP",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	hostOp := tHost.Tab.ID
	t.Cleanup(func() {
		if ws, rerr := st.ReadWorkspace(context.Background()); rerr == nil {
			_, _ = sv.CloseTab(context.Background(), hostOp, gridv2.CloseTabReq{ExpectedRev: ws.Rev, ConfirmActiveWork: true})
		}
	})

	tSubj, err := sv.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tHost.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Terminal",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	subj := tSubj.Tab.ID
	t.Cleanup(func() {
		if ws, rerr := st.ReadWorkspace(context.Background()); rerr == nil {
			_, _ = sv.CloseTab(context.Background(), subj, gridv2.CloseTabReq{ExpectedRev: ws.Rev, ConfirmActiveWork: true})
		}
	})

	// Mark both Operator Tabs idle so any injection attempt would succeed if attempted!
	for _, opID := range []string{planOp, hostOp} {
		b, _, _ := st.ReadTabTerminalBinding(ctx, opID)
		_ = gridpages.WriteAgentState(agentDir, b.TerminalID, b.LastIncarnation, gridv2.AgentStateSidecar{State: "idle"})
	}
	if _, err := srvObj.PlanBindingsService().Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   tSubj.Workspace.Rev,
		PlanKey:       "shllai:demo",
		OperatorTabID: planOp,
	}); err != nil {
		t.Fatal(err)
	}
	wsCur, _ := st.ReadWorkspace(ctx)
	if _, err := sv.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   wsCur.Rev,
		OperatorTabID: hostOp,
	}); err != nil {
		t.Fatal(err)
	}

	// Capture baseline scrollback of both interactive Operators.
	planOpBefore, _ := sv.CaptureTerminal(ctx, gridpages.CaptureTerminalReq{TabID: planOp, Lines: 20})
	hostOpBefore, _ := sv.CaptureTerminal(ctx, gridpages.CaptureTerminalReq{TabID: hostOp, Lines: 20})

	var headlessRuns atomic.Int32
	srvObj.SetHeadlessChoreRunner(operatorloop.NewHeadlessChoreRunner(operatorloop.HeadlessChoreRunnerOptions{
		StatePathFn:     func() (string, error) { return statePath, nil },
		ResolvePresetFn: func(context.Context, string, string, string) (string, error) { return "fast", nil },
		ExecStreamFn: func(_ context.Context, _ riff.StreamOptions) (*riff.StreamResult, error) {
			headlessRuns.Add(1)
			return &riff.StreamResult{Text: "fix-auth-race", ExitCode: 0}, nil
		},
	}))

	// 1. Explicit fix-tab-name HTTP request on subj Tab.
	ts := httptest.NewServer(srvObj.buildRouter())
	defer ts.Close()
	v2H := map[string]string{gridv2.HeaderAPIVersion: "2"}
	stCode, raw := doV2Req(t, ts.URL, http.MethodPost, "/api/windows/"+subj+"/operator-request", v2H, map[string]string{
		"template": "fix-tab-name",
	})
	if stCode != http.StatusOK {
		t.Fatalf("fix-tab-name HTTP = %d: %s", stCode, string(raw))
	}
	if headlessRuns.Load() != 1 {
		t.Fatalf("headlessRuns = %d, want 1", headlessRuns.Load())
	}
	wsAfter, _ := st.ReadWorkspace(ctx)
	if wsAfter.Tabs[subj].Title != "fix-auth-race" {
		t.Fatalf("subject tab title = %q, want fix-auth-race", wsAfter.Tabs[subj].Title)
	}

	// 2. Auto-name tracker busy->idle on Grid terminal Tab also triggers headless chore without touching Operators.
	tr, clk := newTestAutoNameTracker()
	doneCh := make(chan error, 1)
	tr.deliverGrid = func(dCtx context.Context, hostID string, tab gridv2.ReconciledTab) error {
		err := srvObj.autoNameGridDeliver()(dCtx, hostID, tab)
		doneCh <- err
		return err
	}
	subjBinding, _, _ := st.ReadTabTerminalBinding(ctx, subj)
	_ = gridpages.WriteAgentState(agentDir, subjBinding.TerminalID, subjBinding.LastIncarnation, gridv2.AgentStateSidecar{State: "active"})
	rec1, _ := sv.ReconcileWorkspace(ctx)
	tr.advanceGrid(rec1)
	*clk = clk.Add(time.Second)
	_ = gridpages.WriteAgentState(agentDir, subjBinding.TerminalID, subjBinding.LastIncarnation, gridv2.AgentStateSidecar{State: "idle"})
	rec2, _ := sv.ReconcileWorkspace(ctx)
	tr.advanceGrid(rec2)
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("autoNameGridDeliver err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("autoNameGridDeliver did not fire")
	}
	if headlessRuns.Load() != 2 {
		t.Fatalf("headlessRuns = %d, want 2", headlessRuns.Load())
	}

	// Both interactive Operator Tabs received ZERO terminal input!
	planOpAfter, _ := sv.CaptureTerminal(ctx, gridpages.CaptureTerminalReq{TabID: planOp, Lines: 20})
	hostOpAfter, _ := sv.CaptureTerminal(ctx, gridpages.CaptureTerminalReq{TabID: hostOp, Lines: 20})
	if planOpAfter.Content != planOpBefore.Content {
		t.Fatalf("Plan Operator Tab received unexpected input!\nbefore:\n%s\nafter:\n%s", planOpBefore.Content, planOpAfter.Content)
	}
	if hostOpAfter.Content != hostOpBefore.Content {
		t.Fatalf("Host Operator Tab received unexpected input!\nbefore:\n%s\nafter:\n%s", hostOpBefore.Content, hostOpAfter.Content)
	}
}

func TestWorkspaceOperator_ConcurrentTakeoverHTTP_Race(t *testing.T) {
	srvObj, _, st, _, _ := newOperatorHandoffTestRig(t)
	ctx := context.Background()

	ws0, _ := st.ReadWorkspace(ctx)
	p1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Ops",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Op 1"},
	}, gridpages.TerminalBinding{TerminalID: 701, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Op 2"},
	}, gridpages.TerminalBinding{TerminalID: 702, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: t2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Op 3"},
	}, gridpages.TerminalBinding{TerminalID: 703, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srvObj.buildRouter())
	defer ts.Close()
	v2H := map[string]string{gridv2.HeaderAPIVersion: "2"}

	const racers = 5
	targets := []string{t2.Tab.ID, t3.Tab.ID}
	var wins, conflicts atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			code, _ := doV2Req(t, ts.URL, http.MethodPost, gridv2.PathWorkspaceOperator, v2H, gridv2.SetHostOperatorReq{
				ExpectedRev:   t3.Workspace.Rev,
				OperatorTabID: targets[idx%len(targets)],
			})
			switch code {
			case http.StatusOK:
				wins.Add(1)
			case http.StatusConflict:
				conflicts.Add(1)
			default:
				t.Errorf("unexpected status %d", code)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != racers-1 {
		t.Fatalf("wins=%d conflicts=%d, want 1 and %d", wins.Load(), conflicts.Load(), racers-1)
	}
}

func TestServer_ShutdownHeadlessChoresCancelsInFlight(t *testing.T) {
	srvObj, sv, st, _, statePath := newOperatorHandoffTestRig(t)
	ctx := context.Background()

	ws0, _ := st.ReadWorkspace(ctx)
	created, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Work",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Shell"},
	}, gridpages.TerminalBinding{TerminalID: 801, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	cancelled := make(chan struct{})
	runner := operatorloop.NewHeadlessChoreRunner(operatorloop.HeadlessChoreRunnerOptions{
		StatePathFn:       func() (string, error) { return statePath, nil },
		FixTabNameTimeout: 30 * time.Second,
		ResolvePresetFn:   func(context.Context, string, string, string) (string, error) { return "fast", nil },
		ExecStreamFn: func(runCtx context.Context, _ riff.StreamOptions) (*riff.StreamResult, error) {
			close(started)
			<-runCtx.Done()
			close(cancelled)
			return nil, runCtx.Err()
		},
	})
	srvObj.SetHeadlessChoreRunner(runner)

	errCh := make(chan error, 1)
	go func() {
		errCh <- srvObj.runGridFixTabName(context.Background(), sv, created.Workspace.HostID, gridv2.ReconciledTab{
			Tab: created.Tab,
			Terminal: &gridv2.ReconciledTerminal{
				State: gridv2.TerminalLive,
			},
		})
	}()

	<-started
	done := make(chan struct{})
	go func() {
		srvObj.ShutdownHeadlessChores()
		close(done)
	}()

	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("ShutdownHeadlessChores did not cancel in-flight fix-tab-name chore")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ShutdownHeadlessChores did not return")
	}
	if err := <-errCh; err == nil {
		t.Fatal("expected cancellation error from runGridFixTabName")
	}
}

func TestReadLastNLines_BoundedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.log")
	var b strings.Builder
	// Exceed 64 KiB so readLastNLines exercises its bounded EOF seek path.
	for i := 1; i <= 2500; i++ {
		b.WriteString("line-padding-0123456789abcdefghijklmnopqrstuvwxyz-")
		b.WriteByte(byte('0' + (i % 10)))
		b.WriteByte('\n')
	}
	b.WriteString("penultimate-line\nlast-line\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got := readLastNLines(path, 2)
	if got != "penultimate-line\nlast-line" {
		t.Fatalf("readLastNLines = %q, want %q", got, "penultimate-line\\nlast-line")
	}
}

