package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"grid/internal/mcp"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type stalePattern struct {
	name string
	re   *regexp.Regexp
	// allowLine exempts genuine coexistence/provenance or migration-history lines.
	allowLine func(line string) bool
}

var staleDocAndHelpPatterns = []stalePattern{
	{
		name: "stale xk command",
		re:   regexp.MustCompile(`(^|[\s'"` + "`" + `($])xk\s+[a-z-]`),
	},
	{
		name: "stale hexokit CLI command",
		re:   regexp.MustCompile(`(^|[\s'"` + "`" + `($])hexokit\s+(hosts|mux|tab|plan|operator|cron|gui|code|context|daemon|tailscale|telemetry|skill|mcp|riff|present|notify|doctor|ports|url|whoami|serve|update|desktop|tutorial)\b`),
	},
	{
		name: "stale rk CLI command",
		re:   regexp.MustCompile(`(^|[\s'"` + "`" + `($])rk\s+(hosts|mux|tab|plan|operator|cron|gui|code|context|daemon|tailscale|telemetry|skill|mcp|riff|present|notify|doctor|ports|url|whoami|serve|update|desktop|tutorial|code-server)\b`),
	},
	{
		name: "stale run-kit branding/command",
		re:   regexp.MustCompile(`\brun-kit\b`),
	},
	{
		name: "stale HexoKit config/state path",
		re:   regexp.MustCompile(`(\.config/hexokit|XDG_STATE_HOME/hexokit|\.local/state/hexokit|\$HOME/\.local/state/hexokit|<state>/hexokit)`),
	},
	{
		name: "retired per-workspace gmuxd",
		re:   regexp.MustCompile(`(?i)per-workspace\s+gmuxd|grid-mux-<mux_id>`),
	},
	{
		name: "retired grid-daemon/rk-daemon workspace instruction",
		re:   regexp.MustCompile(`(-L\s+(grid|rk)-daemon|--target-server\s+(grid|rk)-daemon|\bon\s+(grid|rk)-daemon\b|\bfrom\s+(grid|rk)-daemon\b|\brk-daemon\b)`),
	},
	{
		name: "stale Settings -> Remote label",
		re:   regexp.MustCompile(`Settings\s*(?:->|→)\s*Remote`),
	},
	{
		name: "stale HexoKit product name",
		re:   regexp.MustCompile(`\bHexoKit\b`),
		allowLine: func(line string) bool {
			return strings.Contains(line, "isolated from HexoKit") ||
				strings.Contains(line, "side-by-side with HexoKit") ||
				strings.Contains(line, "originated from [HexoKit]") ||
				strings.Contains(line, "separate HexoKit") ||
				strings.Contains(line, "including HexoKit")
		},
	},
	{
		name: "stale xk serve -d",
		re:   regexp.MustCompile(`\bserve -d\b`),
	},
	{
		name: "retired grid grid command",
		re:   regexp.MustCompile(`\bgrid\s+grid\b`),
	},
	{
		name: "stale wire marker or hexomux brand",
		re:   regexp.MustCompile(`(?i)\[hexokit\s+request\]|\[rk\s+event\]|\bhexomux\b`),
	},
	{
		name: "retired GRID_WORKSPACE_ID env var",
		re:   regexp.MustCompile(`\$\{?GRID_WORKSPACE_ID\b`),
	},
	{
		name: "stale @rk_* tmux option",
		re:   regexp.MustCompile(`@rk_(win|pane|srv|gui|ses)_`),
	},
	{
		name: "retired $TMUX_PANE-only gate",
		re:   regexp.MustCompile(`\[\s*-n\s+"?\$\{?TMUX_PANE\}?"?\s*\]`),
	},
	{
		name: "retired CLI command or legacy flag",
		re:   regexp.MustCompile(`\bgrid\s+(mux|status|role|agent-hook|tmux-guard|tutorial|browse)\b|\bgrid\s+daemon\s+(autostart|run)\b|\bgrid\s+operator\s+(adopt|-L\b|--server\b)`),
		allowLine: func(line string) bool {
			// Migration-history lines explaining upgrade rewrites of retired commands.
			return strings.Contains(line, "rewritten from `grid browse`")
		},
	},
}

