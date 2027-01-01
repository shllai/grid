package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"grid/internal/daemon"
	"grid/internal/gridclient"
	"grid/internal/operator"
	"grid/internal/validate"

	"github.com/spf13/cobra"
)

// rk operator track — the CLI door onto the operator's tracked-item ledger
// (internal/operator): a thin flag-to-library layer. The library owns the
// schema, timestamps, caps, and the locked atomic write; this file only parses
// flags, resolves the per-server state file, and maps errors onto the exit
// classes (usage → 2, everything else → 1).

const (
	// operatorTrackStdinCap bounds the note text read from stdin; the
	// library's own rune cap rejects anything shorter than this that is still
	// too long.
	operatorTrackStdinCap = 64 << 10
	// operatorTrackStdinMarker is the note text that means "read stdin".
	operatorTrackStdinMarker = "-"
)

// operatorTrackReceipt is the --json success document of the mutation verbs.
type operatorTrackReceipt struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode,omitempty"`
}

func newOperatorTrackCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "track",
		Short: "Manage the operator's tracked items",
		Long: `Manage the operator's tracked items — the unified host-level state.yaml
holding attempts and ad-hoc watches under the Grid state home; every verb
writes atomically under a lock, so the operator chat, scheduled runs, and the
daemon can write concurrently.

Verbs: add, update, observe, rm, list, show, note, pause, resume. list and show
are pure reads. All verbs take -L/--server to scope workspace items.`,
		Example: `  grid operator track add pr-1234 --kind github-pr --scope '{"pr":1234}' --argv gh --argv pr --argv view --argv 1234 --fields state
  grid operator track note pr-1234 "waiting on the design review" --by chat
  grid operator track list --json`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}

	addCmd := &cobra.Command{
		Use:   "add <id> --kind <kind> [flags]",
		Short: "Add a tracked item (the kind fills its defaults; flags override)",
		Long: `Add a tracked watch item. The kind fills its defaults; flags override them.

Kinds: pane, github-pr, shell, note. Each kind allows exactly its default probe
mode. A shell item needs --argv, --fields, and --done-when. A github-pr item
builds its probe from scope.pr (and the repo named by scope.repo). A pane item
seeds the pinned scope keys, accepts the pane flags, requires a workspace (-L),
and records the pane's shell pid. A note item takes --text (and --by) and starts
with that one note. Retired kinds (linear, slack, task) are rejected per D2.

--mode is removed. Queue merge modes belong to grid operator autopilot queue;
passing --mode here is a usage error pointing at that verb.

--scope accepts any JSON object and merges its keys. scope.memo remains a
free-form object for your own facts, merged per member when supplied on update;
a null member deletes it and null clears the map. Nothing in rk reads memo for a
decision. Autopilot engine intent is not stored in watch scope.

Flags:
  --kind          item kind: pane, github-pr, shell, note (required)
  --probe         probe mode (each kind allows only its default)
  --argv          shell probe argv token (repeatable; never a shell string)
  --fields        comma-separated probe fields compared against and stored into last
  --check-every   probe cadence (floor 1m; default 5m for shell; null for pane/none)
  --done-when     done predicate: path ==|!= json-scalar clauses joined by ' and '
  --then          prose the run executes when done or changed fires
  --scope         scope metadata as a JSON object (merged on update)
  --text, --by    note kind only: the first note's text and author (user, run, chat)
  --mode          removed; use grid operator autopilot queue
  pane flags      --pane --repo --session --branch --stage --agent --stop-stage --spawned-by --change
  -L, --server    tmux workspace (required for kind pane; optional for host-wide watches)
  --json          machine-readable envelope on stdout

Examples:
  grid operator track add n1 --kind note --text "remember X"
  grid operator track add pr-1234 --kind github-pr --scope '{"pr":1234}' --argv gh --argv pr --argv view --argv 1234 --fields state,mergedAt
  grid operator track add w1 --kind pane --pane %5 --change 260101-ab12-x --repo /src/app --branch feat
  grid operator track add w2 --kind pane --pane %6 --scope '{"memo":{"why":"waiting on design"}}'

Exit codes:
  0  added
  1  operational failure (state file busy or unreadable)
  2  usage error (unknown kind or flag, duplicate id, invalid value)`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         runOperatorTrackAdd,
	}

	updateCmd := &cobra.Command{
		Use:   "update <id> [flags]",
		Short: "Change a tracked watch's cadence, predicate, then, or scope",
		Long: `Change a tracked watch. Only the flags given change; --scope merges per key and a
changed scope.pane re-records the pane's shell pid. Notes are append-only: use
grid operator track note. Use pause and resume to flip paused.

--scope accepts any JSON object. Keys merge into the item's scope; a null value
stores null. scope.memo must be a JSON object (or null to clear it), merges per
member, and deletes a member set to null.

Flags:
  --check-every   probe cadence (floor 1m; null for pane/none items)
  --done-when     done predicate (empty string clears it)
  --then          prose to run when done or changed fires (empty string clears it)
  --scope         scope as a JSON object (merged per key)
  -L, --server    workspace override for pane_pid lookup (optional; defaults to watch's stored workspace)
  --json          machine-readable envelope on stdout

Examples:
  grid operator track update pr-1234 --check-every 10m
  grid operator track update w1 --scope '{"pane":"%9"}'
  grid operator track update w1 --scope '{"memo":{"why":"waiting on design"}}'

Exit codes:
  0  updated
  1  operational failure (no such item, state file busy or unreadable)
  2  usage error (no flag given or invalid value)`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         runOperatorTrackUpdate,
	}

	observeCmd := &cobra.Command{
		Use:   "observe <id> (--json <object> | --error <message>) [--seen <id>...]",
		Short: "Record a probe result or failure for a tracked item",
		Long: `Record one probe outcome. --json stores the observed object per the item's probe
fields (dotted paths; an absent field stores null) and bumps unchanged or resets
it. --error counts a failure; the third consecutive failure pauses the item.
Exactly one of --json and --error is required. Here --json is the observed
object, not an output switch.

Flags:
  --json          observed fields as a JSON object
  --error         probe failure message
  --seen          handled item id to append to seen (repeatable; capped at 200, oldest pruned)
  -L, --server    optional workspace context (state.yaml is host-level)

Examples:
  grid operator track observe pr-1234 --json '{"state":"OPEN","mergeable":"MERGEABLE"}'
  grid operator track observe pr-1234 --error "gh: HTTP 502"

Exit codes:
  0  recorded
  1  operational failure (no such item, state file busy or unreadable)
  2  usage error (neither or both of --json and --error, invalid JSON)`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         runOperatorTrackObserve,
	}

	rmCmd := &cobra.Command{
		Use:   "rm <id> [--json]",
		Short: "Remove a tracked item and its notes",
		Long: `Remove a tracked watch. Its notes go with it. The branch_map is untouched.

Use grid operator autopilot rm to remove an unspawned autopilot attempt.

Flags:
  -L, --server    optional workspace context (state.yaml is host-level)
  --json          machine-readable envelope on stdout

Examples:
  grid operator track rm pr-1234

Exit codes:
  0  removed
  1  operational failure (no such item, state file busy or unreadable)
  2  usage error`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         runOperatorTrackRm,
	}

	listCmd := &cobra.Command{
		Use:   "list [--kind <kind>] [--json]",
		Short: "List tracked items (id · kind · state · checked age · next)",
		Long: `List tracked items (attempts and watches), one line each: id · kind · state ·
checked age · next. A pure read: it never writes and never converts. States:
done, paused, pending, live, watching, watching-pr. --json prints the full
items, including notes.

Flags:
  --kind          filter to one kind
  -L, --server    filter to one workspace (default: host-wide across all workspaces)
  --json          machine-readable envelope on stdout (the full items array)

Examples:
  grid operator track list
  grid operator track list --kind pane --json

Exit codes:
  0  listed (an absent state file lists nothing)
  1  operational failure (state file unreadable)
  2  usage error (unknown kind)`,
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE:         runOperatorTrackList,
	}

	showCmd := &cobra.Command{
		Use:   "show <id> [--json]",
		Short: "Show one tracked item with all its notes",
		Long: `Show one tracked item: its list line (id · kind · state · checked age · next),
then its fields and every note, uncapped. A pure read like list: it never
writes and never converts. --json prints the single full item, including all
its notes.

Flags:
  -L, --server    optional workspace context (state.yaml is host-level)
  --json          machine-readable envelope on stdout (the full item)

Examples:
  grid operator track show pr-913
  grid operator track show w1 --json -L work

Exit codes:
  0  shown
  1  operational failure (no such item, an absent state file included; state file unreadable)
  2  usage error (missing or extra argument, invalid -L)`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         runOperatorTrackShow,
	}

	noteCmd := &cobra.Command{
		Use:   "note <id> <text> [--by user|run|chat]",
		Short: "Append a note to a tracked item",
		Long: `Append a note to a tracked item. Notes are append-only: at most 50 are kept per
item (the oldest are pruned) and each is at most 1000 characters (longer text is
an error, never truncated). The timestamp is set by the binary. A <text> of -
reads the note from stdin.

Flags:
  --by            note author: user (default), run, or chat
  -L, --server    optional workspace context (state.yaml is host-level)
  --json          machine-readable envelope on stdout

Examples:
  grid operator track note pr-1234 "waiting on the design review"
  echo "long note" | grid operator track note pr-1234 - --by run

Exit codes:
  0  appended
  1  operational failure (no such item, state file busy or unreadable)
  2  usage error (empty or over-length text, unknown --by)`,
		Args:         usageArgs(cobra.ExactArgs(2)),
		SilenceUsage: true,
		RunE:         runOperatorTrackNote,
	}

	pauseCmd := &cobra.Command{
		Use:   "pause <id> [--json]",
		Short: "Pause a tracked item",
		Long: `Set paused on a tracked item; its probes stop until it is resumed.

Flags:
  -L, --server    optional workspace context (state.yaml is host-level)
  --json          machine-readable envelope on stdout

Examples:
  grid operator track pause pr-1234

Exit codes:
  0  paused
  1  operational failure (no such item, state file busy or unreadable)
  2  usage error`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         func(cmd *cobra.Command, args []string) error { return runOperatorTrackPause(cmd, args[0], true) },
	}

	resumeCmd := &cobra.Command{
		Use:   "resume <id> [--json]",
		Short: "Resume a paused tracked item and zero its failure count",
		Long: `Clear paused on a tracked item and zero its consecutive-failure count.

Flags:
  -L, --server    optional workspace context (state.yaml is host-level)
  --json          machine-readable envelope on stdout

Examples:
  grid operator track resume pr-1234

Exit codes:
  0  resumed
  1  operational failure (no such item, state file busy or unreadable)
  2  usage error`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE:         func(cmd *cobra.Command, args []string) error { return runOperatorTrackPause(cmd, args[0], false) },
	}

	// Flag help carries no backticks — pflag consumes a backtick-quoted span as
	// a metavar name (the mux new --ephemeral defect).
	cmd.PersistentFlags().StringP("server", "L", "", "tmux workspace to filter or scope (default: host-wide; required for kind pane outside a workspace)")

	f := addCmd.Flags()
	f.String("kind", "", "item kind: pane, github-pr, shell, note (required)")
	f.String("probe", "", "probe mode (each kind allows only its default)")
	f.StringArray("argv", nil, "shell probe argv token (repeatable; never a shell string)")
	f.StringSlice("fields", nil, "comma-separated probe fields compared against and stored into last")
	f.String("check-every", "", "probe cadence (floor 1m; default 5m for shell; null for pane/none)")
	f.String("done-when", "", "done predicate: path ==|!= json-scalar clauses joined by ' and '")
	f.String("then", "", "prose the run executes when done or changed fires")
	f.String("scope", "", "scope metadata as a JSON object")
	f.String("text", "", "note kind only: the first note's text")
	f.String("by", "", "note kind only: the first note's author (user, run, chat; default user)")
	f.String("mode", "", "removed; use grid operator autopilot queue")
	for _, name := range operator.PaneSugarFlags() {
		f.String(name, "", "pane scope shortcut")
	}
	f.Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")

	f = updateCmd.Flags()
	f.String("check-every", "", "probe cadence (floor 1m; null for pane/none items)")
	f.String("done-when", "", "done predicate (empty string clears it)")
	f.String("then", "", "prose to run when done or changed fires (empty string clears it)")
	f.String("scope", "", "scope as a JSON object (merged per key)")
	f.Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")

	f = observeCmd.Flags()
	f.String("json", "", "observed fields as a JSON object")
	f.String("error", "", "probe failure message (counts a failure; the third consecutive one pauses the item)")
	f.StringArray("seen", nil, "handled item id to append to seen (repeatable; capped at 200, oldest pruned)")

	rmCmd.Flags().Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")
	pauseCmd.Flags().Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")
	resumeCmd.Flags().Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")

	f = listCmd.Flags()
	f.String("kind", "", "filter to one kind")
	f.Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")

	showCmd.Flags().Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")

	f = noteCmd.Flags()
	f.String("by", operator.ByUser, "note author: user, run, or chat")
	f.Bool("json", false, "emit the machine-readable envelope (exactly one JSON document on stdout)")

	cmd.AddCommand(addCmd, updateCmd, observeCmd, rmCmd, listCmd, showCmd, noteCmd, pauseCmd, resumeCmd)
	return cmd
}

