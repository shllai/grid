package api

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
)

const (
	handoffDeliveryTimeout = 3 * time.Second
	handoffMaxAttempts     = 8
	handoffMaxNoteRunes    = 500
)

type operatorHandoffOpts struct {
	Role                  gridv2.OperatorRole
	PlanKey               string
	PreviousOperatorTabID string
	OperatorTabID         string
	Note                  string
	Deliver               bool
	Workspace             *gridv2.WorkspaceDoc
	Reconciled            *gridv2.ReconciledWorkspace
	DeliverFn             func(ctx context.Context, sv *gridpages.Service, rec *gridv2.ReconciledWorkspace, tabID, text string) bool
}

func (s *Server) operatorStatePathForHandoff() string {
	if s != nil && s.operatorStatePathFn != nil {
		if p, err := s.operatorStatePathFn(context.Background(), ""); err == nil && p != "" {
			return p
		}
	}
	p, err := operator.HostStatePath()
	if err != nil {
		return ""
	}
	return p
}

func buildAndDeliverOperatorHandoff(
	ctx context.Context,
	sv *gridpages.Service,
	statePath string,
	opts operatorHandoffOpts,
) *gridv2.OperatorHandoffSummary {
	if opts.OperatorTabID == "" {
		return nil
	}
	if opts.PreviousOperatorTabID == "" && !opts.Deliver && strings.TrimSpace(opts.Note) == "" {
		return nil
	}

	rec := opts.Reconciled
	doc := opts.Workspace
	if rec == nil && sv != nil {
		probeCtx, cancel := context.WithTimeout(ctx, handoffDeliveryTimeout)
		if r, err := sv.ReconcileWorkspace(probeCtx); err == nil {
			rec = &r
		}
		cancel()
	}
	if doc == nil && rec != nil {
		doc = rec.Workspace
	}

	summary := &gridv2.OperatorHandoffSummary{
		Role:      opts.Role,
		PlanKey:   opts.PlanKey,
		FromTabID: opts.PreviousOperatorTabID,
		ToTabID:   opts.OperatorTabID,
		Note:      clipRunes(strings.TrimSpace(opts.Note), handoffMaxNoteRunes),
	}

	if doc != nil {
		if fromTab, ok := doc.Tabs[opts.PreviousOperatorTabID]; ok {
			var term *gridv2.ReconciledTerminal
			if rec != nil {
				if rt, rok := rec.Tabs[opts.PreviousOperatorTabID]; rok {
					term = rt.Terminal
				}
			}
			summary.FromTabTitle = gridv2.ResolveTabDisplayTitle(fromTab, term)
		}
		if toTab, ok := doc.Tabs[opts.OperatorTabID]; ok {
			var term *gridv2.ReconciledTerminal
			if rec != nil {
				if rt, rok := rec.Tabs[opts.OperatorTabID]; rok {
					term = rt.Terminal
				}
			}
			summary.ToTabTitle = gridv2.ResolveTabDisplayTitle(toTab, term)
		}
		if opts.Role == gridv2.OperatorRoleHost && len(doc.PlanBindings) > 0 {
			summary.BoundPlans = make([]string, 0, len(doc.PlanBindings))
			for _, b := range doc.PlanBindings {
				summary.BoundPlans = append(summary.BoundPlans, b.PlanKey)
			}
			sort.Strings(summary.BoundPlans)
		}
	}

	if statePath == "" {
		if p, err := operator.HostStatePath(); err == nil {
			statePath = p
		}
	}
	needsYouSet := make(map[string]struct{})
	if statePath != "" {
		if st, err := operator.Load(statePath); err == nil && st != nil {
			for _, a := range st.Attempts {
				if a.IsDone() {
					continue
				}
				if opts.Role == gridv2.OperatorRolePlan && opts.PlanKey != "" {
					if a.PlanKey.String() != opts.PlanKey {
						continue
					}
				}
				if a.OperatorTabID != "" {
					summary.OpenClaims++
				}
				status := "active"
				needsYou := false
				if len(a.Escalated) > 0 {
					status = "escalated"
					needsYou = true
				} else if a.Paused {
					status = "paused"
					needsYou = true
				} else if _, ok := operator.PendingFailure(a.Notes); ok {
					status = "failed"
					needsYou = true
				} else if _, ok := operator.PendingInstruction(a.Notes); ok {
					needsYou = true
				}
				key := a.IssueKey
				if key == "" {
					key = a.ID
				}
				if needsYou && key != "" {
					needsYouSet[key] = struct{}{}
				}
				if len(summary.ActiveAttempts) < handoffMaxAttempts {
					tabRef := a.TabID
					if tabRef == "" {
						tabRef = a.Pane
					}
					prNum := 0
					if a.PR != nil {
						prNum = a.PR.Number
					}
					summary.ActiveAttempts = append(summary.ActiveAttempts, gridv2.OperatorHandoffAttempt{
						IssueKey: a.IssueKey,
						PlanKey:  a.PlanKey.String(),
						TabID:    tabRef,
						Stage:    a.Stage,
						PRNumber: prNum,
						Status:   status,
					})
				}
			}
		}
	}

	if opts.Role == gridv2.OperatorRoleHost && rec != nil {
		for tabID, rt := range rec.Tabs {
			if tabID == opts.OperatorTabID || rt.Kind != gridv2.TabTerminal || rt.Terminal == nil {
				continue
			}
			if rt.Terminal.Agent != nil && rt.Terminal.Agent.State == "waiting" {
				label := rt.Title
				if label == "" {
					label = tabID
				}
				needsYouSet[tabID+" ("+label+")"] = struct{}{}
			}
		}
	}

	if len(needsYouSet) > 0 {
		summary.NeedsYouKeys = make([]string, 0, len(needsYouSet))
		for k := range needsYouSet {
			summary.NeedsYouKeys = append(summary.NeedsYouKeys, k)
		}
		sort.Strings(summary.NeedsYouKeys)
		summary.NeedsYouCount = len(summary.NeedsYouKeys)
	}

	summary.Text = formatOperatorHandoffText(summary)

	if opts.Deliver {
		deliverFn := opts.DeliverFn
		if deliverFn == nil {
			deliverFn = deliverHandoffToIdleTab
		}
		summary.Delivered = deliverFn(ctx, sv, rec, opts.OperatorTabID, summary.Text)
	}

	return summary
}

