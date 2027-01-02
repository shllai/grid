// Package mcp implements run-kit's MCP (Model Context Protocol) surface: a
// mechanical, allowlisted proxy over existing rk verbs (docs/specs/mcp.md).
// Every tool is exactly one verb invocation executed as an argv child process;
// the compiled-in policy Table is the only thing that exposes a verb. The
// package is transport-agnostic — rk mcp hosts it over stdio; nothing here may
// assume stdio (the daemon's /mcp route reuses New).
//
// The MCP SDK is imported under the mcpsdk alias because this package's own
// name collides with it.
package mcp

import (
	"time"

	"grid/internal/cron"
)

// ToolTimeoutCap bounds every tool call's subprocess (docs/specs/mcp.md
// § Timeout contract: desktop MCP clients time out well under a minute). A row
// with Timeout 0 uses the cap; a row above the cap fails Resolve.
const ToolTimeoutCap = 45 * time.Second

// ArgType is the JSON-schema type of one tool input.
type ArgType int

const (
	ArgString ArgType = iota
	ArgInteger
	ArgBoolean
	// ArgStringArray is a JSON array of strings: a repeated flag
	// (--skill a --skill b) for a Flag input, one argv element per item for a
	// Positional input.
	ArgStringArray
)

// ResultKind selects how a verb's stdout becomes MCP content.
type ResultKind int

const (
	// ResultJSON parses the --json envelope, falling back to a bare JSON
	// document (the interim form) and then to text.
	ResultJSON ResultKind = iota
	// ResultText returns stdout verbatim and maps exit code to isError.
	ResultText
	// ResultImage reads the PNG at the path the verb printed on stdout.
	ResultImage
)

// Annotations carries the MCP tool annotations as plain bools; server
// construction maps them onto the SDK's pointer fields.
type Annotations struct {
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
}

// Arg maps one tool input onto argv. Exactly one of Flag / Positional /
// Literal applies; an input with none of them (e.g. send's message, tab_web's
// window/slot) is schema-only and travels on stdin when named by Row.Stdin or
// feeds a Format positional. BuildArgv is a single ordered walk over Args —
// every flag, flag-shaped literal, positional, and bare literal is emitted
// where it sits — so a row's Args order IS its argv order.
type Arg struct {
	Name        string   // input property name; "" for Literal and Format positionals
	Flag        string   // "-L", "--all", "-l" — mapped as flag [value]
	Positional  int      // 1-based positional slot (mutually exclusive with Flag)
	Literal     string   // fixed argv token appended in order ("--json", "-")
	Format      string   // positional token template: {name} substitutes an input, […] drops when an input inside is absent
	Type        ArgType  // String | Integer | Boolean | StringArray
	Required    bool     //
	Pattern     string   // JSON-schema pattern (strings)
	Enum        []string // closed set (strings)
	Minimum     *int     // integers
	Maximum     *int
	MaxItems    *int   // string arrays
	Description string // "" ⇒ the flag's pflag Usage string (positional args need one)
	// When (Literal args only) gates the literal on the named input being
	// present in the call — BuildArgv skips the token when the input is
	// absent. Resolve rejects a When naming no input of the row.
	When string
	// Default (Flag args only, never Boolean) is the argv value BuildArgv
	// emits for the flag when the input is absent; InputSchema surfaces it as
	// the JSON-schema default (a number for Integer args). Resolve rejects a
	// Default on a positional/Literal/Boolean arg and a non-integer Default on
	// an Integer arg.
	Default string
}

// Row is one allowlisted tool. The table is compiled in; a verb with no row is
// not a tool.
type Row struct {
	Tool        string        // MCP tool name — snake_case, unique, stable
	Path        string        // Cobra command path ("mux capture"); MUST resolve at startup
	Args        []Arg         // ordered input → argv mapping
	Stdin       string        // name of a string input streamed on stdin ("" = none)
	Result      ResultKind    // ResultJSON | ResultText | ResultImage
	Annotations Annotations   // ReadOnly, Destructive, Idempotent, OpenWorld
	Timeout     time.Duration // 0 ⇒ ToolTimeoutCap; MUST be ≤ ToolTimeoutCap (test-enforced)
	Description string        // "" ⇒ Cobra Short + "\n\n" + Long
	// OneOf lists input names of which exactly one must be present in a call;
	// ValidateArgs rejects zero or two before anything execs. Resolve rejects
	// a member naming no input of the row.
	OneOf []string
}