// operatorOptionalWorkspace returns (ws, true, nil) when -L/--server was
// explicitly given (validated via ValidateServerName), else ("", false, nil).
func operatorOptionalWorkspace(cmd *cobra.Command) (string, bool, error) {
	f := cmd.Flags()
	raw, _ := f.GetString("server")
	if !f.Changed("server") && raw == "" {
		return "", false, nil
	}
	if msg := validate.ValidateServerName(raw); msg != "" {
		return "", false, usageError(errors.New(msg))
	}
	return raw, true, nil
}

// operatorWorkspaceOrCaller resolves a concrete non-daemon workspace: explicit
// -L when given, else the caller's server from $TMUX when inside a regular
// workspace pane, else a usage error asking for -L <workspace>.
func operatorWorkspaceOrCaller(cmd *cobra.Command) (string, error) {
	ws, explicit, err := operatorOptionalWorkspace(cmd)
	if err != nil {
		return "", err
	}
	daemonSock := daemon.ActiveServerSocket()
	if explicit {
		if ws == daemonSock {
			return "", usageError(fmt.Errorf("%s is the system server; pass -L <workspace> to select a target workspace", daemonSock))
		}
		return ws, nil
	}
	rawTMUX := operatorOriginalTMUXFor(operatorTrackContext(cmd))
	if rawTMUX != "" {
		caller := cliServerLabel(rawTMUX)
		if caller != "" && caller != daemonSock {
			return caller, nil
		}
	}
	return "", usageError(errors.New("pass -L <workspace> to select a target workspace"))
}

