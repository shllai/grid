import {
  Component,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import * as TanStackRouter from "@tanstack/react-router";
import { getRiffPresets } from "@/api/client";
import { controlClass } from "@/components/control";
import { MENU_ROW_KBD_CLASS } from "@/components/controls";
import { NOTIFICATIONS_HELP_URL } from "@/components/global-chrome";
import { BoolToggle, SettingsAllPanel } from "@/components/settings-all-panel";
import { SettingsAgentsPanel } from "@/components/settings-agents-panel";
import { DaemonAutostartRow } from "@/components/settings-autostart-row";
import { SETTINGS_TOGGLE_BASE, settingsButtonClass } from "@/components/settings-controls";
import { useSettingsRegistry, type SettingsRegistry } from "@/components/settings-registry-seam";
import { SettingsRemotePanel } from "@/components/settings-remote-panel";
import {
  SettingsScopeProvider,
  SettingsScopeStrip,
  scopeAccentStyle,
  useSettingsScope,
} from "@/components/settings-scope-mark";
import {
  SettingsShortcutsPanel,
  type MacroPaletteTarget,
} from "@/components/settings-shortcuts-panel";
import { SettingsAppPrefs } from "@/components/settings-strip-prefs";
import { EXECUTION_COLOR } from "@/components/pr-status-model";
import { ExecutionBadgeSvg } from "@/components/status-dot";
import { PreferenceRow, SettingsTopic } from "@/components/text-setting-core";
import { ThemePickerList } from "@/components/theme-picker-list";
import { Tip, TipGroup } from "@/components/tip";
import { TERMINAL_FONT_BOUNDS, useChromeDispatch, useChromeState } from "@/contexts/chrome-context";
import { useGuiOffRequest } from "@/contexts/gui-off-context";
import { useOptionalInstanceAccent } from "@/contexts/instance-accent-context";
import { useOptionalInstanceName } from "@/contexts/instance-name-context";
import { useOptionalPaletteActions } from "@/contexts/palette-actions-context";
import { useOptionalSessionContext } from "@/contexts/session-context";
import type { OpenSettings, SettingsTab } from "@/contexts/settings-dialog-context";
import { SettingsHostScopeProvider } from "@/contexts/settings-host-scope-context";
import {
  ThemeProvider,
  useOptionalTheme,
  useTheme,
  useThemeActions,
} from "@/contexts/theme-context";
import { useActionChords } from "@/hooks/use-action-chord";
import { useAppZoom } from "@/hooks/use-app-zoom";
import { usePushSubscription } from "@/hooks/use-push-subscription";
import { useSettingsAnchor } from "@/hooks/use-settings-anchor";
import { useStripPrefs } from "@/hooks/use-strip-prefs";
import { hostKeyForConnection, useHostConnection, type HostConnection } from "@/lib/host-connection";
import { isMacroActionId } from "@/lib/macros";
import { TELEMETRY_ENABLED_KEY } from "@/lib/palette/telemetry";
import { useEasterEggsEnabled } from "@/lib/screen-break-store";
import {
  registrySettingKey,
  SETTINGS_PLACES,
  SETTINGS_TABS,
  type SettingsAddress,
} from "@/lib/settings-address";
import { canUseShellPrefs, isShell } from "@/lib/shell";
import { SHELL_NOTIFICATIONS_KEY } from "@/lib/shell-notifications";
import {
  STATUS_BADGE_STYLE_KEY,
  useStatusBadgeStyle,
  type StatusBadgeStyle,
} from "@/lib/status-badge-style";
import {
  EASTER_EGGS_STORAGE_KEY,
  TERMINAL_FONT_STORAGE_KEY,
  THEME_DARK_STORAGE_KEY,
  THEME_LIGHT_STORAGE_KEY,
  THEME_STORAGE_KEY,
} from "@/lib/viewer-prefs-cache";
import { useViewerPrefs } from "@/lib/viewer-prefs-store";

function EnsureThemeProvider({ children }: { children: ReactNode }) {
  const hasTheme = useOptionalTheme() !== null;
  return hasTheme ? <>{children}</> : <ThemeProvider>{children}</ThemeProvider>;
}

/** Theme surface: mode buttons + the shared searchable picker rendered inline. */
function ThemePairControl({ appWide }: { appWide: boolean }) {
  const { preference, resolved, theme, themeDark, themeLight } = useTheme();
  const { setTheme } = useThemeActions();
  const mode = preference === "system" ? "system" : resolved;

  const modeButton = (m: "system" | "light" | "dark", label: string, onPick: () => void) => (
    <button
      type="button"
      onClick={onPick}
      aria-pressed={mode === m}
      className={controlClass({
        variant: "toggle",
        base: SETTINGS_TOGGLE_BASE,
        pressed: mode === m,
      })}
    >
      {label}
    </button>
  );

  return (
    <PreferenceRow
      label="Theme"
      sublabel="Mode plus the theme each mode resolves to"
      meta={
        appWide
          ? "viewer.theme · viewer.themeDark · viewer.themeLight"
          : `${THEME_STORAGE_KEY} · ${THEME_DARK_STORAGE_KEY} · ${THEME_LIGHT_STORAGE_KEY}`
      }
      scope={appWide ? "app" : "local"}
      anchor={SETTINGS_PLACES.theme}
    >
      <div className="flex gap-1.5 mb-2" role="group" aria-label="Theme mode">
        {modeButton("system", "System", () => setTheme("system"))}
        {modeButton("light", "Light", () => setTheme(themeLight))}
        {modeButton("dark", "Dark", () => setTheme(themeDark))}
      </div>
      <div className="max-w-[420px]">
        <ThemePickerList
          checkedIds={[themeDark, themeLight]}
          initialSelectedId={theme.id}
          onConfirm={(t) => setTheme(t.id)}
          onEscape={(e, consumed) => {
            if (consumed) e.stopPropagation();
          }}
          cancelOnLeave
          collapsible
        />
      </div>
    </PreferenceRow>
  );
}

const ZOOM_STEP_BUTTON_CLASS = controlClass({ variant: "icon", glint: false, disabled: false });
const ZOOM_RESET_BUTTON_CLASS = `ml-2 ${settingsButtonClass}`;

function ZoomStepper({
  value,
  decrease,
  increase,
  reset,
}: {
  value: string;
  decrease: { label: string; tip: string; onClick: () => void; disabled?: boolean };
  increase: { label: string; tip: string; onClick: () => void; disabled?: boolean };
  reset: { label: string; onClick: () => void };
}) {
  return (
    <div className="flex items-center gap-1.5">
      <Tip label={decrease.tip}>
        <button
          type="button"
          onClick={decrease.onClick}
          disabled={decrease.disabled}
          aria-label={decrease.label}
          className={ZOOM_STEP_BUTTON_CLASS}
        >
          −
        </button>
      </Tip>
      <span className="text-xs text-text-primary min-w-[4ch] text-center tabular-nums" aria-live="polite">
        {value}
      </span>
      <Tip label={increase.tip}>
        <button
          type="button"
          onClick={increase.onClick}
          disabled={increase.disabled}
          aria-label={increase.label}
          className={ZOOM_STEP_BUTTON_CLASS}
        >
          +
        </button>
      </Tip>
      <button type="button" onClick={reset.onClick} aria-label={reset.label} className={ZOOM_RESET_BUTTON_CLASS}>
        Reset
      </button>
    </div>
  );
}

const TERMINAL_ZOOM_ACTIONS = ["terminal-font-increase", "terminal-font-decrease", "terminal-font-reset"] as const;

function withChords(text: string, chords: string): string {
  return chords ? `${text} · ${chords}` : text;
}

function TerminalFontControl({ appWide }: { appWide: boolean }) {
  const { terminalFontSize } = useChromeState();
  const { increaseTerminalFont, decreaseTerminalFont, resetTerminalFont } = useChromeDispatch();
  const chords = useActionChords(TERMINAL_ZOOM_ACTIONS).join(" ");
  return (
    <PreferenceRow
      label="Terminal text"
      sublabel={withChords("Terminals only", chords)}
      meta={appWide ? "viewer.terminalFontSize" : TERMINAL_FONT_STORAGE_KEY}
      scope={appWide ? "app" : "local"}
      anchor={SETTINGS_PLACES.terminalFont}
    >
      <ZoomStepper
        value={`${terminalFontSize}px`}
        decrease={{
          label: "Decrease terminal font",
          tip: "Smaller terminal text",
          onClick: decreaseTerminalFont,
          disabled: terminalFontSize <= TERMINAL_FONT_BOUNDS.min,
        }}
        increase={{
          label: "Increase terminal font",
          tip: "Bigger terminal text",
          onClick: increaseTerminalFont,
          disabled: terminalFontSize >= TERMINAL_FONT_BOUNDS.max,
        }}
        reset={{ label: "Reset terminal font", onClick: resetTerminalFont }}
      />
    </PreferenceRow>
  );
}

const APP_ZOOM_READ_ONLY_HINT = { browser: "Your browser controls this", "old-app": "Use the View menu" } as const;

function AppZoomControl() {
  const zoom = useAppZoom();
  if (zoom.mode !== "live") {
    return (
      <PreferenceRow label="App zoom" sublabel={APP_ZOOM_READ_ONLY_HINT[zoom.mode]}>
        <div className="flex items-center gap-1.5 pt-1">
          {[zoom.chords.in, zoom.chords.out, zoom.chords.reset].map((chord) => (
            <kbd key={chord} className={MENU_ROW_KBD_CLASS}>
              {chord}
            </kbd>
          ))}
        </div>
      </PreferenceRow>
    );
  }
  const { chords } = zoom;
  return (
    <PreferenceRow
      label="App zoom"
      sublabel={`Everything, terminals included · ${chords.in} ${chords.out} ${chords.reset}`}
      meta="view.zoomLevel"
      scope="app"
    >
      <ZoomStepper
        value={zoom.percent ?? "…"}
        decrease={{ label: "Zoom out", tip: "Zoom out", onClick: () => zoom.step("out"), disabled: zoom.atMin }}
        increase={{ label: "Zoom in", tip: "Zoom in", onClick: () => zoom.step("in"), disabled: zoom.atMax }}
        reset={{ label: "Reset app zoom", onClick: () => zoom.step("reset") }}
      />
    </PreferenceRow>
  );
}

function NotificationsControl() {
  const { state, enable, sendTest, appWide } = usePushSubscription();
  const { surface, hostName } = useSettingsScope();
  const shell = surface === "shell";
  const localSublabel = shell ? `OS notifications for ${hostName}` : `Web Push to this browser for ${hostName}`;
  const localMeta = shell ? SHELL_NOTIFICATIONS_KEY : "Web Push subscription";
  const subscribed = state === "subscribed";
  const denied = state === "denied";

  const actionBtn = settingsButtonClass;

  return (
    <PreferenceRow
      label="Notifications"
      sublabel={appWide ? "OS notifications from this app" : localSublabel}
      meta={appWide ? "viewer.shellNotifications" : localMeta}
      scope={appWide ? "app" : "local"}
      anchor={SETTINGS_PLACES.notifications}
    >
      {state === "unsupported" && !shell ? (
        <p className="text-xs text-text-secondary pt-1">Not supported in this browser</p>
      ) : (
        <div className="flex flex-col gap-2">
          <span className="flex items-center gap-2 text-xs text-text-primary" role="status">
            <span
              aria-hidden="true"
              className={`inline-block w-1.5 h-1.5 rounded-full ${
                subscribed ? "bg-accent-green" : "bg-text-secondary"
              }`}
            />
            {subscribed
              ? shell
                ? "Enabled on this device"
                : "Subscribed on this device"
              : denied && !shell
                ? "Blocked in browser settings"
                : shell
                  ? "Not enabled"
                  : "Not subscribed"}
          </span>
          <div className="flex items-center gap-1.5 flex-wrap">
            {!subscribed && (
              <button type="button" onClick={() => void enable()} className={actionBtn}>
                Enable notifications
              </button>
            )}
            <Tip label={subscribed ? "Send a local test notification" : "Enable notifications first"}>
              <button
                type="button"
                onClick={() => void sendTest()}
                disabled={!subscribed}
                className={actionBtn}
              >
                Send test notification
              </button>
            </Tip>
          </div>
          {denied && !shell && (
            <p className="text-[10px] text-text-secondary">
              Re-allow notifications for this site in your browser/OS settings.
            </p>
          )}
          {!shell && (
            <a
              href={NOTIFICATIONS_HELP_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="text-[10px] text-accent hover:underline w-fit"
            >
              Setup &amp; troubleshooting guide ↗
            </a>
          )}
        </div>
      )}
    </PreferenceRow>
  );
}

export const SETTINGS_TAB_LABELS: Record<SettingsTab, string> = {
  general: "General",
  appearance: "Appearance",
  agents: "Agents",
  hosts: "Hosts",
  shortcuts: "Shortcuts",
  all: "All settings",
};

function SettingsTabList({
  activeTab,
  onSelect,
}: {
  activeTab: SettingsTab;
  onSelect: (tab: SettingsTab) => void;
}) {
  const tabRefs = useRef<Partial<Record<SettingsTab, HTMLButtonElement | null>>>({});

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    const delta =
      e.key === "ArrowDown" || e.key === "ArrowRight"
        ? 1
        : e.key === "ArrowUp" || e.key === "ArrowLeft"
          ? -1
          : 0;
    if (delta === 0) return;
    e.preventDefault();
    const idx = SETTINGS_TABS.findIndex((tab) => tab === activeTab);
    const next = SETTINGS_TABS[(idx + delta + SETTINGS_TABS.length) % SETTINGS_TABS.length];
    onSelect(next);
    tabRefs.current[next]?.focus();
  };

  return (
    <div
      role="tablist"
      aria-label="Settings sections"
      onKeyDown={onKeyDown}
      className="flex gap-1 overflow-x-auto border-b border-border pb-2 min-[480px]:flex-col min-[480px]:w-[200px] min-[480px]:shrink-0 min-[480px]:overflow-visible min-[480px]:border-b-0 min-[480px]:border-r min-[480px]:pb-0 min-[480px]:pr-3"
    >
      {SETTINGS_TABS.map((tab) => {
        const active = tab === activeTab;
        return (
          <button
            key={tab}
            ref={(el) => {
              tabRefs.current[tab] = el;
            }}
            type="button"
            role="tab"
            id={`settings-tab-${tab}`}
            data-testid={`grid-v2-client-settings-section-${tab}`}
            aria-selected={active}
            aria-controls={`settings-panel-${tab}`}
            tabIndex={active ? 0 : -1}
            onClick={() => onSelect(tab)}
            className={`text-left whitespace-nowrap text-xs px-2.5 py-1.5 rounded transition-colors ${
              active
                ? "bg-accent-green/15 text-text-primary"
                : "text-text-secondary hover:text-text-primary hover:bg-bg-inset/70"
            }`}
          >
            {SETTINGS_TAB_LABELS[tab]}
          </button>
        );
      })}
    </div>
  );
}

function HostOfflineNotice({
  sectionLabel,
  onOpenHosts,
}: {
  sectionLabel: string;
  onOpenHosts: () => void;
}) {
  return (
    <div
      data-testid="settings-host-offline-notice"
      role="status"
      className="rounded border border-dashed border-border bg-bg-card px-3 py-2.5 text-xs text-text-secondary space-y-2"
    >
      <p className="text-text-primary font-medium">
        No host connected — {sectionLabel} settings require an online host.
      </p>
      <p className="text-[11px] leading-relaxed">
        App-scoped sections (<strong>Hosts</strong>, <strong>Appearance</strong>, and{" "}
        <strong>Shortcuts</strong>) remain fully functional offline. Connect or start a host to edit{" "}
        {sectionLabel.toLowerCase()} settings.
      </p>
      <button
        type="button"
        data-testid="settings-host-offline-go-hosts"
        onClick={onOpenHosts}
        className={settingsButtonClass}
      >
        Open Hosts
      </button>
    </div>
  );
}

function GeneralPanel({
  registry,
  hostOnline = true,
  onOpenHosts,
}: {
  registry: SettingsRegistry;
  hostOnline?: boolean;
  onOpenHosts?: () => void;
}) {
  const autoNameEntry = registry.entries.find((e) => e.key === "auto_name");
  const prWatchEntry = registry.entries.find((e) => e.key === "pr_nudge");
  const telemetryEntry = registry.entries.find((e) => e.key === TELEMETRY_ENABLED_KEY);
  const whatsNewEntry = registry.entries.find((e) => e.key === "announcements.whats_new");
  const [easterEggsOn, setEasterEggsOn] = useEasterEggsEnabled();
  const { confirmed, sharesAppearancePrefs } = useViewerPrefs();
  const appearanceAppWide = confirmed !== null && sharesAppearancePrefs;
  return (
    <div className="space-y-4">
      {!hostOnline && onOpenHosts && (
        <HostOfflineNotice sectionLabel="General" onOpenHosts={onOpenHosts} />
      )}
      {hostOnline && <DaemonAutostartRow registry={registry} />}
      <SettingsTopic label="Behaviour">
        <PreferenceRow
          label="Auto-name tabs"
          sublabel={autoNameEntry?.description}
          meta="auto_name"
          scope="host"
          htmlFor="settings-auto-name"
          anchor={SETTINGS_PLACES.autoName}
        >
          <BoolToggle
            id="settings-auto-name"
            label="Auto-name tabs"
            on={registry.settingValue("auto_name") === true}
            disabled={!hostOnline}
            commit={(on) => registry.commitSetting("auto_name", on)}
          />
        </PreferenceRow>
        <PreferenceRow
          label="PR watch"
          sublabel={prWatchEntry?.description}
          meta="pr_nudge"
          scope="host"
          htmlFor="settings-pr-watch"
          anchor={SETTINGS_PLACES.prWatch}
        >
          <BoolToggle
            id="settings-pr-watch"
            label="PR watch"
            on={registry.settingValue("pr_nudge") !== false}
            disabled={!hostOnline}
            commit={(on) => registry.commitSetting("pr_nudge", on)}
          />
        </PreferenceRow>
        <PreferenceRow
          label="Easter eggs"
          sublabel="Automatic screen-break Easter eggs on PR merge and available updates; palette triggers always work"
          meta={appearanceAppWide ? "viewer.easterEggs" : EASTER_EGGS_STORAGE_KEY}
          scope={appearanceAppWide ? "app" : "local"}
          htmlFor="settings-easter-eggs"
          anchor={SETTINGS_PLACES.easterEggs}
        >
          <BoolToggle
            id="settings-easter-eggs"
            label="Easter eggs"
            on={easterEggsOn}
            commit={async (on) => setEasterEggsOn(on)}
          />
        </PreferenceRow>
        {telemetryEntry && typeof telemetryEntry.value === "boolean" && (
          <PreferenceRow
            label="Anonymous usage telemetry"
            sublabel={telemetryEntry.description}
            meta={TELEMETRY_ENABLED_KEY}
            scope="host"
            htmlFor="settings-telemetry"
          >
            <BoolToggle
              id="settings-telemetry"
              label="Anonymous usage telemetry"
              on={telemetryEntry.value}
              commit={(on) => registry.commitSetting(TELEMETRY_ENABLED_KEY, on)}
            />
          </PreferenceRow>
        )}
        {whatsNewEntry && (
          <PreferenceRow
            label={whatsNewEntry.description}
            meta="announcements.whats_new"
            scope="host"
            htmlFor="settings-whats-new"
          >
            <BoolToggle
              id="settings-whats-new"
              label={whatsNewEntry.description}
              on={whatsNewEntry.value !== false}
              commit={(on) => registry.commitSetting(whatsNewEntry.key, on)}
            />
          </PreferenceRow>
        )}
      </SettingsTopic>
      <SettingsTopic label="Notifications">
        <NotificationsControl />
      </SettingsTopic>
    </div>
  );
}

const STATUS_BADGE_OPTIONS: readonly {
  id: StatusBadgeStyle;
  label: string;
}[] = [
  { id: "hex", label: "Hexagon" },
  { id: "matrix4", label: "4×4 matrix" },
  { id: "matrix3", label: "3×3 matrix" },
];

function StatusBadgeStyleControl({ appWide }: { appWide: boolean }) {
  const [style, setStyle] = useStatusBadgeStyle();
  return (
    <PreferenceRow
      label="Status badge"
      sublabel="Execution indicator on tab icons"
      meta={appWide ? "viewer.statusBadgeStyle" : STATUS_BADGE_STYLE_KEY}
      scope={appWide ? "app" : "local"}
    >
      <div className="flex flex-wrap gap-1.5" role="group" aria-label="Status badge style">
        {STATUS_BADGE_OPTIONS.map((opt) => {
          const pressed = style === opt.id;
          return (
            <button
              key={opt.id}
              type="button"
              onClick={() => setStyle(opt.id)}
              aria-pressed={pressed}
              className={controlClass({
                variant: "toggle",
                base: SETTINGS_TOGGLE_BASE,
                pressed,
              })}
            >
              <span className="inline-flex items-center gap-1" aria-hidden="true">
                <span className={EXECUTION_COLOR.working}>
                  <ExecutionBadgeSvg execution="working" style={opt.id} size={11} />
                </span>
                <span className={EXECUTION_COLOR.waiting}>
                  <ExecutionBadgeSvg execution="waiting" style={opt.id} size={11} />
                </span>
                <span className={EXECUTION_COLOR.failed}>
                  <ExecutionBadgeSvg execution="failed" style={opt.id} size={11} />
                </span>
              </span>
              <span>{opt.label}</span>
            </button>
          );
        })}
      </div>
    </PreferenceRow>
  );
}

function AppearancePanel() {
  const { confirmed, sharesAppearancePrefs } = useViewerPrefs();
  const { surface } = useSettingsScope();
  const stripPrefs = useStripPrefs();
  const appearanceAppWide = confirmed !== null && sharesAppearancePrefs;
  return (
    <div className="space-y-4">
      <SettingsTopic label="Theme">
        <ThemePairControl appWide={appearanceAppWide} />
        <StatusBadgeStyleControl appWide={appearanceAppWide} />
      </SettingsTopic>
      {surface === "shell" && stripPrefs.canSet && (
        <SettingsTopic label="Titlebar">
          <SettingsAppPrefs prefs={stripPrefs} />
        </SettingsTopic>
      )}
      <SettingsTopic label="Zoom" anchor={SETTINGS_PLACES.zoom}>
        <TerminalFontControl appWide={confirmed !== null} />
        <AppZoomControl />
      </SettingsTopic>
    </div>
  );
}

function AgentsTabPanel({
  address,
  onNavigateAddress,
}: {
  address: SettingsAddress;
  onNavigateAddress: OpenSettings;
}) {
  const sessionCtx = useOptionalSessionContext();
  return (
    <SettingsAgentsPanel
      servers={sessionCtx?.servers}
      sessionsByServer={sessionCtx?.sessionsByServer}
      address={address}
      onOpenAddress={onNavigateAddress}
    />
  );
}

class RouterMatchesBoundary extends Component<
  { children: ReactNode; fallback: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? this.props.fallback : this.props.children;
  }
}

