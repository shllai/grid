package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"grid/internal/mcp"
)

// skillCoreLineBudget and skillTopicLineBudget are the hard line-count ceilings
// for the core bundle (≤200 lines) and topic pages (≤250 lines) per the shll
// `skill` standard. Agents load the core bundle every session and pull topics
// on demand, so both budgets are contracts, not suggestions.
const (
	skillCoreLineBudget  = 200
	skillTopicLineBudget = 250
)

// skillTopicsOverBudget are topics exempt from skillLineBudget. The operator
// topic is the operator chat's whole operating manual: one session per tmux
// server loads it once, it is never pulled into other agents' conversations,
// and cutting it to the budget removed the plan and status behaviours the
// chat needs. The matching amendment to the shll `skill` standard is
// sahil87/shll#106 (a one-line exemption for a session's operating-manual
// topic).
var skillTopicsOverBudget = map[string]bool{"operator": true}

const tutorialPublicPath = "tutorial/"

// Core and topic invocations print their embedded content byte-for-byte.
func TestSkillTopicsPrintByteIdentical(t *testing.T) {
	cases := []struct {
		name  string
		topic string
		want  []byte
	}{
		{name: "core", want: skillBundle},
		{name: "address", topic: "address", want: skillAddressTopic},
		{name: "change", topic: "change", want: skillChangeTopic},
		{name: "context", topic: "context", want: skillContextTopic},
		{name: "cron", topic: "cron", want: skillCronTopic},
		{name: "display", topic: "display", want: skillDisplayTopic},
		{name: "gui", topic: "gui", want: skillGuiTopic},
		{name: "code", topic: "code", want: skillCodeTopic},
		{name: "messaging", topic: "messaging", want: skillMessagingTopic},
		{name: "mux", topic: "mux", want: skillMuxTopic},
		{name: "operator", topic: "operator", want: skillOperatorTopic},
		{name: "plan", topic: "plan", want: skillPlanTopic},
		{name: "restore", topic: "restore", want: skillRestoreTopic},
		{name: tutorialTopicName, topic: tutorialTopicName, want: skillTutorialTopic},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr string
			var err error
			if tc.topic == "" {
				var outBuffer, errBuffer bytes.Buffer
				skillCmd := newSkillCmd()
				skillCmd.SetOut(&outBuffer)
				skillCmd.SetErr(&errBuffer)
				err = skillCmd.RunE(skillCmd, nil)
				stdout, stderr = outBuffer.String(), errBuffer.String()
			} else {
				stdout, stderr, err = runSkill(t, tc.topic)
			}
			if err != nil {
				t.Fatalf("skill %s RunE err = %v, want nil", tc.topic, err)
			}
			if !bytes.Equal([]byte(stdout), tc.want) {
				t.Errorf("stdout is not byte-identical (got %d bytes, want %d)", len(stdout), len(tc.want))
			}
			if stderr != "" {
				t.Errorf("skill %s wrote to stderr: %q", tc.topic, stderr)
			}
		})
	}
}

func TestSkillTopicsMatchCanonical(t *testing.T) {
	cases := []struct {
		name      string
		embedded  []byte
		canonical string
	}{
		{name: "core", embedded: skillBundle, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill.md")},
		{name: "address", embedded: skillAddressTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "address.md")},
		{name: "change", embedded: skillChangeTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "change.md")},
		{name: "context", embedded: skillContextTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "context.md")},
		{name: "cron", embedded: skillCronTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "cron.md")},
		{name: "display", embedded: skillDisplayTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "display.md")},
		{name: "gui", embedded: skillGuiTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "gui.md")},
		{name: "code", embedded: skillCodeTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "code.md")},
		{name: "messaging", embedded: skillMessagingTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "messaging.md")},
		{name: "mux", embedded: skillMuxTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "mux.md")},
		{name: "operator", embedded: skillOperatorTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "operator.md")},
		{name: "plan", embedded: skillPlanTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "plan.md")},
		{name: "restore", embedded: skillRestoreTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", "restore.md")},
		{name: tutorialTopicName, embedded: skillTutorialTopic, canonical: filepath.Join("..", "..", "..", "..", "docs", "site", "skill", tutorialTopicName+".md")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canonical, err := os.ReadFile(tc.canonical)
			if err != nil {
				t.Fatalf("read canonical %s: %v", tc.canonical, err)
			}
			if !bytes.Equal(tc.embedded, canonical) {
				t.Errorf("embedded skill content has drifted from canonical %s", tc.canonical)
			}
		})
	}
}

// countLines applies the line-budget definition to content with or without a
// trailing newline.
func countLines(b []byte) int {
	lines := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		lines++
	}
	return lines
}