// operatorServer resolves an explicit -L/--server (validated; a bad name is a
// usage error), else the caller's own server from $TMUX.
func operatorServer(cmd *cobra.Command) (string, error) {
	ws, explicit, err := operatorOptionalWorkspace(cmd)
	if err != nil {
		return "", err
	}
	if explicit {
		return ws, nil
	}
	return cliServerLabel(operatorOriginalTMUXFor(operatorTrackContext(cmd))), nil
}

// operatorTrackError maps a library error onto the exit classes: a caller
// mistake is usage (2), everything else operational (1).
func operatorTrackError(err error) error {
	var inv *operator.InvalidError
	if errors.As(err, &inv) {
		return usageError(err)
	}
	return err
}

// operatorTrackDone writes the verb's outcome: the --json envelope when asked,
// else (on success) one confirmation line on stdout.
func operatorTrackDone(cmd *cobra.Command, receipt operatorTrackReceipt, err error) error {
	err = operatorTrackError(err)
	asJSON, _ := cmd.Flags().GetBool("json")
	sink := newSink(cmd)
	var ce *gridclient.ClientError
	if errors.As(err, &ce) {
		return wrapGridClientErr(sink, asJSON, err)
	}
	if asJSON {
		if err != nil {
			return sink.Envelope(nil, err)
		}
		return sink.Envelope(receipt, nil)
	}
	if err != nil {
		return err
	}
	if receipt.Mode != "" {
		sink.Dataf("mode: %s (flag)\n", receipt.Mode)
	}
	sink.Dataf("%s %s\n", receipt.Action, receipt.ID)
	return nil
}

func operatorTrackContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// optionalString returns a pointer to the flag's value when it was set, so an
// explicitly empty value (clear to null) differs from an unset one.
func optionalString(cmd *cobra.Command, name string) *string {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	v, _ := cmd.Flags().GetString(name)
	return &v
}

// scopeFlag parses --scope as a JSON object (nil when unset or empty).
func scopeFlag(cmd *cobra.Command) (map[string]interface{}, error) {
	raw, _ := cmd.Flags().GetString("scope")
	if raw == "" {
		return nil, nil
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, usageError(fmt.Errorf("invalid --scope JSON: %v", err))
	}
	if m == nil {
		return nil, usageError(errors.New("invalid --scope: must be a JSON object"))
	}
	return m, nil
}

func runOperatorTrackAdd(cmd *cobra.Command, args []string) error {
	f := cmd.Flags()
	if f.Changed("mode") {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, usageError(errors.New("--mode was removed from track add; use xk operator autopilot queue")))
	}
	kindStr, _ := f.GetString("kind")
	if kindStr == "" {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, usageError(fmt.Errorf("--kind is required (valid: %s)", operator.WatchKindNames)))
	}
	wk, err := operator.ParseWatchKind(kindStr)
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	if f.Changed("by") && wk != operator.WatchKindNote {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, usageError(errors.New("--by applies only to kind note")))
	}
	scope, err := scopeFlag(cmd)
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	var workspace string
	if wk == operator.WatchKindPane {
		server, err := operatorWorkspaceOrCaller(cmd)
		if err != nil {
			return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
		}
		workspace = server
	} else {
		server, explicit, err := operatorOptionalWorkspace(cmd)
		if err != nil {
			return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
		}
		if explicit {
			workspace = server
		}
	}

	req := gridclient.OperatorTrackAddRequest{
		ID:        args[0],
		Workspace: workspace,
		Kind:      string(wk),
		Scope:     scope,
	}
	req.Probe, _ = f.GetString("probe")
	req.Argv, _ = f.GetStringArray("argv")
	req.Fields, _ = f.GetStringSlice("fields")
	req.CheckEvery, _ = f.GetString("check-every")
	req.DoneWhen = optionalString(cmd, "done-when")
	req.Then = optionalString(cmd, "then")
	req.Text, _ = f.GetString("text")
	req.TextSet = f.Changed("text")
	req.By, _ = f.GetString("by")
	for _, name := range operator.PaneSugarFlags() {
		if f.Changed(name) {
			if req.PaneSugar == nil {
				req.PaneSugar = map[string]string{}
			}
			req.PaneSugar[name], _ = f.GetString(name)
		}
	}

	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	resp, err := client.OperatorTrackAdd(operatorTrackContext(cmd), req)
	return operatorTrackDone(cmd, operatorTrackReceipt{ID: resp.ID, Action: resp.Action}, err)
}

