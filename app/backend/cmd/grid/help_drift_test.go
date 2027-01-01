package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type stalePattern struct {
	name string
	re   *regexp.Regexp
	// allowLine exempts genuine runtime wire markers or external/internal tokens
	// that intentionally remain in the codebase.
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
		re:   regexp.MustCompile(`(\.config/hexokit|XDG_STATE_HOME/hexokit|\.local/state/hexokit|\$HOME/\.local/state/hexokit)`),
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
			// Preserve genuine comparisons or coexistence notes if any, none needed in skill/help.
			return strings.Contains(line, "isolated from HexoKit")
		},
	},
	{
		name: "stale xk serve -d",
		re:   regexp.MustCompile(`\bserve -d\b`),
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
// and old /plan/$id or Settings -> Remote references.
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

// TestBuiltCLIHelpNoStaleDrift walks every visible command in newRootCmd() and
// flags stale xk/rk/hexokit commands, ~/.config/hexokit paths, retired
// per-workspace gmuxd or rk-daemon instructions, and Settings -> Remote labels.
func TestBuiltCLIHelpNoStaleDrift(t *testing.T) {
	root := newRootCmd()
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if !includeInDump(cmd) {
			return
		}
		path := cmd.CommandPath()
		checkStaleText(t, path+" (Short)", cmd.Short)
		checkStaleText(t, path+" (Long)", cmd.Long)
		checkStaleText(t, path+" (Example)", cmd.Example)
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

// TestPublishedOverviewDocsNoStaleEngineDrift ensures top-level Grid docs
// describe the single host Workspace + single lazy gmuxd engine accurately
// while preserving genuine coexistence references to HexoKit.
func TestPublishedOverviewDocsNoStaleEngineDrift(t *testing.T) {
	overviewPatterns := make([]stalePattern, 0, len(staleDocAndHelpPatterns))
	for _, p := range staleDocAndHelpPatterns {
		if p.name == "stale HexoKit product name" {
			continue
		}
		overviewPatterns = append(overviewPatterns, p)
	}
	for _, rel := range []string{
		filepath.Join("..", "..", "..", "..", "docs", "site", "install.md"),
		filepath.Join("..", "..", "..", "..", "README.md"),
	} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for lineNo, line := range strings.Split(string(data), "\n") {
			for _, p := range overviewPatterns {
				if p.re.MatchString(line) {
					if p.allowLine != nil && p.allowLine(line) {
						continue
					}
					t.Errorf("%s:%d: %s: %s", rel, lineNo+1, p.name, strings.TrimSpace(line))
				}
			}
		}
	}
}
