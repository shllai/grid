package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"

	"grid/internal/apphome"
	"grid/internal/config"
	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/mcp"
	"grid/internal/riff"
	"grid/internal/tmux"
	"grid/internal/validate"

	"github.com/spf13/cobra"
)

// grid operator — start, locate, inspect, or assign the Host Operator role
// (host -> host_operator_tab_id, 0 or 1 terminal Tab per host Workspace).
// Retires the hidden rk-daemon/_rk-operator tmux singleton.

const (
	operatorKickoffPrompt   = "/" + operatorSkillName
	operatorKickoffFallback = "Run `grid skill operator` and follow its output as your operator skill for this session."
	operatorRole            = riff.RoleOrchestrator
)

var operatorDirLeaf = filepath.Join("operator", "chat")

// operatorWorkersRe is the charset gate for --workers: letters, digits, '_' and '-'.
var operatorWorkersRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type operatorOpts struct {
	workers string
	server  string
	dir     string
	asJSON  bool
}

const (
	dirRungExplicit = "explicit"
	dirRungState    = "state"
)

// operatorReceipt is the --json success document for `grid operator`.
type operatorReceipt struct {
	HostID  string `json:"host_id"`
	PageID  string `json:"page_id,omitempty"`
	TabID   string `json:"tab_id"`
	Created bool   `json:"created"`
	URL     string `json:"url,omitempty"`
	Dir     string `json:"dir,omitempty"`
	DirRung string `json:"dir_rung,omitempty"`
}

// operatorStatusReceipt is the --json document for `grid operator status`.
type operatorStatusReceipt struct {
	HostID            string               `json:"host_id"`
	Rev               int64                `json:"rev"`
	HostOperatorTabID string               `json:"host_operator_tab_id,omitempty"`
	HostOperatorURL   string               `json:"host_operator_url,omitempty"`
	HostOperatorTitle string               `json:"host_operator_title,omitempty"`
	PlanBindings      []gridv2.PlanBinding `json:"plan_bindings"`
}

var (
	operatorResolveAgentFn = riff.ResolveAgentOr
	operatorOriginalTMUXFn = func() string { return tmux.OriginalTMUX }
)

func operatorOriginalTMUXFor(ctx context.Context) string {
	if mcp.IsToolChild(ctx) {
		return ""
	}
	return operatorOriginalTMUXFn()
}

func newOperatorCmd() *cobra.Command {
	var opts operatorOpts
	cmd := &cobra.Command{
		Use:   "operator [--workers <provider>] [-L <workspace>] [--dir <path>] [--json]",
		Short: "Start or locate the Host Operator terminal Tab on this host",
		Long: `Start or locate the optional Host Operator terminal Tab (host_operator_tab_id)
on the singleton host Workspace.

When a Host Operator Tab is already bound on the host, this command returns its
public tab_<12> address idempotently without duplicating tabs. Otherwise it opens
a visible terminal Tab on the host Workspace and binds it as host_operator_tab_id.

To assign an existing terminal Tab as Host Operator (with atomic takeover and
handoff summary) or clear the role, use 'grid operator assign'.
To inspect Host Operator and per-plan Operator bindings, use 'grid operator status'.

Examples:
  grid operator                        # start or locate the Host Operator Tab
  grid operator --dir /src/app         # start in a specific repository directory
  grid operator assign --tab tab_...   # promote an existing terminal Tab (atomic takeover)
  grid operator assign --clear         # clear the Host Operator role without killing the Tab
  grid operator status                 # show active Host & Plan Operator bindings`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runOperatorWithExitCode(cmd, opts)
		},
	}

	cmd.Flags().StringVar(&opts.workers, "workers", "",
		"set FAB_AGENT_WORKERS for the launched operator agent (letters, digits, '_' and '-' only)")
	cmd.Flags().StringVarP(&opts.server, "server", "L", "",
		"deprecated workspace context flag (validated for compatibility; routes through --host)")
	cmd.Flags().StringVar(&opts.dir, "dir", "",
		"pin the operator Tab's working directory (absolute path to an existing directory)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"emit the machine-readable envelope (exactly one JSON document on stdout)")

	cmd.AddCommand(
		newOperatorAssignCmd(),
		newOperatorStatusCmd(),
		newOperatorRequestCmd(),
		newOperatorAdoptCmd(),
		newOperatorAutopilotCmd(),
		newOperatorBriefCmd(),
		newOperatorCheckCmd(),
		newOperatorFleetCmd(),
		newOperatorHooksCmd(),
		newOperatorRunExecCmd(),
		newOperatorTrackCmd(),
		newOperatorWakeCmd(),
	)
	return cmd
}

