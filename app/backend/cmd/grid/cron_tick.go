package main

import (
	"github.com/spf13/cobra"
)

func newCronTickCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tick",
		Short: "Run one cron evaluation sweep across every live server",
		Long: "Run one cron tick on the Grid server: load every live server's entry " +
			"file, evaluate due fires, record deliveries, and persist the wake cursors. " +
			"The sweep is flock-guarded and idempotent — safe to invoke repeatedly or " +
			"concurrently; a held lock exits 0 quietly. -L does not apply: the sweep " +
			"covers every live server.",
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCronTick(cmd)
		},
	}
}

func runCronTick(cmd *cobra.Command) error {
	if err := cronRejectInheritedServerFlag(cmd); err != nil {
		return err
	}
	sink := newSink(cmd)
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, false, err)
	}
	res, err := client.CronTick(cmdContext(cmd))
	if err != nil {
		return wrapGridClientErr(sink, false, err)
	}
	if res.Held {
		return nil
	}
	sink.Dataf("tick: %d servers swept, %d fires, %d diagnostics\n", res.Servers, res.Fires, len(res.Diags))
	return nil
}
