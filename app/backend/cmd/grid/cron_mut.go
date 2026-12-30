package main

import (
	"errors"
	"fmt"
	"time"

	"grid/internal/gridclient"

	"github.com/spf13/cobra"
)

func mapCronNotFoundErr(id string, err error) error {
	var ce *gridclient.ClientError
	if errors.As(err, &ce) && ce.Kind == gridclient.ErrKindNotFound {
		return fmt.Errorf("no entry %s", id)
	}
	return err
}

func newCronRmCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "rm <id>",
		Short: "Remove a cron entry by id",
		Long: "Remove the cron entry with the given id from the resolved server's " +
			"intent file via the Grid server. Exits non-zero when the id is unknown.",
		Example: `  grid cron rm a3f9`,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			slug, err := cronSlug(cmd)
			if err != nil {
				return err
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, asJSON, err)
			}
			if err := client.CronDelete(cmdContext(cmd), slug, args[0]); err != nil {
				return wrapGridClientErr(sink, asJSON, mapCronNotFoundErr(args[0], err))
			}
			if asJSON {
				sink.JSONResult(cronRmReceipt{ID: args[0], Removed: true})
				return nil
			}
			sink.Dataf("removed %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit the machine-readable envelope (exactly one JSON document on stdout)")
	return cmd
}

type cronRmReceipt struct {
	ID      string `json:"id"`
	Removed bool   `json:"removed"`
}

type cronMuteReceipt struct {
	ID    string `json:"id"`
	Muted bool   `json:"muted"`
	Until string `json:"until,omitempty"`
}

type cronMuteOpts struct {
	off    bool
	forDur time.Duration
	asJSON bool
}

func newCronMuteCmd() *cobra.Command {
	var opts cronMuteOpts
	cmd := &cobra.Command{
		Use:   "mute <id> [--for <dur>] [--off]",
		Short: "Mute a cron entry (skip its fires) — --for leases the mute, --off unmutes",
		Long: "Mute the cron entry with the given id: a muted entry never fires (the " +
			"evaluator skips it). --off unmutes. --for <dur> mutes until now+<dur> — " +
			"a lease, not a flag.",
		Example: `  grid cron mute a3f9
  grid cron mute a3f9 --for 30m
  grid cron mute a3f9 --off`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("for") {
				return runCronMuteLease(cmd, args[0], opts)
			}
			return runCronMuteFlag(cmd, args[0], opts)
		},
	}
	cmd.Flags().BoolVar(&opts.off, "off", false, "Unmute instead of mute")
	cmd.Flags().DurationVar(&opts.forDur, "for", 0, "Mute until now+<dur> (a self-expiring lease; positive Go duration; mutually exclusive with --off)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Emit the machine-readable envelope (exactly one JSON document on stdout)")
	return cmd
}

func newCronPinCmd() *cobra.Command {
	var off bool
	cmd := &cobra.Command{
		Use:     "pin <id> [--off]",
		Short:   "Pin a cron entry (exempt from orphan expiry) — --off unpins",
		Long:    "Pin the cron entry with the given id: a pinned entry is exempt from orphan expiry. --off unpins.",
		Example: `  grid cron pin a3f9`,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			slug, err := cronSlug(cmd)
			if err != nil {
				return err
			}
			client, err := resolveGridClient(cmd)
			if err != nil {
				return wrapGridClientErr(sink, false, err)
			}
			on := !off
			if err := client.CronPin(cmdContext(cmd), slug, args[0], on); err != nil {
				return wrapGridClientErr(sink, false, mapCronNotFoundErr(args[0], err))
			}
			if on {
				sink.Dataf("pinned %s\n", args[0])
			} else {
				sink.Dataf("unpinned %s\n", args[0])
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&off, "off", false, "Unpin instead of pin")
	return cmd
}

func runCronMuteFlag(cmd *cobra.Command, id string, opts cronMuteOpts) error {
	sink := newSink(cmd)
	slug, err := cronSlug(cmd)
	if err != nil {
		return err
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	on := !opts.off
	if _, err := client.CronMute(cmdContext(cmd), slug, id, on, ""); err != nil {
		return wrapGridClientErr(sink, opts.asJSON, mapCronNotFoundErr(id, err))
	}
	if opts.asJSON {
		sink.JSONResult(cronMuteReceipt{ID: id, Muted: on})
		return nil
	}
	if on {
		sink.Dataf("muted %s\n", id)
	} else {
		sink.Dataf("unmuted %s\n", id)
	}
	return nil
}

func runCronMuteLease(cmd *cobra.Command, id string, opts cronMuteOpts) error {
	sink := newSink(cmd)
	if opts.off {
		return usageError(fmt.Errorf("--for and --off are mutually exclusive"))
	}
	if opts.forDur <= 0 {
		return usageError(fmt.Errorf("--for must be a positive duration, got %s", opts.forDur))
	}
	slug, err := cronSlug(cmd)
	if err != nil {
		return err
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, err)
	}
	resp, err := client.CronMute(cmdContext(cmd), slug, id, true, opts.forDur.String())
	if err != nil {
		return wrapGridClientErr(sink, opts.asJSON, mapCronNotFoundErr(id, err))
	}
	until := resp.Until
	if resp.UntilUnix > 0 {
		until = time.Unix(resp.UntilUnix, 0).In(time.Local).Format(time.RFC3339)
	}
	if opts.asJSON {
		sink.JSONResult(cronMuteReceipt{ID: id, Muted: true, Until: until})
		return nil
	}
	sink.Dataf("muted %s until %s\n", id, until)
	return nil
}
