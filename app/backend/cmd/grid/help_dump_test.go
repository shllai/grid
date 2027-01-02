package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// syntheticTree builds a small command tree exercising every filtering and
// recursion case deterministically: a completion-named child, a help-named
// child, a hidden child carrying its own subtree, and a visible nested parent
// with nested (grandchild) children.
func syntheticTree() *cobra.Command {
	root := &cobra.Command{Use: "fake", Short: "fake root"}

	// Cobra's auto-generated completion/help are NOT hidden, so they must be
	// excluded by name. Model them as plain children here.
	root.AddCommand(&cobra.Command{Use: "completion", Short: "gen completions"})
	root.AddCommand(&cobra.Command{Use: "help", Short: "help about commands"})

	// A hidden parent with a child — the whole subtree must be dropped.
	hidden := &cobra.Command{Use: "secret", Short: "hidden cmd", Hidden: true}
	hidden.AddCommand(&cobra.Command{Use: "inner", Short: "hidden child"})
	root.AddCommand(hidden)

	// A visible parent with a visible nested child AND a hidden nested child.
	parent := &cobra.Command{Use: "group", Short: "visible group"}
	parent.AddCommand(&cobra.Command{Use: "leaf", Short: "visible leaf"})
	parent.AddCommand(&cobra.Command{Use: "buried", Short: "hidden grandchild", Hidden: true})
	root.AddCommand(parent)

	return root
}

func childByName(n node, name string) (node, bool) {
	for _, c := range n.Commands {
		if c.Name == name {
			return c, true
		}
	}
	return node{}, false
}

func TestBuildDumpTopLevelShape(t *testing.T) {
	doc := buildDump(newRootCmd(), displayVersion())

	if doc.Tool != "grid" {
		t.Errorf("tool = %q, want %q", doc.Tool, "grid")
	}
	if doc.SchemaVersion != 1 {
		t.Errorf("schema_version = %d, want 1", doc.SchemaVersion)
	}
	if doc.Version == "" {
		t.Error("version is empty, want non-empty")
	}
	if doc.Root.Name != "grid" {
		t.Errorf("root.name = %q, want %q", doc.Root.Name, "grid")
	}
	if doc.Root.Path != "grid" {
		t.Errorf("root.path = %q, want %q", doc.Root.Path, "grid")
	}
	if len(doc.Root.Commands) == 0 {
		t.Error("root.commands is empty, want visible subcommands captured")
	}
	if _, ok := childByName(doc.Root, "conductor"); ok {
		t.Error("hidden deprecated conductor command must be excluded from help-dump")
	}
	if op, ok := childByName(doc.Root, "operator"); !ok || op.Path != "grid operator" || !strings.Contains(op.Usage, "[--json]") {
		t.Errorf("operator help node = %+v, want visible root verb with --json", op)
	}
}

func TestBuildDumpVersionFromBinary(t *testing.T) {
	// Version must flow from the binary's version var (via displayVersion),
	// not be a hardcoded literal — so an ldflags override propagates.
	want := displayVersion()
	doc := buildDump(newRootCmd(), want)
	if doc.Version != want {
		t.Errorf("version = %q, want displayVersion() = %q", doc.Version, want)
	}
}

func TestBuildDumpIncludesGlobalHostFlag(t *testing.T) {
	root := buildDump(newRootCmd(), displayVersion()).Root
	term, ok := childByName(root, "term")
	if !ok {
		t.Fatal("help-dump omits term")
	}
	list, ok := childByName(term, "list")
	if !ok {
		t.Fatal("help-dump omits term list")
	}
	for _, n := range []node{root, term, list} {
		if !strings.Contains(n.Text, "--host string") || !strings.Contains(n.Text, "daemon's bind address") {
			t.Errorf("%s help omits the --host flag or its bind-address guidance", n.Path)
		}
	}
}

// TestBuildDumpOmitsCapturedAt pins the help-dump standard's "do not emit
// captured_at" rule: the capture timestamp is owned by the shll.ai puller, so
// the tool's envelope MUST be exactly {tool, version, schema_version, root}.
func TestBuildDumpOmitsCapturedAt(t *testing.T) {
	doc := buildDump(newRootCmd(), "dev")
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal dump: %v", err)
	}

	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if _, ok := envelope["captured_at"]; ok {
		t.Error("envelope contains captured_at — the standard reserves it for the shll.ai puller")
	}
	wantKeys := map[string]bool{"tool": true, "version": true, "schema_version": true, "root": true}
	for k := range envelope {
		if !wantKeys[k] {
			t.Errorf("unexpected envelope key %q — shape must be exactly {tool, version, schema_version, root}", k)
		}
	}
	for k := range wantKeys {
		if _, ok := envelope[k]; !ok {
			t.Errorf("missing required envelope key %q", k)
		}
	}
}

