package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"grid/internal/hosts"
	"grid/internal/mcp"
	"grid/internal/mcpclient"

	"github.com/spf13/cobra"
)

// The executor's marker applies only to its direct child, even when that child
// starts a long-lived daemon or tmux server.
var startedAsMCPToolChild = func() bool {
	_, marked := os.LookupEnv(mcp.ToolChildEnv)
	if marked {
		_ = os.Unsetenv(mcp.ToolChildEnv)
	}
	return marked
}()

func subcommandPath(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	root := cmd.Root()
	if cmd == root {
		return ""
	}
	return strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")
}

func commandHostValue(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	v, _ := cmd.Flags().GetString(hostFlagName)
	return v
}

func resolveCommandMCPHost(cmd *cobra.Command) (mcpHost, error) {
	supplied := cmd.Flags().Changed(hostFlagName)
	if supplied && (startedAsMCPToolChild || mcp.IsToolChild(cmd.Context())) {
		return mcpHost{}, usageError(errors.New("--host is not available inside an MCP tool call"))
	}
	return resolveMCPHost(cmd.Context(), commandHostValue(cmd), supplied)
}

func dispatchHost(cmd *cobra.Command, args []string) (dispatchErr error) {
	sink := newSink(cmd)
	jsonOutput, _ := cmd.Flags().GetBool("json")
	rawHost := commandHostValue(cmd)
	// Some local verbs suppress Cobra's diagnostics for their own RunE.
	if cmd.SilenceErrors && !jsonOutput {
		defer func() {
			if dispatchErr != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), cmd.ErrPrefix(), dispatchErr)
			}
		}()
	}
	host, err := resolveCommandMCPHost(cmd)
	if err != nil {
		return writeMCPError(sink, jsonOutput, mcpHostError(host, err))
	}
	baseRows, _ := mcp.InvocationRows(mcp.Table, mcp.Invocation{Cmd: cmd, Args: args, Stdin: cmd.InOrStdin()})
	if len(baseRows) == 0 {
		return writeMCPError(sink, jsonOutput, noHostTool(cmd, rawHost))
	}
	rewrittenArgs, restoreFlags, err := prepareHostDispatchTarget(cmd, args, host, rawHost)
	if err != nil {
		return writeMCPError(sink, jsonOutput, envelopeError{Code: envelopeCodeForErr(err), Message: err.Error()})
	}
	defer restoreFlags()
	rows, inv := mcp.InvocationRows(mcp.Table, mcp.Invocation{Cmd: cmd, Args: rewrittenArgs, Stdin: cmd.InOrStdin()})
	if len(rows) == 1 {
		row := rows[0]
		if reason := mcp.CallOnlyTools[row.Tool]; reason != "" {
			return writeMCPError(sink, jsonOutput, hostUsage(
				fmt.Sprintf("%s is not available over --host (%s)", row.Path, reason),
				"grid mcp call "+row.Tool+" --host "+rawHost))
		}
	}
	row, input, err := mcp.SelectInvocation(rows, inv)
	if err != nil {
		return writeMCPError(sink, jsonOutput, hostInvocationError(row, rawHost, err))
	}
	client := mcpclient.Client{Endpoint: host.endpoint, Version: displayVersion(), HTTPClient: effectiveHostsHTTPClient()}
	reply, err := client.CallTool(cmd.Context(), row.Tool, input)
	if err != nil {
		if headlessDoc, ok := headlessMCPDeniedError(cmd.Context(), host, rawHost); ok {
			return writeMCPError(sink, jsonOutput, headlessDoc)
		}
		return writeMCPError(sink, jsonOutput, mcpClientError(host, rawHost, err))
	}
	return writeHostResult(sink, jsonOutput, row.Result, reply)
}

func headlessMCPDeniedError(ctx context.Context, host mcpHost, rawHost string) (envelopeError, bool) {
	origin := strings.TrimSuffix(host.endpoint, mcp.HTTPRoutePath)
	if origin == "" {
		return envelopeError{}, false
	}
	info, _, err := hosts.Probe(ctx, effectiveHostsHTTPClient(), origin)
	if err != nil || info.Capabilities == nil || info.Capabilities.MCP {
		return envelopeError{}, false
	}
	label := host.hostName
	if label == "" {
		label = rawHost
	}
	if label == "" {
		label = origin
	}
	return envelopeError{
		Code:    envelopeCodeOperational,
		Message: fmt.Sprintf("host %s (%s) is running headless gridd with /mcp disabled (capabilities.mcp: false)", label, origin),
		Hint:    "use Grid API commands ('grid grid', 'grid mux panes', 'grid mux send <target>', 'grid riff') or run 'grid serve' on that host for MCP",
		Reason:  "mcp_disabled",
	}, true
}

func hostUsage(message, hint string) envelopeError {
	return envelopeError{Code: envelopeCodeUsage, Message: "--host: " + message, Hint: hint}
}

func noHostTool(cmd *cobra.Command, rawHost string) envelopeError {
	path := subcommandPath(cmd)
	if path == "" {
		path = cmd.CommandPath()
	}
	message := fmt.Sprintf("%q cannot run on another machine (no MCP tool runs it)", path)
	if cmd == cmd.Root() || path == "serve" {
		message += ". Set GRID_HOST / GRID_PORT to change where this daemon listens"
	}
	return hostUsage(message, "grid mcp tools --host "+rawHost)
}