// Every embedded skill page has its own line budget (core ≤200, topics ≤250).
func TestSkillTopicsWithinLineBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content []byte
		budget  int
	}{
		{name: "core", content: skillBundle, budget: skillCoreLineBudget},
		{name: "address", content: skillAddressTopic, budget: skillTopicLineBudget},
		{name: "change", content: skillChangeTopic, budget: skillTopicLineBudget},
		{name: "context", content: skillContextTopic, budget: skillTopicLineBudget},
		{name: "cron", content: skillCronTopic, budget: skillTopicLineBudget},
		{name: "display", content: skillDisplayTopic, budget: skillTopicLineBudget},
		{name: "gui", content: skillGuiTopic, budget: skillTopicLineBudget},
		{name: "code", content: skillCodeTopic, budget: skillTopicLineBudget},
		{name: "messaging", content: skillMessagingTopic, budget: skillTopicLineBudget},
		{name: "mux", content: skillMuxTopic, budget: skillTopicLineBudget},
		{name: "operator", content: skillOperatorTopic, budget: skillTopicLineBudget},
		{name: "plan", content: skillPlanTopic, budget: skillTopicLineBudget},
		{name: "restore", content: skillRestoreTopic, budget: skillTopicLineBudget},
		{name: tutorialTopicName, content: skillTutorialTopic, budget: skillTopicLineBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if lines := countLines(tc.content); lines > tc.budget && !skillTopicsOverBudget[tc.name] {
				t.Errorf("%s skill content is %d lines, over the %d-line budget", tc.name, lines, tc.budget)
			}
		})
	}
}

func TestTutorialPagesMatchTopic(t *testing.T) {
	canonicalPath := filepath.Join("..", "..", "..", "..", "docs", "site", "skill", tutorialTopicName+".md")
	canonical, err := os.ReadFile(canonicalPath)
	if err != nil {
		t.Fatalf("read canonical %s: %v", canonicalPath, err)
	}

	const tutorialPageName = "tutorial.html"
	for _, hash := range []string{"#ch1", "#ch2", "#ch3", "#ch4", "#ch5"} {
		ref := tutorialPublicPath + tutorialPageName + hash
		if !bytes.Contains(canonical, []byte(ref)) {
			t.Errorf("topic does not reference tutorial chapter %s", ref)
		}
	}

	refPattern := regexp.MustCompile(regexp.QuoteMeta(tutorialPublicPath) + `([A-Za-z0-9_.-]+\.html)`)
	for _, match := range refPattern.FindAllSubmatch(canonical, -1) {
		if name := string(match[1]); name != tutorialPageName {
			t.Errorf("topic references unexpected tutorial page %s", name)
		}
	}

	publicDir := filepath.Join("..", "..", "..", "..", "app", "frontend", "public", strings.TrimSuffix(tutorialPublicPath, "/"))
	entries, err := os.ReadDir(publicDir)
	if err != nil {
		t.Fatalf("read tutorial pages %s: %v", publicDir, err)
	}
	seen := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".html") {
			continue
		}
		if entry.Name() == tutorialPageName {
			seen = true
			continue
		}
		t.Errorf("tutorial page %s is not referenced by the topic", entry.Name())
	}
	if !seen {
		t.Errorf("tutorial page %s missing from %s", tutorialPageName, publicDir)
	}
}

// runSkill drives `grid skill [args...]` through the real cobra Execute() seam —
// not skillCmd.RunE directly — so the MaximumNArgs(1)+usageArgs validator and
// cobra's stderr error path are exercised exactly as they are in production. It
// returns (stdout, stderr, err); err is the value Execute() returns, which
// execute() would classify via exitCode. Buffers are attached to the shared
// rootCmd (children inherit its out/err), and root flag/arg state is reset first
// so a prior test's Execute() cannot bleed into this one.
func runSkill(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := newRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"skill"}, args...))
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

// TestSkillBareStillPrintsCoreBundle asserts bare `rk skill` (no arg) still
// prints ONLY the core bundle, byte-identical — never a topic page inlined.
func TestSkillBareStillPrintsCoreBundle(t *testing.T) {
	stdout, stderr, err := runSkill(t)
	if err != nil {
		t.Fatalf("skill RunE err = %v, want nil (exit 0)", err)
	}
	if stdout != string(skillBundle) {
		t.Error("bare `skill` stdout is not the core bundle byte-identical")
	}
	if stderr != "" {
		t.Errorf("skill wrote to stderr: %q", stderr)
	}
}

// TestSkillUnknownTopicFailsFast asserts `rk skill bogus` fails fast: empty
// stdout, the diagnostic emitted on STDERR (cobra's `Error:` line, since the
// command runs through Execute()), a non-nil usage-class error (exit 2) whose
// message names the valid topics — never a silent empty stdout with exit 0.
func TestSkillUnknownTopicFailsFast(t *testing.T) {
	stdout, stderr, err := runSkill(t, "bogus")
	if err == nil {
		t.Fatal("skill bogus err = nil, want a usage error")
	}
	if stdout != "" {
		t.Errorf("skill bogus wrote to stdout: %q, want empty", stdout)
	}
	if exitCode(err) != exitUsage {
		t.Errorf("skill bogus exit code = %d, want %d (usage)", exitCode(err), exitUsage)
	}
	for _, want := range []string{"unknown topic", "address, change, code, context, cron, display, gui, messaging, mux, operator, plan, restore, " + tutorialTopicName} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("skill bogus error %q missing %q", err.Error(), want)
		}
		if !strings.Contains(stderr, want) {
			t.Errorf("skill bogus stderr %q missing %q", stderr, want)
		}
	}
}

