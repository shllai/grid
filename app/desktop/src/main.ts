/**
 * Main process — lifecycle, the multi-window BrowserWindow registry, per-
 * (window, host) WebContentsViews, security wiring, IPC, the welcome ↔
 * host-view routing, and local-daemon control. ("Host" = an rk instance;
 * "server" is reserved for tmux servers. The `servers:*` IPC channels and
 * the bridge's `servers` group keep their names — they are the web SPA's
 * contract.)
 *
 * ONE PROCESS, MANY WINDOWS: `requestSingleInstanceLock` keeps userData
 * single-owner (a lock-less launch quits; `second-instance` opens a new
 * window HERE), and a window registry replaces the v1 single `mainWindow`.
 * Host content renders in ONE PERSISTENT WebContentsView PER (WINDOW, HOST)
 * pair (created lazily, kept alive until the host is removed or the window
 * is torn down), so a host switch is an instant detach/attach flip that
 * preserves live renderer state — WS/SSE connections, xterm scrollback,
 * scroll position — never a reload. The same host may show in N windows,
 * each an independent view; views never migrate between windows. Each
 * window's own webContents serves only the welcome page. Per-view decision
 * logic + badge/theme caches: ./views (electron-free, node:test covered);
 * window decisions (duplication targets, titles, restore): ./window-registry;
 * the cold-start window-set store: ./windows (windows.json).
 *
 * Web-tile GUEST views (the SPA's native-engine web tabs) are per-(window,
 * host, tabKey) WebContentsViews attached as SIBLINGS of the host view on the
 * window's contentView (a child of the host view never paints — Electron
 * 43/Linux), in a dedicated hardened partition with NO preload. Their
 * registry (./web-views, electron-free, node:test covered) is the z-order
 * authority: addChildView(host) raises the host above its guests, so the
 * attach seam re-raises the incoming host's guests and the detach seam hides
 * the outgoing host's. The `web:*` IPC surface — create/destroy/bounds/
 * visible/load/reload plus the parity channels back/forward/find/stop-find/
 * zoom/chords/devtools and the per-host mode query — is gated on a
 * registered-host sender that owns a
 * host view, plus tabKey membership under that sender. Every guest event
 * relays to the owning host webContents on the single `web:event` channel
 * (title/favicon/loading/failed/url+httpStatus/focus/find/chord/zoom). Chord
 * reclaim runs through `before-input-event` matched against the per-guest
 * SPA-uploaded table (pure matcher in ./chords, electron-free, node:test
 * covered): a match is preventDefaulted, hops focus to the host webContents,
 * and relays `chord` for the SPA to re-dispatch.
 *
 * This shell is a VIEWER (Constitution VI): it loads an existing `rk serve`
 * URL and NEVER spawns or supervises the rk daemon on its own initiative.
 * child_process is used ONLY for explicit user-initiated actions — `rk daemon`
 * start/stop/restart via the welcome card or the Daemon menu, and
 * `rk desktop update` via the App menu's Restart-to-Update click — and
 * read-only detection (`rk url`, `rk --version`, `rk desktop status`). There
 * is no auto-start and no auto-update anywhere; the tmux/server layer stays
 * independent of this process, and the CLI (not the shell) is the updater.
 *
 * Dev override: `GRID_DESKTOP_URL=http://localhost:6123 just dev-desktop`
 * loads that URL directly without persisting it to hosts.json (or
 * windows.json — sentinel windows are never persisted).
 */
import {
  app,
  BrowserWindow,
  dialog,
  ipcMain,
  IpcMainInvokeEvent,
  Menu,
  nativeImage,
  nativeTheme,
  net,
  powerMonitor,
  protocol,
  screen,
  session,
  shell,
  webContents,
  WebContents,
  WebContentsView,
} from "electron";
import { execFile, spawn } from "node:child_process";
import { X509Certificate } from "node:crypto";
import { existsSync, readFileSync, type FSWatcher, watch as fsWatch } from "node:fs";
import { readFile } from "node:fs/promises";
import { request as httpRequest } from "node:http";
import { homedir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { pathToFileURL } from "node:url";
import { promisify } from "node:util";
import {
  applyPowerEvent,
  INITIAL_POWER_STATE,
  type PowerEvent,
  type PowerState,
} from "./power-state";
import {
  BUNDLED_UI_ORIGIN,
  BUNDLED_UI_SCHEME,
  OFFLINE_HOST_ID,
  OFFLINE_SHELL_ROUTE,
  bundledOfflineRouteUrl,
  bundledUiCspHeader,
  bundledUiRouteUrl,
  hasBundledUiIndex,
  isAllowedBundledOutboundUrl,
  isBoundHostAuthTarget,
  isBundledUiMainFrame,
  isBundledUiOrigin,
  resolveBundledAssetRequest,
  resolveBundledUiDir,
  resolveEffectiveBundledUi,
  shouldStripBundledWsHeaders,
  validateBundledHostBinding,
} from "./bundled-ui";
import {
  GRID_API_VERSION_HEADER,
  GRID_CLIENT_API_CURRENT,
  checkServerApiCompatibility,
  classifyTlsCertificateError,
  type HealthApiVersion,
} from "./api-version";
import {
  classifyTransportError,
  hostSessionPartitionName,
  loadTransportDescriptor,
  tailnetSessionProxyConfig,
  type TransportDescriptor,
  type TransportFailureClass,
} from "./tailnet-transport";
import {
  buildTransportApproveRequest,
  buildTransportRevokeRequest,
  buildTransportStatusRequest,
  classifyHostProbeFailure,
  classifyHostRoute,
  deriveLocalTransportStatus,
  descriptorIdentity,
  isAuthorizedTransportLogin,
  parseTransportDaemonStatus,
  resolveExtraTailnetSuffix,
  resolveTransportDescriptorPath,
  shouldBlockTailnetWithoutTransport,
  type HostTransportState,
  type LocalTransportStatus,
  type TransportDaemonStatusResponse,
} from "./tailnet-controller";
import {
  DESKTOP_GRID_V2_ACTIVATION_POINT,
  emptyDesktopHostV2Registry,
  getDesktopHostV2State,
  parseV2HostStateReport,
  parseV2TabAddressPayload,
  upsertDesktopHostV2State,
  validateV2MoveBridgeRequest,
  type DesktopHostV2Registry,
} from "./grid-v2-bridge";
import {
  GRID_V2_PATHS,
  parseCreateHostPagePayload,
  parseCreatePageResponse,
  parseGridV2ErrorBody,
} from "./grid-v2-contract";
import {
  augmentPath,
  createAutoStartSessionState,
  daemonActionArgs,
  DaemonAction,
  DaemonStatus,
  decideLocalAttachAction,
  evaluateStartupAutoStart,
  hasLocalCliBinary,
  isDaemonAlreadyRunning,
  markExplicitLocalDaemonStop,
  parseDaemonStatusRunning,
  parseRkVersion,
  parseSessionCount,
  parseSuperviseDiagnose,
  parseSuperviseStatus,
  resolveRkBinary,
  rkCandidatePaths,
  rkInvocationErrorMessage,
  shllBinDir,
  type AutoStartSessionState,
  type LocalDaemonLifecycleEvent,
  type SuperviseDiagnoseReport,
  superviseActionArgs,
  superviseInstallNowArgs,
  unusableStoreError,
  waitForServerStart,
} from "./local-daemon";
import { badgePng, overlayDescription } from "./badge";
import { guestLoadingForRelay, nextGuestLoading, type GuestLoading } from "./guest-loading";
import {
  buildMenu,
  DaemonMenuInfo,
  MenuCallbacks,
  UpdateMenuInfo,
  WindowMenuEntry,
} from "./menu";
import {
  BLANK_UNDERLAY_URL,
  DEFAULT_STRIP_COLOR,
  fallbackStripCss,
  shouldInjectFallbackStrip,
  STRIP_HEIGHT_PX,
  symbolColorFor,
  welcomeStripColor,
} from "./strip";
import { adjacentHostId } from "./host-cycle";
import {
  canAutostartAtBoot,
  isLoopbackOrigin,
  isSameLoopbackPort,
  recoverCopy,
  recoverCycleHint,
  recoverFacts,
  shortOrigin,
  type RecoverKind,
} from "./recover";
import {
  availableUpdateVersion,
  isUpdateCheckDue,
  isValidGithubReleaseDownloadUrl,
  LATEST_DESKTOP_RELEASE_API_URL,
  LATEST_DESKTOP_RELEASE_PAGE_URL,
  parseLatestGithubRelease,
} from "./update-check";
import {
  extractDeepLinkFromArgv,
  resolveDeepLinkOutcome,
  type DeepLinkOutcome,
} from "./deep-link";
import {
  guestNavigationAction,
  isEditorDeeplink,
  isHttpUrl,
  isSameUrlNavigation,
  resolveHostTabDeeplink,
  validateOpenPath,
  windowOpenAction,
} from "./window-open";
import {
  addHost,
  canAutoSwitchHostUrl,
  dismissRetiredSshHost,
  findHostByIdentity,
  findHostByOrigin,
  HostEntry,
  type HostIdConflict,
  HostInfo,
  HostList,
  hostInfos,
  loadHosts,
  mergeSettingsTabIntoRoute,
  migrateHostUrl,
  moveHost,
  normalizeOrigin,
  reconcileHostHealth,
  refreshCachedHostName,
  removeHost,
  replaceHostIdentity,
  resolveActiveHost,
  type RetiredSshHostNotice,
  setActiveHost,
  setHostAccentColor,
  setHostCanonicalUrl,
  setHostLastPath,
  setHostName,
  setHostUrl,
  syncHostsWithYaml,
} from "./hosts";
import { isValidInstanceColor } from "./host-colors";
import {
  isValidHostId,
  normalizeStrictOrigin,
  resolveHostsYamlPath as resolveSharedHostsYamlPath,
  shortHostLabel,
} from "./hosts-yaml";
import { desktopProfile, resolveUserDataIsolation } from "./channel";
import {
  parseExpectRenameOrigin,
  parseHostIdentityPayload,
  runTailscaleRenamePoll,
  shouldStartTailscaleRenameHandoff,
} from "./tailscale-handoff";
import {
  activateView,
  activeHostForWindow,
  activeView,
  addView,
  aggregateBadge,
  deactivateViews,
  emptyViews,
  ERR_ABORTED,
  ERR_TIMED_OUT,
  findViewByWebContentsId,
  getView,
  GRACE_PING_TIMEOUT_MS,
  GRACE_POLL_INTERVAL_MS,
  HOST_LOAD_TIMEOUT_MS,
  hostNameplate,
  isTransientLoadError,
  LoadFlagEvent,
  loadGracePlan,
  LOCAL_BOOTING_GRACE_MS,
  nextLoadFailed,
  parseNameplateReport,
  recoverPollDelayMs,
  removeHostViews,
  removeView,
  removeWindowViews,
  setViewBadge,
  setViewNameplate,
  setViewThemeColor,
  switchPaint,
  ViewEntry,
  ViewsState,
  watchesHostLoad,
} from "./views";
import { DEFAULT_ZOOM_LEVEL, loadPrefs, parseZoomStep, prefChangeChannels, seedViewerPrefs, setPref, setZoomLevelPref, zoomChangeFor } from "./prefs";
import {
  addWebView,
  adoptParkedWebView,
  emptyWebViews,
  findWebViewByContents,
  findWebViewBySender,
  guestBoundsInDip,
  hostAttachPlan,
  hostDetachPlan,
  isGuestContents,
  moveWebViewToWindow,
  parkWebView,
  parkWindowWebViewsInto,
  removeHostWebViews,
  removeHostWebViewsEverywhere,
  removeWebView,
  removeWindowWebViews,
  setWebViewBounds,
  setWebViewChords,
  setWebViewVisible,
  setWebViewZoomFactor,
  WebViewEntry,
  WebViewsState,
} from "./web-views";
import { findChord, parseChordSpecs, ChordSpec } from "./chords";
import {
  findPopoutWindow,
  parsePopoutPayload,
  PopoutRecord,
  stripPopParam,
} from "./popout";
import {
  guestPartitionName,
  settleHostProxy,
  WebProxyMode,
} from "./web-proxy";
import { createLocalProxy, LocalProxy, tunnelWsUrl } from "./tunnel-proxy";
import {
  loadWindows,
  saveWindows,
  WindowBounds,
  WindowRecord,
} from "./windows";
import { connectingAction, connectingPageUrl } from "./connecting";
import {
  captureWindowRecord,
  hostRemovedFallback,
  newWindowTarget,
  restoreTargets,
  windowListItems,
  windowSetForSave,
  windowTitle,
} from "./window-registry";

const WELCOME_PATH = join(__dirname, "welcome", "welcome.html");
const WELCOME_URL = pathToFileURL(WELCOME_PATH).toString();
const RECOVER_HOST_HEALTH_TIMEOUT_MS = 2000;
const HEALTH_TIMEOUT_MS = 5000;
const CREATE_HOST_PAGE_TIMEOUT_MS = 15_000;
/** Read-only rk queries (`rk url`, `rk --version`) — quick, config-derived. */
const GRID_QUERY_TIMEOUT_MS = 5000;
/** Avoid re-running `rk url` for every recovery classification and status gate. */
const LOCAL_DAEMON_ORIGIN_CACHE_TTL_MS = 15_000;
/** `rk desktop status` — read-only, but round-trips the GitHub releases API. */
const GRID_STATUS_TIMEOUT_MS = 10_000;
/** Daemon start/stop commands — bounded tmux work. */
const GRID_DAEMON_TIMEOUT_MS = 30_000;
/** A full restart includes stop grace, port release, and start. */
const GRID_DAEMON_RESTART_TIMEOUT_MS = 60_000;
/** Cadence + cap for the post-start "waiting for the port to answer" poll. */
const DAEMON_START_POLL_MS = 1000;
const DAEMON_START_WAIT_MS = 30_000;
const ALLOWED_PERMISSIONS = new Set([
  "clipboard-read",
  "clipboard-sanitized-write",
  "notifications",
]);

/** Dev-only direct URL (never persisted). Validated once: a value
 *  `normalizeOrigin` rejects (no scheme, non-http) is ignored — it could
 *  neither load nor pass the origin allowlist. The raw value (which may
 *  carry a path) is kept for loading; only its origin joins the allowlist. */
const rawDevUrl = process.env.GRID_DESKTOP_URL;
const devUrl =
  rawDevUrl && normalizeOrigin(rawDevUrl).ok ? rawDevUrl : undefined;

/**
 * The window registry — insertion order IS window creation order (the
 * restore-order + menu-list order). Keyed on `BrowserWindow.id`.
 */
const windows = new Map<number, BrowserWindow>();

/**
 * Popout windows (the SPA's Pop out verb over `shell:popout`) — keyed on
 * `BrowserWindow.id`, dropped on `closed`. A popout is a same-host shell
 * window showing one `?pop=` route; it is never persisted to windows.json,
 * never switches host, and closes when its host is removed. The record's
 * (openerWindowId, hostId, route) triple is the dedupe key (a repeat Pop
 * out from the same opener focuses the live popout), and `openerWindowId`
 * scopes the web-guest move between the opener and the popout (./web-views).
 */
const popouts = new Map<number, PopoutRecord>();

/** Set by `before-quit` — a `close` during quit ACCUMULATES the window's
 *  record into `quitCaptures` (the whole set restores next launch); a user
 *  closing one of N windows drops only that window's record. */
let quitting = false;

/** Records captured during the current quit — each closing window adds its
 *  own (its registry entry is gone by the NEXT window's close), so the last
 *  quit-time save holds the whole set. Keyed by windowId. */
let quitCaptures = new Map<number, WindowRecord>();

/** Window creation order (ids) — the save order's base (the last-focused
 *  window's record goes last). Never spliced: the quit path needs the
 *  positions of windows already closed earlier in the same quit. */
const windowCreationOrder: number[] = [];

/** Window focus recency order (ids, most recently focused last) — used to
 *  pick the target main window when a pinned popout clicks a cross-host link. */
const windowFocusOrder: number[] = [];

function touchWindowFocusOrder(windowId: number): void {
  const idx = windowFocusOrder.indexOf(windowId);
  if (idx >= 0) windowFocusOrder.splice(idx, 1);
  windowFocusOrder.push(windowId);
}

function mostRecentMainWindow(): BrowserWindow | null {
  for (let i = windowFocusOrder.length - 1; i >= 0; i--) {
    const id = windowFocusOrder[i];
    if (popouts.has(id)) continue;
    const w = windows.get(id);
    if (w && !w.isDestroyed()) return w;
  }
  for (let i = windowCreationOrder.length - 1; i >= 0; i--) {
    const id = windowCreationOrder[i];
    if (popouts.has(id)) continue;
    const w = windows.get(id);
    if (w && !w.isDestroyed()) return w;
  }
  return null;
}

/** Per-(window, host) view registry — pure logic in ./views, handles are
 *  WebContentsViews. */
let views: ViewsState<WebContentsView> = emptyViews();
let appZoomLevel = DEFAULT_ZOOM_LEVEL;

/** Composite key for the per-(window, host) in-memory flag maps. */
function viewKey(windowId: number, hostId: string): string {
  return `${windowId}:${hostId}`;
}

/** Per-(window, host) "last main-frame load failed" flags (view-scoped): the
 *  connect heals reload ONLY a failed view — a warm view keeps its live
 *  renderer state. Entries die with their view. */
const viewLoadFailed = new Map<string, boolean>();
/** Per-(window, host) flag: true once this view has committed a real host page
 *  (distinguishes warm reload handoffs from cold launches). Dies with the view. */
const viewHasLoaded = new Map<string, boolean>();

interface RecoverHealthPoll {
  timer: ReturnType<typeof setTimeout> | null;
  attempt: number;
  cancelled: boolean;
}

/** Per-view read-only health polls; entries exist only while a recovery page is visible. */
const recoverHealthPolls = new Map<string, RecoverHealthPoll>();

interface LoadGraceRetry {
  cancelled: boolean;
  cancel: () => void;
}

/** Per-view active transient-failure grace retries; while present, Chromium's
 *  error-page `did-stop-loading` must not hide the connecting overlay. */
const loadGraceRetries = new Map<string, LoadGraceRetry>();

/** Per-host-webContents cleanup callback invoked when `will-navigate` prevents
 *  a navigation, ensuring any loadWatchdog armed at `did-start-navigation` is
 *  disarmed instead of firing ERR_TIMED_OUT 8 s later. */
const viewCancelPendingLoad = new Map<number, () => void>();

/** Per-(window, host) start time of the view's pending main-frame http(s)
 *  load; absent once it commits, fails, or stops. Feeds the connecting overlay. */
const loadPendingSince = new Map<string, number>();

interface ConnectingOverlay {
  view: WebContentsView;
  /** The host whose page the overlay currently holds (null before the first load). */
  hostId: string | null;
  attached: boolean;
}

/** Per-window "Connecting to <host>…" overlay, created on first SHOW (a
 *  load that commits inside the delay never spawns its renderer). */
const connectingOverlays = new Map<number, ConnectingOverlay>();
/** Per-window pending show timers (the delay before the overlay appears). */
const connectingTimers = new Map<number, NodeJS.Timeout>();

/**
 * Reload a view stranded on a failed main-frame load, clearing its flag — the
 * shared tail of both connect heals (local daemon connect, SSH tunnel heal).
 * A view whose last load SUCCEEDED is never touched: keeping live renderer
 * state (WS relays, /ws/state, xterm scrollback) across a switch is the whole
 * point of the per-host view model, so the flag is the only thing that may
 * license a navigation here. The target is the host record's captured
 * `lastPath`, not the view's current route — a failed view sits on Chromium's
 * error page, where the captured path is the right destination.
 */
function reloadFailedView(
  windowId: number,
  host: { id: string; url: string; lastPath?: string },
): void {
  const key = viewKey(windowId, host.id);
  if (viewLoadFailed.get(key) !== true) return;
  const entry = getView(views, windowId, host.id);
  if (!entry || entry.handle.webContents.isDestroyed()) return;
  viewLoadFailed.set(key, false);
  const targetUrl = bundledUiEnabled
    ? bundledUiRouteUrl(host.lastPath ?? "/")
    : host.url + (host.lastPath ?? "");
  void entry.handle.webContents.loadURL(targetUrl);
}

/** Per-(window, host) "this SPA speaks accent:set" flags (view-scoped — the
 *  viewLoadFailed pattern): once a view has reported its raw accent, the
 *  did-change-theme-color seam stops persisting its 35% titlebar blend as
 *  accentColor — the blend would overwrite the full-strength value on every
 *  report. Hosts that never report keep the blend persistence (the older-SPA
 *  fallback). In-memory only: after a restart an early theme-color report may
 *  transiently re-persist the blend, and the SPA's initial-resolve accent
 *  report overwrites it — self-healing, no store schema. Entries die with
 *  their view. */
const rawAccentReported = new Map<string, boolean>();

/** Sentinel registry hostId for the GRID_DESKTOP_URL dev view — never a store
 *  entry, so nothing about it (activeId, lastPath, window records) is ever
 *  persisted. */
const DEV_HOST_ID = "__dev__";

const DESKTOP_PROFILE = desktopProfile();
const PRODUCT_NAME = DESKTOP_PROFILE.productName;

const resolveHostsYamlPath = (): string =>
  resolveSharedHostsYamlPath(process.env, homedir(), existsSync, {
    homeName: DESKTOP_PROFILE.configHomeName,
  });

const userDataDir = (): string => app.getPath("userData");

// Isolate userData (and therefore Chromium's SingletonLock) for non-stable
// channels BEFORE requesting the single-instance lock, unless an explicit
// --user-data-dir / GRID_DESKTOP_USER_DATA override is already active (e.g. e2e).
// setName runs before setPath so Electron never overwrites userData to productName.
const userDataIsolation = resolveUserDataIsolation(
  DESKTOP_PROFILE,
  app.getPath("appData"),
  process.argv,
  process.env,
  app.commandLine.hasSwitch("user-data-dir"),
);
if (userDataIsolation.isolate) {
  app.setName(userDataIsolation.appName);
  app.setPath("userData", userDataIsolation.userDataPath);
}

const candidateBundledUiDir = resolveBundledUiDir(__dirname, process.env);
const hasStagedBundle = hasBundledUiIndex(candidateBundledUiDir);
const bundledUiActivation = resolveEffectiveBundledUi(
  process.argv,
  process.env,
  loadPrefs(userDataDir()).ui.bundledUi,
  hasStagedBundle,
);
const bundledUiEnabled = bundledUiActivation.enabled;
const bundledUiDir = bundledUiEnabled ? candidateBundledUiDir : "";

if (bundledUiEnabled) {
  protocol.registerSchemesAsPrivileged([
    {
      scheme: BUNDLED_UI_SCHEME,
      privileges: {
        standard: true,
        secure: true,
        supportFetchAPI: true,
        corsEnabled: true,
        stream: true,
      },
    },
  ]);
}

let pendingDeepLinkUrl: string | null = null;

function emitDeepLinkError(
  win: BrowserWindow | null,
  outcome: Extract<DeepLinkOutcome, { ok: false }>,
): void {
  if (!win || win.isDestroyed()) return;
  if (win.isMinimized()) win.restore();
  win.focus();
  const payload = {
    reason: outcome.reason,
    message: outcome.message,
    origin: outcome.origin ?? null,
    rawUrl: outcome.rawUrl,
  };
  const current = activeView(views, win.id);
  const targetWc =
    current && !current.handle.webContents.isDestroyed()
      ? current.handle.webContents
      : win.webContents;
  if (!targetWc || targetWc.isDestroyed()) return;
  if (targetWc.isLoadingMainFrame()) {
    targetWc.once("did-finish-load", () => {
      if (!targetWc.isDestroyed()) targetWc.send("deeplink:error", payload);
    });
  } else {
    targetWc.send("deeplink:error", payload);
  }
}

function handleDeepLinkUrl(rawUrl: string): boolean {
  reconcileHostsYaml();
  const outcome = resolveDeepLinkOutcome(rawUrl, loadHosts(userDataDir()));
  const targetWin = focusedWindow() ?? mostRecentMainWindow() ?? [...windows.values()][0] ?? null;
  if (!targetWin) {
    pendingDeepLinkUrl = rawUrl;
    return true;
  }
  if (!outcome.ok) {
    if (outcome.reason === "invalid_url" || outcome.reason === "unregistered_origin") {
      emitDeepLinkError(targetWin, outcome);
      return true;
    }
    return false;
  }
  return openHostPath(targetWin, outcome.hostId, outcome.route).ok;
}

app.on("open-url", (event, url) => {
  event.preventDefault();
  if (app.isReady() && windows.size > 0) {
    handleDeepLinkUrl(url);
  } else {
    pendingDeepLinkUrl = url;
  }
});

// ─── Single-instance lock ────────────────────────────────────────────────────
//
// One process owns userData — two OS instances would collide on Chromium's
// LevelDB lock (the `open -n` hazard). A launch that fails to acquire the
// lock quits; the survivor's `second-instance` handler opens a NEW window
// (the same duplicate-of-current semantics as the menu item).
if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on("second-instance", (_event, commandLine) => {
    const deepLink = extractDeepLinkFromArgv(commandLine);
    if (deepLink && handleDeepLinkUrl(deepLink)) return;
    const focused = focusedWindow() ?? [...windows.values()][0] ?? null;
    openDuplicateWindow(focused);
  });
}

// Linux's dock badge (the Unity LauncherEntry D-Bus API behind
// app.setBadgeCount) keys on the app's DESKTOP NAME, which must match the
// .desktop filename the installer writes — without this the badge never
// associates with the launcher entry.
if (process.platform === "linux") {
  app.setDesktopName(DESKTOP_PROFILE.linuxDesktopEntryName);
}

const HOSTS_CHECK_CONCURRENCY = 8;

type PingResult =
  | {
      ok: true;
      origin: string;
      hostId?: string;
      hostname: string;
      instanceName?: string;
      canonicalUrl?: string;
      instanceColor?: string;
      version?: string;
      os?: string;
      latencyMs: number;
    }
  | {
      ok: false;
      error: string;
      certError?: boolean;
      versionIncompatible?: boolean;
      errorCode?: string;
    };

type IpcResult = { ok: true } | { ok: false; error: string };

type DaemonActionResult =
  | { ok: true }
  | { ok: true; outcome: "declined" }
  | { ok: false; error: string };

/** `servers:list` envelope — the channel name AND the `servers` key are the SPA contract. */
type ServersListResult =
  | { ok: true; servers: HostInfo[] }
  | { ok: false; error: string };

type HostsListResult =
  | {
      ok: true;
      hosts: HostInfo[];
      retiredSshHosts?: RetiredSshHostNotice[];
      legacyReviews?: string[];
      yamlError?: string;
    }
  | { ok: false; error: string };

type HostsAddResult =
  | { ok: true; host: HostInfo; warning?: string }
  | { ok: false; error: string; conflict?: HostIdConflict };

interface HostCheckEntry {
  id: string;
  name: string;
  url: string;
  reachable: boolean;
  hostId?: string;
  verified?: boolean;
  latencyMs?: number;
  version?: string;
  canonicalUrl?: string;
  instanceColor?: string;
  drift?: boolean;
  autoSwitched?: boolean;
  previousUrl?: string;
  idConflict?: HostIdConflict;
  error?: string;
}

type HostsCheckResult =
  | { ok: true; results: HostCheckEntry[] }
  | { ok: false; error: string };

type HostsSetUrlResult =
  | { ok: true; url: string }
  | { ok: false; error: string; conflict?: HostIdConflict };

/** `web:mode` envelope — the per-host web-tile load mode for the SPA. */
type WebModeResult =
  | { ok: true; mode: WebProxyMode }
  | { ok: false; error: string };

/** `shell:popout` envelope — the new popout window's id is the guest-move
 *  target the popout's own `web:create` adoption keys on. */
type PopoutResult =
  | { ok: true; windowId: number }
  | { ok: false; error: string };

type DaemonStatusResult =
  | { ok: true; status: DaemonStatus }
  | { ok: false; error: string };

type RecoverStateResult =
  | {
      ok: true;
      state: {
        host: { name: string; origin: string; shortOrigin: string; stored: boolean };
        variant: ReturnType<typeof recoverFacts>["variant"];
        kind: RecoverKind;
        copy: ReturnType<typeof recoverCopy>;
        cycleHint: string;
        canAutostart: boolean;
      };
    }
  | { ok: false; error: string };

type RecoverHealthResult =
  | { ok: true; health: Record<string, boolean> }
  | { ok: false; error: string };

// ─── URL helpers ────────────────────────────────────────────────────────────

function originOf(url: string): string | null {
  try {
    return new URL(url).origin;
  } catch {
    return null;
  }
}

/** Origins the window may show in-place: registered hosts + the dev override. */
function registeredOrigins(): Set<string> {
  const origins = new Set(loadHosts(userDataDir()).hosts.map((h) => h.url));
  if (devUrl) {
    const normalized = normalizeOrigin(devUrl);
    if (normalized.ok) origins.add(normalized.origin);
  }
  return origins;
}

function isAllowedNavigation(url: string): boolean {
  if (url.startsWith(WELCOME_URL)) return true;
  if (bundledUiEnabled) return isBundledUiOrigin(url);
  const origin = originOf(url);
  return origin !== null && registeredOrigins().has(origin);
}

// ─── Dock/taskbar waiting badge ─────────────────────────────────────────────
//
// The SPA reports its waiting-agent count over `badge:set` (sender-gated like
// `servers:*`). Counts are cached PER (window, host) view (./views — resolved
// by webContents id, since a sender origin can be shared by several host
// entries): background views' reports update their cache silently. The PAINTED
// surface is the AGGREGATE (./views aggregateBadge): the sum over the DISTINCT
// hosts attached in ANY open window — a host shown by two windows counts once.
// macOS/Linux take `app.setBadgeCount` (0 clears); Windows has no dock badge,
// so the aggregate renders as a taskbar overlay icon on EVERY open window
// (per-window surface, app-scoped count — every entry signals), whose PNG
// bytes come from the electron-free ./badge module (node:test covered). The
// aggregate recomputes on any cached-count change, window open/close, and
// host switches.

function repaintBadge(): void {
  const count = aggregateBadge(views);
  if (process.platform === "win32") {
    for (const win of windows.values()) {
      if (win.isDestroyed()) continue;
      if (count > 0) {
        win.setOverlayIcon(nativeImage.createFromBuffer(badgePng(count)), overlayDescription(count));
      } else {
        win.setOverlayIcon(null, "");
      }
    }
    return;
  }
  app.setBadgeCount(count);
}

// ─── Routing ────────────────────────────────────────────────────────────────

/** The app's focused window, restricted to OUR registry. */
function focusedWindow(): BrowserWindow | null {
  const win = BrowserWindow.getFocusedWindow();
  if (!win || win.isDestroyed()) return null;
  return windows.get(win.id) ?? null;
}

/**
 * The cosmetic `activeId` write — the LAST FOCUSED WINDOW's host (back-compat
 * + first-window fallback), never per-window state. Written on window focus
 * and on switches in the focused window; sentinel views skip it (the store's
 * membership guard would no-op anyway).
 */
function trackActiveId(hostId: string | null): void {
  if (hostId === null || hostId === DEV_HOST_ID || hostId === OFFLINE_HOST_ID) return;
  setActiveHost(userDataDir(), hostId);
}

/** A window's title from its CURRENT registry state (host — route-leaf). */
function titleForWindow(win: BrowserWindow): string {
  const hostId = activeHostForWindow(views, win.id);
  if (hostId === null || hostId === OFFLINE_HOST_ID) return PRODUCT_NAME;
  // A popout window titles from the page's DOCUMENT title (the SPA's popout
  // posture sets `<tab> #<n> — <session> · <server>[ · <host>]`), falling back to the ordinary
  // host — leaf form before the first page-title report. Checked BEFORE the
  // dev-sentinel special case: a popout of the dev host is still a popout.
  if (popouts.has(win.id)) {
    const entry = getView(views, win.id, hostId);
    const docTitle =
      entry && !entry.handle.webContents.isDestroyed() ? entry.handle.webContents.getTitle() : "";
    if (docTitle !== "") return docTitle;
  }
  if (hostId === DEV_HOST_ID) return devUrl ? (originOf(devUrl) ?? PRODUCT_NAME) : PRODUCT_NAME;
  const host = loadHosts(userDataDir()).hosts.find((h) => h.id === hostId);
  if (!host) return PRODUCT_NAME;
  return windowTitle(PRODUCT_NAME, host.name, routeForView(win, hostId));
}

function setWindowTitle(win: BrowserWindow): void {
  if (win.isDestroyed()) return;
  win.setTitle(titleForWindow(win));
  rebuildMenu(); // the mac Window-menu list renders titles
}

/**
 * A view's current SPA route remainder (`pathname + search`), guarded like
 * the capture seam: a destroyed/unparseable/foreign-origin URL contributes
 * "" (the bare-origin title / no route). Title-only — capture is
 * `captureLastPathForView` at close/destroy.
 */
function routeForView(win: BrowserWindow, hostId: string): string {
  if (hostId === OFFLINE_HOST_ID) return OFFLINE_SHELL_ROUTE;
  const entry = getView(views, win.id, hostId);
  if (!entry) return "";
  const current = entry.handle.webContents.getURL();
  if (!current) return "";
  try {
    const url = new URL(current);
    const expectedOrigin = bundledUiEnabled
      ? BUNDLED_UI_ORIGIN
      : hostId === DEV_HOST_ID
        ? devUrl ? originOf(devUrl) : null
        : loadHosts(userDataDir()).hosts.find((host) => host.id === hostId)?.url ?? null;
    if (expectedOrigin === null || url.origin !== expectedOrigin) return "";
    return url.pathname + url.search;
  } catch {
    return "";
  }
}

let reconcilingHostsYaml = false;
let lastSyncedHostsList: HostList | null = null;
let hostsYamlWatcher: FSWatcher | null = null;
let hostsYamlWatchDir: string | null = null;
let hostsYamlWatchDebounce: ReturnType<typeof setTimeout> | null = null;

const HOSTS_YAML_WATCH_DEBOUNCE_MS = 100;

function stopHostsYamlWatcher(): void {
  if (hostsYamlWatchDebounce !== null) {
    clearTimeout(hostsYamlWatchDebounce);
    hostsYamlWatchDebounce = null;
  }
  if (hostsYamlWatcher !== null) {
    try {
      hostsYamlWatcher.close();
    } catch {
      // ignore close errors during teardown
    }
    hostsYamlWatcher = null;
    hostsYamlWatchDir = null;
  }
}

/**
 * Watch `dirname(hosts.yaml)` so edits from `grid hosts` CLI or local `gridd`
 * (`POST /api/hosts/add`) are detected while Grid.app is open, including across
 * atomic temp-file + rename replacements. Fails soft on platforms/dirs where
 * watching is unavailable (focus + demand reconciliation remain active).
 */
function ensureHostsYamlWatcher(): void {
  const yamlPath = resolveHostsYamlPath();
  const dir = dirname(yamlPath);
  const fileName = basename(yamlPath);
  if (hostsYamlWatcher !== null && hostsYamlWatchDir === dir) return;
  stopHostsYamlWatcher();
  if (!existsSync(dir)) return;
  try {
    const watcher = fsWatch(dir, (_eventType, changedName) => {
      if (changedName !== null && changedName !== "" && String(changedName) !== fileName) {
        return;
      }
      if (hostsYamlWatchDebounce !== null) clearTimeout(hostsYamlWatchDebounce);
      hostsYamlWatchDebounce = setTimeout(() => {
        hostsYamlWatchDebounce = null;
        reconcileHostsYaml();
      }, HOSTS_YAML_WATCH_DEBOUNCE_MS);
    });
    watcher.on("error", () => {
      stopHostsYamlWatcher();
    });
    hostsYamlWatcher = watcher;
    hostsYamlWatchDir = dir;
  } catch {
    // Fail soft — focus and demand reconciliation still run.
  }
}

/**
 * Reconcile desktop host state with `~/.config/grid/hosts.yaml` (startup,
 * debounced `fs.watch`, window focus, and demand). Fails soft on corrupt or
 * unsupported `hosts.yaml` without disturbing live views or menus.
 */
