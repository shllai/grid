package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"grid/internal/gridclient"
	"grid/internal/gridstore"
	"grid/internal/hosts"
	"grid/internal/mcp"

	"github.com/spf13/cobra"
)

var (
	muxGridEnvFn = func() (termID, sock string) {
		return strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID")), strings.TrimSpace(os.Getenv("GMUX_SOCKET"))
	}
	muxGridStoreFn = gridstore.OpenDefaultReadOnlyStore
)

func isGridMuxInvocation(cmd *cobra.Command, targets ...string) bool {
	if sf := cmd.Flags().Lookup("server"); sf != nil && sf.Changed {
		return false
	}
	if wf := cmd.Flags().Lookup("workspace"); wf != nil && wf.Changed {
		return true
	}
	for _, t := range targets {
		if strings.HasPrefix(t, gridstore.PrefixTab) ||
			strings.HasPrefix(t, gridstore.PrefixSurface) ||
			strings.HasPrefix(t, gridstore.PrefixResource) ||
			strings.Contains(t, "/"+gridstore.PrefixTab) ||
			strings.Contains(t, "/"+gridstore.PrefixSurface) ||
			strings.Contains(t, "/"+gridstore.PrefixResource) {
			return true
		}
	}
	if muxOriginalTMUXFn() == "" {
		if _, sock := muxGridEnvFn(); sock != "" {
			return true
		}
		// Standalone `grid mux panes` without -L or --host when default_host is set.
		if cmd != nil && cmd.Name() == "panes" && !cmd.Flags().Changed(hostFlagName) && !startedAsMCPToolChild && !mcp.IsToolChild(cmd.Context()) {
			if hPath, err := hostsPathFn(); err == nil {
				if hf, lerr := hosts.Load(hPath); lerr == nil && hf.DefaultHost != "" {
					return true
				}
			}
		}
	}
	return false
}

