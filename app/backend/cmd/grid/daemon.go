package main

import (
	"github.com/spf13/cobra"
)

func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the background Grid daemon (tmux-managed xk serve)",
		Long: `Manage the background Grid daemon — an xk serve instance running in a
dedicated rk-daemon tmux session. The daemon survives shell exits and SSH
disconnects; the foreground xk serve does not.

Subcommands:
  start      Start the daemon
  stop       Stop the daemon (and optionally reclaim the port)
  restart    Stop and start the daemon
  status     Show daemon state and current port owner
  run        Run a command in a managed job window (rk-jobs session)
  autostart  Start the daemon once at boot (on | off | status)
  supervise  Opt-in OS supervision for headless gridd (on | off | start | stop | restart | status | logs | diagnose)

See 'xk daemon <subcommand> --help' for flags on each.`,
	}
	cmd.AddCommand(
		newDaemonStartCmd(),
		newDaemonStopCmd(),
		newDaemonRestartCmd(),
		newDaemonStatusCmd(),
		newDaemonRunCmd(),
		newDaemonAutostartCmd(),
		newDaemonSuperviseCmd(),
	)
	return cmd
}
