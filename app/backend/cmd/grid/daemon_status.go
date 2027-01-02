package main

import (
	"fmt"
	"io"

	"grid/internal/config"
	"grid/internal/daemon"
	"grid/internal/daemon/autostart"
	"grid/internal/ports"

	"github.com/spf13/cobra"
)

// innerServePIDFn is the cmd-level seam over daemon.InnerServePID, so status
// tests drive the held-by-daemon classification without a live daemon pane.
var innerServePIDFn = daemon.InnerServePID

// Port-state enum values for the JSON output of `rk daemon status --json`.
const (
	portStateFree         = "free"
	portStateHeldByDaemon = "held-by-daemon"
	portStateHeldByOther  = "held-by-other"
	// portStateUnknown signals that the port-owner lookup itself failed
	// (e.g., neither lsof nor ss are available, or both errored). Surfaced
	// rather than collapsed into "free" so scripts consuming --json never
	// see an occupied port reported as available.
	portStateUnknown = "unknown"
)

// statusReport is the structured form emitted by `rk daemon status --json`.
type statusReport struct {
	Daemon statusDaemon `json:"daemon"`
	Port   statusPort   `json:"port"`
}

type statusDaemon struct {
	Running bool   `json:"running"`
	Mode    string `json:"mode,omitempty"`
	Manager string `json:"manager,omitempty"`
	Service string `json:"service,omitempty"`
	Active  string `json:"active,omitempty"`
	Socket  string `json:"socket,omitempty"`
	Session string `json:"session,omitempty"`
	Window  string `json:"window,omitempty"`
	Target  string `json:"target,omitempty"`
	PID     int    `json:"pid,omitempty"`
}

type statusPort struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	State         string `json:"state"`
	HolderPID     int    `json:"holder_pid,omitempty"`
	HolderCommand string `json:"holder_command,omitempty"`
	LookupError   string `json:"lookup_error,omitempty"`
}

func newDaemonStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show Grid server state and current port owner",
		Long: `Show Grid server state and current port owner. Read-only — no
SIGTERM, SIGKILL, or tmux mutation is issued.

Reports supervised gridd state (or legacy tmux daemon state when active)
and current port owner (free / held by the Grid daemon / held by another process).

For live host Workspace, Page, and Tab state, use 'grid workspace show' or 'grid term list'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOut, _ := cmd.Flags().GetBool("json")

			running := daemonIsRunningFn()
			var innerPID int
			if running {
				if pid, err := innerServePIDFn(); err == nil {
					innerPID = pid
				}
			}

			cfg := config.Load()
			owner, lookupErr := findPortOwnerFn(cmd.Context(), cfg.Host, cfg.Port)

			if !running {
				if b, supErr := superviseBackendFn(); supErr == nil {
					if st, stErr := b.Status(cmd.Context()); stErr == nil && st.Registered {
						supRunning := st.Active == autostart.SuperviseActiveRunning
						state := classifyDaemonPortState(supRunning, st.PID, owner, lookupErr)
						if jsonOut {
							return writeSupervisedStatusJSON(cmd, st, supRunning, cfg.Host, cfg.Port, state, owner, lookupErr)
						}
						writeSupervisedStatusText(cmd, st, supRunning, cfg.Host, cfg.Port, state, owner, lookupErr)
						return nil
					}
				}
			}

			state := classifyDaemonPortState(running, innerPID, owner, lookupErr)

			if jsonOut {
				return writeStatusJSON(cmd, running, innerPID, cfg.Host, cfg.Port, state, owner, lookupErr)
			}
			writeStatusText(cmd, running, innerPID, cfg.Host, cfg.Port, state, owner, lookupErr)
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "Emit a machine-readable JSON object inside the {\"ok\",\"result\"} envelope")
	return cmd
}

func classifyDaemonPortState(running bool, daemonPID int, owner *ports.PortOwner, lookupErr error) string {
	// Distinguish "no holder" from "we couldn't tell" — the latter must
	// not be reported as "free" because scripts (especially --json
	// consumers) would treat an occupied-but-opaque port as available.
	if lookupErr != nil {
		return portStateUnknown
	}
	if owner == nil {
		return portStateFree
	}
	if daemonPID > 0 && owner.PID == daemonPID {
		return portStateHeldByDaemon
	}
	if running && ownerIsDaemonFn(owner) {
		return portStateHeldByDaemon
	}
	return portStateHeldByOther
}

func writeSupervisedStatusJSON(cmd *cobra.Command, st autostart.SuperviseStatus, running bool, host string, port int, state string, owner *ports.PortOwner, lookupErr error) error {
	report := statusReport{
		Daemon: statusDaemon{
			Running: running,
			Mode:    "supervised",
			Manager: st.Manager,
			Service: st.Name,
			Active:  st.Active,
			PID:     st.PID,
		},
		Port: statusPort{Host: host, Port: port, State: state},
	}
	if owner != nil {
		report.Port.HolderPID = owner.PID
		report.Port.HolderCommand = owner.Command
	}
	if lookupErr != nil {
		report.Port.LookupError = lookupErr.Error()
	}
	return newSink(cmd).Envelope(report, nil)
}

func writeSupervisedStatusText(cmd *cobra.Command, st autostart.SuperviseStatus, running bool, host string, port int, state string, owner *ports.PortOwner, lookupErr error) {
	out := cmd.OutOrStdout()
	if running {
		fmt.Fprintf(out, "Daemon:    running (%s)\n", st.Summary())
	} else {
		fmt.Fprintf(out, "Daemon:    not running (%s)\n", st.Summary())
	}
	fmt.Fprintf(out, "  Manager: %s (%s)\n", st.Manager, st.Name)
	if st.PID > 0 {
		fmt.Fprintf(out, "  PID:     %d\n", st.PID)
	}
	if st.LogPath != "" {
		fmt.Fprintf(out, "  Logs:    %s\n", st.LogPath)
	}
	fmt.Fprintln(out)
	writePortStatusText(out, host, port, state, owner, lookupErr)
}

func writeStatusJSON(cmd *cobra.Command, running bool, innerPID int, host string, port int, state string, owner *ports.PortOwner, lookupErr error) error {
	report := statusReport{
		Daemon: statusDaemon{Running: running},
		Port:   statusPort{Host: host, Port: port, State: state},
	}
	if running {
		sock := daemon.ActiveServerSocket()
		sess := daemon.ActiveSessionName()
		report.Daemon.Socket = sock
		report.Daemon.Session = sess
		report.Daemon.Window = daemon.WindowName
		report.Daemon.Target = "=" + sess + ":=" + daemon.WindowName
		if innerPID > 0 {
			report.Daemon.PID = innerPID
		}
	}
	if owner != nil {
		report.Port.HolderPID = owner.PID
		report.Port.HolderCommand = owner.Command
	}
	if lookupErr != nil {
		report.Port.LookupError = lookupErr.Error()
	}

	return newSink(cmd).Envelope(report, nil)
}

func writeStatusText(cmd *cobra.Command, running bool, innerPID int, host string, port int, state string, owner *ports.PortOwner, lookupErr error) {
	out := cmd.OutOrStdout()
	sock := daemon.ActiveServerSocket()
	sess := daemon.ActiveSessionName()
	if running {
		fmt.Fprintln(out, "Daemon:    running")
		fmt.Fprintf(out, "  Socket:  %s\n", sock)
		fmt.Fprintf(out, "  Session: %s (window: %s)\n", sess, daemon.WindowName)
		fmt.Fprintf(out, "  Target:  =%s:=%s\n", sess, daemon.WindowName)
	} else {
		fmt.Fprintln(out, "Daemon:    not running")
		fmt.Fprintf(out, "  Socket:  %s (no live session)\n", sock)
	}
	fmt.Fprintln(out)
	writePortStatusText(out, host, port, state, owner, lookupErr)
}

func writePortStatusText(out io.Writer, host string, port int, state string, owner *ports.PortOwner, lookupErr error) {
	switch state {
	case portStateFree:
		fmt.Fprintf(out, "Port:      %s:%d — free\n", host, port)
	case portStateHeldByDaemon:
		fmt.Fprintf(out, "Port:      %s:%d — held by the Grid daemon (PID %d)\n", host, port, owner.PID)
	case portStateHeldByOther:
		cmdName := owner.Command
		if cmdName == "" {
			cmdName = "unknown"
		}
		fmt.Fprintf(out, "Port:      %s:%d — held by PID %d (%s, foreground)\n", host, port, owner.PID, cmdName)
		fmt.Fprintf(out, "           To reclaim: `grid daemon stop --force` or `kill %d`\n", owner.PID)
	case portStateUnknown:
		fmt.Fprintf(out, "Port:      %s:%d — unknown (lookup failed)\n", host, port)
		if lookupErr != nil {
			fmt.Fprintf(out, "           %s\n", lookupErr.Error())
		}
	}
}