func checkStaleText(t *testing.T, source, text string, extraPatterns ...stalePattern) {
	t.Helper()
	patterns := append(append([]stalePattern(nil), staleDocAndHelpPatterns...), extraPatterns...)
	for lineNo, line := range strings.Split(text, "\n") {
		for _, p := range patterns {
			if p.re.MatchString(line) {
				if p.allowLine != nil && p.allowLine(line) {
					continue
				}
				t.Errorf("%s:%d: %s: %s", source, lineNo+1, p.name, strings.TrimSpace(line))
			}
		}
	}
}

// TestSkillPagesNoStaleDrift is a repeatable check guarding all shipped skill
// pages (core + topics) against stale xk/HexoKit commands, retired HexoKit
// config/state paths, retired grid-daemon/per-workspace gmuxd instructions,
// retired grid grid / $GRID_WORKSPACE_ID / $TMUX_PANE gates / @rk_* options,
// stale wire markers, and old /plan/$id or Settings -> Remote references.
func TestSkillPagesNoStaleDrift(t *testing.T) {
	skillOnlyPatterns := []stalePattern{
		{
			name: "stale /plan/$id or /plan/<slug> route link",
			re:   regexp.MustCompile(`/plan/(\$id|<slug)`),
		},
		{
			name: "stale xk/rk gate or bare xk mention",
			re:   regexp.MustCompile(`command -v (xk|rk)\b`),
		},
	}

	pages := []struct {
		name    string
		content []byte
	}{
		{"docs/site/skill.md", skillBundle},
	}
	for _, topic := range skillTopicNames() {
		pages = append(pages, struct {
			name    string
			content []byte
		}{"docs/site/skill/" + topic + ".md", skillTopics[topic]})
	}

	for _, page := range pages {
		t.Run(page.name, func(t *testing.T) {
			checkStaleText(t, page.name, string(page.content), skillOnlyPatterns...)
		})
	}
}

// TestBuiltCLIHelpNoStaleDrift walks every command in newRootCmd() (visible and
// hidden, excluding Cobra's auto-generated completion/help) and flags stale
// xk/rk/hexokit commands, ~/.config/hexokit paths, @rk_* options, retired
// commands/flags, and HexoKit branding drift.
func TestBuiltCLIHelpNoStaleDrift(t *testing.T) {
	root := newRootCmd()
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd != root && (cmd.Name() == "completion" || cmd.Name() == "help") {
			return
		}
		path := cmd.CommandPath()
		checkStaleText(t, path+" (Short)", cmd.Short)
		checkStaleText(t, path+" (Long)", cmd.Long)
		checkStaleText(t, path+" (Example)", cmd.Example)
		if cmd.Deprecated != "" {
			checkStaleText(t, path+" (Deprecated)", cmd.Deprecated)
		}
		cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden {
				return
			}
			checkStaleText(t, path+" (--"+f.Name+")", f.Usage)
		})
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)
}

// TestPublishedOverviewDocsNoStaleEngineDrift globs every top-level docs/site/*.md
// page plus README.md and guards them against stale xk/HexoKit/rk/tmux-first
// drift while preserving explicit coexistence and provenance notes.
func TestPublishedOverviewDocsNoStaleEngineDrift(t *testing.T) {
	sitePattern := filepath.Join("..", "..", "..", "..", "docs", "site", "*.md")
	siteDocs, err := filepath.Glob(sitePattern)
	if err != nil {
		t.Fatalf("glob %s: %v", sitePattern, err)
	}
	if len(siteDocs) == 0 {
		t.Fatalf("glob %s matched 0 files", sitePattern)
	}
	slices.Sort(siteDocs)

	files := append([]string{filepath.Join("..", "..", "..", "..", "README.md")}, siteDocs...)
	for _, rel := range files {
		t.Run(filepath.Base(rel), func(t *testing.T) {
			data, err := os.ReadFile(rel)
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			checkStaleText(t, rel, string(data))
		})
	}
}

