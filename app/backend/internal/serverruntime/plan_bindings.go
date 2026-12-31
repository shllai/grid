package serverruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"grid/internal/gridv2"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/planbindings"
	"grid/internal/tmux"
)

const planBindingStampCASRetries = 5

// AttachPlanBindings wires the schema v3 multi-plan bindings service into
// Runtime so HostLoop plan enumeration and PlanTick use plan_bindings and
// plan-scoped plan_issue_links instead of the legacy singleton workspace plan
// reference.
func (r *Runtime) AttachPlanBindings(pb *planbindings.Service) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.planBindings = pb
	r.mu.Unlock()
}

func (r *Runtime) currentPlanBindings() *planbindings.Service {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	pb := r.planBindings
	r.mu.Unlock()
	if pb != nil {
		return pb
	}
	return r.opts.PlanBindings
}

// ListPlanTargetsFromBindings enumerates every qualified plan bound on the
// host Workspace from plan_bindings — with or without an assigned Operator Tab —
// returning one operatorloop.PlanTarget per bound plan so HostLoop ticks them
// independently.
func ListPlanTargetsFromBindings(ctx context.Context, pb *planbindings.Service) ([]operatorloop.PlanTarget, error) {
	if pb == nil {
		return nil, errors.New("serverruntime: planbindings.Service unavailable")
	}
	resp, err := pb.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]operatorloop.PlanTarget, 0, len(resp.Bindings))
	for _, b := range resp.Bindings {
		pk, perr := planbindings.ParsePlanKey(b.PlanKey)
		if perr != nil {
			return nil, fmt.Errorf("serverruntime: invalid bound plan_key %q: %w", b.PlanKey, perr)
		}
		out = append(out, operatorloop.PlanTarget{
			Workspace: resp.HostID,
			PlanKey:   pk,
		})
	}
	return out, nil
}

// ResolvePlanOperatorRoot returns the per-plan operator_root configured on
// plan_bindings for planKey (empty string when unbound or unset).
func ResolvePlanOperatorRoot(ctx context.Context, pb *planbindings.Service, planKey operator.PlanKey) (string, error) {
	if pb == nil || !planKey.Valid() {
		return "", nil
	}
	b, ok, err := pb.GetBinding(ctx, planKey.String())
	if err != nil || !ok {
		return "", err
	}
	return strings.TrimSpace(b.OperatorRoot), nil
}

// ListPlanIssueWindowsFromBindings reads plan-scoped plan_issue_links for
// planKey and adapts them to planmachine's PlanTabs representation without
// leaking links from any other plan on the same host.
func ListPlanIssueWindowsFromBindings(ctx context.Context, pb *planbindings.Service, hostID string, planKey operator.PlanKey) ([]tmux.PlanIssueWindow, error) {
	if pb == nil {
		return nil, errors.New("serverruntime: planbindings.Service unavailable")
	}
	if !planKey.Valid() {
		return nil, fmt.Errorf("serverruntime: invalid plan key %q:%q", planKey.Org, planKey.Project)
	}
	links, err := pb.ListIssueLinks(ctx, planKey.String())
	if err != nil {
		return nil, err
	}
	out := make([]tmux.PlanIssueWindow, 0, len(links))
	for _, l := range links {
		out = append(out, tmux.PlanIssueWindow{
			WindowID: l.TabID,
			Session:  hostID,
			Name:     l.TabID,
			IssueKey: l.IssueKey,
		})
	}
	return out, nil
}

// StampPlanIssueTabWithCAS records a plan-scoped plan_issue_links row on pb
// with bounded CAS retry.
func StampPlanIssueTabWithCAS(ctx context.Context, pb *planbindings.Service, planKey operator.PlanKey, tabID, issueKey, role string) error {
	if pb == nil {
		return errors.New("serverruntime: planbindings.Service unavailable")
	}
	if !planKey.Valid() {
		return fmt.Errorf("serverruntime: invalid plan key %q:%q", planKey.Org, planKey.Project)
	}
	link := gridv2.PlanIssueLink{
		PlanKey:  planKey.String(),
		IssueKey: strings.TrimSpace(issueKey),
		TabID:    strings.TrimSpace(tabID),
		Role:     strings.TrimSpace(role),
	}
	for range planBindingStampCASRetries {
		cur, err := pb.List(ctx)
		if err != nil {
			return err
		}
		_, _, _, err = pb.LinkIssueTab(ctx, cur.Rev, "", link)
		if err == nil {
			return nil
		}
		if !errors.Is(err, planbindings.ErrRevConflict) {
			return err
		}
	}
	return fmt.Errorf("serverruntime: plan issue link CAS conflict for %s/%s/%s", planKey.String(), issueKey, tabID)
}
