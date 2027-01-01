package gridv2

import (
	"encoding/json"
	"path"
	"strings"
	"unicode"
)

const (
	// DefaultTerminalDisplayTitle is the neutral fallback for a terminal Tab when
	// neither an explicit title nor live agent/command/folder metadata exists.
	DefaultTerminalDisplayTitle = "Terminal"

	// DefaultPageDisplayTitle is the defensive fallback for an automatic Page
	// when no selected Tab can be resolved.
	DefaultPageDisplayTitle = "Page"
)

var knownCLIDisplayNames = map[string]string{
	"claude":             "Claude",
	"claude-code":        "Claude",
	"claudecode":         "Claude",
	"codex":              "Codex",
	"openai":             "Codex",
	"pi":                 "Pi",
	"gemini":             "Gemini",
	"gemini-cli":         "Gemini",
	"geminicli":          "Gemini",
	"copilot":            "Copilot",
	"githubcopilot":      "Copilot",
	"github-copilot-cli": "Copilot",
	"kimi":               "Kimi",
	"kimi-code":          "Kimi",
	"moonshot":           "Kimi",
	"opencode":           "OpenCode",
	"agy":                "Agy",
	"antigravity":        "Agy",
	"amp":                "Amp",
	"goose":              "Goose",
	"kilo":               "Kilo Code",
	"kilocode":           "Kilo Code",
	"qwen":               "Qwen",
	"qwen-code":          "Qwen",
	"cursor":             "Cursor",
	"cursor-agent":       "Cursor",
}

var shellExecutableNames = map[string]struct{}{
	"sh":         {},
	"bash":       {},
	"zsh":        {},
	"fish":       {},
	"dash":       {},
	"ash":        {},
	"ksh":        {},
	"mksh":       {},
	"tcsh":       {},
	"csh":        {},
	"nu":         {},
	"xonsh":      {},
	"elvish":     {},
	"pwsh":       {},
	"powershell": {},
	"cmd":        {},
	"login":      {},
}

var agentRuntimeWrappers = map[string]struct{}{
	"node":    {},
	"nodejs":  {},
	"bun":     {},
	"deno":    {},
	"python":  {},
	"python3": {},
	"npx":     {},
	"uv":      {},
	"env":     {},
}

// HasCustomTabTitle reports whether tab carries an explicit/manual title.
// Empty stored titles indicate automatic naming.
func HasCustomTabTitle(tab Tab) bool {
	return strings.TrimSpace(tab.Title) != ""
}

// HasCustomPageTitle reports whether page carries an explicit/manual title.
// Empty stored titles indicate automatic naming (following the Page's selected Tab).
func HasCustomPageTitle(page Page) bool {
	return strings.TrimSpace(page.Title) != ""
}

// ResolveTabDisplayTitle resolves the user-visible display name for a Tab:
//  1. Explicit/manual Tab.Title always wins verbatim.
//  2. Non-terminal Tabs preserve their kind fallback when untitled.
//  3. Automatic terminal Tabs resolve from reconciled live data:
//     a) Known running agent name (from sidecar, labels, or known CLI comm),
//     b) Non-shell foreground executable basename (never arguments or secrets),
//     c) Current working directory folder basename (live cwd, then spawn cwd),
//     d) Neutral fallback ("Terminal").
func ResolveTabDisplayTitle(tab Tab, term *ReconciledTerminal) string {
	if explicit := strings.TrimSpace(tab.Title); explicit != "" {
		return explicit
	}
	if tab.Kind != TabTerminal {
		//exhaustive:enforce
		switch tab.Kind {
		case TabWebview:
			return "Webview"
		case TabPlan:
			return "Plan"
		case TabSettings:
			return "Settings"
		case TabTerminal:
			// unreachable
		}
		return "Tab"
	}

	if term != nil && isLiveTerminalState(term.State) {
		fgExec := extractExecutableName(term.ForegroundComm)
		fgIsShell := fgExec != "" && isShellExecutable(fgExec)

		if agentName := resolveActiveAgentName(term, fgExec, fgIsShell); agentName != "" {
			return agentName
		}

		if fgExec != "" && !fgIsShell {
			if known, ok := resolveKnownAgentName(fgExec); ok {
				return known
			}
			return fgExec
		}

		if fgExec == "" && len(term.Argv) > 0 {
			if argv0 := extractExecutableName(term.Argv[0]); argv0 != "" && !isShellExecutable(argv0) {
				if known, ok := resolveKnownAgentName(argv0); ok {
					return known
				}
				return argv0
			}
		}
	}

	cwd := ""
	if term != nil && strings.TrimSpace(term.Cwd) != "" {
		cwd = term.Cwd
	} else if tab.Terminal != nil && tab.Terminal.Spawn != nil {
		cwd = tab.Terminal.Spawn.Cwd
	}
	if folder := resolveFolderName(cwd); folder != "" {
		return folder
	}

	return DefaultTerminalDisplayTitle
}

