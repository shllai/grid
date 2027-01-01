package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"grid/internal/cron"
	"grid/internal/gridclient"

	"github.com/spf13/cobra"
)

// rk cron edit <id> — change one entry's schedule or policies in place,
// keeping its id and delivery-log history (the rm + add dance mints a new id
// and orphans the old entry's history). Each flag given REPLACES that field;
// omitted fields keep their values; at least one flag is required. The
// schedule flags are add's mutually-exclusive set via the shared
// cronScheduleFromFlags parser — zero schedule flags keeps the stored
// schedule, and --backoff --min/--max replaces the whole ladder (60s/30m
// defaults for the knob not given). --in/--at replace the schedule with a
// one-shot (re-arming one, or turning a repeating entry into one); the stored
// deliver policy is kept either way. Target and creator are immutable:
// --role/--session/--pane are deliberately not defined here (a retarget is a
// different entry — rm + add). The write goes through cron.Edit (the tick
// flock, the validated merge, and the `rescheduled` log line when the
// schedule or deliver policy changed — the anchor reset point). An unknown id
// exits non-zero with `no entry <id>` (the rm/mute/pin shape); flock
// contention surfaces cron.ErrEditContention's message, exit 1.

type cronEditOpts struct {
	every        time.Duration
	idleEvery    time.Duration
	backoff      bool
	cronExpr     string
	catchUp      string
	in           time.Duration
	at           string
	min          time.Duration
	max          time.Duration
	name         string
	deliver      string
	ifAbsent     string
	respawn      []string
	freshAfter   time.Duration
	wakeOn       string
	wakeScope    string
	wakeDebounce time.Duration
}

