package serverruntime

import (
	"context"
	"errors"
	"log/slog"

	"grid/internal/autopilot"
	"grid/internal/cron"
	"grid/internal/operatorloop"
	"grid/internal/snapshot"
)

// BuildHostOperatorLoop constructs the shared host-level HostLoop wired to
// the server's singleton *gridpages.Service for both headless gridd and
// transition grid serve.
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
	}
	if snapStore != nil {
		deps.HasRestorableSnapshot = snapStore.HasRestorableSnapshot
	}
	return operatorloop.NewHostLoop(deps), true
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