func runOperatorWithExitCode(cmd *cobra.Command, opts operatorOpts) error {
	return reportRiffExitCode(cmd, runOperator(cmd, opts), opts.asJSON)
}

func reportRiffExitCode(cmd *cobra.Command, err error, jsonOutput bool) error {
	var ece *riff.ExitCodeError
	if errors.As(err, &ece) {
		if jsonOutput {
			code := envelopeCodeOperational
			if ece.Code == riff.ExitValidation {
				code = envelopeCodeUsage
			}
			newSink(cmd).JSONError(envelopeError{Code: code, Message: ece.Msg})
		}
		fmt.Fprintln(cmd.ErrOrStderr(), ece.Msg)
		cmd.SilenceErrors = true
		ret := error(&exitCodeError{code: ece.Code, msg: ece.Msg, cause: ece})
		if jsonOutput {
			ret = envelopedError{err: ret}
		}
		return ret
	}
	return err
}

func runOperator(cmd *cobra.Command, opts operatorOpts) error {
	if opts.workers != "" && !operatorWorkersRe.MatchString(opts.workers) {
		return usageError(fmt.Errorf("invalid --workers value %q: must match %s", opts.workers, operatorWorkersRe))
	}
	if opts.dir != "" || cmd.Flags().Changed("dir") {
		if err := validateOperatorDir(opts.dir); err != nil {
			return usageError(err)
		}
	}
	if opts.server != "" || cmd.Flags().Changed("server") {
		if msg := validate.ValidateServerName(opts.server); msg != "" {
			return usageError(errors.New(msg))
		}
	}

	ctx := cmdContext(cmd)
	client, err := resolveGridClient(cmd)
	if err != nil {
		return err
	}

	ws, err := client.GetWorkspace(ctx)
	if err != nil {
		return err
	}
	if ws.Workspace == nil {
		return fmt.Errorf("grid operator: host workspace unavailable")
	}

	if existingID := ws.Workspace.HostOperatorTabID; existingID != "" {
		tab := ws.Workspace.Tabs[existingID]
		receipt := operatorReceipt{
			HostID:  ws.Workspace.HostID,
			PageID:  tab.PageID,
			TabID:   existingID,
			Created: false,
			URL:     gridv2.TabAddress{TabID: existingID, CanonicalURL: tab.CanonicalURL}.Display(),
		}
		printOperatorReceipt(cmd, opts.asJSON, receipt)
		return nil
	}

	var windowDir, root, rung string
	if opts.dir != "" {
		windowDir = opts.dir
		rung = dirRungExplicit
		root = config.FindGitRoot(opts.dir)
		if root == "" {
			root = opts.dir
		}
	} else {
		stateDir, serr := apphome.StateDir()
		if serr != nil {
			return fmt.Errorf("grid operator: resolve state home: %w", serr)
		}
		windowDir = filepath.Join(stateDir, operatorDirLeaf)
		if merr := os.MkdirAll(windowDir, 0o700); merr != nil {
			return fmt.Errorf("grid operator: create working directory: %w", merr)
		}
		rung = dirRungState
	}

	var spawnArgv []string
	var spawnEnv map[string]string
	if opts.workers != "" {
		spawnEnv = map[string]string{"FAB_AGENT_WORKERS": opts.workers}
	}
	if agent, aerr := operatorResolveAgentFn(ctx, root, operatorRole, riff.DefaultRole, ws.Workspace.AgentPreset); aerr == nil && strings.TrimSpace(agent.Launcher) != "" {
		spawnArgv = []string{"/bin/sh", "-c", operatorShellCommand(agent, opts.workers)}
	}

	focus := true
	placement := gridv2.TabPlacement{
		Mode:      gridv2.PlacementSolo,
		PageTitle: "Host Operator",
		Focus:     &focus,
	}
	if targetPage := pickHostOperatorTargetPage(*ws.Workspace); targetPage != "" {
		placement = gridv2.TabPlacement{
			Mode:   gridv2.PlacementTopLeft,
			PageID: targetPage,
			Focus:  &focus,
		}
	}

	created, err := client.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: ws.Workspace.Rev,
		Placement:   placement,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Host Operator",
			Role:  "operator",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  windowDir,
					Argv: spawnArgv,
					Env:  spawnEnv,
				},
			},
		},
	})
	if err != nil {
		return err
	}

	rev := created.Workspace.Rev
	for range 5 {
		empty := ""
		_, berr := client.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
			ExpectedRev:           rev,
			OperatorTabID:         created.Tab.ID,
			ExpectedOperatorTabID: &empty,
		})
		if berr == nil {
			receipt := operatorReceipt{
				HostID:  created.Workspace.HostID,
				PageID:  created.Page.ID,
				TabID:   created.Tab.ID,
				Created: true,
				URL:     created.Tab.Address().Display(),
				Dir:     windowDir,
				DirRung: rung,
			}
			printOperatorReceipt(cmd, opts.asJSON, receipt)
			return nil
		}
		var ce *gridclient.ClientError
		if !errors.As(berr, &ce) || ce.Kind != gridclient.ErrKindConflict {
			return berr
		}
		latest, lerr := client.GetWorkspace(ctx)
		if lerr != nil || latest.Workspace == nil {
			return berr
		}
		if latest.Workspace.HostOperatorTabID != "" {
			// Another caller bound a Host Operator concurrently: close our orphan tab and return the incumbent.
			_, _ = client.CloseTab(ctx, created.Tab.ID, gridv2.CloseTabReq{
				ExpectedRev:       latest.Workspace.Rev,
				ConfirmActiveWork: true,
			})
			inc := latest.Workspace.Tabs[latest.Workspace.HostOperatorTabID]
			receipt := operatorReceipt{
				HostID:  latest.Workspace.HostID,
				PageID:  inc.PageID,
				TabID:   latest.Workspace.HostOperatorTabID,
				Created: false,
				URL:     inc.Address().Display(),
			}
			printOperatorReceipt(cmd, opts.asJSON, receipt)
			return nil
		}
		rev = latest.Workspace.Rev
	}
	return fmt.Errorf("grid operator: CAS conflict binding host operator tab %s", created.Tab.ID)
}