func newCronEditCmd() *cobra.Command {
	var opts cronEditOpts
	cmd := &cobra.Command{
		Use:   `edit <id> [--every <dur> | --idle-every <dur> | --backoff [--min <dur>] [--max <dur>] | --cron "<expr>" [--catch-up once] | --in <dur> | --at <time>] [--deliver <policy>] [--name <n>] [--if-absent <policy>] [--respawn <arg>…] [--fresh-after <dur>] [--wake-on <event>|none [--wake-scope <s>] [--wake-debounce <dur>]]`,
		Short: "Edit a cron entry's schedule or policies in place",
		Long: "Edit the cron entry with the given id in the resolved server's " +
			"intent file, keeping its id and delivery-log history. Each flag given " +
			"REPLACES that field; omitted fields keep their values; at least one " +
			"flag is required. The mutually exclusive schedule flags are " +
			"(--every, --idle-every, --backoff, --cron, --in, --at): pass none to keep the " +
			"stored schedule; --backoff --min/--max replaces the whole ladder " +
			"(60s/30m defaults for the knob not given). --in <dur> or --at <time> " +
			"replaces the schedule with a one-shot, re-arming one or turning a " +
			"repeating entry into one; the stored --deliver policy is kept, so " +
			"pass --deliver when-idle as well if the one-shot should wait for an " +
			"idle agent. A timed one-shot carries no --wake-on: clear it with --wake-on " +
			"none in the same edit. Create a plan-done subscription with add. To clear its wake, provide a replacement schedule or remove it with grid cron rm. A change to the schedule " +
			"or the deliver policy logs a `rescheduled` line — the anchor reset: " +
			"every/cron then count from the edit and a backoff streak restarts " +
			"from the target's idle epoch. Target and creator are immutable: " +
			"to retarget, add a new entry — a target change is a different entry. " +
			"Mute/pin have their own verbs. --respawn replaces the whole argv; " +
			"--fresh-after replaces the idle threshold (0 clears it). " +
			"--if-absent set to a non-respawn value clears the argv and idle threshold. --wake-on <event> " +
			"replaces the whole wake_on block (server/60s defaults for the knob " +
			"not given); --wake-on none (or off) clears it, and either form logs " +
			"no rescheduled line — wake_on carries no schedule anchor. Exits non-zero " +
			"with `no entry <id>` when the id is unknown.",
		Example: `  grid cron edit a3f9 --idle-every 3m
  grid cron edit a3f9 --deliver skip-if-busy
  grid cron edit a3f9 --backoff --min 2m --max 10m
  grid cron edit k7q2 --in 45m
  grid cron edit a3f9 --wake-on agent-state-change --wake-debounce 2m
  grid cron edit a3f9 --wake-on none
  grid cron edit a3f9 --name "morning digest"`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCronEdit(cmd, args[0], opts)
		},
	}

	f := cmd.Flags()
	f.DurationVar(&opts.every, "every", 0, "Replace the schedule with a fixed interval (Go duration, e.g. 1h, 90s)")
	f.DurationVar(&opts.idleEvery, "idle-every", 0, "Replace the schedule with a flat backoff ladder, min = max (fire every <dur> of agent quiet)")
	f.BoolVar(&opts.backoff, "backoff", false, "Replace the schedule with a backoff ladder (60s→30m by default; refine with --min/--max)")
	f.DurationVar(&opts.min, "min", time.Minute, "Backoff ladder minimum gap (with --backoff)")
	f.DurationVar(&opts.max, "max", 30*time.Minute, "Backoff ladder maximum gap (with --backoff)")
	f.StringVar(&opts.cronExpr, "cron", "", "Replace the schedule with a 5-field cron expression (daemon local time)")
	f.StringVar(&opts.catchUp, "catch-up", "", "With --cron: fire once late after a gap (only: once)")
	f.DurationVar(&opts.in, "in", 0, "Replace the schedule with a one-shot, this long from now (Go duration, e.g. 20m)")
	f.StringVar(&opts.at, "at", "", "Replace the schedule with a one-shot at this RFC 3339 time")
	f.StringVar(&opts.deliver, "deliver", "", "Replace the delivery policy: immediate|when-idle|skip-if-busy")
	f.StringVar(&opts.name, "name", "", "Replace the display name")
	f.StringVar(&opts.ifAbsent, "if-absent", "", "Replace the absent-target policy: skip|notify|respawn (a non-respawn value clears the argv and idle threshold)")
	f.StringArrayVar(&opts.respawn, "respawn", nil, "Replace the whole respawn argv (repeatable; requires --if-absent respawn)")
	f.DurationVar(&opts.freshAfter, "fresh-after", 0, "Replace the idle threshold for restarting a one-shot role target with a respawn command (0 clears it)")
	f.StringVar(&opts.wakeOn, "wake-on", "", "Replace the wake_on block with agent-state-change or clear it with none|off (use add for plan-done)")
	f.StringVar(&opts.wakeScope, "wake-scope", cron.WakeScopeServer, "Fingerprint scope for --wake-on (only: server)")
	f.DurationVar(&opts.wakeDebounce, "wake-debounce", cronWakeDebounceDefault, "Hold a --wake-on fire this long after the entry's own newest delivery")
	return cmd
}