function reconcileHostsYaml(): void {
  if (reconcilingHostsYaml) return;
  reconcilingHostsYaml = true;
  try {
    const yamlPath = resolveHostsYamlPath();
    const res = syncHostsWithYaml(userDataDir(), yamlPath, lastSyncedHostsList);
    invalidateHostsCache();
    ensureHostsYamlWatcher();
    if (res.yamlError !== undefined) {
      console.warn(`hosts.yaml reconciliation skipped: ${res.yamlError}`);
      return;
    }
    lastSyncedHostsList = res.list;
    for (const id of res.removedIds) {
      cancelTailscaleRenameWatcher(id);
      closeHostProxyListener(id);
      destroyHostViews(id);
    }
    if (res.changed || res.removedIds.length > 0) {
      rebuildMenu();
      notifyServersChanged();
    }
  } finally {
    reconcilingHostsYaml = false;
  }
}

function attachOfflineBundledView(win: BrowserWindow): void {
  if (win.isDestroyed()) return;
  attachHostView(win, { id: OFFLINE_HOST_ID, url: BUNDLED_UI_ORIGIN }, OFFLINE_SHELL_ROUTE);
}

function showWelcome(win: BrowserWindow, query?: Record<string, string>): void {
  reconcileHostsYaml();
  if (bundledUiEnabled) {
    attachOfflineBundledView(win);
    return;
  }
  const current = activeView(views, win.id);
  if (current) {
    // The welcome page must never be covered by a guest of the outgoing host.
    for (const handle of hostDetachPlan(webViews, win.id, current.hostId)) {
      handle.setVisible(false);
    }
    win.contentView.removeChildView(current.handle);
  }
  views = deactivateViews(views, win.id);
  syncConnectingOverlay(win); // no active host — hides it
  repaintBadge(); // this window's host leaves the displayed set (caches kept)
  applyOverlayColor(welcomeStripColor(nativeTheme.shouldUseDarkColors), win); // welcome's static strip color
  void win.loadFile(WELCOME_PATH, query ? { query } : undefined);
  setWindowTitle(win); // welcome — the plain product name
}

/**
 * Show the fallback host in a window (the cosmetic `activeId`, else first),
 * else welcome. A remembered `lastPath` is restored as-is (and only when the
 * view is created fresh) — staleness (removed window/board, dead host) is
 * the SPA's failure mode, never validated shell-side.
 */
function showActive(win: BrowserWindow): void {
  const active = resolveActiveHost(loadHosts(userDataDir()));
  if (active) {
    attachHostView(win, active);
  } else {
    showWelcome(win);
  }
}

/**
 * Persist a view's current SPA route (`pathname + search`) for ITS host
 * entry. Views preserve live state, so capture runs only at window close
 * (every live view of THAT window) and at view destroy — never on switch;
 * restore happens only when a view is created fresh. Keyed directly by the
 * view's host id (a view belongs to exactly one entry — an origin lookup
 * would misattribute a shared-origin background view's route to the ACTIVE
 * entry), guarded so a URL whose origin does not match that entry's origin
 * (mid-navigation, foreign origin) persists nothing. The dev view's sentinel
 * id matches no entry and is never persisted.
 */
function captureLastPathForView(hostId: string, contents: WebContents): void {
  if (contents.isDestroyed()) return;
  const current = contents.getURL();
  if (!current) return;
  let url: URL;
  try {
    url = new URL(current);
  } catch {
    return;
  }
  const host = loadHosts(userDataDir()).hosts.find((h) => h.id === hostId);
  if (!host) return;
  if (bundledUiEnabled) {
    if (!isBundledUiOrigin(current)) return;
  } else if (host.url !== url.origin) {
    return;
  }
  setHostLastPath(userDataDir(), hostId, url.pathname + url.search);
}

// ─── Host views (one persistent WebContentsView per (window, host) pair) ────
//
// Each window's own webContents serves ONLY the welcome page (and the
// no-drag blank underlay while a view covers it — BLANK_UNDERLAY_URL, see
// blankWelcomeUnderlay); host content lives in per-(window, host)
// WebContentsViews attached over the FULL window content bounds — the SPA
// draws the 32px titlebar strip itself, so full-bounds views reproduce
// today's rendering exactly. Views are created lazily on first visit in
// THAT window and stay alive until their host is removed or the window is
// torn down; a switch is a detach/attach flip, never a reload. The same
// host in N windows is N independent views (own renderers, own sockets);
// views never migrate between windows.

/** Shared hardened webPreferences — every window and every host view. */
function hostWebPreferences(hostSessionOverride?: Electron.Session): Electron.WebPreferences {
  return {
    ...(hostSessionOverride ? { session: hostSessionOverride } : {}),
    preload: join(__dirname, "preload.js"),
    contextIsolation: true,
    nodeIntegration: false,
    sandbox: true,
    // Sandboxed preloads read process.argv — this carries version + channel identity.
    additionalArguments: [
      `--grid-shell-version=${app.getVersion()}`,
      `--grid-shell-product=${DESKTOP_PROFILE.productName}`,
      `--grid-shell-cli=${DESKTOP_PROFILE.cliDisplayName}`,
      `--grid-shell-port=${DESKTOP_PROFILE.defaultPort}`,
    ],
  };
}

// ─── Per-host isolated sessions & local gridd private tailnet transport ─────

const extraTailnetSuffix = resolveExtraTailnetSuffix(process.env);
const transportDescriptorPath = resolveTransportDescriptorPath(process.env, homedir());

/**
 * Optional strict X.509 test-rig CA verifier (ONLY enabled when isolated E2E
 * rigs pass `GRID_DESKTOP_TEST_CA_PATH`). Performs full leaf signature and
 * hostname/IP verification and STILL fails closed on untrusted or mismatched
 * certificates — never bypasses TLS validation.
 */
const testRigCaCert: X509Certificate | null = (() => {
  const caPath = process.env.GRID_DESKTOP_TEST_CA_PATH?.trim();
  if (!caPath || !existsSync(caPath)) return null;
  try {
    return new X509Certificate(readFileSync(caPath));
  } catch {
    return null;
  }
})();

function installStrictTestCaVerifier(ses: Electron.Session): void {
  if (!testRigCaCert) return;
  const ca = testRigCaCert;
  ses.setCertificateVerifyProc((request, callback) => {
    try {
      const leaf = new X509Certificate(request.certificate.data);
      const sigOk = leaf.verify(ca.publicKey);
      const hostOk = Boolean(leaf.checkHost(request.hostname) || leaf.checkIP(request.hostname));
      if (sigOk && hostOk) {
        callback(0);
        return;
      }
    } catch {
      // fall through to Chromium's default strict verifier (fails closed with real ERR_CERT_*)
    }
    callback(-3);
  });
}

let activeTransportDescriptor: TransportDescriptor | null = null;
let activeDaemonTransportStatus: TransportDaemonStatusResponse | null = null;
let transportGeneration = 0;
let transportRestarting = false;
let lastTransportStatusJson = "";
let transportWatcher: FSWatcher | null = null;
let transportWatchDebounce: ReturnType<typeof setTimeout> | null = null;
let transportDirPollTimer: ReturnType<typeof setInterval> | null = null;
let transportSyncInFlight: Promise<LocalTransportStatus> | null = null;

const hostTransportStates = new Map<string, HostTransportState>();
const hostSessions = new Map<string, Electron.Session>();
const hostSessionProxyApplied = new Map<string, string>();
const hostSessionAuthWarmed = new Map<string, string>();

let directProbeSessionHandle: Electron.Session | null = null;
let tailnetProbeSessionHandle: Electron.Session | null = null;
let tailnetProbeProxyIdentity = "";

async function handleBundledUiProtocolRequest(request: Request): Promise<Response> {
  const resolved = resolveBundledAssetRequest(bundledUiDir, request.url, request.method);
  if (resolved.kind === "error") {
    return new Response(
      JSON.stringify({ code: resolved.code, error: resolved.error }),
      {
        status: resolved.status,
        headers: { "Content-Type": "application/json; charset=utf-8" },
      },
    );
  }
  const headers: Record<string, string> = {
    "Content-Type": resolved.mimeType,
    "Cache-Control": resolved.cacheControl,
  };
  if (resolved.isHtml) {
    headers["Content-Security-Policy"] = bundledUiCspHeader();
  }
  if (request.method.toUpperCase() === "HEAD") {
    return new Response(null, { status: 200, headers });
  }
  try {
    const body = await readFile(resolved.filePath);
    return new Response(body, { status: 200, headers });
  } catch {
    return new Response(
      JSON.stringify({ code: "not_found", error: "Failed to read bundled UI asset" }),
      {
        status: 404,
        headers: { "Content-Type": "application/json; charset=utf-8" },
      },
    );
  }
}

function wireBundledUiOnSession(ses: Electron.Session): void {
  installStrictTestCaVerifier(ses);
  ses.setPermissionRequestHandler((_wc, permission, callback) => {
    callback(ALLOWED_PERMISSIONS.has(permission));
  });
  if (!bundledUiEnabled) return;

  ses.protocol.handle(BUNDLED_UI_SCHEME, handleBundledUiProtocolRequest);

  ses.webRequest.onHeadersReceived((details, callback) => {
    if (
      details.resourceType === "mainFrame" &&
      typeof details.webContentsId === "number" &&
      isBundledUiOrigin(details.url)
    ) {
      const entry = findViewByWebContentsId(views, details.webContentsId);
      const allowHostFrames = entry !== null && entry.hostId !== OFFLINE_HOST_ID;
      const headers: Record<string, string[]> = {};
      for (const [k, v] of Object.entries(details.responseHeaders ?? {})) {
        if (k.toLowerCase() !== "content-security-policy") {
          headers[k] = v;
        }
      }
      headers["Content-Security-Policy"] = [bundledUiCspHeader({ allowHostFrames })];
      callback({ responseHeaders: headers });
      return;
    }
    callback({ responseHeaders: details.responseHeaders });
  });

  ses.webRequest.onBeforeRequest((details, callback) => {
    // Fail closed: never allow tailnet requests to fall back to OS DNS /
    // system Tailscale when local gridd's private transport is unavailable.
    if (shouldBlockTailnetWithoutTransport(details.url, activeTransportDescriptor, extraTailnetSuffix)) {
      callback({ cancel: true });
      return;
    }
    if (typeof details.webContentsId !== "number") {
      callback({});
      return;
    }
    const entry = findViewByWebContentsId(views, details.webContentsId);
    if (!entry) {
      callback({});
      return;
    }
    const host = entry.hostId === OFFLINE_HOST_ID ? null : cachedHostForView(entry.hostId);
    const boundOrigin = effectiveOutboundOriginForViewHost(host);
    const allowed = isAllowedBundledOutboundUrl(
      details.url,
      boundOrigin,
      host?.canonicalUrl ?? null,
    );
    callback({ cancel: !allowed });
  });

  ses.webRequest.onBeforeSendHeaders((details, callback) => {
    if (typeof details.webContentsId === "number") {
      const entry = findViewByWebContentsId(views, details.webContentsId);
      if (entry && entry.hostId !== OFFLINE_HOST_ID) {
        const host = cachedHostForView(entry.hostId);
        const boundOrigin = effectiveOutboundOriginForViewHost(host);
        const stripWs =
          host !== null &&
          shouldStripBundledWsHeaders(details.url, boundOrigin, host.canonicalUrl ?? null);
        const token = hostAuthTokens.get(entry.hostId);
        const attachAuth =
          token !== undefined &&
          token !== "" &&
          host !== null &&
          isBoundHostAuthTarget(details.url, boundOrigin, host.canonicalUrl ?? null);
        if (stripWs || attachAuth) {
          const updated: Record<string, string> = {};
          for (const [k, v] of Object.entries(details.requestHeaders)) {
            const lower = k.toLowerCase();
            if (stripWs && (lower === "origin" || lower === "sec-fetch-site")) continue;
            if (attachAuth && lower === "authorization") continue;
            updated[k] = v;
          }
          if (attachAuth) {
            updated.Authorization = `Bearer ${token}`;
          }
          callback({ requestHeaders: updated });
          return;
        }
      }
    }
    callback({ requestHeaders: details.requestHeaders });
  });
}

/**
 * Per-host isolated Electron session (`persist:grid-host:<hostId>`).
 * Keeps cookies, TLS session caches, HttpAuthCache, and proxy routing strictly
 * isolated between hosts: tailnet hosts use `fixed_servers` through local
 * gridd while direct independent HTTPS and loopback hosts use `direct`.
 */
function hostSession(hostId: string): Electron.Session {
  const partition = hostSessionPartitionName(hostId);
  const existing = hostSessions.get(partition);
  if (existing) return existing;
  const ses = session.fromPartition(partition);
  wireBundledUiOnSession(ses);
  hostSessions.set(partition, ses);
  return ses;
}

function directProbeSession(): Electron.Session {
  if (!directProbeSessionHandle) {
    directProbeSessionHandle = session.fromPartition("grid-probe-direct");
    installStrictTestCaVerifier(directProbeSessionHandle);
    void directProbeSessionHandle.setProxy({ mode: "direct" });
  }
  return directProbeSessionHandle;
}

function tailnetProbeSession(): Electron.Session {
  if (!tailnetProbeSessionHandle) {
    tailnetProbeSessionHandle = session.fromPartition("grid-probe-tailnet");
    installStrictTestCaVerifier(tailnetProbeSessionHandle);
  }
  return tailnetProbeSessionHandle;
}

function sessionsForHost(hostId: string): Electron.Session[] {
  const set = new Set<Electron.Session>();
  set.add(hostSession(hostId));
  for (const entry of views.entries) {
    if (entry.hostId === hostId && !entry.handle.webContents.isDestroyed()) {
      set.add(entry.handle.webContents.session);
    }
  }
  return [...set];
}

function refreshDescriptorSync(): TransportDescriptor | null {
  try {
    return loadTransportDescriptor(transportDescriptorPath);
  } catch {
    return null;
  }
}

function localLoopbackHttpJson(opts: {
  url: string;
  method: "GET" | "POST";
  headers: Record<string, string>;
  body?: string;
  timeoutMs?: number;
}): Promise<{ ok: boolean; status: number; body: unknown; rawText: string }> {
  return new Promise((resolvePromise) => {
    let parsedUrl: URL;
    try {
      parsedUrl = new URL(opts.url);
    } catch {
      resolvePromise({ ok: false, status: 0, body: null, rawText: "" });
      return;
    }
    const req = httpRequest(
      {
        hostname: parsedUrl.hostname,
        port: parsedUrl.port ? Number(parsedUrl.port) : 80,
        path: parsedUrl.pathname + parsedUrl.search,
        method: opts.method,
        headers: opts.headers,
        timeout: opts.timeoutMs ?? 3000,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (chunk: Buffer) => chunks.push(chunk));
        res.on("end", () => {
          const rawText = Buffer.concat(chunks).toString("utf8");
          let parsed: unknown = null;
          try {
            parsed = JSON.parse(rawText);
          } catch {
            parsed = null;
          }
          const status = res.statusCode ?? 0;
          resolvePromise({ ok: status >= 200 && status < 300, status, body: parsed, rawText });
        });
      },
    );
    req.on("timeout", () => {
      req.destroy();
      resolvePromise({ ok: false, status: 0, body: null, rawText: "timeout" });
    });
    req.on("error", (err) => {
      resolvePromise({ ok: false, status: 0, body: null, rawText: String(err) });
    });
    if (opts.body !== undefined) {
      req.write(opts.body);
    }
    req.end();
  });
}

async function queryDaemonTransportStatus(
  desc: TransportDescriptor | null,
): Promise<TransportDaemonStatusResponse | null> {
  if (!desc) return null;
  const req = buildTransportStatusRequest(desc);
  if (!req) return null;
  const res = await localLoopbackHttpJson({ ...req, timeoutMs: 2500 });
  if (!res.ok) return null;
  return parseTransportDaemonStatus(res.body);
}

interface SessionNetResponse {
  statusCode: number;
  bodyText: string;
}

/**
 * Perform an HTTP GET/POST on a specific Electron `Session` via `net.request`
 * with explicit `login` proxy-auth handling. Using `net.request` ALSO warms
 * Chromium's `HttpAuthCache` for that session so subsequent `fetch()` and cold
 * `wss://` WebSocket upgrades authenticate immediately on the first frame.
 */
function sessionNetRequest(
  ses: Electron.Session,
  url: string,
  opts: {
    method?: string;
    headers?: Record<string, string>;
    body?: string;
    timeoutMs?: number;
    descriptor?: TransportDescriptor | null;
  } = {},
): Promise<SessionNetResponse> {
  const timeoutMs = opts.timeoutMs ?? HEALTH_TIMEOUT_MS;
  const desc = opts.descriptor !== undefined ? opts.descriptor : activeTransportDescriptor;
  return new Promise((resolvePromise, rejectPromise) => {
    let settled = false;
    const req = net.request({
      method: opts.method ?? "GET",
      url,
      session: ses,
    });
    if (opts.headers) {
      for (const [k, v] of Object.entries(opts.headers)) {
        req.setHeader(k, v);
      }
    }
    const timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      try {
        req.abort();
      } catch {
        // ignore abort error
      }
      rejectPromise(new Error(`Timeout after ${timeoutMs}ms requesting ${url}`));
    }, timeoutMs);

    req.on("login", (authInfo, callback) => {
      const creds = isAuthorizedTransportLogin(authInfo, desc, {
        isGuest: false,
        isMainProcess: true,
        hostId: null,
        offlineHostId: OFFLINE_HOST_ID,
      });
      if (creds) {
        callback(creds.username, creds.password);
      } else {
        callback();
      }
    });

    req.on("response", (res) => {
      const chunks: Buffer[] = [];
      res.on("data", (chunk: Buffer) => chunks.push(chunk));
      res.on("end", () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        resolvePromise({
          statusCode: res.statusCode,
          bodyText: Buffer.concat(chunks).toString("utf8"),
        });
      });
      res.on("error", (err) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        rejectPromise(err);
      });
    });

    req.on("error", (err) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      rejectPromise(err);
    });

    if (opts.body !== undefined) {
      req.write(opts.body, "utf8");
    }
    req.end();
  });
}

async function ensureSessionProxyAndWarmAuth(
  ses: Electron.Session,
  cacheKey: string,
  origin: string,
  opts: { warmHealth?: boolean; closeStale?: boolean } = {},
): Promise<void> {
  const route = classifyHostRoute(origin, extraTailnetSuffix);
  const desc = route === "tailnet" ? activeTransportDescriptor : null;
  const proxyCfg = tailnetSessionProxyConfig(origin, desc, extraTailnetSuffix);
  const descId = descriptorIdentity(desc);
  const proxySignature = `${origin}|${descId}|${proxyCfg.mode}|${proxyCfg.mode === "fixed_servers" ? proxyCfg.proxyRules : ""}`;

  if (hostSessionProxyApplied.get(cacheKey) !== proxySignature) {
    await ses.setProxy(proxyCfg);
    hostSessionProxyApplied.set(cacheKey, proxySignature);
    hostSessionAuthWarmed.delete(cacheKey);
    if (opts.closeStale) {
      await ses.closeAllConnections().catch(() => {});
    }
  }

  if (route === "tailnet" && desc !== null && opts.warmHealth !== false) {
    const warmSig = `${origin}|${descId}`;
    if (hostSessionAuthWarmed.get(cacheKey) !== warmSig) {
      try {
        await sessionNetRequest(ses, `${origin}/api/health`, {
          timeoutMs: 3000,
          descriptor: desc,
        });
        hostSessionAuthWarmed.set(cacheKey, warmSig);
      } catch {
        // Leave unwarmed so the next explicit retry/reconnect warms HttpAuthCache.
      }
    }
  }
}

async function ensureHostSessionTransport(
  hostId: string,
  origin: string,
  opts: { warmHealth?: boolean; closeStale?: boolean } = {},
): Promise<void> {
  if (!hostId || hostId === OFFLINE_HOST_ID || !origin) return;
  const sessions = sessionsForHost(hostId);
  for (let i = 0; i < sessions.length; i++) {
    const ses = sessions[i];
    await ensureSessionProxyAndWarmAuth(ses, `${hostId}#${i}`, origin, opts);
  }
}

function buildLocalTransportStatus(): LocalTransportStatus {
  const list = getCachedHostsList();
  return deriveLocalTransportStatus({
    descriptor: activeTransportDescriptor,
    daemonStatus: activeDaemonTransportStatus,
    restarting: transportRestarting,
    generation: transportGeneration,
    hosts: list.hosts.map((h) => ({ id: h.id, url: h.url })),
    hostStates: hostTransportStates,
    extraTailnetSuffix,
  });
}

function broadcastTransportStatusIfChanged(force: boolean = false): LocalTransportStatus {
  const status = buildLocalTransportStatus();
  const serialized = JSON.stringify(status);
  if (force || serialized !== lastTransportStatusJson) {
    lastTransportStatusJson = serialized;
    broadcastToHostViews("transport:status-changed", status);
  }
  return status;
}

function recordHostTransportState(
  hostId: string,
  url: string,
  patch: Partial<Omit<HostTransportState, "hostId" | "url" | "route" | "generation">>,
): void {
  if (!hostId || hostId === OFFLINE_HOST_ID) return;
  const route = classifyHostRoute(url, extraTailnetSuffix);
  const prev = hostTransportStates.get(hostId);
  hostTransportStates.set(hostId, {
    hostId,
    url,
    route,
    status: patch.status ?? prev?.status ?? "connected",
    ...(patch.failureClass !== undefined ? { failureClass: patch.failureClass } : {}),
    ...(patch.error !== undefined ? { error: patch.error } : {}),
    ...(patch.lastConnectedAt !== undefined
      ? { lastConnectedAt: patch.lastConnectedAt }
      : prev?.lastConnectedAt !== undefined
        ? { lastConnectedAt: prev.lastConnectedAt }
        : {}),
    ...(patch.lastErrorAt !== undefined
      ? { lastErrorAt: patch.lastErrorAt }
      : prev?.lastErrorAt !== undefined
        ? { lastErrorAt: prev.lastErrorAt }
        : {}),
    generation: route === "tailnet" ? transportGeneration : 0,
  });
  broadcastTransportStatusIfChanged();
}

function emitHostTransportReconnect(
  hostId: string,
  reason: "local_restart" | "transport_restored" | "manual",
): void {
  const payload = {
    hostId,
    generation: transportGeneration,
    reason,
  };
  for (const entry of views.entries) {
    if (entry.hostId === hostId && !entry.handle.webContents.isDestroyed()) {
      entry.handle.webContents.send("transport:reconnect", payload);
    }
  }
}

async function syncTransportState(
  opts: {
    forceStatusQuery?: boolean;
    reason?: "startup" | "watch" | "manual" | "probe_error";
  } = {},
): Promise<LocalTransportStatus> {
  if (transportSyncInFlight) return transportSyncInFlight;
  const run = (async (): Promise<LocalTransportStatus> => {
    const prevDesc = activeTransportDescriptor;
    const prevId = descriptorIdentity(prevDesc);
    const nextDesc = refreshDescriptorSync();
    const nextId = descriptorIdentity(nextDesc);

    const list = loadHosts(userDataDir(), resolveHostsYamlPath());
    const tailnetHosts = list.hosts.filter(
      (h) => classifyHostRoute(h.url, extraTailnetSuffix) === "tailnet",
    );

    if (nextDesc === null) {
      activeTransportDescriptor = null;
      activeDaemonTransportStatus = null;
      transportRestarting = false;
      tailnetProbeProxyIdentity = "";
      if (prevDesc !== null) {
        // Descriptor vanished (local gridd stopped/restarting): drop stale
        // tailnet sockets immediately while leaving direct HTTPS & loopback untouched.
        for (const h of tailnetHosts) {
          for (const ses of sessionsForHost(h.id)) {
            await ses.setProxy({ mode: "direct" }).catch(() => {});
            await ses.closeAllConnections().catch(() => {});
          }
          hostSessionProxyApplied.clear();
          hostSessionAuthWarmed.clear();
        }
      }
      return broadcastTransportStatusIfChanged(prevDesc !== null || opts.reason === "manual");
    }

    const rotated = nextId !== prevId;
    if (rotated) {
      const wasDownOrRunning = prevDesc !== null || transportGeneration > 0;
      activeTransportDescriptor = nextDesc;
      transportGeneration += 1;
      tailnetProbeProxyIdentity = "";

      if (wasDownOrRunning && opts.reason !== "startup") {
        transportRestarting = true;
        broadcastTransportStatusIfChanged(true);
      }

      activeDaemonTransportStatus = await queryDaemonTransportStatus(nextDesc);

      // Re-apply fixed_servers + close stale sockets + warm HttpAuthCache for
      // every tailnet host so HTTP, WebSockets, terminals, and bound resources
      // reconnect cleanly on the rotated port/token.
      const readyToWarm =
        activeDaemonTransportStatus === null ||
        (activeDaemonTransportStatus.available && activeDaemonTransportStatus.ready);
      await Promise.all(
        tailnetHosts.map(async (h) => {
          await ensureHostSessionTransport(h.id, h.url, {
            warmHealth: readyToWarm,
            closeStale: true,
          });
          if (readyToWarm) {
            hostTransportStates.set(h.id, {
              hostId: h.id,
              url: h.url,
              route: "tailnet",
              status: "connected",
              lastConnectedAt: Date.now(),
              generation: transportGeneration,
            });
          }
        }),
      );

      transportRestarting = false;
      const status = broadcastTransportStatusIfChanged(true);

      if (opts.reason !== "startup" && readyToWarm) {
        const reconnectReason =
          opts.reason === "manual"
            ? "manual"
            : prevDesc !== null
              ? "local_restart"
              : "transport_restored";
        for (const h of tailnetHosts) {
          emitHostTransportReconnect(h.id, reconnectReason);
        }
      }
      return status;
    }

    if (opts.forceStatusQuery || opts.reason === "manual") {
      activeDaemonTransportStatus = await queryDaemonTransportStatus(nextDesc);
      if (opts.reason === "manual") {
        const readyToWarm =
          activeDaemonTransportStatus === null ||
          (activeDaemonTransportStatus.available && activeDaemonTransportStatus.ready);
        await Promise.all(
          tailnetHosts.map(async (h) => {
            await ensureHostSessionTransport(h.id, h.url, {
              warmHealth: readyToWarm,
              closeStale: false,
            });
            if (readyToWarm) {
              emitHostTransportReconnect(h.id, "manual");
            }
          }),
        );
      }
      return broadcastTransportStatusIfChanged(true);
    }

    return broadcastTransportStatusIfChanged();
  })();

  transportSyncInFlight = run;
  try {
    return await run;
  } finally {
    if (transportSyncInFlight === run) {
      transportSyncInFlight = null;
    }
  }
}

function stopTransportWatcher(): void {
  if (transportWatchDebounce !== null) {
    clearTimeout(transportWatchDebounce);
    transportWatchDebounce = null;
  }
  if (transportWatcher !== null) {
    try {
      transportWatcher.close();
    } catch {
      // ignore close errors
    }
    transportWatcher = null;
  }
  if (transportDirPollTimer !== null) {
    clearInterval(transportDirPollTimer);
    transportDirPollTimer = null;
  }
}

function ensureTransportWatcher(): void {
  if (transportWatcher !== null) return;
  const dir = dirname(transportDescriptorPath);
  const targetName = basename(transportDescriptorPath);

  const attachDirWatcher = (): boolean => {
    if (!existsSync(dir)) return false;
    try {
      transportWatcher = fsWatch(dir, (_eventType, filename) => {
        if (filename && String(filename) !== targetName) return;
        if (transportWatchDebounce !== null) clearTimeout(transportWatchDebounce);
        transportWatchDebounce = setTimeout(() => {
          transportWatchDebounce = null;
          void syncTransportState({ forceStatusQuery: true, reason: "watch" });
        }, 50);
      });
      transportWatcher.on("error", () => {
        stopTransportWatcher();
      });
      if (transportDirPollTimer !== null) {
        clearInterval(transportDirPollTimer);
        transportDirPollTimer = null;
      }
      return true;
    } catch {
      return false;
    }
  };

  if (!attachDirWatcher()) {
    // State directory does not exist yet (e.g. client-only machine before
    // local gridd first starts). Poll gently for directory creation without
    // starting any daemon or engine.
    transportDirPollTimer = setInterval(() => {
      if (attachDirWatcher()) {
        void syncTransportState({ forceStatusQuery: true, reason: "watch" });
      }
    }, 1000);
    transportDirPollTimer.unref();
  }
}

// ─── Web-tile guests (WebContentsView siblings of the host view) ────────────

/** Guests run in a dedicated PER-HOST partition (`persist:rk-web:<host.id>`)
 *  — separate from the default session the SPA runs in, so external logins
 *  persist like a browser profile and never share a jar with rk, and two
 *  hosts serving the same loopback port never share one with each other.
 *  The retired shared `persist:rk-web` partition is left on disk untouched:
 *  per-host jars start fresh, no migration. */
const GUEST_BACKGROUND = "#0f1117"; // the host view's boot background
const GUEST_BORDER_RADIUS_PX = 6;
/** The SPA's per-tab identity is bounded (the strict badge:set posture). */
const TAB_KEY_MAX_LENGTH = 128;
/** The retention identity embeds a slot URL, which the web-tab URL contract
 *  leaves unbounded — so this is a payload-sanity ceiling with headroom past
 *  practical URL lengths, never a contract bound: an over-long identity
 *  degrades to identity-less (no parking) instead of failing web:create. */
const WEB_IDENTITY_MAX_LENGTH = 8192;
/** web:find text bound — the query is renderer-supplied data over IPC. */
const WEB_FIND_TEXT_MAX_LENGTH = 1024;
/** web:zoom sanity band — the SPA's zoom ladder is the authority; main only
 *  rejects nonsense (a negative/NaN/astronomical factor). */
const WEB_ZOOM_FACTOR_MIN = 0.25;
const WEB_ZOOM_FACTOR_MAX = 5;
/** The capability probe's bounds — the `/api/health` gate shares
 *  HEALTH_TIMEOUT_MS; this caps the tunnel WebSocket round-trip. */
const PROXY_PROBE_TIMEOUT_MS = 5000;

/** Per-host guest sessions, keyed by partition name. */
const guestSessions = new Map<string, Electron.Session>();
function guestSession(host: ViewHost): Electron.Session {
  const partition = guestPartitionName(host.id);
  const existing = guestSessions.get(partition);
  if (existing) return existing;
  const s = session.fromPartition(partition);
  installStrictTestCaVerifier(s);
  // Deny-by-default: a guest is an arbitrary page; nothing it asks for
  // (camera, geolocation, notifications, clipboard) is granted.
  s.setPermissionRequestHandler((_wc, _permission, callback) => callback(false));
  guestSessions.set(partition, s);
  return s;
}

/** Guest hardening — NO preload: a guest never sees gridShell. */
function guestWebPreferences(host: ViewHost): Electron.WebPreferences {
  return {
    session: guestSession(host),
    sandbox: true,
    contextIsolation: true,
    nodeIntegration: false,
  };
}

/**
 * The proxy capability probe: a remote host earns `proxy` mode only when the
 * tunnel path provably works end to end. Two gates, both required:
 *  1. `GET <origin>/api/health` answers HTTP 200 (exactly — the capability
 *     contract) with a numeric `tunnel` field (the daemon's listen port) —
 *     absent means an older server, no probe attempted.
 *  2. A WebSocket round-trip through `<ws-origin>/ws/tunnel?target=
 *     127.0.0.1:<port>` (the rk host's own listen port — listening on every
 *     rk host): send `GET /api/health` and require an `HTTP/1.1 200` status
 *     line. This proves the whole path — the front end passes the upgrade,
 *     rk accepts the Origin-less client, the dial works, and bytes flow
 *     both ways.
 * Any failure — timeout, handshake refused, non-200 — is false, never a
 * throw.
 */
async function probeTunnel(host: ViewHost): Promise<boolean> {
  let tunnelPort: number | null = null;
  try {
    await ensureHostSessionTransport(host.id, host.url, { warmHealth: false });
    const res = await sessionNetRequest(hostSession(host.id), `${host.url}/api/health`, {
      timeoutMs: HEALTH_TIMEOUT_MS,
    });
    if (res.statusCode === 200) {
      const body: unknown = JSON.parse(res.bodyText);
      if (
        typeof body === "object" &&
        body !== null &&
        "tunnel" in body &&
        typeof body.tunnel === "number" &&
        Number.isInteger(body.tunnel) &&
        body.tunnel >= 1 &&
        body.tunnel <= 65535
      ) {
        tunnelPort = body.tunnel;
      }
    }
  } catch {
    return false;
  }
  if (tunnelPort === null) return false;
  return tunnelProbeRoundTrip(host.url, tunnelPort);
}

/** The round-trip half of the probe: one binary frame carrying the HTTP
 *  request (the server relays binary verbatim and ignores text), answered
 *  by an `HTTP/1.1 200` status line within the deadline. */
function tunnelProbeRoundTrip(origin: string, tunnelPort: number): Promise<boolean> {
  return new Promise((resolve) => {
    let ws: WebSocket;
    try {
      ws = new WebSocket(tunnelWsUrl(origin, `127.0.0.1:${tunnelPort}`));
    } catch {
      resolve(false);
      return;
    }
    ws.binaryType = "arraybuffer";
    let settled = false;
    let head = "";
    const timer = setTimeout(() => finish(false), PROXY_PROBE_TIMEOUT_MS);
    function finish(ok: boolean): void {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      try {
        ws.close();
      } catch {
        // Closing an already-dead probe socket.
      }
      resolve(ok);
    }
    ws.addEventListener("open", () => {
      ws.send(
        new TextEncoder().encode(
          `GET /api/health HTTP/1.1\r\nHost: 127.0.0.1:${tunnelPort}\r\nConnection: close\r\n\r\n`,
        ),
      );
    });
    ws.addEventListener("message", (event) => {
      const data: unknown = event.data;
      if (typeof data === "string") head += data;
      else if (data instanceof ArrayBuffer) head += Buffer.from(data).toString("utf8");
      else return;
      const eol = head.indexOf("\r\n");
      if (eol === -1) return;
      finish(head.slice(0, eol).startsWith("HTTP/1.1 200"));
    });
    ws.addEventListener("error", () => finish(false));
    ws.addEventListener("close", () => finish(false));
  });
}

/** Per-host proxy state, keyed on hosts.json id and invalidated whenever the
 *  host's url changes (setHostUrl, SSH heal) — the cache entry carries the
 *  url it was derived from, so a changed url recomputes lazily on the next
 *  ensure. `pending` collapses concurrent ensures into one probe+apply; it is
 *  keyed by host id AND url, so a probe in flight for an old url is never
 *  reused for the new one, and a stale query neither runs side effects nor
 *  publishes — listener creation, the setProxy apply, and the cache write
 *  are all gated on the pending entry's identity (settleHostProxy). */
interface HostProxyState {
  url: string;
  mode: WebProxyMode;
}
interface HostProxyPending {
  url: string;
  query: Promise<WebProxyMode>;
}
const hostProxyStates = new Map<string, HostProxyState>();
const hostProxyPending = new Map<string, HostProxyPending>();

/**
 * Settle a host's web-proxy mode and APPLY it to the host's guest session
 * before any guest loads: `session.setProxy` is awaited here, and
 * `web:create` awaits this before `createWebView`, so no guest ever loads
 * unproxied. The exact configured daemon origin (and loopback with no
 * configured answer off Windows) skips the probe entirely — `direct`.
 */
async function ensureHostProxy(host: ViewHost): Promise<WebProxyMode> {
  const cached = hostProxyStates.get(host.id);
  if (cached && cached.url === host.url) return cached.mode;
  const pending = hostProxyPending.get(host.id);
  if (pending && pending.url === host.url) return pending.query;
  const url = host.url;
  const entry = { url, query: undefined as unknown as Promise<WebProxyMode> };
  entry.query = (async (): Promise<WebProxyMode> => {
    const localOrigin = await localDaemonOrigin();
    const isCurrent = () => hostProxyPending.get(host.id) === entry;
    const mode = await settleHostProxy(host, localOrigin, {
      probeTunnel: () => probeTunnel(host),
      ensureListener: () => ensureHostProxyListener(host),
      setProxy: (config) => guestSession(host).setProxy(config),
      isCurrent,
    });
    if (isCurrent()) {
      hostProxyStates.set(host.id, { url, mode });
    }
    return mode;
  })();
  hostProxyPending.set(host.id, entry);
  try {
    return await entry.query;
  } finally {
    if (hostProxyPending.get(host.id) === entry) {
      hostProxyPending.delete(host.id);
    }
  }
}

