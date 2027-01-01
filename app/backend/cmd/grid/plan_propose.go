package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/linear"

	"github.com/spf13/cobra"
)

type planProposeResult struct {
	Issue       linear.Issue `json:"issue"`
	Parent      string       `json:"parent,omitempty"`
	Blocks      []string     `json:"blocks"`
	BlockedBy   []string     `json:"blocked_by"`
	RelationIDs []string     `json:"relation_ids"`
}

func newPlanProposeCmd() *cobra.Command {
	var title, kind, mode, repo, parentKey, desc, serverFlag, workspaceFlag, accountFlag string
	var blocksRaw, blockedByRaw []string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "propose [<project-id-or-url>]",
		Short: "Propose a new issue (strictly in Backlog) with optional parent and block edges",
		Long: `Propose a new issue or multi-PR sub-issue into a Linear Project.
Proposed issues are ALWAYS created in Backlog (never self-authorized to Ready)
so a human or Plan Machine promotes them intentionally.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			res, err := runPlanProposeWithClient(cmd, args, title, kind, mode, repo, parentKey, desc, serverFlag, workspaceFlag, accountFlag, blocksRaw, blockedByRaw)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			renderPlanPropose(sink, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Issue title (required)")
	cmd.Flags().StringVar(&kind, "kind", "", "Plan kind label (build|research|prototype|decision|gate)")
	cmd.Flags().StringVar(&mode, "mode", "", "Execution mode label (fab|code|agent|operator|human)")
	cmd.Flags().StringVar(&repo, "repo", "", "Target hop repo label (e.g. hexokit)")
	cmd.Flags().StringVar(&parentKey, "parent", "", "Optional parent issue key (for multi-PR sub-issues)")
	cmd.Flags().StringVar(&desc, "desc", "", "Issue Markdown description (or '-' for stdin)")
	cmd.Flags().StringSliceVar(&blocksRaw, "blocks", nil, "Issue key(s) this proposed issue blocks (repeatable)")
	cmd.Flags().StringSliceVar(&blockedByRaw, "blocked-by", nil, "Issue key(s) blocking this proposed issue (repeatable)")
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runPlanProposeWithClient(
	cmd *cobra.Command,
	args []string,
	title, kind, mode, repo, parentKey, desc, serverFlag, workspaceFlag, accountFlag string,
	blocksRaw, blockedByRaw []string,
) (planProposeResult, error) {
	if strings.TrimSpace(title) == "" {
		return planProposeResult{}, usageError(errors.New("--title is required"))
	}
	normKind := strings.ToLower(strings.TrimSpace(kind))
	if normKind != "" && linear.ActorForKind(normKind) == "" {
		return planProposeResult{}, usageError(fmt.Errorf("invalid --kind %q (valid: build, research, prototype, decision, gate)", kind))
	}
	normMode := ""
	if strings.TrimSpace(mode) != "" {
		em, merr := linear.ParseExecutionMode(mode)
		if merr != nil {
			return planProposeResult{}, usageError(merr)
		}
		normMode = string(em)
	}
	normParent := ""
	if strings.TrimSpace(parentKey) != "" {
		k, err := planIssueKey(parentKey)
		if err != nil {
			return planProposeResult{}, err
		}
		normParent = k
	}
	blocks, err := normalizeEdgeKeys(blocksRaw)
	if err != nil {
		return planProposeResult{}, err
	}
	blockedBy, err := normalizeEdgeKeys(blockedByRaw)
	if err != nil {
		return planProposeResult{}, err
	}
	for _, k := range blocks {
		if slices.Contains(blockedBy, k) {
			return planProposeResult{}, usageError(fmt.Errorf("contradictory edges: %s cannot be in both --blocks and --blocked-by", k))
		}
	}

	descText, err := readTextOrStdin(cmd, desc)
	if err != nil {
		return planProposeResult{}, err
	}

	argRef := ""
	if len(args) == 1 {
		argRef = args[0]
	}
	client, slug, _, err := resolvePlanTargetWithClient(cmd, argRef, serverFlag, workspaceFlag, accountFlag, true)
	if err != nil {
		return planProposeResult{}, err
	}
	resp, err := client.ProposePlanIssue(cmd.Context(), slug, gridclient.PlanProposeRequest{
		Title:     strings.TrimSpace(title),
		Kind:      normKind,
		Mode:      normMode,
		Repo:      strings.TrimSpace(repo),
		Parent:    normParent,
		Desc:      descText,
		Blocks:    blocks,
		BlockedBy: blockedBy,
	}, accountFlag)
	if err != nil {
		return planProposeResult{}, err
	}
	return planProposeResult{
		Issue:       resp.Issue,
		Parent:      resp.Parent,
		Blocks:      resp.Blocks,
		BlockedBy:   resp.BlockedBy,
		RelationIDs: resp.RelationIDs,
	}, nil
}

func normalizeEdgeKeys(raw []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, item := range raw {
		if strings.TrimSpace(item) == "" {
			continue
		}
		k, err := planIssueKey(item)
		if err != nil {
			return nil, err
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out, nil
}

func renderPlanPropose(sink outputSink, res planProposeResult) {
	sink.Dataf("proposed %s [%s] — %s (%s)\n", res.Issue.Identifier, res.Issue.StateName, res.Issue.Title, res.Issue.URL)
	if res.Parent != "" {
		sink.Dataf("  parent: %s\n", res.Parent)
	}
	if len(res.BlockedBy) > 0 {
		sink.Dataf("  blocked by: %s\n", strings.Join(res.BlockedBy, ", "))
	}
	if len(res.Blocks) > 0 {
		sink.Dataf("  blocks: %s\n", strings.Join(res.Blocks, ", "))
	}
}