// TestSkillReservedTopicsEnumerates pins the toolkit-standard reserved topic:
// `rk skill topics` prints the content-topic names one per line (sorted, a
// trailing newline, nothing else) to stdout with empty stderr and exit 0 — the
// scriptable enumeration the shll composer reaches as `shll skill rk topics`.
func TestSkillReservedTopicsEnumerates(t *testing.T) {
	stdout, stderr, err := runSkill(t, "topics")
	if err != nil {
		t.Fatalf("skill topics err = %v, want nil (exit 0)", err)
	}
	want := strings.Join(skillTopicNames(), "\n") + "\n"
	if stdout != want {
		t.Errorf("skill topics stdout = %q, want %q", stdout, want)
	}
	if stderr != "" {
		t.Errorf("skill topics wrote to stderr: %q", stderr)
	}
}

// TestSkillReservedTopicsNameStaysReserved guards the reserved-name rule:
// `topics` must never become a content topic (no skillTopics key, no canonical
// page) — a key would leak it into skillTopicNames(), the Topics: help line,
// and the unknown-topic error message.
func TestSkillReservedTopicsNameStaysReserved(t *testing.T) {
	if _, ok := skillTopics[reservedTopicsName]; ok {
		t.Fatalf("skillTopics contains reserved name %q — the standard reserves it in every tool's topic namespace", reservedTopicsName)
	}
}

// TestSkillHelpEnumeratesTopics pins the help-text mandate: the long help
// carries a Topics: line naming every shipped content topic, so a caller
// consulting --help before paying the core bundle's context cost can see what
// exists. The line enumerates content topics only — never the reserved name.
func TestSkillHelpEnumeratesTopics(t *testing.T) {
	var topicsLine string
	for _, line := range strings.Split(newSkillCmd().Long, "\n") {
		if strings.HasPrefix(line, "Topics: ") {
			topicsLine = line
			break
		}
	}
	if want := "Topics: " + strings.Join(skillTopicNames(), ", "); topicsLine != want {
		t.Errorf("skillCmd.Long Topics: line = %q, want exactly %q", topicsLine, want)
	}
	for _, name := range skillTopicNames() {
		if name == reservedTopicsName {
			t.Errorf("skillTopicNames() includes reserved name %q", reservedTopicsName)
		}
	}
}

// TestSkillTooManyArgsFailsFast pins the MaximumNArgs(1)+usageArgs contract: a
// second positional arg is a usage error (exit 2) with empty stdout and the
// diagnostic on stderr — the validator rejects it before RunE runs, so no bundle
// is ever printed.
func TestSkillTooManyArgsFailsFast(t *testing.T) {
	stdout, stderr, err := runSkill(t, "display", "extra")
	if err == nil {
		t.Fatal("skill display extra err = nil, want a usage error")
	}
	if stdout != "" {
		t.Errorf("skill display extra wrote to stdout: %q, want empty", stdout)
	}
	if exitCode(err) != exitUsage {
		t.Errorf("skill display extra exit code = %d, want %d (usage)", exitCode(err), exitUsage)
	}
	if stderr == "" {
		t.Error("skill display extra wrote nothing to stderr, want the arg-count diagnostic")
	}
}

// TestSkillCoreIndexesEveryTopic pins discoverability: the core bundle is what
// an agent loads every session (and what the MCP server serves as its
// instructions), so a topic page it never names is a page no agent finds. Every
// shipped content topic must appear in the core bundle as `grid skill <topic>`.
func TestSkillCoreIndexesEveryTopic(t *testing.T) {
	for _, name := range skillTopicNames() {
		ref := "`grid skill " + name + "`"
		if !bytes.Contains(skillBundle, []byte(ref)) {
			t.Errorf("core bundle never names topic %q (want %s in its Topics index)", name, ref)
		}
	}
}

// skillTopicQuotedRe matches a quoted shell word. Quoted words are payloads
// (a message for `rk mux send`, a jq filter), never rk flags, so they are
// blanked before an invocation is parsed.
var skillTopicQuotedRe = regexp.MustCompile(`"[^"]*"|'[^']*'`)

// skillTopicPlaceholderRe matches a `<placeholder>` argument such as `<slug>`
// or `<absolute plan path>`. It is blanked like a quoted word so its `<` is not
// read as a redirect; a heredoc (`<<'EOF'`) and a real redirect (`< file`)
// never start with a letter after the `<`, so they still end the invocation.
var skillTopicPlaceholderRe = regexp.MustCompile(`<[A-Za-z][^<>]*>`)

