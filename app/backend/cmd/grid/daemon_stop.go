package main

import (
	"errors"
	"fmt"

	"grid/internal/config"
	"grid/internal/daemon"
	"grid/internal/daemon/autostart"

	"github.com/spf13/cobra"
)

func newDaemonStopCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the Grid server",
		Long: `Stop the Grid server without terminating detached gmuxd workspace engines
or sibling tmux sessions.

When OS-supervised gridd is registered (and no legacy tmux daemon is running),
stops supervised gridd through the OS service manager. Otherwise stops the
legacy tmux daemon if running, or prints "Grid daemon not running".

With --force, after stopping the server (if running) probes the port and
SIGTERMs any non-daemon holder (with graceful-then-forceful escalation).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			force, _ := cmd.Flags().GetBool("force")

			wasRunning := daemonIsRunningFn()
			if wasRunning {
				if err := daemon.Stop(); err != nil {
					return fmt.Errorf("stopping daemon: %w", err)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon stopped")
			} else if b, supErr := superviseBackendFn(); supErr == nil {
				if st, stErr := b.Status(cmd.Context()); stErr == nil && st.Registered {
					supRunning := st.Active == autostart.SuperviseActiveRunning || st.Active == autostart.SuperviseActiveActivating
					if supRunning {
						if err := b.Stop(cmd.Context()); err != nil {
							return fmt.Errorf("stopping supervised gridd: %w", err)
						}
						fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon stopped (%s; live gmuxd engines untouched)\n", st.Name)
					} else if !force {
						fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon not running")
						return nil
					}
					if !force {
						return nil
					}
					wasRunning = supRunning
				}
			}
			if !force {
				if !wasRunning {
					fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon not running")
				}
				return nil
			}

			cfg := config.Load()
			// --force's contract is "ensure the port is free at exit", so a lookup
			// failure must be surfaced rather than treated as "no holder" — silently
			// declaring success when we couldn't actually check would defeat the
			// purpose of the flag.
			owner, lookupErr := findPortOwnerFn(cmd.Context(), cfg.Host, cfg.Port)
			if lookupErr != nil {
				return fmt.Errorf("port-owner lookup failed during --force: %w", lookupErr)
			}
			if owner == nil {
				return nil
			}
			if ownerIsDaemonFn(owner) {
				return errors.New("port still held by what appears to be our daemon; manual investigation needed")
			}
			if err := terminateOwnerFn(cmd.Context(), owner); err != nil {
				return fmt.Errorf("--force kill of PID %d (%s) failed: %w", owner.PID, owner.Command, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Killed port owner: PID %d (%s)\n", owner.PID, owner.Command)
			return nil
		},
	}
	cmd.Flags().BoolP("force", "f", false, "SIGTERM any non-daemon port holder after stopping")
	return cmd
}
