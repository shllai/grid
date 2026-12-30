package main

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"

	"grid/internal/daemon/autostart"

	"github.com/spf13/cobra"
)

var superviseGOOS = runtime.GOOS

var superviseBackendFn = func() (autostart.SupervisorBackend, error) {
	return autostart.SupervisorFor(superviseGOOS)
}

var superviseDiagnoseFn = func(ctx context.Context, opts autostart.DiagnoseOptions) (autostart.DiagnoseReport, error) {
	return autostart.DiagnoseHost(ctx, opts)
}

type superviseActionResult struct {
	Action string                    `json:"action"`
	Status autostart.SuperviseStatus `json:"status"`
}

type superviseLogsResult struct {
	Name    string `json:"name"`
	Lines   int    `json:"lines"`
	LogPath string `json:"log_path,omitempty"`
	Logs    string `json:"logs"`
}

func newDaemonSuperviseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "supervise",
		Short: "Opt-in OS supervision for headless gridd (systemd on Linux, launchd on macOS)",
		Long: `Manage opt-in OS-native supervision for the foreground headless server (gridd).
Unlike 'grid daemon' (which runs 'grid serve' inside a tmux session),
'grid daemon supervise' runs gridd directly under systemd (Linux, with
lingering and Restart=on-failure backoff) or launchd (macOS LaunchAgent with
KeepAlive on crash and ThrottleInterval).

Per-workspace gmuxd terminal engines and sibling tmux services run in
independent OS units/jobs so stopping, crashing, or restarting gridd never
terminates live agent terminals.

Subcommands:
  on        Install and enable supervised gridd (--now starts immediately)
  off       Remove supervised gridd registration (--stop also stops gridd)
  start     Start supervised gridd
  stop      Intentionally stop supervised gridd without respawning or killing terminals
  restart   Restart supervised gridd without killing live terminals
  status    Show offline-capable server + gmuxd engine summary
  logs      Show recent gridd supervisor/server logs
  diagnose  Run full offline host diagnostics (server loss vs real engine loss)

Off by default (opt-in).`,
	}

	onCmd := &cobra.Command{
		Use:   "on",
		Short: "Install and enable OS supervision for gridd",
		Long: `Install and enable the per-user OS supervision registration for gridd.
On Linux, verifies login-shell gmuxd reachability, writes gridd.service with
Restart=on-failure + KillMode=process, enables it, and ensures lingering
(rolling back cleanly on failure). On macOS, writes and enables a LaunchAgent
(login only, not boot). With --now, also starts gridd immediately (refusing
if the legacy tmux daemon holds the port).`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			now, _ := cmd.Flags().GetBool("now")
			return runSuperviseBackendVerb(cmd, func(ctx context.Context, b autostart.SupervisorBackend) (autostart.SuperviseResult, error) {
				return b.Install(ctx, autostart.SuperviseInstallOptions{Now: now})
			}, writeSuperviseInstallText)
		},
	}
	onCmd.Flags().Bool("now", false, "Also start supervised gridd immediately")

	offCmd := &cobra.Command{
		Use:   "off",
		Short: "Remove OS supervision registration for gridd",
		Long: `Unregister and remove the managed gridd unit or LaunchAgent. Leaves any
running gridd process running unless --stop is passed, never disables
lingering, and never touches live gmuxd engines or sibling tmux sessions.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			stop, _ := cmd.Flags().GetBool("stop")
			return runSuperviseBackendVerb(cmd, func(ctx context.Context, b autostart.SupervisorBackend) (autostart.SuperviseResult, error) {
				return b.Uninstall(ctx, autostart.SuperviseUninstallOptions{Stop: stop})
			}, writeSuperviseUninstallText)
		},
	}
	offCmd.Flags().Bool("stop", false, "Also stop the supervised gridd server")

	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Start registered supervised gridd",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSuperviseActionVerb(cmd, "start", func(ctx context.Context, b autostart.SupervisorBackend) error {
				return b.Start(ctx)
			})
		},
	}

	stopCmd := &cobra.Command{
		Use:   "stop",
		Short: "Intentionally stop supervised gridd (keeps live terminals running)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSuperviseActionVerb(cmd, "stop", func(ctx context.Context, b autostart.SupervisorBackend) error {
				return b.Stop(ctx)
			})
		},
	}

	restartCmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart supervised gridd (keeps live terminals running)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSuperviseActionVerb(cmd, "restart", func(ctx context.Context, b autostart.SupervisorBackend) error {
				return b.Restart(ctx)
			})
		},
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show offline-capable supervised server and gmuxd engine status",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSuperviseDiagnoseVerb(cmd, false)
		},
	}

	logsCmd := &cobra.Command{
		Use:   "logs",
		Short: "Show recent gridd logs",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			lines, _ := cmd.Flags().GetInt("lines")
			return runSuperviseBackendVerb(cmd, func(ctx context.Context, b autostart.SupervisorBackend) (superviseLogsResult, error) {
				logs, err := b.Logs(ctx, lines)
				if err != nil {
					return superviseLogsResult{}, err
				}
				st, _ := b.Status(ctx)
				return superviseLogsResult{
					Name:    st.Name,
					Lines:   lines,
					LogPath: st.LogPath,
					Logs:    logs,
				}, nil
			}, writeSuperviseLogsText)
		},
	}
	logsCmd.Flags().Int("lines", autostart.DefaultSuperviseLogLines, "Number of recent log lines to show")

	diagnoseCmd := &cobra.Command{
		Use:   "diagnose",
		Short: "Run full offline diagnostics (distinguish server loss vs real engine loss)",
		Long: `Inspect OS supervision, port ownership, state.db (read-only), live gmuxd
sockets over HMXP, sibling tmux sessions, and bounded gridd logs completely
offline without requiring gridd to be running.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSuperviseDiagnoseVerb(cmd, true)
		},
	}

	for _, c := range []*cobra.Command{onCmd, offCmd, startCmd, stopCmd, restartCmd, statusCmd, logsCmd, diagnoseCmd} {
		c.Flags().Bool("json", false, "Emit a machine-readable JSON object inside the {\"ok\",\"result\"} envelope")
		cmd.AddCommand(c)
	}
	return cmd
}