// skillTopicOptionalRe matches an optional flag written in brackets, such as
// `[--mode <mode>]`; the brackets are dropped so the flag is still resolved.
var skillTopicOptionalRe = regexp.MustCompile(`\[(-[^\]]*)\]`)

// skillTopicCommandRe marks where a grid/xk/rk invocation starts in a fenced shell
// line: `grid `, `xk `, or `rk ` at line start or after whitespace, `(` or `$`.
var skillTopicCommandRe = regexp.MustCompile(`(?:^|[\s($])(?:grid|xk|rk) `)

// skillTopicSeparators end an invocation: a comment, pipe, list operator,
// subshell close, or redirect.
var skillTopicSeparators = []string{" #", " |", "&&", ";", ")", " >", " <"}

// skillTopicOptionalPlaceholderRe matches bracketed placeholders such as
// `[<tab_id|canonical_url>]` or `[json-arg…]` in inline syntax summaries.
var skillTopicOptionalPlaceholderRe = regexp.MustCompile(`\[[^-\]][^\]]*\]`)

// skillTopicInlineBacktickRe extracts single-line inline backtick spans from prose.
var skillTopicInlineBacktickRe = regexp.MustCompile("`([^`\n]+)`")

// skillTopicSubcmdAltRe matches tight subcommand alternation tokens such as
// `send|await|capture` or `create/move` (not URLs or filesystem paths).
var skillTopicSubcmdAltRe = regexp.MustCompile(`^[a-z][a-z0-9-]*(?:[|/][a-z][a-z0-9-]+)+$`)

// Fenced and inline backtick examples across the core bundle and every shipped
// topic must name commands and flags from the live tree.
func TestSkillTopicCommandsResolve(t *testing.T) {
	t.Run("core", func(t *testing.T) {
		assertSkillTopicExamples(t, skillBundle)
	})
	for _, topic := range skillTopicNames() {
		t.Run(topic, func(t *testing.T) {
			assertSkillTopicExamples(t, skillTopics[topic])
		})
	}
}

// The example parser keeps the flags after a placeholder, on a continued
// line and inside optional brackets, so a renamed flag there still fails.
func TestSkillTopicInvocationsKeepEveryFlag(t *testing.T) {
	page := "```sh\n" +
		"grid operator -L <slug> --dir <repo> --json   # comment\n" +
		"grid cron add \"<wake text>\" -L <slug> --once \\\n" +
		"  --role operator --fresh-after 1h\n" +
		"grid operator request spawn-task --text <task> [--session <s>] --json\n" +
		"grid context save --name operator <<'EOF_NOTE'\n" +
		"```\n"
	want := []string{
		"grid operator -L QUOTED --dir QUOTED --json",
		"grid cron add QUOTED -L QUOTED --once   --role operator --fresh-after 1h",
		"grid operator request spawn-task --text QUOTED --session QUOTED --json",
		"grid context save --name operator",
	}
	if got := skillTopicInvocations([]byte(page)); !slices.Equal(got, want) {
		t.Errorf("invocations = %q, want %q", got, want)
	}
}

func TestSkillTopicInlineInvocationsExpandAndKeepFlags(t *testing.T) {
	page := "Run `grid workspace show\\|update` or `grid tab create/move --json`, " +
		"assign via `grid operator assign --tab <tab_id> | --clear`, " +
		"and check `grid daemon supervise on [--now] | off | status [--json]`.\n" +
		"```sh\n" +
		"`grid ignored-inside-fence`\n" +
		"```\n"
	want := []string{
		"grid workspace show",
		"grid workspace update",
		"grid tab create --json",
		"grid tab move --json",
		"grid operator assign --tab QUOTED",
		"grid operator assign --clear",
		"grid daemon supervise on --now",
		"grid daemon supervise off",
		"grid daemon supervise status --json",
	}
	if got := skillTopicInlineInvocations([]byte(page)); !slices.Equal(got, want) {
		t.Errorf("inline invocations = %q, want %q", got, want)
	}
}

func assertSkillTopicExamples(t *testing.T, content []byte) {
	t.Helper()
	checkedFenced := 0
	for _, invocation := range skillTopicInvocations(content) {
		if assertSkillTopicCommand(t, invocation, true) {
			checkedFenced++
		}
	}
	if checkedFenced == 0 {
		t.Fatal("topic shows no grid commands in fenced blocks")
	}
	checkedInline := 0
	for _, invocation := range skillTopicInlineInvocations(content) {
		if assertSkillTopicCommand(t, invocation, false) {
			checkedInline++
		}
	}
	if checkedInline == 0 {
		t.Fatal("topic shows no inline backtick grid commands")
	}
}