func TestCaptureNodeFilteringSynthetic(t *testing.T) {
	n := captureNode(syntheticTree())

	if _, ok := childByName(n, "completion"); ok {
		t.Error("completion subcommand should be filtered out")
	}
	if _, ok := childByName(n, "help"); ok {
		t.Error("help subcommand should be filtered out")
	}
	if _, ok := childByName(n, "secret"); ok {
		t.Error("hidden parent should be filtered out (whole subtree dropped)")
	}

	group, ok := childByName(n, "group")
	if !ok {
		t.Fatal("visible parent 'group' should be present")
	}
	// Full-depth recursion: the visible grandchild is captured.
	if _, ok := childByName(group, "leaf"); !ok {
		t.Error("visible nested child 'leaf' should be captured to full depth")
	}
	// A hidden child of a visible parent is dropped individually.
	if _, ok := childByName(group, "buried"); ok {
		t.Error("hidden nested child 'buried' should be filtered out individually")
	}
}

func TestCaptureNodeLeafCommandsIsEmptyArrayNotNull(t *testing.T) {
	n := captureNode(syntheticTree())
	group, ok := childByName(n, "group")
	if !ok {
		t.Fatal("'group' should be present")
	}
	leaf, ok := childByName(group, "leaf")
	if !ok {
		t.Fatal("'leaf' should be present")
	}
	if leaf.Commands == nil {
		t.Error("leaf.Commands is nil, want non-nil empty slice")
	}

	// The marshaled JSON for a leaf must contain "commands":[] not
	// "commands":null.
	data, err := json.Marshal(leaf)
	if err != nil {
		t.Fatalf("marshal leaf: %v", err)
	}
	js := string(data)
	if !strings.Contains(js, `"commands":[]`) {
		t.Errorf("leaf JSON should contain \"commands\":[], got: %s", js)
	}
	if strings.Contains(js, `"commands":null`) {
		t.Errorf("leaf JSON should NOT contain \"commands\":null, got: %s", js)
	}
}

