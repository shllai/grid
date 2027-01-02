package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"grid/internal/config"
	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/mcp"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/validate"

	"github.com/spf13/cobra"
)

type riffOpts struct {
	paneSpecs       []riff.PaneSpec
	layout          string
	count           int
	riffPreset      string
	agentPreset     string
	approval        string
	listRiffPresets bool
	page            string
	group           string
	repo            string
	asJSON          bool
}

func newRiffCmd() *cobra.Command {
	opts := &riffOpts{}
	skillPaneFlag := &paneFlag{kind: riff.PaneKindSkill, target: &opts.paneSpecs}
	cmdPaneFlag := &paneFlag{kind: riff.PaneKindCmd, target: &opts.paneSpecs}

	cmd := &cobra.Command{
		Use:   "riff [riff-preset] [--skill <skill>...] [--cmd <cmd>...] [--page <pg_id>] [--layout <name>] [--count <N>] [--riff-preset <name>] [--agent-preset <name>] [--approval <bypass|ask|plan>] [--list-riff-presets] [-- <wt-flags>...]",
		Short: "Create a git worktree and launch Grid terminal Tabs in it",
		Long: `Create a git worktree via wt and launch one or more Grid terminal Tabs in it
(running an agent skill/slash-command or shell command). Supports multi-pane
layouts via repeatable --skill and --cmd flags, named layouts, riff presets
from Grid's riff_presets, and parallel spawning across N worktrees via --count.

Placement:
  --page <pg_id> targets a specific Page on the resolved host Workspace.
  When --page is omitted, Grid uses the verified caller Page on the local host
  (from $GMUX_SOCKET and $GMUX_TERMINAL_ID) when present, otherwise the target
  Workspace's default Page (never leaking local caller context to a remote
  --host target).

Flags before -- are parsed by Grid; flags after -- are forwarded verbatim to
wt create (e.g., --name, --base, --reuse). Run 'wt create --help' to
see the available passthrough flags.

Pane array model:
  --skill and --cmd are repeatable. Each occurrence adds one pane; argv order
  (left to right) becomes pane order (pane 0, 1, 2, …). Both flags may be
  interleaved. Bare --skill (no value) launches a blank agent session; bare
  --cmd drops into $SHELL (fallback /bin/sh).

Agent presets & approval modes:
  --agent-preset <name> picks the gig preset (or 'none' for gig's built-in
  default) the new Tab's agent resolves under.
  --approval <bypass|ask|plan> sets gig's per-launch permission posture
  (default: bypass).

Riff presets:
  Named invocations like 'grid riff incognito' or 'grid riff
  --riff-preset incognito' resolve against Grid's riff_presets: three
  built-ins ship with the binary (discuss → /fab-discuss, incognito →
  /fab-incognito, blank → a bare agent), and user entries under riff_presets in
  ~/.config/grid/config.yaml add to them. Run 'grid riff --list-riff-presets'
  to see the merged list.

Examples:
  grid riff                                           # default: 1 pane, /fab-discuss
  grid riff --skill /review                           # single-pane with specific skill
  grid riff --skill /fab-fff --cmd "just dev"         # 2 panes (even-horizontal by default)
  grid riff --page pg_3mx8k4qp9w2d --skill /review    # explicit Page placement
  grid riff incognito                                 # invoke the 'incognito' built-in riff preset
  grid riff discuss --count 3                         # 3 parallel discuss worktrees (also: -N 3)
  grid riff -- --name pacing-canyon                   # name the worktree

Exit codes:
  0  success
  1  precondition failure (not in a git repository, wt missing, daemon unreachable)
  2  validation/usage error (unknown layout, invalid --count, invalid --page, unknown riff preset, bad flag)
  3  subprocess failure (wt non-zero, timeout)`,
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRiffWithExitCode(cmd, args, opts)
		},
	}

	cmd.Flags().SetInterspersed(true)

	cmd.Flags().Var(skillPaneFlag, "skill", "Agent skill/slash-command for a pane (repeatable; bare form launches a blank agent session)")
	cmd.Flags().Lookup("skill").NoOptDefVal = paneBareSentinel
	cmd.Flags().Var(cmdPaneFlag, "cmd", "Shell command for a pane (repeatable; bare form drops into $SHELL)")
	cmd.Flags().Lookup("cmd").NoOptDefVal = paneBareSentinel

	cmd.Flags().StringVar(&opts.layout, "layout", "auto", layoutFlagUsage())
	cmd.Flags().IntVarP(&opts.count, "count", "N", 1, "Spawn N worktree/Tab sets in parallel (N >= 1)")
	cmd.Flags().StringVar(&opts.riffPreset, "riff-preset", "", "Named riff preset from Grid's riff_presets (built-ins: discuss, incognito, blank)")
	cmd.Flags().StringVar(&opts.agentPreset, "agent-preset", "", "Agent preset for this spawn (a gig preset name, or 'none')")
	cmd.Flags().StringVar(&opts.approval, "approval", "", "Approval mode for this launch (bypass, ask, plan; default: bypass)")
	cmd.Flags().BoolVar(&opts.listRiffPresets, "list-riff-presets", false, "List defined riff presets and exit")
	cmd.Flags().StringVar(&opts.page, "page", "", "Target Page ID (pg_<12>) on the resolved host Workspace")
	cmd.Flags().StringVar(&opts.group, "group", "", "Grid Tab tag / origin_group")
	cmd.Flags().StringVar(&opts.repo, "repo", "", "Repo to spawn from (absolute or cwd-relative; must be the git toplevel; default: the process cwd's repo)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Emit the machine-readable envelope (exactly one JSON document on stdout)")
	return cmd
}

