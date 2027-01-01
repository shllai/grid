import { useCallback, useEffect, useLayoutEffect, useRef } from "react";
import type { Ref } from "react";
import { useInstanceName } from "@/contexts/instance-name-context";
import { shortHostLabel } from "@/lib/host-label";
import { useInstanceAccent } from "@/contexts/instance-accent-context";
import { useTheme } from "@/contexts/theme-context";
import { deriveUIColors } from "@/themes";
import { getActiveHostConnection, useHostConnection } from "@/lib/host-connection";
import { onShellAttached } from "@/lib/shell";
import {
  hostReach,
  isSelfHost,
  lightAx,
  lightDx,
  previewNameplate,
  SHELL_STRIP_HEIGHT_PX,
  SHELL_STRIP_MARKER_CLASS,
  stripInsets,
  stripLabelColor,
} from "@/lib/shell-strip";
import type { CssVarStyle, NameplateData } from "@/lib/shell-strip";
import { useOccludingOpen } from "@/hooks/use-occludes";
import { useStripPrefs } from "@/hooks/use-strip-prefs";
import { Nameplate } from "./nameplate";
import { ShellHostsProvider, useOptionalShellHosts, useShellHosts } from "./shell-hosts-context";
import { useHostNameplate } from "./use-host-nameplate";

/**
 * Desktop-shell Row 1 titlebar strip (`32px`): persistent across every
 * non-popout, non-zen desktop route (`ShellTitlebarStrip` in Electron,
 * `BrowserHostStrip` in browser). OS window controls stay strictly as outer
 * corner insets (`stripInsets`), keeping left-to-right control order identical
 * across macOS, Linux/Windows, and Browser:
 *   Left (`leftRef`): `[SidebarToggle]` · `[‹ ›]`
 *   Nameplate: `[■] <name> ●` over `OS · Link · N agents`
 *   Center: flexible drag region (continues through the right slot's empty part)
 *   Right (`toolRef`): `[+ Tab ▾]` / `[+ Workspace]` · route tools · `[⋮]`
 */

const HOST_ACCENT_HEX = /^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;

function restartOneShot(el: HTMLElement, className: string): void {
  el.classList.remove(className);
  void el.offsetWidth;
  el.classList.add(className);
}

type StripSlotProps = {
  leftRef?: Ref<HTMLDivElement>;
  toolRef?: Ref<HTMLDivElement>;
};

function LeftSlot({ leftRef }: { leftRef?: Ref<HTMLDivElement> }) {
  if (!leftRef) return null;
  return <div ref={leftRef} className="rk-shell-no-drag rk-strip-left-tools flex items-center gap-1.5 shrink-0 empty:hidden" />;
}

/** The slot is wider than its controls because the top bar's overflow fit
 *  measures it, so its empty part drags the window. While an overlay is open
 *  the whole slot takes clicks instead, so a click there dismisses it. */
function ToolSlot({ toolRef }: { toolRef?: Ref<HTMLDivElement> }) {
  const overlayOpen = useOccludingOpen();
  if (!toolRef) return null;
  return <div ref={toolRef} className={`rk-terminal-tools${overlayOpen ? " rk-shell-no-drag" : ""}`} />;
}

export function BrowserHostStrip({
  connected,
  leftRef,
  toolRef,
}: StripSlotProps & { connected: boolean }) {
  const facts = useHostNameplate();
  const { displayName } = useInstanceName();
  const conn = useHostConnection();
  const hostOrigin = (conn.mode === "bundled" && conn.origin) ? conn.origin : window.location.origin;
  let hostHostname = window.location.hostname;
  try {
    if (hostOrigin) hostHostname = new URL(hostOrigin).hostname;
  } catch {
    // keep fallback
  }
  const data: NameplateData = {
    name: displayName || conn.name || shortHostLabel(hostHostname),
    userMachine: facts.machine,
    os: facts.os,
    agents: facts.agents,
    ...hostReach(hostOrigin),
  };
  return (
    <div
      data-testid="browser-host-strip"
      className="flex h-8 items-center gap-2 border-b border-border bg-bg-chrome px-3"
    >
      <LeftSlot leftRef={leftRef} />
      <Nameplate data={data} connected={connected} />
      <div className="flex-1 min-w-0" />
      <ToolSlot toolRef={toolRef} />
    </div>
  );
}