func pickHostOperatorTargetPage(doc gridv2.WorkspaceDoc) string {
	if doc.SelectedPageID != "" {
		if _, ok := doc.Pages[doc.SelectedPageID]; ok {
			return doc.SelectedPageID
		}
	}
	if len(doc.PageOrder) > 0 {
		return doc.PageOrder[0]
	}
	return ""
}

func printOperatorReceipt(cmd *cobra.Command, asJSON bool, receipt operatorReceipt) {
	sink := newSink(cmd)
	if asJSON {
		sink.JSONResult(receipt)
		return
	}
	message := "Host Operator already active"
	if receipt.Created {
		message = "Started Host Operator"
	}
	sink.Dataf("%s: tab %s on %s.\n", message, receipt.TabID, receipt.HostID)
	if receipt.URL != "" {
		sink.Dataf("Open it: %s\n", receipt.URL)
	}
}

func newOperatorAssignCmd() *cobra.Command {
	var tabID string
	var clearOp bool
	var expectOp string
	var handoffNote string
	var deliverHandoff bool
	var expectedRev int64
	var opID string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "assign (--tab <tab_id> | --clear)",
		Short: "Assign, take over, or clear the Host Operator terminal Tab",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			tabTrim := strings.TrimSpace(tabID)
			if clearOp && tabTrim != "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("pass either --tab <tab_id> or --clear, not both")))
			}
			if !clearOp && tabTrim == "" {
				return finishPlanResult(sink, asJSON, nil, usageError(errors.New("pass --tab <tab_id> to assign or --clear to unset host_operator_tab_id")))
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
			if opID != "" {
				if err := gridv2.ValidateOpID(opID); err != nil {
					return finishPlanResult(sink, asJSON, nil, usageError(err))
				}
			}
			if expectedRev < 0 {
				return finishPlanResult(sink, asJSON, nil, usageError(fmt.Errorf("--expected-rev must be >= 1 (got %d)", expectedRev)))
			}

			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ctx := cmdContext(cmd)
			rev := expectedRev
			if rev == 0 {
				ws, gerr := client.GetWorkspace(ctx)
				if gerr != nil {
					return finishPlanResult(sink, asJSON, nil, gerr)
				}
				if ws.Workspace == nil {
					return finishPlanResult(sink, asJSON, nil, fmt.Errorf("host workspace unavailable"))
				}
				rev = ws.Workspace.Rev
			}

			res, err := client.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
				ExpectedRev:           rev,
				OpID:                  opID,
				OperatorTabID:         tabTrim,
				ExpectedOperatorTabID: expectedOpPtr,
				HandoffNote:           strings.TrimSpace(handoffNote),
				DeliverHandoff:        deliverHandoff,
			})
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if res.Workspace.HostOperatorTabID != "" {
				if res.PreviousOperatorTabID != "" {
					sink.Dataf("host operator takeover: %s -> %s on %s (rev %d; prior tab demoted, kept alive)\n",
						res.PreviousOperatorTabID, res.Workspace.HostOperatorTabID, res.Workspace.HostID, res.Workspace.Rev)
				} else {
					sink.Dataf("assigned host operator %s on %s (rev %d)\n",
						res.Workspace.HostOperatorTabID, res.Workspace.HostID, res.Workspace.Rev)
				}
				if res.HandoffSummary != nil && res.HandoffSummary.Text != "" {
					sink.Dataf("%s\n(handoff delivered=%v)\n", res.HandoffSummary.Text, res.HandoffSummary.Delivered)
				}
			} else {
				sink.Dataf("cleared host operator on %s (rev %d)\n", res.Workspace.HostID, res.Workspace.Rev)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&tabID, "tab", "", "Terminal Tab ID (tab_<12>) on this host to assign as Host Operator")
	cmd.Flags().BoolVar(&clearOp, "clear", false, "Clear host_operator_tab_id without closing the Tab")
	cmd.Flags().StringVar(&expectOp, "expect-operator", "", "Optional expected current host_operator_tab_id for takeover CAS")
	cmd.Flags().StringVar(&handoffNote, "handoff-note", "", "Optional handoff note included in the takeover summary")
	cmd.Flags().BoolVar(&deliverHandoff, "deliver-handoff", false, "Deliver compact handoff summary best-effort when target Tab is idle")
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected host Workspace CAS revision (0 = fetch current rev)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Optional idempotency op_id")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func newOperatorStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show Host Operator and Plan Operator Tab bindings on this host",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			client, err := resolveGridClient(cmd)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			ws, err := client.GetWorkspace(cmdContext(cmd))
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if ws.Workspace == nil {
				return finishPlanResult(sink, asJSON, nil, fmt.Errorf("host workspace unavailable"))
			}
			doc := ws.Workspace
			out := operatorStatusReceipt{
				HostID:            doc.HostID,
				Rev:               doc.Rev,
				HostOperatorTabID: doc.HostOperatorTabID,
				PlanBindings:      doc.PlanBindings,
			}
			if doc.HostOperatorTabID != "" {
				if tab, ok := doc.Tabs[doc.HostOperatorTabID]; ok {
					out.HostOperatorURL = tab.Address().Display()
					out.HostOperatorTitle = tab.Title
				}
			}
			if asJSON {
				return sink.Envelope(out, nil)
			}
			sink.Dataf("host %s (rev %d)\n", out.HostID, out.Rev)
			if out.HostOperatorTabID != "" {
				sink.Dataf("host operator: %s (%s)\n", out.HostOperatorTabID, out.HostOperatorTitle)
			} else {
				sink.Dataf("host operator: unassigned\n")
			}
			if len(out.PlanBindings) == 0 {
				sink.Dataf("plan operators: none\n")
				return nil
			}
			tw := tabwriter.NewWriter(sink.data, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "PLAN_KEY\tOPERATOR_TAB\tTITLE")
			for _, b := range out.PlanBindings {
				opTab := b.OperatorTabID
				title := "-"
				if opTab == "" {
					opTab = "-"
				} else if tab, ok := doc.Tabs[opTab]; ok && tab.Title != "" {
					title = tab.Title
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", b.PlanKey, opTab, title)
			}
			_ = tw.Flush()
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func operatorKickoff(agent riff.ResolvedAgent) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return operatorKickoffFallback
	}
	path, ok := operatorSkillPlacement(home, agent.CLIName())
	if !ok || !operatorSkillOwned(path) {
		return operatorKickoffFallback
	}
	return riff.RenderSkillRef(agent.SkillPrefix, operatorKickoffPrompt)
}

func operatorShellCommand(agent riff.ResolvedAgent, workers string) string {
	launcher := agent.Launcher
	if workers != "" {
		launcher = "FAB_AGENT_WORKERS=" + workers + " " + launcher
	}
	if agent.StartPrompt != riff.StartPromptNone && agent.StartPrompt != "" {
		return riff.SkillPaneCommand(launcher, agent.StartPrompt, operatorKickoff(agent))
	}
	return riff.SkillPaneCommand(launcher, riff.StartPromptNone, "")
}

func validateOperatorDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("invalid --dir value %q: must be an absolute path", dir)
	}
	st, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("invalid --dir value %q: path does not exist: %v", dir, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("invalid --dir value %q: not a directory", dir)
	}
	return nil
}
