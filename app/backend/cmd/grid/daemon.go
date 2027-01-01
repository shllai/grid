package main

import (
	"github.com/spf13/cobra"
)

func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the background Grid server (OS-supervised gridd by default)",
		Long: `Manage the background Grid server. On supported hosts (Linux systemd,
macOS launchd), 'grid daemon' defaults to OS-supervised headless gridd
(gridd.service / ai.shll.grid.gridd). Each host runs one Workspace and one
lazy gmuxd terminal engine (grid-mux.service / ai.shll.grid.mux) in an
independent OS unit/job alongside optional sibling tmux services, so stopping,
crashing, or restarting gridd never terminates live agent terminals.

Subcommands:
  start      Start the server (installs/starts supervised gridd by default)
  stop       Stop the server without touching live gmuxd terminals
  restart    Restart the server without touching live gmuxd terminals
  status     Show server state and current port owner
  run        Run a command in a managed job window (grid-jobs session)
  autostart  Legacy tmux daemon boot registration (on | off | status)
  supervise  OS supervision for headless gridd (on | off | start | stop | restart | status | logs | diagnose)

See 'grid daemon <subcommand> --help' for flags on each.`,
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