/** Per-host loopback proxy listeners (createLocalProxy in tunnel-proxy.ts),
 *  keyed on hosts.json id; the url the listener was created for rides along
 *  so a changed url never reuses a listener pointed at the old origin. */
const hostProxyListeners = new Map<string, { url: string; listener: LocalProxy }>();

/** Start the host's loopback listener, or reuse the live one while the
 *  host's url is unchanged. A creation failure is null — the caller
 *  degrades the host to `legacy`. */
async function ensureHostProxyListener(host: ViewHost): Promise<LocalProxy | null> {
  const existing = hostProxyListeners.get(host.id);
  if (existing && existing.url === host.url) return existing.listener;
  closeHostProxyListener(host.id);
  try {
    const listener = await createLocalProxy(host.url);
    hostProxyListeners.set(host.id, { url: host.url, listener });
    return listener;
  } catch {
    return null;
  }
}

/** Best-effort listener teardown: a close failure strands nothing the next
 *  ensure cannot replace. */
function closeHostProxyListener(hostId: string): void {
  const existing = hostProxyListeners.get(hostId);
  if (!existing) return;
  hostProxyListeners.delete(hostId);
  void existing.listener.close().catch(() => {});
}

/** Per-(window, host, tabKey) guest registry — pure logic in ./web-views,
 *  handles are WebContentsViews. */
let webViews: WebViewsState<WebContentsView> = emptyWebViews();

/** Apply a strip color to ONE window's win/linux window-controls overlay.
 *  darwin returns early (traffic lights are OS-drawn and take no color); a
 *  throwing call degrades silently (partial linux WCO support). */
function applyOverlayColor(color: string, win: BrowserWindow): void {
  if (process.platform === "darwin") return;
  if (win.isDestroyed()) return;
  try {
    win.setTitleBarOverlay({
      color,
      symbolColor: symbolColorFor(color),
      height: STRIP_HEIGHT_PX,
    });
  } catch {
    // Partial window-controls-overlay support (linux) — degrade silently.
  }
}

/** Views cover the full window content area (the SPA draws its own strip). */
function syncViewBounds(win: BrowserWindow, view: WebContentsView): void {
  const [width, height] = win.getContentSize();
  view.setBounds({ x: 0, y: 0, width, height });
}

function syncActiveViewBounds(win: BrowserWindow): void {
  const entry = activeView(views, win.id);
  if (entry) syncViewBounds(win, entry.handle);
  const overlay = connectingOverlays.get(win.id);
  if (overlay?.attached) syncViewBounds(win, overlay.view);
}

interface ViewHost {
  id: string;
  hostId?: string;
  verified?: boolean;
  name: string;
  url: string;
  canonicalUrl?: string;
  lastPath?: string;
}

/**
 * Strictly in-memory per-host bearer tokens for HTTP 401 login recovery.
 * Never persisted to hosts.yaml, prefs.json, or localStorage,
 * and never sent to any other host origin or web-tile guest partition.
 */
const hostAuthTokens = new Map<string, string>();

function notifyBoundHostBindingChanged(hostId: string): void {
  const host = hostForView(hostId);
  const effectiveOrigin = host?.url ?? null;
  for (const entry of views.entries) {
    if (entry.hostId === hostId && !entry.handle.webContents.isDestroyed()) {
      entry.handle.webContents.send("host:binding-changed", {
        hostId,
        name: host?.name ?? null,
        origin: effectiveOrigin,
        canonicalUrl: host?.canonicalUrl,
        ...(host?.hostId ? { verifiedHostId: host.hostId, verified: true } : { verified: false }),
      });
    }
  }
}

/**
 * Migrate in-memory view/token/proxy state when a host entry promotes from an
 * unverified/local key to a durable `host_<12>` ID (or replaces its identity).
 */
function rekeyLiveHostState(oldId: string, newId: string): void {
  if (oldId === newId) return;
  const token = hostAuthTokens.get(oldId);
  if (token !== undefined) {
    hostAuthTokens.set(newId, token);
    hostAuthTokens.delete(oldId);
  }
  const transportState = hostTransportStates.get(oldId);
  if (transportState !== undefined) {
    hostTransportStates.set(newId, { ...transportState, hostId: newId });
    hostTransportStates.delete(oldId);
  }
  const proxyState = hostProxyStates.get(oldId);
  if (proxyState !== undefined) {
    hostProxyStates.set(newId, proxyState);
    hostProxyStates.delete(oldId);
  }
  const listener = hostProxyListeners.get(oldId);
  if (listener !== undefined) {
    hostProxyListeners.set(newId, listener);
    hostProxyListeners.delete(oldId);
  }
  views = {
    entries: views.entries.map((e) => (e.hostId === oldId ? { ...e, hostId: newId } : e)),
    active: views.active.map((a) => (a.hostId === oldId ? { ...a, hostId: newId } : a)),
  };
  webViews = {
    entries: webViews.entries.map((e) => (e.hostId === oldId ? { ...e, hostId: newId } : e)),
    parked: webViews.parked.map((e) => (e.hostId === oldId ? { ...e, hostId: newId } : e)),
  };
  for (const [winId, pop] of popouts.entries()) {
    if (pop.hostId === oldId) {
      popouts.set(winId, { ...pop, hostId: newId });
    }
  }
  invalidateHostsCache();
  lastSyncedHostsList = loadHosts(userDataDir(), resolveHostsYamlPath());
  notifyBoundHostBindingChanged(newId);
}

let cachedHostsList: HostList | null = null;

function invalidateHostsCache(): void {
  cachedHostsList = null;
}

function getCachedHostsList(): HostList {
  if (cachedHostsList === null) {
    cachedHostsList = loadHosts(userDataDir(), resolveHostsYamlPath());
  }
  return cachedHostsList;
}

function toViewHost(host: HostEntry): ViewHost {
  return {
    id: host.id,
    ...(host.hostId ? { hostId: host.hostId } : {}),
    ...(host.verified !== undefined ? { verified: host.verified } : {}),
    name: host.name,
    url: host.url,
    ...(host.canonicalUrl ? { canonicalUrl: host.canonicalUrl } : {}),
    ...(host.lastPath ? { lastPath: host.lastPath } : {}),
  };
}

function effectiveOutboundOriginForViewHost(host: HostEntry | ViewHost | null): string | null {
  if (!host) return null;
  return host.url;
}

function cachedHostForView(hostId: string): ViewHost | null {
  if (hostId === OFFLINE_HOST_ID) return null;
  if (hostId === DEV_HOST_ID && devUrl) {
    return { id: DEV_HOST_ID, name: originOf(devUrl) ?? PRODUCT_NAME, url: originOf(devUrl) ?? devUrl };
  }
  const found = getCachedHostsList().hosts.find((host) => host.id === hostId);
  return found ? toViewHost(found) : null;
}

function hostForView(hostId: string): ViewHost | null {
  if (hostId === OFFLINE_HOST_ID) return null;
  if (hostId === DEV_HOST_ID && devUrl) {
    return { id: DEV_HOST_ID, name: originOf(devUrl) ?? PRODUCT_NAME, url: originOf(devUrl) ?? devUrl };
  }
  const found = loadHosts(userDataDir()).hosts.find((host) => host.id === hostId);
  return found ? toViewHost(found) : null;
}

function isRecoverUrl(url: string): boolean {
  try {
    const parsed = new URL(url);
    return parsed.href.startsWith(WELCOME_URL) && parsed.searchParams.get("recover") === "1";
  } catch {
    return false;
  }
}

let localDaemonOriginCache: { value: string | null; expiresAt: number } | undefined;
let localDaemonOriginQuery: Promise<string | null> | null = null;

async function localDaemonOrigin(): Promise<string | null> {
  if (process.platform === "win32") return null;
  if (!hasLocalCli()) return null;
  if (localDaemonOriginCache && Date.now() < localDaemonOriginCache.expiresAt) {
    return localDaemonOriginCache.value;
  }
  if (localDaemonOriginQuery) return localDaemonOriginQuery;
  localDaemonOriginQuery = (async () => {
    const run = await runRk(["url"], GRID_QUERY_TIMEOUT_MS);
    if (!run.ok) return null;
    const normalized = normalizeOrigin(run.stdout.trim());
    return normalized.ok ? normalized.origin : null;
  })();
  try {
    const value = await localDaemonOriginQuery;
    localDaemonOriginCache = {
      value,
      expiresAt: Date.now() + LOCAL_DAEMON_ORIGIN_CACHE_TTL_MS,
    };
    return value;
  } finally {
    localDaemonOriginQuery = null;
  }
}

async function recoverKindFor(host: ViewHost): Promise<RecoverKind> {
  const localOrigin = await localDaemonOrigin();
  return recoverFacts({ ...host, devSentinel: host.id === DEV_HOST_ID }, process.platform, localOrigin, null).kind;
}

function recoverPageUrl(): string {
  const url = new URL(WELCOME_URL);
  url.searchParams.set("recover", "1");
  return url.toString();
}

function stopRecoverHealthPoll(windowId: number, hostId: string): void {
  const key = viewKey(windowId, hostId);
  const poll = recoverHealthPolls.get(key);
  if (!poll) return;
  poll.cancelled = true;
  if (poll.timer !== null) clearTimeout(poll.timer);
  poll.timer = null;
  recoverHealthPolls.delete(key);
}

function startRecoverHealthPoll(
  windowId: number,
  host: ViewHost,
  contents: WebContents,
): void {
  stopRecoverHealthPoll(windowId, host.id);
  const key = viewKey(windowId, host.id);
  const poll: RecoverHealthPoll = { timer: null, attempt: 0, cancelled: false };
  recoverHealthPolls.set(key, poll);

  const scheduleNext = (): void => {
    if (poll.cancelled || recoverHealthPolls.get(key) !== poll || contents.isDestroyed()) return;
    poll.timer = setTimeout(() => {
      poll.timer = null;
      void tick();
    }, recoverPollDelayMs(poll.attempt));
  };

  const tick = async (): Promise<void> => {
    if (poll.cancelled || recoverHealthPolls.get(key) !== poll || contents.isDestroyed()) return;
    if (!isRecoverUrl(contents.getURL())) {
      stopRecoverHealthPoll(windowId, host.id);
      return;
    }
    const ping = await pingServer(host.url);
    if (poll.cancelled || recoverHealthPolls.get(key) !== poll || contents.isDestroyed()) return;
    if (!isRecoverUrl(contents.getURL())) {
      stopRecoverHealthPoll(windowId, host.id);
      return;
    }
    if (ping.ok) {
      stopRecoverHealthPoll(windowId, host.id);
      void contents.loadURL(host.url + (host.lastPath ?? ""));
      return;
    }
    poll.attempt += 1;
    scheduleNext();
  };

  scheduleNext();
}

function stopLoadGraceRetry(windowId: number, hostId: string): void {
  const key = viewKey(windowId, hostId);
  const retry = loadGraceRetries.get(key);
  if (!retry) return;
  loadGraceRetries.delete(key);
  retry.cancel();
}

/** Read-only probe: true iff `xk daemon status --json` reports the grid-daemon
 *  tmux session running (distinguishes a booting daemon from a stopped one). */
async function isLocalDaemonSessionRunning(): Promise<boolean> {
  if (process.platform === "win32") return false;
  if (!hasLocalCli()) return false;
  const run = await runRk(["daemon", "status", "--json"], GRID_QUERY_TIMEOUT_MS);
  return run.ok && parseDaemonStatusRunning(run.stdout) === true;
}

function resolveGraceTargetUrl(host: ViewHost, failedUrl: string): string {
  if (failedUrl) {
    try {
      const parsed = new URL(failedUrl);
      if (parsed.origin === host.url) return failedUrl;
    } catch {
      // fall through to host.url + lastPath
    }
  }
  return host.url + (host.lastPath ?? "");
}

/**
 * Hold the connecting overlay across a transient main-frame `did-fail-load`
 * (e.g. a daemon restarting during `xk update`) and poll `/api/health` rapidly
 * before falling back to `welcome.html?recover=1`. Registers synchronously in
 * `loadGraceRetries` before any `await` so Chromium's error-page
 * `did-stop-loading` cannot prematurely hide the connecting overlay.
 */
function startLoadGraceRetry(
  win: BrowserWindow,
  windowId: number,
  hostId: string,
  contents: WebContents,
  errorCode: number,
  failedUrl: string,
  settleLoad: () => void,
): void {
  const key = viewKey(windowId, hostId);
  stopLoadGraceRetry(windowId, hostId);

  let timer: ReturnType<typeof setTimeout> | null = null;
  let wake: (() => void) | null = null;
  const retry: LoadGraceRetry = {
    cancelled: false,
    cancel: () => {
      retry.cancelled = true;
      if (timer !== null) {
        clearTimeout(timer);
        timer = null;
      }
      if (wake !== null) {
        const fn = wake;
        wake = null;
        fn();
      }
    },
  };
  loadGraceRetries.set(key, retry);

  if (!loadPendingSince.has(key)) {
    loadPendingSince.set(key, Date.now());
  }
  if (!win.isDestroyed()) syncConnectingOverlay(win);

  const isStillActive = (): boolean =>
    !retry.cancelled && loadGraceRetries.get(key) === retry && !contents.isDestroyed();

  const waitStep = (ms: number): Promise<void> =>
    new Promise((resolve) => {
      if (!isStillActive()) {
        resolve();
        return;
      }
      wake = resolve;
      timer = setTimeout(() => {
        timer = null;
        wake = null;
        resolve();
      }, ms);
    });

  void (async () => {
    const host = hostForView(hostId);
    if (!host || !isStillActive()) {
      stopLoadGraceRetry(windowId, hostId);
      settleLoad();
      return;
    }

    let localOrigin: string | null = null;
    let localDaemonRunning = false;
    const isLocalUnix =
      process.platform !== "win32" && hostId !== DEV_HOST_ID && isLoopbackOrigin(host.url);
    if (isLocalUnix) {
      localOrigin = await localDaemonOrigin();
      if (!isStillActive()) return;
      if (localOrigin === null || isSameLoopbackPort(host.url, localOrigin)) {
        localDaemonRunning = await isLocalDaemonSessionRunning();
        if (!isStillActive()) return;
      }
    }

    const plan = loadGracePlan({
      errorCode,
      hostUrl: host.url,
      platform: process.platform,
      devSentinel: hostId === DEV_HOST_ID,
      localOrigin,
      localDaemonRunning,
      viewHasLoaded: viewHasLoaded.get(key) === true,
    });
    if (plan.graceMs <= 0) {
      stopLoadGraceRetry(windowId, hostId);
      settleLoad();
      void showDeadHostRecover(windowId, hostId, contents);
      return;
    }

    const targetUrl = resolveGraceTargetUrl(host, failedUrl);
    const startedAt = Date.now();
    let deadline = startedAt + plan.graceMs;
    let promoted = false;

    for (;;) {
      await waitStep(GRACE_POLL_INTERVAL_MS);
      if (!isStillActive()) return;

      const ping = await pingServer(host.url, GRACE_PING_TIMEOUT_MS);
      if (!isStillActive()) return;
      if (ping.ok) {
        // Leave loadPendingSince intact until the replacement load commits so
        // the connecting overlay covers the handoff with zero flash.
        stopLoadGraceRetry(windowId, hostId);
        void contents.loadURL(targetUrl);
        return;
      }

      if (plan.promoteOnDaemonRunning && !promoted && Date.now() < deadline) {
        const running = await isLocalDaemonSessionRunning();
        if (!isStillActive()) return;
        if (running) {
          promoted = true;
          deadline = startedAt + LOCAL_BOOTING_GRACE_MS;
        }
      }

      if (Date.now() >= deadline) {
        stopLoadGraceRetry(windowId, hostId);
        settleLoad();
        void showDeadHostRecover(windowId, hostId, contents);
        return;
      }
    }
  })();
}

async function showDeadHostRecover(
  windowId: number,
  hostId: string,
  contents: WebContents,
): Promise<void> {
  const host = hostForView(hostId);
  if (!host || contents.isDestroyed()) return;
  if (contents.isDestroyed() || viewLoadFailed.get(viewKey(windowId, hostId)) !== true) return;
  try {
    await contents.loadURL(recoverPageUrl());
    startRecoverHealthPoll(windowId, host, contents);
  } catch {
    // A concurrent heal may have navigated the view before this page loaded.
  }
}

/**
 * Show, hide, or schedule the window's connecting overlay from its ACTIVE
 * host view's pending-load state (./connecting connectingAction). The overlay
 * is a script-free shell page stacked above the host view and its guests; it
 * appears only after CONNECTING_DELAY_MS so a healthy host never flashes it,
 * and leaves when the load commits, fails into the recover page, or stops.
 */
function syncConnectingOverlay(win: BrowserWindow): void {
  if (win.isDestroyed()) return;
  const timer = connectingTimers.get(win.id);
  if (timer) {
    clearTimeout(timer);
    connectingTimers.delete(win.id);
  }
  const overlay = connectingOverlays.get(win.id);
  const hostId = activeHostForWindow(views, win.id);
  const since = hostId === null ? undefined : loadPendingSince.get(viewKey(win.id, hostId));
  const action = hostId === null ? { kind: "hide" as const } : connectingAction(since ?? null, Date.now());
  if (action.kind !== "show" || hostId === null) {
    if (overlay?.attached) {
      win.contentView.removeChildView(overlay.view);
      overlay.attached = false;
      // A click on the overlay took focus; hand it back to the page.
      if (win.isFocused()) activeView(views, win.id)?.handle.webContents.focus();
    }
    if (action.kind === "wait") {
      connectingTimers.set(win.id, setTimeout(() => {
        connectingTimers.delete(win.id);
        syncConnectingOverlay(win);
      }, action.ms));
    }
    return;
  }
  const shown = overlay ?? createConnectingOverlay(win.id);
  if (shown.hostId !== hostId) {
    const host = hostForView(hostId);
    shown.hostId = hostId;
    void shown.view.webContents.loadURL(connectingPageUrl(host?.name ?? "host", host?.url ?? ""));
  }
  win.contentView.addChildView(shown.view); // (re-)adding raises it above guests
  syncViewBounds(win, shown.view);
  shown.attached = true;
}

function createConnectingOverlay(windowId: number): ConnectingOverlay {
  const view = new WebContentsView({
    webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false, javascript: false },
  });
  view.setBackgroundColor("#0f1117");
  const overlay: ConnectingOverlay = { view, hostId: null, attached: false };
  connectingOverlays.set(windowId, overlay);
  return overlay;
}

function destroyConnectingOverlay(windowId: number): void {
  const timer = connectingTimers.get(windowId);
  if (timer) clearTimeout(timer);
  connectingTimers.delete(windowId);
  const overlay = connectingOverlays.get(windowId);
  if (!overlay) return;
  connectingOverlays.delete(windowId);
  if (!overlay.view.webContents.isDestroyed()) overlay.view.webContents.close();
}

/**
 * Create + wire a host view for one window. Security wiring beyond
 * webPreferences needs no per-view work: the app-level `web-contents-created`
 * handler (window-open policy + navigation guard, which branches guest views
 * — a host view's web-tile tabs — to a scheme allowlist instead of the
 * host-origin one) and the session-wide permission handler already cover
 * every webContents created, and IPC sender gating keys on sender-frame
 * origin. What IS per-view: the theme-color cache feeding THAT window's
 * overlay, the window-title route refresh, the version-skew fallback strip
 * with its per-view inserted-CSS key, and the guest teardown on did-navigate
 * (a host-page navigation discards the SPA renderer that owned the tabKeys).
 */
function createHostView(win: BrowserWindow, hostId: string): WebContentsView {
  const windowId = win.id;
  const key = viewKey(windowId, hostId);
  const view = new WebContentsView({ webPreferences: hostWebPreferences(hostSession(hostId)) });
  view.setBackgroundColor("#0f1117"); // no white flash while the SPA boots
  const contents = view.webContents;

  // Track main-frame load failures per view so the remote-tunnel heal knows
  // whether a reload is needed (a warm view with live state is never
  // reloaded). Transitions are pure (./views nextLoadFailed): a real
  // main-frame failure sets the flag, and ONLY a did-navigate commit clears
  // it — did-finish-load also fires for Chromium's own error page right
  // after did-fail-load, so it must never clear (a dead-tunnel view would
  // otherwise read as healthy and the heal's reload gate would never fire).
  const applyLoadFlag = (event: LoadFlagEvent): void => {
    viewLoadFailed.set(key, nextLoadFailed(viewLoadFailed.get(key) === true, event));
  };
  // The pending main-frame load's watchdog timer (see did-start-navigation).
  let loadWatchdog: NodeJS.Timeout | null = null;
  const disarmLoadWatchdog = (): void => {
    if (loadWatchdog !== null) clearTimeout(loadWatchdog);
    loadWatchdog = null;
  };
  // Pending-load tracking for the connecting overlay: set at a watched start
  // (kept across a superseding watched start), cleared by a commit, a real
  // main-frame failure, or the view going idle.
  const settleLoad = (): void => {
    if (!loadPendingSince.delete(key)) return;
    if (!win.isDestroyed()) syncConnectingOverlay(win);
  };
  viewCancelPendingLoad.set(contents.id, () => {
    disarmLoadWatchdog();
    if (!loadGraceRetries.has(key)) settleLoad();
  });
  contents.on("did-stop-loading", () => {
    // Chromium fires did-stop-loading for its internal error page right after
    // did-fail-load; keep the connecting overlay mounted while a grace retry
    // is actively polling /api/health.
    if (loadGraceRetries.has(key)) return;
    settleLoad();
  });
  contents.once("destroyed", () => {
    viewCancelPendingLoad.delete(contents.id);
    stopLoadGraceRetry(windowId, hostId);
    viewHasLoaded.delete(key);
    loadPendingSince.delete(key);
  });
  contents.on("did-fail-load", (_event, errorCode, _desc, failedUrl, isMainFrame) => {
    if (isMainFrame) disarmLoadWatchdog();
    applyLoadFlag({ kind: "did-fail-load", isMainFrame, errorCode });
    if (!isMainFrame || errorCode === ERR_ABORTED) return;
    if (isTransientLoadError(errorCode)) {
      startLoadGraceRetry(win, windowId, hostId, contents, errorCode, failedUrl, settleLoad);
      return;
    }
    stopLoadGraceRetry(windowId, hostId);
    settleLoad();
    void showDeadHostRecover(windowId, hostId, contents);
  });

  // Load watchdog: a black-holed host never refuses the connection, so no
  // did-fail-load arrives until Chromium's 30–60 s TCP timeout and the window
  // sits blank. A main-frame navigation that has not committed within
  // HOST_LOAD_TIMEOUT_MS is treated as failed. Loading the recover page
  // supersedes the pending navigation (its ERR_ABORTED is ignored above).
  contents.on("did-start-navigation", (details) => {
    if (!details.isMainFrame || details.isSameDocument) return;
    disarmLoadWatchdog();
    if (!watchesHostLoad(details)) return;
    stopLoadGraceRetry(windowId, hostId);
    if (!loadPendingSince.has(key)) {
      loadPendingSince.set(key, Date.now());
      if (!win.isDestroyed()) syncConnectingOverlay(win);
    }
    loadWatchdog = setTimeout(() => {
      loadWatchdog = null;
      if (contents.isDestroyed()) return;
      stopLoadGraceRetry(windowId, hostId);
      settleLoad();
      applyLoadFlag({ kind: "did-fail-load", isMainFrame: true, errorCode: ERR_TIMED_OUT });
      void showDeadHostRecover(windowId, hostId, contents);
    }, HOST_LOAD_TIMEOUT_MS);
  });
  contents.once("destroyed", disarmLoadWatchdog);

  // Key of the fallback strip CSS injected into this view's CURRENT page load
  // (null when none). Tracked so a theme-color report landing AFTER the
  // injection can recolor the band — `did-finish-load` may run before the
  // page's theme color is observed.
  let fallbackCssKey: string | null = null;
  const refreshFallbackStrip = async (): Promise<void> => {
    if (contents.isDestroyed()) return;
    const url = contents.getURL();
    if (!shouldInjectFallbackStrip(url, registeredOrigins())) return;
    const color = getView(views, windowId, hostId)?.themeColor ?? DEFAULT_STRIP_COLOR;
    const stale = fallbackCssKey;
    fallbackCssKey = null;
    try {
      if (stale != null) await contents.removeInsertedCSS(stale);
      fallbackCssKey = await contents.insertCSS(fallbackStripCss(color));
    } catch {
      // A navigation raced the injection — the next did-finish-load re-runs.
    }
  };
  // Inserted CSS does not survive a main-frame navigation; drop the dead key.
  // A did-navigate commit is also the ONE success signal that clears the
  // load-failure flag (it never fires for Chromium's error page).
  contents.on("did-navigate", (_event, url) => {
    // A new main document picks up Chromium's hostname zoom on commit.
    contents.setZoomLevel(appZoomLevel);
    disarmLoadWatchdog(); // committed: the server answered
    settleLoad();
    fallbackCssKey = null;
    // A host-page navigation discards the SPA renderer that owned this
    // webContents' tabKeys (a reload, the recover-page commit) — its guests
    // die with it, parked ones included (the frames that would adopt them are
    // gone); the fresh SPA re-creates what it mounts. The initial load fires
    // this with zero guests (a no-op).
    const { state: afterGuests, removed: guests } = removeHostWebViews(webViews, contents.id);
    webViews = afterGuests;
    for (const guest of guests) destroyWebView(guest);
    const isRecover = isRecoverUrl(url);
    applyLoadFlag({ kind: "did-navigate", isRecover });
    stopLoadGraceRetry(windowId, hostId);
    if (!isRecover) {
      viewHasLoaded.set(key, true);
      stopRecoverHealthPoll(windowId, hostId);
    }
    if (!win.isDestroyed()) setWindowTitle(win); // full navigations change the route leaf
  });
  // The SPA is a history-API router — in-page navigations change the route
  // (and the title leaf) without a did-navigate.
  contents.on("did-navigate-in-page", () => {
    if (!popouts.has(windowId) && hostId !== OFFLINE_HOST_ID && hostId !== DEV_HOST_ID) {
      captureLastPathForView(hostId, contents);
    }
    if (!win.isDestroyed()) setWindowTitle(win);
  });
  // A popout window titles from the page's document title (titleForWindow's
  // popout branch); the SPA's popout posture keeps it at its tab /
  // session / server title — recompute on every page-title update.
  contents.on("page-title-updated", () => {
    if (popouts.has(windowId) && !win.isDestroyed()) setWindowTitle(win);
  });
  // Cache the page's theme-color per view; repaint the overlay only when this
  // view is attached in ITS window (a background report must not tint the
  // window — the switch seam re-applies the incoming view's cached color).
  contents.on("did-change-theme-color", (_event, color) => {
    views = setViewThemeColor(views, windowId, hostId, color);
    // Persist the accent per host entry so the host-switcher's edge bar
    // survives cold start — but ONLY as the older-SPA fallback: once this
    // host's view has sent a raw accent:set report, the 35% titlebar blend
    // must not overwrite it. A null report never clears the stored value; the
    // dev sentinel view (__dev__) matches no entry — the membership guard
    // silently covers it. Unchanged values short-circuit (no write).
    if (color !== null && !rawAccentReported.get(key)) {
      setHostAccentColor(userDataDir(), hostId, color);
      notifyServersChanged();
    }
    if (activeHostForWindow(views, windowId) === hostId && !win.isDestroyed()) {
      applyOverlayColor(color ?? DEFAULT_STRIP_COLOR, win);
    }
    if (fallbackCssKey != null) void refreshFallbackStrip();
  });
  // Version-skew fallback: an older SPA (no strip) under this hidden-titlebar
  // shell would have no drag surface. Registered-host pages get a minimal
  // draggable band whose CSS no-ops when the SPA-drawn strip marks
  // `html.rk-shell-strip` (CSS is live, so injecting unconditionally is safe).
  contents.on("did-finish-load", () => {
    applyLoadFlag({ kind: "did-finish-load" }); // deliberate no-op transition
    void refreshFallbackStrip();
  });
  return view;
}

/**
 * Blank the welcome page under an attached view: the welcome script polls
 * `daemon:status` (spawning rk subprocesses) on a 3s interval that only dies
 * with its page, and a covered page never learns it is covered. The blank
 * document is BLANK_UNDERLAY_URL — a no-drag `data:` page, NOT about:blank —
 * because about:blank emits no draggable-regions update, leaving the welcome
 * page's full-width drag band cached on this webContents where it would
 * swallow every click on the SPA strip's host-switcher (Electron merges drag
 * regions across webContents without occlusion). A main-initiated load
 * bypasses the will-navigate guard, so the data: URL needs no allowlisting;
 * `showWelcome` reloads the page fresh on demand (re-declaring its own band).
 */
function blankWelcomeUnderlay(win: BrowserWindow): void {
  if (win.webContents.getURL().startsWith(WELCOME_URL)) {
    void win.webContents.loadURL(BLANK_UNDERLAY_URL);
  }
}

/**
 * The attach seam: detach the window's current view, create the target's
 * view on first visit IN THIS WINDOW (loading `url + route` — the ONLY time
 * a view navigates), attach over full bounds, repaint the window's overlay
 * and title from the INCOMING view's caches, and repaint the aggregate
 * badge. `route` overrides the host's stored `lastPath` (New Window
 * duplication, cold-start window records); omitted, the store's `lastPath`
 * is the restore (creation-time only — warm switches keep the live route).
 */
function attachHostView(
  win: BrowserWindow,
  host: {
    id: string;
    hostId?: string;
    verified?: boolean;
    name?: string;
    url: string;
    canonicalUrl?: string;
    lastPath?: string;
  },
  route?: string,
  options?: { openSettingsTab?: string; navigatePath?: string },
): void {
  if (win.isDestroyed()) return;
  const windowId = win.id;
  const current = activeView(views, windowId);
  let entry = getView(views, windowId, host.id);
  let created = false;
  if (!entry) {
    const view = createHostView(win, host.id);
    views = addView(views, windowId, host.id, view, view.webContents.id);
    entry = getView(views, windowId, host.id);
    created = true;
  }
  if (!entry) return; // unreachable — addView just registered it
  if (current && current.hostId !== host.id) {
    // Hide the outgoing host's guests before its view leaves the tree — a
    // later re-attach of a different host must never reveal them. Their
    // SPA-requested `visible` flags are untouched (a re-attach restores them).
    for (const handle of hostDetachPlan(webViews, windowId, current.hostId)) {
      handle.setVisible(false);
    }
    win.contentView.removeChildView(current.handle);
    if (current.hostId === OFFLINE_HOST_ID) {
      const { state: afterRemove, removed } = removeView(views, windowId, OFFLINE_HOST_ID);
      views = afterRemove;
      if (removed && !removed.handle.webContents.isDestroyed()) {
        removed.handle.webContents.close();
      }
    }
  }
  win.contentView.addChildView(entry.handle);
  syncViewBounds(win, entry.handle);
  // addChildView(host) raises the host above every guest, so the incoming
  // host's guests are re-raised on EVERY attach (a same-host re-attach
  // included): re-adding an existing child raises it, then the SPA-requested
  // visibility is restored (parked bounds applied before setVisible(true) —
  // setBounds on a hidden view would re-show it).
  for (const item of hostAttachPlan(webViews, windowId, host.id)) {
    win.contentView.addChildView(item.handle);
    if (item.visible) {
      item.handle.setBounds(guestBoundsInDip(item.bounds, entry.handle.webContents.getZoomFactor()));
      item.handle.setVisible(true);
    } else {
      item.handle.setVisible(false);
    }
  }
  views = activateView(views, windowId, host.id);
  const paint = switchPaint(views, windowId, host.id);
  applyOverlayColor(paint.themeColor ?? DEFAULT_STRIP_COLOR, win);
  repaintBadge(); // the displayed set changed — recompute the aggregate
  if (host.id !== OFFLINE_HOST_ID && !cachedHostForView(host.id)) {
    invalidateHostsCache();
  }
  if (created) {
    // Restore is creation-time only: warm switches keep the live route unless
    // an explicit navigatePath or settings deep-link was requested.
    const targetRoute =
      options?.navigatePath !== undefined
        ? options.navigatePath
        : options?.openSettingsTab !== undefined
          ? mergeSettingsTabIntoRoute(route ?? host.lastPath, options.openSettingsTab)
          : (route ?? host.lastPath ?? "");
    const targetUrl = bundledUiEnabled
      ? host.id === OFFLINE_HOST_ID
        ? bundledOfflineRouteUrl(targetRoute)
        : bundledUiRouteUrl(targetRoute || "/")
      : host.url + targetRoute;
    const wc = entry.handle.webContents;
    if (host.id !== OFFLINE_HOST_ID && host.url) {
      void ensureHostSessionTransport(host.id, host.url, { warmHealth: true })
        .catch(() => {})
        .finally(() => {
          if (!wc.isDestroyed()) {
            void wc.loadURL(targetUrl);
          }
        });
    } else {
      void wc.loadURL(targetUrl);
    }
  }
  entry.handle.webContents.focus();
  syncConnectingOverlay(win); // the incoming view may itself be mid-load
  blankWelcomeUnderlay(win);
  setWindowTitle(win);
  if (bundledUiEnabled && !entry.handle.webContents.isDestroyed()) {
    const effectiveOrigin = host.id === OFFLINE_HOST_ID ? null : host.url;
    entry.handle.webContents.send("host:binding-changed", {
      hostId: host.id,
      ...(host.name ? { name: host.name } : {}),
      origin: effectiveOrigin,
      ...(host.canonicalUrl ? { canonicalUrl: host.canonicalUrl } : {}),
      ...(host.hostId ? { verifiedHostId: host.hostId, verified: true } : { verified: false }),
    });
  }
  // A warm flip shows a view whose SPA is already running: tell it which host
  // it replaced so its strip can slide the light from that square. A view
  // created just now is still loading (no listener), so it simply cuts.
  if (!created && current && current.hostId !== host.id && !entry.handle.webContents.isDestroyed()) {
    entry.handle.webContents.send("strip:attached", { previousId: current.hostId });
  }
  if (!created && options?.navigatePath !== undefined && !entry.handle.webContents.isDestroyed()) {
    const wc = entry.handle.webContents;
    const navPath = options.navigatePath;
    if (viewLoadFailed.get(viewKey(windowId, host.id)) === true) {
      void wc.loadURL(bundledUiEnabled ? bundledUiRouteUrl(navPath) : host.url + navPath);
    } else if (wc.isLoadingMainFrame()) {
      wc.once("did-finish-load", () => {
        if (!wc.isDestroyed()) wc.send("hosts:navigate", { path: navPath });
      });
    } else {
      wc.send("hosts:navigate", { path: navPath });
    }
  }
  if (!created && options?.openSettingsTab !== undefined && !entry.handle.webContents.isDestroyed()) {
    const wc = entry.handle.webContents;
    const tab = options.openSettingsTab;
    if (wc.isLoadingMainFrame()) {
      wc.once("did-finish-load", () => {
        if (!wc.isDestroyed()) wc.send("hosts:open-settings", { tab });
      });
    } else {
      wc.send("hosts:open-settings", { tab });
    }
  }
}

/**
 * Destroy a host's views across ALL windows (host removed). Each window left
 * showing the removed host falls to the first remaining host or welcome
 * (the window-registry's hostRemovedFallback decision on the post-removal
 * list). lastPath capture for the removed host is unnecessary — the store
 * entry dies with the views.
 */