// skillTopicInvocations returns every grid invocation in the content's fenced
// blocks, with continued lines joined, quoted words and placeholders blanked
// to QUOTED, optional-flag brackets dropped, and each cut at its first
// separator.
func skillTopicInvocations(content []byte) []string {
	var invocations []string
	inFence := false
	pending := ""
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			pending = ""
			continue
		}
		if !inFence {
			continue
		}
		if cont, ok := strings.CutSuffix(line, "\\"); ok {
			pending += cont
			continue
		}
		line, pending = pending+line, ""
		line = skillTopicQuotedRe.ReplaceAllString(line, "QUOTED")
		line = skillTopicPlaceholderRe.ReplaceAllString(line, "QUOTED")
		line = skillTopicOptionalRe.ReplaceAllString(line, "$1")
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		for _, loc := range skillTopicCommandRe.FindAllStringIndex(line, -1) {
			invocation := strings.TrimLeft(line[loc[0]:], " \t($")
			for _, sep := range skillTopicSeparators {
				if i := strings.Index(invocation, sep); i >= 0 {
					invocation = invocation[:i]
				}
			}
			invocations = append(invocations, strings.TrimSpace(invocation))
		}
	}
	return invocations
}

// skillTopicInlineInvocations extracts every inline backtick `grid ...`
// invocation from prose (outside fenced code blocks), expanding shorthand
// alternations (`a|b|c`, `a/b`, and `a | b` flag/subcommand branches) so every
// referenced command, subcommand, and flag is verified against newRootCmd().
func skillTopicInlineInvocations(content []byte) []string {
	var invocations []string
	inFence := false
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range skillTopicInlineBacktickRe.FindAllStringSubmatch(line, -1) {
			span := strings.TrimSpace(m[1])
			if !strings.HasPrefix(span, "grid ") && !strings.HasPrefix(span, "xk ") && !strings.HasPrefix(span, "rk ") {
				continue
			}
			invocations = append(invocations, expandInlineInvocation(span)...)
		}
	}
	return invocations
}

func expandInlineInvocation(span string) []string {
	s := strings.ReplaceAll(span, `\|`, `|`)
	s = skillTopicQuotedRe.ReplaceAllString(s, "QUOTED")
	s = skillTopicPlaceholderRe.ReplaceAllString(s, "QUOTED")
	s = skillTopicOptionalRe.ReplaceAllString(s, "$1")
	s = skillTopicOptionalPlaceholderRe.ReplaceAllString(s, "QUOTED")

	// Split spaced ` | ` alternation branches (e.g. `grid daemon supervise on --now | off | ...`
	// or `grid operator assign --tab QUOTED | --clear`).
	if strings.Contains(s, " | ") {
		parts := strings.Split(s, " | ")
		firstFields := strings.Fields(parts[0])
		if len(firstFields) < 2 {
			return []string{strings.TrimSpace(parts[0])}
		}
		// Check whether the branches alternate flags (branch 1 starts with `-`) or
		// subcommands (branch 1 starts with a word).
		secondFields := strings.Fields(parts[1])
		if len(secondFields) > 0 && strings.HasPrefix(secondFields[0], "-") {
			// Flag alternation: keep command words before the first flag as shared prefix.
			prefixEnd := 1
			for prefixEnd < len(firstFields) && !strings.HasPrefix(firstFields[prefixEnd], "-") && firstFields[prefixEnd] != "QUOTED" {
				prefixEnd++
			}
			prefix := strings.Join(firstFields[:prefixEnd], " ")
			out := []string{strings.TrimSpace(parts[0])}
			for _, branch := range parts[1:] {
				out = append(out, strings.TrimSpace(prefix+" "+strings.TrimSpace(branch)))
			}
			return out
		}
		// Subcommand alternation: share everything up to the last command word
		// before flags in parts[0] (e.g. `grid daemon supervise`).
		subcmdIdx := len(firstFields) - 1
		for i := 1; i < len(firstFields); i++ {
			if strings.HasPrefix(firstFields[i], "-") || firstFields[i] == "QUOTED" {
				subcmdIdx = i - 1
				break
			}
		}
		prefix := strings.Join(firstFields[:subcmdIdx], " ")
		out := []string{strings.TrimSpace(parts[0])}
		for _, branch := range parts[1:] {
			out = append(out, strings.TrimSpace(prefix+" "+strings.TrimSpace(branch)))
		}
		return out
	}

	// Expand tight `a|b|c` or `a/b` subcommand shorthands in command position.
	fields := strings.Fields(s)
	for i := 1; i < len(fields); i++ {
		f := fields[i]
		if strings.HasPrefix(f, "-") || f == "QUOTED" {
			break
		}
		if skillTopicSubcmdAltRe.MatchString(f) {
			sep := "|"
			if !strings.Contains(f, "|") {
				sep = "/"
			}
			alts := strings.Split(f, sep)
			out := make([]string, 0, len(alts))
			for _, alt := range alts {
				expanded := append(append([]string(nil), fields[:i]...), alt)
				expanded = append(expanded, fields[i+1:]...)
				out = append(out, strings.Join(expanded, " "))
			}
			return out
		}
	}
	return []string{strings.Join(fields, " ")}
}