func runSuperviseBackendVerb[T any](cmd *cobra.Command, verb func(context.Context, autostart.SupervisorBackend) (T, error), text func(io.Writer, T)) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	sink := newSink(cmd)

	b, err := superviseBackendFn()
	if err == nil {
		var out T
		out, err = verb(cmd.Context(), b)
		if err == nil {
			if jsonOut {
				return sink.Envelope(out, nil)
			}
			text(cmd.OutOrStdout(), out)
			return nil
		}
	}
	if jsonOut {
		return sink.Envelope(nil, err)
	}
	return err
}

func runSuperviseActionVerb(cmd *cobra.Command, action string, fn func(context.Context, autostart.SupervisorBackend) error) error {
	return runSuperviseBackendVerb(cmd, func(ctx context.Context, b autostart.SupervisorBackend) (superviseActionResult, error) {
		if err := fn(ctx, b); err != nil {
			return superviseActionResult{}, err
		}
		st, _ := b.Status(ctx)
		return superviseActionResult{Action: action, Status: st}, nil
	}, writeSuperviseActionText)
}

func runSuperviseDiagnoseVerb(cmd *cobra.Command, full bool) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	sink := newSink(cmd)

	var sup autostart.SupervisorBackend
	if b, err := superviseBackendFn(); err == nil {
		sup = b
	}
	rep, err := superviseDiagnoseFn(cmd.Context(), autostart.DiagnoseOptions{
		GOOS:       superviseGOOS,
		Supervisor: sup,
	})
	if err != nil {
		if jsonOut {
			return sink.Envelope(nil, err)
		}
		return err
	}
	if jsonOut {
		return sink.Envelope(rep, nil)
	}
	if full {
		writeSuperviseDiagnoseText(cmd.OutOrStdout(), rep)
	} else {
		writeSuperviseStatusText(cmd.OutOrStdout(), rep)
	}
	return nil
}