function ShortcutsTabPanelInner({
  matches,
}: {
  matches: ReadonlyArray<{ params?: unknown }>;
}) {
  const ctx = useOptionalSessionContext();
  const allActions = useOptionalPaletteActions() ?? [];

  let serverParam: string | undefined;
  let windowParam: string | undefined;
  for (let i = matches.length - 1; i >= 0; i--) {
    const p = (matches[i]?.params ?? {}) as { server?: string; window?: string };
    if (serverParam === undefined && typeof p.server === "string") serverParam = p.server;
    if (windowParam === undefined && typeof p.window === "string") windowParam = p.window;
  }
  const server = ctx?.currentServer ?? serverParam ?? "";
  const sessionName = useMemo(() => {
    if (!windowParam || !server || !ctx) return undefined;
    return (ctx.sessionsByServer.get(server) ?? []).find((s) =>
      s.windows.some((w) => w.windowId === windowParam),
    )?.name;
  }, [ctx, server, windowParam]);

  const macroPaletteTargets = useMemo<MacroPaletteTarget[] | undefined>(
    () =>
      server
        ? allActions
            .filter((a) => !isMacroActionId(a.id))
            .map((a) => ({ id: a.id, label: a.label }))
        : undefined,
    [server, allActions],
  );

  const [riffPresetNames, setRiffPresetNames] = useState<string[] | null>(null);
  useEffect(() => {
    if (!sessionName) {
      setRiffPresetNames(null);
      return;
    }
    let cancelled = false;
    getRiffPresets(server, sessionName)
      .then((data) => {
        if (!cancelled) setRiffPresetNames(data.riffPresets.map((p) => p.name));
      })
      .catch(() => {
        if (!cancelled) setRiffPresetNames(null);
      });
    return () => {
      cancelled = true;
    };
  }, [server, sessionName]);

  return (
    <SettingsShortcutsPanel
      paletteTargets={macroPaletteTargets}
      riffPresetNames={riffPresetNames}
    />
  );
}

