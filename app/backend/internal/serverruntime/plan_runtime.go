package serverruntime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/planmachine"
)

// ResolvePlanKeyFromContext constructs a canonical qualified operator.PlanKey
// from current plan context: explicit Linear account key, project URL, raw
// project ref, and project slugId.
func ResolvePlanKeyFromContext(accountKey, projectURL, rawRef, slugID string) (operator.PlanKey, error) {
	urlRef := linear.ParseProjectRef(projectURL)
	parsedRaw := linear.ParseProjectRef(rawRef)
	project := cmp.Or(strings.TrimSpace(slugID), urlRef.SlugID, parsedRaw.SlugID)

	acct := strings.ToLower(strings.TrimSpace(accountKey))
	var org string
	switch {
	case acct != "" && acct != linear.LegacyOAuthAccountSlug && acct != linear.LegacyKeyAccountSlug:
		org = acct
	case urlRef.OrgSlug != "":
		org = urlRef.OrgSlug
	case parsedRaw.OrgSlug != "":
		org = parsedRaw.OrgSlug
	default:
		org = acct
	}
	return operator.NewPlanKey(org, project)
}

// ListBoundPlanTargets enumerates currently bound plans. When schema v3
// plan_bindings is attached via AttachPlanBindings / Options.PlanBindings, all
// bound plans on the host Workspace (with or without Operator Tabs) are
// enumerated directly, replacing the legacy singleton workspace plan reference.
func (r *Runtime) ListBoundPlanTargets(ctx context.Context, liveWorkspaces []string) ([]operatorloop.PlanTarget, error) {
	if pb := r.currentPlanBindings(); pb != nil {
		return ListPlanTargetsFromBindings(ctx, pb)
	}
	_, svc := r.currentServer()
	if svc == nil {
		return nil, errors.New("serverruntime: gridstore.Service unavailable")
	}
	out := make([]operatorloop.PlanTarget, 0, len(liveWorkspaces))
	for _, ws := range liveWorkspaces {
		rawRef, err := svc.Store().GetPlanProject(ws)
		if err != nil {
			continue
		}
		rawRef = strings.TrimSpace(rawRef)
		if rawRef == "" {
			continue
		}
		pk, err := r.resolvePlanKey(ctx, "", rawRef)
		if err != nil {
			slog.Warn("plan machine: skipping unresolvable bound plan", "server", ws, "project", rawRef, "err", err)
			continue
		}
		out = append(out, operatorloop.PlanTarget{Workspace: ws, PlanKey: pk})
	}
	return out, nil
}