// neverTools are command paths that MUST NOT gain a policy row
// (docs/specs/mcp.md § Never tools). Matched as a prefix of a row's Path, so
// "daemon" covers every daemon member. Tier-two verbs are not listed — they
// are simply not seeded yet. Bare `skill` is a never-tool too (the core bundle
// is already the server's instructions), but `skill <topic>` is skill_topic,
// so the rule is held by that row's REQUIRED topic input rather than by a path
// prefix here.
var neverTools = []string{
	"serve",
	"daemon",
	"hosts",
	"desktop",
	"update",
	"agent setup",
	"agent hook",
	"tmux-guard",
	"completion",
	"shell-init",
	"help-dump",
	"role",
	"tutorial",
	"cron tick",
	"gui supervise",
	"gui env",
	"mcp",
	"op",
}

// readOnlyAnn is the annotation set of every See row.
var readOnlyAnn = Annotations{ReadOnly: true, Destructive: false, Idempotent: true, OpenWorld: false}

// Shared inputs. serverArg maps onto the cron/operator families' -L flag;
// its description defaults to the flag's pflag usage at schema generation.
var (
	gridTabIDPattern    = `^tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$`
	gridPageIDPattern   = `^pg_[0123456789abcdefghjkmnpqrstvwxyz]{12}$`
	gridTabAddrPattern  = `^(tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}|https://[a-z0-9.-]+(:[0-9]+)?/tab_[0123456789abcdefghjkmnpqrstvwxyz]{12})$`
	gridTabKindEnum     = []string{"terminal", "webview", "plan", "settings"}
	gridTabMoveModeEnum = []string{"new_page", "page_top_left", "tab_pane", "split_tab"}

	serverArg        = Arg{Name: "server", Flag: "-L", Type: ArgString}
	gridTabTargetArg = Arg{
		Name: "target", Positional: 1, Type: ArgString, Required: true,
		Pattern:     gridTabAddrPattern,
		Description: "Public Tab ID (tab_<12>) or canonical HTTPS Tab URL (https://<fqdn>[:port]/tab_<12>)",
	}
	jsonLiteral = Arg{Literal: "--json"}
)

func intPtr(n int) *int { return &n }

// statusDescription overrides `status`'s Cobra help because the verb
// hard-codes the runkit server and its help does not say so.
const statusDescription = "Session summary of the `runkit` tmux server only (the verb takes no server flag); use `grid_workspace` or `panes` to inspect Grid Pages v2 terminal Tabs."

// sendDescription overrides `term send`'s Cobra help for the model: it names
// the receipt's fields and keeps the load-bearing caveat — `delivered` is
// submission verification, not an acknowledgment from the agent.
const sendDescription = "Deliver a message into a Grid terminal Tab through Grid's injection engine. An idle terminal accepts a send. Waiting and active terminals refuse it. Unknown state warns and sends. The receipt carries report, target, server, and enter. The receipt covers submission to the pane only. Use await or capture to check whether the agent has acted on the message. Failures carry an operational reason. draft_present means nothing was pasted. Submit or clear the draft in the terminal before resending. composer_changed means the input could not be verified after paste and submission was withheld. With probe_failure, staged_send_failure, or submit_unverified, check the terminal before resending. The answer tool handles replies to waiting agents and key presses."

// answerKeyEnum is the closed key set the answer tool may press (spec
// Allowlist v1: control chords are excluded — interrupting an agent is kill's
// job).
var answerKeyEnum = []string{"Enter", "Escape", "Tab", "Up", "Down", "Left", "Right", "Space", "BSpace", "y", "n", "1", "2", "3", "4", "5", "6", "7", "8", "9"}