// assertSkillTopicCommand resolves one grid invocation against rootCmd: the
// leading words must walk to a live command (a group command left with an
// unknown word fails; fenced blocks additionally require cmd.Runnable()), and
// every --long or -s flag token must be a local or inherited flag of that
// command. A bare `grid` with no command word (e.g. `command -v grid`) is a
// mention, not an invocation: it reports false and checks nothing.
func assertSkillTopicCommand(t *testing.T, invocation string, requireRunnable bool) bool {
	t.Helper()
	fields := strings.Fields(invocation)[1:]
	var words []string
	for _, f := range fields {
		if strings.HasPrefix(f, "-") || strings.ContainsAny(f, "<>$%=@~/:.") || f == "QUOTED" {
			break
		}
		words = append(words, f)
	}
	if len(words) == 0 {
		return false
	}
	root := newRootCmd()
	cmd, rest, err := root.Find(words)
	if err != nil || cmd == root {
		t.Errorf("%q: no grid command for %v (err %v)", invocation, words, err)
		return true
	}
	if cmd.HasSubCommands() && len(rest) > 0 {
		t.Errorf("%q: %q has no subcommand %q", invocation, cmd.CommandPath(), rest[0])
	}
	if requireRunnable && !cmd.Runnable() {
		t.Errorf("%q: %q is not runnable", invocation, cmd.CommandPath())
	}
	cmd.InitDefaultHelpFlag()
	for _, f := range fields {
		if f == "--" {
			break
		}
		var flagFound bool
		switch {
		case strings.HasPrefix(f, "--"):
			name := strings.SplitN(strings.TrimPrefix(f, "--"), "=", 2)[0]
			flagFound = cmd.Flags().Lookup(name) != nil || cmd.InheritedFlags().Lookup(name) != nil
		case len(f) == 2 && f[0] == '-':
			short := f[1:]
			flagFound = cmd.Flags().ShorthandLookup(short) != nil || cmd.InheritedFlags().ShorthandLookup(short) != nil
		default:
			continue
		}
		if !flagFound {
			t.Errorf("%q: %q has no flag %s", invocation, cmd.CommandPath(), f)
		}
	}
	return true
}

// skillMCPCallRe finds backticked MCP tool calls written as `tool(arg1, arg2)`
// or `tool(arg: "value")` across any skill page.
var skillMCPCallRe = regexp.MustCompile("`([a-z][a-z0-9_]*)\\(([^)`\n]*)\\)`")

// TestSkillMCPToolsResolve guards every MCP tool reference across the core
// skill bundle and all shipped topic pages against the compiled-in mcp.Table:
// every backticked `tool(input, …)` or `tool(input: …)` call must name a live
// MCP tool and valid inputs for that tool, and the restore topic's `## Over MCP`
// section must remain populated.
func TestSkillMCPToolsResolve(t *testing.T) {
	inputs := map[string]map[string]bool{}
	for _, row := range mcp.Table {
		names := map[string]bool{}
		for _, arg := range row.Args {
			if arg.Name != "" {
				names[arg.Name] = true
			}
		}
		inputs[row.Tool] = names
	}

	checkPage := func(t *testing.T, text string) int {
		t.Helper()
		var prose strings.Builder
		inFence := false
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				continue
			}
			if !inFence {
				prose.WriteString(line)
				prose.WriteByte('\n')
			}
		}
		calls := skillMCPCallRe.FindAllStringSubmatch(prose.String(), -1)
		for _, call := range calls {
			tool, rawArgs := call[1], call[2]
			names, ok := inputs[tool]
			if !ok {
				t.Errorf("%s: no MCP tool %q in mcp.Table", call[0], tool)
				continue
			}
			for _, part := range strings.Split(rawArgs, ",") {
				arg := strings.TrimSpace(part)
				if arg == "" {
					continue
				}
				if k, _, hasColon := strings.Cut(arg, ":"); hasColon {
					arg = strings.TrimSpace(k)
				}
				if !names[arg] {
					t.Errorf("%s: tool %q has no input %q", call[0], tool, arg)
				}
			}
		}
		return len(calls)
	}

	t.Run("core", func(t *testing.T) {
		if n := checkPage(t, string(skillBundle)); n == 0 {
			t.Error("core bundle has no backticked MCP tool(...) references")
		}
	})
	for _, topic := range skillTopicNames() {
		t.Run(topic, func(t *testing.T) {
			n := checkPage(t, string(skillTopics[topic]))
			if topic == "restore" {
				if !strings.Contains(string(skillTopics[topic]), "\n## Over MCP\n") {
					t.Fatal("restore topic has no `## Over MCP` section")
				}
				if n == 0 {
					t.Fatal("restore topic shows no tool(input) calls")
				}
			}
			if topic == "change" && n == 0 {
				t.Fatal("change topic shows no MCP tool(input) calls")
			}
		})
	}
}