func writeSuperviseInstallText(out io.Writer, r autostart.SuperviseResult) {
	if r.Changed {
		fmt.Fprintf(out, "Supervision on: %s (%s)\n", r.Name, r.Path)
	} else {
		fmt.Fprintf(out, "Supervision already on: %s (%s)\n", r.Name, r.Path)
	}
	if r.Started {
		fmt.Fprintln(out, "gridd start requested through the OS service manager.")
	}
	writeAutostartHints(out, r.Hints)
}

func writeSuperviseUninstallText(out io.Writer, r autostart.SuperviseResult) {
	if r.Changed {
		fmt.Fprintf(out, "Supervision off: removed %s (%s)\n", r.Name, r.Path)
	} else {
		fmt.Fprintf(out, "Supervision already off: %s\n", r.Name)
	}
	if r.Stopped {
		fmt.Fprintln(out, "Stopped supervised gridd (live gmuxd engines untouched).")
	} else {
		fmt.Fprintln(out, "Any running gridd is left running; live gmuxd engines untouched.")
	}
	writeAutostartHints(out, r.Hints)
}

func writeSuperviseActionText(out io.Writer, r superviseActionResult) {
	label := r.Status.Name
	if label == "" {
		label = "gridd"
	}
	fmt.Fprintf(out, "Supervision %s: %s (%s)\n", r.Action, label, r.Status.Summary())
}

func writeSuperviseLogsText(out io.Writer, r superviseLogsResult) {
	if strings.TrimSpace(r.Logs) == "" {
		if r.LogPath != "" {
			fmt.Fprintf(out, "(no logs recorded yet; log path: %s)\n", r.LogPath)
			return
		}
		fmt.Fprintln(out, "(no logs recorded yet)")
		return
	}
	fmt.Fprint(out, r.Logs)
	if !strings.HasSuffix(r.Logs, "\n") {
		fmt.Fprintln(out)
	}
}

func writeSuperviseStatusText(out io.Writer, rep autostart.DiagnoseReport) {
	if rep.Server.Supervisor != nil {
		s := rep.Server.Supervisor
		fmt.Fprintf(out, "Supervision: %s\n", s.Summary())
		fmt.Fprintf(out, "  Manager:   %s (%s)\n", s.Manager, s.Name)
		file := s.Path
		if !s.Registered {
			file += " (absent)"
		} else if s.Stale {
			file += " (stale)"
		}
		fmt.Fprintf(out, "  File:      %s\n", file)
		if s.PID > 0 {
			fmt.Fprintf(out, "  PID:       %d (restarts: %d)\n", s.PID, s.RestartCount)
		}
		if s.Linger != nil {
			linger := "off"
			if *s.Linger {
				linger = "on"
			}
			fmt.Fprintf(out, "  Linger:    %s\n", linger)
		}
		if s.LogPath != "" {
			fmt.Fprintf(out, "  Logs:      %s\n", s.LogPath)
		}
		writeAutostartHints(out, s.Hints)
	} else {
		fmt.Fprintf(out, "Supervision: unavailable (%s)\n", rep.Server.SupervisorError)
	}
	fmt.Fprintf(out, "Verdict:     %s — %s\n", rep.Classification, rep.Summary)
	fmt.Fprintf(out, "Engines:     %d total\n", len(rep.Engines))
	for _, e := range rep.Engines {
		wsLabel := e.MuxID
		if e.WorkspaceSlug != "" {
			wsLabel = fmt.Sprintf("%s (%s)", e.WorkspaceSlug, e.MuxID)
		}
		fmt.Fprintf(out, "  - %s: %s (pid=%d, mode=%s, terminals=%d)\n", wsLabel, e.Status, e.PID, e.SpawnMode, len(e.Terminals))
	}
	if rep.RecoveryHint != "" {
		fmt.Fprintf(out, "Hint: %s\n", rep.RecoveryHint)
	}
}

