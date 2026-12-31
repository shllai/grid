import { useCallback, useRef, useState } from "react";
import { GridTerminal } from "@/components/grid-terminal/grid-terminal";
import { WebFrameNative } from "@/components/web-frame-native";
import { canShellWeb } from "@/lib/shell";
import type { FrameChromeState } from "@/lib/web-frame-engine";
import {
  adaptGridV2PlanView,
  adaptGridV2SettingsView,
  adaptGridV2TerminalView,
  adaptGridV2WebviewView,
  gridV2TabAddressView,
} from "@/lib/grid-v2-view-adapters";
import type {
  ReconciledTabV2,
  TabV2,
  WorkspaceDocV2,
  WorkspaceSelection,
} from "@/types/grid-v2";

export interface GridV2TabViewProps {
  tab: TabV2;
  reconciled?: ReconciledTabV2;
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  readOnly?: boolean;
  liveViews?: boolean;
  onFocusTab: (tabId: string) => void;
  onRespawnTab?: (tabId: string) => void;
  onUpdateWebviewUrl?: (tabId: string, url: string) => void;
  onUpdateSettingsSection?: (tabId: string, section: string) => void;
  onUpdatePlanMode?: (tabId: string, mode: "dag" | "list") => void;
}

/**
 * Existing-view adapter component for the closed v2 `TabKind` set
 * (`terminal`, `webview`, `plan`, `settings`).
 *
 * Keeps internal `pane_<ULID>` and private engine IDs strictly out of the DOM.
 * Leaves the full toolbar, compose strip, and confirmation dialog UX to SHL-199.
 */