// TestSkillCoreNamesTopicTool pins MCP discovery: the core bundle is the MCP
// server's instructions and its Topics index reads `rk skill <topic>`, which
// an MCP-only agent cannot run, so the bundle must name the tool that serves
// the same pages.
func TestSkillCoreNamesTopicTool(t *testing.T) {
	if !bytes.Contains(skillBundle, []byte("`skill_topic`")) {
		t.Error("core bundle never names the `skill_topic` MCP tool")
	}
}

// The operator topic loads its tool knowledge from the installed bundles,
// deterministically, the way the legacy skill's helper partials did.
func TestOperatorTopicLoadsToolBundles(t *testing.T) {
	topic := string(skillTopics["operator"])
	for _, want := range []string{"## Tools", "`shll skill`", "`grid skill`", "`shll skill fab-kit`", "`shll skill <tool>`"} {
		if !strings.Contains(topic, want) {
			t.Errorf("operator topic missing %q", want)
		}
	}
}

// The operator topic's worktree commands match the run rules: wt makes and
// removes temporary worktrees, hand spawns pass their base through riff, and
// raw git worktree commands never appear.
func TestOperatorTopicWorktreeCommands(t *testing.T) {
	topic := string(skillTopics["operator"])
	for _, want := range []string{
		"grid riff -- --base origin/<branch> --fetch", "--kind pane",
		"wt create --temp <observed-head-sha> --fetch --json", "wt delete <tmp-name> --non-interactive",
		"grid riff -- --pr <n>", "`wt` refuses `--reuse` together with `--base` or `--fetch`",
	} {
		if !strings.Contains(topic, want) {
			t.Errorf("operator topic missing %q", want)
		}
	}
	if strings.Contains(topic, "git worktree") {
		t.Error("operator topic still carries a raw `git worktree` command")
	}
}

// TestSkillConductorRemoved pins the removal of the deprecated
// `grid skill conductor` redirect: it now fails fast as an unknown topic (exit 2).
func TestSkillConductorRemoved(t *testing.T) {
	stdout, stderr, err := runSkill(t, "conductor")
	if err == nil {
		t.Fatal("skill conductor err = nil, want usage error")
	}
	if stdout != "" {
		t.Errorf("skill conductor wrote to stdout: %q, want empty", stdout)
	}
	if exitCode(err) != exitUsage {
		t.Errorf("skill conductor exit code = %d, want %d (usage)", exitCode(err), exitUsage)
	}
	if !strings.Contains(stderr, "unknown topic") {
		t.Errorf("stderr = %q, want unknown topic diagnostic", stderr)
	}
	if _, listed := skillTopics["conductor"]; listed {
		t.Error("conductor must not remain in skillTopics")
	}
}

// TestOperatorHostSkillRules pins the unified role-based Operator skill contracts:
// role-based tab_<12> Host & Plan Operators, atomic takeover, headless chores,
// context memory, single-host Workspace + multi-plan lifecycle, Plan Machine
// coordination, ad-hoc triage, and zero Conductor-era or grid-daemon drift.
func TestOperatorHostSkillRules(t *testing.T) {
	topic := string(skillTopics["operator"])
	for _, want := range []string{
		"tab_<12>",
		"host_operator_tab_id",
		"operator_tab_id",
		"grid operator assign",
		"grid operator status",
		"grid plan bindings operator",
		"ephemeral one-shot headless chores",
		"grid context load operator",
		"grid context save --name operator",
		"grid workspace show --json",
		"grid plan bind <org:project> --json",
		"grid plan unbind <org:project> --json",
		"grid plan bindings --json",
		"grid term list --json",
		"--role operator",
		"--respawn grid --respawn operator --fresh-after 1h",
		"tmux -L <workspace> kill-server",
		"grid plan list --json",
		"grid plan show <project-id> --json",
		"grid plan inbox <project-id> --json",
		"grid plan answer <KEY>",
		"grid plan reject <KEY>",
		"grid plan propose",
		"grid plan tick",
		"grid operator track list --json",
		"grid operator wake",
		"grid operator brief",
		"grid operator autopilot queue",
		"grid operator autopilot status --json",
	} {
		if !strings.Contains(topic, want) {
			t.Errorf("operator topic missing %q", want)
		}
	}
	for _, banned := range []string{"_rk-operator", "conductor-plan", "depends_on", "_rk-conductor", "xk conductor", "grid-daemon", "git worktree"} {
		if strings.Contains(topic, banned) {
			t.Errorf("operator topic carries retired/banned %q", banned)
		}
	}
}