func runCronEdit(cmd *cobra.Command, id string, opts cronEditOpts) error {
	flags := cmd.Flags()
	schedule, scheduleSet, err := cronScheduleFromFlags(cmd, cronScheduleFlags{
		every:     opts.every,
		idleEvery: opts.idleEvery,
		min:       opts.min,
		max:       opts.max,
		cronExpr:  opts.cronExpr,
		catchUp:   opts.catchUp,
		in:        opts.in,
		at:        opts.at,
	})
	if err != nil {
		return err
	}
	if flags.Changed("deliver") {
		if err := cronAddValidateEnum("--deliver", opts.deliver, cron.DeliverImmediate, cron.DeliverWhenIdle, cron.DeliverSkipIfBusy); err != nil {
			return err
		}
	}
	if flags.Changed("if-absent") {
		if err := cronAddValidateEnum("--if-absent", opts.ifAbsent, cron.IfAbsentSkip, cron.IfAbsentNotify, cron.IfAbsentRespawn); err != nil {
			return err
		}
	}
	wakeOn, err := cronWakeOnFromFlags(cmd, opts.wakeOn, opts.wakeScope, opts.wakeDebounce, true)
	if err != nil {
		return err
	}
	if flags.Changed("fresh-after") && opts.freshAfter < 0 {
		return usageError(fmt.Errorf("fresh_after must be positive — use --fresh-after 0 to clear it"))
	}
	edited := scheduleSet || flags.Changed("deliver") || flags.Changed("name") ||
		flags.Changed("if-absent") || flags.Changed("respawn") || flags.Changed("fresh-after") || flags.Changed("wake-on")
	if !edited {
		return usageError(fmt.Errorf("nothing to edit — pass a schedule flag, --deliver, --name, --if-absent, --respawn, --fresh-after, or --wake-on"))
	}

	slug, err := cronSlug(cmd)
	if err != nil {
		return err
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(newSink(cmd), false, err)
	}
	ctx := cmdContext(cmd)

	storedHasFreshAfter := false
	if listed, lerr := client.CronList(ctx, slug); lerr == nil {
		for _, item := range listed.Entries {
			if item.ID != id {
				continue
			}
			stored := cronWireToEntry(item)
			storedHasFreshAfter = stored.FreshAfter.Duration != 0
			merged := stored
			if scheduleSet {
				merged.Schedule = schedule
			}
			if flags.Changed("wake-on") {
				merged.WakeOn = wakeOn
			}
			if stored.IsPlanSubscription() && merged.Schedule.At == 0 && !scheduleSet && !merged.IsPlanSubscription() {
				return usageError(fmt.Errorf("a plan-done subscription needs its wake; pass a replacement schedule or use xk cron rm %s", id))
			}
			if err := cronOnceWakeOnUsage(merged.Schedule, merged.WakeOn != nil); err != nil {
				return err
			}
			break
		}
	}

	patch := map[string]any{"id": id}
	if scheduleSet {
		patch["schedule"] = gridclient.CronScheduleWire{
			Kind:     schedule.Kind,
			Interval: cronDurStr(schedule.Interval),
			Min:      cronDurStr(schedule.Min),
			Max:      cronDurStr(schedule.Max),
			Expr:     schedule.Expr,
			CatchUp:  schedule.CatchUp,
			At:       schedule.At,
		}
	}
	if flags.Changed("name") {
		patch["name"] = opts.name
	}
	if flags.Changed("deliver") {
		patch["deliver"] = opts.deliver
	}
	if flags.Changed("if-absent") {
		patch["ifAbsent"] = opts.ifAbsent
	}
	if flags.Changed("respawn") {
		r := opts.respawn
		if r == nil {
			r = []string{}
		}
		patch["respawn"] = r
	}
	if flags.Changed("fresh-after") {
		if opts.freshAfter <= 0 {
			patch["freshAfter"] = ""
		} else {
			patch["freshAfter"] = opts.freshAfter.String()
		}
	}
	if flags.Changed("wake-on") {
		if wakeOn == nil {
			patch["wakeOn"] = nil
		} else {
			patch["wakeOn"] = &gridclient.CronWakeOnWire{
				Event:    wakeOn.Event,
				Scope:    wakeOn.Scope,
				Group:    wakeOn.Group,
				Debounce: cronDurStr(wakeOn.Debounce),
			}
		}
	}

	updated, err := client.CronEdit(ctx, slug, patch)
	if err != nil {
		var ce *gridclient.ClientError
		if errors.As(err, &ce) {
			if ce.Kind == gridclient.ErrKindNotFound {
				return fmt.Errorf("no entry %s", id)
			}
			if ce.Kind == gridclient.ErrKindConflict && strings.Contains(ce.Message, "cron entries busy") {
				return cron.ErrEntriesBusy
			}
			if ce.Kind == gridclient.ErrKindValidation {
				if strings.Contains(ce.Message, cron.ErrRespawnWithoutPolicy.Error()) {
					return usageError(fmt.Errorf("--respawn only applies with --if-absent respawn"))
				}
				if storedHasFreshAfter && strings.Contains(ce.Message, "fresh_after") {
					return usageError(fmt.Errorf("%s — use --fresh-after 0 to clear it", ce.Message))
				}
			}
		}
		return wrapGridClientErr(newSink(cmd), false, err)
	}
	entry := cronWireToEntry(updated)
	newSink(cmd).Dataf("edited %s %s [%s -> %s]\n", entry.ID, entry.Name,
		cronScheduleSummary(entry), cronEntryTargetSummary(entry, slug))
	return nil
}
