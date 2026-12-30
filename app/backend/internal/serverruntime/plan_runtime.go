package serverruntime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
)

// BatchProbeBoundPlans runs one batched aliased revision probe per account
// across all due bound projects before HostLoop dispatches individual PlanTick
// passes, returning the set of project refs that should tick this pass.
func (r *Runtime) BatchProbeBoundPlans(ctx context.Context, projectRefs []string, forcedRefs map[string]bool) map[string]bool {
	shouldTick := make(map[string]bool, len(projectRefs))
	normalizedForced := make(map[string]bool, len(forcedRefs))
	for ref, v := range forcedRefs {
		if v {
			normalizedForced[linear.ExtractProjectSlug(ref)] = true
		}
	}

	srv, _ := r.currentServer()
	if srv != nil {
		if router, err := srv.PlanRouter(); err == nil && router != nil {
			if store, serr := r.opts.AccountStoreFn(); serr == nil {
				if accs, _, lerr := store.ListAccounts(); lerr == nil && len(accs) == 0 {
					return shouldTick
				}
			}
			byAcct := map[string][]string{}
			rawBySlug := map[string][]string{}
			forceByAcct := map[string]map[string]bool{}
			for _, rawRef := range projectRefs {
				acct, parsed, rerr := router.ResolveProjectAccount(ctx, "", rawRef)
				if rerr != nil {
					slog.Warn("plan machine batch probe account resolve failed", "project", rawRef, "err", rerr)
					if forcedRefs[rawRef] || normalizedForced[linear.ExtractProjectSlug(rawRef)] {
						shouldTick[rawRef] = true
					}
					continue
				}
				slug := parsed.SlugID
				byAcct[acct] = append(byAcct[acct], slug)
				rawBySlug[acct+":"+slug] = append(rawBySlug[acct+":"+slug], rawRef)
				if forcedRefs[rawRef] || normalizedForced[slug] {
					if forceByAcct[acct] == nil {
						forceByAcct[acct] = map[string]bool{}
					}
					forceByAcct[acct][slug] = true
				}
			}

			for acct, acctRefs := range byAcct {
				hc, cerr := router.CacheFor(acct)
				if cerr != nil {
					for _, slug := range acctRefs {
						for _, rawRef := range rawBySlug[acct+":"+slug] {
							shouldTick[rawRef] = true
						}
					}
					continue
				}
				outcomes := hc.ProbeBatch(ctx, acctRefs, linear.ProbeBatchOptions{
					ForceRefs: forceByAcct[acct],
				})
				for _, slug := range acctRefs {
					out := outcomes[slug]
					if out.Err != nil {
						slog.Warn("plan machine batch probe failed", "account", acct, "project", slug, "err", out.Err)
					}
					if out.Err == nil && out.Graph != nil {
						router.IndexGraph(acct, out.Graph)
					}
					for _, rawRef := range rawBySlug[acct+":"+slug] {
						if forcedRefs[rawRef] || normalizedForced[slug] || out.Changed || out.Tier == linear.PollTierActive {
							shouldTick[rawRef] = true
						}
					}
				}
			}
			return shouldTick
		}

		if hc := srv.PlanCache(); hc != nil {
			store, serr := r.opts.AccountStoreFn()
			if serr != nil {
				return shouldTick
			}
			if accs, _, lerr := store.ListAccounts(); lerr != nil || len(accs) == 0 {
				return shouldTick
			}
			outcomes := hc.ProbeBatch(ctx, projectRefs, linear.ProbeBatchOptions{
				ForceRefs: normalizedForced,
			})
			for _, ref := range projectRefs {
				key := linear.ExtractProjectSlug(ref)
				out := outcomes[key]
				if out.Err != nil {
					slog.Warn("plan machine batch probe failed", "project", ref, "err", out.Err)
				}
				if forcedRefs[ref] || normalizedForced[key] || out.Changed || out.Tier == linear.PollTierActive {
					shouldTick[ref] = true
				}
			}
			return shouldTick
		}
	}

	for _, ref := range projectRefs {
		shouldTick[ref] = true
	}
	return shouldTick
}

func (r *Runtime) lockPlanTick(ctx context.Context, server string) (unlock func(), err error) {
	srv, _ := r.currentServer()
	if locker, ok := srv.(interface {
		LockPlanTick(context.Context, string) (func(), error)
	}); ok {
		return locker.LockPlanTick(ctx, server)
	}
	v, _ := r.planTickGates.LoadOrStore(server, make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for the running plan tick: %w", ctx.Err())
	}
}