function ShortcutsTabWithMatches() {
  const matches = TanStackRouter.useMatches();
  return <ShortcutsTabPanelInner matches={matches} />;
}

function ShortcutsTabPanel() {
  if (typeof TanStackRouter.useMatches !== "function") {
    return <ShortcutsTabPanelInner matches={[]} />;
  }
  return (
    <RouterMatchesBoundary fallback={<ShortcutsTabPanelInner matches={[]} />}>
      <ShortcutsTabWithMatches />
    </RouterMatchesBoundary>
  );
}

export interface SettingsSurfaceProps {
  address: SettingsAddress;
  onNavigateAddress: OpenSettings;
  arrival?: number;
  quietAddress?: { readonly current: string | undefined };
  cancelArrivalRef?: React.RefObject<(() => void) | null>;
  hideTabList?: boolean;
  mode?: "tab" | "dialog";
  /** Target host connection for host-scoped sections (`General`, `Agents`, `All`). */
  hostConnection?: HostConnection | null;
  /** Optional display name override for the scoped host (from Host scope picker). */
  hostName?: string;
  /** Whether a connected host is available for host-scoped sections. */
  hostOnline?: boolean;
  /** Stable key identifying the scoped host so panels refresh on host switch. */
  hostScopeKey?: string;
  className?: string;
}

