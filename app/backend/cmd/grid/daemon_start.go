package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"

	"grid/internal/config"
	"grid/internal/daemon"
	"grid/internal/daemon/autostart"
	"grid/internal/ports"

	"github.com/spf13/cobra"
)

// Cmd-level seam vars over the port-owner machinery (internal/ports) and the
// daemon self-recognition predicate (internal/daemon), so tests stub at this
// layer without spawning lsof/ss or touching tmux — the package's established
// injection idiom.
var (
	findPortOwnerFn  = ports.FindPortOwner
	terminateOwnerFn = ports.TerminateOwner
	ownerIsDaemonFn  = daemon.OwnerIsDaemon
	daemonStartFn    = daemon.Start
	// daemonIsRunningFn backs the in-process already-running check that
	// precedes a launchd-spawned start.
	daemonIsRunningFn = daemon.IsRunning
	// startViaLaunchdFn runs the start through the one-off launchd job.
	startViaLaunchdFn = autostart.StartViaLaunchd
)

// viaLaunchdGOOS is the runtime.GOOS seam for --via-launchd's macOS gate.
var viaLaunchdGOOS = runtime.GOOS

const viaLaunchdFlag = "via-launchd"

// requireViaLaunchd fails fast, before any launchd or daemon work, when
// --via-launchd was asked for off macOS.
func requireViaLaunchd(cmd *cobra.Command) (bool, error) {
	if on, _ := cmd.Flags().GetBool(viaLaunchdFlag); !on {
		return false, nil
	}
	if viaLaunchdGOOS != "darwin" {
		return false, errors.New("--via-launchd is only available on macOS")
	}
	return true, nil
}

// startThroughLaunchd runs the launchd start job and relays that run's log
// output to w.
func startThroughLaunchd(cmd *cobra.Command, w io.Writer) error {
	out, err := startViaLaunchdFn(cmd.Context())
	if err != nil {
		return err
	}
	if out != "" {
		fmt.Fprintln(w, out)
	}
	return nil
}

// portInUseSubstring is the marker substring present in the daemon-package
// port-probe refusal error. The --force path uses it to decide whether the
// underlying Start() failure is the port-in-use mode (eligible for owner kill)
// or some other failure (return as-is).
const portInUseSubstring = "already serving on"

func newDaemonStartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the Grid server",
		Long: `Start the Grid server.

On supported hosts (Linux systemd, macOS launchd), 'grid daemon start'
installs (if not yet registered) and starts OS-supervised headless gridd
without disturbing detached gmuxd workspace engines.

When OS supervision is unavailable (for example, containers without systemd)
or a legacy tmux daemon session is already running, falls back to the tmux
daemon ('grid serve' inside grid-daemon).

With --force, if a non-daemon process holds the configured port, SIGTERMs it
(with graceful-then-forceful escalation) before starting. Refuses to
--force-kill the Grid server itself.

With --if-not-running, an already-running server exits 0 instead of failing.

With --via-launchd (macOS only), starts the legacy tmux daemon via a one-off
launchd job in your gui domain. Cannot be combined with --force.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			force, _ := cmd.Flags().GetBool("force")
			ifNotRunning, _ := cmd.Flags().GetBool("if-not-running")

			viaLaunchd, err := requireViaLaunchd(cmd)
			if err != nil {
				return err
			}
			if viaLaunchd {
				if daemonIsRunningFn() {
					if ifNotRunning {
						fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon already running")
						return nil
					}
					return daemon.ErrAlreadyRunning
				}
				return startThroughLaunchd(cmd, cmd.OutOrStdout())
			}

			if daemonIsRunningFn() {
				if ifNotRunning {
					fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon already running")
					return nil
				}
			} else if b, supErr := superviseBackendFn(); supErr == nil {
				if st, stErr := b.Status(cmd.Context()); stErr == nil {
					if st.Registered && st.Active == autostart.SuperviseActiveRunning {
						if ifNotRunning {
							fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon already running")
							return nil
						}
						return daemon.ErrAlreadyRunning
					}
					if force {
						cfg := config.Load()
						if _, recErr := reclaimNonDaemonPortOwner(cmd.Context(), cmd.OutOrStdout(), cfg, "daemon already running on port; refusing to --force-kill self"); recErr != nil {
							return recErr
						}
					}
					if st.Registered && !st.Stale {
						if err := b.Start(cmd.Context()); err != nil {
							return err
						}
						fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s)\n", st.Name)
						return nil
					}
					res, err := b.Install(cmd.Context(), autostart.SuperviseInstallOptions{Now: true})
					if err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s)\n", res.Name)
					writeAutostartHints(cmd.OutOrStdout(), res.Hints)
					return nil
				}
			}

			err = daemonStartFn()
			if ifNotRunning && errors.Is(err, daemon.ErrAlreadyRunning) {
				fmt.Fprintln(cmd.OutOrStdout(), "Grid daemon already running")
				return nil
			}
			if err == nil {
				fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s/%s/%s)\n",
					daemon.ActiveServerSocket(), daemon.ActiveSessionName(), daemon.WindowName)
				return nil
			}
			if !force || !isPortInUseErr(err) {
				return err
			}

			cfg := config.Load()
			reclaimed, recErr := reclaimNonDaemonPortOwner(cmd.Context(), cmd.OutOrStdout(), cfg, "daemon already running on port; refusing to --force-kill self")
			if recErr != nil {
				if strings.Contains(recErr.Error(), "owner lookup failed:") {
					return fmt.Errorf("%w (original: %v)", recErr, err)
				}
				return recErr
			}
			if !reclaimed {
				// Port appears free now — original Start() error is the source of truth.
				return err
			}

			if err := daemonStartFn(); err != nil {
				return fmt.Errorf("starting daemon after --force port reclaim: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Grid daemon started (%s/%s/%s)\n",
				daemon.ActiveServerSocket(), daemon.ActiveSessionName(), daemon.WindowName)
			return nil
		},
	}
	cmd.Flags().BoolP("force", "f", false, "SIGTERM a non-daemon port owner before starting")
	cmd.Flags().Bool("if-not-running", false, "Exit 0 when the daemon is already running instead of failing")
	cmd.Flags().Bool(viaLaunchdFlag, false, "Start through a one-off launchd job so the daemon gets its own resource coalition (macOS only)")
	cmd.MarkFlagsMutuallyExclusive("force", viaLaunchdFlag)
	return cmd
}

func reclaimNonDaemonPortOwner(ctx context.Context, out io.Writer, cfg config.Config, selfRefusalMsg string) (bool, error) {
	owner, lookupErr := findPortOwnerFn(ctx, cfg.Host, cfg.Port)
	if lookupErr != nil {
		return false, fmt.Errorf("port held but owner lookup failed: %w", lookupErr)
	}
	if owner == nil {
		return false, nil
	}
	if ownerIsDaemonFn(owner) {
		return false, errors.New(selfRefusalMsg)
	}
	if killErr := terminateOwnerFn(ctx, owner); killErr != nil {
		return false, fmt.Errorf("--force kill of PID %d (%s) failed: %w", owner.PID, owner.Command, killErr)
	}
	fmt.Fprintf(out, "Killed port owner: PID %d (%s)\n", owner.PID, owner.Command)
	return true, nil
}

// isPortInUseErr reports whether the daemon-package Start() error is the
// port-probe refusal mode (vs daemon-already-running, executable-resolve
// failure, etc).
func isPortInUseErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), portInUseSubstring)
}