// answerDescription overrides `term send`'s Cobra help for the answer tool:
// the message-vs-key split and the gate posture are what a model needs to call
// it correctly.
const answerDescription = "Reply to a waiting agent or press one key in its terminal Tab — the two forms of `grid term send`'s answer channel. Pass exactly one of `message` (the reply text for a waiting agent, submitted with Enter; receipt report `delivered`, enter true) or `key` (one key name — for trust prompts, pickers, and menus; receipt report `sent`, enter false). A key press rides the plain gate: a `waiting` agent refuses a bare key (use `message` to reply) and an `active` agent refuses everything — never interrupt a working agent. Gate refusals return the verb's diagnostic as an operational error."

// awaitDescription overrides `term await`'s Cobra help for the model: the
// report words and the running/re-arm contract are not obvious from terminal
// prose.
const awaitDescription = "Block until a Grid terminal Tab reaches a state, then report the outcome: `report` is a reached `until` state (`idle`, or `waiting` — the agent is asking a question back; answer it with `answer`), or `running` (the timeout expired — nothing failed; call again to keep waiting). The result also carries `target` (the Tab ID; absent on running) and `elapsed_ms`. The terminal dying mid-wait is an operational error with reason `gone`."

// operatorTemplateIDs is the closed template registry's id set, mirrored here
// because internal/mcp must not import rk/api (the daemon's /mcp route would
// close an import cycle). cmd/grid's TestOperatorRequestEnumMatchesRegistry pins
// it to api.OperatorTemplateList(); a registry edit that forgets this list
// fails the build.
var operatorTemplateIDs = []string{
	"annotate-tab", "brief-me", "color-tabs", "find-discussion", "fix-tab-name",
	"spawn-task", "update-annotations", "user-message", "whats-stuck",
}

// operatorRequestDescription overrides `operator request`'s Cobra help for the
// model: the conditional-window rule and the acceptor postures are what a
// model needs to call the tool correctly, and the queued receipt's meaning is
// not obvious from a report word.
const operatorRequestDescription = "Hand an Operator agent a templated work item through Grid's operator-request lane (the same closed registry the dashboard's operator actions use). Window-scoped templates (fix-tab-name, annotate-tab, user-message) REQUIRE `window`; every other template is server-scoped and REJECTS it. Note that fix-tab-name on Grid terminal Tabs runs as an ephemeral one-shot headless chore inside gridd without touching interactive Operator Tabs. `text` is accepted only by spawn-task, find-discussion, and user-message; `session` only by update-annotations. whats-stuck refuses when nothing on the server is waiting. The verb's `--list` is the source of truth for the template set and its flags."

// skillTopicIDs is the shipped topic-page set, mirrored here because
// internal/mcp cannot import the cmd/grid main package that embeds the pages.
// cmd/grid's TestSkillTopicEnumMatchesTopics pins it to skillTopicNames(); a
// topic added without the mirror fails the build. The reserved `topics`
// enumeration is not a page and stays out.
var skillTopicIDs = []string{"address", "change", "code", "context", "cron", "display", "gui", "messaging", "mux", "operator", "plan", "restore", "tutorial"}

// skillTopicDescription overrides `skill`'s Cobra help, which documents the
// bare core bundle and `topics` (neither is reachable through this row).
const skillTopicDescription = "Read one Grid skill topic page (static markdown, identical on every call). This server's instructions are the core skill bundle; its Topics list points at pages as `grid skill <topic>`, and over MCP this tool returns the same page."

// guiShotDescription overrides `gui shot`'s Cobra help because its Long
// promises "the absolute path on stdout" (true only without --json) and names
// three flags this tool does not expose.
const guiShotDescription = "Capture a screenshot of the Grid GUI display. Result is an image block (PNG) plus a text block carrying {path, width, height, scale, display}; width/height are the source geometry and scale the applied downscale. `--out`, `--scale`, and `--window` are not exposed — the capture always lands at the verb's temp path and covers the full display."

// goDurationPattern is the JSON-schema pattern for the duration-string inputs
// (Go duration syntax: one or more number+unit segments).
const goDurationPattern = `^[0-9]+(ns|us|µs|ms|s|m|h)([0-9]+(ns|us|µs|ms|s|m|h))*$`