func runRiffWithExitCode(cmd *cobra.Command, args []string, opts *riffOpts) error {
	opts.paneSpecs = nil
	opts.layout = "auto"
	opts.count = 1
	opts.riffPreset = ""
	opts.agentPreset = ""
	opts.approval = ""
	opts.listRiffPresets = false
	opts.page = ""
	opts.group = ""
	opts.repo = ""
	opts.asJSON = false

	rewritten := rewritePaneSpaceForm(args)
	riffArgv, wtArgv := splitAtSeparator(rewritten)

	for _, tok := range rewritten {
		if tok == "-h" || tok == "--help" {
			return cmd.Help()
		}
		if tok == "--" {
			break
		}
	}

	cmd.Flags().SetOutput(cmd.ErrOrStderr())
	cmd.InheritedFlags()
	if parseErr := cmd.Flags().Parse(riffArgv); parseErr != nil {
		return usageError(parseErr)
	}
	if cmd.Flags().Changed(hostFlagName) && (startedAsMCPToolChild || mcp.IsToolChild(cmdContext(cmd))) {
		return usageError(errors.New("--host is not available inside an MCP tool call"))
	}
	err := runRiff(cmd, cmd.Flags().Args(), wtArgv, opts)
	return reportRiffExitCode(cmd, err, opts.asJSON)
}

func runRiff(cmd *cobra.Command, args, wtArgs []string, opts *riffOpts) error {
	if opts.listRiffPresets {
		return printRiffPresets(settings.LoadRiffPresets(), cmd.OutOrStdout())
	}

	if opts.page != "" {
		if err := gridv2.ValidatePageID(strings.TrimSpace(opts.page)); err != nil {
			return usageError(fmt.Errorf("invalid --page value %q: %w", opts.page, err))
		}
	}
	if opts.agentPreset != "" {
		if msg := validate.ValidateAgentPresetName(opts.agentPreset); msg != "" {
			return usageError(fmt.Errorf("--agent-preset: %s", msg))
		}
	}
	approval, err := riff.ParseApprovalMode(opts.approval)
	if err != nil {
		return usageError(fmt.Errorf("--approval: %w", err))
	}

	client, err := resolveGridClient(cmd)
	if err != nil {
		var ce *gridclient.ClientError
		if errors.As(err, &ce) {
			return &riff.ExitCodeError{Code: ce.CLIExitCode(), Msg: ce.Error()}
		}
		return err
	}

	var repoRoot string
	if client.Target().Source == gridclient.TargetSourceLocal {
		repoRoot, err = riffRepoRoot(opts.repo)
		if err != nil {
			return err
		}
	} else if opts.repo != "" {
		if msg := validate.ValidatePath(opts.repo, "repo"); msg != "" {
			return usageError(fmt.Errorf("invalid --repo value %q: %s", opts.repo, msg))
		}
		repoRoot = opts.repo
	}

	return runRiffGrid(cmd, args, wtArgs, opts, repoRoot, approval, client)
}