function destroyHostViews(hostId: string): void {
  const displayedByWindow = new Map(
    [...windows.keys()].map((windowId) => [
      windowId,
      activeHostForWindow(views, windowId) === hostId,
    ]),
  );
  // A removed host's popout windows CLOSE — a popout is pinned to its host
  // and never degrades to welcome or another host. (Their guests die with
  // them below via the window teardown; the opener-side return move finds no
  // surviving host attachment and destroys as usual.)
  for (const [windowId, record] of popouts) {
    if (record.hostId !== hostId) continue;
    const win = windows.get(windowId);
    if (win && !win.isDestroyed()) win.close();
  }
  // The host's guests die first, in EVERY window, before the host views close.
  const { state: afterGuests, removed: guests } = removeHostWebViewsEverywhere(webViews, hostId);
  webViews = afterGuests;
  for (const guest of guests) destroyWebView(guest);
  const { state, removed } = removeHostViews(views, hostId);
  views = state;
  for (const entry of removed) {
    const win = windows.get(entry.windowId);
    if (win && !win.isDestroyed()) win.contentView.removeChildView(entry.handle);
    stopLoadGraceRetry(entry.windowId, entry.hostId);
    stopRecoverHealthPoll(entry.windowId, entry.hostId);
    viewLoadFailed.delete(viewKey(entry.windowId, entry.hostId));
    viewHasLoaded.delete(viewKey(entry.windowId, entry.hostId));
    rawAccentReported.delete(viewKey(entry.windowId, entry.hostId));
    loadPendingSince.delete(viewKey(entry.windowId, entry.hostId));
    if (!entry.handle.webContents.isDestroyed()) entry.handle.webContents.close();
  }
  // Per-window fallback: first remaining host, or welcome when none remain.
  const listAfter = loadHosts(userDataDir());
  for (const win of windows.values()) {
    if (win.isDestroyed()) continue;
    const fallback = hostRemovedFallback(
      listAfter,
      hostId,
      displayedByWindow.get(win.id) === true ? hostId : activeHostForWindow(views, win.id),
    );
    if (fallback.kind === "host") attachHostView(win, fallback.host);
    else if (fallback.kind === "welcome") showWelcome(win);
  }
  repaintBadge();
}

/**
 * Window teardown: drop every view of ONE window (lastPath was captured on
 * 'close'). Views are window-scoped — a macOS dock-reopen recreates them
 * lazily from the captured routes.
 */
function destroyWindowViews(windowId: number): void {
  // The window's guests die with it — the window is closing, so detach is
  // skipped inside destroyWebView and the webContents are closed.
  const { state: afterGuests, removed: guests } = removeWindowWebViews(webViews, windowId);
  webViews = afterGuests;
  for (const guest of guests) destroyWebView(guest);
  const { state, removed } = removeWindowViews(views, windowId);
  views = state;
  destroyConnectingOverlay(windowId);
  for (const entry of removed) {
    stopLoadGraceRetry(entry.windowId, entry.hostId);
    stopRecoverHealthPoll(entry.windowId, entry.hostId);
    viewLoadFailed.delete(viewKey(entry.windowId, entry.hostId));
    viewHasLoaded.delete(viewKey(entry.windowId, entry.hostId));
    rawAccentReported.delete(viewKey(entry.windowId, entry.hostId));
    if (!entry.handle.webContents.isDestroyed()) entry.handle.webContents.close();
  }
}

/**
 * Last relayed chrome state per guest webContents id, re-reported to the new
 * frame on adoption: a parked guest emits no relay events (it is off the
 * mounted set), so its title/favicon would otherwise be lost to a remounting
 * frame until the next page event. Keyed by the guest's own webContents id —
 * stable across park/adopt.
 */
const guestChrome = new Map<number, { title: string; favicons: string[] }>();
const guestLoading = new Map<number, GuestLoading>();

function recordGuestChrome(
  webContentsId: number,
  patch: { title?: string; favicons?: string[] },
): void {
  const prev = guestChrome.get(webContentsId) ?? { title: "", favicons: [] };
  guestChrome.set(webContentsId, { ...prev, ...patch });
}

/**
 * Relay one guest event to the OWNING host webContents on the single
 * `web:event` channel, demuxed SPA-side by `tabKey`. Skipped silently when
 * the host webContents is gone (a destroyed host's late guest event relays
 * nowhere).
 */
function wireGuestRelay(contents: WebContents): void {
  const relay = (kind: string, extra: Record<string, unknown> = {}): void => {
    // Only the registry's CURRENT entry for this guest may speak. Teardown
    // unregisters before `webContents.close()`, and a closing renderer still
    // emits did-stop-loading / did-fail-load / navigation events — with no
    // identity check a replacement guest created under the same tabKey
    // (web:create's replace-on-collision) would receive the dead guest's late
    // events as its own. The lookup keys on the guest's own webContents id —
    // stable across park/adopt — so an adopted guest relays under its NEW
    // tabKey to its NEW host webContents, and a parked guest (off the mounted
    // set) relays nothing.
    const current = findWebViewByContents(webViews, contents.id);
    if (!current) return;
    const host = webContents.fromId(current.hostContentsId);
    if (!host || host.isDestroyed()) return;
    host.send("web:event", { tabKey: current.tabKey, kind, ...extra });
  };
  contents.on("page-title-updated", (_event, title) => {
    recordGuestChrome(contents.id, { title });
    relay("title", { title });
  });
  contents.on("page-favicon-updated", (_event, favicons) => {
    recordGuestChrome(contents.id, { favicons });
    relay("favicon", { favicons });
  });
  const updateLoading = (event: Parameters<typeof nextGuestLoading>[1]): void => {
    const previous = guestLoading.get(contents.id) ?? "idle";
    const next = nextGuestLoading(previous, event);
    if (next === "idle") guestLoading.delete(contents.id);
    else guestLoading.set(contents.id, next);
    const loading = guestLoadingForRelay(next);
    if (loading !== guestLoadingForRelay(previous)) relay("loading", { loading });
  };
  contents.on("did-start-loading", () =>
    updateLoading({ kind: "start", isLoadingMainFrame: contents.isLoadingMainFrame() }),
  );
  contents.on("did-start-navigation", (details) =>
    updateLoading({ kind: "navigate", isSameDocument: details.isSameDocument }),
  );
  contents.on("did-stop-loading", () => updateLoading({ kind: "stop" }));
  // Subframe and superseded-navigation (ERR_ABORTED) failures are not relayed
  // — the nextLoadFailed rule: only a real main-frame failure is news.
  contents.on("did-fail-load", (_event, errorCode, description, url, isMainFrame) => {
    if (!isMainFrame || errorCode === ERR_ABORTED) return;
    relay("failed", { code: errorCode, description, url });
  });
  const relayUrl = (url: string, httpStatus?: number): void =>
    relay("url", {
      url,
      canGoBack: contents.navigationHistory.canGoBack(),
      canGoForward: contents.navigationHistory.canGoForward(),
      ...(httpStatus !== undefined ? { httpStatus } : {}),
    });
  // did-navigate carries the commit's HTTP status (the dead-port signal — the
  // rk reverse proxy answers 502 when nothing listens); did-navigate-in-page
  // has no response code and omits the field.
  contents.on("did-navigate", (_event, url, httpResponseCode) => relayUrl(url, httpResponseCode));
  contents.on("did-navigate-in-page", (_event, url) => relayUrl(url));
  contents.on("focus", () => relay("focus"));
  // Match ordinals for the SPA's find bar — Chromium's activeMatchOrdinal is
  // 1-based; the 0-based mapping is the engine's.
  contents.on("found-in-page", (_event, result) =>
    relay("find", {
      active: result.activeMatchOrdinal,
      total: result.matches,
      final: result.finalUpdate,
    }),
  );
  // Chord reclaim: the guest's keydowns never reach the SPA document, so the
  // SPA enumerates its reclaim predicate into a per-guest table (web:chords)
  // and main matches here. A match is preventDefaulted (the page never sees
  // it), hops OS focus to the host webContents — on every matched chord,
  // Escape included, so the re-dispatched chord's result (a palette input, a
  // find bar) is usable; a `keepFocus` spec (the web keyboard-capture toggle)
  // skips the hop so the user keeps typing in the page — and relays for the
  // SPA to re-dispatch on its document. The registry-current re-check is the relay()'s identity rule:
  // a closing guest's late input must not speak for its replacement.
  contents.on("before-input-event", (event, input) => {
    const current = findWebViewByContents(webViews, contents.id);
    if (!current) return;
    const spec = findChord(input, current.chords);
    if (!spec) return;
    event.preventDefault();
    if (!spec.keepFocus) webContents.fromId(current.hostContentsId)?.focus();
    relay("chord", {
      key: input.key,
      code: input.code,
      ctrlKey: input.control,
      metaKey: input.meta,
      shiftKey: input.shift,
      altKey: input.alt,
    });
  });
  // Relayed as a direction, NEVER applied here — the SPA's zoom buckets own
  // the factor and send it back.
  contents.on("zoom-changed", (_event, direction) => relay("zoom", { direction }));
}

/**
 * Create + wire a guest for one (host view, tabKey). The guest is a SIBLING
 * of the host view on the window's contentView — a child of the host view
 * never paints (Electron 43 / Linux). Adding after the host is attached lands
 * the guest above it; the attach seam (hostAttachPlan in attachHostView)
 * re-raises it on every host switch. The URL arrives http(s)-validated by the
 * `web:create` handler (a main-initiated loadURL bypasses will-navigate), and
 * the handler has already awaited `ensureHostProxy(viewHost)` — the guest's
 * per-host session proxy config is settled before this first loadURL.
 */
function createWebView(
  win: BrowserWindow,
  host: ViewEntry<WebContentsView>,
  viewHost: ViewHost,
  tabKey: string,
  url: string,
  identity: string | null,
): void {
  const view = new WebContentsView({ webPreferences: guestWebPreferences(viewHost) });
  view.setBackgroundColor(GUEST_BACKGROUND);
  view.setBorderRadius(GUEST_BORDER_RADIUS_PX);
  win.contentView.addChildView(view);
  // A guest created by a DETACHED host's still-live SPA starts hidden —
  // showing it would paint over whatever host is actually displayed. The
  // attach plan shows it (at its recorded bounds) when that host returns.
  view.setVisible(activeHostForWindow(views, win.id) === host.hostId);
  webViews = addWebView(webViews, {
    windowId: win.id,
    hostId: host.hostId,
    hostContentsId: host.webContentsId,
    tabKey,
    handle: view,
    webContentsId: view.webContents.id,
    identity,
  });
  wireGuestRelay(view.webContents);
  void view.webContents.loadURL(url);
}

/**
 * Adopt a parked guest for a remounting frame (the registry rebind already
 * happened in the `web:create` handler): re-raise it above the host view
 * (re-adding an existing child raises it), restore the recorded bounds +
 * SPA-requested visibility under the painting gate, re-apply the recorded
 * zoom factor, and re-report the current chrome state — title, favicon,
 * url with history flags, loading — to the NEW frame over the same
 * `web:event` shapes wireGuestRelay relays, so the chrome is right without
 * waiting for a navigation event. The chord table needs no re-send: it lives
 * on the registry entry the before-input-event matcher reads.
 */
function adoptWebView(win: BrowserWindow, entry: WebViewEntry<WebContentsView>): void {
  win.contentView.addChildView(entry.handle);
  const host = webContents.fromId(entry.hostContentsId);
  if (entry.visible && isGuestHostAttached(entry) && host && !host.isDestroyed()) {
    entry.handle.setBounds(guestBoundsInDip(entry.bounds, host.getZoomFactor()));
    entry.handle.setVisible(true);
  } else {
    entry.handle.setVisible(false);
  }
  const contents = entry.handle.webContents;
  contents.setZoomFactor(entry.zoomFactor);
  if (!host || host.isDestroyed()) return;
  const send = (kind: string, extra: Record<string, unknown>): void => {
    host.send("web:event", { tabKey: entry.tabKey, kind, ...extra });
  };
  const chrome = guestChrome.get(entry.webContentsId);
  send("title", { title: chrome?.title ?? contents.getTitle() });
  send("favicon", { favicons: chrome?.favicons ?? [] });
  send("url", {
    url: contents.getURL(),
    canGoBack: contents.navigationHistory.canGoBack(),
    canGoForward: contents.navigationHistory.canGoForward(),
  });
  send("loading", { loading: guestLoadingForRelay(guestLoading.get(entry.webContentsId) ?? "idle") });
}

/** The guest's owning host is the one attached in its window. Painting a
 *  guest (show, bounds) is gated on this: a detached host's SPA stays alive
 *  and may still drive its guests, but must never paint over the displayed
 *  host — its requests are recorded and the attach plan applies them. */
function isGuestHostAttached(entry: WebViewEntry<WebContentsView>): boolean {
  return activeHostForWindow(views, entry.windowId) === entry.hostId;
}

/** Update visible guest bounds before their host renderers can report a new CSS layout. */
function reapplyGuestBoundsAfterZoom(): void {
  for (const guest of webViews.entries) {
    if (!guest.visible || !isGuestHostAttached(guest)) continue;
    const host = webContents.fromId(guest.hostContentsId);
    if (!host || host.isDestroyed()) continue;
    guest.handle.setBounds(guestBoundsInDip(guest.bounds, host.getZoomFactor()));
  }
}

function changeAppZoom(change: number | "reset"): void {
  const requested = change === "reset" ? DEFAULT_ZOOM_LEVEL : appZoomLevel + change;
  const previous = appZoomLevel;
  try {
    appZoomLevel = setZoomLevelPref(userDataDir(), requested).view.zoomLevel;
  } catch (error) {
    console.error("could not save desktop zoom", error);
    return;
  }
  for (const { handle } of views.entries) {
    const contents = handle.webContents;
    if (!contents.isDestroyed()) contents.setZoomLevel(appZoomLevel);
  }
  for (const win of windows.values()) {
    if (!win.isDestroyed()) win.webContents.setZoomLevel(appZoomLevel);
  }
  reapplyGuestBoundsAfterZoom();
  if (appZoomLevel !== previous) broadcastToHostViews("view:zoom-changed", appZoomLevel);
}

/**
 * Destroy one guest: unregister, detach from its window when the window is
 * alive (tolerating a view already off the tree), and close its webContents
 * (never twice). Callers: `web:destroy`, `web:park`'s identity-less fallback
 * and LRU evictees, the host webContents `did-navigate` seam in
 * createHostView, destroyHostViews, destroyWindowViews. The scoped-removal
 * callers pass already-unregistered entries (parked ones included) — the
 * removeWebView re-removal is a no-op for them.
 */
function destroyWebView(entry: WebViewEntry<WebContentsView>): void {
  const { state } = removeWebView(webViews, entry.hostContentsId, entry.tabKey);
  webViews = state;
  guestChrome.delete(entry.webContentsId);
  guestLoading.delete(entry.webContentsId);
  const win = windows.get(entry.windowId);
  if (win && !win.isDestroyed()) {
    try {
      win.contentView.removeChildView(entry.handle);
    } catch {
      // The view may already be off the tree (host detach raced a destroy).
    }
  }
  if (!entry.handle.webContents.isDestroyed()) entry.handle.webContents.close();
}

// ─── Live renderer broadcasts ───────────────────────────────────────────────
//
// The strip's squares are always visible, so their projection (order, names,
// colors, waiting dots, nameplate preview fields) must stay current without
// the SPA polling. Main pushes payload-free `servers:changed` pings to every
// host view in every window; the SPA refetches `servers:list` on each. Pings
// coalesce — a burst of store writes and registry reports sends one.

/** Coalescing window for `servers:changed` pings. */
const SERVERS_CHANGED_COALESCE_MS = 50;

let serversChangedTimer: ReturnType<typeof setTimeout> | null = null;

/** Send a channel to every live host view (every window, attached or not —
 *  a detached view's SPA keeps running and must stay current). */
function broadcastToHostViews(channel: string, payload?: unknown): void {
  for (const entry of views.entries) {
    const contents = entry.handle.webContents;
    if (!contents.isDestroyed()) contents.send(channel, payload);
  }
}

function notifyServersChanged(): void {
  invalidateHostsCache();
  if (serversChangedTimer !== null) return;
  serversChangedTimer = setTimeout(() => {
    serversChangedTimer = null;
    broadcastToHostViews("servers:changed");
    for (const win of windows.values()) {
      if (win.isDestroyed() || win.webContents.isDestroyed()) continue;
      if (win.webContents.getURL().startsWith(WELCOME_URL)) {
        win.webContents.send("servers:changed");
      }
    }
  }, SERVERS_CHANGED_COALESCE_MS);
}

// ─── Menu ───────────────────────────────────────────────────────────────────

/**
 * Switch ONE window to a host — attach the host's view in that window and
 * rebuild the menu. The ONE switch path, shared by the Hosts menu radio
 * (focused window), the `servers:switch` IPC handler (sender's window), and
 * the local-connect/remote-connect/add tails (their invoking window). The
 * store's `activeId` is NOT written here — it is the cosmetic last-focused
 * record, written by window focus and by switches in the FOCUSED window
 * (this seam's focus-tracking call at the end). Never a loadURL on an
 * existing view: a warm switch is an instant detach/attach flip that keeps
 * live renderer state (WS/SSE connections, xterm scrollback, scroll
 * position).
 */
function switchToHost(
  win: BrowserWindow,
  id: string,
  options?: { settingsTab?: string },
): IpcResult {
  // A popout is pinned to the host its route belongs to — host-switch paths
  // (the menu radio on a focused popout, `servers:switch` from a popout's
  // renderer) are refused, never re-home it.
  if (popouts.has(win.id)) return { ok: false, error: "Popout window" };
  const list = loadHosts(userDataDir());
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return { ok: false, error: "Unknown host" };
  attachHostView(
    win,
    entry,
    undefined,
    options?.settingsTab !== undefined ? { openSettingsTab: options.settingsTab } : undefined,
  );
  if (focusedWindow()?.id === win.id) trackActiveId(id);
  rebuildMenu();
  return { ok: true };
}

/**
 * Switch to `hostId` and navigate to a validated relative SPA `path` without
 * reloading warm healthy views. Pinned popout windows stay pinned and route
 * the jump to the most recently focused main window.
 */
function openHostPath(
  sourceWin: BrowserWindow | null,
  hostId: string,
  rawPath: string,
): IpcResult {
  const path = validateOpenPath(rawPath);
  if (!path) return { ok: false, error: "Invalid request" };
  const list = loadHosts(userDataDir());
  const entry = list.hosts.find((h) => h.id === hostId);
  if (!entry) return { ok: false, error: "Unknown host" };

  let targetWin = sourceWin && !sourceWin.isDestroyed() ? sourceWin : null;
  const reroutedFromPopout = targetWin !== null && popouts.has(targetWin.id);
  if (targetWin === null || reroutedFromPopout) {
    targetWin = mostRecentMainWindow();
    if (!targetWin) return { ok: false, error: "No main window" };
  }

  attachHostView(targetWin, entry, undefined, { navigatePath: path });
  if (reroutedFromPopout || targetWin !== sourceWin) {
    if (targetWin.isMinimized()) targetWin.restore();
    targetWin.focus();
  }
  if (focusedWindow()?.id === targetWin.id || reroutedFromPopout) {
    trackActiveId(hostId);
  }
  rebuildMenu();
  return { ok: true };
}

/**
 * Route a canonical tab URL click/navigation from a non-guest host view
 * internally when its origin matches a registered host.
 */
function tryRouteCanonicalTabDeeplink(
  contents: WebContents,
  url: string,
  source: "window-open" | "navigate" = "navigate",
): boolean {
  if (isGuestContents(webViews, contents.id)) return false;
  const hostView = findViewByWebContentsId(views, contents.id);
  if (!hostView) return false;
  reconcileHostsYaml();
  const list = loadHosts(userDataDir());
  const sourceWin = windows.get(hostView.windowId) ?? null;

  const tabMatch = resolveHostTabDeeplink(url, list);
  if (tabMatch) {
    return openHostPath(sourceWin, tabMatch.hostId, tabMatch.path).ok;
  }

  const deepOutcome = resolveDeepLinkOutcome(url, list);
  if (!deepOutcome.ok) {
    if (/^grid:/i.test(url.trim())) {
      emitDeepLinkError(sourceWin, deepOutcome);
      return true;
    }
    return false;
  }
  // In legacy viewer mode, same-host http(s) navigation is already allowed by
  // isAllowedNavigation(url) and used by direct page.goto/reload flows; route
  // bundled-mode canonical links, grid:// links, cross-host jumps, and
  // window.open() intents via openHostPath.
  if (
    source === "window-open" ||
    bundledUiEnabled ||
    /^grid:/i.test(url.trim()) ||
    deepOutcome.hostId !== hostView.hostId
  ) {
    return openHostPath(sourceWin, deepOutcome.hostId, deepOutcome.route).ok;
  }
  return false;
}

/**
 * Reachability-gated `*.ts.net -> *.ts.net` auto-switch: probes
 * `GET <canonicalUrl>/api/health` first and, on 200 OK, updates `url` +
 * `canonicalUrl` in `hosts.yaml` and `hosts.json` in place without yanking
 * any live `WebContentsView` mid-session.
 */
async function tryAutoSwitchHostUrl(
  hostId: string,
  reportedCanonicalUrl: string,
): Promise<{ switched: boolean; url: string; previousUrl?: string }> {
  const initial = loadHosts(userDataDir()).hosts.find((h) => h.id === hostId);
  if (!initial || !canAutoSwitchHostUrl(initial, reportedCanonicalUrl)) {
    return { switched: false, url: initial?.url ?? "" };
  }
  const normCanon = normalizeOrigin(reportedCanonicalUrl);
  if (!normCanon.ok) {
    return { switched: false, url: initial.url };
  }
  const probe = await pingServer(normCanon.origin, HEALTH_TIMEOUT_MS);
  if (!probe.ok) {
    return { switched: false, url: initial.url };
  }
  const latest = loadHosts(userDataDir()).hosts.find((h) => h.id === hostId);
  if (!latest || !canAutoSwitchHostUrl(latest, normCanon.origin)) {
    return { switched: false, url: latest?.url ?? initial.url };
  }
  const migrated = migrateHostUrl(
    userDataDir(),
    latest.id,
    normCanon.origin,
    resolveHostsYamlPath(),
    probe.canonicalUrl ?? normCanon.origin,
    probe.hostId,
  );
  if (!migrated.ok || !migrated.changed) {
    return { switched: false, url: latest.url };
  }
  invalidateHostsCache();
  lastSyncedHostsList = migrated.list;
  if (migrated.host.id !== latest.id) {
    rekeyLiveHostState(latest.id, migrated.host.id);
  }
  if (!views.entries.some((e) => e.hostId === migrated.host.id)) {
    hostProxyStates.delete(migrated.host.id);
    closeHostProxyListener(migrated.host.id);
  }
  if (bundledUiEnabled) {
    notifyBoundHostBindingChanged(migrated.host.id);
  }
  rebuildMenu();
  return { switched: true, url: migrated.host.url, previousUrl: latest.url };
}

const pendingTailscaleRenames = new Map<string, AbortController>();

function cancelTailscaleRenameWatcher(hostId: string): void {
  const existing = pendingTailscaleRenames.get(hostId);
  if (!existing) return;
  pendingTailscaleRenames.delete(hostId);
  existing.abort();
}

function startTailscaleRenameHandoff(hostId: string, expectedOrigin: string): void {
  cancelTailscaleRenameWatcher(hostId);
  const controller = new AbortController();
  pendingTailscaleRenames.set(hostId, controller);

  void (async () => {
    try {
      let probedHostId: string | undefined;
      const outcome = await runTailscaleRenamePoll({
        signal: controller.signal,
        probe: async () => {
          if (controller.signal.aborted) return { ok: false };
          const ping = await pingServer(expectedOrigin, HEALTH_TIMEOUT_MS);
          if (ping.ok) {
            probedHostId = ping.hostId;
            return { ok: true, canonicalUrl: ping.canonicalUrl };
          }
          return { ok: false };
        },
      });
      if (!outcome.ok || controller.signal.aborted) return;

      const existing = loadHosts(userDataDir(), resolveHostsYamlPath()).hosts.find(
        (h) => h.id === hostId,
      );
      if (!existing || !shouldStartTailscaleRenameHandoff(existing, expectedOrigin)) return;
      const previousUrl = existing.url;

      const migrated = migrateHostUrl(
        userDataDir(),
        hostId,
        expectedOrigin,
        resolveHostsYamlPath(),
        outcome.canonicalUrl ?? expectedOrigin,
        probedHostId,
      );
      if (!migrated.ok) return;
      invalidateHostsCache();
      lastSyncedHostsList = migrated.list;

      hostProxyStates.delete(hostId);
      closeHostProxyListener(hostId);
      const { state: afterGuests, removed: guests } = removeHostWebViewsEverywhere(
        webViews,
        hostId,
      );
      webViews = afterGuests;
      for (const guest of guests) destroyWebView(guest);

      rebuildMenu();

      for (const entry of [...views.entries]) {
        if (entry.hostId !== hostId) continue;
        const wc = entry.handle.webContents;
        if (wc.isDestroyed()) continue;
        let route = migrated.host.lastPath ?? "";
        const curUrl = wc.getURL();
        if (curUrl && !isRecoverUrl(curUrl)) {
          try {
            const parsedUrl = new URL(curUrl);
            if (
              (bundledUiEnabled && isBundledUiOrigin(curUrl)) ||
              parsedUrl.origin === previousUrl ||
              parsedUrl.origin === migrated.host.url
            ) {
              route = parsedUrl.pathname + parsedUrl.search;
            }
          } catch {
            // fall back to stored lastPath
          }
        }
        stopLoadGraceRetry(entry.windowId, entry.hostId);
        stopRecoverHealthPoll(entry.windowId, entry.hostId);
        viewLoadFailed.delete(viewKey(entry.windowId, entry.hostId));
        if (bundledUiEnabled) {
          void wc.loadURL(bundledUiRouteUrl(route || "/"));
          wc.send("host:binding-changed", {
            hostId,
            origin: migrated.host.url,
            canonicalUrl: migrated.host.canonicalUrl,
          });
        } else {
          void wc.loadURL(migrated.host.url + route);
        }
        const win = windows.get(entry.windowId);
        if (win && !win.isDestroyed() && activeHostForWindow(views, win.id) === hostId) {
          setWindowTitle(win);
          syncConnectingOverlay(win);
        }
      }
    } finally {
      if (pendingTailscaleRenames.get(hostId) === controller) {
        pendingTailscaleRenames.delete(hostId);
      }
    }
  })();
}

/**
 * Navigate to the welcome page in add mode — the ONE add-host entry path,
 * shared by the Hosts menu's `Add Host…` item and the `servers:add` IPC
 * handler (the SPA dropdown's `+ Add Host…` footer). The outgoing view stays
 * alive (welcome only detaches it) — lastPath capture happens at window
 * close / view destroy, not here.
 */
function openAddHost(win: BrowserWindow): IpcResult {
  if (win.isDestroyed()) return { ok: false, error: "No window" };
  showWelcome(win, { mode: "add" });
  return { ok: true };
}

function rebuildMenu(): void {
  // Every store mutation rebuilds the menu, so this is the one seam that
  // also tells the strips their projection changed.
  notifyServersChanged();
  const list = loadHosts(userDataDir());
  const focused = focusedWindow();
  const focusedHostId = focused ? activeHostForWindow(views, focused.id) : null;
  const windowEntries: WindowMenuEntry[] = windowListItems(
    [...windows.values()].map((win) => ({
      windowId: win.id,
      title: titleForWindow(win),
      focused: focused?.id === win.id,
    })),
  ).map((item) => ({ windowId: item.windowId, title: item.label, focused: item.focused }));
  const callbacks: MenuCallbacks = {
    onZoom: changeAppZoom,
    onSwitchHost: (id) => {
      const win = focusedWindow();
      if (win) switchToHost(win, id);
    },
    onCycleHost: (direction) => {
      const win = focusedWindow();
      if (!win) return;
      const target = adjacentHostId(
        loadHosts(userDataDir()).hosts.map((h) => h.id),
        activeHostForWindow(views, win.id),
        direction,
      );
      if (target) switchToHost(win, target);
    },
    onAddHost: () => {
      const win = focusedWindow();
      if (win) openAddHost(win);
    },
    onOpenLink: () => {
      const win = focusedWindow();
      if (!win || win.isDestroyed()) return;
      const current = activeView(views, win.id);
      const targetWc =
        current && !current.handle.webContents.isDestroyed()
          ? current.handle.webContents
          : win.webContents;
      if (targetWc && !targetWc.isDestroyed()) {
        targetWc.send("deeplink:prompt-open");
      }
    },
    onRemoveHost: (id) => {
      void confirmAndRemoveHost(id);
    },
    onNewWindow: () => {
      openDuplicateWindow(focusedWindow());
    },
    onFocusWindow: (windowId) => {
      windows.get(windowId)?.focus();
    },
    onDaemonStart: () => {
      void (async () => {
        const win = focusedWindow();
        if (!win) return;
        const result = await startAndConnectLocal(win);
        if (!result.ok) dialog.showErrorBox("Local Daemon", result.error);
      })();
    },
    onDaemonRestart: () => {
      void (async () => {
        const win = focusedWindow();
        if (!win) return;
        const result = await restartAndConnectLocal(win, false);
        if (!result.ok) dialog.showErrorBox("Local Daemon", result.error);
      })();
    },
    onDaemonRestartFull: () => {
      void (async () => {
        const win = focusedWindow();
        if (!win) return;
        const result = await restartAndConnectLocal(win, true);
        if (!result.ok) dialog.showErrorBox("Local Daemon", result.error);
      })();
    },
    onDaemonStop: () => {
      void (async () => {
        const result = await confirmAndStopDaemon();
        if (!result.ok) dialog.showErrorBox("Local Daemon", result.error);
      })();
    },
    onRestartToUpdate: () => {
      restartToUpdate();
    },
  };
  Menu.setApplicationMenu(
    buildMenu(
      list.hosts,
      focusedHostId,
      windowEntries,
      callbacks,
      daemonMenuInfo,
      updateMenuInfo,
      PRODUCT_NAME,
    ),
  );
}

/**
 * The removal tail shared by both confirmed paths: store removal, view
 * teardown across ALL windows, menu rebuild, and the per-window fallback
 * (inside destroyHostViews). Confirmation is the caller's job — the native
 * menu confirms with the OS dialog below, and the SPA dropdown confirms with
 * its own themed dialog before invoking `servers:remove-confirmed`. An
 * unknown id is the store's no-op convention.
 */
function removeHostEverywhere(id: string): void {
  const list = loadHosts(userDataDir(), resolveHostsYamlPath());
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return;
  cancelTailscaleRenameWatcher(id);
  hostAuthTokens.delete(id);
  hostTransportStates.delete(id);
  const next = removeHost(userDataDir(), id, resolveHostsYamlPath());
  invalidateHostsCache();
  lastSyncedHostsList = next;
  closeHostProxyListener(id); // the loopback listener dies with its host entry
  destroyHostViews(id); // the views die with their host entry — in every window
  rebuildMenu();
}

/**
 * Native-dialog removal. `parent` is the IPC sender's window for
 * `servers:remove`; the native menu omits it and parents on the focused
 * window.
 */
async function confirmAndRemoveHost(id: string, parent?: BrowserWindow | null): Promise<void> {
  const win = parent ?? focusedWindow() ?? [...windows.values()][0];
  if (!win) return;
  const list = loadHosts(userDataDir());
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return;

  const { response } = await dialog.showMessageBox(win, {
    type: "warning",
    buttons: ["Remove", "Cancel"],
    defaultId: 1,
    cancelId: 1,
    message: `Remove "${entry.name}"?`,
    detail: entry.url,
  });
  if (response !== 0) return;

  removeHostEverywhere(id);
}

// ─── Health ping (main process — renderer stays sandboxed) ────────────────

interface ParsedHealth {
  hostId?: string;
  hostname: string;
  instanceName?: string;
  canonicalUrl?: string;
  instanceColor?: string;
  version?: string;
  os?: string;
  api?: HealthApiVersion;
}

function parseHealthBody(body: unknown): ParsedHealth | null {
  if (typeof body !== "object" || body === null) return null;
  if (!("status" in body) || body.status !== "ok") return null;
  const hostObj =
    "host" in body && typeof body.host === "object" && body.host !== null
      ? (body.host as Record<string, unknown>)
      : null;

  const rawHostname =
    "hostname" in body && typeof body.hostname === "string"
      ? body.hostname
      : hostObj && typeof hostObj.hostname === "string"
        ? hostObj.hostname
        : "";
  const out: ParsedHealth = { hostname: rawHostname };

  const rawHostId =
    "host_id" in body && typeof body.host_id === "string"
      ? body.host_id
      : hostObj && typeof hostObj.id === "string"
        ? hostObj.id
        : undefined;
  if (rawHostId && isValidHostId(rawHostId)) {
    out.hostId = rawHostId;
  }

  const rawInstanceName =
    "instanceName" in body && typeof body.instanceName === "string"
      ? body.instanceName
      : hostObj && typeof hostObj.instanceName === "string"
        ? hostObj.instanceName
        : undefined;
  if (rawInstanceName !== undefined) {
    const trimmed = rawInstanceName.trim();
    if (trimmed !== "") out.instanceName = trimmed;
  }

  const rawCanonical =
    "canonicalUrl" in body && typeof body.canonicalUrl === "string"
      ? body.canonicalUrl
      : "canonical_url" in body && typeof body.canonical_url === "string"
        ? body.canonical_url
        : hostObj && typeof hostObj.canonicalUrl === "string"
          ? hostObj.canonicalUrl
          : hostObj && typeof hostObj.canonical_url === "string"
            ? hostObj.canonical_url
            : undefined;
  if (rawCanonical !== undefined) {
    const norm = normalizeStrictOrigin(rawCanonical);
    if (norm.ok) out.canonicalUrl = norm.origin;
  }

  const rawColor =
    "instanceColor" in body && typeof body.instanceColor === "string"
      ? body.instanceColor
      : hostObj && typeof hostObj.instanceColor === "string"
        ? hostObj.instanceColor
        : undefined;
  if (rawColor !== undefined && isValidInstanceColor(rawColor)) {
    out.instanceColor = rawColor.trim();
  }

  if ("version" in body && typeof body.version === "string" && body.version !== "") {
    out.version = body.version;
  }
  const rawOs =
    "os" in body && typeof body.os === "string" && body.os !== ""
      ? body.os
      : hostObj && typeof hostObj.os === "string" && hostObj.os !== ""
        ? hostObj.os
        : undefined;
  if (rawOs !== undefined) {
    out.os = rawOs;
  }
  if ("api" in body && typeof body.api === "object" && body.api !== null) {
    const apiObj = body.api as Record<string, unknown>;
    const parsedApi: HealthApiVersion = {};
    if (typeof apiObj.current === "number") parsedApi.current = apiObj.current;
    if (typeof apiObj.min === "number") parsedApi.min = apiObj.min;
    if (typeof apiObj.max === "number") parsedApi.max = apiObj.max;
    if (typeof apiObj.header === "string") parsedApi.header = apiObj.header;
    out.api = parsedApi;
  }
  return out;
}

