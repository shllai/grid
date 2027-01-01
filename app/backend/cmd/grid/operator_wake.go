package main

import (
	"errors"

	"grid/internal/gridclient"
	"grid/internal/operator"

	"github.com/spf13/cobra"
)

func newOperatorWakeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wake [-L <server>] [--reason <text>] [--json]",
		Short: "Make the operator look at a server now, through the loop",
		Long: `Ask the server's operator loop to look at its tracked items on the next cron
tick. This is the door to make the operator look: it writes a one-line marker
the tick consumes, and the loop fires with that reason like any other check
(the check, then a run only when something changed). It never runs a check
itself — a bare 'grid operator check' outside the loop consumes the changes it
reports without a run ever seeing them, so do not use it to make the operator
look.

A second wake before the tick keeps only the newest reason. The marker waits
while the loop entry is muted or a run is in flight, and while the server is
not running; it fires when the loop is next free. No daemon is needed to write
it, and the server's liveness is not checked.

The reason is one line of text (at most 120 characters, no control characters)
recorded on the loop's log line and run, e.g. note or pr:owner/repo#12:merged.

Flags:
  -L, --server    workspace scope to wake (default: host-wide _rk-host)
  --reason        why the operator should look (default: manual)
  --json          machine-readable envelope on stdout

Examples:
  grid operator wake
  grid operator wake -L work --reason "new note on pr-41"
  grid operator wake -L work --json

Exit codes:
  0  wake marker written
  1  operational failure (cron state directory not writable)
  2  usage error (bad server name, bad reason, extra arguments)`,
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE:         runOperatorWake,
	}
	f := cmd.Flags()
	f.StringP("server", "L", "", "workspace scope to wake (default: host-wide _rk-host)")
	f.String("reason", "", "why the operator should look, one line of at most 120 characters (default: manual)")
	f.Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")
	return cmd
}

// wakeReceipt is the --json result.
type wakeReceipt struct {
	Server string `json:"server"`
	Reason string `json:"reason"`
}

func runOperatorWake(cmd *cobra.Command, args []string) error {
	asJSON, _ := cmd.Flags().GetBool("json")
	sink := newSink(cmd)
	fail := func(err error) error {
		var ce *gridclient.ClientError
		if errors.As(err, &ce) {
			return wrapGridClientErr(sink, asJSON, err)
		}
		if asJSON {
			return sink.Envelope(nil, err)
		}
		return err
	}

	server, explicit, err := operatorOptionalWorkspace(cmd)
	if err != nil {
		return fail(err)
	}
	if !explicit {
		server = operator.HostScope
	}
	rawReason, _ := cmd.Flags().GetString("reason")
	reason, err := operator.NormalizeWakeReason(rawReason)
	if err != nil {
		return fail(usageError(err))
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return fail(err)
	}
	resp, err := client.OperatorWake(operatorTrackContext(cmd), server, reason)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		return sink.Envelope(wakeReceipt{Server: resp.Server, Reason: resp.Reason}, nil)
	}
	sink.Dataf("wake queued for %s: %s\n", resp.Server, resp.Reason)
	return nil
}