// KickBoundWorkspacePlanTick executes a background Plan Machine tick for a
// bound workspace after a human clear or policy write.
func (r *Runtime) KickBoundWorkspacePlanTick(ctx context.Context, server string) {
	_, _ = r.RunBoundWorkspacePlanTick(ctx, server, "")
}

// RunBoundWorkspacePlanTick executes one serialized Plan Machine tick for a
// bound Grid workspace using the server's singleton *gridstore.Service and
// shared MultiHostCache.
func (r *Runtime) RunBoundWorkspacePlanTick(ctx context.Context, server, _ string) (bool, error) {
	srv, svc := r.currentServer()
	if svc == nil {
		return false, errors.New("serverruntime: gridstore.Service unavailable")
	}
	slug, err := svc.Store().GetPlanProject(server)
	if err != nil || strings.TrimSpace(slug) == "" {
		return false, nil
	}

	unlock, err := r.lockPlanTick(ctx, server)
	if err != nil {
		slog.Warn("plan machine tick skipped", "server", server, "project", slug, "err", err)
		return false, err
	}
	defer unlock()

	linearClient, err := r.resolvePlanLinearClient(ctx, "", slug)
	if err != nil {
		slog.Warn("plan machine tick skipped", "server", server, "project", slug, "err", err)
		return false, err
	}
	statePath, err := r.opts.StatePathFn()
	if err != nil {
		return false, fmt.Errorf("resolve operator state path: %w", err)
	}
	var origin string
	if srv != nil {
		origin = srv.CanonicalOrigin()
	}
	env, err := BuildGridPlanMachineEnv(ctx, GridPlanEnvOptions{
		Service:   svc,
		Workspace: server,
		StatePath: statePath,
		Origin:    origin,
		Linear:    linearClient,
		MergeMode: r.opts.MergeModeSetting(),
		Notify:    r.notify,
		Dedupe:    r.planNotifyDedupe,
		Wake: func(_ context.Context, reason string) {
			r.wakeWorkspacePlanLoop(server, reason)
		},
	})
	if err != nil {
		slog.Warn("plan machine tick skipped", "server", server, "project", slug, "err", err)
		return false, err
	}

	res, err := planmachine.Tick(ctx, env, linear.ExtractProjectSlug(slug), planmachine.TickOptions{})
	if err != nil {
		slog.Warn("plan machine tick failed", "server", server, "project", slug, "err", err)
		return false, err
	}
	for _, warning := range res.Warnings {
		slog.Warn("plan machine tick warning", "server", server, "project", slug, "warning", warning)
	}
	if res.Skipped {
		slog.Info("plan machine tick skipped (owned by another host)", "server", server, "project", slug, "owner_host", res.OwnerHost, "reason", res.SkipReason)
		return false, nil
	}
	if res.Changed && srv != nil {
		srv.PlanChanged(slug)
		slog.Info("plan machine tick applied actions", "server", server, "project", slug, "actions", len(res.Actions), "hitl_quiescent", res.HITLQuiescent)
	}
	return res.Changed, nil
}

func (r *Runtime) resolvePlanLinearClient(ctx context.Context, explicitOrg, projectRef string) (planmachine.LinearClient, error) {
	srv, _ := r.currentServer()
	if srv != nil {
		if router, err := srv.PlanRouter(); err == nil && router != nil {
			_, _, client, rerr := router.ResolveProjectClient(ctx, explicitOrg, projectRef)
			return client, rerr
		}
		if hc := srv.PlanCache(); hc != nil {
			store, err := r.opts.AccountStoreFn()
			if err != nil {
				return nil, err
			}
			router := linear.NewMultiHostCache(store, linear.WithRouterClientOptions(linear.WithRateLimitGovernor(hc.Governor())))
			_, _, client, rerr := router.ResolveProjectClient(ctx, explicitOrg, projectRef)
			return client, rerr
		}
	}
	store, err := r.opts.AccountStoreFn()
	if err != nil {
		return nil, err
	}
	router := linear.NewMultiHostCache(store)
	_, _, client, rerr := router.ResolveProjectClient(ctx, explicitOrg, projectRef)
	return client, rerr
}

func (r *Runtime) wakeWorkspacePlanLoop(server, reason string) {
	if strings.TrimSpace(server) == "" {
		return
	}
	norm, err := operator.NormalizeWakeReason(reason)
	if err != nil {
		norm = "plan"
	}
	wakePath, err := r.opts.HostWakePathFn()
	if err != nil {
		return
	}
	_ = operator.WriteHostWake(wakePath, server, norm, time.Now().UTC())
}
