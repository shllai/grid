import { useEffect, useMemo, useState, useSyncExternalStore } from "react";
import type { ProjectSession, WindowInfo } from "@/types";
import { DAEMON_SERVER, sendOperatorRequest, sendToWindow, uploadFile } from "@/api/client";
import {
  clearComposeDraft,
  getComposeDraft,
  pushComposeSentHistory,
  setComposeText,
  subscribeComposeDraft,
} from "@/lib/compose-draft-store";
import { entryKey } from "@/store/window-store";

/** Minimum trimmed query length before the palette's Ask-operator row appears. */
export const ASK_OPERATOR_MIN_QUERY = 3;

/** The resolved operator's live state mapped to the shared state-dot color. */
export const OPERATOR_STATE_DOT: Record<string, string> = {
  waiting: "bg-signal-yellow",
  active: "bg-accent-green",
};

export type OperatorWindowTarget = {
  window: WindowInfo;
  /** The window's session name — TerminalClient's `sessionName` prop. */
  sessionName: string;
};

/**
 * Find the operator window in one server's sessions payload. Ghost/optimistic
 * rows never carry `role`, so a plain field check suffices.
 */
export function findOperatorWindow(
  sessions: readonly ProjectSession[],
): OperatorWindowTarget | undefined {
  for (const session of sessions) {
    for (const win of session.windows) {
      if (win.role === "operator" && win.windowId !== "") {
        return { window: win, sessionName: session.name };
      }
    }
  }
  return undefined;
}

/**
 * Resolve the singleton Host Operator on `DAEMON_SERVER` (`grid-daemon`).
 */
export function resolveHostOperatorTarget(
  sessionsByServer: ReadonlyMap<string, readonly ProjectSession[]> | undefined,
): { server: string; target: OperatorWindowTarget | undefined } {
  return {
    server: DAEMON_SERVER,
    target: findOperatorWindow(sessionsByServer?.get(DAEMON_SERVER) ?? []),
  };
}

/** The palette fallback-row gate: zero matches, operator present, query at floor. */
export function shouldShowAskOperatorRow(
  query: string,
  matchCount: number,
  hasOperator: boolean,
): boolean {
  return matchCount === 0 && hasOperator && query.trim().length >= ASK_OPERATOR_MIN_QUERY;
}

export type OperatorChatContext =
  | { kind: "window"; server: string; windowId: string; name: string | null }
  | { kind: "plan"; slugId: string; name: string; workspace: string | null };

export type OperatorChatSubject = {
  server: string;
  windowId: string;
  name: string | null;
};

export type OperatorChatContextState = {
  context: OperatorChatContext | null;
  dismissed: boolean;
};

export type OperatorChatChipState = {
  subject: OperatorChatSubject | null;
  dismissed: boolean;
};

let chatContextState: OperatorChatContextState = { context: null, dismissed: false };
const chatChipListeners = new Set<() => void>();

function patchChatContext(next: OperatorChatContextState): void {
  chatContextState = next;
  for (const listener of chatChipListeners) listener();
}

function sameChatContextIdentity(
  prev: OperatorChatContext | null,
  next: OperatorChatContext | null,
): boolean {
  if (prev === null || next === null) return prev === next;
  if (prev.kind === "window" && next.kind === "window") {
    return prev.server === next.server && prev.windowId === next.windowId;
  }
  if (prev.kind === "plan" && next.kind === "plan") {
    return prev.slugId === next.slugId;
  }
  return false;
}

export function setOperatorChatContext(context: OperatorChatContext | null): void {
  const sameIdentity = sameChatContextIdentity(chatContextState.context, context);
  patchChatContext({ context, dismissed: sameIdentity ? chatContextState.dismissed : false });
}

export function setOperatorChatSubject(subject: OperatorChatSubject | null): void {
  setOperatorChatContext(subject ? { kind: "window", ...subject } : null);
}

export function dismissOperatorChatChip(): void {
  patchChatContext({ ...chatContextState, dismissed: true });
}

export function restoreOperatorChatChip(): void {
  patchChatContext({ ...chatContextState, dismissed: false });
}

