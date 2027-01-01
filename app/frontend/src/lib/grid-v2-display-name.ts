/**
 * Single display-name resolver for Grid Pages v2 Tabs and Pages (`SHL-209`).
 *
 * Mirrors `app/backend/internal/gridv2/display_title.go` so backend and frontend
 * always compute identical names from durable stored titles + reconciled
 * terminal data (`agent`, `foreground_comm`, `cwd`).
 *
 * Durable distinction:
 * - Non-empty stored `title` = explicit / manual name (always wins, even when
 *   matching a former default like `"Terminal"`, `"grid"`, or `"New Solo"`).
 * - Empty stored `title` (`""`) = automatic name:
 *   - Terminal Tab: current agent name -> foreground executable basename (never
 *     arguments or secrets) -> current folder basename -> `"Terminal"`.
 *   - Page: follows its own selected Tab (active Tab of its focused Pane,
 *     remembered independently for inactive Pages).
 */

import { CLI_DISPLAY_NAME, type CliIconId } from "@/components/cli-icons";
import {
  allTabIds,
  findPaneById,
  findPaneByTab,
  topLeftPane,
  type PageV2,
  type ReconciledTabV2,
  type ReconciledTerminalV2,
  type TabV2,
  type WorkspaceDocV2,
} from "@/types/grid-v2";

export const DEFAULT_TERMINAL_DISPLAY_TITLE = "Terminal";
export const DEFAULT_PAGE_DISPLAY_TITLE = "Page";

const KNOWN_CLI_ALIASES: Readonly<Record<string, Exclude<CliIconId, "agent" | "terminal">>> = {
  claude: "claude",
  "claude-code": "claude",
  claudecode: "claude",
  codex: "codex",
  openai: "codex",
  pi: "pi",
  gemini: "gemini",
  "gemini-cli": "gemini",
  geminicli: "gemini",
  copilot: "copilot",
  githubcopilot: "copilot",
  "github-copilot-cli": "copilot",
  kimi: "kimi",
  "kimi-code": "kimi",
  moonshot: "kimi",
  opencode: "opencode",
  agy: "agy",
  antigravity: "agy",
  amp: "amp",
  goose: "goose",
  kilo: "kilocode",
  kilocode: "kilocode",
  qwen: "qwen",
  "qwen-code": "qwen",
  cursor: "cursor",
  "cursor-agent": "cursor",
};

const SHELL_EXECUTABLE_NAMES = new Set([
  "sh",
  "bash",
  "zsh",
  "fish",
  "dash",
  "ash",
  "ksh",
  "mksh",
  "tcsh",
  "csh",
  "nu",
  "xonsh",
  "elvish",
  "pwsh",
  "powershell",
  "cmd",
  "login",
]);

const AGENT_RUNTIME_WRAPPERS = new Set([
  "node",
  "nodejs",
  "bun",
  "deno",
  "python",
  "python3",
  "npx",
  "uv",
  "env",
]);

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

function stripExeSuffix(value: string): string {
  const lower = value.toLowerCase();
  return lower.endsWith(".exe") ? lower.slice(0, -4) : lower;
}

function capitalizeWord(value: string): string {
  if (!value) return "";
  return value.charAt(0).toUpperCase() + value.slice(1);
}