async function pingServer(
  origin: string,
  timeoutMs: number = HEALTH_TIMEOUT_MS,
  opts: { hostId?: string; allowTemporaryApproval?: boolean } = {},
): Promise<PingResult> {
  const startedAt = Date.now();
  const route = classifyHostRoute(origin, extraTailnetSuffix);
  let approvedForProbe = false;
  let approvalDesc: TransportDescriptor | null = null;
  let ses: Electron.Session;

  if (route === "tailnet") {
    const desc = activeTransportDescriptor ?? refreshDescriptorSync();
    if (desc !== null && activeTransportDescriptor === null) {
      activeTransportDescriptor = desc;
    }
    if (desc === null) {
      if (opts.hostId) {
        recordHostTransportState(opts.hostId, origin, {
          status: "local_unavailable",
          failureClass: "local_transport_unavailable",
          error: "Local Grid tailnet service is not running",
          lastErrorAt: Date.now(),
        });
      }
      return {
        ok: false,
        errorCode: "local_transport_unavailable",
        error: "Local Grid tailnet service is not running — start local gridd to reach tailnet hosts.",
      };
    }

    const list = getCachedHostsList();
    const matchedHost =
      (opts.hostId ? list.hosts.find((h) => h.id === opts.hostId) : null) ??
      findHostByIdentity(list, origin);

    if (matchedHost) {
      ses = hostSession(matchedHost.id);
      await ensureSessionProxyAndWarmAuth(ses, `${matchedHost.id}#0`, origin, {
        warmHealth: false,
      });
    } else {
      ses = tailnetProbeSession();
      const proxyCfg = tailnetSessionProxyConfig(origin, desc, extraTailnetSuffix);
      const id = descriptorIdentity(desc);
      if (tailnetProbeProxyIdentity !== id) {
        await ses.setProxy(proxyCfg);
        tailnetProbeProxyIdentity = id;
      }
      if (opts.allowTemporaryApproval !== false) {
        const approveReq = buildTransportApproveRequest(desc, origin, "health_verify", 30);
        if (approveReq) {
          const approveRes = await localLoopbackHttpJson({ ...approveReq, timeoutMs: 2500 });
          if (approveRes.ok) {
            approvedForProbe = true;
            approvalDesc = desc;
          }
        }
      }
    }
  } else {
    ses = opts.hostId ? hostSession(opts.hostId) : directProbeSession();
    if (opts.hostId) {
      await ensureSessionProxyAndWarmAuth(ses, `${opts.hostId}#0`, origin, { warmHealth: false });
    }
  }

  let statusCode: number;
  let bodyText: string;
  try {
    const res = await sessionNetRequest(ses, `${origin}/api/health`, {
      timeoutMs,
      descriptor: route === "tailnet" ? activeTransportDescriptor : null,
    });
    statusCode = res.statusCode;
    bodyText = res.bodyText;
  } catch (err) {
    const cert = classifyTlsCertificateError(err);
    if (cert.isCertError) {
      if (opts.hostId) {
        recordHostTransportState(opts.hostId, origin, {
          status: "cert_error",
          failureClass: "tls_certificate_error",
          error: cert.message,
          lastErrorAt: Date.now(),
        });
      }
      return {
        ok: false,
        certError: true,
        errorCode: cert.code ?? "ERR_CERT_INVALID",
        error: `TLS certificate verification failed for ${origin} (${cert.code ?? "CERT_ERROR"}): ${cert.message}`,
      };
    }
    const errText = err instanceof Error ? err.message : String(err);
    const classified = classifyHostProbeFailure(
      errText,
      route,
      activeTransportDescriptor !== null,
    );
    if (classified.isLocalFailure) {
      void syncTransportState({ forceStatusQuery: true, reason: "probe_error" });
    }
    if (opts.hostId) {
      recordHostTransportState(opts.hostId, origin, {
        status: classified.status,
        failureClass: classified.failureClass,
        error: errText,
        lastErrorAt: Date.now(),
      });
    }
    return {
      ok: false,
      errorCode: classified.failureClass,
      error:
        classified.isLocalFailure
          ? "Local Grid tailnet service is unavailable — check or restart local gridd."
          : `No response from ${origin} within ${Math.round(timeoutMs / 1000)}s`,
    };
  } finally {
    if (approvedForProbe && approvalDesc) {
      const revokeReq = buildTransportRevokeRequest(approvalDesc, origin);
      if (revokeReq) {
        void localLoopbackHttpJson({ ...revokeReq, timeoutMs: 1500 });
      }
    }
  }

  const latencyMs = Math.max(0, Date.now() - startedAt);
  if (statusCode === 426) {
    return {
      ok: false,
      versionIncompatible: true,
      errorCode: "incompatible_api_version",
      error: `HTTP 426 Upgrade Required from ${origin}/api/health`,
    };
  }
  if (statusCode < 200 || statusCode >= 300) {
    if (opts.hostId) {
      recordHostTransportState(opts.hostId, origin, {
        status: "disconnected",
        failureClass: "remote_peer_unreachable",
        error: `HTTP ${statusCode} from ${origin}/api/health`,
        lastErrorAt: Date.now(),
      });
    }
    return { ok: false, error: `HTTP ${statusCode} from ${origin}/api/health` };
  }
  let body: unknown;
  try {
    body = JSON.parse(bodyText);
  } catch {
    return { ok: false, error: `Health response was not JSON — is this a ${PRODUCT_NAME} server?` };
  }
  const health = parseHealthBody(body);
  if (!health) {
    return { ok: false, error: `Health response missing status "ok" — is this a ${PRODUCT_NAME} server?` };
  }
  const compat = checkServerApiCompatibility(health.api);
  if (!compat.ok) {
    return {
      ok: false,
      versionIncompatible: true,
      errorCode: "incompatible_api_version",
      error: compat.error,
    };
  }
  if (opts.hostId) {
    recordHostTransportState(opts.hostId, origin, {
      status: "connected",
      lastConnectedAt: Date.now(),
    });
  }
  return {
    ok: true,
    origin,
    ...(health.hostId !== undefined ? { hostId: health.hostId } : {}),
    hostname: health.hostname,
    ...(health.instanceName !== undefined ? { instanceName: health.instanceName } : {}),
    ...(health.canonicalUrl !== undefined ? { canonicalUrl: health.canonicalUrl } : {}),
    ...(health.instanceColor !== undefined ? { instanceColor: health.instanceColor } : {}),
    ...(health.version !== undefined ? { version: health.version } : {}),
    ...(health.os !== undefined ? { os: health.os } : {}),
    latencyMs,
  };
}

// ─── Local daemon control (explicit user-initiated actions only) ───────────
//
// Detection derives, never assumes: the local origin comes from `rk url`
// (config-derived), health is checked with the SAME `pingServer` probe the
// remote form uses, and a missing binary (ENOENT) is the not-installed state.
// Every subprocess call is execFile with an argument slice and a timeout —
// never a shell string (Constitution I applies to the Node side too).

const execFileAsync = promisify(execFile);

type RkRunResult =
  | { ok: true; stdout: string }
  | { ok: false; error: string; notInstalled: boolean };

/** Resolve the rk binary: fixed candidates first (GUI PATH trap), then PATH. */
function rkBinary(): string {
  return resolveRkBinary(
    rkCandidatePaths(process.platform, shllBin(), DESKTOP_PROFILE.cliBinaryCandidates),
    existsSync,
    DESKTOP_PROFILE.cliFallbackBinary,
  );
}

function hasLocalCli(): boolean {
  if (process.platform === "win32") return false;
  return hasLocalCliBinary(
    rkCandidatePaths(process.platform, shllBin(), DESKTOP_PROFILE.cliBinaryCandidates),
    process.env.PATH,
    DESKTOP_PROFILE.cliBinaryCandidates,
    existsSync,
    ":",
  );
}

function shllBin(): string | null {
  return shllBinDir(process.platform, process.env, homedir());
}

/** The spawn env for rk: this process's, with the toolkit and brew dirs on PATH. */
function rkEnv(): NodeJS.ProcessEnv {
  return { ...process.env, PATH: augmentPath(process.platform, process.env.PATH, shllBin()) };
}

function isEnoent(err: unknown): boolean {
  return typeof err === "object" && err !== null && "code" in err && err.code === "ENOENT";
}

async function runRk(args: string[], timeout: number): Promise<RkRunResult> {
  const binary = rkBinary();
  try {
    // The other half of the GUI PATH trap: resolving the rk BINARY via fixed
    // candidates is not enough — the spawned rk (and the tmux server tree
    // `rk daemon start` creates, which inherits this env wholesale) must also
    // find `tmux` on PATH, so the shll and brew bin dirs are added when missing.
    const { stdout } = await execFileAsync(binary, args, {
      timeout,
      env: rkEnv(),
    });
    return { ok: true, stdout };
  } catch (err) {
    return {
      ok: false,
      error: rkInvocationErrorMessage(
        err,
        args,
        timeout,
        binary,
        undefined,
        DESKTOP_PROFILE.cliDisplayName,
        PRODUCT_NAME,
      ),
      notInstalled: isEnoent(err),
    };
  }
}

/**
 * Args for a daemon start/restart. On macOS the installed rk's `--help` is
 * probed for `--via-launchd` first, so the daemon is born in a launchd
 * coalition rather than the app's; a failed probe falls back to the plain args.
 */
async function daemonActionRkArgs(action: "start" | "restart" | "restart-full"): Promise<string[]> {
  if (process.platform !== "darwin") return daemonActionArgs(action, process.platform, null);
  const verb = action === "start" ? "start" : "restart";
  const help = await runRk(["daemon", verb, "--help"], GRID_QUERY_TIMEOUT_MS);
  return daemonActionArgs(action, process.platform, help.ok ? help.stdout : null);
}

/** Session count for the running detail line — decoration, so any failure is null. */
async function fetchSessionCount(origin: string): Promise<number | null> {
  try {
    const res = await net.fetch(`${origin}/api/sessions`, {
      signal: AbortSignal.timeout(HEALTH_TIMEOUT_MS),
    });
    if (!res.ok) return null;
    return parseSessionCount(await res.json());
  } catch {
    return null;
  }
}

/**
 * Derive the local daemon state: `rk --version` (existence + version) →
 * `rk url` (config-derived origin) → health ping (running?) → session count.
 * Also feeds the menu's cached status (rebuilt only on change).
 */
async function probeDaemonStatus(): Promise<DaemonStatusResult> {
  const result = await probeDaemonStatusUncached();
  if (result.ok) updateDaemonMenu(result.status);
  return result;
}

async function probeDaemonStatusUncached(): Promise<DaemonStatusResult> {
  if (process.platform === "win32") return { ok: true, status: { installed: false, mode: "none" } };
  if (!hasLocalCli()) return { ok: true, status: { installed: false, mode: "none" } };
  const versionRun = await runRk(["--version"], GRID_QUERY_TIMEOUT_MS);
  if (!versionRun.ok) {
    if (versionRun.notInstalled) return { ok: true, status: { installed: false, mode: "none" } };
    return { ok: false, error: versionRun.error };
  }
  const version = parseRkVersion(versionRun.stdout);

  // Prefer OS-supervised gridd when registered, or when OS supervision is
  // supported and no legacy tmux daemon is running (works completely offline
  // when local gridd HTTP API is down).
  const supRun = await runRk(["daemon", "supervise", "status", "--json"], GRID_QUERY_TIMEOUT_MS);
  const supStatus = supRun.ok ? parseSuperviseStatus(supRun.stdout) : null;
  if (
    supStatus &&
    (supStatus.registered || (supStatus.supervisorSupported && !supStatus.legacyTmuxRunning))
  ) {
    let origin: string | null = null;
    if (supStatus.host && supStatus.port) {
      const hostNorm = supStatus.host === "0.0.0.0" || supStatus.host === "::" ? "127.0.0.1" : supStatus.host;
      const cand = normalizeOrigin(`http://${hostNorm}:${supStatus.port}`);
      if (cand.ok) origin = cand.origin;
    }
    if (!origin) {
      const urlRun = await runRk(["url"], GRID_QUERY_TIMEOUT_MS);
      if (urlRun.ok) {
        const norm = normalizeOrigin(urlRun.stdout.trim());
        if (norm.ok) origin = norm.origin;
      }
    }
    origin ??= `http://127.0.0.1:${DESKTOP_PROFILE.defaultPort}`;

    const ping = await pingServer(origin);
    if (!ping.ok) {
      const diag = await diagnoseSupervisedServer();
      // While a restart-looping gridd is between crashes the service manager can
      // call it running; the store verdict is the real cause, not a wedge.
      const state =
        unusableStoreError(diag) === null &&
        supStatus.registered && (supStatus.active === "running" || supStatus.active === "activating")
          ? "wedged"
          : "stopped";
      return {
        ok: true,
        status: {
          installed: true,
          mode: "supervised",
          supervisorRegistered: supStatus.registered,
          state,
          version,
          origin,
          ...(diag
            ? {
                classification: diag.classification,
                summary: diag.summary,
                ...(diag.recoveryHint ? { recoveryHint: diag.recoveryHint } : {}),
                enginesRunning: diag.enginesRunning,
              }
            : supStatus.classification
              ? { classification: supStatus.classification }
              : {}),
        },
      };
    }
    const sessions = await fetchSessionCount(origin);
    return {
      ok: true,
      status: {
        installed: true,
        mode: "supervised",
        supervisorRegistered: supStatus.registered,
        state: "running",
        version,
        origin,
        hostname: ping.hostname,
        sessions,
        classification: "healthy",
      },
    };
  }

  const urlRun = await runRk(["url"], GRID_QUERY_TIMEOUT_MS);
  if (!urlRun.ok) return { ok: false, error: urlRun.error };
  const normalized = normalizeOrigin(urlRun.stdout.trim());
  if (!normalized.ok) {
    return {
      ok: false,
      error: `${DESKTOP_PROFILE.cliDisplayName} url printed "${urlRun.stdout.trim()}" — not a valid URL`,
    };
  }
  const origin = normalized.origin;
  const ping = await pingServer(origin);
  if (!ping.ok) {
    const daemonRun = await runRk(["daemon", "status", "--json"], GRID_QUERY_TIMEOUT_MS);
    const state =
      daemonRun.ok && parseDaemonStatusRunning(daemonRun.stdout) === true
        ? "wedged"
        : "stopped";
    return { ok: true, status: { installed: true, mode: "legacy", state, version, origin } };
  }
  const sessions = await fetchSessionCount(origin);
  return {
    ok: true,
    status: {
      installed: true,
      mode: "legacy",
      state: "running",
      version,
      origin,
      hostname: ping.hostname,
      sessions,
    },
  };
}

/** Offline diagnosis of supervised gridd; null when the CLI cannot provide one. */
async function diagnoseSupervisedServer(): Promise<SuperviseDiagnoseReport | null> {
  const run = await runRk(["daemon", "supervise", "diagnose", "--json"], GRID_QUERY_TIMEOUT_MS);
  return run.ok ? parseSuperviseDiagnose(run.stdout) : null;
}

/**
 * Poll `/api/health` until it answers, the start-wait cap elapses, or (for
 * supervised gridd) its store turns out to be one it can never open.
 */
function waitForHealth(origin: string, supervised: boolean): Promise<PingResult> {
  return waitForServerStart<PingResult>({
    ping: () => pingServer(origin),
    diagnose: supervised ? diagnoseSupervisedServer : async () => null,
    delay,
    now: Date.now,
    pollMs: DAEMON_START_POLL_MS,
    timeoutMs: DAEMON_START_WAIT_MS,
    timeoutError: `Daemon started but ${origin} did not answer within ${DAEMON_START_WAIT_MS / 1000}s`,
  });
}

/**
 * Activate-or-add the local host — the connect tail shared by the card and
 * the menu. An existing entry for the origin is activated (never duplicated,
 * `addHost` does not dedupe); otherwise the existing add-host path runs
 * with the name auto-derived from the ping hostname (origin fallback in the
 * store). Acts on the invoking window.
 *
 * The activate branch also runs the reload gate: a view created while the
 * daemon was down committed Chromium's error page, and a warm switch never
 * navigates — so without the gate a fully successful connect leaves the
 * window black. The add branch needs no gate: a fresh host id has no view,
 * so `attachHostView` creates one and loads it.
 */
function connectLocalHost(
  win: BrowserWindow,
  origin: string,
  hostname: string,
  canonicalUrl?: string,
  accentColor?: string,
  hostId?: string,
): IpcResult {
  const existing = findHostByIdentity(
    loadHosts(userDataDir(), resolveHostsYamlPath()),
    origin,
    canonicalUrl,
    hostId,
  );
  if (existing) {
    const reconciled = reconcileHostHealth(
      userDataDir(),
      existing.id,
      {
        hostId,
        hostname,
        instanceName: hostname,
        instanceColor: accentColor,
        canonicalUrl,
      },
      resolveHostsYamlPath(),
    );
    const targetId = reconciled.ok ? reconciled.id : existing.id;
    if (reconciled.ok && reconciled.promotedFrom) {
      rekeyLiveHostState(reconciled.promotedFrom, reconciled.id);
    }
    const targetHost = reconciled.ok ? reconciled.host : existing;
    const switched = switchToHost(win, targetId);
    if (switched.ok) reloadFailedView(win.id, targetHost);
    return switched;
  }
  const added = addHost(userDataDir(), hostname, origin, {
    hostId,
    canonicalUrl,
    instanceColor: accentColor,
    yamlPath: resolveHostsYamlPath(),
  });
  if (!added.ok) return added;
  invalidateHostsCache();
  lastSyncedHostsList = added.list;
  return switchToHost(win, added.host.id); // attaches the fresh view + rebuilds the menu
}

/**
 * The ONE get-in flow (`daemon:start` + the menu's Start): start the daemon
 * when stopped (a `daemon already running` error is already-started success),
 * wait for health, then connect in the invoking window. Never runs without an
 * explicit user action.
 */
async function showWedgedDaemonDialog(
  win: BrowserWindow,
  origin: string,
): Promise<DaemonActionResult> {
  const { response } = await dialog.showMessageBox(win, {
    type: "warning",
    buttons: ["Restart Daemon", "Cancel"],
    defaultId: 1,
    cancelId: 1,
    message: `The ${PRODUCT_NAME} daemon reports running but isn't answering on ${origin}`,
    detail: "Restarting briefly interrupts local connections; they reconnect automatically.",
  });
  if (response !== 0) return { ok: true, outcome: "declined" };
  return restartAndConnectLocal(win, true, true);
}

let daemonActionInFlight: DaemonAction | null = null;
let autoStartSession: AutoStartSessionState = createAutoStartSessionState();

function emitLocalDaemonLifecycle(event: LocalDaemonLifecycleEvent): void {
  autoStartSession = { ...autoStartSession, lifecycle: event };
  broadcastToHostViews("local-daemon:lifecycle", event);
}

/**
 * Seamlessly discover/reconcile the local loopback host after background
 * auto-start reaches `running`. Offline windows attach cleanly, disconnected
 * local-host windows reconnect in place, and windows navigating remote hosts
 * are NEVER disrupted.
 */
function discoverAndAttachLocalHost(
  origin: string,
  hostname: string,
  canonicalUrl?: string,
  accentColor?: string,
  hostId?: string,
): void {
  const yamlPath = resolveHostsYamlPath();
  const currentList = loadHosts(userDataDir(), yamlPath);
  const existing = findHostByIdentity(currentList, origin, canonicalUrl, hostId);
  const previousLocalIds = existing ? [existing.id] : [];
  let targetId: string;
  let targetHost: HostEntry;
  let bindingAlreadyNotified = false;

  if (existing) {
    const reconciled = reconcileHostHealth(
      userDataDir(),
      existing.id,
      {
        hostId,
        hostname,
        instanceName: hostname,
        instanceColor: accentColor,
        canonicalUrl,
      },
      yamlPath,
    );
    targetId = reconciled.ok ? reconciled.id : existing.id;
    targetHost = reconciled.ok ? reconciled.host : existing;
    if (reconciled.ok && reconciled.promotedFrom) {
      rekeyLiveHostState(reconciled.promotedFrom, reconciled.id);
      bindingAlreadyNotified = true;
    } else {
      invalidateHostsCache();
      lastSyncedHostsList = loadHosts(userDataDir(), yamlPath);
    }
  } else {
    const added = addHost(userDataDir(), hostname, origin, {
      hostId,
      canonicalUrl,
      instanceColor: accentColor,
      yamlPath,
    });
    if (!added.ok) return;
    invalidateHostsCache();
    lastSyncedHostsList = added.list;
    targetId = added.host.id;
    targetHost = added.host;
  }

  notifyServersChanged();
  rebuildMenu();

  for (const win of windows.values()) {
    if (win.isDestroyed() || popouts.has(win.id)) continue;
    const activeId = activeHostForWindow(views, win.id);
    const action = decideLocalAttachAction(activeId, targetId, previousLocalIds, OFFLINE_HOST_ID);
    if (action === "attach") {
      switchToHost(win, targetId);
    } else if (action === "reconnect") {
      reloadFailedView(win.id, targetHost);
      if (bundledUiEnabled && !bindingAlreadyNotified) {
        notifyBoundHostBindingChanged(targetId);
        bindingAlreadyNotified = true;
      }
    }
  }
}

/**
 * Non-blocking app-launch auto-start for local supervised `gridd`.
 * Runs once per app session after initial window creation; never blocks window
 * render and never restarts after an explicit user Stop within the session.
 */
async function maybeAutoStartLocalDaemonOnLaunch(): Promise<void> {
  if (devUrl || autoStartSession.launchAttempted || autoStartSession.explicitlyStopped) return;
  if (process.platform === "win32" || !hasLocalCli()) {
    autoStartSession = { ...autoStartSession, launchAttempted: true };
    emitLocalDaemonLifecycle({ phase: "not_installed", timestamp: Date.now() });
    return;
  }
  const probe = await probeDaemonStatus();
  if (!probe.ok) {
    autoStartSession = { ...autoStartSession, launchAttempted: true };
    emitLocalDaemonLifecycle({
      phase: "failed",
      autoStart: true,
      error: probe.error,
      timestamp: Date.now(),
    });
    return;
  }
  const autoStartPref = loadPrefs(userDataDir()).localDaemon.autoStart;
  const decision = evaluateStartupAutoStart(autoStartSession, probe.status, autoStartPref, Date.now());
  autoStartSession = { ...autoStartSession, launchAttempted: true };
  emitLocalDaemonLifecycle(decision.lifecycle);
  if (!decision.shouldStart) return;

  const statusVersion = probe.status.installed ? probe.status.version : null;
  const statusClassification = probe.status.installed ? probe.status.classification : undefined;
  const statusRecoveryHint = probe.status.installed ? probe.status.recoveryHint : undefined;

  await runDaemonAction("start", async () => {
    const started = await runRk(decision.args, GRID_DAEMON_TIMEOUT_MS);
    const alreadyRunning = !started.ok && isDaemonAlreadyRunning(started.error);
    if (!started.ok && !alreadyRunning) {
      const diag = await diagnoseSupervisedServer();
      emitLocalDaemonLifecycle({
        phase: "failed",
        autoStart: true,
        origin: decision.origin,
        version: statusVersion,
        ...(diag?.classification ?? statusClassification
          ? { classification: diag?.classification ?? statusClassification }
          : {}),
        error: started.error,
        ...(diag?.recoveryHint ?? statusRecoveryHint
          ? { recoveryHint: diag?.recoveryHint ?? statusRecoveryHint }
          : {}),
        timestamp: Date.now(),
      });
      return { ok: false, error: started.error };
    }
    const ping = await waitForHealth(decision.origin, true);
    if (!ping.ok) {
      const diag = await diagnoseSupervisedServer();
      emitLocalDaemonLifecycle({
        phase: "failed",
        autoStart: true,
        origin: decision.origin,
        version: statusVersion,
        ...(diag?.classification ?? statusClassification
          ? { classification: diag?.classification ?? statusClassification }
          : {}),
        error: ping.error,
        ...(diag?.recoveryHint ?? statusRecoveryHint
          ? { recoveryHint: diag?.recoveryHint ?? statusRecoveryHint }
          : {}),
        timestamp: Date.now(),
      });
      return ping;
    }
    if (autoStartSession.explicitlyStopped) {
      return { ok: true };
    }
    void syncTransportState({ forceStatusQuery: true, reason: "startup" });
    const hostname = ping.instanceName || shortHostLabel(ping.hostname);
    discoverAndAttachLocalHost(
      decision.origin,
      hostname,
      ping.canonicalUrl,
      ping.instanceColor,
      ping.hostId,
    );
    emitLocalDaemonLifecycle({
      phase: "running",
      autoStart: true,
      origin: decision.origin,
      hostname,
      ...(ping.hostId ? { hostId: ping.hostId } : {}),
      version: statusVersion,
      classification: "healthy",
      timestamp: Date.now(),
    });
    return { ok: true };
  });
}

function setDaemonActionInFlight(action: DaemonAction | null): void {
  daemonActionInFlight = action;
  if (daemonMenuInfo !== null) daemonMenuInfo = { ...daemonMenuInfo, action };
  rebuildMenu();
}

async function runDaemonAction(
  action: DaemonAction,
  operation: () => Promise<DaemonActionResult>,
  replace: boolean = false,
): Promise<DaemonActionResult> {
  if (daemonActionInFlight !== null && !replace) {
    return { ok: false, error: "Another daemon action is already in progress" };
  }
  setDaemonActionInFlight(action);
  try {
    return await operation();
  } finally {
    if (daemonActionInFlight === action) setDaemonActionInFlight(null);
    void refreshDaemonMenu();
  }
}

async function startAndConnectLocal(
  win: BrowserWindow,
  connect: (
    origin: string,
    hostname: string,
    canonicalUrl?: string,
    accentColor?: string,
    hostId?: string,
  ) => IpcResult | Promise<IpcResult> = (origin, hostname, canonicalUrl, accentColor, hostId) =>
    connectLocalHost(win, origin, hostname, canonicalUrl, accentColor, hostId),
): Promise<DaemonActionResult> {
  return runDaemonAction("start", async () => {
    const probe = await probeDaemonStatus();
    if (!probe.ok) return probe;
    const status = probe.status;
    if (!status.installed) return { ok: false, error: `The ${PRODUCT_NAME} daemon is not installed` };
    const storeError = unusableStoreError(status);
    if (storeError !== null) {
      emitLocalDaemonLifecycle({
        phase: "failed",
        autoStart: false,
        origin: status.origin,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        error: storeError,
        ...(status.recoveryHint ? { recoveryHint: status.recoveryHint } : {}),
        timestamp: Date.now(),
      });
      return { ok: false, error: storeError };
    }
    if (status.state === "wedged") return showWedgedDaemonDialog(win, status.origin);
    let hostname: string;
    let canonicalUrl: string | undefined;
    let accentColor: string | undefined;
    let hostId: string | undefined;
    if (status.state === "running") {
      hostname = shortHostLabel(status.hostname);
      const health = await pingServer(status.origin);
      if (health.ok) {
        hostname = health.instanceName || shortHostLabel(health.hostname) || hostname;
        canonicalUrl = health.canonicalUrl;
        accentColor = health.instanceColor;
        hostId = health.hostId;
      }
    } else {
      emitLocalDaemonLifecycle({
        phase: "starting",
        autoStart: false,
        origin: status.origin,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        timestamp: Date.now(),
      });
      const args =
        status.mode === "supervised"
          ? status.supervisorRegistered
            ? superviseActionArgs("start")
            : superviseInstallNowArgs()
          : await daemonActionRkArgs("start");
      const started = await runRk(args, GRID_DAEMON_TIMEOUT_MS);
      const alreadyRunning = !started.ok && isDaemonAlreadyRunning(started.error);
      if (!started.ok && !alreadyRunning) {
        const diag = status.mode === "supervised" ? await diagnoseSupervisedServer() : null;
        emitLocalDaemonLifecycle({
          phase: "failed",
          autoStart: false,
          origin: status.origin,
          version: status.version,
          ...(diag?.classification ?? status.classification
            ? { classification: diag?.classification ?? status.classification }
            : {}),
          error: started.error,
          ...(diag?.recoveryHint ?? status.recoveryHint
            ? { recoveryHint: diag?.recoveryHint ?? status.recoveryHint }
            : {}),
          timestamp: Date.now(),
        });
        return { ok: false, error: started.error };
      }
      const ping = await waitForHealth(status.origin, status.mode === "supervised");
      if (!ping.ok) {
        const diag = status.mode === "supervised" ? await diagnoseSupervisedServer() : null;
        emitLocalDaemonLifecycle({
          phase: "failed",
          autoStart: false,
          origin: status.origin,
          version: status.version,
          ...(diag?.classification ?? status.classification
            ? { classification: diag?.classification ?? status.classification }
            : {}),
          error: ping.error,
          ...(diag?.recoveryHint ?? status.recoveryHint
            ? { recoveryHint: diag?.recoveryHint ?? status.recoveryHint }
            : {}),
          timestamp: Date.now(),
        });
        if (alreadyRunning) return showWedgedDaemonDialog(win, status.origin);
        return ping;
      }
      hostname = ping.instanceName || shortHostLabel(ping.hostname);
      canonicalUrl = ping.canonicalUrl;
      accentColor = ping.instanceColor;
      hostId = ping.hostId;
    }
    autoStartSession = { ...autoStartSession, explicitlyStopped: false };
    void syncTransportState({ forceStatusQuery: true, reason: "manual" });
    emitLocalDaemonLifecycle({
      phase: "running",
      autoStart: false,
      origin: status.origin,
      hostname,
      ...(hostId ? { hostId } : {}),
      version: status.version,
      classification: "healthy",
      timestamp: Date.now(),
    });
    return await connect(status.origin, hostname, canonicalUrl, accentColor, hostId);
  });
}

/**
 * Restart followed by the same health/connect tail as Start. `full` runs
 * `rk daemon restart --full` — the whole grid-daemon tmux server dies (sibling
 * sessions included). The renderer recovery paths (wedged welcome card,
 * dead-host recover page) and the not-responding dialog stay full; the menu's
 * plain Restart is the non-full daemon-only bounce.
 */
async function restartAndConnectLocal(
  win: BrowserWindow,
  full: boolean,
  replaceAction: boolean = false,
): Promise<DaemonActionResult> {
  return runDaemonAction(full ? "restart-full" : "restart", async () => {
    const probe = await probeDaemonStatus();
    if (!probe.ok) return probe;
    if (!probe.status.installed) return { ok: false, error: `The ${PRODUCT_NAME} daemon is not installed` };
    const storeError = unusableStoreError(probe.status);
    if (storeError !== null) {
      emitLocalDaemonLifecycle({
        phase: "failed",
        autoStart: false,
        origin: probe.status.origin,
        version: probe.status.version,
        ...(probe.status.classification ? { classification: probe.status.classification } : {}),
        error: storeError,
        ...(probe.status.recoveryHint ? { recoveryHint: probe.status.recoveryHint } : {}),
        timestamp: Date.now(),
      });
      return { ok: false, error: storeError };
    }
    emitLocalDaemonLifecycle({
      phase: "starting",
      autoStart: false,
      origin: probe.status.origin,
      version: probe.status.version,
      timestamp: Date.now(),
    });
    const args =
      probe.status.mode === "supervised"
        ? probe.status.supervisorRegistered
          ? superviseActionArgs(full ? "restart-full" : "restart")
          : superviseInstallNowArgs()
        : await daemonActionRkArgs(full ? "restart-full" : "restart");
    const restarted = await runRk(args, GRID_DAEMON_RESTART_TIMEOUT_MS);
    if (!restarted.ok) {
      const diag = probe.status.mode === "supervised" ? await diagnoseSupervisedServer() : null;
      emitLocalDaemonLifecycle({
        phase: "failed",
        autoStart: false,
        origin: probe.status.origin,
        version: probe.status.version,
        ...(diag?.classification ? { classification: diag.classification } : {}),
        error: restarted.error,
        ...(diag?.recoveryHint ? { recoveryHint: diag.recoveryHint } : {}),
        timestamp: Date.now(),
      });
      return { ok: false, error: restarted.error };
    }
    const ping = await waitForHealth(probe.status.origin, probe.status.mode === "supervised");
    if (!ping.ok) {
      const diag = probe.status.mode === "supervised" ? await diagnoseSupervisedServer() : null;
      emitLocalDaemonLifecycle({
        phase: "failed",
        autoStart: false,
        origin: probe.status.origin,
        version: probe.status.version,
        ...(diag?.classification ? { classification: diag.classification } : {}),
        error: ping.error,
        ...(diag?.recoveryHint ? { recoveryHint: diag.recoveryHint } : {}),
        timestamp: Date.now(),
      });
      return ping;
    }
    const hostname = ping.instanceName || shortHostLabel(ping.hostname);
    autoStartSession = { ...autoStartSession, explicitlyStopped: false };
    void syncTransportState({ forceStatusQuery: true, reason: "manual" });
    emitLocalDaemonLifecycle({
      phase: "running",
      autoStart: false,
      origin: probe.status.origin,
      hostname,
      ...(ping.hostId ? { hostId: ping.hostId } : {}),
      version: probe.status.version,
      classification: "healthy",
      timestamp: Date.now(),
    });
    return connectLocalHost(
      win,
      probe.status.origin,
      hostname,
      ping.canonicalUrl,
      ping.instanceColor,
      ping.hostId,
    );
  }, replaceAction);
}

/**
 * Confirm-then-stop — ONE path shared by the welcome card's Stop button and
 * the Daemon menu item. Cancel is the default (the Remove-host
 * precedent); the copy states that tmux sessions survive (Constitution VI —
 * the tmux layer is independent of the server, so stop is low-stakes).
 */
async function confirmAndStopDaemon(
  actingWindow?: BrowserWindow,
): Promise<DaemonActionResult> {
  const win = actingWindow ?? focusedWindow() ?? [...windows.values()][0];
  if (!win || win.isDestroyed()) return { ok: false, error: "No window" };
  const probe = await probeDaemonStatus();
  const isSupervised = probe.ok && probe.status.installed && probe.status.mode === "supervised";
  const stoppedOrigin = probe.ok && probe.status.installed ? probe.status.origin : undefined;
  const { response } = await dialog.showMessageBox(win, {
    type: "question",
    buttons: ["Stop Daemon", "Cancel"],
    defaultId: 1,
    cancelId: 1,
    message: isSupervised
      ? `Stop the local supervised ${PRODUCT_NAME} server?`
      : `Stop the local ${PRODUCT_NAME} daemon?`,
    detail: isSupervised
      ? "Only gridd stops — live gmuxd workspace engines and terminals continue running and reattach when gridd starts again."
      : "Only the web server stops — tmux sessions and running agents survive and reattach when the daemon starts again.",
  });
  if (response !== 0) return { ok: true, outcome: "declined" };
  // Suppress any auto-start for the remainder of this app session immediately
  // upon user confirmation.
  autoStartSession = markExplicitLocalDaemonStop(autoStartSession, stoppedOrigin, Date.now());
  return runDaemonAction("stop", async () => {
    const args = isSupervised ? superviseActionArgs("stop") : ["daemon", "stop"];
    const stopped = await runRk(args, GRID_DAEMON_TIMEOUT_MS);
    if (stopped.ok) {
      emitLocalDaemonLifecycle(autoStartSession.lifecycle);
      return { ok: true };
    }
    return { ok: false, error: stopped.error };
  });
}

// Cached menu-relevant daemon info. Application menus have no reliable
// about-to-open event, so the cache refreshes on startup, window focus,
// after daemon actions, and via the welcome page's status polls — and the
// menu is rebuilt only when the relevant info actually changes.
let daemonMenuInfo: DaemonMenuInfo | null = null;

function toDaemonMenuInfo(status: DaemonStatus): DaemonMenuInfo | null {
  if (!status.installed) return null;
  return {
    installed: true,
    state: status.state,
    version: status.version,
    action: daemonActionInFlight,
    ...(status.mode ? { mode: status.mode } : {}),
    ...(status.classification ? { classification: status.classification } : {}),
  };
}

function sameDaemonMenuInfo(a: DaemonMenuInfo | null, b: DaemonMenuInfo | null): boolean {
  if (a === null || b === null) return a === b;
  return (
    a.state === b.state &&
    a.version === b.version &&
    a.action === b.action &&
    a.mode === b.mode &&
    a.classification === b.classification
  );
}

function updateDaemonMenu(status: DaemonStatus): void {
  const next = toDaemonMenuInfo(status);
  if (sameDaemonMenuInfo(next, daemonMenuInfo)) return;
  daemonMenuInfo = next;
  rebuildMenu();
}

/** Re-probe and rebuild the menu when the daemon state changed. */
async function refreshDaemonMenu(): Promise<void> {
  await probeDaemonStatus(); // updateDaemonMenu runs inside on success
}

// ─── Desktop-app update check ("Restart to Update") ─────────────────────────
//
// Read-only detection: `rk desktop status` (stdout is stable data lines —
// parsed in ./update-check, node:test covered) tells us whether a newer
// desktop release exists. darwin+linux only (`rk desktop` exists on both;
// win32 has no desktop CLI), checked at natural events (startup, window
// focus) through a 1h throttle — the status call round-trips the GitHub
// releases API, so no perpetual timer (the daemonMenuInfo cache pattern).
// Every absence state — unsupported platform, rk missing, status failure, app
// not installed, up to date — is SILENT: null cache, no menu item, no error
// surface.

let updateMenuInfo: UpdateMenuInfo | null = null;
/** Epoch ms of the last check ATTEMPT (failures consume the window too). */
let lastUpdateCheckAt: number | null = null;

function sameUpdateMenuInfo(a: UpdateMenuInfo | null, b: UpdateMenuInfo | null): boolean {
  if (a === null || b === null) return a === b;
  return (
    a.latestVersion === b.latestVersion &&
    a.updating === b.updating &&
    a.mode === b.mode &&
    a.downloadUrl === b.downloadUrl
  );
}

function setUpdateMenuInfo(next: UpdateMenuInfo | null): void {
  if (sameUpdateMenuInfo(next, updateMenuInfo)) return;
  updateMenuInfo = next;
  rebuildMenu();
}

