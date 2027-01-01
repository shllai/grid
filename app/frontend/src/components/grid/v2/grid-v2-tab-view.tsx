import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  GridTerminal,
  type GridTerminalExportHandle,
} from "@/components/grid-terminal/grid-terminal";
import type { DagZoomCommand } from "@/components/plan/dag-canvas";
import { SettingsSurface } from "@/components/settings-surface";
import { WebFrameNative } from "@/components/web-frame-native";
import {
  useOptionalChromeDispatch,
  useOptionalChromeState,
} from "@/contexts/chrome-context";
import { dispatchComposeStripAttach } from "@/lib/compose-strip-events";
import { extractDroppedFiles, hasFileDragPayload } from "@/lib/file-drag";
import { getGridTerminalMux } from "@/lib/gmux/grid-mux";
import {
  adaptGridV2SettingsView,
  adaptGridV2TerminalView,
  adaptGridV2WebviewView,
  gridV2TabAddressView,
} from "@/lib/grid-v2-view-adapters";
import {
  hostKeyForConnection,
  resolveHostHttpUrl,
  resolveHostWsUrl,
  useHostConnection,
  type HostConnection,
} from "@/lib/host-connection";
import {
  parseSettingsAddress,
  serializeSettingsAddress,
  type SettingsAddress,
  type SettingsAddressInput,
} from "@/lib/settings-address";
import { canShellWeb } from "@/lib/shell";
import { TERMINAL_FIND_OPEN_EVENT } from "@/lib/terminal-find";
import type { FrameChromeState } from "@/lib/web-frame-engine";
import type {
  PlanTabViewport,
  ReconciledTabV2,
  TabV2,
  WorkspaceDocV2,
  WorkspaceSelection,
} from "@/types/grid-v2";
import {
  GridV2PlanTabView,
  type PlanActionCommand,
  type PlanTabSummary,
} from "./grid-v2-plan-tab-view";
import { createGridV2TerminalCaptureMux } from "./grid-v2-terminal-registry";

export interface GridV2TabViewProps {
  tab: TabV2;
  reconciled?: ReconciledTabV2;
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  readOnly?: boolean;
  liveViews?: boolean;
  findOpen?: boolean;
  planZoomCommand?: DagZoomCommand | null;
  planActionCommand?: PlanActionCommand | null;
  onFindOpenChange?: (tabId: string, open: boolean) => void;
  onRegisterExportHandle?: (
    tabId: string,
    handle: GridTerminalExportHandle | null,
  ) => void;
  onFocusTab: (tabId: string) => void;
  onSelectTab?: (tabId: string) => void;
  onRespawnTab?: (tabId: string) => void;
  onUpdatePlanViewport?: (tabId: string, viewport: PlanTabViewport) => void;
  onPlanSummaryChange?: (tabId: string, summary: PlanTabSummary | null) => void;
  onUpdateSettingsSection?: (tabId: string, section: string) => void;
}

/**
 * View body adapter for the closed v2 `TabKind` set (`terminal`, `webview`,
 * `plan`, `settings`).
 *
 * All Tab titles, URL bars, Plan bars, Settings section chips, terminal
 * usage/Find/Export, and shell common actions live in the shell-owned
 * `GridV2TabToolbar`. Bodies render strictly below the toolbar with zero
 * duplicated inner headers or `grid-terminal-utility-bar`, and keep internal
 * `pane_<ULID>` and private engine IDs out of the DOM.
 */
/**
 * True when a webview URL targets a bound resource served by the active Grid
 * host itself (`/code/`, `/present/`, `/files/`, `/proxy/`, or any URL on the
 * bound host's origin / canonicalUrl). Bound resources render inside an
 * `<iframe>` belonging to the host view's isolated Electron session
 * (`persist:grid-host:<hostId>`) so they traverse local gridd's private
 * transport with preserved remote origin, TLS, cookies, and host-scoped auth,
 * while untrusted external web-tile guests stay isolated in `persist:rk-web:`.
 */
export function isBoundHostResourceUrl(rawUrl: string, hostConn: HostConnection): boolean {
  const trimmed = rawUrl.trim();
  if (!trimmed) return false;
  if (trimmed.startsWith("/")) return true;
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return false;
  const targetOrigin = parsed.origin.toLowerCase();
  if (hostConn.origin && targetOrigin === hostConn.origin.replace(/\/+$/, "").toLowerCase()) {
    return true;
  }
  if (
    hostConn.canonicalUrl &&
    targetOrigin === hostConn.canonicalUrl.replace(/\/+$/, "").toLowerCase()
  ) {
    return true;
  }
  return false;
}