func writeSuperviseDiagnoseText(out io.Writer, rep autostart.DiagnoseReport) {
	fmt.Fprintf(out, "Classification: %s\n", rep.Classification)
	fmt.Fprintf(out, "Summary:        %s\n", rep.Summary)
	if rep.RecoveryHint != "" {
		fmt.Fprintf(out, "Recovery:       %s\n", rep.RecoveryHint)
	}
	fmt.Fprintf(out, "Store:          %s", rep.StoreState)
	if rep.HostID != "" {
		fmt.Fprintf(out, " (host_id=%s)", rep.HostID)
	}
	if rep.StoreError != "" {
		fmt.Fprintf(out, " — %s", rep.StoreError)
	}
	fmt.Fprintln(out)

	fmt.Fprintf(out, "Server:         running=%v http_healthy=%v addr=%s:%d mode=%s",
		rep.Server.Running, rep.Server.HTTPHealthy, rep.Server.Host, rep.Server.Port, rep.Server.ServerMode)
	if rep.Server.LegacyTmuxRunning {
		fmt.Fprintf(out, " legacy_tmux=%s", rep.Server.LegacyTmuxSession)
	}
	fmt.Fprintln(out)
	if rep.Server.PortOwner != nil {
		fmt.Fprintf(out, "Port owner:     pid=%d cmd=%s (%s)\n", rep.Server.PortOwner.PID, rep.Server.PortOwner.Command, rep.Server.PortOwner.Source)
	}
	if rep.Server.Supervisor != nil {
		s := rep.Server.Supervisor
		fmt.Fprintf(out, "Supervisor:     %s [%s %s pid=%d restarts=%d]\n", s.Summary(), s.Manager, s.Name, s.PID, s.RestartCount)
	}

	fmt.Fprintf(out, "Engines (%d):\n", len(rep.Engines))
	for _, e := range rep.Engines {
		fmt.Fprintf(out, "  %s (ws=%s): status=%s pid=%d mode=%s unit=%s sock=%v\n",
			e.MuxID, e.WorkspaceSlug, e.Status, e.PID, e.SpawnMode, e.Unit, e.SocketPresent)
		if e.Error != "" {
			fmt.Fprintf(out, "    error: %s\n", e.Error)
		}
		for _, t := range e.Terminals {
			var sp, fp uint32
			if t.ShellPID != nil {
				sp = *t.ShellPID
			}
			if t.ForegroundPID != nil {
				fp = *t.ForegroundPID
			}
			comm := ""
			if t.ForegroundComm != nil {
				comm = *t.ForegroundComm
			}
			fmt.Fprintf(out, "    terminal %d#%d: state=%s shell_pid=%d fg_pid=%d fg_comm=%q cwd=%s\n",
				t.TerminalID, t.Incarnation, t.State, sp, fp, comm, t.Cwd)
		}
	}

	if len(rep.Siblings) > 0 {
		fmt.Fprintln(out, "Siblings:")
		for _, sib := range rep.Siblings {
			state := "absent"
			if sib.Present {
				state = "running"
			}
			if sib.Detail != "" {
				fmt.Fprintf(out, "  - %s: %s (%s)\n", sib.Name, state, sib.Detail)
			} else {
				fmt.Fprintf(out, "  - %s: %s\n", sib.Name, state)
			}
		}
	}

	if strings.TrimSpace(rep.Server.LogTail) != "" {
		fmt.Fprintf(out, "Log tail (%s):\n%s", rep.Server.LogPath, rep.Server.LogTail)
		if !strings.HasSuffix(rep.Server.LogTail, "\n") {
			fmt.Fprintln(out)
		}
	}
}