// BatchProbeBoundPlans runs one batched aliased revision probe per Linear
// organization across all due bound plans before HostLoop dispatches individual
// PlanTick passes, returning the set of PlanKeys that should tick this pass.
func (r *Runtime) BatchProbeBoundPlans(ctx context.Context, plans []operator.PlanKey, forced map[operator.PlanKey]bool) map[operator.PlanKey]bool {
	shouldTick := make(map[operator.PlanKey]bool, len(plans))

	srv, _ := r.currentServer()
	if srv != nil {
		if router, err := srv.PlanRouter(); err == nil && router != nil {
			if store, serr := r.opts.AccountStoreFn(); serr == nil {
				if accs, lerr := store.ListAccounts(); lerr == nil && len(accs) == 0 {
					return shouldTick
				}
			}
			byAcct := map[string][]operator.PlanKey{}
			forceByAcct := map[string]map[string]bool{}
			for _, pk := range plans {
				if !pk.Valid() {
					continue
				}
				acct, _, rerr := router.ResolveProjectAccount(ctx, pk.Org, pk.Project)
				if rerr != nil {
					// Retry without explicit org when legacy single-key account
					// maps a real org slug from URL to legacy-key/legacy-oauth.
					acct, _, rerr = router.ResolveProjectAccount(ctx, "", pk.Project)
				}
				if rerr != nil {
					slog.Warn("plan machine batch probe account resolve failed", "plan", pk.String(), "err", rerr)
					if forced[pk] {
						shouldTick[pk] = true
					}
					continue
				}
				byAcct[acct] = append(byAcct[acct], pk)
				if forced[pk] {
					if forceByAcct[acct] == nil {
						forceByAcct[acct] = map[string]bool{}
					}
					forceByAcct[acct][pk.Project] = true
				}
			}

			for acct, acctPlans := range byAcct {
				hc, cerr := router.CacheFor(acct)
				if cerr != nil {
					for _, pk := range acctPlans {
						shouldTick[pk] = true
					}
					continue
				}
				slugs := make([]string, 0, len(acctPlans))
				for _, pk := range acctPlans {
					slugs = append(slugs, pk.Project)
				}
				outcomes := hc.ProbeBatch(ctx, slugs, linear.ProbeBatchOptions{
					ForceRefs: forceByAcct[acct],
				})
				for _, pk := range acctPlans {
					out := outcomes[pk.Project]
					if out.Err != nil {
						slog.Warn("plan machine batch probe failed", "account", acct, "plan", pk.String(), "err", out.Err)
					}
					if out.Err == nil && out.Graph != nil {
						router.IndexGraph(acct, out.Graph)
					}
					if forced[pk] || out.Changed || out.Tier == linear.PollTierActive {
						shouldTick[pk] = true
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
			if accs, lerr := store.ListAccounts(); lerr != nil || len(accs) == 0 {
				return shouldTick
			}
			slugs := make([]string, 0, len(plans))
			forcedSlugs := make(map[string]bool, len(forced))
			for _, pk := range plans {
				if !pk.Valid() {
					continue
				}
				slugs = append(slugs, pk.Project)
				if forced[pk] {
					forcedSlugs[pk.Project] = true
				}
			}
			outcomes := hc.ProbeBatch(ctx, slugs, linear.ProbeBatchOptions{
				ForceRefs: forcedSlugs,
			})
			for _, pk := range plans {
				if !pk.Valid() {
					continue
				}
				out := outcomes[pk.Project]
				if out.Err != nil {
					slog.Warn("plan machine batch probe failed", "plan", pk.String(), "err", out.Err)
				}
				if forced[pk] || out.Changed || out.Tier == linear.PollTierActive {
					shouldTick[pk] = true
				}
			}
			return shouldTick
		}
	}

	for _, pk := range plans {
		if pk.Valid() {
			shouldTick[pk] = true
		}
	}
	return shouldTick
}

func (r *Runtime) lockPlanTick(ctx context.Context, plan operator.PlanKey) (unlock func(), err error) {
	srv, _ := r.currentServer()
	if locker, ok := srv.(interface {
		LockPlanTick(context.Context, operator.PlanKey) (func(), error)
	}); ok {
		return locker.LockPlanTick(ctx, plan)
	}
	v, _ := r.planTickGates.LoadOrStore(plan, make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for the running plan tick: %w", ctx.Err())
	}
}

// KickPlanTick executes a background Plan Machine tick for a qualified plan
// after a human clear or policy write.
func (r *Runtime) KickPlanTick(ctx context.Context, server string, plan operator.PlanKey) {
	_, _ = r.RunPlanTick(ctx, operatorloop.PlanTarget{Workspace: server, PlanKey: plan}, "")
}

// RunPlanTick executes one per-plan serialized Plan Machine tick using the
// server's singleton *gridstore.Service and shared MultiHostCache.
func (r *Runtime) RunPlanTick(ctx context.Context, target operatorloop.PlanTarget, _ string) (bool, error) {
	srv, svc := r.currentServer()
	if svc == nil {
		return false, errors.New("serverruntime: gridstore.Service unavailable")
	}
	server := strings.TrimSpace(target.Workspace)
	plan := target.PlanKey
	if server == "" || !plan.Valid() {
		return false, fmt.Errorf("serverruntime: invalid plan tick target (workspace=%q, plan=%q)", server, plan.String())
	}

	unlock, err := r.lockPlanTick(ctx, plan)
	if err != nil {
		slog.Warn("plan machine tick skipped", "server", server, "plan", plan.String(), "err", err)
		return false, err
	}
	defer unlock()

	linearClient, err := r.resolvePlanLinearClient(ctx, plan.Org, plan.Project)
	if err != nil {
		slog.Warn("plan machine tick skipped", "server", server, "plan", plan.String(), "err", err)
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
		Service:      svc,
		PlanBindings: r.currentPlanBindings(),
		Workspace:    server,
		PlanKey:      plan,
		StatePath:    statePath,
		Origin:       origin,
		Linear:       linearClient,
		MergeMode:    r.opts.MergeModeSetting(),
		Notify:       r.notify,
		Dedupe:       r.planNotifyDedupe,
		Wake: func(_ context.Context, reason string) {
			r.wakePlanLoop(plan, reason)
		},
	})
	if err != nil {
		slog.Warn("plan machine tick skipped", "server", server, "plan", plan.String(), "err", err)
		return false, err
	}

	res, err := planmachine.Tick(ctx, env, plan.Project, planmachine.TickOptions{})
	if err != nil {
		slog.Warn("plan machine tick failed", "server", server, "plan", plan.String(), "err", err)
		return false, err
	}
	for _, warning := range res.Warnings {
		slog.Warn("plan machine tick warning", "server", server, "plan", plan.String(), "warning", warning)
	}
	if res.Skipped {
		slog.Info("plan machine tick skipped (owned by another host)", "server", server, "plan", plan.String(), "owner_host", res.OwnerHost, "reason", res.SkipReason)
		return false, nil
	}
	if res.Changed && srv != nil {
		srv.PlanChanged(plan.String())
		slog.Info("plan machine tick applied actions", "server", server, "plan", plan.String(), "actions", len(res.Actions), "hitl_quiescent", res.HITLQuiescent)
	}
	return res.Changed, nil
}

func (r *Runtime) resolvePlanKey(ctx context.Context, explicitOrg, rawRef string) (operator.PlanKey, error) {
	if explicitOrg == "" {
		if pk, err := operator.ParsePlanKey(rawRef); err == nil {
			return pk, nil
		}
	}
	if pk, err := ResolvePlanKeyFromContext(explicitOrg, "", rawRef, ""); err == nil {
		return pk, nil
	}
	router, err := r.planRouter()
	if err != nil {
		return operator.PlanKey{}, err
	}
	acct, parsed, rerr := router.ResolveProjectAccount(ctx, explicitOrg, rawRef)
	if rerr != nil {
		return operator.PlanKey{}, rerr
	}
	if acct == linear.LegacyOAuthAccountSlug || acct == linear.LegacyKeyAccountSlug {
		if _, _, client, cerr := router.ResolveProjectClient(ctx, acct, parsed.SlugID); cerr == nil && client != nil {
			if proj, perr := client.GetProject(ctx, parsed.SlugID); perr == nil {
				if pk, kerr := ResolvePlanKeyFromContext(acct, proj.URL, rawRef, proj.SlugID); kerr == nil {
					return pk, nil
				}
			}
		}
	}
	return ResolvePlanKeyFromContext(acct, "", rawRef, parsed.SlugID)
}

func (r *Runtime) planRouter() (*linear.MultiHostCache, error) {
	srv, _ := r.currentServer()
	if srv != nil {
		if router, err := srv.PlanRouter(); err == nil && router != nil {
			return router, nil
		}
		if hc := srv.PlanCache(); hc != nil {
			store, err := r.opts.AccountStoreFn()
			if err != nil {
				return nil, err
			}
			return linear.NewMultiHostCache(store, linear.WithRouterClientOptions(linear.WithRateLimitGovernor(hc.Governor()))), nil
		}
	}
	store, err := r.opts.AccountStoreFn()
	if err != nil {
		return nil, err
	}
	return linear.NewMultiHostCache(store), nil
}

func (r *Runtime) resolvePlanLinearClient(ctx context.Context, explicitOrg, projectRef string) (planmachine.LinearClient, error) {
	router, err := r.planRouter()
	if err != nil {
		return nil, err
	}
	_, _, client, rerr := router.ResolveProjectClient(ctx, explicitOrg, projectRef)
	if rerr != nil && explicitOrg != "" {
		// Fall back when the resolved PlanKey carries a real org slug from a
		// project URL while the host uses a legacy single-key Linear account.
		if _, _, fallback, ferr := router.ResolveProjectClient(ctx, "", projectRef); ferr == nil {
			return fallback, nil
		}
	}
	return client, rerr
}

func (r *Runtime) wakePlanLoop(plan operator.PlanKey, reason string) {
	if !plan.Valid() {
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
	_ = operator.WriteHostWake(wakePath, operator.PlanWakeScope(plan), norm, time.Now().UTC())
}
