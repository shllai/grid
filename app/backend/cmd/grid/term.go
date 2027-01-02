package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/promptscan"
	"grid/internal/tmux"

	"github.com/spf13/cobra"
)

const (
	termAwaitDefaultTimeoutSec = 300
	termSendFlagAuto           = "\x00auto"
	termAwaitHintCallAgain     = "call again"
)

// termStdinFn overrides stdin reading for `-` payload tests when non-nil.
var termStdinFn func() io.Reader

type termSendOpts struct {
	keys    []string
	answer  bool
	force   bool
	noEnter bool
	raw     bool
	await   string
	timeout int
	asJSON  bool
}

type termAwaitOpts struct {
	until       string
	file        string
	afterActive bool
	timeout     int
	asJSON      bool
}

type termCaptureOpts struct {
	lines    int
	asJSON   bool
	raw      bool
	classify bool
}

type termKillOpts struct {
	force  bool
	asJSON bool
}

type sendReceipt struct {
	Report string        `json:"report"`
	Target string        `json:"target"`
	Server string        `json:"server"`
	Enter  bool          `json:"enter"`
	Await  *awaitReceipt `json:"await,omitempty"`
}

type awaitReceipt struct {
	Report    string `json:"report"`
	Target    string `json:"target,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms"`
	Detail    string `json:"detail,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

type termCaptureQuestions struct {
	Indicator   string  `json:"indicator"`
	Snippet     string  `json:"snippet"`
	Reason      *string `json:"reason"`
	Input       string  `json:"input,omitempty"`
	Highlighted int     `json:"highlighted,omitempty"`
}

type termCaptureJSON struct {
	Pane               string                `json:"pane"`
	Lines              int                   `json:"lines"`
	Content            string                `json:"content"`
	CWD                string                `json:"cwd"`
	AgentState         *string               `json:"agent_state"`
	AgentStateDuration *string               `json:"agent_state_duration"`
	Questions          *termCaptureQuestions `json:"questions,omitempty"`
	Composer           *promptscan.Composer  `json:"composer,omitempty"`
}

type termKillReceipt struct {
	Report string `json:"report"`
	Target string `json:"target"`
}

type termListRow struct {
	PageID       string  `json:"page_id"`
	TabID        string  `json:"tab_id"`
	CanonicalURL string  `json:"canonical_url,omitempty"`
	Target       string  `json:"target"`
	State        string  `json:"state"`
	Title        string  `json:"title,omitempty"`
	Command      string  `json:"command"`
	CWD          string  `json:"cwd"`
	AgentState   *string `json:"agent_state"`
}

func newTermCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "term",
		Short: "Operate terminal Tabs over Grid API v2 (send, await, capture, kill, list, respawn)",
		Long: "Terminal-only operations for Grid Pages v2 terminal Tabs (kind: terminal).\n" +
			"Targets accept bare tab_<12> IDs or canonical https://<fqdn>[:port]/tab_<12> URLs.\n" +
			"Works directly over the Grid Host HTTP API (including headless hosts with MCP disabled).",
	}
	cmd.AddCommand(
		newTermSendCmd(),
		newTermAwaitCmd(),
		newTermCaptureCmd(),
		newTermKillCmd(),
		newTermListCmd(),
		newTermRespawnCmd(),
	)
	wrapSubcommandArgs(cmd)
	return cmd
}

func resolveTermTargetAndClient(cmd *cobra.Command, raw string) (string, *gridclient.Client, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, usageError(errors.New("target terminal is required (pass tab_<12> or https://<fqdn>/tab_<12>)"))
	}
	if _, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
		return "", nil, usageError(errors.New("numeric terminal targets are not supported; pass a public tab_<12> ID or canonical HTTPS Tab URL"))
	}
	return resolveTabTargetAndClient(cmd, trimmed)
}

func resolveTermCaptureTargetAndClient(cmd *cobra.Command, args []string) (string, *gridclient.Client, error) {
	if len(args) == 1 {
		return resolveTermTargetAndClient(cmd, args[0])
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return "", nil, err
	}
	caller := resolveGridCallerContext(cmdContext(cmd), client, nil)
	if !caller.Found || caller.TabID == "" {
		return "", nil, usageError(errors.New("target terminal is required (pass tab_<12> or https://<fqdn>/tab_<12>, or run inside a Grid terminal on the target host)"))
	}
	return caller.TabID, client, nil
}

func parseUntilStates(s string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, tok := range strings.Split(s, ",") {
		tok = strings.TrimSpace(tok)
		if tmux.ParseAgentState(tok) == tmux.AgentStateUnknown {
			return nil, fmt.Errorf("unknown --until state %q (valid: active, waiting, idle)", tok)
		}
		if seen[tok] {
			return nil, fmt.Errorf("--until lists %q twice", tok)
		}
		seen[tok] = true
		out = append(out, tok)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--until must name at least one state")
	}
	return out, nil
}

func awaitObserverReceipt(report, target string, elapsed time.Duration) awaitReceipt {
	rec := awaitReceipt{Report: report, ElapsedMs: elapsed.Milliseconds()}
	switch report {
	case "file":
	case "running":
		rec.Hint = termAwaitHintCallAgain
	default:
		rec.Target = target
	}
	return rec
}

func formatQuestionLine(r promptscan.Result) string {
	if r.Indicator == promptscan.IndicatorNone {
		return "question: none (" + r.Reason + ")"
	}
	return "question: " + r.Indicator + " — " + r.Snippet
}

// --- grid term send ---

func newTermSendCmd() *cobra.Command {
	var opts termSendOpts
	cmd := &cobra.Command{
		Use:   "send <tab_id|canonical_url> [<message> | -] [--key <key>]... [--answer | --force] [--no-enter] [--raw] [--await[=<states>]] [--timeout <secs>] [--json]",
		Short: "Deliver a message or keystroke into a terminal Tab, gated on its agent state",
		Long: "Deliver a message into a Grid terminal Tab with submission verification, gated on its " +
			"agent state: idle sends; waiting refuses unless --answer; active refuses unless --force.\n\n" +
			"Payload (exactly one): a positional message, `-` to read stdin, or one or more --key <name> flags " +
			"(e.g. Enter, Escape, Up, C-c). --no-enter stages text without submitting. --raw pastes directly without " +
			"composer checks or Enter. --await[=<states>] (default idle,waiting) blocks after submitting until the " +
			"terminal reaches one of those states.",
		Example: "  grid term send tab_7kf3m9x2qp4d \"keep going\"\n" +
			"  grid term send https://grid.example.org/tab_7kf3m9x2qp4d - < prompt.txt\n" +
			"  grid term send tab_7kf3m9x2qp4d --key Enter",
		Args:         cobra.RangeArgs(1, 2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTermSend(cmd, args, opts)
		},
	}
	cmd.Flags().StringArrayVar(&opts.keys, "key", nil,
		"Send a key name instead of text (repeatable; e.g. --key Enter, --key C-c)")
	cmd.Flags().BoolVar(&opts.answer, "answer", false,
		"This send answers the target's pending question (a waiting terminal accepts it)")
	cmd.Flags().BoolVar(&opts.force, "force", false,
		"Skip the agent-state gate (the target must still exist)")
	cmd.Flags().BoolVar(&opts.noEnter, "no-enter", false,
		"Stage the text in the input box without submitting (no Enter)")
	cmd.Flags().BoolVar(&opts.raw, "raw", false,
		"Paste with bracketed-paste support without a probe or appended Enter")
	cmd.Flags().StringVar(&opts.await, "await", "",
		"After submitting, block until the terminal reaches one of these states (optional set; default idle,waiting)")
	cmd.Flags().Lookup("await").NoOptDefVal = termSendFlagAuto
	cmd.Flags().IntVar(&opts.timeout, "timeout", termAwaitDefaultTimeoutSec,
		"Seconds to wait under --await before reporting running (0 = indefinite)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Emit JSON envelope")
	cmd.MarkFlagsMutuallyExclusive("answer", "force")
	return cmd
}

func runTermSend(cmd *cobra.Command, args []string, opts termSendOpts) error {
	sink := newSink(cmd)
	fail := func(err error) error {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	if opts.raw && (len(opts.keys) > 0 || opts.await != "") {
		return fail(usageError(errors.New("--raw cannot be combined with --key or --await")))
	}
	hasKeys := len(opts.keys) > 0
	hasMsg := len(args) == 2
	if hasKeys == hasMsg {
		return fail(usageError(errors.New("provide exactly one of <message>, `-`, or --key")))
	}
	if opts.noEnter && hasKeys {
		return fail(usageError(errors.New("--no-enter cannot be combined with --key")))
	}
	if opts.noEnter && opts.await != "" {
		return fail(usageError(errors.New("--no-enter cannot be combined with --await")))
	}

	var text string
	if hasMsg {
		if args[1] == "-" {
			in := cmd.InOrStdin()
			if termStdinFn != nil {
				in = termStdinFn()
			}
			b, err := io.ReadAll(in)
			if err != nil {
				return fail(fmt.Errorf("read stdin: %w", err))
			}
			text = string(b)
		} else {
			text = args[1]
		}
		if text == "" {
			return fail(usageError(errors.New("message cannot be empty")))
		}
	}

	if opts.await != "" {
		untilStr := opts.await
		if untilStr == termSendFlagAuto {
			untilStr = "idle,waiting"
		}
		if _, uerr := parseUntilStates(untilStr); uerr != nil {
			return fail(usageError(uerr))
		}
	}

	tabID, client, err := resolveTermTargetAndClient(cmd, args[0])
	if err != nil {
		return fail(err)
	}

	ctx := cmdContext(cmd)
	sendResp, err := client.SendTerminal(ctx, gridclient.SendRequest{
		TabID:   tabID,
		Text:    text,
		Keys:    opts.keys,
		Raw:     opts.raw,
		NoEnter: opts.noEnter,
		Answer:  opts.answer,
		Force:   opts.force,
	})
	if err != nil {
		return fail(err)
	}

	report := sendResp.Report
	targetLabel := sendResp.TabID
	var awaitRec *awaitReceipt
	if opts.await != "" {
		untilStr := opts.await
		if untilStr == termSendFlagAuto {
			untilStr = "idle,waiting"
		}
		aResp, aerr := client.AwaitTerminal(ctx, gridclient.AwaitRequest{
			TabID:   targetLabel,
			Until:   untilStr,
			Timeout: opts.timeout,
		})
		if aerr != nil {
			return fail(aerr)
		}
		report = aResp.Report
		elapsed := time.Duration(aResp.ElapsedMs) * time.Millisecond
		rec := awaitObserverReceipt(report, targetLabel, elapsed)
		awaitRec = &rec
	}

	if opts.asJSON {
		sink.JSONResult(sendReceipt{
			Report: report,
			Target: targetLabel,
			Server: sendResp.PageID,
			Enter:  sendResp.Enter,
			Await:  awaitRec,
		})
		return nil
	}
	sink.Dataf("%s %s\n", report, targetLabel)
	return nil
}

// --- grid term await ---

func newTermAwaitCmd() *cobra.Command {
	var opts termAwaitOpts
	cmd := &cobra.Command{
		Use:   "await <tab_id|canonical_url> [--until <state>[,<state>]] [--file <path>] [--after-active] [--timeout <secs>] [--json]",
		Short: "Block until a terminal Tab reaches an agent state (or a file appears)",
		Long: "Block until a waitable signal fires on a Grid terminal Tab, then print a one-line report:\n" +
			"  <state>   agent state reached a state in --until (default idle)\n" +
			"  file      --file path appeared (OR-composed with the state signal)\n" +
			"  running   --timeout expired (exit 0; observer-only timeout)",
		Example: "  grid term await tab_7kf3m9x2qp4d\n" +
			"  grid term await tab_7kf3m9x2qp4d --until idle,waiting --timeout 120\n" +
			"  grid term await https://grid.example.org/tab_7kf3m9x2qp4d --after-active --json",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTermAwait(cmd, args, opts)
		},
	}
	cmd.Flags().StringVar(&opts.until, "until", tmux.AgentStateIdle.String(),
		"Comma-separated agent states to wake on (active|waiting|idle)")
	cmd.Flags().StringVar(&opts.file, "file", "",
		"Also wake when this path appears (OR-composed with the state signal)")
	cmd.Flags().BoolVar(&opts.afterActive, "after-active", false,
		"Require observing the active state before an --until state counts")
	cmd.Flags().IntVar(&opts.timeout, "timeout", termAwaitDefaultTimeoutSec,
		"Seconds before reporting running (0 = wait indefinitely)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runTermAwait(cmd *cobra.Command, args []string, opts termAwaitOpts) error {
	sink := newSink(cmd)
	fail := func(err error) error {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	if _, err := parseUntilStates(opts.until); err != nil {
		return fail(usageError(err))
	}
	if opts.timeout < 0 {
		return fail(usageError(errors.New("--timeout must be >= 0")))
	}
	tabID, client, err := resolveTermTargetAndClient(cmd, args[0])
	if err != nil {
		return fail(err)
	}

	resp, err := client.AwaitTerminal(cmdContext(cmd), gridclient.AwaitRequest{
		TabID:       tabID,
		Until:       opts.until,
		AfterActive: opts.afterActive,
		File:        opts.file,
		Timeout:     opts.timeout,
	})
	if err != nil {
		return fail(err)
	}

	if opts.asJSON {
		elapsed := time.Duration(resp.ElapsedMs) * time.Millisecond
		sink.JSONResult(awaitObserverReceipt(resp.Report, resp.TabID, elapsed))
		return nil
	}
	sink.Dataf("%s\n", resp.Report)
	return nil
}

// --- grid term capture ---

func newTermCaptureCmd() *cobra.Command {
	var opts termCaptureOpts
	cmd := &cobra.Command{
		Use:   "capture [<tab_id|canonical_url>] [-l <lines>] [--json | --raw] [--classify]",
		Short: "Capture a terminal Tab's scrollback with metadata",
		Long: "Capture the last N lines of a Grid terminal Tab's scrollback (default 50) as plain text.\n" +
			"With no target argument, infers the caller's own terminal Tab only when unambiguously " +
			"verified against the resolved host and Workspace; otherwise requires an explicit target.\n\n" +
			"--raw prints the captured text only. --json emits metadata inside the standard JSON envelope. " +
			"--classify scans the captured text for a pending prompt.",
		Example: "  grid term capture tab_7kf3m9x2qp4d\n" +
			"  grid term capture https://grid.example.org/tab_7kf3m9x2qp4d --lines 200\n" +
			"  grid term capture --raw\n" +
			"  grid term capture tab_7kf3m9x2qp4d --lines 20 --classify --json",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTermCapture(cmd, args, opts)
		},
	}
	cmd.Flags().IntVarP(&opts.lines, "lines", "l", 50,
		"Number of scrollback lines to capture")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Output as JSON with metadata")
	cmd.Flags().BoolVar(&opts.raw, "raw", false,
		"Output the captured text only")
	cmd.Flags().BoolVar(&opts.classify, "classify", false,
		"Classify the captured text for a pending prompt")
	cmd.MarkFlagsMutuallyExclusive("json", "raw")
	cmd.MarkFlagsMutuallyExclusive("classify", "raw")
	return cmd
}

func runTermCapture(cmd *cobra.Command, args []string, opts termCaptureOpts) error {
	sink := newSink(cmd)
	if opts.lines < 1 {
		return wrapGridClientErr(sink, opts.asJSON, usageError(fmt.Errorf("--lines must be >= 1")))
	}
	tabID, client, err := resolveTermCaptureTargetAndClient(cmd, args)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	resp, err := client.CaptureTerminal(cmdContext(cmd), gridclient.CaptureRequest{
		TabID:    tabID,
		Lines:    opts.lines,
		Classify: opts.classify,
	})
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	if opts.raw {
		sink.Dataf("%s", resp.Content)
		if resp.Content != "" && !strings.HasSuffix(resp.Content, "\n") {
			sink.Dataf("\n")
		}
		return nil
	}

	var questions *termCaptureQuestions
	if resp.Questions != nil {
		questions = &termCaptureQuestions{
			Indicator:   resp.Questions.Indicator,
			Snippet:     resp.Questions.Snippet,
			Reason:      resp.Questions.Reason,
			Input:       resp.Questions.Input,
			Highlighted: resp.Questions.Highlighted,
		}
	}

	var agentState *string
	if resp.Agent != nil && resp.Agent.State != "" {
		st := resp.Agent.State
		agentState = &st
	}

	if opts.asJSON {
		return sink.Envelope(termCaptureJSON{
			Pane:       resp.TabID,
			Lines:      resp.Lines,
			Content:    resp.Content,
			CWD:        resp.Cwd,
			AgentState: agentState,
			Questions:  questions,
		}, nil)
	}

	addr := resp.TabID
	if resp.CanonicalURL != "" {
		addr = resp.CanonicalURL
	}
	sink.Dataf("--- terminal %s ---\n", addr)
	var meta []string
	if resp.Cwd != "" {
		meta = append(meta, "cwd: "+resp.Cwd)
	}
	if agentState != nil {
		meta = append(meta, "agent: "+*agentState)
	}
	if len(meta) > 0 {
		sink.Dataf("%s\n", strings.Join(meta, " | "))
	}
	if resp.Questions != nil {
		sink.Dataf("%s\n", formatQuestionLine(gridclient.CaptureQuestionsToPromptScan(resp.Questions)))
	}
	sink.Dataf("---\n%s", resp.Content)
	if resp.Content != "" && !strings.HasSuffix(resp.Content, "\n") {
		sink.Dataf("\n")
	}
	return nil
}

// --- grid term kill ---

func newTermKillCmd() *cobra.Command {
	var opts termKillOpts
	cmd := &cobra.Command{
		Use:   "kill <tab_id|canonical_url> [--force] [--json]",
		Short: "Terminate a terminal Tab's live PTY, gated on active agent work",
		Long: "Terminate the live PTY of a Grid terminal Tab (preserving the Tab in its Page layout).\n" +
			"Terminals with active or waiting agents are refused unless --force is passed. " +
			"An explicit target is always required.",
		Example: "  grid term kill tab_7kf3m9x2qp4d\n" +
			"  grid term kill tab_7kf3m9x2qp4d --force",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTermKill(cmd, args[0], opts)
		},
	}
	cmd.Flags().BoolVar(&opts.force, "force", false,
		"Confirm terminating active or waiting agent work")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runTermKill(cmd *cobra.Command, target string, opts termKillOpts) error {
	sink := newSink(cmd)
	tabID, client, err := resolveTermTargetAndClient(cmd, target)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	resp, err := client.KillTerminal(cmdContext(cmd), gridclient.KillRequest{
		TabID:             tabID,
		Force:             opts.force,
		ConfirmActiveWork: opts.force,
	})
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	if opts.asJSON {
		sink.JSONResult(termKillReceipt{Report: resp.Report, Target: resp.TabID})
		return nil
	}
	sink.Dataf("%s %s\n", resp.Report, resp.TabID)
	return nil
}

// --- grid term list (alias panes) ---

func newTermListCmd() *cobra.Command {
	var (
		asJSON     bool
		pageFilter string
	)
	cmd := &cobra.Command{
		Use:     "list [--page <pg_id>] [--json]",
		Aliases: []string{"panes"},
		Short:   "List terminal Tabs on the host Workspace (or one Page)",
		Long: "Enumerate terminal Tabs (kind: terminal) on the resolved host Workspace with their " +
			"Page ID, Tab ID, live state, agent state, foreground command, working directory, and address.",
		Example: "  grid term list\n" +
			"  grid term list --page pg_3mx8k4qp9w2d --json\n" +
			"  grid term panes --json",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTermList(cmd, asJSON, pageFilter)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	cmd.Flags().StringVar(&pageFilter, "page", "", "Filter to one Page ID (pg_<12>)")
	return cmd
}

func runTermList(cmd *cobra.Command, asJSON bool, pageFilter string) error {
	sink := newSink(cmd)
	trimmedPage := strings.TrimSpace(pageFilter)
	if trimmedPage != "" {
		if err := gridv2.ValidatePageID(trimmedPage); err != nil {
			return wrapGridClientErr(sink, asJSON, usageError(err))
		}
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}

	terms, err := client.ListTerminals(cmdContext(cmd))
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}

	rows := make([]termListRow, 0, len(terms))
	for _, rt := range terms {
		if trimmedPage != "" && rt.Tab.PageID != trimmedPage {
			continue
		}
		var (
			state      = rt.State.String()
			cmdName    string
			cwd        string
			agentState *string
		)
		if rt.Terminal != nil {
			state = rt.Terminal.State.String()
			cwd = rt.Terminal.Cwd
			if rt.Terminal.ForegroundComm != "" {
				cmdName = rt.Terminal.ForegroundComm
			} else if len(rt.Terminal.Argv) > 0 {
				cmdName = rt.Terminal.Argv[0]
			}
			if rt.Terminal.Agent != nil && rt.Terminal.Agent.State != "" {
				st := rt.Terminal.Agent.State
				agentState = &st
			}
		}
		rows = append(rows, termListRow{
			PageID:       rt.Tab.PageID,
			TabID:        rt.Tab.ID,
			CanonicalURL: rt.Tab.CanonicalURL,
			Target:       rt.Tab.Address().Display(),
			State:        state,
			Title:        rt.Tab.Title,
			Command:      cmdName,
			CWD:          cwd,
			AgentState:   agentState,
		})
	}

	if asJSON {
		return sink.Envelope(rows, nil)
	}

	w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
	fmt.Fprintln(w, "PAGE\tTAB\tSTATE\tAGENT\tCOMMAND\tCWD\tADDRESS")
	for _, r := range rows {
		agent := "-"
		if r.AgentState != nil {
			agent = *r.AgentState
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.PageID, r.TabID, r.State, agent, r.Command, r.CWD, r.Target)
	}
	return w.Flush()
}

// --- grid term respawn ---

func newTermRespawnCmd() *cobra.Command {
	var (
		expectedRev int64
		opID        string
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:          "respawn <tab_id|canonical_url> [--json]",
		Short:        "Explicitly respawn a lost or exited terminal Tab preserving its ID and layout placement",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			tabID, client, err := resolveTermTargetAndClient(cmd, args[0])
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			rev, err := resolveWorkspaceRev(cmd, client, cmd.Flags().Changed("expected-rev"), expectedRev)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			resp, err := client.RespawnTab(cmdContext(cmd), tabID, gridv2.RespawnTabReq{
				ExpectedRev: rev,
				OpID:        opIDOrNew(opID),
			})
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if asJSON {
				return sink.Envelope(resp, nil)
			}
			sink.Dataf("respawned %s (rev %d)\n", resp.Tab.ID, resp.Workspace.Rev)
			return nil
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-rev", 0, "Expected Workspace revision (CAS)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Idempotency operation ID")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}