func hostInvocationError(row mcp.Row, rawHost string, err error) envelopeError {
	if errors.Is(err, mcp.ErrInvocationServerRequired) {
		return hostUsage(row.Path+" "+err.Error(), "grid mux inventory --json --host "+rawHost)
	}
	message := err.Error()
	switch message {
	case `missing required argument "target"`, `missing required argument "window"`:
		message += " (another machine has no own pane or tab to default to)"
	}
	return hostUsage(message, "grid mcp tools "+row.Tool+" --host "+rawHost)
}

func writeHostResult(sink outputSink, jsonOutput bool, kind mcp.ResultKind, result mcpclient.Result) error {
	if kind == mcp.ResultText && !result.IsError {
		_, err := io.WriteString(sink.data, result.Text)
		return err
	}
	ok, value, doc := result.Envelope()
	if ok {
		return sink.Envelope(value, nil)
	}
	if kind == mcp.ResultText && strings.HasPrefix(result.Text, "exit 2: ") {
		doc.Code = envelopeCodeUsage
	}
	return writeMCPError(sink, jsonOutput, envelopeError(*doc))
}

func isGridHostAPICommand(cmd *cobra.Command, args []string) bool {
	path := subcommandPath(cmd)
	if path == "grid" || strings.HasPrefix(path, "grid ") || path == "riff" {
		return true
	}
	switch path {
	case "mux send", "mux capture", "mux kill", "mux await", "mux panes":
		return isGridMuxInvocation(cmd, args...)
	case "tab url":
		return len(args) == 1 && isGridV2TabURLTarget(strings.TrimSpace(args[0]))
	}
	if strings.HasPrefix(path, "plan ") {
		return path != "plan init" && path != "plan auth" && !strings.HasPrefix(path, "plan auth ")
	}
	if strings.HasPrefix(path, "operator autopilot ") || strings.HasPrefix(path, "operator track ") {
		return true
	}
	switch path {
	case "operator", "operator assign", "operator status", "operator check", "operator brief", "operator adopt", "operator wake", "operator request":
		return true
	}
	if path == "cron" || strings.HasPrefix(path, "cron ") {
		return true
	}
	return false
}

func localOnlyCommandReason(path string) string {
	switch path {
	case "serve":
		return "server lifecycle is local-only"
	case "desktop":
		return "desktop shell is local-only"
	case "update", "upgrade":
		return "binary update is local-only"
	case "doctor":
		return "host diagnostics are local-only"
	case "shell-init":
		return "shell integration is local-only"
	case "ports":
		return "port inspection is local-only"
	case "url":
		return "URL inspection is local-only"
	case "whoami":
		return "identity inspection is local-only"
	case "agent setup", "agent teardown":
		return "agent hook setup is local-only"
	case "mux init-conf", "mux reap", "mux upgrade-tmux", "reaper", "snapshot", "init-conf":
		return "tmux config and recovery are local-only"
	case "mcp":
		return "stdio MCP server is local-only (use 'grid mcp tools' or 'grid mcp call' with --host)"
	}
	for _, prefix := range []string{"daemon", "tailscale", "code-server", "openai-mcp", "telemetry", "hosts", "mux snapshot", "context"} {
		if path == prefix || strings.HasPrefix(path, prefix+" ") {
			return prefix + " operations are local-only"
		}
	}
	return ""
}

func installHostDispatch(cmd *cobra.Command) {
	path := subcommandPath(cmd)
	switch path {
	case "mcp tools", "mcp call", "agent hook", "agent-hook", "tmux-guard", "mux guard":
		return
	}
	if path == "grid" || strings.HasPrefix(path, "grid ") {
		return
	}
	// Raw argv belongs to the handler. Riff checks --host after its own parse.
	if cmd.Runnable() && !cmd.DisableFlagParsing {
		cmd.RunE = hostRun(cmd.RunE, cmd.Run)
	}
	if preRun := cmd.PersistentPreRunE; preRun != nil {
		cmd.PersistentPreRunE = func(leaf *cobra.Command, args []string) error {
			if leaf.Flags().Changed(hostFlagName) {
				return nil
			}
			return preRun(leaf, args)
		}
	}
	for _, child := range cmd.Commands() {
		installHostDispatch(child)
	}
}

func hostRun(
	runE func(*cobra.Command, []string) error,
	run func(*cobra.Command, []string),
) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed(hostFlagName) {
			if isGridHostAPICommand(cmd, args) {
				if runE != nil {
					return runE(cmd, args)
				}
				run(cmd, args)
				return nil
			}
			if reason := localOnlyCommandReason(subcommandPath(cmd)); reason != "" {
				sink := newSink(cmd)
				jsonOutput, _ := cmd.Flags().GetBool("json")
				return writeMCPError(sink, jsonOutput, hostUsage(
					fmt.Sprintf("%q is local-only (%s)", subcommandPath(cmd), reason),
					"run without --host on this machine"))
			}
			return dispatchHost(cmd, args)
		}
		if runE != nil {
			return runE(cmd, args)
		}
		run(cmd, args)
		return nil
	}
}