func TestCaptureNodeRealTreeSelfExcludesAndDepth(t *testing.T) {
	n := captureNode(newRootCmd())

	// help-dump is Hidden, so it self-excludes from its own dump.
	if _, ok := childByName(n, "help-dump"); ok {
		t.Error("help-dump should self-exclude (Hidden) from the dump")
	}
	// Cobra's generated completion/help excluded from the real tree too.
	if _, ok := childByName(n, "completion"); ok {
		t.Error("completion should be excluded from the real tree")
	}
	if _, ok := childByName(n, "help"); ok {
		t.Error("help should be excluded from the real tree")
	}

	// A genuine nested command (daemon) is captured to full depth with
	// children (start/stop/restart/status).
	daemon, ok := childByName(n, "daemon")
	if !ok {
		t.Fatal("daemon should be present in the real tree")
	}
	if len(daemon.Commands) == 0 {
		t.Error("daemon.commands should be captured to full depth (non-empty)")
	}
	if _, ok := childByName(daemon, "status"); !ok {
		t.Error("daemon should have its 'status' subcommand captured")
	}

	// Promoted Grid Pages v2 top-level families: workspace, page, tab, term.
	// Legacy `grid grid`, `grid mux`, and hidden `grid op` are excluded from the dump.
	for _, absent := range []string{"grid", "mux", "op"} {
		if _, ok := childByName(n, absent); ok {
			t.Errorf("%q should be excluded from help-dump", absent)
		}
	}

	ws, ok := childByName(n, "workspace")
	if !ok {
		t.Fatal("workspace should be present in the real tree")
	}
	for _, name := range []string{"show", "update", "select"} {
		if _, ok := childByName(ws, name); !ok {
			t.Errorf("workspace should have its %q subcommand captured", name)
		}
	}
	if len(ws.Commands) != 3 {
		t.Errorf("workspace has %d captured subcommands, want 3", len(ws.Commands))
	}

	pg, ok := childByName(n, "page")
	if !ok {
		t.Fatal("page should be present in the real tree")
	}
	for _, name := range []string{"list", "create", "update", "order", "weights", "close"} {
		if _, ok := childByName(pg, name); !ok {
			t.Errorf("page should have its %q subcommand captured", name)
		}
	}
	if len(pg.Commands) != 6 {
		t.Errorf("page has %d captured subcommands, want 6", len(pg.Commands))
	}

	tab, ok := childByName(n, "tab")
	if !ok {
		t.Fatal("tab should be present in the real tree")
	}
	for _, name := range []string{"list", "show", "create", "update", "split", "move", "close", "restore", "url", "resolve"} {
		if _, ok := childByName(tab, name); !ok {
			t.Errorf("tab should have its %q subcommand captured", name)
		}
	}
	if len(tab.Commands) != 10 {
		t.Errorf("tab has %d captured subcommands, want 10", len(tab.Commands))
	}

	term, ok := childByName(n, "term")
	if !ok {
		t.Fatal("term should be present in the real tree")
	}
	for _, name := range []string{"send", "await", "capture", "kill", "list", "respawn"} {
		if _, ok := childByName(term, name); !ok {
			t.Errorf("term should have its %q subcommand captured", name)
		}
	}
	if len(term.Commands) != 6 {
		t.Errorf("term has %d captured subcommands, want 6", len(term.Commands))
	}
	send, ok := childByName(term, "send")
	if !ok || !strings.Contains(send.Usage, "[--raw]") || !strings.Contains(send.Text, "Paste with bracketed-paste support") {
		t.Errorf("term send help dump is missing raw paste: %+v", send)
	}
	if !strings.Contains(send.Text, "--timeout int") || strings.Contains(send.Text, "--timeout running") {
		t.Errorf("term send --timeout help should display int type, got:\n%s", send.Text)
	}
	awaitNode, ok := childByName(term, "await")
	if !ok || !strings.Contains(awaitNode.Text, "--timeout int") || strings.Contains(awaitNode.Text, "--timeout running") {
		t.Errorf("term await --timeout help should display int type, got:\n%s", awaitNode.Text)
	}

	// The code group is captured to full depth with exactly its three members.
	code, ok := childByName(n, "code")
	if !ok {
		t.Fatal("code should be present in the real tree")
	}
	for _, name := range []string{"exec", "editors", "commands"} {
		if _, ok := childByName(code, name); !ok {
			t.Errorf("code should have its %q subcommand captured", name)
		}
	}
	if len(code.Commands) != 3 {
		t.Errorf("code has %d captured subcommands, want exactly 3 (exec, editors, commands)", len(code.Commands))
	}

	// Hidden root forms are excluded from the dump.
	for _, name := range []string{"op", "tmux-guard", "shell-init"} {
		if _, ok := childByName(n, name); ok {
			t.Errorf("the hidden %q root form should be excluded from the dump", name)
		}
	}

	// The cron family is captured to full depth with exactly its seven members.
	cron, ok := childByName(n, "cron")
	if !ok {
		t.Fatal("cron should be present in the real tree")
	}
	for _, name := range []string{"add", "edit", "list", "rm", "mute", "pin", "tick"} {
		if _, ok := childByName(cron, name); !ok {
			t.Errorf("cron should have its %q subcommand captured", name)
		}
	}
	if len(cron.Commands) != 7 {
		t.Errorf("cron has %d captured subcommands, want exactly 7 (add, edit, list, rm, mute, pin, tick)", len(cron.Commands))
	}

	// The agent family is captured to full depth with exactly its three
	// members; the hidden root aliases (agent-setup / agent-hook) are excluded.
	agent, ok := childByName(n, "agent")
	if !ok {
		t.Fatal("agent should be present in the real tree")
	}
	if _, ok := childByName(agent, "setup"); !ok {
		t.Error("agent should have its 'setup' subcommand captured")
	}
	if _, ok := childByName(agent, "hook"); !ok {
		t.Error("agent should have its 'hook' subcommand captured")
	}
	if _, ok := childByName(agent, "teardown"); !ok {
		t.Error("agent should have its 'teardown' subcommand captured")
	}
	if len(agent.Commands) != 3 {
		t.Errorf("agent has %d captured subcommands, want exactly 3 (setup, teardown, hook)", len(agent.Commands))
	}
	if _, ok := childByName(n, "agent-setup"); ok {
		t.Error("the hidden agent-setup alias should be excluded from the dump")
	}
	if _, ok := childByName(n, "agent-hook"); ok {
		t.Error("the hidden agent-hook alias should be excluded from the dump")
	}
}

func TestNodeFieldsCapturedFromCobra(t *testing.T) {
	root := newRootCmd()
	n := captureNode(root)
	if n.Path != root.CommandPath() {
		t.Errorf("path = %q, want %q", n.Path, root.CommandPath())
	}
	if n.Short != root.Short {
		t.Errorf("short = %q, want %q", n.Short, root.Short)
	}
	if n.Usage != root.UseLine() {
		t.Errorf("usage = %q, want %q", n.Usage, root.UseLine())
	}
	// text is the raw UsageString, byte-for-byte.
	if n.Text != root.UsageString() {
		t.Error("text should be the raw UsageString, byte-for-byte")
	}
}