export function getActiveOperatorChatContext(): OperatorChatContext | null {
  return chatContextState.dismissed ? null : chatContextState.context;
}

export function getOperatorChatTarget(server: string | null): OperatorChatSubject | null {
  const { context, dismissed } = chatContextState;
  if (!server || !context || dismissed || context.kind !== "window") return null;
  if (server !== DAEMON_SERVER && context.server !== server) return null;
  return { server: context.server, windowId: context.windowId, name: context.name };
}

export function useOperatorChatContext(): OperatorChatContextState {
  const [state, setState] = useState(chatContextState);
  useEffect(() => {
    const listener = () => setState(chatContextState);
    chatChipListeners.add(listener);
    setState(chatContextState);
    return () => {
      chatChipListeners.delete(listener);
    };
  }, []);
  return state;
}

export function useOperatorChatChip(): OperatorChatChipState {
  const { context, dismissed } = useOperatorChatContext();
  return useMemo(
    () => ({
      subject:
        context?.kind === "window"
          ? { server: context.server, windowId: context.windowId, name: context.name }
          : null,
      dismissed,
    }),
    [context, dismissed],
  );
}

export function formatPlanContextMessage(
  ctx: Extract<OperatorChatContext, { kind: "plan" }>,
  text: string,
): string {
  const scope = ctx.workspace ? `workspace: ${ctx.workspace}` : "unbound";
  const label = ctx.name.replaceAll('"', '\\"');
  return `[plan: ${ctx.slugId} "${label}" (${scope})]\n\n${text}`;
}

export type OperatorComposeFlags = {
  sending: boolean;
  uploading: boolean;
  error: string | null;
};

export type OperatorComposeState = { text: string } & OperatorComposeFlags;

const FLAGS_INITIAL: OperatorComposeFlags = { sending: false, uploading: false, error: null };
const composeFlags = new Map<string, OperatorComposeFlags>();
const composeListeners = new Set<() => void>();

export function operatorComposeKey(
  server: string | null,
  target: OperatorWindowTarget | undefined,
): string | null {
  if (!server || !target) return null;
  return entryKey(server, target.window.windowId);
}

function flagsFor(server: string | null): OperatorComposeFlags {
  if (!server) return FLAGS_INITIAL;
  return composeFlags.get(server) ?? FLAGS_INITIAL;
}

function patchFlags(server: string, patch: Partial<OperatorComposeFlags>): void {
  composeFlags.set(server, { ...flagsFor(server), ...patch });
  for (const listener of composeListeners) listener();
}

function subscribeFlags(listener: () => void): () => void {
  composeListeners.add(listener);
  return () => {
    composeListeners.delete(listener);
  };
}

export type PendingPlanDiscuss = {
  planSlug: string | null;
  prompt: string;
};

let pendingPlanDiscuss: PendingPlanDiscuss | null = null;

/**
 * Queue a Discuss with Operator handoff across routes and emit the live
 * event for an already-mounted PlanPage matching the target plan.
 */
export function queuePlanDiscussHandoff(prompt: string, planSlug?: string | null): void {
  const normalizedSlug = planSlug ?? null;
  pendingPlanDiscuss = { planSlug: normalizedSlug, prompt };
  document.dispatchEvent(
    new CustomEvent("rk:plan-discuss-operator", {
      detail: { prompt, planSlug: normalizedSlug },
    }),
  );
}

/**
 * Consume a pending Discuss with Operator handoff if it targets `planSlug`
 * (or has no specific slug).
 */
export function consumePlanDiscussHandoff(planSlug: string): string | null {
  if (!pendingPlanDiscuss) return null;
  if (pendingPlanDiscuss.planSlug && pendingPlanDiscuss.planSlug !== planSlug) {
    return null;
  }
  const prompt = pendingPlanDiscuss.prompt;
  pendingPlanDiscuss = null;
  return prompt;
}