// Tool description overrides where terminal-oriented Cobra help would mislead a model.
const (
	notifyDescription   = "Send a Web Push notification to the daemon's subscribed devices. Fail-silent by contract: the exit code is always 0, so the receipt's `delivered` field is the verdict — delivered:false (daemon unreachable, non-2xx, timeout) is NOT a tool error."
	riffDescription     = "Spawn a worktree + Grid terminal Tab set (optionally a named riff preset — built-ins `discuss`, `incognito`, `blank`, plus user additions in ~/.config/grid/config.yaml). Over MCP `server` and `repo` are REQUIRED: `repo` is an absolute path that must be the git toplevel. `skill` items are slash commands (e.g. /fab-discuss) rendered for the resolved provider; repeatable, one pane per item in order. `--cmd` (shell panes) is NOT available over MCP."
	operatorDescription = "Start or locate the host's role-based Host Operator terminal Tab (host_operator_tab_id, tab_<12>) — an optional orchestrator terminal Tab (0 or 1 per host) covering workspace lifecycle, Plan Machine coordination, and ad-hoc workspace triage. Idempotent: `created:false` means a Host Operator Tab is already bound on the host (nothing is duplicated or relocated). `dir` is an absolute existing directory for a newly created Host Operator Tab (default: <state home>/operator/chat). `workers` sets FAB_AGENT_WORKERS for the launched agent. Use `grid operator assign --tab <tab_id> | --clear` to promote an existing terminal Tab or clear the role."
	cronAddDescription  = "Schedule a prompt for an agent. The prompt is TEXT TYPED INTO AN AGENT at fire time, never a command. Exactly ONE schedule input (every | idle_every | backoff | cron | in | at | once) and exactly ONE of role / pane / session are required (the verb enforces both and rejects a bad combination). Set target_server to resolve and deliver the target on another server on the same machine. `in` and `at` make a one-shot: it fires once (late rather than never if its time passed while the daemon was down), then the entry is removed; its first logged outcome is final, and its deliver policy defaults to when-idle. With once:true and wake_on:plan-done, the prompt fires when every item of group finishes its pipeline (PRs ready for review, not merged). The receipt carries {id, name, schedule, target} — the id feeds cron_mute/cron_rm."
	guiExecDescription  = "Start a GUI program on the Grid desktop's display. ALWAYS detached: the receipt is the started {pid, display}, not the command's output. `command` is resolved on PATH; `args` are its argv (dash-prefixed values are safe — they follow a literal `--`). Pair with gui_status (is the desktop up?) and gui_shot (screenshot) to observe the result."
	killDescription     = "Terminate the live PTY of a Grid terminal Tab (preserving the Tab in its Page layout), gated on active agent work: a terminal whose agent is active or waiting (a pending human question) is REFUSED. There is NO force path over MCP. `target` is a public tab_<12> ID or canonical https://<fqdn>[:port]/tab_<12> URL."
)