func formatOperatorHandoffText(s *gridv2.OperatorHandoffSummary) string {
	var b strings.Builder
	//exhaustive:enforce
	switch s.Role {
	case gridv2.OperatorRolePlan:
		fmt.Fprintf(&b, "[grid handoff] Plan Operator (%s)", s.PlanKey)
	case gridv2.OperatorRoleHost:
		b.WriteString("[grid handoff] Host Operator")
	}

	toLabel := s.ToTabID
	if s.ToTabTitle != "" {
		toLabel = fmt.Sprintf("%s (%q)", s.ToTabID, s.ToTabTitle)
	}
	if s.FromTabID != "" {
		fromLabel := s.FromTabID
		if s.FromTabTitle != "" {
			fromLabel = fmt.Sprintf("%s (%q)", s.FromTabID, s.FromTabTitle)
		}
		fmt.Fprintf(&b, ": %s -> %s (prior tab demoted, kept alive)", fromLabel, toLabel)
	} else {
		fmt.Fprintf(&b, ": assigned %s", toLabel)
	}

	if len(s.BoundPlans) > 0 {
		fmt.Fprintf(&b, "\nBound plans (%d): %s", len(s.BoundPlans), strings.Join(s.BoundPlans, ", "))
	}

	if len(s.ActiveAttempts) > 0 {
		parts := make([]string, 0, len(s.ActiveAttempts))
		for _, a := range s.ActiveAttempts {
			label := a.IssueKey
			if label == "" {
				label = a.TabID
			}
			var meta []string
			if a.Stage != "" {
				meta = append(meta, a.Stage)
			}
			if a.TabID != "" {
				meta = append(meta, a.TabID)
			}
			if a.PRNumber > 0 {
				meta = append(meta, fmt.Sprintf("PR #%d", a.PRNumber))
			}
			if a.Status != "" && a.Status != "active" {
				meta = append(meta, a.Status)
			}
			if len(meta) > 0 {
				parts = append(parts, fmt.Sprintf("%s [%s]", label, strings.Join(meta, ", ")))
			} else {
				parts = append(parts, label)
			}
		}
		fmt.Fprintf(&b, "\nActive attempts (%d): %s", len(s.ActiveAttempts), strings.Join(parts, "; "))
	} else {
		b.WriteString("\nActive attempts: none")
	}

	if s.NeedsYouCount > 0 {
		fmt.Fprintf(&b, "\nNeeds you (%d): %s", s.NeedsYouCount, strings.Join(s.NeedsYouKeys, ", "))
	}
	if s.Note != "" {
		fmt.Fprintf(&b, "\nNote: %s", s.Note)
	}
	return b.String()
}

func deliverHandoffToIdleTab(
	ctx context.Context,
	sv *gridpages.Service,
	rec *gridv2.ReconciledWorkspace,
	tabID string,
	text string,
) bool {
	if sv == nil || tabID == "" || strings.TrimSpace(text) == "" {
		return false
	}
	var rt gridv2.ReconciledTab
	var hasRT bool
	if rec != nil && rec.Tabs != nil {
		rt, hasRT = rec.Tabs[tabID]
	}
	if !hasRT {
		probeCtx, cancel := context.WithTimeout(ctx, handoffDeliveryTimeout)
		probed, err := sv.ReconcileTab(probeCtx, tabID)
		cancel()
		if err != nil {
			return false
		}
		rt = probed
	}
	if !isTerminalTabIdleForHandoff(rt) {
		return false
	}

	deliverCtx, cancel := context.WithTimeout(ctx, handoffDeliveryTimeout)
	defer cancel()
	_, err := sv.SendTerminal(deliverCtx, gridpages.SendTerminalReq{
		TabID: tabID,
		Text:  text,
	})
	return err == nil
}

func isTerminalTabIdleForHandoff(rt gridv2.ReconciledTab) bool {
	if rt.Kind != gridv2.TabTerminal || rt.Terminal == nil {
		return false
	}
	if rt.Terminal.State != gridv2.TerminalLive {
		return false
	}
	if rt.Terminal.Agent != nil {
		switch rt.Terminal.Agent.State {
		case "idle":
			return true
		case "active", "waiting":
			return false
		default:
			return !rt.Terminal.ActiveWork
		}
	}
	return !rt.Terminal.ActiveWork
}

func clipRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max-1]) + "…"
}