// ResolvePageSelectedTabID returns the Tab ID that represents page's own
// selection: the active Tab of its focused Pane, falling back to FocusedTabID,
// the top-left Pane's active Tab, or the first Tab in DFS order.
func ResolvePageSelectedTabID(page Page) string {
	if page.Layout == nil {
		return ""
	}
	if page.FocusedPaneID != "" {
		if fp := FindPaneByID(page.Layout, page.FocusedPaneID); fp != nil && fp.ActiveTabID != "" {
			return fp.ActiveTabID
		}
	}
	if page.FocusedTabID != "" {
		if FindPaneByTab(page.Layout, page.FocusedTabID) != nil {
			return page.FocusedTabID
		}
	}
	if tl := TopLeftPane(page.Layout); tl != nil && tl.ActiveTabID != "" {
		return tl.ActiveTabID
	}
	if ids := AllTabIDs(page.Layout); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// ResolvePageDisplayTitle resolves the user-visible display name for page:
//  1. Explicit/manual Page.Title always wins verbatim.
//  2. Automatic Pages follow their own selected Tab (using reconciled terminal
//     data when available; manually renamed Tabs still supply their name).
//  3. Neutral fallback ("Page") when no Tab exists.
func ResolvePageDisplayTitle(page Page, doc WorkspaceDoc, reconciledTabs map[string]ReconciledTab) string {
	if explicit := strings.TrimSpace(page.Title); explicit != "" {
		return explicit
	}
	selectedTabID := ResolvePageSelectedTabID(page)
	if selectedTabID != "" {
		if tab, ok := doc.Tabs[selectedTabID]; ok {
			var term *ReconciledTerminal
			if reconciledTabs != nil {
				if rt, rok := reconciledTabs[selectedTabID]; rok {
					term = rt.Terminal
				}
			}
			return ResolveTabDisplayTitle(tab, term)
		}
	}
	return DefaultPageDisplayTitle
}

func isLiveTerminalState(state TerminalLiveState) bool {
	return state == "" || state == TerminalLive
}

func resolveActiveAgentName(term *ReconciledTerminal, fgExec string, fgIsShell bool) string {
	if term == nil {
		return ""
	}

	// If the foreground process is directly a known agent CLI executable, use it.
	if fgExec != "" && !fgIsShell {
		if known, ok := resolveKnownAgentName(fgExec); ok {
			return known
		}
	}

	agent := term.Agent
	agentActivelyRunning := agent != nil && (agent.State == "active" || agent.State == "waiting")

	// When the shell itself is back in the foreground (and no agent is actively
	// running), ignore any stale sidecar left over from an exited agent session.
	if fgIsShell {
		shellOwnsFG := term.ShellPID > 0 && term.ForegroundPID > 0 && term.ForegroundPID == term.ShellPID
		if shellOwnsFG || !agentActivelyRunning {
			return ""
		}
	}

	// If an unrelated non-shell command (e.g. vim, cargo, htop) is running in the
	// foreground while the sidecar is idle/stale, let the foreground command win.
	if fgExec != "" && !fgIsShell && !agentActivelyRunning {
		samePID := agent != nil && agent.PID > 0 && term.ForegroundPID > 0 && agent.PID == term.ForegroundPID
		if !samePID && !isAgentRuntimeWrapper(fgExec) {
			return ""
		}
	}

	if agent != nil {
		if name := extractAgentProviderFromSession(agent.AgentSession); name != "" {
			return name
		}
		if ctxSession := extractAgentSessionFromContextUsage(agent.ContextUsage); ctxSession != "" {
			if name := extractAgentProviderFromSession(ctxSession); name != "" {
				return name
			}
		}
	}
	if term.Labels != nil {
		if name := extractAgentProviderFromSession(term.Labels["agent_cli"]); name != "" {
			return name
		}
		if name := extractAgentProviderFromSession(term.Labels["cli"]); name != "" {
			return name
		}
	}
	return ""
}

func isAgentRuntimeWrapper(execName string) bool {
	lower := strings.ToLower(strings.TrimSuffix(execName, ".exe"))
	if _, ok := agentRuntimeWrappers[lower]; ok {
		return true
	}
	// Claude Code on Linux sets /proc/<pid>/comm to its semver (e.g. "2.1.76").
	if len(lower) > 0 && lower[0] >= '0' && lower[0] <= '9' && strings.Contains(lower, ".") {
		return true
	}
	return false
}

func resolveKnownAgentName(raw string) (string, bool) {
	token := strings.ToLower(strings.TrimSuffix(extractExecutableName(raw), ".exe"))
	if token == "" {
		return "", false
	}
	name, ok := knownCLIDisplayNames[token]
	return name, ok
}

func extractAgentProviderFromSession(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChar(trimmed) {
		return ""
	}
	if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
		prefix := extractExecutableName(trimmed[:idx])
		if prefix == "" {
			return ""
		}
		lower := strings.ToLower(strings.TrimSuffix(prefix, ".exe"))
		if known, ok := knownCLIDisplayNames[lower]; ok {
			return known
		}
		if lower == "agent" || lower == "grid" {
			return ""
		}
		return capitalizeWord(prefix)
	}
	if known, ok := resolveKnownAgentName(trimmed); ok {
		return known
	}
	return ""
}

