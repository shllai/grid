package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func newPlanBindingsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bindings",
		Short: "Manage multi-plan host bindings and Operator Tabs (API v2)",
		Long: "List, bind, unbind, and assign optional opaque Operator Tabs for multiple\n" +
			"independent Linear plans on the singleton host Workspace using qualified\n" +
			"<org_slug>:<project_slug> plan keys.",
	}
	cmd.AddCommand(newPlanBindingsListCmd())
	cmd.AddCommand(newPlanBindingsBindCmd())
	cmd.AddCommand(newPlanBindingsUnbindCmd())
	cmd.AddCommand(newPlanBindingsOperatorCmd())
	return cmd
}

func resolvePlanBindingExpectedRev(ctx context.Context, client *gridclient.Client, explicitRev int64) (int64, error) {
	if explicitRev > 0 {
		return explicitRev, nil
	}
	if explicitRev < 0 {
		return 0, usageError(fmt.Errorf("--expected-rev must be >= 1 (got %d)", explicitRev))
	}
	cur, err := client.ListHostPlanBindings(ctx)
	if err != nil {
		return 0, err
	}
	return cur.Rev, nil
}

func newPlanBindingsListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all bound plans and plan-scoped issue links on the target host",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.ListHostPlanBindings(cmdContext(cmd))
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			sink.Dataf("host %s (rev %d)\n", res.HostID, res.Rev)
			if len(res.Bindings) == 0 {
				sink.Dataf("no bound plans\n")
				return nil
			}
			tw := tabwriter.NewWriter(sink.data, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "PLAN_KEY\tOPERATOR_TAB\tOPERATOR_ROOT")
			for _, b := range res.Bindings {
				opTab := b.OperatorTabID
				if opTab == "" {
					opTab = "-"
				}
				opRoot := b.OperatorRoot
				if opRoot == "" {
					opRoot = "-"
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", b.PlanKey, opTab, opRoot)
			}
			_ = tw.Flush()
			if len(res.IssueLinks) > 0 {
				sink.Dataf("\nissue links (%d):\n", len(res.IssueLinks))
				lw := tabwriter.NewWriter(sink.data, 0, 0, 2, ' ', 0)
				_, _ = fmt.Fprintln(lw, "PLAN_KEY\tISSUE\tTAB_ID\tROLE")
				for _, l := range res.IssueLinks {
					role := l.Role
					if role == "" {
						role = "-"
					}
					_, _ = fmt.Fprintf(lw, "%s\t%s\t%s\t%s\n", l.PlanKey, l.IssueKey, l.TabID, role)
				}
				_ = lw.Flush()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanBindingsBindCmd() *cobra.Command {
	var operatorTabID string
	var operatorRoot string
	var expectedRev int64
	var opID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "bind <org:project>",
		Short: "Bind a qualified Linear plan to the target host",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			planKey := strings.TrimSpace(args[0])
			if _, err := planbindings.ParsePlanKey(planKey); err != nil {
				return finishPlanResult(sink, asJSON, nil, usageError(err))
			}
			opTab := strings.TrimSpace(operatorTabID)
			if opTab != "" {
				if err := gridv2.ValidateTabID(opTab); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}
			if opID != "" {
				if err := gridv2.ValidateOpID(opID); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ctx := cmdContext(cmd)
			rev, err := resolvePlanBindingExpectedRev(ctx, client, expectedRev)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.BindHostPlan(ctx, gridv2.BindPlanReq{
				ExpectedRev:   rev,
				OpID:          opID,
				PlanKey:       planKey,
				OperatorTabID: opTab,
				OperatorRoot:  strings.TrimSpace(operatorRoot),
			})
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if res.Binding.OperatorTabID != "" {
				sink.Dataf("bound %s on %s (rev %d, operator=%s)\n", res.Binding.PlanKey, res.HostID, res.Rev, res.Binding.OperatorTabID)
			} else {
				sink.Dataf("bound %s on %s (rev %d, no operator tab)\n", res.Binding.PlanKey, res.HostID, res.Rev)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&operatorTabID, "operator", "", "Optional opaque Operator Tab ID (tab_<12>) on the target host")
	cmd.Flags().StringVar(&operatorRoot, "operator-root", "", "Optional default repository/operator root directory for this plan")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host Workspace CAS revision (0 = fetch current rev)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Optional idempotency op_id (default: generated op_<ULID>)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanBindingsUnbindCmd() *cobra.Command {
	var expectedRev int64
	var opID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "unbind <org:project>",
		Short: "Unbind one qualified Linear plan from the target host",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			planKey := strings.TrimSpace(args[0])
			if _, err := planbindings.ParsePlanKey(planKey); err != nil {
				return finishPlanResult(sink, asJSON, nil, usageError(err))
			}
			if opID != "" {
				if err := gridv2.ValidateOpID(opID); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ctx := cmdContext(cmd)
			rev, err := resolvePlanBindingExpectedRev(ctx, client, expectedRev)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.UnbindHostPlan(ctx, gridv2.UnbindPlanReq{
				ExpectedRev: rev,
				OpID:        opID,
				PlanKey:     planKey,
			})
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			sink.Dataf("unbound %s from %s (rev %d, remaining=%d)\n", res.UnboundPlanKey, res.HostID, res.Rev, len(res.Bindings))
			return nil
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host Workspace CAS revision (0 = fetch current rev)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Optional idempotency op_id (default: generated op_<ULID>)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanBindingsOperatorCmd() *cobra.Command {
	var tabID string
	var clearOp bool
	var expectOp string
	var handoffNote string
	var deliverHandoff bool
	var targetHostID string
	var expectedRev int64
	var opID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "operator <org:project>",
		Short: "Assign, take over, or clear the Operator Tab for a bound Linear plan",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			planKey := strings.TrimSpace(args[0])
			if _, err := planbindings.ParsePlanKey(planKey); err != nil {
				return finishPlanResult(sink, asJSON, nil, usageError(err))
			}
			tabTrim := strings.TrimSpace(tabID)
			if clearOp && tabTrim != "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("pass either --tab <tab_id> or --clear, not both")))
			}
			if !clearOp && tabTrim == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("pass --tab <tab_id> to assign or --clear to unset operator_tab_id")))
			}
			if tabTrim != "" {
				if err := gridv2.ValidateTabID(tabTrim); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}
			var expectedOpPtr *string
			if cmd.Flags().Changed("expect-operator") {
				exp := strings.TrimSpace(expectOp)
				if exp != "" {
					if err := gridv2.ValidateTabID(exp); err != nil {
						return finishPlanResult(sink, asJSON, nil, usageError(err))
					}
				}
				expectedOpPtr = &exp
			}
			targetTrim := strings.TrimSpace(targetHostID)
			if targetTrim != "" {
				if err := gridv2.ValidateHostID(targetTrim); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}
			if opID != "" {
				if err := gridv2.ValidateOpID(opID); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}

			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ctx := cmdContext(cmd)
			rev, err := resolvePlanBindingExpectedRev(ctx, client, expectedRev)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.SetHostPlanOperator(ctx, gridv2.SetPlanOperatorReq{
				ExpectedRev:           rev,
				OpID:                  opID,
				PlanKey:               planKey,
				OperatorTabID:         tabTrim,
				ExpectedOperatorTabID: expectedOpPtr,
				TargetHostID:          targetTrim,
				HandoffNote:           strings.TrimSpace(handoffNote),
				DeliverHandoff:        deliverHandoff,
			})
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if res.Binding.OperatorTabID != "" {
				if res.PreviousOperatorTabID != "" {
					sink.Dataf("operator takeover for %s: %s -> %s on %s (rev %d; prior tab demoted, kept alive)\n",
						res.Binding.PlanKey, res.PreviousOperatorTabID, res.Binding.OperatorTabID, res.HostID, res.Rev)
				} else {
					sink.Dataf("assigned operator %s for %s on %s (rev %d)\n",
						res.Binding.OperatorTabID, res.Binding.PlanKey, res.HostID, res.Rev)
				}
				if res.HandoffSummary != nil && res.HandoffSummary.Text != "" {
					sink.Dataf("%s\n(handoff delivered=%v)\n", res.HandoffSummary.Text, res.HandoffSummary.Delivered)
				}
			} else {
				sink.Dataf("cleared operator for %s on %s (rev %d)\n", res.Binding.PlanKey, res.HostID, res.Rev)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&tabID, "tab", "", "Opaque Tab ID (tab_<12>) on this host to assign as Operator Tab")
	cmd.Flags().BoolVar(&clearOp, "clear", false, "Clear operator_tab_id while keeping the plan bound")
	cmd.Flags().StringVar(&expectOp, "expect-operator", "", "Optional expected current operator_tab_id for takeover CAS")
	cmd.Flags().StringVar(&handoffNote, "handoff-note", "", "Optional handoff note included in the takeover summary")
	cmd.Flags().BoolVar(&deliverHandoff, "deliver-handoff", false, "Deliver compact handoff summary best-effort when target Tab is idle")
	cmd.Flags().StringVar(&targetHostID, "target-host", "", "Optional target host_<12> ownership assertion")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host Workspace CAS revision (0 = fetch current rev)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Optional idempotency op_id (default: generated op_<ULID>)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}
