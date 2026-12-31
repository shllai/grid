package serverruntime

import (
	"context"
	"errors"
	"log/slog"

	"grid/internal/autopilot"
	"grid/internal/cron"
	"grid/internal/operatorloop"
	"grid/internal/snapshot"
	"grid/internal/tmux"
)

// BuildHostOperatorLoop constructs the shared host-level HostLoop wired to
// the server's singleton *gridpages.Service for both headless gridd and
// transition grid serve. Triage runs execute as ephemeral one-shot headless
// chores inside gridd (zero _rk-operator tmux windows).
func (r *Runtime) BuildHostOperatorLoop(snapStore *snapshot.Store) (*operatorloop.HostLoop, bool) {
	if _, err := r.opts.ResolveSelf(); err != nil {
		slog.Warn("operator loop disabled: server binary path unresolvable", "err", err)
		return nil, false
	}
	deps := operatorloop.HostLoopDeps{
		ListPlans:      r.ListBoundPlanTargets,
		PlanBatchProbe: r.BatchProbeBoundPlans,
		PlanTick:       r.RunPlanTick,
		AutopilotStep:  r.RunUnboundWorkspaceAutopilotStep,
		SweepCronLoop:  cron.SweepOperatorLoopEntries,
		ListServers:    r.ListGridWorkspaces,
		ListWindows:    r.ListGridTerminalWindows,
	}
	if snapStore != nil {
		deps.HasRestorableSnapshot = snapStore.HasRestorableSnapshot
	}
	return operatorloop.NewHostLoop(deps), true
}

// ListGridTerminalWindows projects live Grid terminal Tabs onto tmux.WindowInfo
// snapshots for HostLoop's agent-wake edge evaluator without running tmux.
func (r *Runtime) ListGridTerminalWindows(ctx context.Context, _ string) ([]tmux.WindowInfo, error) {
	_, svc := r.currentServer()
	if svc == nil {
		return nil, nil
	}
	panes, err := svc.SnapshotTerminalPanes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]tmux.WindowInfo, 0, len(panes))
	for tabID, wp := range panes {
		if wp.Dead {
			continue
		}
		state := tmux.AgentStateUnknown
		if parsed, ok := parseAgentStateString(wp.AgentState); ok {
			state = parsed
		}
		out = append(out, tmux.WindowInfo{
			WindowID: tabID,
			Panes: []tmux.PaneInfo{{
				PaneID:          tabID,
				Cwd:             wp.Cwd,
				Command:         wp.Command,
				PanePID:         wp.PID,
				AgentState:      state,
				AgentStateEpoch: wp.StateAt,
			}},
		})
	}
	return out, nil
}

func parseAgentStateString(raw string) (tmux.AgentState, bool) {
	switch raw {
	case "active":
		return tmux.AgentStateActive, true
	case "waiting":
		return tmux.AgentStateWaiting, true
	case "idle":
		return tmux.AgentStateIdle, true
	default:
		return tmux.AgentStateUnknown, false
	}
}

// ListGridWorkspaces returns the singleton host Workspace ID (host_<12>) from
// the server's *gridpages.Service.
func (r *Runtime) ListGridWorkspaces(ctx context.Context) ([]string, error) {
	_, svc := r.currentServer()
	if svc == nil {
		return nil, errors.New("serverruntime: gridpages.Service unavailable")
	}
	hostID, err := svc.HostID(ctx)
	if err != nil {
		return nil, err
	}
	return []string{hostID}, nil
}

// RunUnboundWorkspaceAutopilotStep executes one deterministic Autopilot pass
// for the host Workspace using the server's singleton *gridpages.Service.
func (r *Runtime) RunUnboundWorkspaceAutopilotStep(ctx context.Context, server string) (*operatorloop.PassRecord, error) {
	srv, svc := r.currentServer()
	if svc == nil {
		return nil, errors.New("serverruntime: gridpages.Service unavailable")
	}
	statePath, err := r.opts.StatePathFn()
	if err != nil {
		return nil, err
	}
	var origin string
	if srv != nil {
		origin = srv.CanonicalOrigin()
	}

	apEnv := NewGridAutopilotEnv(GridAutopilotEnvOptions{
		Service:   svc,
		Workspace: server,
		StatePath: statePath,
		Origin:    origin,
		Notify: func(nCtx context.Context, title, body string) {
			r.notify(nCtx, title, body, "")
		},
		ReportPlanDone: func(_ context.Context, ev autopilot.PlanDone) error {
			dir, cerr := r.opts.CronDirFn()
			if cerr != nil {
				return cerr
			}
			return cron.AppendEvent(dir, server, cron.Event{
				ID:    ev.ID,
				Kind:  cron.EventPlanDone,
				Group: ev.Group,
				Items: ev.Items,
				PRs:   ev.PRs,
			})
		},
	})

	step, err := autopilot.Step(ctx, apEnv)
	pass := &operatorloop.PassRecord{Escalations: []string{}}
	if step != nil {
		pass.Busy = step.Busy
		pass.Actions = len(step.Actions)
		for _, esc := range step.Escalations {
			pass.Escalations = append(pass.Escalations, esc.Item)
		}
	}
	return pass, err
}