export function GridV2TabView({
  tab,
  reconciled,
  workspace,
  selection,
  readOnly = false,
  liveViews = false,
  onFocusTab,
  onRespawnTab,
  onUpdateWebviewUrl,
  onUpdateSettingsSection,
  onUpdatePlanMode,
}: GridV2TabViewProps) {
  const address = gridV2TabAddressView(tab);
  const [urlDraft, setUrlDraft] = useState(tab.webview?.url ?? "");
  const interactRef = useRef<(() => void) | undefined>(undefined);
  const reclaimRef = useRef<((e: KeyboardEvent) => boolean) | undefined>(undefined);
  const noopFrameState = useCallback((_url: string, _state: FrameChromeState) => {}, []);
  const noop = useCallback(() => {}, []);
  const noopWire = useCallback(() => () => {}, []);

  if (tab.kind === "terminal") {
    const view = adaptGridV2TerminalView(tab, reconciled, workspace, selection, readOnly);
    return (
      <div
        data-testid={`grid-v2-tab-view-${tab.id}`}
        data-tab-id={tab.id}
        data-tab-kind="terminal"
        data-tab-visible={String(view.posture.visible)}
        data-tab-focused={String(view.posture.focused)}
        data-stream-priority={view.posture.priority}
        data-accepts-keyboard={String(view.posture.acceptsKeyboardInput)}
        data-active-cursor={String(view.posture.activeCursor)}
        data-tab-address={address.displayAddress}
        data-can-copy-link={String(address.canCopyLink)}
        onMouseDown={() => onFocusTab(tab.id)}
        className="flex flex-col h-full min-h-0 bg-bg-primary text-text-primary p-3 font-mono text-xs select-none"
      >
        <div className="flex items-center justify-between gap-2 pb-2 border-b border-border/60">
          <div className="flex items-center gap-2 min-w-0">
            <span className="text-text-muted">&gt;_</span>
            <span className="font-medium truncate">{view.title}</span>
            {view.activeWork && (
              <span
                data-testid={`grid-v2-active-work-${tab.id}`}
                className="rounded px-1.5 py-0.5 text-[10px] bg-amber-500/20 text-amber-300 border border-amber-500/40"
              >
                active work
              </span>
            )}
          </div>
          <div className="flex items-center gap-2 text-[10px] text-text-muted shrink-0">
            <span>state: {view.liveState}</span>
            <span>stream: {view.posture.priority}</span>
            {view.posture.focused && (
              <span className="text-accent font-semibold">focused</span>
            )}
          </div>
        </div>

        <div className="flex-1 min-h-0 flex flex-col justify-between pt-2 gap-2">
          {liveViews && view.liveState === "live" ? (
            <div className="flex-1 min-h-0 relative overflow-hidden">
              <GridTerminal
                target={view.streamTarget}
                testId={`grid-terminal-${tab.id}`}
                priority={view.posture.priority}
                focused={view.posture.focused}
                readOnly={readOnly}
                takeOwnership={false}
                allowTakeover={!readOnly}
              />
            </div>
          ) : (
            <div className="space-y-1 text-text-secondary">
              <div>cwd: {view.cwd || "—"}</div>
              <div>target: {view.streamTarget}</div>
              <div data-testid={`grid-v2-tab-address-${tab.id}`} className="truncate">
                address: {address.displayAddress}
              </div>
              {!address.canCopyLink && address.linkUnavailableReason && (
                <div
                  data-testid={`grid-v2-link-unavailable-${tab.id}`}
                  className="text-[11px] text-amber-300/90"
                >
                  {address.linkUnavailableReason}
                </div>
              )}
            </div>
          )}

          {view.liveState !== "live" && onRespawnTab && (
            <div>
              <button
                type="button"
                data-testid={`grid-v2-respawn-${tab.id}`}
                onClick={(e) => {
                  e.stopPropagation();
                  onRespawnTab(tab.id);
                }}
                className="rounded border border-border bg-bg-card px-2 py-1 text-xs hover:bg-bg-hover"
              >
                Respawn Terminal
              </button>
            </div>
          )}
        </div>
      </div>
    );
  }

  if (tab.kind === "webview") {
    const view = adaptGridV2WebviewView(tab, reconciled, workspace.host_id, selection);
    return (
      <div
        data-testid={`grid-v2-tab-view-${tab.id}`}
        data-tab-id={tab.id}
        data-tab-kind="webview"
        data-tab-visible={String(view.visible)}
        data-tab-focused={String(view.focused)}
        data-guest-identity={view.desktopGuestIdentity}
        data-tab-address={address.displayAddress}
        data-can-copy-link={String(address.canCopyLink)}
        onMouseDown={() => onFocusTab(tab.id)}
        className="flex flex-col h-full min-h-0 bg-bg-primary text-text-primary p-3 font-mono text-xs"
      >
        <div className="flex items-center justify-between gap-2 pb-2 border-b border-border/60">
          <span className="font-medium truncate">◎ {view.title}</span>
          <span className="text-[10px] text-text-muted">{view.liveState}</span>
        </div>
        <div className="flex-1 min-h-0 flex flex-col pt-2 gap-2">
          <div data-testid={`grid-v2-tab-address-${tab.id}`} className="text-text-secondary truncate shrink-0">
            address: {address.displayAddress}
          </div>
          {onUpdateWebviewUrl ? (
            <form
              className="flex items-center gap-1.5 shrink-0"
              onSubmit={(e) => {
                e.preventDefault();
                onUpdateWebviewUrl(tab.id, urlDraft);
              }}
            >
              <input
                aria-label="Webview URL"
                value={urlDraft}
                onChange={(e) => setUrlDraft(e.target.value)}
                placeholder="https://…"
                className="flex-1 rounded border border-border bg-bg-card px-2 py-1 text-xs"
              />
              <button
                type="submit"
                className="rounded border border-border bg-bg-card px-2 py-1 text-xs"
              >
                Go
              </button>
            </form>
          ) : (
            <div className="text-text-secondary truncate shrink-0">
              {view.isEmptyUrl ? "No URL set" : view.url}
            </div>
          )}
          {liveViews && !view.isEmptyUrl && (
            canShellWeb() && !view.url.includes("/code/") ? (
              <div className="flex-1 min-h-0 w-full relative border border-border rounded overflow-hidden">
                <WebFrameNative
                  url={view.url}
                  active={view.visible}
                  zoom={1}
                  onState={noopFrameState}
                  onLoad={noop}
                  registerHandle={noop}
                  unregisterHandle={noop}
                  interactRef={interactRef}
                  wireGestureListeners={noopWire}
                  reclaimRef={reclaimRef}
                  onZoomStep={noop}
                  chordTable={[]}
                  retentionScope={{ server: workspace.host_id, windowId: tab.id }}
                />
              </div>
            ) : (
              <iframe
                src={view.url}
                title={view.title || "Webview"}
                className="flex-1 min-h-0 w-full border border-border rounded bg-bg-card"
              />
            )
          )}
        </div>
      </div>
    );
  }

  if (tab.kind === "plan") {
    const view = adaptGridV2PlanView(tab, workspace, selection);
    return (
      <div
        data-testid={`grid-v2-tab-view-${tab.id}`}
        data-tab-id={tab.id}
        data-tab-kind="plan"
        data-tab-visible={String(view.visible)}
        data-tab-focused={String(view.focused)}
        data-tab-address={address.displayAddress}
        data-can-copy-link={String(address.canCopyLink)}
        onMouseDown={() => onFocusTab(tab.id)}
        className="flex flex-col h-full min-h-0 bg-bg-primary text-text-primary p-3 font-mono text-xs"
      >
        <div className="flex items-center justify-between gap-2 pb-2 border-b border-border/60">
          <span className="font-medium truncate">◈ {view.title}</span>
          <span className="text-[10px] text-text-muted">{view.projectRef}</span>
        </div>
        <div className="flex-1 min-h-0 pt-2 space-y-1.5 text-text-secondary">
          <div>
            viewport: {view.viewport.mode ?? "dag"} · zoom {view.viewport.zoom ?? 1}
          </div>
          <div>operator: {view.binding?.operator_tab_id ?? "unassigned"}</div>
          <div data-testid={`grid-v2-tab-address-${tab.id}`} className="truncate">
            address: {address.displayAddress}
          </div>
          {onUpdatePlanMode && (
            <div className="flex gap-1.5 pt-1">
              {(["dag", "list"] as const).map((mode) => (
                <button
                  key={mode}
                  type="button"
                  data-testid={`grid-v2-plan-mode-${tab.id}-${mode}`}
                  onClick={(e) => {
                    e.stopPropagation();
                    onUpdatePlanMode(tab.id, mode);
                  }}
                  className={`rounded border px-2 py-0.5 text-[11px] ${
                    (view.viewport.mode ?? "dag") === mode
                      ? "border-accent text-accent"
                      : "border-border text-text-secondary"
                  }`}
                >
                  {mode}
                </button>
              ))}
            </div>
          )}
        </div>
      </div>
    );
  }

  // settings
  const view = adaptGridV2SettingsView(tab, selection);
  return (
    <div
      data-testid={`grid-v2-tab-view-${tab.id}`}
      data-tab-id={tab.id}
      data-tab-kind="settings"
      data-tab-visible={String(view.visible)}
      data-tab-focused={String(view.focused)}
      data-tab-address={address.displayAddress}
      data-can-copy-link={String(address.canCopyLink)}
      onMouseDown={() => onFocusTab(tab.id)}
      className="flex flex-col h-full min-h-0 bg-bg-primary text-text-primary p-3 font-mono text-xs"
    >
      <div className="flex items-center justify-between gap-2 pb-2 border-b border-border/60">
        <span className="font-medium truncate">⚙ {view.title}</span>
        <span className="text-[10px] text-text-muted">{view.section}</span>
      </div>
      <div className="flex-1 min-h-0 pt-2 space-y-2 text-text-secondary">
        <div data-testid={`grid-v2-tab-address-${tab.id}`} className="truncate">
          address: {address.displayAddress}
        </div>
        {onUpdateSettingsSection && (
          <div className="flex gap-1.5">
            {["hosts", "connections", "appearance"].map((sec) => (
              <button
                key={sec}
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  onUpdateSettingsSection(tab.id, sec);
                }}
                className={`rounded border px-2 py-0.5 text-[11px] ${
                  view.section === sec
                    ? "border-accent text-accent"
                    : "border-border text-text-secondary"
                }`}
              >
                {sec}
              </button>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