// TestMCPPolicyNoStaleDrift verifies that every row in mcp.Table resolves to a
// live runnable command in newRootCmd() and that every tool and argument
// description (including Cobra fallbacks) is free of stale drift.
func TestMCPPolicyNoStaleDrift(t *testing.T) {
	root := newRootCmd()
	if len(mcp.Table) == 0 {
		t.Fatal("mcp.Table is empty")
	}
	for _, row := range mcp.Table {
		t.Run(row.Tool, func(t *testing.T) {
			words := strings.Fields(row.Path)
			cmd, rest, err := root.Find(words)
			if err != nil || cmd == root || len(rest) > 0 {
				t.Fatalf("mcp.Table[%q].Path = %q did not resolve cleanly (rest=%v, err=%v)", row.Tool, row.Path, rest, err)
			}
			if !cmd.Runnable() {
				t.Fatalf("mcp.Table[%q].Path = %q resolved to non-runnable command %q", row.Tool, row.Path, cmd.CommandPath())
			}

			desc := row.Description
			if desc == "" {
				desc = strings.TrimSpace(cmd.Short + "\n\n" + cmd.Long)
			}
			checkStaleText(t, "mcp.Table["+row.Tool+"].Description", desc)

			for _, arg := range row.Args {
				if arg.Description != "" {
					checkStaleText(t, "mcp.Table["+row.Tool+"].Arg("+arg.Name+")", arg.Description)
				} else if arg.Flag != "" {
					flagName := strings.TrimLeft(arg.Flag, "-")
					var f *pflag.Flag
					if strings.HasPrefix(arg.Flag, "--") {
						f = cmd.Flags().Lookup(flagName)
						if f == nil {
							f = cmd.InheritedFlags().Lookup(flagName)
						}
					} else if len(flagName) == 1 {
						f = cmd.Flags().ShorthandLookup(flagName)
						if f == nil {
							f = cmd.InheritedFlags().ShorthandLookup(flagName)
						}
					}
					if f == nil {
						t.Errorf("mcp.Table[%q].Arg(%q) flag %q not found on %q", row.Tool, arg.Name, arg.Flag, cmd.CommandPath())
						continue
					}
					checkStaleText(t, "mcp.Table["+row.Tool+"].Arg("+arg.Name+" -> "+arg.Flag+")", f.Usage)
				}
			}
		})
	}
}

// TestHiddenCommandsExistInCommandTree validates documented recovery and
// shim-internal hidden commands against the live Cobra command tree and asserts
// they stay hidden from help-dump.
func TestHiddenCommandsExistInCommandTree(t *testing.T) {
	root := newRootCmd()
	dump := buildDump(root, displayVersion()).Root

	cases := []struct {
		path []string
	}{
		{path: []string{"op"}},
		{path: []string{"present", "open"}},
		{path: []string{"help-dump"}},
		{path: []string{"shell-init"}},
		{path: []string{"gig-context"}},
		{path: []string{"gui", "supervise"}},
		{path: []string{"operator", "run-exec"}},
	}

	for _, tc := range cases {
		name := strings.Join(tc.path, " ")
		t.Run(name, func(t *testing.T) {
			cmd, rest, err := root.Find(tc.path)
			if err != nil || cmd == root || len(rest) > 0 {
				t.Fatalf("hidden command %q failed to resolve (rest=%v, err=%v)", name, rest, err)
			}
			if !cmd.Hidden {
				t.Errorf("command %q has Hidden=false, want Hidden=true", cmd.CommandPath())
			}
			if !cmd.Runnable() {
				t.Errorf("hidden command %q is not runnable", cmd.CommandPath())
			}

			// Walk dump tree to verify it is excluded from help-dump.
			cur := dump
			foundInDump := true
			for _, seg := range tc.path {
				next, ok := childByName(cur, seg)
				if !ok {
					foundInDump = false
					break
				}
				cur = next
			}
			if foundInDump {
				t.Errorf("hidden command %q must not appear in help-dump", cmd.CommandPath())
			}
		})
	}
}
