package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/mcp"

	"github.com/spf13/cobra"
)

var (
	muxGridEnvFn = func() (termID, sock string) {
		return strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID")), strings.TrimSpace(os.Getenv("GMUX_SOCKET"))
	}
	muxGridStoreFn = gridpages.OpenDefaultReadOnlyStore
)

func isGridMuxInvocation(cmd *cobra.Command, targets ...string) bool {
	if sf := cmd.Flags().Lookup("server"); sf != nil && sf.Changed {
		return false
	}
	if wf := cmd.Flags().Lookup("workspace"); wf != nil && wf.Changed {
		return true
	}
	for _, t := range targets {
		trimmed := strings.TrimSpace(t)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(trimmed, gridv2.PrefixTab) ||
			strings.HasPrefix(lower, "grid://") ||
			((strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")) &&
				(strings.Contains(trimmed, "/"+gridv2.PrefixTab) || strings.Contains(trimmed, "/_grid/"))) ||
			strings.HasPrefix(trimmed, "ws_") ||
			strings.HasPrefix(trimmed, "stk_") ||
			strings.HasPrefix(trimmed, "sfc_") ||
			strings.HasPrefix(trimmed, "res_") ||
			strings.HasPrefix(trimmed, "pane_") {
			return true
		}
	}
	if muxOriginalTMUXFn() == "" {
		if _, sock := muxGridEnvFn(); sock != "" {
			return true
		}
		if cmd != nil && cmd.Name() == "panes" && !cmd.Flags().Changed(hostFlagName) && !startedAsMCPToolChild && !mcp.IsToolChild(cmd.Context()) {
			if hPath, err := hostsPathFn(); err == nil {
				if hf, lerr := hosts.Load(hPath); lerr == nil && (hf.DefaultHost != "" || hf.LegacyDefaultName != "") {
					return true
				}
			}
		}
	}
	return false
}

func resolveMuxGridTargetAndClient(cmd *cobra.Command, target string) (string, *gridclient.Client, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		envTerm, envSock := muxGridEnvFn()
		if envTerm == "" || envSock == "" {
			return "", nil, usageError(errors.New("target terminal is required (pass tab_<12> or https://<fqdn>/tab_<12>, or run inside a Grid terminal)"))
		}
		tid, err := strconv.ParseUint(envTerm, 10, 64)
		if err != nil || tid == 0 {
			return "", nil, usageError(fmt.Errorf("invalid GMUX_TERMINAL_ID %q", envTerm))
		}
		store, err := muxGridStoreFn()
		if err != nil {
			return "", nil, err
		}
		if store.IsReadOnly() {
			defer func() { _ = store.Close() }()
		}
		_, _, tabPtr, found, err := store.ResolveTerminalOwner(context.Background(), tid)
		if err != nil {
			return "", nil, err
		}
		if !found || tabPtr == nil {
			return "", nil, errors.New("current Grid terminal is not bound to a Tab")
		}
		client, err := resolveGridClient(cmd)
		if err != nil {
			return "", nil, err
		}
		return tabPtr.ID, client, nil
	}

	if _, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
		return "", nil, usageError(errors.New("numeric terminal targets are not supported; pass a public tab_<12> ID or canonical HTTPS Tab URL"))
	}

	return resolveTabTargetAndClient(cmd, trimmed)
}

func runMuxGridSend(cmd *cobra.Command, args []string, opts muxSendOpts) error {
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
			if muxStdinFn != nil {
				in = muxStdinFn()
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
		if untilStr == sendFlagAuto {
			untilStr = "idle,waiting"
		}
		if _, uerr := parseUntilStates(untilStr); uerr != nil {
			return fail(usageError(uerr))
		}
	}

	tabID, client, err := resolveMuxGridTargetAndClient(cmd, args[0])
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
		if untilStr == sendFlagAuto {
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
		rec := awaitObserverReceipt(report, targetLabel, []string{targetLabel}, elapsed, false)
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

func runMuxGridCapture(cmd *cobra.Command, target string, opts muxCaptureOpts) error {
	sink := newSink(cmd)
	if opts.lines < 1 {
		return wrapGridClientErr(sink, opts.asJSON, usageError(fmt.Errorf("--lines must be >= 1")))
	}
	tabID, client, err := resolveMuxGridTargetAndClient(cmd, target)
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

	var questions *muxCaptureQuestions
	if resp.Questions != nil {
		questions = &muxCaptureQuestions{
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
		return sink.Envelope(muxCaptureJSON{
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

func runMuxGridKill(cmd *cobra.Command, target string, opts muxKillOpts) error {
	sink := newSink(cmd)
	tabID, client, err := resolveMuxGridTargetAndClient(cmd, target)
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
		sink.JSONResult(muxKillReceipt{Report: resp.Report, Target: resp.TabID})
		return nil
	}
	sink.Dataf("%s %s\n", resp.Report, resp.TabID)
	return nil
}

func runMuxGridAwait(cmd *cobra.Command, args []string, opts muxAwaitOpts) error {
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
	tabID, client, err := resolveMuxGridTargetAndClient(cmd, args[0])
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
		sink.JSONResult(awaitObserverReceipt(resp.Report, resp.TabID, []string{resp.TabID}, elapsed, false))
		return nil
	}
	sink.Dataf("%s\n", resp.Report)
	return nil
}

type gridPanesRow struct {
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

func runMuxGridPanes(cmd *cobra.Command, asJSON bool, pageFilter string) error {
	sink := newSink(cmd)
	if trimmed := strings.TrimSpace(pageFilter); trimmed != "" {
		if err := gridv2.ValidatePageID(trimmed); err != nil {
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

	rows := make([]gridPanesRow, 0, len(terms))
	for _, rt := range terms {
		if pageFilter != "" && rt.Tab.PageID != strings.TrimSpace(pageFilter) {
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
		rows = append(rows, gridPanesRow{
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