// The dump carries `rk riff --help` verbatim, so the agent-preset flag must
// appear in both its usage line and its flag table.
func TestBuildDumpRiffDocumentsAgentPreset(t *testing.T) {
	riff, ok := childByName(buildDump(newRootCmd(), displayVersion()).Root, "riff")
	if !ok {
		t.Fatal("riff is missing from the help dump")
	}
	if !strings.Contains(riff.Usage, "--agent-preset <name>") {
		t.Errorf("riff usage = %q, want it to name --agent-preset", riff.Usage)
	}
	for _, want := range []string{"--agent-preset string", "gig preset name"} {
		if !strings.Contains(riff.Text, want) {
			t.Errorf("riff help text lacks %q:\n%s", want, riff.Text)
		}
	}
}

func TestTelemetryHelpDump(t *testing.T) {
	group, ok := childByName(buildDump(newRootCmd(), displayVersion()).Root, "telemetry")
	if !ok || len(group.Commands) != 3 {
		t.Fatalf("telemetry help group = %+v, want three verbs", group)
	}
	for _, name := range []string{"status", "enable", "disable"} {
		verb, ok := childByName(group, name)
		if !ok || !strings.Contains(verb.Text, "telemetry "+name) {
			t.Errorf("help dump missing telemetry %s", name)
		}
		if name == "status" && !strings.Contains(verb.Text, "--json") {
			t.Errorf("status help missing --json: %s", verb.Text)
		}
	}
}

func TestTailscaleAndWhoamiHelpDump(t *testing.T) {
	root := buildDump(newRootCmd(), displayVersion()).Root

	if !strings.Contains(root.Text, "-q, --quiet") {
		t.Errorf("root help text missing -q, --quiet shorthand:\n%s", root.Text)
	}

	ts, ok := childByName(root, "tailscale")
	if !ok {
		t.Fatal("help-dump omits tailscale")
	}
	wantSubcommands := []string{"on", "off", "logout", "status", "rename"}
	if len(ts.Commands) != len(wantSubcommands) {
		t.Errorf("tailscale has %d subcommands, want %d", len(ts.Commands), len(wantSubcommands))
	}
	for _, name := range wantSubcommands {
		verb, ok := childByName(ts, name)
		if !ok {
			t.Errorf("tailscale help-dump missing %q", name)
			continue
		}
		if !strings.Contains(verb.Text, "--json") {
			t.Errorf("tailscale %s help missing --json:\n%s", name, verb.Text)
		}
		if name == "on" {
			for _, flag := range []string{"--hostname", "--auth-key-file", "--control-url", "--allow-tailnet-members", "--no-wait", "--timeout"} {
				if !strings.Contains(verb.Text, flag) {
					t.Errorf("tailscale on help missing %q:\n%s", flag, verb.Text)
				}
			}
		}
	}

	whoami, ok := childByName(root, "whoami")
	if !ok {
		t.Fatal("help-dump omits whoami")
	}
	if !strings.Contains(whoami.Text, "--json") {
		t.Errorf("whoami help missing --json:\n%s", whoami.Text)
	}

	tab, ok := childByName(root, "tab")
	if !ok {
		t.Fatal("help-dump omits tab")
	}
	tabURL, ok := childByName(tab, "url")
	if !ok {
		t.Fatal("help-dump omits tab url")
	}
	for _, flag := range []string{"--short", "--json"} {
		if !strings.Contains(tabURL.Text, flag) {
			t.Errorf("tab url help missing %q:\n%s", flag, tabURL.Text)
		}
	}
	if strings.Contains(tabURL.Text, "--pane") {
		t.Errorf("tab url help should not expose legacy tmux --pane:\n%s", tabURL.Text)
	}
}

func TestHostsHelpDump(t *testing.T) {
	root := buildDump(newRootCmd(), displayVersion()).Root
	if _, hasTsnet := childByName(root, "tsnet"); hasTsnet {
		t.Fatal("help-dump must not expose a tsnet alias")
	}
	hostsNode, ok := childByName(root, "hosts")
	if !ok {
		t.Fatal("help-dump omits hosts")
	}
	wantSubcommands := []string{"add", "default", "link", "list", "remove", "check", "update-url", "replace-identity"}
	if len(hostsNode.Commands) != len(wantSubcommands) {
		t.Errorf("hosts has %d subcommands, want %d", len(hostsNode.Commands), len(wantSubcommands))
	}
	for _, name := range wantSubcommands {
		if _, ok := childByName(hostsNode, name); !ok {
			t.Errorf("hosts help-dump missing %q", name)
		}
	}
	linkNode, ok := childByName(hostsNode, "link")
	if !ok {
		t.Fatal("hosts help-dump omits link")
	}
	for _, flag := range []string{"--name", "--one-way", "--timeout", "--bootstrap", "--json"} {
		if !strings.Contains(linkNode.Text, flag) {
			t.Errorf("hosts link help missing %q:\n%s", flag, linkNode.Text)
		}
	}
	if strings.Contains(linkNode.Text, "--install-url") {
		t.Errorf("hosts link help should hide --install-url:\n%s", linkNode.Text)
	}
}