func riffRepoRoot(repoFlag string) (string, error) {
	if repoFlag == "" {
		repoRoot := ""
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			repoRoot = config.FindGitRoot(cwd)
		}
		return repoRoot, nil
	}
	abs, err := filepath.Abs(repoFlag)
	if err != nil {
		return "", usageError(fmt.Errorf("invalid --repo value %q: %v", repoFlag, err))
	}
	if root := config.FindGitRoot(abs); root != abs {
		return "", usageError(fmt.Errorf("--repo %q is not a git toplevel (resolved root: %q)", repoFlag, root))
	}
	return abs, nil
}

func printRiffPresets(presets []settings.RiffPreset, out io.Writer) error {
	for i, p := range presets {
		if i > 0 {
			fmt.Fprintln(out)
		}
		marker := ""
		if p.BuiltIn {
			marker = " (built-in)"
			if skill, ok := builtinRiffPresetSkill(p.Name); ok && skill != p.Skill {
				marker = " (built-in, overridden)"
			}
		}
		fmt.Fprintf(out, "%s:%s\n", p.Name, marker)
		fmt.Fprintln(out, "  panes:")
		fmt.Fprintf(out, "    - skill: %s\n", quoteIfEmpty(p.Skill))
	}
	return nil
}

func builtinRiffPresetSkill(name string) (string, bool) {
	for _, b := range settings.BuiltinRiffPresets {
		if b.Name == name {
			return b.Skill, true
		}
	}
	return "", false
}

func quoteIfEmpty(s string) string {
	if s == "" {
		return `""`
	}
	return s
}

var riffNewOpIDFn = func() string {
	id, err := gridv2.NewOpID()
	if err != nil {
		return ""
	}
	return id
}

func runRiffGrid(cmd *cobra.Command, args, wtArgs []string, opts *riffOpts, repoRoot string, approval riff.ApprovalMode, client *gridclient.Client) error {
	if client.Target().Source == gridclient.TargetSourceLocal && repoRoot == "" {
		return &riff.ExitCodeError{Code: riff.ExitPrecondition, Msg: "grid riff: not inside a git repository — cd into a repo or pass --repo <path>"}
	}
	if opts.count < 1 {
		return &riff.ExitCodeError{Code: riff.ExitValidation, Msg: fmt.Sprintf("grid riff: --count requires a positive integer (got %d)", opts.count)}
	}
	canonicalLayout, err := riff.ResolveLayout(opts.layout)
	if err != nil {
		return &riff.ExitCodeError{Code: riff.ExitValidation, Msg: err.Error()}
	}
	available := settings.RiffPresetMap(settings.LoadRiffPresets())
	positional := ""
	if len(args) > 0 {
		positional = args[0]
	}
	preset, remaining, err := riff.ResolveActiveRiffPreset(args, positional, opts.riffPreset, available)
	if err != nil {
		return &riff.ExitCodeError{Code: riff.ExitValidation, Msg: err.Error()}
	}
	if _, err := riff.ResolveEffectiveSpec(opts.paneSpecs, cmd.Flags().Changed("layout"), canonicalLayout, opts.count, preset, append(remaining, wtArgs...)); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pageID := strings.TrimSpace(opts.page)
	if pageID == "" {
		if caller := resolveGridCallerContext(ctx, client, nil); caller.Found && caller.PageID != "" {
			pageID = caller.PageID
		}
	}

	resp, err := client.Riff(ctx, gridclient.RiffRequest{
		OpID:           riffNewOpIDFn(),
		PageID:         pageID,
		Group:          strings.TrimSpace(opts.group),
		RepoRoot:       repoRoot,
		AgentPreset:    opts.agentPreset,
		Approval:       string(approval),
		Layout:         canonicalLayout,
		LayoutExplicit: cmd.Flags().Changed("layout"),
		Count:          opts.count,
		RiffPreset:     opts.riffPreset,
		RemainingArgs:  args,
		Panes:          opts.paneSpecs,
		WtArgs:         wtArgs,
	})
	if err != nil {
		var ce *gridclient.ClientError
		if errors.As(err, &ce) {
			return &riff.ExitCodeError{Code: ce.CLIExitCode(), Msg: ce.Error()}
		}
		return err
	}

	results := resp.Results
	sink := newSink(cmd)
	if opts.asJSON {
		if len(results) == 1 {
			return sink.Envelope(results[0], nil)
		}
		return sink.Envelope(results, nil)
	}
	for _, r := range results {
		sink.Dataf("spawned %s/%s (%d terminals, %s) %s\n", r.PageID, r.TabID, len(r.TabIDs), r.WorktreePath, r.URL)
	}
	return nil
}