func runOperatorTrackUpdate(cmd *cobra.Command, args []string) error {
	f := cmd.Flags()
	receipt := operatorTrackReceipt{ID: args[0], Action: "updated"}
	if !f.Changed("check-every") && !f.Changed("done-when") && !f.Changed("then") && !f.Changed("scope") {
		return operatorTrackDone(cmd, receipt, usageError(errors.New("nothing to update: pass at least one of --check-every, --done-when, --then, --scope")))
	}
	scope, err := scopeFlag(cmd)
	if err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	server, _, err := operatorOptionalWorkspace(cmd)
	if err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	resp, err := client.OperatorTrackUpdate(operatorTrackContext(cmd), gridclient.OperatorTrackUpdateRequest{
		ID:         args[0],
		Workspace:  server,
		CheckEvery: optionalString(cmd, "check-every"),
		DoneWhen:   optionalString(cmd, "done-when"),
		Then:       optionalString(cmd, "then"),
		Scope:      scope,
	})
	if err == nil && resp.ID != "" {
		receipt = operatorTrackReceipt{ID: resp.ID, Action: resp.Action}
	}
	return operatorTrackDone(cmd, receipt, err)
}

func runOperatorTrackObserve(cmd *cobra.Command, args []string) error {
	f := cmd.Flags()
	receipt := operatorTrackReceipt{ID: args[0], Action: "observed"}
	jsonGiven, errGiven := f.Changed("json"), f.Changed("error")
	if jsonGiven == errGiven {
		return usageError(errors.New("track observe requires exactly one of --json or --error"))
	}
	req := gridclient.OperatorTrackObserveRequest{ID: args[0], Failed: errGiven}
	req.Seen, _ = f.GetStringArray("seen")
	if jsonGiven {
		raw, _ := f.GetString("json")
		var decoded interface{}
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return usageError(fmt.Errorf("invalid --json: %v", err))
		}
		obj, ok := decoded.(map[string]interface{})
		if !ok {
			return usageError(errors.New("invalid --json: must be a JSON object"))
		}
		req.Fields = obj
	}
	if _, _, err := operatorOptionalWorkspace(cmd); err != nil {
		return err
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return wrapGridClientErr(newSink(cmd), false, err)
	}
	if _, err := client.OperatorTrackObserve(operatorTrackContext(cmd), req); err != nil {
		return wrapGridClientErr(newSink(cmd), false, err)
	}
	newSink(cmd).Dataf("%s %s\n", receipt.Action, receipt.ID)
	return nil
}