export function GridV2TabView({
  tab,
  reconciled,
  workspace,
  selection,
  readOnly = false,
  liveViews = false,
  findOpen: findOpenProp,
  planZoomCommand = null,
  planActionCommand = null,
  onFindOpenChange,
  onRegisterExportHandle,
  onFocusTab,
  onSelectTab,
  onRespawnTab,
  onUpdatePlanViewport,
  onPlanSummaryChange,
  onUpdateSettingsSection,
}: GridV2TabViewProps) {
  const address = gridV2TabAddressView(tab);
  const hostConn = useHostConnection();
  const hostKey = hostKeyForConnection(hostConn);
  const terminalWsUrl = resolveHostWsUrl("/ws/grid/terminals", hostConn);
  const chromeState = useOptionalChromeState();
  const chromeDispatch = useOptionalChromeDispatch();
  const [localFindOpen, setLocalFindOpen] = useState(false);
  const [fileDragOver, setFileDragOver] = useState(false);
  const effectiveFindOpen = findOpenProp ?? localFindOpen;

  const onFocusTabRef = useRef(onFocusTab);
  onFocusTabRef.current = onFocusTab;
  const isAlreadyFocused = selection.focused_tab_id === tab.id;
  const isAlreadyFocusedRef = useRef(isAlreadyFocused);
  isAlreadyFocusedRef.current = isAlreadyFocused;

  const requestFocusIfNeeded = useCallback(() => {
    if (!isAlreadyFocusedRef.current) {
      onFocusTabRef.current(tab.id);
    }
  }, [tab.id]);

  const handleAttachFiles = useCallback(
    (files: File[]) => {
      if (readOnly || files.length === 0) return;
      requestFocusIfNeeded();
      if (chromeState && !chromeState.composeStripEnabled) {
        chromeDispatch?.toggleComposeStrip();
      }
      dispatchComposeStripAttach(files, tab.id);
    },
    [readOnly, requestFocusIfNeeded, chromeState, chromeDispatch, tab.id],
  );

  const handleViewFileDragOver = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      if (readOnly) return;
      if (!hasFileDragPayload(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = "copy";
      setFileDragOver(true);
    },
    [readOnly],
  );

  const handleViewFileDragLeave = useCallback((e: React.DragEvent<HTMLDivElement>) => {
    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
    setFileDragOver(false);
  }, []);

  const handleViewFileDrop = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      if (readOnly) return;
      const dropped = extractDroppedFiles(e.dataTransfer);
      if (dropped.length === 0) return;
      e.preventDefault();
      e.stopPropagation();
      setFileDragOver(false);
      handleAttachFiles(dropped);
    },
    [readOnly, handleAttachFiles],
  );

  const setFindOpen = useCallback(
    (open: boolean) => {
      if (onFindOpenChange) {
        onFindOpenChange(tab.id, open);
      } else {
        setLocalFindOpen(open);
      }
    },
    [onFindOpenChange, tab.id],
  );

  const interactRef = useRef<(() => void) | undefined>(undefined);
  const reclaimRef = useRef<((e: KeyboardEvent) => boolean) | undefined>(undefined);
  const noopFrameState = useCallback((_url: string, _state: FrameChromeState) => {}, []);
  const noop = useCallback(() => {}, []);
  const noopWire = useCallback(() => () => {}, []);

  const isTerminalFocused =
    tab.kind === "terminal" &&
    selection.visible_tab_ids.includes(tab.id) &&
    selection.focused_tab_id === tab.id;

  useEffect(() => {
    if (!isTerminalFocused) return;
    const onFindEvent = () => setFindOpen(true);
    document.addEventListener(TERMINAL_FIND_OPEN_EVENT, onFindEvent);
    return () => {
      document.removeEventListener(TERMINAL_FIND_OPEN_EVENT, onFindEvent);
    };
  }, [isTerminalFocused, setFindOpen]);

  const captureBundle = useMemo(() => {
    if (tab.kind !== "terminal" || !liveViews) return null;
    const baseMux = getGridTerminalMux(hostKey, terminalWsUrl);
    return createGridV2TerminalCaptureMux(baseMux, {
      hostKey,
      tabId: tab.id,
      readOnly,
      focusTerminal: () => onFocusTabRef.current(tab.id),
    });
  }, [tab.kind, tab.id, liveViews, hostKey, terminalWsUrl, readOnly]);

  useEffect(() => {
    return () => {
      captureBundle?.dispose();
    };
  }, [captureBundle]);

  const handleExportHandle = useCallback(
    (handle: GridTerminalExportHandle | null) => {
      onRegisterExportHandle?.(tab.id, handle);
    },
    [onRegisterExportHandle, tab.id],
  );

  // In-Tab Settings sub-address state (e.g. agents/preset/foo or hosts/openai-mcp)
  const settingsView =
    tab.kind === "settings" ? adaptGridV2SettingsView(tab, selection) : null;
  const rawSettingsSection = tab.settings?.section ?? "general";
  const [inTabAddress, setInTabAddress] = useState<SettingsAddress>(
    () => settingsView?.address ?? parseSettingsAddress(rawSettingsSection),
  );
  const [inTabArrival, setInTabArrival] = useState(0);
  const lastSettingsTabIdRef = useRef(tab.id);
  const lastSettingsRawSectionRef = useRef(rawSettingsSection);

  useEffect(() => {
    if (tab.kind !== "settings") return;
    if (
      lastSettingsTabIdRef.current !== tab.id ||
      lastSettingsRawSectionRef.current !== rawSettingsSection
    ) {
      lastSettingsTabIdRef.current = tab.id;
      lastSettingsRawSectionRef.current = rawSettingsSection;
      setInTabAddress(parseSettingsAddress(rawSettingsSection));
    }
  }, [rawSettingsSection, tab.id, tab.kind]);

  const handleInTabSettingsNavigate = useCallback(
    (input?: SettingsAddressInput) => {
      const nextAddr =
        input === undefined
          ? parseSettingsAddress("general")
          : typeof input === "string"
            ? parseSettingsAddress(input)
            : input;
      const serialized = serializeSettingsAddress(nextAddr);
      lastSettingsRawSectionRef.current = serialized;
      setInTabAddress(nextAddr);
      setInTabArrival((n) => n + 1);
      onUpdateSettingsSection?.(tab.id, serialized);
    },
    [onUpdateSettingsSection, tab.id],
  );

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
        data-find-open={String(effectiveFindOpen)}
        data-file-drag-over={fileDragOver ? "true" : undefined}
        onMouseDown={requestFocusIfNeeded}
        onDragOver={handleViewFileDragOver}
        onDragLeave={handleViewFileDragLeave}
        onDrop={handleViewFileDrop}
        className={`relative flex flex-col h-full min-h-0 min-w-0 bg-bg-primary text-text-primary font-mono text-xs select-none ${
          fileDragOver ? "ring-2 ring-accent ring-inset" : ""
        }`}
      >
        {fileDragOver && (
          <div
            data-testid={`grid-v2-tab-drop-overlay-${tab.id}`}
            aria-hidden="true"
            className="pointer-events-none absolute inset-0 z-30 flex items-center justify-center bg-accent/10 backdrop-blur-[1px]"
          >
            <div className="rounded-md border border-accent bg-bg-card/95 px-3 py-1.5 font-mono text-xs font-medium text-text-primary shadow-lg">
              Drop files to attach
            </div>
          </div>
        )}
        {liveViews && view.liveState === "live" && captureBundle ? (
          <div className="flex-1 min-h-0 min-w-0 relative overflow-hidden">
            <GridTerminal
              mux={captureBundle.mux}
              target={view.streamTarget}
              testId={`grid-terminal-${tab.id}`}
              priority={view.posture.priority}
              focused={view.posture.focused}
              readOnly={readOnly}
              takeOwnership={false}
              allowTakeover={!readOnly}
              findOpen={effectiveFindOpen}
              onFindOpenChange={setFindOpen}
              onExportHandle={handleExportHandle}
              onFocusRequest={requestFocusIfNeeded}
              onAttachFiles={readOnly ? undefined : handleAttachFiles}
            />
          </div>
        ) : (
          <div className="flex-1 min-h-0 flex flex-col justify-between p-3 gap-2 overflow-y-auto">
            <div className="space-y-1 text-text-secondary">
              <div className="flex items-center gap-2 text-[11px] text-text-muted">
                <span>state: {view.liveState}</span>
                <span>stream: {view.posture.priority}</span>
                {view.activeWork && (
                  <span
                    data-testid={`grid-v2-active-work-${tab.id}`}
                    className="rounded px-1.5 py-0.5 text-[10px] bg-amber-500/20 text-amber-300 border border-amber-500/40"
                  >
                    active work
                  </span>
                )}
              </div>
              <div>cwd: {view.cwd || "—"}</div>
              <div>target: {view.streamTarget}</div>
              <div data-testid={`grid-v2-tab-address-${tab.id}`} className="truncate">
                address: {address.displayAddress}
              </div>
              {effectiveFindOpen && (
                <div
                  data-testid={`grid-v2-find-overlay-${tab.id}`}
                  className="mt-2 flex items-center justify-between gap-2 rounded border border-border bg-bg-card px-2 py-1 text-[11px]"
                >
                  <span className="text-text-primary">Find in {view.title}</span>
                  <button
                    type="button"
                    data-testid={`grid-v2-find-close-${tab.id}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      setFindOpen(false);
                    }}
                    className="rounded border border-border px-1.5 py-0.5 text-[10px] hover:bg-bg-hover"
                  >
                    Close Find
                  </button>
                </div>
              )}
            </div>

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
        )}
      </div>
    );
  }

  if (tab.kind === "webview") {
    const view = adaptGridV2WebviewView(tab, reconciled, workspace.host_id, selection);
    const isBoundResource = !view.isEmptyUrl && isBoundHostResourceUrl(view.url, hostConn);
    const resolvedWebviewUrl = view.isEmptyUrl
      ? ""
      : isBoundResource
        ? resolveHostHttpUrl(view.url, hostConn)
        : view.url;
    return (
      <div
        data-testid={`grid-v2-tab-view-${tab.id}`}
        data-tab-id={tab.id}
        data-tab-kind="webview"
        data-tab-visible={String(view.visible)}
        data-tab-focused={String(view.focused)}
        data-guest-identity={view.desktopGuestIdentity}
        data-bound-resource={String(isBoundResource)}
        data-tab-address={address.displayAddress}
        data-can-copy-link={String(address.canCopyLink)}
        onMouseDown={requestFocusIfNeeded}
        className="flex flex-col h-full min-h-0 min-w-0 bg-bg-primary text-text-primary font-mono text-xs"
      >
        {view.isEmptyUrl ? (
          <div className="flex-1 min-h-0 overflow-y-auto flex flex-col p-4">
            <div className="my-auto mx-auto max-w-sm text-center space-y-1.5 text-text-secondary">
              <div className="text-sm font-medium text-text-primary">No URL set</div>
              <div className="text-[11px]">
                Enter an HTTP(S) URL in the Tab Toolbar above to preview it here.
              </div>
            </div>
          </div>
        ) : liveViews ? (
          canShellWeb() && !isBoundResource && !view.url.includes("/code/") ? (
            <div className="flex-1 min-h-0 w-full relative overflow-hidden">
              <WebFrameNative
                url={resolvedWebviewUrl}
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
              data-testid={`grid-v2-bound-resource-${tab.id}`}
              src={resolvedWebviewUrl}
              title={view.title || "Webview"}
              className="flex-1 min-h-0 w-full bg-bg-card"
            />
          )
        ) : (
          <div className="flex-1 min-h-0 p-3 space-y-1 text-text-secondary overflow-y-auto">
            <div>state: {view.liveState}</div>
            <div className="truncate">url: {view.url}</div>
            <div data-testid={`grid-v2-tab-address-${tab.id}`} className="truncate">
              address: {address.displayAddress}
            </div>
          </div>
        )}
      </div>
    );
  }

  if (tab.kind === "plan") {
    return (
      <GridV2PlanTabView
        key={tab.id}
        tab={tab}
        workspace={workspace}
        selection={selection}
        liveViews={liveViews}
        zoomCommand={planZoomCommand}
        actionCommand={planActionCommand}
        onFocusTab={onFocusTab}
        onSelectTab={onSelectTab}
        onUpdateViewport={onUpdatePlanViewport}
        onPlanSummaryChange={onPlanSummaryChange}
      />
    );
  }

  // settings — single shared registry-driven SettingsSurface rendered inline
  const view = settingsView!;
  return (
    <div
      data-testid={`grid-v2-tab-view-${tab.id}`}
      data-tab-id={tab.id}
      data-tab-kind="settings"
      data-tab-visible={String(view.visible)}
      data-tab-focused={String(view.focused)}
      data-settings-section={inTabAddress.tab}
      data-tab-address={address.displayAddress}
      data-can-copy-link={String(address.canCopyLink)}
      onMouseDown={requestFocusIfNeeded}
      className="flex flex-col h-full min-h-0 min-w-0 bg-bg-primary text-text-primary font-mono text-xs overflow-hidden"
    >
      <SettingsSurface
        key={tab.id}
        mode="tab"
        hideTabList
        address={inTabAddress}
        arrival={inTabArrival}
        onNavigateAddress={handleInTabSettingsNavigate}
      />
    </div>
  );
}