func resolveMuxGridTarget(target string) (string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		envTerm, envSock := muxGridEnvFn()
		if envTerm == "" || envSock == "" {
			return "", usageError(errors.New("target terminal is required (pass sfc_.../tab_.../res_..., or run inside a Grid terminal)"))
		}
		tid, err := strconv.ParseUint(envTerm, 10, 64)
		if err != nil || tid == 0 {
			return "", usageError(fmt.Errorf("invalid GMUX_TERMINAL_ID %q", envTerm))
		}
		store, err := muxGridStoreFn()
		if err != nil {
			return "", err
		}
		if store.IsReadOnly() {
			defer func() { _ = store.Close() }()
		}
		_, _, sfcPtr, found, err := store.ResolveTerminalOwner(tid)
		if err != nil {
			return "", err
		}
		if !found || sfcPtr == nil {
			return "", errors.New("current Grid terminal is not bound to a surface")
		}
		return sfcPtr.ID, nil
	}

	if _, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
		return "", usageError(errors.New("numeric terminal targets are not supported; pass a public Grid entity ID (sfc_..., res_..., or tab_...)"))
	}

	return trimmed, nil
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

	target, err := resolveMuxGridTarget(args[0])
	if err != nil {
		return fail(err)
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

	client, err := resolveGridClient(cmd)
	if err != nil {
		return fail(err)
	}

	ctx := cmdContext(cmd)
	sendResp, err := client.SendTerminal(ctx, gridclient.SendRequest{
		Target:  target,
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
	targetLabel := sendResp.Target
	var awaitRec *awaitReceipt
	if opts.await != "" {
		untilStr := opts.await
		if untilStr == sendFlagAuto {
			untilStr = "idle,waiting"
		}
		aResp, aerr := client.AwaitTerminal(ctx, gridclient.AwaitRequest{
			Target:  targetLabel,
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
			Server: sendResp.WorkspaceSlug,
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
	resolvedTarget, err := resolveMuxGridTarget(target)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	resp, err := client.CaptureTerminal(cmdContext(cmd), gridclient.CaptureRequest{
		Target:   resolvedTarget,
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

	if opts.asJSON {
		return sink.Envelope(muxCaptureJSON{
			Pane:               resp.Pane,
			Lines:              resp.Lines,
			Content:            resp.Content,
			CWD:                resp.CWD,
			AgentState:         resp.AgentState,
			AgentStateDuration: resp.AgentStateDuration,
			Questions:          questions,
		}, nil)
	}

	sink.Dataf("--- terminal %s ---\n", resp.Target)
	var meta []string
	if resp.CWD != "" {
		meta = append(meta, "cwd: "+resp.CWD)
	}
	if resp.AgentState != nil {
		a := "agent: " + *resp.AgentState
		if resp.AgentStateDuration != nil {
			a += " (" + *resp.AgentStateDuration + ")"
		}
		meta = append(meta, a)
	}
	if len(meta) > 0 {
		sink.Dataf("%s\n", strings.Join(meta, " | "))
	}
	if resp.Questions != nil {
		sink.Dataf("%s\n", formatQuestionLine(resp.Questions.ToPromptScan()))
	}
	sink.Dataf("---\n%s", resp.Content)
	if resp.Content != "" && !strings.HasSuffix(resp.Content, "\n") {
		sink.Dataf("\n")
	}
	return nil
}

func runMuxGridKill(cmd *cobra.Command, target string, opts muxKillOpts) error {
	sink := newSink(cmd)
	resolvedTarget, err := resolveMuxGridTarget(target)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	resp, err := client.KillTerminal(cmdContext(cmd), gridclient.KillRequest{
		Target: resolvedTarget,
		Force:  opts.force,
	})
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	if opts.asJSON {
		sink.JSONResult(muxKillReceipt{Report: resp.Report, Target: resp.Target})
		return nil
	}
	sink.Dataf("%s %s\n", resp.Report, resp.Target)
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
	resolvedTarget, err := resolveMuxGridTarget(args[0])
	if err != nil {
		return fail(err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return fail(err)
	}

	resp, err := client.AwaitTerminal(cmdContext(cmd), gridclient.AwaitRequest{
		Target:      resolvedTarget,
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
		sink.JSONResult(awaitObserverReceipt(resp.Report, resp.Target, []string{resp.Target}, elapsed, false))
		return nil
	}
	sink.Dataf("%s\n", resp.Report)
	return nil
}

type gridPanesRow struct {
	WorkspaceID        string  `json:"workspace_id,omitempty"`
	WorkspaceSlug      string  `json:"workspace_slug,omitempty"`
	TabID              string  `json:"tab_id,omitempty"`
	SurfaceID          string  `json:"surface_id,omitempty"`
	ResourceID         string  `json:"resource_id,omitempty"`
	Target             string  `json:"target,omitempty"`
	State              string  `json:"state"`
	Title              string  `json:"title,omitempty"`
	Command            string  `json:"command"`
	CWD                string  `json:"cwd"`
	AgentState         *string `json:"agent_state"`
	AgentStateDuration *string `json:"agent_state_duration"`
}

func runMuxGridPanes(cmd *cobra.Command, asJSON bool, workspace string) error {
	sink := newSink(cmd)
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}

	terms, err := client.ListTerminals(cmdContext(cmd), strings.TrimSpace(workspace))
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}

	rows := make([]gridPanesRow, 0, len(terms))
	for _, tm := range terms {
		rows = append(rows, gridPanesRow{
			WorkspaceID:        tm.WorkspaceID,
			WorkspaceSlug:      tm.WorkspaceSlug,
			TabID:              tm.TabID,
			SurfaceID:          tm.SurfaceID,
			ResourceID:         tm.ResourceID,
			Target:             tm.Target,
			State:              tm.State.String(),
			Title:              tm.Title,
			Command:            tm.Command,
			CWD:                tm.Cwd,
			AgentState:         tm.AgentState,
			AgentStateDuration: tm.AgentStateDuration,
		})
	}

	if asJSON {
		return sink.Envelope(rows, nil)
	}

	w := tabwriter.NewWriter(sink.data, 2, 8, 2, ' ', 0)
	fmt.Fprintln(w, "WORKSPACE\tTAB\tSURFACE\tSTATE\tAGENT\tCOMMAND\tCWD")
	for _, r := range rows {
		agent := "-"
		if r.AgentState != nil {
			agent = *r.AgentState
			if r.AgentStateDuration != nil {
				agent += " (" + *r.AgentStateDuration + ")"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.WorkspaceSlug, r.TabID, r.SurfaceID, r.State, agent, r.Command, r.CWD)
	}
	return w.Flush()
}