export function setOperatorComposeText(
  server: string | null,
  target: OperatorWindowTarget | undefined,
  text: string,
): void {
  if (!server) return;
  const key = operatorComposeKey(server, target);
  if (key === null) return;
  setComposeText(key, text);
  if (flagsFor(server).error !== null) patchFlags(server, { error: null });
}

export async function sendOperatorMessage(
  server: string | null,
  target: OperatorWindowTarget | undefined,
  value: string,
): Promise<boolean> {
  if (!server || !target || flagsFor(server).sending) return false;
  if (value.trim() === "") return false;
  patchFlags(server, { sending: true });
  try {
    const activeCtx = getActiveOperatorChatContext();
    if (
      activeCtx?.kind === "window" &&
      (server === DAEMON_SERVER || activeCtx.server === server)
    ) {
      await sendOperatorRequest(activeCtx.server, activeCtx.windowId, "user-message", value);
    } else if (activeCtx?.kind === "plan") {
      await sendToWindow(
        server,
        target.window.windowId,
        formatPlanContextMessage(activeCtx, value),
        "submit",
        "agent",
        { append: true },
      );
    } else {
      await sendToWindow(server, target.window.windowId, value, "submit", "agent", {
        append: true,
      });
    }
    const key = entryKey(server, target.window.windowId);
    pushComposeSentHistory(key, value);
    if (getComposeDraft(key).text === value) {
      clearComposeDraft(key);
    }
    patchFlags(server, { error: null, sending: false });
    return true;
  } catch (err) {
    patchFlags(server, { error: err instanceof Error ? err.message : "Send failed", sending: false });
    return false;
  }
}

export async function insertOperatorMessage(
  server: string | null,
  target: OperatorWindowTarget | undefined,
  value: string,
): Promise<boolean> {
  if (!server || !target || flagsFor(server).sending) return false;
  if (value.trim() === "") return false;
  patchFlags(server, { sending: true });
  try {
    await sendToWindow(server, target.window.windowId, value, "insert-line", "agent", {
      append: true,
    });
    const key = entryKey(server, target.window.windowId);
    pushComposeSentHistory(key, value);
    if (getComposeDraft(key).text === value) {
      clearComposeDraft(key);
    }
    patchFlags(server, { error: null, sending: false });
    return true;
  } catch (err) {
    patchFlags(server, { error: err instanceof Error ? err.message : "Insert failed", sending: false });
    return false;
  }
}

export async function sendOperatorBareEnter(
  server: string | null,
  target: OperatorWindowTarget | undefined,
): Promise<boolean> {
  if (!server || !target || flagsFor(server).sending) return false;
  patchFlags(server, { sending: true });
  try {
    await sendToWindow(server, target.window.windowId, "", "enter", "agent");
    const key = entryKey(server, target.window.windowId);
    if (getComposeDraft(key).text.trim() === "") {
      clearComposeDraft(key);
    }
    patchFlags(server, { error: null, sending: false });
    return true;
  } catch (err) {
    patchFlags(server, { error: err instanceof Error ? err.message : "Send failed", sending: false });
    return false;
  }
}

export async function attachOperatorFiles(
  server: string | null,
  target: OperatorWindowTarget | undefined,
  files: File[],
): Promise<void> {
  if (!server || !target || files.length === 0) return;
  patchFlags(server, { uploading: true, error: null });
  try {
    for (const file of files) {
      const result = await uploadFile(server, target.sessionName, file, target.window.windowId);
      if (!result.ok || !result.path) continue;
      await sendToWindow(server, target.window.windowId, `${result.path} `, "raw", "agent");
    }
  } catch (err) {
    patchFlags(server, { error: err instanceof Error ? err.message : "Upload failed" });
  } finally {
    patchFlags(server, { uploading: false });
  }
}

export function useOperatorCompose(
  server: string | null,
  target: OperatorWindowTarget | undefined,
): OperatorComposeState {
  const key = operatorComposeKey(server, target);
  const text = useSyncExternalStore(subscribeComposeDraft, () => getComposeDraft(key).text);
  const flags = useSyncExternalStore(subscribeFlags, () => flagsFor(server));
  return useMemo(() => ({ text, ...flags }), [text, flags]);
}
