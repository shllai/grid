package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridclient"
	"grid/internal/gridstore"
	"grid/internal/hosts"
	"grid/internal/mcp"
	"grid/internal/promptscan"

	"github.com/spf13/cobra"
)

var (
	muxGridEnvFn = func() (termID, sock string) {
		return strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID")), strings.TrimSpace(os.Getenv("GMUX_SOCKET"))
	}
)

func muxMuxFlagValue(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	v, _ := cmd.Flags().GetString("mux")
	return strings.TrimSpace(v)
}

func muxExpectedIncarnationValue(cmd *cobra.Command) uint64 {
	if cmd == nil {
		return 0
	}
	v, _ := cmd.Flags().GetUint64("expected-incarnation")
	return v
}

func isGridMuxInvocation(cmd *cobra.Command, targets ...string) bool {
	if muxMuxFlagValue(cmd) != "" {
		return true
	}
	if sf := cmd.Flags().Lookup("server"); sf != nil && sf.Changed {
		return false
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

type muxGridTargetSpec struct {
	target string
	muxID  string
	termID uint64
}

func parseMuxGridTarget(cmd *cobra.Command, target string) (muxGridTargetSpec, error) {
	muxID := muxMuxFlagValue(cmd)
	envTerm, envSock := muxGridEnvFn()

	if muxID != "" {
		if err := gmux.ValidateMuxID(muxID); err != nil {
			return muxGridTargetSpec{}, usageError(err)
		}
	} else if envSock != "" {
		derived := filepath.Base(filepath.Dir(envSock))
		if err := gmux.ValidateMuxID(derived); err != nil {
			return muxGridTargetSpec{}, usageError(err)
		}
		muxID = derived
	}

	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		if envTerm == "" || muxID == "" {
			return muxGridTargetSpec{}, usageError(errors.New("target terminal is required (pass terminal id, sfc_.../tab_.../res_..., or run inside Gmux)"))
		}
		tid, err := strconv.ParseUint(envTerm, 10, 64)
		if err != nil || tid == 0 {
			return muxGridTargetSpec{}, usageError(fmt.Errorf("invalid GMUX_TERMINAL_ID %q", envTerm))
		}
		return muxGridTargetSpec{muxID: muxID, termID: tid}, nil
	}

	if tid, err := strconv.ParseUint(trimmed, 10, 64); err == nil && tid > 0 {
		if muxID == "" {
			return muxGridTargetSpec{}, usageError(errors.New("--mux <mux_id> or GMUX_SOCKET is required for numeric terminal ID"))
		}
		return muxGridTargetSpec{muxID: muxID, termID: tid}, nil
	}

	return muxGridTargetSpec{target: trimmed, muxID: muxID}, nil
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

	spec, err := parseMuxGridTarget(cmd, args[0])
	if err != nil {
		return fail(err)
	}
	expInc := muxExpectedIncarnationValue(cmd)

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
		Target:              spec.target,
		MuxID:               spec.muxID,
		TerminalID:          spec.termID,
		ExpectedIncarnation: expInc,
		Text:                text,
		Keys:                opts.keys,
		Raw:                 opts.raw,
		NoEnter:             opts.noEnter,
		Answer:              opts.answer,
		Force:               opts.force,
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
			Target:              spec.target,
			MuxID:               sendResp.MuxID,
			TerminalID:          sendResp.TerminalID,
			ExpectedIncarnation: sendResp.Incarnation,
			Until:               untilStr,
			Timeout:             opts.timeout,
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
			Server: sendResp.MuxID,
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
	spec, err := parseMuxGridTarget(cmd, target)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	resp, err := client.CaptureTerminal(cmdContext(cmd), gridclient.CaptureRequest{
		Target:              spec.target,
		MuxID:               spec.muxID,
		TerminalID:          spec.termID,
		ExpectedIncarnation: muxExpectedIncarnationValue(cmd),
		Lines:               opts.lines,
		Classify:            opts.classify,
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

	sink.Dataf("--- terminal %s (mux %s) ---\n", resp.Pane, resp.MuxID)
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
	if questions != nil {
		q := promptscan.Result{Indicator: questions.Indicator, Snippet: questions.Snippet}
		if questions.Reason != nil {
			q.Reason = *questions.Reason
		}
		sink.Dataf("%s\n", formatQuestionLine(q))
	}
	sink.Dataf("---\n%s", resp.Content)
	if resp.Content != "" && !strings.HasSuffix(resp.Content, "\n") {
		sink.Dataf("\n")
	}
	return nil
}

func runMuxGridKill(cmd *cobra.Command, target string, opts muxKillOpts) error {
	sink := newSink(cmd)
	spec, err := parseMuxGridTarget(cmd, target)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}

	resp, err := client.KillTerminal(cmdContext(cmd), gridclient.KillRequest{
		Target:              spec.target,
		MuxID:               spec.muxID,
		TerminalID:          spec.termID,
		ExpectedIncarnation: muxExpectedIncarnationValue(cmd),
		Force:               opts.force,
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
	spec, err := parseMuxGridTarget(cmd, args[0])
	if err != nil {
		return fail(err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return fail(err)
	}

	resp, err := client.AwaitTerminal(cmdContext(cmd), gridclient.AwaitRequest{
		Target:              spec.target,
		MuxID:               spec.muxID,
		TerminalID:          spec.termID,
		ExpectedIncarnation: muxExpectedIncarnationValue(cmd),
		Until:               opts.until,
		AfterActive:         opts.afterActive,
		File:                opts.file,
		Timeout:             opts.timeout,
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

func runMuxGridPanes(cmd *cobra.Command, asJSON bool) error {
	sink := newSink(cmd)
	muxID := muxMuxFlagValue(cmd)
	if muxID != "" {
		if err := gmux.ValidateMuxID(muxID); err != nil {
			return wrapGridClientErr(sink, asJSON, usageError(err))
		}
	} else {
		_, envSock := muxGridEnvFn()
		if envSock != "" {
			muxID = filepath.Base(filepath.Dir(envSock))
			if err := gmux.ValidateMuxID(muxID); err != nil {
				return wrapGridClientErr(sink, asJSON, usageError(err))
			}
		}
	}

	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}

	terms, err := client.ListTerminals(cmdContext(cmd), muxID, "")
	if err != nil {
		return wrapGridClientErr(sink, asJSON, err)
	}

	rows := make([]muxPanesRow, 0, len(terms))
	for _, tm := range terms {
		rows = append(rows, muxPanesRow{
			Session:            tm.MuxID,
			WindowID:           tm.State.String(),
			WindowName:         tm.Title,
			Pane:               strconv.FormatUint(tm.TerminalID, 10),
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
	fmt.Fprintln(w, "MUX\tTERMINAL\tSTATE\tAGENT\tCOMMAND\tCWD")
	for _, r := range rows {
		agent := "-"
		if r.AgentState != nil {
			agent = *r.AgentState
			if r.AgentStateDuration != nil {
				agent += " (" + *r.AgentStateDuration + ")"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Session, r.Pane, r.WindowID, agent, r.Command, r.CWD)
	}
	return w.Flush()
}