func extractAgentSessionFromContextUsage(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
			return ""
		}
		for _, key := range []string{"agentSession", "agent_session"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	parts := strings.Split(trimmed, "|")
	if len(parts) >= 7 && len(parts) <= 15 {
		return strings.TrimSpace(parts[5])
	}
	return ""
}

func extractExecutableName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, `"'`)
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || hasControlChar(trimmed) {
		return ""
	}
	// Take only the first whitespace-delimited token so arguments/secrets are
	// never exposed.
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	token := strings.Trim(fields[0], `"'`)
	if token == "" {
		return ""
	}
	// Strip path components (POSIX and Windows).
	normalized := strings.ReplaceAll(token, `\`, "/")
	base := path.Base(normalized)
	if base == "." || base == "/" {
		return ""
	}
	// Strip login-shell leading dash (e.g. "-zsh" -> "zsh").
	base = strings.TrimLeft(base, "-")
	base = strings.TrimSpace(base)
	if base == "" || strings.ContainsRune(base, '=') || hasControlChar(base) {
		return ""
	}
	return base
}

func isShellExecutable(execName string) bool {
	lower := strings.ToLower(strings.TrimSuffix(execName, ".exe"))
	_, ok := shellExecutableNames[lower]
	return ok
}

func resolveFolderName(cwd string) string {
	trimmed := strings.TrimSpace(cwd)
	if trimmed == "" || hasControlChar(trimmed) {
		return ""
	}
	normalized := strings.ReplaceAll(trimmed, `\`, "/")
	if strings.Trim(normalized, "/") == "" {
		return "/"
	}
	normalized = strings.TrimRight(normalized, "/")
	if normalized == "~" {
		return "~"
	}
	base := path.Base(normalized)
	if base == "." || base == "/" || base == "" {
		return ""
	}
	return base
}

func capitalizeWord(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return ""
	}
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