async function checkStandaloneReleaseUpdate(): Promise<UpdateMenuInfo | null> {
  const endpoint = process.env.GRID_DESKTOP_UPDATE_URL?.trim() || LATEST_DESKTOP_RELEASE_API_URL;
  try {
    const res = await net.fetch(endpoint, {
      signal: AbortSignal.timeout(5000),
      headers: { Accept: "application/vnd.github+json" },
    });
    if (!res.ok) return null;
    const payload: unknown = await res.json();
    const parsed = parseLatestGithubRelease(
      payload,
      app.getVersion(),
      process.platform,
      process.arch,
    );
    if (!parsed || !parsed.updateAvailable) return null;
    return {
      latestVersion: parsed.latestVersion,
      updating: false,
      mode: "standalone",
      downloadUrl: parsed.downloadUrl,
    };
  } catch {
    return null;
  }
}

/**
 * Throttled update check: uses `grid desktop status` when the CLI is
 * installed, and queries GitHub Releases directly when running standalone
 * without the CLI (clean Mac).
 */
async function refreshUpdateMenu(force: boolean = false): Promise<UpdateMenuInfo | null> {
  if (process.platform !== "darwin" && process.platform !== "linux" && process.platform !== "win32") {
    return null;
  }
  if (updateMenuInfo?.updating) return updateMenuInfo;
  if (!force && !isUpdateCheckDue(lastUpdateCheckAt, Date.now())) return updateMenuInfo;
  lastUpdateCheckAt = Date.now();

  if (process.platform !== "win32" && hasLocalCli() && !process.env.GRID_DESKTOP_UPDATE_URL?.trim()) {
    const run = await runRk(["desktop", "status"], GRID_STATUS_TIMEOUT_MS);
    if (updateMenuInfo?.updating) return updateMenuInfo;
    if (run.ok) {
      const latest = availableUpdateVersion(run.stdout);
      const next = latest === null ? null : { latestVersion: latest, updating: false, mode: "cli" as const };
      setUpdateMenuInfo(next);
      return next;
    }
    if (!run.notInstalled) {
      setUpdateMenuInfo(null);
      return null;
    }
  }

  const standalone = await checkStandaloneReleaseUpdate();
  if (updateMenuInfo?.updating) return updateMenuInfo;
  setUpdateMenuInfo(standalone);
  return standalone;
}

function restartToUpdate(): void {
  const current = updateMenuInfo;
  if (current === null || current.updating) return;
  if (current.mode === "standalone") {
    const target = isValidGithubReleaseDownloadUrl(current.downloadUrl)
      ? current.downloadUrl
      : LATEST_DESKTOP_RELEASE_PAGE_URL;
    void shell.openExternal(target);
    return;
  }
  const child = spawn(rkBinary(), ["desktop", "update"], {
    detached: true,
    stdio: "ignore",
    env: rkEnv(),
  });
  child.on("error", (err) => {
    setUpdateMenuInfo({ latestVersion: current.latestVersion, updating: false, mode: "cli" });
    dialog.showErrorBox("Restart to Update", err.message);
  });
  child.unref();
  setUpdateMenuInfo({ latestVersion: current.latestVersion, updating: true, mode: "cli" });
}

// ─── IPC (sender-frame gated) ───────────────────────────────────────────────

/**
 * Privilege gate: `welcome:*` calls are honored only from the welcome
 * file:// page. Pages loaded from registered hosts can read
 * `gridShell.version`/`platform` but never invoke privileged calls.
 */
function isWelcomeSender(event: IpcMainInvokeEvent): boolean {
  return event.senderFrame?.url.startsWith(WELCOME_URL) ?? false;
}

function isRecoverSender(event: IpcMainInvokeEvent): boolean {
  const url = event.senderFrame?.url;
  return url !== undefined && isRecoverUrl(url);
}

interface RecoverSender {
  entry: ViewEntry<WebContentsView>;
  win: BrowserWindow;
  host: ViewHost;
}

function recoverSender(event: IpcMainInvokeEvent): RecoverSender | null {
  if (!isRecoverSender(event)) return null;
  const entry = findViewByWebContentsId(views, event.sender.id);
  if (!entry) return null;
  const win = windows.get(entry.windowId);
  const host = hostForView(entry.hostId);
  if (!win || win.isDestroyed() || !host) return null;
  return { entry, win, host };
}

/**
 * A recover view may drive the daemon only when main classifies its host
 * local. A recover-URL sender that no longer resolves to a registered view
 * (mid-teardown) is rejected outright — it never falls through to the
 * normal-window welcome rule.
 */
async function isDaemonSender(event: IpcMainInvokeEvent): Promise<boolean> {
  if (isRecoverSender(event)) {
    const sender = recoverSender(event);
    return sender !== null && await recoverKindFor(sender.host) === "local";
  }
  if (!isWelcomeSender(event)) return false;
  return findViewByWebContentsId(views, event.sender.id) === null;
}

/**
 * Privilege gate for `servers:*` (the SPA-facing channel family, named for
 * that contract) — a wider allowlist than `welcome:*`: registered host
 * origins (the pages that host the SPA palette) plus the welcome page. Same
 * set as the navigation guard; any other sender gets a rejection, never a
 * privileged action.
 */
function isHostsSender(event: IpcMainInvokeEvent): boolean {
  const frame = event.senderFrame;
  if (!frame) return false;
  if (frame !== event.sender.mainFrame) return false;
  if (bundledUiEnabled) {
    return isBundledUiMainFrame(frame.url, true);
  }
  return isAllowedNavigation(frame.url);
}

function payloadFieldHostId(payload: unknown): unknown {
  if (typeof payload === "object" && payload !== null && "hostId" in payload) {
    return (payload as { hostId: unknown }).hostId;
  }
  return undefined;
}

function stripPayloadHostId(payload: unknown): unknown {
  if (typeof payload !== "object" || payload === null || Array.isArray(payload)) return payload;
  if (!("hostId" in payload)) return payload;
  const copy = { ...(payload as Record<string, unknown>) };
  delete copy.hostId;
  return copy;
}

function resolveSenderHostView(
  event: IpcMainInvokeEvent,
  payloadHostId?: unknown,
  opts: { allowOffline?: boolean } = {},
): { ok: true; entry: ViewEntry<WebContentsView> } | { ok: false; error: string } {
  if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
  const entry = findViewByWebContentsId(views, event.sender.id);
  if (!entry) {
    return { ok: false, error: "No host view" };
  }
  if (bundledUiEnabled) {
    const check = validateBundledHostBinding(entry.hostId, payloadHostId, {
      allowOffline: opts.allowOffline,
      requireExplicitHostId: true,
    });
    if (!check.ok) return check;
  } else if (payloadHostId !== undefined && payloadHostId !== entry.hostId) {
    return { ok: false, error: "host binding mismatch" };
  }
  return { ok: true, entry };
}

/**
 * `servers:*` mutators of OTHER registrations (reorder/remove/rename/set-url):
 * the hosts allowlist minus recover mode. A recover page acts on its own
 * failed host only through the sender-resolved `recover:*` bridge (with its
 * in-page confirmation); it keeps list/switch/add.
 */
function isHostsMutationSender(event: IpcMainInvokeEvent): boolean {
  return isHostsSender(event) && !isRecoverSender(event);
}

function parseAddPayload(
  value: unknown,
): {
  name: string;
  url: string;
  canonicalUrl?: string;
  hostId?: string;
  instanceColor?: string;
} | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("url" in value) || typeof value.url !== "string") return null;
  const name = "name" in value && typeof value.name === "string" ? value.name : "";
  let canonicalUrl: string | undefined;
  if ("canonicalUrl" in value && typeof value.canonicalUrl === "string") {
    const norm = normalizeStrictOrigin(value.canonicalUrl);
    if (norm.ok) canonicalUrl = norm.origin;
  }
  let hostId: string | undefined;
  if ("hostId" in value && typeof value.hostId === "string" && isValidHostId(value.hostId)) {
    hostId = value.hostId;
  }
  let instanceColor: string | undefined;
  if (
    "instanceColor" in value &&
    typeof value.instanceColor === "string" &&
    isValidInstanceColor(value.instanceColor)
  ) {
    instanceColor = value.instanceColor.trim();
  }
  return {
    name,
    url: value.url,
    ...(canonicalUrl !== undefined ? { canonicalUrl } : {}),
    ...(hostId !== undefined ? { hostId } : {}),
    ...(instanceColor !== undefined ? { instanceColor } : {}),
  };
}

function parseHostsAddPayload(
  value: unknown,
): { url: string; name: string; switchToHost: boolean } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("url" in value) || typeof value.url !== "string") return null;
  let name = "";
  if ("name" in value && value.name !== undefined) {
    if (typeof value.name !== "string") return null;
    name = value.name.trim();
  }
  let switchToHost = false;
  if ("switchToHost" in value && value.switchToHost !== undefined) {
    if (typeof value.switchToHost !== "boolean") return null;
    switchToHost = value.switchToHost;
  }
  return { url: value.url, name, switchToHost };
}

function parseHostsCheckIdsPayload(value: unknown): string[] | undefined | null {
  if (value === undefined) return undefined;
  if (!Array.isArray(value)) return null;
  const ids: string[] = [];
  for (const item of value) {
    if (typeof item !== "string") return null;
    ids.push(item);
  }
  return ids;
}

function duplicateIdentityError(existing: HostEntry): string {
  return `Already registered as "${existing.name}" (${existing.url})`;
}

function buildHostInfosForSender(senderId: number): HostInfo[] {
  const asker = findViewByWebContentsId(views, senderId);
  return hostInfos(loadHosts(userDataDir(), resolveHostsYamlPath())).map((info) => {
    const max = views.entries
      .filter((e) => e.hostId === info.id)
      .reduce((best, e) => Math.max(best, e.badgeCount), 0);
    const report = hostNameplate(views, info.id);
    return {
      ...info,
      ...(max > 0 ? { waiting: max } : {}),
      ...(report ?? {}),
      ...(asker ? { current: asker.hostId === info.id } : {}),
    };
  });
}

async function mapWithConcurrency<T, R>(
  items: readonly T[],
  limit: number,
  fn: (item: T) => Promise<R>,
): Promise<R[]> {
  const results = new Array<R>(items.length);
  let nextIdx = 0;
  const workerCount = Math.min(limit, items.length);
  const workers = Array.from({ length: workerCount }, async () => {
    while (nextIdx < items.length) {
      const idx = nextIdx++;
      results[idx] = await fn(items[idx]);
    }
  });
  await Promise.all(workers);
  return results;
}

function parseReorderPayload(value: unknown): { id: string; toIndex: number } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("id" in value) || typeof value.id !== "string") return null;
  if (!("toIndex" in value) || typeof value.toIndex !== "number") return null;
  if (!Number.isInteger(value.toIndex) || value.toIndex < 0) return null;
  return { id: value.id, toIndex: value.toIndex };
}

function parseRenamePayload(value: unknown): { id: string; name: string } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("id" in value) || typeof value.id !== "string") return null;
  if (!("name" in value) || typeof value.name !== "string") return null;
  return { id: value.id, name: value.name };
}

function parseSetUrlPayload(value: unknown): { id: string; url: string } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("id" in value) || typeof value.id !== "string") return null;
  if (!("url" in value) || typeof value.url !== "string") return null;
  return { id: value.id, url: value.url };
}

// web:* payload validators — the same structural-narrowing shape as the
// parse*Payload set above (unknown in, narrowed out, no casts).

function isTabKey(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && value.length <= TAB_KEY_MAX_LENGTH;
}

/** The retention identity's structural shape: a non-empty string. The length
 *  ceiling is enforced by the caller as a degrade, not a rejection. */
function isWebIdentity(value: unknown): value is string {
  return typeof value === "string" && value.length > 0;
}

function parseWebTabKeyPayload(value: unknown): { tabKey: string } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  return { tabKey: value.tabKey };
}

function parseWebCreatePayload(
  value: unknown,
): { tabKey: string; url: string; identity: string | null } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  // Main-initiated loadURL bypasses will-navigate, so the scheme allowlist is
  // enforced HERE — a guest must never be pointed at a non-http(s) URL.
  if (!("url" in value) || typeof value.url !== "string" || !isHttpUrl(value.url)) return null;
  // The retention identity is OPTIONAL: an SPA predating park/adopt never
  // sends one and simply never parks. A present-but-non-string one is
  // rejected; an over-long one degrades to identity-less — the guest still
  // mounts and simply never parks (the slot-URL contract imposes no length
  // bound, so the identity ceiling must never cost a mount).
  let identity: string | null = null;
  if ("identity" in value && value.identity !== undefined) {
    if (!isWebIdentity(value.identity)) return null;
    identity = value.identity.length <= WEB_IDENTITY_MAX_LENGTH ? value.identity : null;
  }
  return { tabKey: value.tabKey, url: value.url, identity };
}

/** web:load carries the {tabKey, url} shape (and http(s) rule) of web:create. */
function parseWebLoadPayload(value: unknown): { tabKey: string; url: string } | null {
  const parsed = parseWebCreatePayload(value);
  if (parsed === null) return null;
  return { tabKey: parsed.tabKey, url: parsed.url };
}

function parseWebBoundsPayload(
  value: unknown,
): { tabKey: string; x: number; y: number; width: number; height: number } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  // CSS px arrive as floats (getBoundingClientRect); sizes can't be negative.
  if (!("x" in value) || typeof value.x !== "number" || !Number.isFinite(value.x)) return null;
  if (!("y" in value) || typeof value.y !== "number" || !Number.isFinite(value.y)) return null;
  if (!("width" in value) || typeof value.width !== "number" || !Number.isFinite(value.width)) return null;
  if (!("height" in value) || typeof value.height !== "number" || !Number.isFinite(value.height)) return null;
  if (value.width < 0 || value.height < 0) return null;
  return {
    tabKey: value.tabKey,
    x: value.x,
    y: value.y,
    width: value.width,
    height: value.height,
  };
}

function parseWebVisiblePayload(value: unknown): { tabKey: string; visible: boolean } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  if (!("visible" in value) || typeof value.visible !== "boolean") return null;
  return { tabKey: value.tabKey, visible: value.visible };
}

function parseWebFindPayload(
  value: unknown,
): { tabKey: string; text: string; forward: boolean; findNext: boolean } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  if (!("text" in value) || typeof value.text !== "string") return null;
  if (value.text.length === 0 || value.text.length > WEB_FIND_TEXT_MAX_LENGTH) return null;
  if (!("forward" in value) || typeof value.forward !== "boolean") return null;
  if (!("findNext" in value) || typeof value.findNext !== "boolean") return null;
  return { tabKey: value.tabKey, text: value.text, forward: value.forward, findNext: value.findNext };
}

function parseWebZoomPayload(value: unknown): { tabKey: string; factor: number } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  if (!("factor" in value) || typeof value.factor !== "number") return null;
  if (!Number.isFinite(value.factor)) return null;
  if (value.factor < WEB_ZOOM_FACTOR_MIN || value.factor > WEB_ZOOM_FACTOR_MAX) return null;
  return { tabKey: value.tabKey, factor: value.factor };
}

function parseWebChordsPayload(value: unknown): { tabKey: string; chords: ChordSpec[] } | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("tabKey" in value) || !isTabKey(value.tabKey)) return null;
  if (!("chords" in value)) return null;
  const chords = parseChordSpecs(value.chords);
  if (chords === null) return null;
  return { tabKey: value.tabKey, chords };
}

/** A web:* sender must be a registered-host page WITH a host view (the
 *  welcome / offline page passes isHostsSender but owns no guests). */
function webSenderHost(
  event: IpcMainInvokeEvent,
  payload?: unknown,
): ViewEntry<WebContentsView> | null {
  const resolved = resolveSenderHostView(event, payloadFieldHostId(payload));
  return resolved.ok ? resolved.entry : null;
}

/** …and the tabKey must belong to THAT sender. */
function webSenderGuest(
  event: IpcMainInvokeEvent,
  tabKey: string,
  payload?: unknown,
): WebViewEntry<WebContentsView> | null {
  return webSenderHost(event, payload)
    ? findWebViewBySender(webViews, event.sender.id, tabKey)
    : null;
}

/**
 * The window an IPC call acts on: the SENDER's window — a host view's
 * window by registry lookup, the window itself for a welcome page (the
 * sender IS the window's own webContents). The focused window is the
 * fallback for the rare call whose sender resolves to neither.
 */
function senderWindow(event: IpcMainInvokeEvent): BrowserWindow | null {
  const entry = findViewByWebContentsId(views, event.sender.id);
  if (entry) {
    const win = windows.get(entry.windowId);
    if (win && !win.isDestroyed()) return win;
  }
  for (const win of windows.values()) {
    if (!win.isDestroyed() && win.webContents.id === event.sender.id) return win;
  }
  return focusedWindow();
}