func runOperatorTrackRm(cmd *cobra.Command, args []string) error {
	receipt := operatorTrackReceipt{ID: args[0], Action: "removed"}
	if _, _, err := operatorOptionalWorkspace(cmd); err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	_, err = client.OperatorTrackRemove(operatorTrackContext(cmd), args[0])
	return operatorTrackDone(cmd, receipt, err)
}

func runOperatorTrackPause(cmd *cobra.Command, id string, pause bool) error {
	receipt := operatorTrackReceipt{ID: id, Action: "resumed"}
	if pause {
		receipt.Action = "paused"
	}
	if _, _, err := operatorOptionalWorkspace(cmd); err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	if pause {
		_, err = client.OperatorTrackPause(operatorTrackContext(cmd), id)
	} else {
		_, err = client.OperatorTrackResume(operatorTrackContext(cmd), id)
	}
	return operatorTrackDone(cmd, receipt, err)
}

func runOperatorTrackNote(cmd *cobra.Command, args []string) error {
	receipt := operatorTrackReceipt{ID: args[0], Action: "noted"}
	text := args[1]
	if text == operatorTrackStdinMarker {
		b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), operatorTrackStdinCap))
		if err != nil {
			return operatorTrackDone(cmd, receipt, fmt.Errorf("reading note from stdin: %w", err))
		}
		text = string(b)
	}
	by, _ := cmd.Flags().GetString("by")
	if _, _, err := operatorOptionalWorkspace(cmd); err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, receipt, err)
	}
	_, err = client.OperatorTrackNote(operatorTrackContext(cmd), args[0], by, text)
	return operatorTrackDone(cmd, receipt, err)
}

func runOperatorTrackList(cmd *cobra.Command, args []string) error {
	kindStr, _ := cmd.Flags().GetString("kind")
	asJSON, _ := cmd.Flags().GetBool("json")
	sink := newSink(cmd)
	var wk operator.WatchKind
	if kindStr != "" {
		parsed, err := operator.ParseWatchKind(kindStr)
		if err != nil {
			return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
		}
		wk = parsed
	}
	server, _, err := operatorOptionalWorkspace(cmd)
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	resp, err := client.OperatorTrackList(operatorTrackContext(cmd), server, string(wk))
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	if asJSON {
		return sink.Envelope(resp.Watches, nil)
	}
	lines := operator.ListLines(resp.Attempts, resp.Watches)
	if server == "" {
		for i, a := range resp.Attempts {
			if a.Workspace != "" {
				lines[i] += " · [" + a.Workspace + "]"
			}
		}
		offset := len(resp.Attempts)
		for i, w := range resp.Watches {
			if w.Workspace != "" {
				lines[offset+i] += " · [" + w.Workspace + "]"
			}
		}
	}
	for _, line := range lines {
		sink.Dataf("%s\n", line)
	}
	return nil
}

func runOperatorTrackShow(cmd *cobra.Command, args []string) error {
	asJSON, _ := cmd.Flags().GetBool("json")
	sink := newSink(cmd)
	if _, _, err := operatorOptionalWorkspace(cmd); err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	client, err := resolveGridClient(cmd)
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	resp, err := client.OperatorTrackShow(operatorTrackContext(cmd), args[0])
	if err != nil {
		return operatorTrackDone(cmd, operatorTrackReceipt{}, err)
	}
	if asJSON {
		if resp.Attempt != nil {
			return sink.Envelope(resp.Attempt, nil)
		}
		return sink.Envelope(resp.Watch, nil)
	}
	if resp.Attempt != nil {
		sink.Dataf("%s\n\n%s", operator.ListLines([]operator.Attempt{*resp.Attempt}, nil)[0], operator.AttemptBlock(*resp.Attempt))
		return nil
	}
	if resp.Watch != nil {
		sink.Dataf("%s\n\n%s", operator.ListLines(nil, []operator.Watch{*resp.Watch})[0], operator.WatchBlock(*resp.Watch))
	}
	return nil
}