/**
 * Single registry-driven Settings surface (`Constitution IV`).
 *
 * Mounted inside the ephemeral client-local Settings tab (`ClientSettingsTab`,
 * `mode="tab"`) and retained for graceful rendering of legacy `kind: "settings"`
 * tabs in existing `state.db` files (`GridV2TabView`, `mode="tab"`).
 * Never mounts `role="dialog"`, `aria-modal`, `useFocusTrap`, or `useOccludes("modal")`.
 */
export function SettingsSurface(props: SettingsSurfaceProps) {
  const effectiveOnline = props.hostOnline ?? true;
  const effectiveScopeKey =
    props.hostScopeKey ??
    (props.hostConnection ? hostKeyForConnection(props.hostConnection) : "default");

  return (
    <EnsureThemeProvider>
      <SettingsHostScopeProvider
        hostConnection={props.hostConnection ?? null}
        hostScopeKey={effectiveScopeKey}
        hostOnline={effectiveOnline}
      >
        <SettingsSurfaceInner
          {...props}
          hostOnline={effectiveOnline}
          hostScopeKey={effectiveScopeKey}
        />
      </SettingsHostScopeProvider>
    </EnsureThemeProvider>
  );
}

function SettingsSurfaceInner({
  address,
  onNavigateAddress,
  arrival = 0,
  quietAddress,
  cancelArrivalRef,
  hideTabList = false,
  mode = "tab",
  hostConnection = null,
  hostName: hostNameOverride,
  hostOnline = true,
  hostScopeKey = "default",
  className = "",
}: SettingsSurfaceProps) {
  const activeTab = address.tab;
  const instanceName = useOptionalInstanceName();
  const displayName = instanceName?.displayName ?? "";
  const accent = useOptionalInstanceAccent();
  const stripeHex = accent?.stripeHex ?? null;
  const { confirmed } = useViewerPrefs();
  const shell = isShell();
  const appAvailable = shell && (canUseShellPrefs() || confirmed !== null);
  const surfaceRef = useRef<HTMLDivElement>(null);

  useSettingsAnchor(address, surfaceRef, arrival, quietAddress, cancelArrivalRef);

  const registry = useSettingsRegistry({
    requestGuiOff: useGuiOffRequest()?.request,
    hostConnection,
    hostOnline,
  });
  const hostConn = useHostConnection();
  const fallbackHostName =
    hostConn.mode === "bundled"
      ? hostConn.name || "this host"
      : window.location.hostname || "this host";
  const effectiveHostName =
    hostNameOverride?.trim() || (hostOnline ? displayName || fallbackHostName : "no host connected");

  return (
    <SettingsScopeProvider
      surface={shell ? "shell" : "browser"}
      hostName={effectiveHostName}
      appAvailable={appAvailable}
    >
      <div
        ref={surfaceRef}
        data-testid="settings-surface"
        data-settings-mode={mode}
        data-settings-host-online={String(hostOnline)}
        data-settings-host-scope={hostScopeKey}
        style={mode === "tab" ? scopeAccentStyle(stripeHex) : undefined}
        className={`flex flex-1 min-h-0 min-w-0 flex-col bg-bg-primary text-[11px] ${className}`}
      >
        <SettingsScopeStrip />
        <TipGroup>
          <div className="flex flex-1 min-h-0 min-w-0 flex-col gap-3 p-3 min-[480px]:flex-row">
            {!hideTabList && (
              <SettingsTabList
                activeTab={activeTab}
                onSelect={(tab) => onNavigateAddress(tab)}
              />
            )}
            {SETTINGS_TABS.map((tab) => {
              const active = tab === activeTab;
              return (
                <div
                  key={tab}
                  role="tabpanel"
                  id={`settings-panel-${tab}`}
                  aria-labelledby={`settings-tab-${tab}`}
                  hidden={!active}
                  className="flex-1 min-w-0 min-h-0 overflow-y-auto"
                >
                  <div
                    className={
                      tab === "general" || tab === "appearance" || tab === "hosts"
                        ? "max-w-3xl"
                        : undefined
                    }
                  >
                    {active && tab === "general" && (
                      <GeneralPanel
                        key={hostScopeKey}
                        registry={registry}
                        hostOnline={hostOnline}
                        onOpenHosts={() => onNavigateAddress("hosts")}
                      />
                    )}
                    {active && tab === "appearance" && <AppearancePanel />}
                    {active && tab === "agents" &&
                      (hostOnline ? (
                        <AgentsTabPanel
                          key={hostScopeKey}
                          address={address}
                          onNavigateAddress={onNavigateAddress}
                        />
                      ) : (
                        <HostOfflineNotice
                          sectionLabel="Agents"
                          onOpenHosts={() => onNavigateAddress("hosts")}
                        />
                      ))}
                    {active && tab === "hosts" && (
                      <SettingsRemotePanel
                        registry={registry}
                        address={address}
                        arrival={arrival}
                      />
                    )}
                    {active && tab === "all" &&
                      (hostOnline ? (
                        <SettingsAllPanel
                          key={hostScopeKey}
                          registry={registry}
                          initialQuery={registrySettingKey(address)}
                        />
                      ) : (
                        <HostOfflineNotice
                          sectionLabel="All"
                          onOpenHosts={() => onNavigateAddress("hosts")}
                        />
                      ))}
                    {active && tab === "shortcuts" && <ShortcutsTabPanel />}
                  </div>
                </div>
              );
            })}
          </div>
        </TipGroup>
      </div>
    </SettingsScopeProvider>
  );
}