function registerIpcHandlers(): void {
  ipcMain.handle("host:binding", (event) => {
    const mode = bundledUiEnabled ? "bundled" : "viewer";
    if (!isHostsSender(event)) {
      return { mode, hostId: null, name: null, origin: null };
    }
    const entry = findViewByWebContentsId(views, event.sender.id);
    if (!entry || entry.hostId === OFFLINE_HOST_ID) {
      return {
        mode,
        hostId: entry?.hostId ?? null,
        name: null,
        origin: null,
      };
    }
    const host = hostForView(entry.hostId);
    const effectiveOrigin = host?.url ?? null;
    return {
      mode,
      hostId: entry.hostId,
      name: host?.name ?? null,
      origin: effectiveOrigin,
      ...(host?.canonicalUrl ? { canonicalUrl: host.canonicalUrl } : {}),
      ...(host?.hostId ? { verifiedHostId: host.hostId, verified: true } : { verified: false }),
    };
  });

  ipcMain.handle("host:set-auth-token", (event, payload: unknown): IpcResult => {
    const resolved = resolveSenderHostView(event, payloadFieldHostId(payload));
    if (!resolved.ok) return { ok: false, error: resolved.error };
    if (typeof payload !== "object" || payload === null || !("token" in payload)) {
      return { ok: false, error: "Invalid request" };
    }
    const rawToken = (payload as { token: unknown }).token;
    if (rawToken === null || rawToken === "") {
      hostAuthTokens.delete(resolved.entry.hostId);
      return { ok: true };
    }
    if (typeof rawToken !== "string" || rawToken.length > 4096 || /[\r\n\0]/.test(rawToken)) {
      return { ok: false, error: "Invalid token" };
    }
    const trimmed = rawToken.trim();
    if (trimmed === "") {
      hostAuthTokens.delete(resolved.entry.hostId);
    } else {
      hostAuthTokens.set(resolved.entry.hostId, trimmed);
    }
    return { ok: true };
  });

  ipcMain.handle(
    "welcome:test-host",
    async (event, rawUrl: unknown): Promise<PingResult> => {
      if (!isWelcomeSender(event)) return { ok: false, error: "Not allowed" };
      if (typeof rawUrl !== "string") return { ok: false, error: "Invalid request" };
      const normalized = normalizeOrigin(rawUrl);
      if (!normalized.ok) return normalized;
      return pingServer(normalized.origin);
    },
  );

  ipcMain.handle("welcome:add-host", (event, payload: unknown): IpcResult => {
    if (!isWelcomeSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseAddPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    const normalized = normalizeOrigin(parsed.url);
    if (!normalized.ok) return normalized;
    reconcileHostsYaml();
    const existing = findHostByIdentity(
      loadHosts(userDataDir(), resolveHostsYamlPath()),
      normalized.origin,
      parsed.canonicalUrl,
      parsed.hostId,
    );
    if (existing) return { ok: false, error: duplicateIdentityError(existing) };
    const result = addHost(userDataDir(), parsed.name, normalized.origin, {
      hostId: parsed.hostId,
      canonicalUrl: parsed.canonicalUrl,
      instanceColor: parsed.instanceColor,
      yamlPath: resolveHostsYamlPath(),
    });
    if (!result.ok) return result;
    invalidateHostsCache();
    lastSyncedHostsList = result.list;
    ensureHostsYamlWatcher();
    return switchToHost(win, result.host.id); // attaches the fresh view + rebuilds the menu
  });

  // Normal-window add mode only: recover mode has no Cancel (its add form
  // folds in place), so an in-view recover sender is refused.
  ipcMain.handle("welcome:cancel", (event): IpcResult => {
    if (!isWelcomeSender(event) || isRecoverSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (win) showActive(win);
    return { ok: true };
  });

  // daemon:* — shell-page-only surface (the menu calls the same functions
  // main-side). Every action is user-initiated; there is no auto-start.
  ipcMain.handle("daemon:status", async (event): Promise<DaemonStatusResult> => {
    if (!await isDaemonSender(event)) return { ok: false, error: "Not allowed" };
    return probeDaemonStatus();
  });

  ipcMain.handle("daemon:start", async (event): Promise<DaemonActionResult> => {
    if (!await isDaemonSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return startAndConnectLocal(win);
  });

  ipcMain.handle("daemon:restart", async (event): Promise<DaemonActionResult> => {
    if (!await isDaemonSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    // The renderer restart is only reached from recovery surfaces (wedged
    // welcome card, dead-host recover page) — those want the full bounce.
    return restartAndConnectLocal(win, true);
  });

  ipcMain.handle("daemon:stop", async (event): Promise<DaemonActionResult> => {
    if (!await isDaemonSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return confirmAndStopDaemon(win);
  });

  ipcMain.handle("recover:retry", (event): IpcResult => {
    const sender = recoverSender(event);
    if (!sender) return { ok: false, error: "Not allowed" };
    const { entry, host } = sender;
    void entry.handle.webContents.loadURL(host.url + (host.lastPath ?? ""));
    return { ok: true };
  });

  ipcMain.handle("recover:state", async (event): Promise<RecoverStateResult> => {
    const sender = recoverSender(event);
    if (!sender) return { ok: false, error: "Not allowed" };
    const { host } = sender;
    const localOrigin = await localDaemonOrigin();
    let status: DaemonStatus | null = null;
    if (host.id !== DEV_HOST_ID && process.platform !== "win32") {
      const probe = await probeDaemonStatus();
      if (probe.ok) status = probe.status;
    }
    const facts = recoverFacts({ ...host, devSentinel: host.id === DEV_HOST_ID }, process.platform, localOrigin, status);
    return {
      ok: true,
      state: {
        host: {
          name: host.name,
          origin: host.url,
          shortOrigin: shortOrigin(host.url),
          stored: host.id !== DEV_HOST_ID,
        },
        variant: facts.variant,
        kind: facts.kind,
        copy: recoverCopy(host, facts, PRODUCT_NAME),
        cycleHint: recoverCycleHint(process.platform),
        canAutostart: canAutostartAtBoot(process.platform),
      },
    };
  });

  ipcMain.handle("recover:host-health", async (event): Promise<RecoverHealthResult> => {
    const sender = recoverSender(event);
    if (!sender) return { ok: false, error: "Not allowed" };
    const alternates = loadHosts(userDataDir()).hosts.filter((host) => host.id !== sender.host.id);
    const probes = await Promise.all(alternates.map(async (host) => {
      const ping = await pingServer(host.url, RECOVER_HOST_HEALTH_TIMEOUT_MS);
      return [host.id, ping.ok] as const;
    }));
    return { ok: true, health: Object.fromEntries(probes) };
  });

  ipcMain.handle("recover:use-local", async (event, autostart: unknown): Promise<DaemonActionResult> => {
    const sender = recoverSender(event);
    if (!sender || await recoverKindFor(sender.host) !== "local") {
      return { ok: false, error: "Not allowed" };
    }
    const { win, host } = sender;
    let autostartError: string | null = null;
    const started = await startAndConnectLocal(win, async (origin, _hostname) => {
      if (autostart === true) {
        const probe = await probeDaemonStatus();
        const autostartArgs =
          probe.ok && probe.status.installed && probe.status.mode === "supervised"
            ? ["daemon", "supervise", "on", "--json"]
            : ["daemon", "autostart", "on"];
        const registered = await runRk(autostartArgs, GRID_DAEMON_TIMEOUT_MS);
        if (!registered.ok) autostartError = registered.error;
      }
      const existing = findHostByOrigin(loadHosts(userDataDir()), origin);
      const target = existing && existing.id !== host.id ? existing : host;
      if (target.id !== host.id) {
        const switched = switchToHost(win, target.id);
        if (switched.ok) reloadFailedView(win.id, target);
        return switched;
      }
      if (target.url !== origin) {
        setHostUrl(userDataDir(), host.id, origin, resolveHostsYamlPath());
        hostProxyStates.delete(host.id);
        closeHostProxyListener(host.id);
        destroyHostViews(host.id);
        rebuildMenu();
        const updated = hostForView(host.id);
        if (!updated) return { ok: false, error: "Unknown host" };
        attachHostView(win, updated);
        return { ok: true };
      }
      const switched = switchToHost(win, host.id);
      if (switched.ok) reloadFailedView(win.id, host);
      return switched;
    });
    // The daemon is healthy, so the page connects (and the health poll would
    // navigate it away regardless) — an on-page error would be erased. The
    // autostart failure is reported in a window-parented dialog instead,
    // without undoing the successful start/connect.
    if (started.ok && autostartError !== null && !win.isDestroyed()) {
      void dialog.showMessageBox(win, {
        type: "warning",
        buttons: ["OK"],
        message: "The daemon started, but start at boot could not be enabled",
        detail: autostartError,
      });
    }
    return started;
  });

  ipcMain.handle("recover:set-url", (event, rawUrl: unknown): IpcResult => {
    const sender = recoverSender(event);
    if (!sender || sender.host.id === DEV_HOST_ID) return { ok: false, error: "Not allowed" };
    const { win, host } = sender;
    if (typeof rawUrl !== "string") return { ok: false, error: "Invalid request" };
    const normalized = normalizeOrigin(rawUrl);
    if (!normalized.ok) return normalized;
    if (host.url !== normalized.origin) {
      setHostUrl(userDataDir(), host.id, normalized.origin, resolveHostsYamlPath());
      hostProxyStates.delete(host.id);
      closeHostProxyListener(host.id);
      destroyHostViews(host.id);
      rebuildMenu();
    }
    const updated = hostForView(host.id);
    if (!updated) return { ok: false, error: "Unknown host" };
    if (host.url === normalized.origin) {
      void sender.entry.handle.webContents.loadURL(updated.url + (updated.lastPath ?? ""));
      return { ok: true };
    }
    attachHostView(win, updated);
    return { ok: true };
  });

  ipcMain.handle("recover:remove", (event): IpcResult => {
    const sender = recoverSender(event);
    if (!sender || sender.host.id === DEV_HOST_ID) return { ok: false, error: "Not allowed" };
    removeHostEverywhere(sender.host.id);
    return { ok: true };
  });

  // servers:* — the web SPA's contract (app/frontend/src/lib/shell.ts): the
  // channel names AND the `servers` envelope key stay, even though the
  // entries are hosts shell-side.
  ipcMain.handle("servers:list", (event): ServersListResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    reconcileHostsYaml();
    // Join the store projection with the view registry: a host with a live
    // view (in ANY window) whose last `badge:set` report was > 0 carries
    // `waiting` (the amber dot on its square); `nameplate:set` reports join
    // as `machine`/`os`/`agents` for the hover preview; `current` marks the
    // host the ASKING view shows (the cosmetic `active` record can name
    // another window's host). Never-visited hosts and zero counts omit the
    // fields. The strips refetch on `servers:changed`.
    return { ok: true, servers: buildHostInfosForSender(event.sender.id) };
  });

  ipcMain.handle("servers:switch", (event, id: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string") return { ok: false, error: "Invalid request" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return switchToHost(win, id);
  });

  // servers:add — the SPA dropdown's `+ Add Host…` footer. Navigation-only
  // (no payload, no store write): it opens the welcome page in add mode via
  // the same openAddHost path the Hosts menu item takes; the actual
  // registration still happens through the welcome page's own gated
  // `welcome:add-host` flow.
  ipcMain.handle("servers:add", (event): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return openAddHost(win);
  });

  // servers:add-direct — the SPA's in-place Add Host dialog (additive
  // channel; older SPAs only ever call servers:add). ONE invoke runs the
  // welcome page's whole test-host → add-host chain — normalize, health-ping,
  // persist, switch in the sender's window — so a failure can never land in a
  // half-state (pinged but not persisted, or persisted unpinged) and the
  // sandboxed renderer needs no cross-origin fetch. A blank name derives
  // from the ping's hostname (addHost's own empty-name rule then falls back
  // to the origin) — the welcome add form's exact behavior.
  ipcMain.handle("servers:add-direct", async (event, payload: unknown): Promise<IpcResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseAddPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    const normalized = normalizeOrigin(parsed.url);
    if (!normalized.ok) return normalized;
    reconcileHostsYaml();
    const preMatch = findHostByIdentity(
      loadHosts(userDataDir(), resolveHostsYamlPath()),
      normalized.origin,
    );
    if (preMatch) return { ok: false, error: duplicateIdentityError(preMatch) };
    const ping = await pingServer(normalized.origin);
    if (!ping.ok) return { ok: false, error: ping.error };
    const postMatch = findHostByIdentity(
      loadHosts(userDataDir(), resolveHostsYamlPath()),
      normalized.origin,
      ping.canonicalUrl,
      ping.hostId,
    );
    if (postMatch) return { ok: false, error: duplicateIdentityError(postMatch) };
    const added = addHost(
      userDataDir(),
      parsed.name.trim() || ping.instanceName || shortHostLabel(ping.hostname),
      normalized.origin,
      {
        hostId: ping.hostId,
        canonicalUrl: ping.canonicalUrl,
        instanceColor: ping.instanceColor,
        yamlPath: resolveHostsYamlPath(),
      },
    );
    if (!added.ok) return added;
    invalidateHostsCache();
    lastSyncedHostsList = added.list;
    ensureHostsYamlWatcher();
    return switchToHost(win, added.host.id); // attaches the fresh view + rebuilds the menu
  });

  // servers:reorder — move-by-id ({id, toIndex}); a full-array payload would
  // trust renderer-supplied order, so only the immutable id + target index
  // cross the bridge. List order IS the native menu's accelerator map, so a
  // committed move rebuilds the menu to re-derive the ⌥⌘1–9/⇧Ctrl+1–9
  // bindings. An unknown id is the store's no-op convention (still ok — the
  // rebuild is harmless), not an error.
  ipcMain.handle("servers:reorder", (event, payload: unknown): IpcResult => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseReorderPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    moveHost(userDataDir(), parsed.id, parsed.toIndex);
    rebuildMenu();
    return { ok: true };
  });

  // servers:remove — the SPA dropdown's per-row Disconnect with the SHELL
  // confirming: the semantics this channel SHIPPED with (v3.17.11), frozen —
  // it routes into the confirmAndRemoveHost path the native Hosts → Remove
  // item calls (Cancel-default native dialog, then the shared removal tail).
  // A v3.17.11-era page invokes it with no dialog of its own, so the native
  // dialog here is that page's ONLY confirmation. User-cancel and an unknown
  // id both resolve ok — cancel is a successful no-op, matching reorder.
  ipcMain.handle("servers:remove", async (event, id: unknown): Promise<IpcResult> => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string") return { ok: false, error: "Invalid request" };
    await confirmAndRemoveHost(id, senderWindow(event));
    return { ok: true };
  });

  // servers:remove-confirmed — the ADDITIVE already-confirmed variant for
  // newer SPAs that confirm with their own themed dialog before invoking
  // (exactly one dialog per intent): no native dialog, straight into the
  // shared removal tail. Changing servers:remove's meaning instead would
  // strip a released page of its only confirmation — the two-sided skew
  // contract is why this is a new channel, not new semantics.
  ipcMain.handle("servers:remove-confirmed", (event, id: unknown): IpcResult => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string") return { ok: false, error: "Invalid request" };
    removeHostEverywhere(id);
    return { ok: true };
  });

  // servers:rename — the SPA dropdown's inline row edit. Host names appear
  // in the native Hosts-menu radio labels and `Remove "<name>"…` items, so a
  // committed rename rebuilds the menu unconditionally (unknown id and no-op
  // values included — the rebuild is harmless, the store no-ops).
  ipcMain.handle("servers:rename", (event, payload: unknown): IpcResult => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseRenamePayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const next = setHostName(userDataDir(), parsed.id, parsed.name, resolveHostsYamlPath());
    invalidateHostsCache();
    lastSyncedHostsList = next;
    rebuildMenu();
    return { ok: true };
  });

  // servers:set-url — the SPA Edit Host dialog's URL field (additive channel,
  // the rename template). The origin is normalized HERE (the store mutator
  // takes it pre-validated); a change re-points the registration, drops the
  // old-origin lastPath store-side, and destroys the host's view so the next
  // visit loads the new origin — when that host is the one DISPLAYED, the
  // window re-attaches immediately so it never sits on a destroyed view. The
  // menu rebuild refreshes registered-origin-derived state everywhere.
  ipcMain.handle("servers:set-url", (event, payload: unknown): IpcResult => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseSetUrlPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const normalized = normalizeOrigin(parsed.url);
    if (!normalized.ok) return normalized;
    const before = loadHosts(userDataDir()).hosts.find((h) => h.id === parsed.id);
    if (!before || before.url === normalized.origin) return { ok: true };
    setHostUrl(userDataDir(), parsed.id, normalized.origin, resolveHostsYamlPath());
    hostProxyStates.delete(parsed.id); // the proxy mode re-derives lazily on
    // the next ensure against the NEW origin
    closeHostProxyListener(parsed.id);
    destroyHostViews(parsed.id); // stale views die in EVERY window — the
    // per-window fallback (first remaining host or welcome) keeps any window
    // that displayed this host off a destroyed view
    rebuildMenu();
    return { ok: true };
  });

  // shell:new-window — the New Window bridge channel (the SPA's ⌘N binding
  // is the consumer). Gated exactly like `servers:*`; routes to the SAME
  // duplicate-of-current-window function the menu item calls.
  ipcMain.handle("shell:new-window", (event): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    openDuplicateWindow(senderWindow(event));
    return { ok: true };
  });

  // shell:popout — the SPA's Pop out verb: open the validated `?pop=` route
  // as a same-host shell window (the window-open policy stays ALL-EXTERNAL;
  // a route remainder resolved against the SENDER host's origin makes a
  // cross-origin target unrepresentable). Dedupe: a live popout of the same
  // (opener, host, route) is focused (restored when minimized), not
  // duplicated — another opener window gets its OWN popout.
  ipcMain.handle("shell:popout", (event, payload: unknown): PopoutResult => {
    const resolved = resolveSenderHostView(event, payloadFieldHostId(payload));
    if (!resolved.ok) return { ok: false, error: resolved.error };
    const host = resolved.entry;
    const opener = windows.get(host.windowId);
    const viewHost = hostForView(host.hostId);
    if (!opener || opener.isDestroyed() || !viewHost) {
      return { ok: false, error: "No host view" };
    }
    const workArea = screen.getPrimaryDisplay().workAreaSize;
    const parsed = parsePopoutPayload(stripPayloadHostId(payload), viewHost.url, {
      width: workArea.width,
      height: workArea.height,
    });
    if (!parsed) return { ok: false, error: "Invalid request" };
    const existing = findPopoutWindow(popouts, opener.id, host.hostId, parsed.route);
    if (existing !== null) {
      const win = windows.get(existing);
      if (win && !win.isDestroyed()) {
        if (win.isMinimized()) win.restore();
        win.focus();
        return { ok: true, windowId: existing };
      }
      popouts.delete(existing); // a stale record outliving its window
    }
    const win = createWindow({ width: parsed.width, height: parsed.height });
    popouts.set(win.id, {
      openerWindowId: opener.id,
      hostId: host.hostId,
      route: parsed.route,
    });
    attachHostView(win, viewHost, parsed.route);
    return { ok: true, windowId: win.id };
  });

  // shell:close-window — the Close Window bridge channel (the SPA's ⇧⌘W
  // binding is the consumer). Gated exactly like `shell:new-window`; closes
  // the SENDER's window — not the focused one (a chord handled in a
  // non-focused view must close the window it was pressed in).
  ipcMain.handle("shell:close-window", (event): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    senderWindow(event)?.close();
    return { ok: true };
  });

  // badge:* — the SPA's waiting-agent count report, gated exactly like
  // `servers:*` (registered host origins + welcome). Structurally validated:
  // only a non-negative integer reaches the OS badge surface. Counts are
  // cached PER (window, host) view (resolved from the sender's webContents
  // id — origins can be shared by several entries); the PAINTED surface is
  // the aggregate over the distinct displayed hosts, recomputed on every
  // cache write. Non-view senders (the welcome page, a destroyed view's late
  // report) cache nothing — the aggregate is derived from displayed views
  // only, so there is no direct-paint branch.
  ipcMain.handle("badge:set", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    let count: unknown = payload;
    let hostId: unknown;
    if (typeof payload === "object" && payload !== null && "count" in payload) {
      count = (payload as { count: unknown }).count;
      hostId = payloadFieldHostId(payload);
    }
    if (typeof count !== "number" || !Number.isInteger(count) || count < 0) {
      return { ok: false, error: "Invalid request" };
    }
    const resolved = resolveSenderHostView(event, hostId);
    if (!resolved.ok) {
      if (!bundledUiEnabled && findViewByWebContentsId(views, event.sender.id) === null) {
        return { ok: true };
      }
      return { ok: false, error: resolved.error };
    }
    const entry = resolved.entry;
    views = setViewBadge(views, entry.windowId, entry.hostId, count);
    repaintBadge(); // a cache change moves the aggregate when that host is displayed
    notifyServersChanged(); // the host's square shows the count as an amber dot
    return { ok: true };
  });

  // nameplate:set — the SPA's report of its host's machine/os/agent count for
  // the strip's hover preview of a BACKGROUND host (the badge:set shape:
  // sender-gated, view-resolved, cached in memory on the view entry, never
  // persisted). Strictly validated whole-or-nothing; non-view senders cache
  // nothing.
  ipcMain.handle("nameplate:set", (event, payload: unknown): IpcResult => {
    const resolved = resolveSenderHostView(event, payloadFieldHostId(payload));
    if (!resolved.ok) {
      if (!bundledUiEnabled && isHostsSender(event) && findViewByWebContentsId(views, event.sender.id) === null) {
        return { ok: true };
      }
      return { ok: false, error: resolved.error };
    }
    const report = parseNameplateReport(stripPayloadHostId(payload));
    if (report === null) return { ok: false, error: "Invalid request" };
    const entry = resolved.entry;
    views = setViewNameplate(views, entry.windowId, entry.hostId, report);
    notifyServersChanged();
    return { ok: true };
  });

  // Registered hosts share app preferences. Validate each value in main and
  // persist before broadcasting to every host view, including detached views.
  ipcMain.handle("prefs:get", (event): { ok: true; prefs: ReturnType<typeof loadPrefs> } | { ok: false; error: string } => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    return { ok: true, prefs: loadPrefs(userDataDir()) };
  });

  ipcMain.handle("prefs:set", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof payload !== "object" || payload === null ||
        !("key" in payload) || typeof payload.key !== "string" || !("value" in payload)) {
      return { ok: false, error: "Invalid request" };
    }
    const next = setPref(userDataDir(), payload.key, payload.value);
    if (next === null) return { ok: false, error: "Invalid request" };
    for (const channel of prefChangeChannels([payload.key])) broadcastToHostViews(channel, next);
    return { ok: true };
  });

  // view:zoom-change — the page asks for an app-zoom step; main keeps owning
  // the step size, clamping, persistence and the `view:zoom-changed` broadcast.
  ipcMain.handle("view:zoom-change", (event, step: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseZoomStep(step);
    if (parsed === null) return { ok: false, error: "Invalid request" };
    changeAppZoom(zoomChangeFor(parsed));
    return { ok: true };
  });

  ipcMain.handle("prefs:seed", (event, entries: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const result = seedViewerPrefs(userDataDir(), entries);
    if (result === null) return { ok: false, error: "Invalid request" };
    for (const channel of prefChangeChannels(result.changedKeys)) broadcastToHostViews(channel, result.prefs);
    return { ok: true };
  });

  // canonical-url:set — the SPA's report of its live canonical URL (`""` to
  // clear, or a strict http(s) bare origin), persisted to hosts.json (and
  // hosts.yaml for direct-remote entries) for self/duplicate dedupe and
  // cross-host copy/share.
  ipcMain.handle("canonical-url:set", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    let url: unknown = payload;
    let hostId: unknown;
    if (typeof payload === "object" && payload !== null && "url" in payload) {
      url = (payload as { url: unknown }).url;
      hostId = payloadFieldHostId(payload);
    }
    const resolved = resolveSenderHostView(event, hostId);
    if (!resolved.ok) {
      if (!bundledUiEnabled && findViewByWebContentsId(views, event.sender.id) === null) {
        return { ok: true };
      }
      return { ok: false, error: resolved.error };
    }
    if (typeof url !== "string") return { ok: false, error: "Invalid request" };
    const trimmed = url.trim();
    let normalizedUrl = "";
    if (trimmed !== "") {
      const norm = normalizeStrictOrigin(trimmed);
      if (!norm.ok) return { ok: false, error: "Invalid request" };
      normalizedUrl = norm.origin;
    }
    const entry = resolved.entry;
    setHostCanonicalUrl(userDataDir(), entry.hostId, normalizedUrl, resolveHostsYamlPath());
    notifyServersChanged();
    if (normalizedUrl !== "") {
      const hostEntry = loadHosts(userDataDir()).hosts.find((h) => h.id === entry.hostId);
      if (hostEntry && canAutoSwitchHostUrl(hostEntry, normalizedUrl)) {
        void tryAutoSwitchHostUrl(entry.hostId, normalizedUrl);
      }
    }
    return { ok: true };
  });

  // host-identity:set — the SPA's live report of its resolved display name
  // (`instance_name || shortHostLabel(hostname)`). Updates cached host name in
  // hosts.yaml + hosts.json subject to `!entry.nameOverride` (unless
  // `hasInstanceName` is true).
  ipcMain.handle("host-identity:set", (event, payload: unknown): IpcResult => {
    const resolved = resolveSenderHostView(event, payloadFieldHostId(payload));
    if (!resolved.ok) {
      if (!bundledUiEnabled && isHostsSender(event) && findViewByWebContentsId(views, event.sender.id) === null) {
        return { ok: true };
      }
      return { ok: false, error: resolved.error };
    }
    const parsed = parseHostIdentityPayload(stripPayloadHostId(payload));
    if (!parsed) return { ok: false, error: "Invalid request" };
    const entry = resolved.entry;
    const refreshed = refreshCachedHostName(
      userDataDir(),
      entry.hostId,
      parsed.displayName,
      resolveHostsYamlPath(),
      { forceInstanceName: parsed.hasInstanceName },
    );
    if (refreshed.changed) {
      rebuildMenu();
    }
    return { ok: true };
  });

  // tailscale:expect-rename — pre-registers an expected `https://*.ts.net`
  // origin before the SPA posts `/api/tailscale/rename` so Desktop Shell can
  // poll the new listener for up to 30 s, migrate `hosts.yaml` + `hosts.json`,
  // and reload live views onto the new origin even if `/ws/state` drops.
  ipcMain.handle("tailscale:expect-rename", (event, payload: unknown): IpcResult => {
    let expectedOrigin: unknown = payload;
    let hostId: unknown;
    if (typeof payload === "object" && payload !== null && "expectedOrigin" in payload) {
      expectedOrigin = (payload as { expectedOrigin: unknown }).expectedOrigin;
      hostId = payloadFieldHostId(payload);
    }
    const resolved = resolveSenderHostView(event, hostId);
    if (!resolved.ok) return { ok: false, error: resolved.error };
    const entry = resolved.entry;
    const normalizedOrigin = parseExpectRenameOrigin(expectedOrigin);
    if (!normalizedOrigin) return { ok: false, error: "Invalid request" };
    const existing = loadHosts(userDataDir()).hosts.find((h) => h.id === entry.hostId);
    if (!shouldStartTailscaleRenameHandoff(existing, normalizedOrigin)) {
      return { ok: true };
    }
    startTailscaleRenameHandoff(entry.hostId, normalizedOrigin);
    return { ok: true };
  });

  // hosts:* — Settings → Hosts (`scope="app"` in Desktop Shell).
  // Reads and mutates THIS computer's shared `hosts.yaml` + `prefs.json`
  // from main process with CORS-free /api/health probing and non-switching add.
  ipcMain.handle("hosts:list", (event): HostsListResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    reconcileHostsYaml();
    const list = loadHosts(userDataDir(), resolveHostsYamlPath());
    return {
      ok: true,
      hosts: buildHostInfosForSender(event.sender.id),
      ...(list.retiredSshHosts && list.retiredSshHosts.length > 0
        ? { retiredSshHosts: list.retiredSshHosts }
        : {}),
      ...(list.legacyReviews && list.legacyReviews.length > 0
        ? { legacyReviews: list.legacyReviews }
        : {}),
      ...(list.yamlError ? { yamlError: list.yamlError } : {}),
    };
  });

  ipcMain.handle("hosts:add", async (event, payload: unknown): Promise<HostsAddResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseHostsAddPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const normalized = normalizeOrigin(parsed.url);
    if (!normalized.ok) return normalized;

    reconcileHostsYaml();
    const currentList = loadHosts(userDataDir(), resolveHostsYamlPath());
    const preMatch = findHostByIdentity(currentList, normalized.origin);
    if (preMatch) return { ok: false, error: duplicateIdentityError(preMatch) };

    const ping = await pingServer(normalized.origin, HEALTH_TIMEOUT_MS);
    if (ping.ok) {
      const postMatch = findHostByIdentity(
        loadHosts(userDataDir(), resolveHostsYamlPath()),
        normalized.origin,
        ping.canonicalUrl,
        ping.hostId,
      );
      if (postMatch) return { ok: false, error: duplicateIdentityError(postMatch) };

      const derivedName = ping.instanceName || shortHostLabel(ping.hostname);
      const displayName = parsed.name || derivedName || normalized.origin;
      const added = addHost(userDataDir(), displayName, normalized.origin, {
        hostId: ping.hostId,
        canonicalUrl: ping.canonicalUrl,
        instanceColor: ping.instanceColor,
        setActive: parsed.switchToHost,
        yamlPath: resolveHostsYamlPath(),
      });
      if (!added.ok) return added;
      invalidateHostsCache();
      lastSyncedHostsList = added.list;
      ensureHostsYamlWatcher();
      rebuildMenu();
      if (parsed.switchToHost) {
        const win = senderWindow(event);
        if (win) switchToHost(win, added.host.id);
      }
      const info = hostInfos(added.list).find((h) => h.id === added.host.id) ?? {
        id: added.host.id,
        name: added.host.name,
        url: added.host.url,
        active: added.list.activeId === added.host.id,
      };
      return { ok: true, host: info };
    }

    if (ping.certError || ping.versionIncompatible) {
      return { ok: false, error: ping.error };
    }

    // Either client can save an address offline (missing host_id = unverified).
    const added = addHost(userDataDir(), parsed.name, normalized.origin, {
      setActive: parsed.switchToHost,
      yamlPath: resolveHostsYamlPath(),
    });
    if (!added.ok) return added;
    invalidateHostsCache();
    lastSyncedHostsList = added.list;
    ensureHostsYamlWatcher();
    rebuildMenu();
    if (parsed.switchToHost) {
      const win = senderWindow(event);
      if (win) switchToHost(win, added.host.id);
    }
    const info = hostInfos(added.list).find((h) => h.id === added.host.id) ?? {
      id: added.host.id,
      name: added.host.name,
      url: added.host.url,
      active: added.list.activeId === added.host.id,
    };
    return {
      ok: true,
      host: info,
      warning: `Added offline (unverified) — ${ping.error}`,
    };
  });

  ipcMain.handle("hosts:remove", (event, id: unknown): IpcResult => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string") return { ok: false, error: "Invalid request" };
    removeHostEverywhere(id);
    return { ok: true };
  });

  ipcMain.handle("hosts:switch", (event, id: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string") return { ok: false, error: "Invalid request" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return switchToHost(win, id);
  });

  ipcMain.handle("hosts:configure", (event, id: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string") return { ok: false, error: "Invalid request" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return switchToHost(win, id, { settingsTab: "hosts" });
  });

  ipcMain.handle("hosts:open-path", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (
      typeof payload !== "object" ||
      payload === null ||
      !("hostId" in payload) ||
      typeof payload.hostId !== "string" ||
      !("path" in payload)
    ) {
      return { ok: false, error: "Invalid request" };
    }
    const path = validateOpenPath(payload.path);
    if (!path) return { ok: false, error: "Invalid request" };
    reconcileHostsYaml();
    const win = senderWindow(event);
    return openHostPath(win, payload.hostId, path);
  });

  ipcMain.handle("hosts:set-url", async (event, payload: unknown): Promise<HostsSetUrlResult> => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    const parsed = parseSetUrlPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const normalized = normalizeOrigin(parsed.url);
    if (!normalized.ok) return normalized;

    reconcileHostsYaml();
    const existing = loadHosts(userDataDir(), resolveHostsYamlPath()).hosts.find(
      (h) => h.id === parsed.id,
    );
    if (!existing) return { ok: false, error: "Unknown host" };

    const ping = await pingServer(normalized.origin, HEALTH_TIMEOUT_MS);
    if (!ping.ok) return { ok: false, error: ping.error };

    const migrated = migrateHostUrl(
      userDataDir(),
      existing.id,
      normalized.origin,
      resolveHostsYamlPath(),
      ping.canonicalUrl ?? normalized.origin,
      ping.hostId,
    );
    if (!migrated.ok) return migrated;

    invalidateHostsCache();
    lastSyncedHostsList = migrated.list;
    if (migrated.host.id !== existing.id) {
      rekeyLiveHostState(existing.id, migrated.host.id);
    }
    if (!views.entries.some((e) => e.hostId === migrated.host.id)) {
      hostProxyStates.delete(migrated.host.id);
      closeHostProxyListener(migrated.host.id);
    }
    rebuildMenu();
    return { ok: true, url: migrated.host.url };
  });

  ipcMain.handle("hosts:probe", async (event, rawUrl: unknown): Promise<PingResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof rawUrl !== "string") return { ok: false, error: "Invalid request" };
    const normalized = normalizeOrigin(rawUrl);
    if (!normalized.ok) return normalized;
    return pingServer(normalized.origin, HEALTH_TIMEOUT_MS);
  });

  ipcMain.handle("hosts:check", async (event, ids: unknown): Promise<HostsCheckResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const filterIds = parseHostsCheckIdsPayload(ids);
    if (filterIds === null) return { ok: false, error: "Invalid request" };
    reconcileHostsYaml();
    const idSet = filterIds !== undefined ? new Set(filterIds) : null;
    const targets = loadHosts(userDataDir(), resolveHostsYamlPath()).hosts.filter(
      (h) => idSet === null || idSet.has(h.id),
    );
    let registryUpdated = false;
    const results = await mapWithConcurrency(targets, HOSTS_CHECK_CONCURRENCY, async (host) => {
      const ping = await pingServer(host.url, HEALTH_TIMEOUT_MS, { hostId: host.id });
      if (!ping.ok) {
        const failureClass: TransportFailureClass = classifyTransportError(ping.error);
        return {
          id: host.id,
          name: host.name,
          url: host.url,
          reachable: false,
          ...(host.hostId ? { hostId: host.hostId, verified: true } : { verified: false }),
          failureClass,
          error: ping.error,
        };
      }

      // Verify identity and refresh cached name + instance_color (including clears!).
      const reconciled = reconcileHostHealth(
        userDataDir(),
        host.id,
        {
          hostId: ping.hostId,
          hostname: ping.hostname,
          instanceName: ping.instanceName,
          instanceColor: ping.instanceColor,
          canonicalUrl: host.isLocal ? (ping.canonicalUrl ?? "") : ping.canonicalUrl,
        },
        resolveHostsYamlPath(),
      );
      if (!reconciled.ok) {
        return {
          id: host.id,
          name: host.name,
          url: host.url,
          reachable: false,
          ...(host.hostId ? { hostId: host.hostId, verified: true } : { verified: false }),
          idConflict: reconciled.conflict,
          error: reconciled.error,
        };
      }
      if (reconciled.changed) {
        registryUpdated = true;
      }
      if (reconciled.promotedFrom) {
        rekeyLiveHostState(reconciled.promotedFrom, reconciled.id);
      }

      const activeEntry = reconciled.host;
      if (ping.canonicalUrl && canAutoSwitchHostUrl(activeEntry, ping.canonicalUrl)) {
        const switched = await tryAutoSwitchHostUrl(activeEntry.id, ping.canonicalUrl);
        if (switched.switched) {
          return {
            id: activeEntry.id,
            name: activeEntry.name,
            url: switched.url,
            reachable: true,
            ...(activeEntry.hostId ? { hostId: activeEntry.hostId, verified: true } : { verified: false }),
            latencyMs: ping.latencyMs,
            ...(ping.version !== undefined ? { version: ping.version } : {}),
            canonicalUrl: ping.canonicalUrl,
            ...(activeEntry.instanceColor !== undefined ? { instanceColor: activeEntry.instanceColor } : {}),
            autoSwitched: true,
            ...(switched.previousUrl !== undefined ? { previousUrl: switched.previousUrl } : {}),
          };
        }
      }

      const drift =
        ping.canonicalUrl !== undefined &&
        (isLoopbackOrigin(activeEntry.url)
          ? activeEntry.canonicalUrl !== undefined && ping.canonicalUrl !== activeEntry.canonicalUrl
          : ping.canonicalUrl !== activeEntry.url);
      return {
        id: activeEntry.id,
        name: activeEntry.name,
        url: activeEntry.url,
        reachable: true,
        ...(activeEntry.hostId ? { hostId: activeEntry.hostId, verified: true } : { verified: false }),
        latencyMs: ping.latencyMs,
        ...(ping.version !== undefined ? { version: ping.version } : {}),
        ...(ping.canonicalUrl !== undefined ? { canonicalUrl: ping.canonicalUrl } : {}),
        ...(activeEntry.instanceColor !== undefined ? { instanceColor: activeEntry.instanceColor } : {}),
        ...(drift ? { drift: true } : {}),
      };
    });
    if (registryUpdated) {
      invalidateHostsCache();
      lastSyncedHostsList = loadHosts(userDataDir(), resolveHostsYamlPath());
      rebuildMenu();
      notifyServersChanged();
    }
    return { ok: true, results };
  });

  ipcMain.handle("hosts:replace-identity", async (event, id: unknown) => {
    if (!isHostsMutationSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof id !== "string" || id === "") return { ok: false, error: "Invalid request" };
    reconcileHostsYaml();
    const existing = loadHosts(userDataDir(), resolveHostsYamlPath()).hosts.find(
      (h) => h.id === id,
    );
    if (!existing) return { ok: false, error: "Unknown host" };
    const ping = await pingServer(existing.url, HEALTH_TIMEOUT_MS);
    if (!ping.ok) return { ok: false, error: ping.error };
    if (!ping.hostId) return { ok: false, error: "Target host did not report a durable host_id" };
    const replaced = replaceHostIdentity(
      userDataDir(),
      existing.id,
      {
        hostId: ping.hostId,
        hostname: ping.hostname,
        instanceName: ping.instanceName,
        instanceColor: ping.instanceColor,
        canonicalUrl: ping.canonicalUrl,
      },
      resolveHostsYamlPath(),
    );
    if (!replaced.ok) return replaced;
    rekeyLiveHostState(replaced.previousId, replaced.host.id);
    rebuildMenu();
    notifyServersChanged();
    const info = hostInfos(replaced.list).find((h) => h.id === replaced.host.id);
    return { ok: true, host: info };
  });

  ipcMain.handle("hosts:dismiss-retired-ssh", (event, target?: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (target !== undefined && typeof target !== "string") {
      return { ok: false, error: "Invalid request" };
    }
    const next = dismissRetiredSshHost(userDataDir(), target, resolveHostsYamlPath());
    invalidateHostsCache();
    lastSyncedHostsList = next;
    notifyServersChanged();
    return { ok: true };
  });

  ipcMain.handle("hosts:prefetch", async (event, hostId: unknown) => {
    if (!isHostsSender(event)) return { ok: false, status: 403, error: "Not allowed" };
    if (typeof hostId !== "string" || hostId.trim() === "") {
      return { ok: false, status: 400, error: "Invalid hostId" };
    }
    reconcileHostsYaml();
    const list = loadHosts(userDataDir(), resolveHostsYamlPath());
    const host = list.hosts.find((h) => h.id === hostId || h.hostId === hostId);
    if (!host) {
      return { ok: false, status: 404, errorCode: "host_not_found", error: `Unknown host: ${hostId}` };
    }
    const route = classifyHostRoute(host.url, extraTailnetSuffix);
    if (route === "tailnet") {
      const desc = activeTransportDescriptor ?? refreshDescriptorSync();
      if (desc !== null && activeTransportDescriptor === null) {
        activeTransportDescriptor = desc;
      }
      if (desc === null) {
        recordHostTransportState(host.id, host.url, {
          status: "local_unavailable",
          failureClass: "local_transport_unavailable",
          error: "Local Grid tailnet service is not running",
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 503,
          errorCode: "local_transport_unavailable",
          error: "Local Grid tailnet service is not running",
        };
      }
    }

    const ses = hostSession(host.id);
    await ensureHostSessionTransport(host.id, host.url, { warmHealth: false });
    const headers: Record<string, string> = {
      Accept: "application/json",
      [GRID_API_VERSION_HEADER]: String(GRID_CLIENT_API_CURRENT),
    };
    const token = hostAuthTokens.get(host.id);
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }

    const startedAt = Date.now();
    try {
      const res = await sessionNetRequest(ses, `${host.url}/api/grid/workspace`, {
        timeoutMs: HEALTH_TIMEOUT_MS,
        headers,
        descriptor: route === "tailnet" ? activeTransportDescriptor : null,
      });
      const latencyMs = Math.max(1, Date.now() - startedAt);
      if (res.statusCode === 401) {
        recordHostTransportState(host.id, host.url, {
          status: "auth_required",
          error: "Authentication required (HTTP 401)",
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 401,
          errorCode: "unauthorized",
          error: "Host requires authentication (HTTP 401 Unauthorized)",
        };
      }
      if (res.statusCode === 426) {
        return {
          ok: false,
          status: 426,
          errorCode: "incompatible_api_version",
          error: "Host rejected API version (HTTP 426 Upgrade Required)",
        };
      }
      if (res.statusCode < 200 || res.statusCode >= 300) {
        recordHostTransportState(host.id, host.url, {
          status: "disconnected",
          failureClass: "remote_peer_unreachable",
          error: `HTTP ${res.statusCode}`,
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: res.statusCode,
          errorCode: `HTTP_${res.statusCode}`,
          error: `Workspace prefetch failed with HTTP ${res.statusCode}`,
        };
      }
      const workspaceData: unknown = JSON.parse(res.bodyText);
      // Enforce verified host_id match on background prefetch as well.
      if (
        host.hostId &&
        typeof workspaceData === "object" &&
        workspaceData !== null &&
        "workspace" in workspaceData
      ) {
        const wsObj = (workspaceData as { workspace?: { host_id?: unknown } }).workspace;
        if (typeof wsObj?.host_id === "string" && wsObj.host_id !== host.hostId) {
          recordHostTransportState(host.id, host.url, {
            status: "id_conflict",
            error: `Host reported identity ${wsObj.host_id}, expected ${host.hostId}`,
            lastErrorAt: Date.now(),
          });
          return {
            ok: false,
            status: 409,
            errorCode: "host_id_mismatch",
            error: `Host at ${host.url} reported identity ${wsObj.host_id}, expected ${host.hostId}`,
          };
        }
      }
      recordHostTransportState(host.id, host.url, {
        status: "connected",
        lastConnectedAt: Date.now(),
      });
      return { ok: true, workspaceData, latencyMs };
    } catch (err) {
      const cert = classifyTlsCertificateError(err);
      if (cert.isCertError) {
        recordHostTransportState(host.id, host.url, {
          status: "cert_error",
          failureClass: "tls_certificate_error",
          error: cert.message,
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 0,
          certError: true,
          errorCode: cert.code ?? "ERR_CERT_INVALID",
          error: cert.message,
        };
      }
      const errText = err instanceof Error ? err.message : String(err);
      const classified = classifyHostProbeFailure(
        errText,
        route,
        activeTransportDescriptor !== null,
      );
      if (classified.isLocalFailure) {
        void syncTransportState({ forceStatusQuery: true, reason: "probe_error" });
      }
      recordHostTransportState(host.id, host.url, {
        status: classified.status,
        failureClass: classified.failureClass,
        error: errText,
        lastErrorAt: Date.now(),
      });
      return {
        ok: false,
        status: 0,
        errorCode: classified.failureClass,
        error: errText,
      };
    }
  });

  ipcMain.handle("hosts:create-page", async (event, payload: unknown) => {
    if (!isHostsMutationSender(event)) {
      return { ok: false, status: 403, errorCode: "unauthorized", error: "Not allowed" };
    }
    const senderView = findViewByWebContentsId(views, event.sender.id);
    if (!senderView || senderView.hostId === OFFLINE_HOST_ID) {
      return { ok: false, status: 403, errorCode: "unauthorized", error: "Not allowed" };
    }
    const parsed = parseCreateHostPagePayload(payload, OFFLINE_HOST_ID);
    if (!parsed) {
      return {
        ok: false,
        status: 400,
        errorCode: "invalid_request",
        error: "Invalid create-page request",
      };
    }

    reconcileHostsYaml();
    const list = loadHosts(userDataDir(), resolveHostsYamlPath());
    const host = list.hosts.find((h) => h.id === parsed.hostId || h.hostId === parsed.hostId);
    if (!host || host.id === OFFLINE_HOST_ID) {
      return {
        ok: false,
        status: 404,
        errorCode: "host_not_found",
        error: `Host is no longer registered (${parsed.hostId})`,
      };
    }

    const route = classifyHostRoute(host.url, extraTailnetSuffix);
    if (route === "tailnet") {
      const desc = activeTransportDescriptor ?? refreshDescriptorSync();
      if (desc !== null && activeTransportDescriptor === null) {
        activeTransportDescriptor = desc;
      }
      if (desc === null) {
        recordHostTransportState(host.id, host.url, {
          status: "local_unavailable",
          failureClass: "local_transport_unavailable",
          error: "Local Grid tailnet service is not running",
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 503,
          errorCode: "local_transport_unavailable",
          error: "Local Grid tailnet service is not running",
        };
      }
    }

    const ses = hostSession(host.id);
    await ensureHostSessionTransport(host.id, host.url, { warmHealth: false });
    const baseHeaders: Record<string, string> = {
      Accept: "application/json",
      [GRID_API_VERSION_HEADER]: String(GRID_CLIENT_API_CURRENT),
    };
    const token = hostAuthTokens.get(host.id);
    if (token) {
      baseHeaders.Authorization = `Bearer ${token}`;
    }
    const descriptor = route === "tailnet" ? activeTransportDescriptor : null;

    try {
      // Preflight GET on the target host's isolated session to enforce host
      // identity, auth, TLS, API version, store health, and fresh rev before mutating.
      const preflight = await sessionNetRequest(ses, `${host.url}${GRID_V2_PATHS.workspace}`, {
        timeoutMs: HEALTH_TIMEOUT_MS,
        headers: baseHeaders,
        descriptor,
      });
      if (preflight.statusCode === 401) {
        recordHostTransportState(host.id, host.url, {
          status: "auth_required",
          error: "Authentication required (HTTP 401)",
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 401,
          errorCode: "unauthorized",
          error: `${host.name} requires authentication (HTTP 401 Unauthorized)`,
        };
      }
      if (preflight.statusCode === 426) {
        return {
          ok: false,
          status: 426,
          errorCode: "incompatible_api_version",
          error: `${host.name} rejected API version (HTTP 426 Upgrade Required)`,
        };
      }
      if (preflight.statusCode < 200 || preflight.statusCode >= 300) {
        const parsedErr = parseGridV2ErrorBody(
          preflight.bodyText,
          preflight.statusCode,
          `Could not reach ${host.name} (HTTP ${preflight.statusCode})`,
        );
        recordHostTransportState(host.id, host.url, {
          status: "disconnected",
          failureClass: "remote_peer_unreachable",
          error: parsedErr.error,
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: preflight.statusCode,
          errorCode: parsedErr.errorCode,
          error: parsedErr.error,
        };
      }

      let wsPayload: unknown;
      try {
        wsPayload = JSON.parse(preflight.bodyText);
      } catch {
        return {
          ok: false,
          status: 502,
          errorCode: "invalid_response",
          error: `${host.name} returned an invalid workspace response`,
        };
      }
      if (typeof wsPayload !== "object" || wsPayload === null) {
        return {
          ok: false,
          status: 502,
          errorCode: "invalid_response",
          error: `${host.name} returned an invalid workspace response`,
        };
      }
      if (Reflect.get(wsPayload, "store_state") === "corrupt") {
        const storeErr = Reflect.get(wsPayload, "error");
        return {
          ok: false,
          status: 500,
          errorCode: "store_corrupt",
          error:
            typeof storeErr === "string" && storeErr.trim() !== ""
              ? storeErr
              : `${host.name} store is corrupt`,
        };
      }
      const wsObj = Reflect.get(wsPayload, "workspace");
      if (
        typeof wsObj !== "object" ||
        wsObj === null ||
        typeof Reflect.get(wsObj, "rev") !== "number"
      ) {
        return {
          ok: false,
          status: 502,
          errorCode: "invalid_response",
          error: `${host.name} returned an incomplete workspace snapshot`,
        };
      }
      const reportedHostId = Reflect.get(wsObj, "host_id");
      if (host.hostId && typeof reportedHostId === "string" && reportedHostId !== host.hostId) {
        recordHostTransportState(host.id, host.url, {
          status: "id_conflict",
          error: `Host reported identity ${reportedHostId}, expected ${host.hostId}`,
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 409,
          errorCode: "host_id_mismatch",
          error: `Host at ${host.url} reported identity ${reportedHostId}, expected ${host.hostId}`,
        };
      }
      const expectedRev = Reflect.get(wsObj, "rev") as number;

      const postBody = JSON.stringify({
        expected_rev: expectedRev,
        ...(parsed.title !== undefined ? { title: parsed.title } : {}),
        select: parsed.select,
        tab: parsed.tab,
      });
      const res = await sessionNetRequest(ses, `${host.url}${GRID_V2_PATHS.pages}`, {
        method: "POST",
        timeoutMs: CREATE_HOST_PAGE_TIMEOUT_MS,
        headers: {
          ...baseHeaders,
          "Content-Type": "application/json",
        },
        body: postBody,
        descriptor,
      });
      if (res.statusCode === 401) {
        recordHostTransportState(host.id, host.url, {
          status: "auth_required",
          error: "Authentication required (HTTP 401)",
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 401,
          errorCode: "unauthorized",
          error: `${host.name} requires authentication (HTTP 401 Unauthorized)`,
        };
      }
      if (res.statusCode === 426) {
        return {
          ok: false,
          status: 426,
          errorCode: "incompatible_api_version",
          error: `${host.name} rejected API version (HTTP 426 Upgrade Required)`,
        };
      }
      if (res.statusCode < 200 || res.statusCode >= 300) {
        const parsedErr = parseGridV2ErrorBody(
          res.bodyText,
          res.statusCode,
          `Failed to create Page on ${host.name} (HTTP ${res.statusCode})`,
        );
        return {
          ok: false,
          status: res.statusCode,
          errorCode: parsedErr.errorCode,
          ...(parsedErr.currentRev !== undefined ? { currentRev: parsedErr.currentRev } : {}),
          error: parsedErr.error,
        };
      }

      const created = parseCreatePageResponse(res.bodyText);
      if (!created.ok) {
        return {
          ok: false,
          status: 502,
          errorCode: "invalid_response",
          error: `${host.name} returned an invalid create-page response: ${created.error}`,
        };
      }
      if (host.hostId && created.workspace.host_id !== host.hostId) {
        recordHostTransportState(host.id, host.url, {
          status: "id_conflict",
          error: `Host reported identity ${created.workspace.host_id}, expected ${host.hostId}`,
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 409,
          errorCode: "host_id_mismatch",
          error: `Host at ${host.url} reported identity ${created.workspace.host_id}, expected ${host.hostId}`,
        };
      }

      recordHostTransportState(host.id, host.url, {
        status: "connected",
        lastConnectedAt: Date.now(),
      });

      let switched = false;
      if (parsed.select) {
        const win = senderWindow(event);
        const nav = openHostPath(win, host.id, `/${created.tab.id}`);
        switched = nav.ok;
      }

      return {
        ok: true,
        page: created.page,
        tab: created.tab,
        workspace: created.workspace,
        ...(created.selection !== undefined ? { selection: created.selection } : {}),
        switched,
      };
    } catch (err) {
      const cert = classifyTlsCertificateError(err);
      if (cert.isCertError) {
        recordHostTransportState(host.id, host.url, {
          status: "cert_error",
          failureClass: "tls_certificate_error",
          error: cert.message,
          lastErrorAt: Date.now(),
        });
        return {
          ok: false,
          status: 0,
          certError: true,
          errorCode: cert.code ?? "ERR_CERT_INVALID",
          error: cert.message,
        };
      }
      const errText = err instanceof Error ? err.message : String(err);
      const classified = classifyHostProbeFailure(
        errText,
        route,
        activeTransportDescriptor !== null,
      );
      if (classified.isLocalFailure) {
        void syncTransportState({ forceStatusQuery: true, reason: "probe_error" });
      }
      recordHostTransportState(host.id, host.url, {
        status: classified.status,
        failureClass: classified.failureClass,
        error: errText,
        lastErrorAt: Date.now(),
      });
      return {
        ok: false,
        status: 0,
        errorCode: classified.failureClass,
        error: `Cannot reach ${host.name}: ${errText}`,
      };
    }
  });

  ipcMain.handle("deeplink:open", (event, rawUrl: unknown) => {
    if (!isHostsSender(event)) {
      return { ok: false, reason: "invalid_url", message: "Not allowed" };
    }
    if (typeof rawUrl !== "string" || rawUrl.trim() === "") {
      return { ok: false, reason: "invalid_url", message: "Enter a Grid link URL" };
    }
    reconcileHostsYaml();
    const outcome = resolveDeepLinkOutcome(rawUrl, loadHosts(userDataDir(), resolveHostsYamlPath()));
    if (!outcome.ok) {
      return {
        ok: false,
        reason: outcome.reason,
        ...(outcome.origin ? { origin: outcome.origin } : {}),
        message: outcome.message,
      };
    }
    const win = senderWindow(event) ?? focusedWindow() ?? mostRecentMainWindow() ?? [...windows.values()][0] ?? null;
    const nav = openHostPath(win, outcome.hostId, outcome.route);
    if (!nav.ok) {
      return { ok: false, reason: "invalid_url", message: nav.error };
    }
    return {
      ok: true,
      kind: outcome.kind,
      hostId: outcome.hostId,
      route: outcome.route,
      ...(outcome.tabId ? { tabId: outcome.tabId } : {}),
      ...(outcome.origin ? { origin: outcome.origin } : {}),
    };
  });

  ipcMain.handle("transport:status", async (event): Promise<LocalTransportStatus> => {
    if (!isHostsSender(event)) {
      return deriveLocalTransportStatus({
        descriptor: null,
        daemonStatus: null,
        restarting: false,
        generation: 0,
        hosts: [],
        hostStates: new Map(),
        extraTailnetSuffix,
      });
    }
    return syncTransportState({ forceStatusQuery: false });
  });

  ipcMain.handle("transport:refresh", async (event): Promise<LocalTransportStatus> => {
    if (!isHostsSender(event)) {
      return deriveLocalTransportStatus({
        descriptor: null,
        daemonStatus: null,
        restarting: false,
        generation: 0,
        hosts: [],
        hostStates: new Map(),
        extraTailnetSuffix,
      });
    }
    return syncTransportState({ forceStatusQuery: true, reason: "manual" });
  });

  ipcMain.handle("local-daemon:status", async (event): Promise<DaemonStatusResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    return probeDaemonStatus();
  });

  ipcMain.handle("local-daemon:start", async (event): Promise<DaemonActionResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return startAndConnectLocal(win);
  });

  ipcMain.handle("local-daemon:restart", async (event): Promise<DaemonActionResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return restartAndConnectLocal(win, false);
  });

  ipcMain.handle("local-daemon:stop", async (event): Promise<DaemonActionResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const win = senderWindow(event);
    if (!win) return { ok: false, error: "No window" };
    return confirmAndStopDaemon(win);
  });

  ipcMain.handle(
    "local-daemon:lifecycle",
    (event): { ok: true; lifecycle: LocalDaemonLifecycleEvent } | { ok: false; error: string } => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      return { ok: true, lifecycle: autoStartSession.lifecycle };
    },
  );

  ipcMain.handle(
    "local-daemon:get-auto-start",
    (event): { ok: true; autoStart: boolean } | { ok: false; error: string } => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      return { ok: true, autoStart: loadPrefs(userDataDir()).localDaemon.autoStart };
    },
  );

  ipcMain.handle(
    "local-daemon:set-auto-start",
    (event, enabled: unknown): { ok: true; autoStart: boolean } | { ok: false; error: string } => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      if (typeof enabled !== "boolean") return { ok: false, error: "Invalid request" };
      const next = setPref(userDataDir(), "localDaemon.autoStart", enabled);
      if (next === null) return { ok: false, error: "Invalid request" };
      for (const channel of prefChangeChannels(["localDaemon.autoStart"])) {
        broadcastToHostViews(channel, next);
      }
      return { ok: true, autoStart: next.localDaemon.autoStart };
    },
  );

  // tailscale:local-* — Query and manage THIS computer's local gridd Tailscale
  // node even when viewing a remote host or starting offline. Communicates
  // strictly with verified loopback local gridd using API v2 headers.
  async function resolveLocalGriddOrigin(): Promise<{
    localDaemon: DaemonStatus | null;
    origin: string | null;
    transportAvailable: boolean;
  }> {
    let transportAvailable = false;
    let descriptorOrigin: string | null = null;
    try {
      const desc = loadTransportDescriptor();
      if (desc !== null) {
        transportAvailable = true;
        descriptorOrigin = desc.daemonOrigin ?? null;
      }
    } catch {
      transportAvailable = false;
    }
    const probe = await probeDaemonStatus();
    const localDaemon = probe.ok ? probe.status : null;
    if (localDaemon && localDaemon.installed && localDaemon.state === "running" && isLoopbackOrigin(localDaemon.origin)) {
      return { localDaemon, origin: localDaemon.origin, transportAvailable };
    }
    if (descriptorOrigin && isLoopbackOrigin(descriptorOrigin)) {
      return { localDaemon, origin: descriptorOrigin, transportAvailable };
    }
    return { localDaemon, origin: null, transportAvailable };
  }

  async function fetchLocalLoopbackJson(
    origin: string,
    path: string,
    init?: { method?: string; body?: string },
  ): Promise<Record<string, unknown> | null> {
    if (!isLoopbackOrigin(origin)) return null;
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 4000);
    try {
      const res = await fetch(`${origin}${path}`, {
        method: init?.method ?? "GET",
        headers: {
          Accept: "application/json",
          [GRID_API_VERSION_HEADER]: String(GRID_CLIENT_API_CURRENT),
          ...(init?.body ? { "Content-Type": "application/json" } : {}),
        },
        ...(init?.body ? { body: init.body } : {}),
        signal: controller.signal,
      });
      if (!res.ok) return null;
      const data: unknown = await res.json();
      return typeof data === "object" && data !== null && !Array.isArray(data)
        ? (data as Record<string, unknown>)
        : null;
    } catch {
      return null;
    } finally {
      clearTimeout(timer);
    }
  }

  ipcMain.handle("tailscale:local-status", async (event) => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const { localDaemon, origin, transportAvailable } = await resolveLocalGriddOrigin();
    const tailscale = origin ? await fetchLocalLoopbackJson(origin, "/api/tailscale/status") : null;
    return {
      ok: true,
      localDaemon,
      transportAvailable,
      tailscale,
    };
  });

  ipcMain.handle("tailscale:local-enable", async (event, enabled: unknown) => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (typeof enabled !== "boolean") return { ok: false, error: "Invalid request" };
    const { localDaemon, origin, transportAvailable } = await resolveLocalGriddOrigin();
    if (!origin) {
      return {
        ok: false,
        error: "Local Grid server is not running on this computer",
        localDaemon,
        transportAvailable,
      };
    }
    const patched = await fetchLocalLoopbackJson(origin, "/api/settings", {
      method: "POST",
      body: JSON.stringify({ "tailscale.enabled": enabled }),
    });
    if (!patched) {
      return { ok: false, error: "Failed to update Tailscale setting on local gridd" };
    }
    const tailscale = await fetchLocalLoopbackJson(origin, "/api/tailscale/status");
    return { ok: true, localDaemon, transportAvailable, tailscale };
  });

  ipcMain.handle("tailscale:local-retry", async (event) => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const { localDaemon, origin, transportAvailable } = await resolveLocalGriddOrigin();
    if (!origin) {
      return {
        ok: false,
        error: "Local Grid server is not running on this computer",
        localDaemon,
        transportAvailable,
      };
    }
    const tailscale = await fetchLocalLoopbackJson(origin, "/api/tailscale/retry", {
      method: "POST",
    });
    if (!tailscale) {
      return { ok: false, error: "Failed to retry Tailscale on local gridd" };
    }
    return { ok: true, localDaemon, transportAvailable, tailscale };
  });

  ipcMain.handle("updates:check", async (event) => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const info = await refreshUpdateMenu(true);
    return { ok: true, update: info };
  });

  ipcMain.handle("updates:trigger", (event): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (updateMenuInfo === null) return { ok: false, error: "No update available" };
    restartToUpdate();
    return { ok: true };
  });

  let gridV2Registry: DesktopHostV2Registry = emptyDesktopHostV2Registry();

  ipcMain.handle(
    DESKTOP_GRID_V2_ACTIVATION_POINT.channels.reportState,
    (event, payload: unknown): IpcResult => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      const hostId = payloadFieldHostId(payload);
      const resolved = resolveSenderHostView(event, hostId);
      if (!resolved.ok) {
        if (!bundledUiEnabled && findViewByWebContentsId(views, event.sender.id) === null) {
          return { ok: true };
        }
        return { ok: false, error: resolved.error };
      }
      const parsed = parseV2HostStateReport(resolved.entry.hostId, payload);
      if (!parsed.ok) {
        return { ok: false, error: parsed.error };
      }
      gridV2Registry = upsertDesktopHostV2State(
        gridV2Registry,
        resolved.entry.windowId,
        resolved.entry.hostId,
        parsed.value.report,
      );
      return { ok: true };
    },
  );

  ipcMain.handle(
    DESKTOP_GRID_V2_ACTIVATION_POINT.channels.getState,
    (event, payload: unknown) => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      const hostId = payloadFieldHostId(payload);
      const resolved = resolveSenderHostView(event, hostId);
      if (!resolved.ok) {
        return { ok: false, error: resolved.error };
      }
      const entry = getDesktopHostV2State(
        gridV2Registry,
        resolved.entry.windowId,
        resolved.entry.hostId,
      );
      return { ok: true, state: entry };
    },
  );

  ipcMain.handle(
    DESKTOP_GRID_V2_ACTIVATION_POINT.channels.reportTabAddress,
    (event, payload: unknown) => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      const hostId = payloadFieldHostId(payload);
      const resolved = resolveSenderHostView(event, hostId);
      if (!resolved.ok) {
        return { ok: false, error: resolved.error };
      }
      const state = getDesktopHostV2State(
        gridV2Registry,
        resolved.entry.windowId,
        resolved.entry.hostId,
      );
      const parsed = parseV2TabAddressPayload(payload, state?.canonicalOrigin ?? null);
      if (!parsed.ok) {
        return { ok: false, error: parsed.error };
      }
      return { ok: true, address: parsed.value };
    },
  );

  ipcMain.handle(
    DESKTOP_GRID_V2_ACTIVATION_POINT.channels.validateMove,
    (event, payload: unknown) => {
      if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
      const hostId = payloadFieldHostId(payload);
      const resolved = resolveSenderHostView(event, hostId);
      if (!resolved.ok) {
        return { ok: false, error: resolved.error };
      }
      const state = getDesktopHostV2State(
        gridV2Registry,
        resolved.entry.windowId,
        resolved.entry.hostId,
      );
      if (!state?.durableHostId) {
        return { ok: false, error: "host durable identity not registered" };
      }
      const parsed = validateV2MoveBridgeRequest(state.durableHostId, payload);
      if (!parsed.ok) {
        return { ok: false, error: parsed.error };
      }
      return { ok: true, move: parsed.value };
    },
  );

  // accent:* — the SPA's raw instance-accent report, gated exactly like
  // `badge:*` (registered host origins + welcome). The payload is the
  // full-strength contrast-guarded stripe hex the SPA already derives — the
  // theme-color meta carries only a 35% background blend, which is why the
  // switcher's edge bars need this channel. Strictly hex-validated (it feeds
  // style interpolation SPA-side); persisted per host via the existing
  // setHostAccentColor (unchanged-value short-circuit). Non-view senders (the
  // welcome page, a destroyed view's late report) persist nothing — unlike
  // badge:set there is no direct-paint branch, because nothing paints here.
  // A successful view-resolved persist marks rawAccentReported, demoting the
  // did-change-theme-color seam to older-SPA fallback for that host.
  ipcMain.handle("accent:set", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    let hex: unknown = payload;
    let hostId: unknown;
    if (typeof payload === "object" && payload !== null && "hex" in payload) {
      hex = (payload as { hex: unknown }).hex;
      hostId = payloadFieldHostId(payload);
    }
    if (typeof hex !== "string" || (hex.trim() !== "" && !isValidInstanceColor(hex))) {
      return { ok: false, error: "Invalid request" };
    }
    const resolved = resolveSenderHostView(event, hostId);
    if (!resolved.ok) {
      if (!bundledUiEnabled && findViewByWebContentsId(views, event.sender.id) === null) {
        return { ok: true };
      }
      return { ok: false, error: resolved.error };
    }
    const entry = resolved.entry;
    const next = setHostAccentColor(userDataDir(), entry.hostId, hex.trim(), resolveHostsYamlPath());
    invalidateHostsCache();
    lastSyncedHostsList = next;
    rawAccentReported.set(viewKey(entry.windowId, entry.hostId), true);
    notifyServersChanged(); // the host's square repaints in every strip
    return { ok: true };
  });

  // web:* — the web tile's native engine (the `web` bridge group). One tighter
  // ladder than the other hosts-gated channels: the sender must be a
  // registered-host page ("Not allowed") that OWNS a host view ("No host view"
  // — the welcome page passes the gate but owns no view), the payload must
  // validate ("Invalid request"), and the tabKey must belong to THAT sender's
  // host webContents ("Unknown tab") — two windows showing one host are two
  // host webContents, so tabKeys never cross over.
  ipcMain.handle("web:create", async (event, payload: unknown): Promise<IpcResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const host = webSenderHost(event, payload);
    if (!host) return { ok: false, error: "No host view" };
    // A host view whose window is gone is no host view at all — same rung.
    const win = windows.get(host.windowId);
    if (!win || win.isDestroyed()) return { ok: false, error: "No host view" };
    const viewHost = hostForView(host.hostId);
    if (!viewHost) return { ok: false, error: "No host view" };
    const parsed = parseWebCreatePayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    // Replace, never stack: the SPA's mount/unmount can race (a StrictMode
    // double-mount), and a stale guest would leak a renderer.
    const existing = findWebViewBySender(webViews, event.sender.id, parsed.tabKey);
    if (existing) destroyWebView(existing);
    // Adopt before create: an identity match in the parked set — scoped to
    // THIS (window, host), derived from the sender's host view — re-binds the
    // retained guest instead of booting a new renderer. No ensureHostProxy
    // await: the guest's per-host session proxy settled at its original
    // create and parked guests die with any host re-point.
    if (parsed.identity !== null) {
      const { state, adopted } = adoptParkedWebView(
        webViews,
        win.id,
        host.hostId,
        parsed.identity,
        event.sender.id,
        parsed.tabKey,
      );
      if (adopted) {
        webViews = state;
        adoptWebView(win, adopted);
        return { ok: true };
      }
      // Popout cross-window adoption: this window is a registered popout of
      // THIS host — the popped-out web tile's guest lives in the OPENER
      // window's scope (parked by the opener's unmount, or still mounted when
      // this create outran the park). Move it into this window's parked scope
      // and adopt it through the ordinary path — the guest keeps its
      // webContents id and page state, and never paints in the opener again
      // (the opener's attach/detach plans no longer list it). A non-popout
      // window, another host's popout, or a popout of another opener simply
      // never matches — the plain create path (a fresh guest) is the answer.
      const popout = popouts.get(win.id);
      if (popout !== undefined && popout.hostId === host.hostId) {
        const { state: afterMove, moved, evicted } = moveWebViewToWindow(
          webViews,
          popout.openerWindowId,
          win.id,
          host.hostId,
          parsed.identity,
        );
        if (moved !== null) {
          webViews = afterMove;
          const openerWin = windows.get(popout.openerWindowId);
          if (openerWin && !openerWin.isDestroyed()) {
            try {
              openerWin.contentView.removeChildView(moved.handle);
            } catch {
              // Already off the opener's tree (its detach raced the move).
            }
          }
          for (const stale of evicted) destroyWebView(stale);
          const { state: afterAdopt, adopted: movedAdopted } = adoptParkedWebView(
            webViews,
            win.id,
            host.hostId,
            parsed.identity,
            event.sender.id,
            parsed.tabKey,
          );
          if (movedAdopted) {
            webViews = afterAdopt;
            adoptWebView(win, movedAdopted);
            return { ok: true };
          }
        }
      }
    }
    // setProxy is async — settle the host session's proxy config BEFORE the
    // guest's first loadURL, so no guest ever loads unproxied.
    await ensureHostProxy(viewHost);
    // The await opened a race window: the window may be gone now, and a
    // concurrent create for this tab may have landed while we probed — the
    // replace check above predates the await, so repeat it.
    if (win.isDestroyed()) return { ok: false, error: "No host view" };
    const raced = findWebViewBySender(webViews, event.sender.id, parsed.tabKey);
    if (raced) destroyWebView(raced);
    createWebView(win, host, viewHost, parsed.tabKey, parsed.url, parsed.identity);
    return { ok: true };
  });

  // web:mode — the SPA's per-host web-mode query (additive: shells predating
  // the channel lack the invoker, which the SPA reads as `legacy`). No
  // payload: main resolves the host from the sender view, like every web:*
  // handler. The answer awaits the host's proxy settle (probe included), so
  // it is final — the SPA asks before computing the guest's load URL.
  ipcMain.handle("web:mode", async (event, payload?: unknown): Promise<WebModeResult> => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    const host = webSenderHost(event, payload);
    if (!host) return { ok: false, error: "No host view" };
    const viewHost = hostForView(host.hostId);
    if (!viewHost) return { ok: false, error: "No host view" };
    const mode = await ensureHostProxy(viewHost);
    return { ok: true, mode };
  });

  ipcMain.handle("web:destroy", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    destroyWebView(guest);
    return { ok: true };
  });

  // web:park — the tile-unmount retention path: hide the guest (it must never
  // paint again until adopted — the attach/detach plans skip parked entries)
  // and move it to the parked set keyed by its retention identity, where a
  // later web:create with the same identity adopts it. Parking past
  // PARKED_WEB_VIEW_CAP evicts (destroys) the least-recently-parked guest; a
  // stale parked entry under the same key is destroyed too. An identity-less
  // entry cannot park — it takes the pre-park destroy path instead.
  ipcMain.handle("web:park", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    const { state, parked, evicted } = parkWebView(webViews, guest.hostContentsId, guest.tabKey);
    if (parked === null) {
      destroyWebView(guest); // no retention identity — the pre-park behavior
      return { ok: true };
    }
    webViews = state;
    parked.handle.setVisible(false);
    for (const stale of evicted) destroyWebView(stale);
    return { ok: true };
  });

  // web:bounds carries host CSS px. The host fills the window's content area,
  // so scaling to DIP suffices. Hidden and detached guests park the CSS rect
  // until show: setBounds can reveal a hidden view (Electron 43 / Linux).
  ipcMain.handle("web:bounds", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebBoundsPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    const bounds = { x: parsed.x, y: parsed.y, width: parsed.width, height: parsed.height };
    webViews = setWebViewBounds(webViews, guest.hostContentsId, guest.tabKey, bounds);
    if (guest.visible && isGuestHostAttached(guest)) {
      guest.handle.setBounds(guestBoundsInDip(bounds, event.sender.getZoomFactor()));
    }
    return { ok: true };
  });

  // web:visible — the SPA-requested visibility, recorded independently of the
  // host detach hide so a re-attach restores exactly this. On show, and only
  // when the owning host is the one attached (a detached host's SPA must not
  // paint over the displayed host — the attach plan applies the record on
  // return), the parked bounds apply immediately BEFORE setVisible(true)
  // (same turn, same reason as the parked-bounds rule above).
  ipcMain.handle("web:visible", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebVisiblePayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    webViews = setWebViewVisible(webViews, guest.hostContentsId, guest.tabKey, parsed.visible);
    if (parsed.visible) {
      if (isGuestHostAttached(guest)) {
        guest.handle.setBounds(guestBoundsInDip(guest.bounds, event.sender.getZoomFactor()));
        guest.handle.setVisible(true);
      }
    } else {
      guest.handle.setVisible(false);
    }
    return { ok: true };
  });

  // web:load / web:reload — the address bar's navigation verbs. loadURL
  // bypasses will-navigate, so the URL arrives http(s)-validated by
  // parseWebLoadPayload (the scheme allowlist holds on every entry).
  ipcMain.handle("web:load", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebLoadPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    void guest.handle.webContents.loadURL(parsed.url);
    return { ok: true };
  });

  ipcMain.handle("web:reload", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    guest.handle.webContents.reload();
    return { ok: true };
  });

  // web:back / web:forward — real guest history. A call at the boundary is a
  // no-op that still succeeds (the chrome disables the buttons from the
  // canGoBack/canGoForward the url relay carries, so reaching here means a
  // stale render, not an error).
  ipcMain.handle("web:back", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    const history = guest.handle.webContents.navigationHistory;
    if (history.canGoBack()) history.goBack();
    return { ok: true };
  });

  ipcMain.handle("web:forward", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    const history = guest.handle.webContents.navigationHistory;
    if (history.canGoForward()) history.goForward();
    return { ok: true };
  });

  // web:find / web:stop-find — Chromium's findInPage behind the shared find
  // bar; match ordinals arrive on the `found-in-page` relay.
  ipcMain.handle("web:find", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebFindPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    guest.handle.webContents.findInPage(parsed.text, {
      forward: parsed.forward,
      findNext: parsed.findNext,
    });
    return { ok: true };
  });

  ipcMain.handle("web:stop-find", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    guest.handle.webContents.stopFindInPage("clearSelection");
    return { ok: true };
  });

  // web:zoom — apply the SPA's zoom bucket to the guest renderer and record
  // it on the entry, so adoption re-applies it after a park. The SPA re-sends
  // on every navigation: Chromium's per-host zoom store inside the guest
  // partition persists and leaks between views, so the factor is never
  // derived main-side — only applied and recorded.
  ipcMain.handle("web:zoom", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebZoomPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    webViews = setWebViewZoomFactor(webViews, guest.hostContentsId, guest.tabKey, parsed.factor);
    guest.handle.webContents.setZoomFactor(parsed.factor);
    return { ok: true };
  });

  // web:chords — record the guest's reclaimable chord table (enumerated
  // SPA-side from the keybinding registry). Pure record; the
  // before-input-event matcher in wireGuestRelay reads it per keydown.
  ipcMain.handle("web:chords", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebChordsPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    webViews = setWebViewChords(webViews, guest.hostContentsId, guest.tabKey, parsed.chords);
    return { ok: true };
  });

  ipcMain.handle("web:devtools", (event, payload: unknown): IpcResult => {
    if (!isHostsSender(event)) return { ok: false, error: "Not allowed" };
    if (!webSenderHost(event, payload)) return { ok: false, error: "No host view" };
    const parsed = parseWebTabKeyPayload(payload);
    if (!parsed) return { ok: false, error: "Invalid request" };
    const guest = webSenderGuest(event, parsed.tabKey, payload);
    if (!guest) return { ok: false, error: "Unknown tab" };
    guest.handle.webContents.openDevTools({ mode: "detach" });
    return { ok: true };
  });
}