export interface ShellTitlebarStripProps extends StripSlotProps {
  title?: string;
  connected?: boolean;
  showQuickHostSwitcher?: boolean;
  /** Single-bar offline/unconnected Electron chrome (no duplicate web TopBar or disabled + Workspace). */
  offlineSingleBar?: boolean;
  onOpenSettings?: () => void;
}

export function ShellTitlebarStrip(props: ShellTitlebarStripProps = {}) {
  const existing = useOptionalShellHosts();
  if (existing) return <ShellTitlebarStripInner {...props} />;
  return (
    <ShellHostsProvider>
      <ShellTitlebarStripInner {...props} />
    </ShellHostsProvider>
  );
}

function ShellTitlebarStripInner({
  title,
  connected,
  leftRef,
  toolRef,
  showQuickHostSwitcher = false,
  offlineSingleBar = false,
  onOpenSettings,
}: ShellTitlebarStripProps) {
  const { stripeHex, titlebarHex } = useInstanceAccent();
  const { theme } = useTheme();
  const prefs = useStripPrefs();
  const selfFacts = useHostNameplate();
  const {
    servers,
    interactive,
    platform,
    self,
    hostLabel,
    hoverId,
    holdHints,
    dragging,
  } = useShellHosts();

  const rootRef = useRef<HTMLDivElement>(null);
  const layerRef = useRef<HTMLDivElement>(null);
  const sweepRef = useRef<HTMLDivElement>(null);
  const flashRef = useRef<HTMLDivElement>(null);

  // Mark <html> so the shell's injected fallback strip disables itself.
  useLayoutEffect(() => {
    document.documentElement.classList.add(SHELL_STRIP_MARKER_CLASS);
    return () => document.documentElement.classList.remove(SHELL_STRIP_MARKER_CLASS);
  }, []);

  const setLight = useCallback((ax: number, dx: number) => {
    const root = rootRef.current;
    if (!root) return;
    root.style.setProperty("--rk-ax", `${ax}px`);
    root.style.setProperty("--rk-dx", `${dx}px`);
  }, []);

  const measureLight = useCallback(() => {
    const root = rootRef.current;
    if (!root || hoverId !== null || dragging) return;
    const anchor =
      root.querySelector<HTMLElement>('[data-testid="shell-nameplate-swatch"]') ??
      root.querySelector<HTMLElement>('[data-testid="shell-nameplate"]');
    if (!anchor) return;
    const rootLeft = root.getBoundingClientRect().left;
    const rect = anchor.getBoundingClientRect();
    const ax = lightAx(rect.left - rootLeft, rect.width > 0 ? rect.width : 18);
    const shown = root.querySelectorAll<HTMLElement>("[data-np-shown]");
    const lastEl =
      shown.length > 0
        ? shown[shown.length - 1]
        : root.querySelector<HTMLElement>('[data-testid="shell-nameplate-name"]');
    setLight(ax, lightDx(lastEl ? lastEl.getBoundingClientRect().right - rootLeft : null, ax));
  }, [hoverId, dragging, setLight]);

  const effect = interactive ? prefs.effect : "flat";
  const lit = stripeHex !== null;

  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!root || stripeHex === null) return;
    root.style.setProperty("--rk-acc", stripeHex);
    measureLight();
  });

  useEffect(() => {
    const root = rootRef.current;
    if (!root) return;
    const observer = new ResizeObserver(measureLight);
    observer.observe(root);
    return () => observer.disconnect();
  }, [measureLight]);

  const appliedMotion = prefs.appliedMotion;
  const appliedGlint = prefs.appliedGlint;

  useEffect(() => {
    const layer = layerRef.current;
    if (layer) {
      if (appliedMotion !== "fade") layer.classList.remove("rk-strip-fade-go");
      if (appliedMotion !== "wipe") layer.classList.remove("rk-strip-wipe-go");
    }
    const flash = flashRef.current;
    if (flash && appliedMotion !== "flash") flash.classList.remove("rk-strip-flash-go");
    const sweep = sweepRef.current;
    if (sweep && !appliedGlint) sweep.classList.remove("rk-strip-sweep-go");
  }, [appliedMotion, appliedGlint]);

  useEffect(() => {
    if (appliedMotion === "cut" && !appliedGlint) return;
    return onShellAttached((previousId) => {
      const root = rootRef.current;
      if (!root) return;
      let previous: HTMLElement | null = null;
      for (const el of document.querySelectorAll<HTMLElement>("[data-host-id]")) {
        if (el.dataset.hostId === previousId) {
          previous = el;
          break;
        }
      }
      const rootLeft = root.getBoundingClientRect().left;
      const rect = previous?.getBoundingClientRect();
      const fromAx = previous && rect ? lightAx(rect.left - rootLeft, rect.width) : null;
      if (appliedMotion === "slide" && fromAx !== null) {
        root.classList.add("rk-strip-notrans");
        root.style.setProperty("--rk-ax", `${fromAx}px`);
        const previousColor = servers?.find((s) => s.id === previousId)?.accentColor;
        if (previousColor !== undefined) root.style.setProperty("--rk-acc", previousColor);
        void root.offsetWidth;
        root.classList.remove("rk-strip-notrans");
      }
      if (stripeHex !== null) root.style.setProperty("--rk-acc", stripeHex);
      measureLight();
      const sweep = sweepRef.current;
      if (appliedGlint && fromAx !== null && sweep) {
        sweep.style.setProperty("--rk-from", `${fromAx}px`);
        restartOneShot(sweep, "rk-strip-sweep-go");
      }
      const layer = layerRef.current;
      if (layer) {
        layer.classList.remove("rk-strip-fade-go", "rk-strip-wipe-go");
        if (appliedMotion === "fade") restartOneShot(layer, "rk-strip-fade-go");
        if (appliedMotion === "wipe") restartOneShot(layer, "rk-strip-wipe-go");
      }
      const flash = flashRef.current;
      if (appliedMotion === "flash" && flash) restartOneShot(flash, "rk-strip-flash-go");
    });
  }, [appliedMotion, appliedGlint, measureLight, servers, stripeHex]);

  const chrome = deriveUIColors(theme.palette, theme.category).bgChrome;
  const insets = stripInsets(platform);
  const conn = getActiveHostConnection();
  const fallbackOrigin = (conn.mode === "bundled" && conn.origin) ? conn.origin : window.location.origin;
  const reach = hostReach(self?.url ?? fallbackOrigin);
  const activeData: NameplateData = {
    name: self?.name ?? hostLabel,
    userMachine: selfFacts.machine,
    os: selfFacts.os,
    kind: reach.kind,
    link: reach.link,
    agents: selfFacts.agents,
  };

  const selfAccent = self?.accentColor && HOST_ACCENT_HEX.test(self.accentColor) ? self.accentColor : null;
  const swatchColor = stripeHex ?? selfAccent;

  const offlineSettingsBtn =
    offlineSingleBar && onOpenSettings ? (
      <button
        type="button"
        data-testid="shell-strip-settings-btn"
        aria-label="Settings"
        onClick={onOpenSettings}
        className="rk-shell-no-drag inline-flex h-6 items-center gap-1 rounded px-2 text-[11px] font-medium opacity-80 transition-opacity hover:bg-white/10 hover:opacity-100"
      >
        <svg
          width="13"
          height="13"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <circle cx="12" cy="12" r="3" />
          <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
        </svg>
        <span>Settings</span>
      </button>
    ) : null;

  if (title !== undefined || !interactive || !servers) {
    const bg = titlebarHex ?? chrome;
    return (
      <div
        ref={rootRef}
        data-testid="shell-titlebar-strip"
        data-single-bar={offlineSingleBar ? "true" : undefined}
        className="rk-shell-drag shrink-0 flex items-center gap-2 select-none"
        style={{
          height: `${SHELL_STRIP_HEIGHT_PX}px`,
          backgroundColor: bg,
          color: stripLabelColor(bg),
          paddingLeft: insets.left,
          paddingRight: insets.right,
          ...(title !== undefined ? { justifyContent: "center" } : {}),
        }}
      >
        {title === undefined && (connected !== undefined || offlineSingleBar) ? (
          <>
            {!offlineSingleBar && <LeftSlot leftRef={leftRef} />}
            <Nameplate data={activeData} connected={offlineSingleBar ? false : connected} color={swatchColor} />
            <div className="rk-shell-drag flex-1 min-w-[12px] h-full" />
            {offlineSingleBar ? offlineSettingsBtn : <ToolSlot toolRef={toolRef} />}
          </>
        ) : (
          <span
            data-testid={title !== undefined ? "shell-titlebar-popout-title" : "shell-titlebar-host-name"}
            className="min-w-0 truncate text-xs"
          >
            {title ?? hostLabel}
          </span>
        )}
      </div>
    );
  }

  const hovered = hoverId !== null ? servers.find((s) => s.id === hoverId) : undefined;
  const preview = hovered !== undefined && !isSelfHost(hovered);
  const hoveredAccent = hovered?.accentColor && HOST_ACCENT_HEX.test(hovered.accentColor) ? hovered.accentColor : null;
  const displayColor = preview ? hoveredAccent : swatchColor;
  const style: CssVarStyle = {
    height: `${SHELL_STRIP_HEIGHT_PX}px`,
    backgroundColor: chrome,
    color: stripLabelColor(chrome),
    paddingLeft: insets.left,
    paddingRight: insets.right,
    "--rk-strip-bg": chrome,
  };

  return (
    <div
      ref={rootRef}
      data-testid="shell-titlebar-strip"
      data-single-bar={offlineSingleBar ? "true" : undefined}
      data-hints={holdHints ? "on" : "off"}
      data-hold={holdHints ? "true" : "false"}
      data-dragging={dragging ? "true" : "false"}
      className={[
        "rk-strip rk-shell-drag shrink-0 select-none",
        lit ? `rk-strip-fx-${effect}` : "",
        `rk-strip-motion-${appliedMotion}`,
      ]
        .filter(Boolean)
        .join(" ")}
      style={style}
    >
      <div
        ref={layerRef}
        aria-hidden="true"
        className="rk-strip-layer"
        onAnimationEnd={(e) => e.currentTarget.classList.remove("rk-strip-fade-go", "rk-strip-wipe-go")}
      />
      <div
        ref={sweepRef}
        aria-hidden="true"
        className="rk-strip-sweep"
        onAnimationEnd={(e) => e.currentTarget.classList.remove("rk-strip-sweep-go")}
      />
      <div
        ref={flashRef}
        aria-hidden="true"
        className="rk-strip-flash"
        onAnimationEnd={(e) => e.currentTarget.classList.remove("rk-strip-flash-go")}
      />
      <div className="rk-strip-row">
        {!offlineSingleBar && <LeftSlot leftRef={leftRef} />}
        <Nameplate
          data={preview && hovered ? previewNameplate(hovered) : activeData}
          activeName={activeData.name}
          peek={preview}
          color={displayColor}
          showQuickHostSwitcher={showQuickHostSwitcher}
          connected={offlineSingleBar ? false : connected}
          onLayout={measureLight}
        />
        <div className="rk-shell-drag flex-1 min-w-[12px] h-full" />
        {offlineSingleBar ? offlineSettingsBtn : <ToolSlot toolRef={toolRef} />}
      </div>
    </div>
  );
}