function extractExecutableName(raw: string | undefined): string {
  if (!raw) return "";
  let trimmed = raw.trim().replace(/^["']+|["']+$/g, "").trim();
  if (!trimmed || hasControlChar(trimmed)) return "";
  // Take ONLY the first whitespace-delimited token so arguments/secrets are never exposed.
  const firstToken = trimmed.split(/\s+/)[0]?.replace(/^["']+|["']+$/g, "") ?? "";
  if (!firstToken) return "";
  const normalized = firstToken.replace(/\\/g, "/");
  const slashIdx = normalized.lastIndexOf("/");
  let base = slashIdx >= 0 ? normalized.slice(slashIdx + 1) : normalized;
  if (base === "." || base === "/") return "";
  // Strip login-shell leading dashes (e.g. "-zsh" -> "zsh").
  base = base.replace(/^-+/, "").trim();
  if (!base || base.includes("=") || hasControlChar(base)) return "";
  return base;
}

function isShellExecutable(execName: string): boolean {
  return SHELL_EXECUTABLE_NAMES.has(stripExeSuffix(execName));
}

function isAgentRuntimeWrapper(execName: string): boolean {
  const lower = stripExeSuffix(execName);
  if (AGENT_RUNTIME_WRAPPERS.has(lower)) return true;
  // Claude Code on Linux sets /proc/<pid>/comm to its semver (e.g. "2.1.76").
  if (lower.length > 0 && lower[0] >= "0" && lower[0] <= "9" && lower.includes(".")) {
    return true;
  }
  return false;
}

function resolveKnownAgentName(raw: string | undefined): string | undefined {
  const token = stripExeSuffix(extractExecutableName(raw));
  if (!token) return undefined;
  const alias = KNOWN_CLI_ALIASES[token];
  return alias ? CLI_DISPLAY_NAME[alias] : undefined;
}

function extractAgentProviderFromSession(raw: string | undefined): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed || hasControlChar(trimmed)) return undefined;
  const colonIdx = trimmed.indexOf(":");
  if (colonIdx > 0) {
    const prefix = extractExecutableName(trimmed.slice(0, colonIdx));
    if (!prefix) return undefined;
    const lower = stripExeSuffix(prefix);
    const alias = KNOWN_CLI_ALIASES[lower];
    if (alias) return CLI_DISPLAY_NAME[alias];
    if (lower === "agent" || lower === "grid") return undefined;
    return capitalizeWord(prefix);
  }
  return resolveKnownAgentName(trimmed);
}

function extractAgentSessionFromContextUsage(raw: string | undefined): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  if (trimmed.startsWith("{")) {
    try {
      const parsed = JSON.parse(trimmed) as Record<string, unknown>;
      const session = parsed.agentSession ?? parsed.agent_session;
      return typeof session === "string" && session.trim() ? session.trim() : undefined;
    } catch {
      return undefined;
    }
  }
  const parts = trimmed.split("|");
  if (parts.length >= 7 && parts.length <= 15) {
    const session = parts[5]?.trim();
    return session || undefined;
  }
  return undefined;
}

function resolveFolderName(cwd: string | undefined): string | undefined {
  if (!cwd) return undefined;
  const trimmed = cwd.trim();
  if (!trimmed || hasControlChar(trimmed)) return undefined;
  const normalized = trimmed.replace(/\\/g, "/");
  if (/^\/+$/.test(normalized)) return "/";
  const withoutTrailing = normalized.replace(/\/+$/, "");
  if (withoutTrailing === "~") return "~";
  const slashIdx = withoutTrailing.lastIndexOf("/");
  const base = slashIdx >= 0 ? withoutTrailing.slice(slashIdx + 1) : withoutTrailing;
  if (!base || base === "." || base === "/") return undefined;
  return base;
}

function isLiveTerminalState(state: ReconciledTerminalV2["state"] | undefined): boolean {
  return state === undefined || state === "live";
}

function resolveActiveAgentName(
  term: ReconciledTerminalV2,
  fgExec: string,
  fgIsShell: boolean,
): string | undefined {
  if (fgExec && !fgIsShell) {
    const known = resolveKnownAgentName(fgExec);
    if (known) return known;
  }

  const agent = term.agent;
  const agentActivelyRunning =
    agent?.state === "active" || agent?.state === "waiting";

  if (fgIsShell) {
    const shellOwnsFg =
      term.shell_pid !== undefined &&
      term.shell_pid > 0 &&
      term.foreground_pid !== undefined &&
      term.foreground_pid > 0 &&
      term.foreground_pid === term.shell_pid;
    if (shellOwnsFg || !agentActivelyRunning) {
      return undefined;
    }
  }

  if (fgExec && !fgIsShell && !agentActivelyRunning) {
    const samePid =
      agent?.pid !== undefined &&
      agent.pid > 0 &&
      term.foreground_pid !== undefined &&
      term.foreground_pid > 0 &&
      agent.pid === term.foreground_pid;
    if (!samePid && !isAgentRuntimeWrapper(fgExec)) {
      return undefined;
    }
  }

  if (agent) {
    const fromSession = extractAgentProviderFromSession(agent.agent_session);
    if (fromSession) return fromSession;
    const ctxSession = extractAgentSessionFromContextUsage(agent.context_usage);
    const fromCtx = extractAgentProviderFromSession(ctxSession);
    if (fromCtx) return fromCtx;
  }
  if (term.labels) {
    const fromLabel =
      extractAgentProviderFromSession(term.labels.agent_cli) ??
      extractAgentProviderFromSession(term.labels.cli);
    if (fromLabel) return fromLabel;
  }
  return undefined;
}

function unwrapReconciledTerminal(
  reconciled: ReconciledTabV2 | ReconciledTerminalV2 | null | undefined,
): ReconciledTerminalV2 | undefined {
  if (!reconciled) return undefined;
  if ("kind" in reconciled) {
    return reconciled.terminal;
  }
  return reconciled;
}

/** True when the Tab has a durable explicit/manual title rather than automatic naming. */
export function hasCustomTabTitle(tab: Pick<TabV2, "title"> | null | undefined): boolean {
  return Boolean(tab && tab.title.trim().length > 0);
}

/** True when the Page has a durable explicit/manual title rather than automatic naming. */
export function hasCustomPageTitle(page: Pick<PageV2, "title"> | null | undefined): boolean {
  return Boolean(page && page.title.trim().length > 0);
}

/**
 * Resolve the user-visible display name for a Tab.
 */
export function resolveTabDisplayTitle(
  tab: TabV2,
  reconciled?: ReconciledTabV2 | ReconciledTerminalV2 | null,
): string {
  const explicit = tab.title.trim();
  if (explicit) return explicit;

  if (tab.kind !== "terminal") {
    switch (tab.kind) {
      case "webview":
        return "Webview";
      case "plan":
        return "Plan";
      case "settings":
        return "Settings";
    }
  }

  const term = unwrapReconciledTerminal(reconciled);
  if (term && isLiveTerminalState(term.state)) {
    const fgExec = extractExecutableName(term.foreground_comm);
    const fgIsShell = fgExec.length > 0 && isShellExecutable(fgExec);

    const agentName = resolveActiveAgentName(term, fgExec, fgIsShell);
    if (agentName) return agentName;

    if (fgExec && !fgIsShell) {
      return resolveKnownAgentName(fgExec) ?? fgExec;
    }

    if (!fgExec && term.argv && term.argv.length > 0) {
      const argv0 = extractExecutableName(term.argv[0]);
      if (argv0 && !isShellExecutable(argv0)) {
        return resolveKnownAgentName(argv0) ?? argv0;
      }
    }
  }

  const cwd =
    (term?.cwd && term.cwd.trim() ? term.cwd : undefined) ??
    tab.terminal?.spawn?.cwd;
  const folder = resolveFolderName(cwd);
  if (folder) return folder;

  return DEFAULT_TERMINAL_DISPLAY_TITLE;
}

/**
 * Resolve the Tab ID representing a Page's own selection (the active Tab of its
 * focused Pane, remembered independently even when the Page is inactive).
 */
export function resolvePageSelectedTabId(page: PageV2): string | undefined {
  if (!page.layout) return undefined;
  if (page.focused_pane_id) {
    const fp = findPaneById(page.layout, page.focused_pane_id);
    if (fp?.active_tab_id) return fp.active_tab_id;
  }
  if (page.focused_tab_id && findPaneByTab(page.layout, page.focused_tab_id)) {
    return page.focused_tab_id;
  }
  const tl = topLeftPane(page.layout);
  if (tl?.active_tab_id) return tl.active_tab_id;
  return allTabIds(page.layout)[0];
}

/**
 * Resolve the user-visible display name for a Page:
 * - Explicit/manual `page.title` stays fixed.
 * - Automatic (`page.title === ""`) follows the Page's own selected Tab.
 */
export function resolvePageDisplayTitle(
  page: PageV2,
  workspace: WorkspaceDocV2,
  reconciledTabs?: Record<string, ReconciledTabV2>,
): string {
  const explicit = page.title.trim();
  if (explicit) return explicit;

  const selectedTabId = resolvePageSelectedTabId(page);
  if (selectedTabId) {
    const tab = workspace.tabs[selectedTabId];
    if (tab) {
      return resolveTabDisplayTitle(tab, reconciledTabs?.[selectedTabId]);
    }
  }
  return DEFAULT_PAGE_DISPLAY_TITLE;
}