// ─── Window lifecycle + security wiring ─────────────────────────────────────

/**
 * One window's contribution to windows.json — null for a window that must
 * NOT be persisted: a dev-sentinel window, or a popout window (a popout is a
 * viewer-posture window of the moment; relaunch restores the ordinary window
 * set only, on both the quit and close-one-window paths).
 */
function windowRecord(win: BrowserWindow): WindowRecord | null {
  if (popouts.has(win.id)) return null;
  const hostId = activeHostForWindow(views, win.id);
  if (hostId === DEV_HOST_ID) return null;
  const persistedHostId = hostId === OFFLINE_HOST_ID ? null : hostId;
  const route = persistedHostId === null ? "" : routeForView(win, persistedHostId);
  const bounds: WindowBounds = win.getNormalBounds();
  return { hostId: persistedHostId, route, bounds };
}

/**
 * Persist the window set from a capture map: one record per captured window
 * in creation order, the LAST-FOCUSED window's record moved to the end so
 * restore's in-order creation focuses it (windowSetForSave, pure).
 */
function saveWindowSet(captured: ReadonlyMap<number, WindowRecord>): void {
  saveWindows(
    userDataDir(),
    windowSetForSave(captured, windowCreationOrder, focusedWindow()?.id ?? null),
  );
}

function createWindow(bounds: WindowBounds | null): BrowserWindow {
  const win = new BrowserWindow({
    width: bounds?.width ?? 1280,
    height: bounds?.height ?? 800,
    ...(bounds?.x !== undefined && bounds?.y !== undefined
      ? { x: bounds.x, y: bounds.y }
      : {}),
    backgroundColor: "#0f1117",
    // Hidden native titlebar: the page's top edge is the visible "titlebar"
    // (the SPA draws a 32px accent strip; ./strip's fallback CSS covers older
    // SPAs). macOS composites the traffic lights over the strip; win/linux
    // draw native window controls over its right end via the overlay. The
    // overlay always renders ABOVE attached views.
    titleBarStyle: process.platform === "darwin" ? "hiddenInset" : "hidden",
    ...(process.platform !== "darwin"
      ? {
          titleBarOverlay: {
            color: DEFAULT_STRIP_COLOR,
            symbolColor: symbolColorFor(DEFAULT_STRIP_COLOR),
            height: STRIP_HEIGHT_PX,
          },
        }
      : {}),
    webPreferences: hostWebPreferences(),
  });
  const windowId = win.id;
  win.webContents.on("did-navigate", () => win.webContents.setZoomLevel(appZoomLevel));
  // The window's own webContents only ever shows the welcome page (its
  // theme/strip needs are static) — the per-view wiring lives in
  // createHostView. Views do not auto-resize with the window, so every size
  // transition re-syncs the attached view's bounds.
  win.on("resize", () => syncActiveViewBounds(win));
  win.on("enter-full-screen", () => syncActiveViewBounds(win));
  win.on("leave-full-screen", () => syncActiveViewBounds(win));
  // Focus drives: the cosmetic `activeId` (the LAST FOCUSED window's host)
  // and the menu's rendered state (radio checks + the window-list check).
  win.on("focus", () => {
    touchWindowFocusOrder(windowId);
    reconcileHostsYaml();
    trackActiveId(activeHostForWindow(views, windowId));
    rebuildMenu();
  });
  // Capture-on-close for every live view of THIS window (webContents are
  // still readable during 'close'), then the window-set record: on quit the
  // record ACCUMULATES into quitCaptures (windows closed earlier in the same
  // quit keep theirs — the last save holds the whole set); a user closing
  // one of N windows drops only that window's record.
  win.on("close", () => {
    // A popout window's views are NOT captured: its route carries `?pop=`,
    // which must never persist as the host's lastPath (popouts are a
    // viewer-posture window; the opener's own windows own capture).
    if (!popouts.has(windowId)) {
      for (const entry of views.entries.filter((e) => e.windowId === windowId)) {
        captureLastPathForView(entry.hostId, entry.handle.webContents);
      }
    }
    if (quitting) {
      // Views are still alive here (teardown happens at 'closed'), so the
      // record carries the real host/route. A sentinel window captures null
      // and never persists.
      quitCaptures = captureWindowRecord(quitCaptures, windowId, windowRecord(win));
      saveWindowSet(quitCaptures);
    } else {
      // Pop back in: a closing popout's guests return to the OPENER window's
      // parked set when the opener is alive and still attached to that host —
      // the opener's remounting web tile adopts them, no reload. On quit, or
      // with the opener gone or switched to another host, the guests are
      // destroyed with the window as usual. Moved handles leave the closing
      // window's contentView while it is still alive (a child of a destroyed
      // window cannot be re-shown elsewhere).
      const popout = popouts.get(windowId);
      if (popout !== undefined) {
        const opener = windows.get(popout.openerWindowId);
        const openerHostId =
          opener && !opener.isDestroyed() ? activeHostForWindow(views, opener.id) : null;
        if (opener && !opener.isDestroyed() && openerHostId !== null) {
          const { state, moved, evicted } = parkWindowWebViewsInto(
            webViews,
            windowId,
            opener.id,
            openerHostId,
          );
          webViews = state;
          for (const entry of moved) {
            try {
              win.contentView.removeChildView(entry.handle);
            } catch {
              // Already off the tree (a detach raced the close).
            }
          }
          for (const stale of evicted) destroyWebView(stale);
        }
      }
      destroyWindowViews(windowId);
      // Fresh captures of the OTHER live windows — the closing window is
      // excluded up front (its views are already torn down, so capturing it
      // would degrade to a spurious welcome record). An empty map (the last
      // window closed without quitting — macOS window-all-closed) saves an
      // empty set, so the next dock-reopen falls back to hosts.json.
      let captures = new Map<number, WindowRecord>();
      for (const w of windows.values()) {
        if (w.id !== windowId && !w.isDestroyed()) {
          captures = captureWindowRecord(captures, w.id, windowRecord(w));
        }
      }
      saveWindowSet(captures);
    }
  });
  win.on("closed", () => {
    windows.delete(windowId);
    popouts.delete(windowId);
    const focusIdx = windowFocusOrder.indexOf(windowId);
    if (focusIdx >= 0) windowFocusOrder.splice(focusIdx, 1);
    destroyWindowViews(windowId); // idempotent — 'close' already ran it
    repaintBadge(); // the displayed set lost this window's host
    rebuildMenu(); // the mac Window-menu list
  });
  windows.set(windowId, win);
  windowCreationOrder.push(windowId);
  touchWindowFocusOrder(windowId);
  return win;
}

/**
 * Cold start + macOS dock-reopen: restore the recorded window set
 * (one window per record, in order — the last-created takes focus), or the
 * single dev-sentinel window under GRID_DESKTOP_URL, or one fallback window
 * when nothing is recorded (active host via the cosmetic activeId, else
 * welcome).
 */
function restoreOrOpenInitial(): void {
  if (windows.size > 0) return;
  if (devUrl) {
    const win = createWindow(null);
    // Dev override: one sentinel-id view — the same per-view wiring
    // (security, theme, badge) as a registered host, nothing persisted.
    attachHostView(win, { id: DEV_HOST_ID, url: devUrl });
    return;
  }
  const list = loadHosts(userDataDir());
  for (const target of restoreTargets(loadWindows(userDataDir()), list)) {
    const win = createWindow(target.bounds);
    if (target.hostId === null) {
      showWelcome(win);
    } else {
      const host = list.hosts.find((h) => h.id === target.hostId);
      if (host) attachHostView(win, host, target.route);
      else showWelcome(win); // unreachable — restoreTargets resolves or degrades
    }
  }
}

/**
 * New Window (the menu item, `shell:new-window`, and `second-instance`):
 * duplicate the SOURCE window — same host, same CURRENT route, in a FRESH
 * independent view (never a shared or moved one). A welcome source (or no
 * window at all — the second-instance cold case) opens welcome.
 */
function openDuplicateWindow(sourceWin: BrowserWindow | null): void {
  const sourceHostId =
    sourceWin && !sourceWin.isDestroyed() ? activeHostForWindow(views, sourceWin.id) : null;
  // A popout source duplicates as an ORDINARY window — the same host at the
  // same route minus the `pop` param (the new window is no popout).
  const isPopoutSource = sourceWin !== null && popouts.has(sourceWin.id);
  const source =
    sourceWin && !sourceWin.isDestroyed()
      ? {
          hostId: sourceHostId,
          route:
            sourceHostId !== null
              ? isPopoutSource
                ? stripPopParam(routeForView(sourceWin, sourceHostId))
                : routeForView(sourceWin, sourceHostId)
              : "",
        }
      : { hostId: null, route: "" };
  const target = newWindowTarget({
    hostId: source.hostId === OFFLINE_HOST_ID ? null : source.hostId,
    route: source.route,
  });
  const win = createWindow(null);
  if (target.hostId === null) {
    showWelcome(win);
    return;
  }
  if (target.hostId === DEV_HOST_ID && devUrl) {
    // The sentinel duplicates like any host — an independent sentinel-scoped
    // view in the new window, still never persisted.
    attachHostView(win, { id: DEV_HOST_ID, url: devUrl }, target.route);
    return;
  }
  const host = loadHosts(userDataDir()).hosts.find((h) => h.id === target.hostId);
  if (host) attachHostView(win, host, target.route);
  else showWelcome(win); // the source's host vanished mid-click
}

app.on("web-contents-created", (_event, contents) => {
  // New windows are always denied; every http(s) target — registered origins
  // included — goes to the system browser (policy in ./window-open, covered by
  // node:test). There is no in-window branch: a new-window intent never
  // navigates the shell window.
  contents.setWindowOpenHandler(({ url }) => {
    if (tryRouteCanonicalTabDeeplink(contents, url, "window-open")) return { action: "deny" };
    if (windowOpenAction(url) === "open-external") void shell.openExternal(url);
    return { action: "deny" };
  });

  // One guard for both user navigation and host-issued redirects — a
  // registered host must not be able to escape in-window via a redirect.
  // Blocked targets forward to the system: http(s) to the browser, and
  // allowlisted editor deeplinks (`vscode:`/`cursor:`/`windsurf:` — the SPA's
  // "Open in app" targets assign them to window.location.href) to the editor
  // (260801-sm6g; previously silently dropped). The allowlist lives in
  // ./window-open beside its node:test coverage.
  const guardNavigation = (
    event: { preventDefault: () => void },
    url: string,
  ): void => {
    const prevent = (): void => {
      event.preventDefault();
      viewCancelPendingLoad.get(contents.id)?.();
    };
    // Guests (web-tile views) answer to a SCHEME allowlist, not the host-origin
    // allowlist: they browse http(s) freely in place, and every other scheme
    // is dropped — never forwarded to openExternal (that forward exists for
    // the SPA's own deeplink targets; a guest is an arbitrary web page).
    if (isGuestContents(webViews, contents.id)) {
      if (guestNavigationAction(url) === "deny") event.preventDefault();
      return;
    }
    // Same-URL reload (Refresh button, ⌘R, post-restart location.reload()) must
    // reload the document rather than being intercepted into a no-op tab jump.
    if (!isSameUrlNavigation(contents.getURL(), url) && tryRouteCanonicalTabDeeplink(contents, url, "navigate")) {
      prevent();
      return;
    }
    if (isAllowedNavigation(url)) return;
    prevent();
    if (isHttpUrl(url) || isEditorDeeplink(url)) void shell.openExternal(url);
  };
  contents.on("will-navigate", guardNavigation);
  contents.on("will-redirect", guardNavigation);
});

// No 'certificate-error' handler: TLS errors fail closed (no bypass).

// Authorized local HTTP CONNECT proxy-auth gate: strictly denies untrusted
// web-tile guests and offline views; authorizes only trusted Grid host views
// and main-process requests matching the active local gridd descriptor.
app.on("login", (event, contents, _details, authInfo, callback) => {
  if (!authInfo.isProxy) return;
  const isGuest = contents != null && isGuestContents(webViews, contents.id);
  const hostView = contents != null ? findViewByWebContentsId(views, contents.id) : null;
  const creds = isAuthorizedTransportLogin(authInfo, activeTransportDescriptor, {
    isGuest,
    isMainProcess: contents == null,
    hostId: hostView?.hostId ?? null,
    offlineHostId: OFFLINE_HOST_ID,
  });
  event.preventDefault();
  if (creds) {
    callback(creds.username, creds.password);
  } else {
    callback();
  }
});

void app.whenReady().then(async () => {
  reconcileHostsYaml();

  if (bundledUiEnabled) {
    if (!hasBundledUiIndex(bundledUiDir)) {
      console.error(
        `Bundled UI mode enabled, but ${join(bundledUiDir, "index.html")} is missing. Stage the UI bundle or disable --bundled-ui.`,
      );
      app.exit(1);
      return;
    }

    wireBundledUiOnSession(session.defaultSession);
  } else {
    installStrictTestCaVerifier(session.defaultSession);
    session.defaultSession.setPermissionRequestHandler((_wc, permission, callback) => {
      callback(ALLOWED_PERMISSIONS.has(permission));
    });
  }

  // Load local gridd's private tailnet transport descriptor (if running) and
  // start watching for rotations/restarts BEFORE opening host views. Never
  // spawns or starts local gridd or any local terminal engine.
  await syncTransportState({ forceStatusQuery: true, reason: "startup" });
  ensureTransportWatcher();

  if (!process.env.GRID_DESKTOP_SKIP_PROTOCOL_REGISTER) {
    try {
      if (process.defaultApp && process.argv.length >= 2) {
        app.setAsDefaultProtocolClient(
          "grid",
          process.execPath,
          [resolve(process.argv[1])],
        );
      } else {
        app.setAsDefaultProtocolClient("grid");
      }
    } catch {
      // Headless/sandboxed environments without desktop integration ignore safely.
    }
  }

  appZoomLevel = loadPrefs(userDataDir()).view.zoomLevel;

  registerIpcHandlers();
  rebuildMenu();
  restoreOrOpenInitial();

  const initialDeepLink = pendingDeepLinkUrl ?? extractDeepLinkFromArgv(process.argv);
  pendingDeepLinkUrl = null;
  if (initialDeepLink) {
    handleDeepLinkUrl(initialDeepLink);
  }

  // Suspend renderer terminal streams across OS sleep and screen lock so
  // closed-lid macOS Dark Wake / Power Nap never re-opens attach clients.
  let powerState: PowerState = INITIAL_POWER_STATE;
  const handlePowerEvent = (event: PowerEvent): void => {
    const next = applyPowerEvent(powerState, event);
    powerState = next.state;
    if (next.changed) {
      broadcastToHostViews("power:changed", { suspended: next.suspended });
    }
  };
  powerMonitor.on("suspend", () => handlePowerEvent("suspend"));
  powerMonitor.on("resume", () => handlePowerEvent("resume"));
  powerMonitor.on("lock-screen", () => handlePowerEvent("lock-screen"));
  powerMonitor.on("unlock-screen", () => handlePowerEvent("unlock-screen"));

  // Kick off non-blocking startup auto-start for local supervised gridd
  // (respects `localDaemon.autoStart`, never blocks window render, and never
  // restarts after an explicit user Stop within the same session).
  void maybeAutoStartLocalDaemonOnLaunch();
  void refreshUpdateMenu();
  app.on("browser-window-focus", () => {
    if (hasLocalCli()) void refreshDaemonMenu();
    void refreshUpdateMenu();
  });

  app.on("activate", () => {
    if (BrowserWindow.getAllWindows().length === 0) restoreOrOpenInitial();
  });
});

app.on("before-quit", () => {
  // The next per-window 'close' handlers keep their records (the whole set
  // restores next launch) instead of dropping them one by one.
  quitting = true;
  stopHostsYamlWatcher();
  stopTransportWatcher();
  for (const hostId of [...pendingTailscaleRenames.keys()]) cancelTailscaleRenameWatcher(hostId);
  for (const hostId of [...hostProxyListeners.keys()]) closeHostProxyListener(hostId);
  hostAuthTokens.clear();
});

app.on("window-all-closed", () => {
  if (process.platform !== "darwin") app.quit();
});