// Table is the compiled-in policy table — the allowlist (docs/specs/mcp.md
// § Policy table).
var Table = []Row{
	{
		Tool: "panes", Path: "term list",
		Args: []Arg{
			{Name: "page", Flag: "--page", Type: ArgString, Pattern: gridPageIDPattern},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
	},
	{
		Tool: "capture", Path: "term capture",
		Args: []Arg{
			{Name: "lines", Flag: "-l", Type: ArgInteger, Minimum: intPtr(1), Maximum: intPtr(2000)},
			gridTabTargetArg,
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
	},
	{
		Tool: "status", Path: "status",
		Args:        []Arg{jsonLiteral},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
		Description: statusDescription,
	},
	{
		Tool: "cron_list", Path: "cron list",
		Args:        []Arg{serverArg, jsonLiteral},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
	},
	{
		Tool: "gui_status", Path: "gui status",
		Args:        []Arg{jsonLiteral},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
	},
	{
		Tool: "send", Path: "term send",
		Args: []Arg{
			gridTabTargetArg,
			{Name: "message", Type: ArgString, Required: true, Description: "The text to deliver; submitted with Enter"},
			{Literal: "-"},
			jsonLiteral,
		},
		Stdin:       "message",
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: sendDescription,
	},
	{
		Tool: "operator_request", Path: "operator request",
		Args: []Arg{
			serverArg,
			{Name: "window", Flag: "--window", Type: ArgString, Pattern: `^@\d+$`},
			{Name: "text", Flag: "--text", Type: ArgString},
			{Name: "session", Flag: "--session", Type: ArgString},
			{Name: "template", Positional: 1, Type: ArgString, Required: true, Enum: operatorTemplateIDs,
				Description: "The operator template id (closed registry; see the tool description for which take window/text/session)"},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{}, // Talk row: no annotations (spec allowlist "—")
		Description: operatorRequestDescription,
	},
	{
		// One tool for both answer forms: --answer applies only to the message
		// form (the When literals), so a bare key press rides the plain gate
		// column — a waiting agent refuses it.
		Tool: "answer", Path: "term send",
		Args: []Arg{
			{Name: "key", Flag: "--key", Type: ArgString,
				Enum:        answerKeyEnum,
				Description: "One key name to press instead of a message — for trust prompts, pickers, and menus (mutually exclusive with message)"},
			gridTabTargetArg,
			{Name: "message", Type: ArgString, Description: "The reply text for a waiting agent; submitted with Enter (mutually exclusive with key)"},
			{Literal: "--answer", When: "message"},
			{Literal: "-", When: "message"},
			jsonLiteral,
		},
		Stdin:       "message",
		OneOf:       []string{"message", "key"},
		Result:      ResultJSON,
		Annotations: Annotations{}, // Talk row: no annotations (spec allowlist "—")
		Description: answerDescription,
	},
	{
		// The timeout is structurally clamped to the proxy cap: bounded 1..40
		// by the schema with Default "40" emitted when absent, so the verb
		// always reports running before the 45s deadline (docs/specs/mcp.md
		// § Timeout contract).
		Tool: "await", Path: "term await",
		Args: []Arg{
			{Name: "until", Flag: "--until", Type: ArgString,
				Pattern:     `^(idle|waiting|active)(,(idle|waiting|active)){0,2}$`,
				Description: "Comma-separated agent states that end the wait (default idle); waiting wakes when the agent asks a question back"},
			{Name: "timeout", Flag: "--timeout", Type: ArgInteger, Minimum: intPtr(1), Maximum: intPtr(40), Default: "40",
				Description: "Seconds to wait before reporting running (1–40; default 40). On running, call again"},
			gridTabTargetArg,
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: readOnlyAnn, // read-only even though it blocks
		Description: awaitDescription,
	},
	{
		// Topic is required: bare `grid skill` is the core bundle, already the
		// server's instructions (docs/specs/mcp.md § Never tools).
		Tool: "skill_topic", Path: "skill",
		Args: []Arg{
			{
				Name: "topic", Positional: 1, Type: ArgString, Required: true,
				Enum:        skillTopicIDs,
				Description: "The topic page to read",
			},
		},
		Result:      ResultText,
		Annotations: readOnlyAnn,
		Description: skillTopicDescription,
	},
	{
		// max_width is the only exposed input: --scale is float64 and --window
		// uint64 (both outside the drift guard's type set), and --out is a
		// filesystem path outside the target rule.
		Tool: "gui_shot", Path: "gui shot",
		Args: []Arg{
			{Name: "max_width", Flag: "--max-width", Type: ArgInteger, Minimum: intPtr(1)},
			jsonLiteral,
		},
		Result:      ResultImage,
		Annotations: readOnlyAnn,
		Description: guiShotDescription,
	},
	{
		Tool: "notify", Path: "notify",
		Args: []Arg{
			{Name: "message", Positional: 1, Type: ArgString, Required: true,
				Description: "The notification body"},
			{Name: "title", Flag: "--title", Type: ArgString},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: notifyDescription,
	},
	{
		// server and repo are required over MCP: the executor strips $TMUX and
		// its cwd is not the repo, so the verb's own defaults are unreachable
		// (docs/specs/mcp.md § Target rule). No --cmd — a pane shell command is
		// a shell string.
		Tool: "riff", Path: "riff",
		Args: []Arg{
			{Name: "server", Flag: "-L", Type: ArgString, Required: true, Pattern: `^[A-Za-z0-9_-]+$`,
				Description: "The target workspace/server label to spawn on"},
			{Name: "repo", Flag: "--repo", Type: ArgString, Required: true,
				Description: "Absolute path of the repo to spawn from; must be the git toplevel"},
			{Name: "session", Flag: "--session", Type: ArgString, Pattern: `^=.+$`,
				Description: "Session the window is created in (=S exact form; default: the server's current session)"},
			{Name: "riff_preset", Positional: 1, Type: ArgString,
				Description: "Named riff preset from Grid's riff_presets (built-ins: discuss, incognito, blank, plus user additions/overrides in ~/.config/grid/config.yaml)"},
			{Name: "skill", Flag: "--skill", Type: ArgStringArray,
				Description: "Slash command for a pane (repeatable, one pane per item in order; a bare item launches a blank agent)"},
			{Name: "layout", Flag: "--layout", Type: ArgString},
			{Name: "count", Flag: "-N", Type: ArgInteger, Minimum: intPtr(1), Maximum: intPtr(8),
				Description: "Spawn N worktree/tab pairs in parallel"},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: riffDescription,
	},
	{
		Tool: "operator", Path: "operator",
		Args: []Arg{
			{Name: "server", Flag: "-L", Type: ArgString, Pattern: `^[A-Za-z0-9_-]+$`,
				Description: "Optional workspace context (accepted and validated; always targets the singleton Host Operator)"},
			{Name: "workers", Flag: "--workers", Type: ArgString, Pattern: `^[A-Za-z0-9_-]+$`},
			{Name: "dir", Flag: "--dir", Type: ArgString, Pattern: `^/`,
				Description: "Absolute existing directory for a new Host Operator; does not relocate an existing singleton"},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{Idempotent: true},
		Description: operatorDescription,
	},
	{
		Tool: "cron_add", Path: "cron add",
		Args: []Arg{
			serverArg,
			{Name: "prompt", Positional: 1, Type: ArgString, Required: true,
				Description: "The text typed into the target agent at fire time (never a command)"},
			{Name: "every", Flag: "--every", Type: ArgString, Pattern: goDurationPattern,
				Description: "Fire on a fixed interval (Go duration, e.g. 1h, 90s)"},
			{Name: "idle_every", Flag: "--idle-every", Type: ArgString, Pattern: goDurationPattern,
				Description: "Fire every <dur> of agent quiet (a flat backoff ladder)"},
			{Name: "backoff", Flag: "--backoff", Type: ArgBoolean,
				Description: "Fire on a backoff ladder keyed on the target pane's idle epoch"},
			{Name: "min", Flag: "--min", Type: ArgString, Pattern: goDurationPattern,
				Description: "Backoff ladder minimum gap (with backoff)"},
			{Name: "max", Flag: "--max", Type: ArgString, Pattern: goDurationPattern,
				Description: "Backoff ladder maximum gap (with backoff)"},
			{Name: "cron", Flag: "--cron", Type: ArgString,
				Description: "Fire on a 5-field cron expression (daemon local time)"},
			{Name: "catch_up", Flag: "--catch-up", Type: ArgString, Enum: []string{"once"},
				Description: "With cron: fire once late after a gap"},
			{Name: "in", Flag: "--in", Type: ArgString, Pattern: goDurationPattern,
				Description: "Fire once, this long from now (Go duration, e.g. 20m); the entry is then removed"},
			{Name: "at", Flag: "--at", Type: ArgString, Pattern: cron.OnceTimePattern,
				Description: "Fire once at this RFC 3339 time (e.g. 2026-12-06T09:25:00+05:30), which must be in the future; the entry is then removed"},
			{Name: "once", Flag: "--once", Type: ArgBoolean,
				Description: "Fire once on an event instead of at a time; needs wake_on and group"},
			{Name: "wake_on", Flag: "--wake-on", Type: ArgString, Enum: []string{cron.WakePlanDone},
				Description: "Subscribe to plan completion with once and group"},
			{Name: "group", Flag: "--group", Type: ArgString,
				Description: "The plan's group, as passed to operator autopilot queue"},
			{Name: "name", Flag: "--name", Type: ArgString},
			{Name: "deliver", Flag: "--deliver", Type: ArgString, Enum: []string{"immediate", "when-idle", "skip-if-busy"}},
			{Name: "if_absent", Flag: "--if-absent", Type: ArgString, Enum: []string{"skip", "notify"}},
			{Name: "pinned", Flag: "--pinned", Type: ArgBoolean},
			{Name: "role", Flag: "--role", Type: ArgString,
				Description: "Target a server role (e.g. operator)"},
			{Name: "pane", Flag: "--pane", Type: ArgString, Pattern: `^%\d+$`,
				Description: "Target a pane id (%N)"},
			{Name: "session", Flag: "--session", Type: ArgString,
				Description: "Target an agent session ref"},
			{Name: "target_server", Flag: "--target-server", Type: ArgString, Pattern: `^[A-Za-z0-9_-]+$`,
				Description: "Resolve and deliver the target on this tmux server (same machine)"},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: cronAddDescription,
	},
	{
		Tool: "code_exec", Path: "code exec",
		Args: []Arg{
			{Name: "command", Positional: 1, Type: ArgString, Required: true,
				Description: "The code-server CLI command (e.g. ls, read, grep)"},
			{Name: "args", Positional: 2, Type: ArgStringArray,
				Description: "The command's arguments (JSON literals as strings, each one argv element)"},
			{Name: "editor", Flag: "--editor", Type: ArgString},
			{Name: "tab", Flag: "--tab", Type: ArgString, Pattern: `^@\d+$`},
			{Name: "folder", Flag: "--folder", Type: ArgString},
			{Name: "timeout", Flag: "--timeout", Type: ArgString, Pattern: goDurationPattern},
			{Name: "all", Flag: "--all", Type: ArgBoolean},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
	},
	{
		// Fixed --detach (the foreground path replaces the process and returns
		// no receipt) and a literal `--` so dash-prefixed program args pass
		// through — the ordered walk places both before the positionals.
		Tool: "gui_exec", Path: "gui exec",
		Args: []Arg{
			{Literal: "--detach"},
			jsonLiteral,
			{Literal: "--"},
			{Name: "command", Positional: 1, Type: ArgString, Required: true,
				Description: "The program to start on the GUI display (resolved on PATH)"},
			{Name: "args", Positional: 2, Type: ArgStringArray,
				Description: "The program's argv (each item one argv element)"},
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: guiExecDescription,
	},
	{
		Tool: "kill", Path: "term kill",
		Args:        []Arg{gridTabTargetArg, jsonLiteral},
		Result:      ResultJSON,
		Annotations: Annotations{Destructive: true},
		Description: killDescription,
	},
	{
		Tool: "cron_rm", Path: "cron rm",
		Args: []Arg{
			serverArg,
			{Name: "id", Positional: 1, Type: ArgString, Required: true,
				Description: "The cron entry id (from cron_add's receipt or cron_list)"},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{Destructive: true},
	},
	{
		Tool: "cron_mute", Path: "cron mute",
		Args: []Arg{
			serverArg,
			{Name: "id", Positional: 1, Type: ArgString, Required: true,
				Description: "The cron entry id (from cron_add's receipt or cron_list)"},
			{Name: "for", Flag: "--for", Type: ArgString, Pattern: goDurationPattern,
				Description: "Mute until now+<dur> (a self-expiring lease)"},
			{Name: "off", Flag: "--off", Type: ArgBoolean,
				Description: "Unmute instead of mute"},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{Idempotent: true},
	},
	{
		Tool:        "grid_workspace",
		Path:        "workspace show",
		Args:        []Arg{jsonLiteral},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
		Description: "Inspect the reconciled singleton host Workspace (host_<12>), its Pages (pg_<12>), Tabs (tab_<12>), selection, bound plans, and host gmuxd engine health.",
	},
	{
		Tool:        "grid_resolve",
		Path:        "tab resolve",
		Args:        []Arg{gridTabTargetArg, jsonLiteral},
		Result:      ResultJSON,
		Annotations: readOnlyAnn,
		Description: "Resolve a bare tab_<12> or canonical HTTPS Tab URL (https://<fqdn>[:port]/tab_<12>) to its Page, Tab, and canonical_url.",
	},
	{
		Tool: "grid_page_create",
		Path: "page create",
		Args: []Arg{
			{Name: "title", Flag: "--title", Type: ArgString},
			{Name: "tab_title", Flag: "--tab-title", Type: ArgString},
			{Name: "kind", Flag: "--kind", Type: ArgString, Enum: gridTabKindEnum},
			{Name: "url", Flag: "--url", Type: ArgString},
			{Name: "cwd", Flag: "--cwd", Type: ArgString},
			{Name: "project", Flag: "--project", Type: ArgString},
			{Name: "section", Flag: "--section", Type: ArgString},
			{Name: "tag", Flag: "--tag", Type: ArgStringArray},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: "Create a new solo Page (pg_<12>) with one initial Tab (tab_<12>) on this host Workspace. No shell command strings over MCP.",
	},
	{
		Tool: "grid_tab_create",
		Path: "tab create",
		Args: []Arg{
			{Name: "page", Flag: "--page", Type: ArgString, Pattern: gridPageIDPattern},
			{Name: "solo", Flag: "--solo", Type: ArgBoolean},
			{Name: "anchor", Flag: "--anchor", Type: ArgString, Pattern: gridTabIDPattern},
			{Name: "title", Flag: "--title", Type: ArgString},
			{Name: "kind", Flag: "--kind", Type: ArgString, Enum: gridTabKindEnum},
			{Name: "url", Flag: "--url", Type: ArgString},
			{Name: "cwd", Flag: "--cwd", Type: ArgString},
			{Name: "project", Flag: "--project", Type: ArgString},
			{Name: "section", Flag: "--section", Type: ArgString},
			{Name: "tag", Flag: "--tag", Type: ArgStringArray},
			{Name: "no_focus", Flag: "--no-focus", Type: ArgBoolean},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: "Create a Grid Tab (tab_<12>). Defaults to deterministic top-left placement on the target/selected Page (or a solo Page when empty or solo:true). No shell command strings over MCP.",
	},
	{
		Tool: "grid_tab_move",
		Path: "tab move",
		Args: []Arg{
			gridTabTargetArg,
			{Name: "mode", Flag: "--mode", Type: ArgString, Enum: gridTabMoveModeEnum},
			{Name: "page", Flag: "--page", Type: ArgString, Pattern: gridPageIDPattern},
			{Name: "target_tab", Flag: "--target-tab", Type: ArgString, Pattern: gridTabIDPattern},
			{Name: "dir", Flag: "--dir", Type: ArgString, Enum: []string{"h", "v"}},
			{Name: "side", Flag: "--side", Type: ArgString, Enum: []string{"before", "after"}},
			{Name: "page_title", Flag: "--page-title", Type: ArgString},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{},
		Description: "Move a Tab on the same host (layout-only). Preserves tab_<12>, canonical URL, live terminal/session, and plan/operator bindings; cross-host moves are forbidden.",
	},
	{
		Tool: "grid_tab_close",
		Path: "tab close",
		Args: []Arg{
			gridTabTargetArg,
			{Name: "confirm_active_work", Flag: "--confirm-active-work", Type: ArgBoolean},
			jsonLiteral,
		},
		Result:      ResultJSON,
		Annotations: Annotations{Destructive: true},
		Description: "Explicitly close a Grid Tab (no detach). Terminates only that terminal Tab, preserves sibling terminals and host gmuxd, atomically clears affected Operator/issue bindings, and durably retires tab_<12>.",
	},
}