// TestPlanTopicRules pins the Plan Machine contracts documented by
// `grid skill plan`: project policy keys, whole-plan placement on multi-plan
// host bindings (`host_<12>`), `owner_host` fencing & deliberate handoff,
// missing-repo recovery via `hop` + `op_id` retry reconciliation, single-owner
// kinds and the 1-PR leaf rule, Chart in Tab guardrails, fog graduation via
// `grid plan propose` (Backlog-only), the full CLI verb set, and first-class
// Plan & Settings Tabs.
func TestPlanTopicRules(t *testing.T) {
	topic := string(skillTopics["plan"])
	for _, want := range []string{
		"host_<12>",
		"tab_<12>",
		"plan_bindings",
		"## Goal",
		"## Policy",
		"**authority:**",
		"**merge_mode:**",
		"**review_cap:**",
		"**default_repo:**",
		"**owner_host:**",
		"--owner-host",
		"never fails over automatically",
		"1 build leaf = 1 repo = 1 PR",
		"--parent",
		"grid plan issue block",
		"Never write before confirmation",
		"NEVER mark `Done`",
		"grid plan propose",
		"no `--state` flag",
		"Backlog",
		"grid plan auth",
		"grid plan init",
		"grid plan list",
		"grid plan bind",
		"grid plan unbind",
		"grid plan bindings",
		"grid plan show",
		"grid plan frontier",
		"grid plan tick",
		"grid plan inbox",
		"grid plan clear",
		"grid plan answer",
		"grid plan reject",
		"grid plan retry",
		"--clone",
		"--clone-url",
		"--op-id",
		"GET /api/grid/ops/{opId}",
		"grid plan result",
		"grid plan chart",
		"grid plan policy",
		"grid plan map update",
		"grid plan project create",
		"grid plan milestone list",
		"grid plan milestone create",
		"grid plan milestone assign",
		"grid plan issue duplicate",
		"grid plan issue supersede",
		"grid plan issue relate",
		"grid plan issue unrelate",
		"--dry-run",
		"strictly separate from dispatch",
		"Project Milestones",
		"`blocks`",
		"`related`",
		"built-in Linear defaults only",
		"derived from open GitHub PR state",
		"Needs You",
		"needs-you",
		"grid tab create --kind plan",
		"Settings Tab → Hosts",
		`skill_topic(topic: "plan")`,
	} {
		if !strings.Contains(topic, want) {
			t.Errorf("plan topic missing %q", want)
		}
	}
}

func TestSkillCanonicalTabURLCoverage(t *testing.T) {
	checks := []struct {
		name    string
		content []byte
		wants   []string
	}{
		{
			name:    "address",
			content: skillAddressTopic,
			wants:   []string{"grid tab url", "grid whoami", "GRID_MCP_TOOL_CHILD=1", "grid tab resolve", "grid op <op_id>"},
		},
		{
			name:    "core",
			content: skillBundle,
			wants:   []string{"grid tab url", "grid term", "grid op <op_id>", "grid skill address"},
		},
		{
			name:    "messaging",
			content: skillMessagingTopic,
			wants:   []string{"## Paste-a-URL handoff pattern", "grid tab url", "grid term capture https://", "GRID_MCP_TOOL_CHILD=1"},
		},
		{
			name:    "mux",
			content: skillMuxTopic,
			wants:   []string{"grid term send", "grid term capture", "grid term await", "grid term kill", "grid term list", "grid term respawn"},
		},
		{
			name:    "operator",
			content: skillOperatorTopic,
			wants:   []string{"Speak canonical tab URLs natively", "tab_url", "grid tab show", "grid term capture"},
		},
		{
			name:    "context",
			content: skillContextTopic,
			wants:   []string{"`tab_url`", "grid term capture", "grid tab show"},
		},
		{
			name:    "display",
			content: skillDisplayTopic,
			wants:   []string{"grid tab url", "grid tab create --kind webview"},
		},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			text := string(tc.content)
			for _, want := range tc.wants {
				if !strings.Contains(text, want) {
					t.Errorf("%s skill content missing %q", tc.name, want)
				}
			}
		})
	}
}

// TestOperatorMultiHostFederationRules pins the multi-host placement, fleet
// triage, Linear single-owner fencing, and 1-hop delegation rules documented
// in `grid skill operator`.
func TestOperatorMultiHostFederationRules(t *testing.T) {
	topic := string(skillTopics["operator"])
	for _, want := range []string{
		"## Multi-host federation",
		"~/.config/grid/hosts.yaml",
		"grid hosts list --json",
		"grid operator fleet --json",
		"partial: true",
		"Needs You",
		"owner_host",
		"grid plan bind",
		"grid plan unbind",
		"grid plan bindings",
		"grid plan tick",
		"1-hop delegation",
		"GRID_MCP_TOOL_CHILD=1",
	} {
		if !strings.Contains(topic, want) {
			t.Errorf("operator topic missing %q", want)
		}
	}
}
