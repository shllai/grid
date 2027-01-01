package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"

	"github.com/spf13/cobra"
)

func resolveOperatorCallerTabFlag(raw string) (string, error) {
	tabID := strings.TrimSpace(raw)
	if tabID == "" {
		tabID = strings.TrimSpace(os.Getenv("GRID_TAB_ID"))
	}
	if tabID != "" {
		if err := gridv2.ValidateTabID(tabID); err != nil {
			return "", usageError(fmt.Errorf("invalid --tab %q: %v", tabID, err))
		}
	}
	return tabID, nil
}

func resolveProjectArgOrWildcard(raw string) string {
	if parsed := linear.ParseProjectRef(raw); parsed.SlugID != "" {
		return linear.FormatBindingRef(parsed.OrgSlug, parsed.SlugID)
	}
	return "_"
}

func newPlanClaimCmd() *cobra.Command {
	var projectFlag, tabFlag, accountFlag, opIDFlag string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "claim <issue-key>",
		Short: "Accept an operator-mode plan issue as the assigned Plan Operator Tab",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			key, err := planIssueKey(args[0])
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			tabID, err := resolveOperatorCallerTabFlag(tabFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if opID := strings.TrimSpace(opIDFlag); opID != "" {
				if verr := gridv2.ValidateOpID(opID); verr != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(verr))
				}
			}

			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			projID := resolveProjectArgOrWildcard(projectFlag)
			resp, err := client.ClaimPlanIssue(cmd.Context(), projID, key, gridclient.PlanClaimRequest{
				TabID: tabID,
				OpID:  strings.TrimSpace(opIDFlag),
			}, acct)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			status := "claimed"
			if resp.AlreadyActive {
				status = "already claimed"
			}
			sink.Dataf("%s %s on %s (attempt #%d, state=%s)\n", status, resp.Issue, resp.OperatorTabID, resp.AttemptSeq, resp.State)
			return nil
		},
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "Target plan slug or URL (defaults to inferring from issue)")
	cmd.Flags().StringVar(&tabFlag, "tab", "", "Caller terminal Tab ID (tab_<12>; defaults to $GRID_TAB_ID or bound Plan Operator Tab)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().StringVar(&opIDFlag, "op-id", "", "Optional idempotency key (op_<24>)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanReportCmd() *cobra.Command {
	var passFlag, holdFlag bool
	var evidenceFlag, projectFlag, tabFlag, accountFlag, opIDFlag string
	var missingChecks []string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "report <issue-key> (--pass | --hold) [evidence-or-reason]",
		Short: "Record Plan Operator completion evidence (--pass) or missing checks (--hold)",
		Args:  usageArgs(cobra.RangeArgs(1, 2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			if passFlag == holdFlag {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("specify exactly one of --pass or --hold")))
			}
			key, err := planIssueKey(args[0])
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			tabID, err := resolveOperatorCallerTabFlag(tabFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if opID := strings.TrimSpace(opIDFlag); opID != "" {
				if verr := gridv2.ValidateOpID(opID); verr != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(verr))
				}
			}

			var posText string
			if len(args) == 2 {
				posText, err = readTextOrStdin(cmd, args[1])
				if err != nil {
					return finishPlanResult(sink, asJSON, nil, err)
				}
			}
			flagText := strings.TrimSpace(evidenceFlag)
			if posText != "" && flagText != "" && posText != flagText {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("pass evidence either positionally or via --evidence, not both")))
			}
			evidence := cmp.Or(flagText, strings.TrimSpace(posText))

			status := operator.OperatorReportHold
			if passFlag {
				status = operator.OperatorReportPass
				if evidence == "" {
					return finishPlanResult(sink, asJSON, nil, usageError(errors.New("--pass requires non-empty evidence")))
				}
			} else if evidence == "" && len(missingChecks) == 0 {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("--hold requires a reason or at least one --missing check")))
			}

			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			projID := resolveProjectArgOrWildcard(projectFlag)
			resp, err := client.ReportPlanIssue(cmd.Context(), projID, key, gridclient.PlanReportRequest{
				Status:        string(status),
				Evidence:      evidence,
				MissingChecks: missingChecks,
				TabID:         tabID,
				OpID:          strings.TrimSpace(opIDFlag),
			}, acct)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			if status == operator.OperatorReportPass {
				sink.Dataf("reported --pass on %s (attempt #%d, state=%s, verified=%v)\n", resp.Issue, resp.AttemptSeq, resp.State, resp.Verified)
			} else {
				sink.Dataf("reported --hold on %s (attempt #%d, state=%s, missing=%v)\n", resp.Issue, resp.AttemptSeq, resp.State, resp.MissingChecks)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&passFlag, "pass", false, "Report passing verification with evidence (required for evidence-gated Done)")
	cmd.Flags().BoolVar(&holdFlag, "hold", false, "Place issue on hold with missing checks (surfaces Needs You)")
	cmd.Flags().StringVar(&evidenceFlag, "evidence", "", "Verification evidence or hold reason")
	cmd.Flags().StringSliceVar(&missingChecks, "missing", nil, "Missing check(s) for --hold (repeatable)")
	cmd.Flags().StringVar(&projectFlag, "project", "", "Target plan slug or URL (defaults to inferring from issue)")
	cmd.Flags().StringVar(&tabFlag, "tab", "", "Caller terminal Tab ID (tab_<12>; defaults to $GRID_TAB_ID or bound Plan Operator Tab)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().StringVar(&opIDFlag, "op-id", "", "Optional idempotency key (op_<24>)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newPlanIssueModeCmd() *cobra.Command {
	var projectFlag, accountFlag string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "mode <issue-key> <fab|code|agent|operator|human>",
		Short: "Set an issue's explicit execution mode (`exec:<mode>` label)",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			key, err := planIssueKey(args[0])
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			mode, err := linear.ParseExecutionMode(args[1])
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, usageError(err))
			}
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			projID := resolveProjectArgOrWildcard(projectFlag)
			resp, err := client.SetPlanIssueMode(cmd.Context(), projID, key, string(mode), acct)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("%s execution_mode -> %s\n", resp.Issue, resp.ExecutionMode)
			return nil
		},
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "Target plan slug or URL (defaults to inferring from issue)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}
