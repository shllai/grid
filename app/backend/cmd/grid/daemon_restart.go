package main

import (
	"fmt"

	"grid/internal/config"
	"grid/internal/daemon"
	"grid/internal/daemon/autostart"

	"github.com/spf13/cobra"
)

// daemonRestartFn is the seam for daemon.Restart so CLI tests can assert
// flags → options mapping without a live tmux server.
var daemonRestartFn = daemon.Restart

func newDaemonRestartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the Grid server",
		Long: `Restart the Grid server without terminating detached gmuxd workspace
engines or live agent terminals.

When OS-supervised gridd is registered (and neither --full, --via-launchd, nor
a legacy tmux daemon is active), restarts supervised gridd through the OS
service manager (refreshing stale registrations automatically).

Otherwise restarts the legacy tmux daemon (stopping any running instance then
starting a fresh one). With --force, SIGTERMs any non-daemon port holder
before starting. With --full, kills and recreates the entire legacy tmux
server (including sibling sessions). With --via-launchd (macOS only), starts
the legacy tmux daemon through a one-off launchd job.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			force, _ := cmd.Flags().GetBool("force")
			full, _ := cmd.Flags().GetBool("full")

			viaLaunchd, err := requireViaLaunchd(cmd)
			if err != nil {
				return err
			}
			if !full && !viaLaunchd && !daemonIsRunningFn() {
				if b, supErr := superviseBackendFn(); supErr == nil {
					if st, stErr := b.Status(cmd.Context()); stErr == nil && st.Registered {
						if force {
							cfg := config.Load()
							if _, recErr := reclaimNonDaemonPortOwner(cmd.Context(), cmd.OutOrStdout(), cfg, "daemon already running on port; refusing to --force-kill self"); recErr != nil {
								return recErr
							}
						}
						if st.Stale {
							res, err := b.Install(cmd.Context(), autostart.SuperviseInstallOptions{Now: true, NonInteractive: true})
							if err != nil {
								return err
							}
							fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s)\n", res.Name)
							writeAutostartHints(cmd.OutOrStdout(), res.Hints)
							return nil
						}
						if err := b.Restart(cmd.Context()); err != nil {
							return err
						}
						fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s)\n", st.Name)
						return nil
					}
				}
			}

			opts := daemon.RestartOptions{Force: force, Full: full}
			if viaLaunchd {
				opts.Start = func() error { return startThroughLaunchd(cmd, cmd.ErrOrStderr()) }
			}

			if err := daemonRestartFn(opts); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s/%s/%s)\n",
				daemon.ActiveServerSocket(), daemon.ActiveSessionName(), daemon.WindowName)
			return nil
		},
	}
	cmd.Flags().BoolP("force", "f", false, "SIGTERM a non-daemon port holder between stop and start")
	cmd.Flags().Bool(viaLaunchdFlag, false, "Start the new daemon through a one-off launchd job so it gets its own resource coalition (macOS only)")
	cmd.Flags().Bool("full", false, "Reset the legacy tmux daemon server itself (siblings included; tmux fallback only)")
	return cmd
}
