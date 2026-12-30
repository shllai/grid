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
// the server's singleton *gridstore.Service for both headless gridd and
// transition grid serve.
func (r *Runtime) BuildHostOperatorLoop(snapStore *snapshot.Store) (*operatorloop.HostLoop, bool) {
	if _, err := r.opts.ResolveSelf(); err != nil {
		slog.Warn("operator loop disabled: server binary path unresolvable", "err", err)
		return nil, false
	}
	deps := operatorloop.HostLoopDeps{
		PlanBatchProbe: r.BatchProbeBoundPlans,
		PlanTick:       r.RunBoundWorkspacePlanTick,
		AutopilotStep:  r.RunUnboundWorkspaceAutopilotStep,
		SweepCronLoop:  cron.SweepOperatorLoopEntries,
		ListServers:    r.ListGridWorkspaces,
		PlanProject:    r.GetGridWorkspacePlanProject,
	}
	if snapStore != nil {
		deps.HasRestorableSnapshot = snapStore.HasRestorableSnapshot
	}
	return operatorloop.NewHostLoop(deps), true
}

// ListGridWorkspaces returns non-protected Grid workspace slugs from the
// server's singleton *gridstore.Service.
func (r *Runtime) ListGridWorkspaces(_ context.Context) ([]string, error) {
	_, svc := r.currentServer()
	if svc == nil {
		return nil, errors.New("serverruntime: gridstore.Service unavailable")
	}
	return svc.Store().ListUserWorkspaceSlugs()
}

// GetGridWorkspacePlanProject reads a Grid workspace's bound Linear project
// from the server's singleton *gridstore.Service.
func (r *Runtime) GetGridWorkspacePlanProject(_ context.Context, workspace string) (string, error) {
	_, svc := r.currentServer()
	if svc == nil {
		return "", errors.New("serverruntime: gridstore.Service unavailable")
	}
	return svc.Store().GetPlanProject(workspace)
}

// RunUnboundWorkspaceAutopilotStep executes one deterministic Autopilot pass
// for an unbound Grid workspace using the server's singleton *gridstore.Service.
func (r *Runtime) RunUnboundWorkspaceAutopilotStep(ctx context.Context, server string) (*operatorloop.PassRecord, error) {
	srv, svc := r.currentServer()
	if svc == nil {
		return nil, errors.New("serverruntime: gridstore.Service unavailable")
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
