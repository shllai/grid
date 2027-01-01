import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { FindBar } from "@/components/find-bar";
import { TerminalLinkBar } from "@/components/terminal-link-bar";
import { TerminalLinkCard } from "@/components/terminal-link-card";
import {
  useOptionalChromeDispatch,
  useOptionalChromeState,
} from "@/contexts/chrome-context";
import { useTheme } from "@/contexts/theme-context";
import { COARSE_POINTER_QUERY } from "@/hooks/use-coarse-pointer";
import { useKeybindings } from "@/hooks/use-keybindings";
import { evaluateMediaQuery } from "@/hooks/use-media-query";
import { useShellTerminalLinkHosts } from "@/hooks/use-shell-terminal-link-hosts";
import { useTabLinkContext } from "@/hooks/use-tab-link-context";
import { copyToClipboard } from "@/lib/clipboard";
import {
  extractClipboardFiles,
  extractDroppedFiles,
  hasFileDragPayload,
} from "@/lib/file-drag";
import {
  hostKeyForConnection,
  resolveHostWsUrl,
  useHostConnection,
} from "@/lib/host-connection";
import {
  ClipboardConsentController,
  type PendingClipboardRequest,
} from "@/lib/gmux/clipboard-consent";
import {
  getGridTerminalMux,
  type GridStreamHandle,
  type GridTerminalMux,
} from "@/lib/gmux/grid-mux";
import {
  GridTerminalState,
  mouseTrackingFromModes,
} from "@/lib/gmux/grid-state";
import {
  acquireGridRendererEngine,
  releaseGridRendererEngine,
  type GridRendererEngine,
} from "@/lib/gmux/renderer/engine";
import { DEFAULT_TERMINAL_FONT_FAMILY } from "@/lib/gmux/renderer/glyph-atlas";
import { ResolvedPalette } from "@/lib/gmux/renderer/palette";
import type { PreferredBackend } from "@/lib/gmux/renderer/types-renderer";
import { validateSafeTerminalUrl } from "@/lib/gmux/safe-url";
import { ScrollbackManager } from "@/lib/gmux/scrollback-manager";
import {
  exportGridTranscript,
  findMatchesInRows,
  type SearchMatch,
} from "@/lib/gmux/terminal-search";
import {
  CellContentKind,
  CellWidth,
  DEFAULT_CELL_STYLE,
  MAX_GRID_COLS,
  MAX_GRID_ROWS,
  MAX_PASTE_LEN,
  RowFlag,
  TerminalMode,
  type GridRow,
  type MouseTrackingMode,
  type StreamPriority,
  type TerminalStateKind,
} from "@/lib/gmux/types";
import { isHostCycleChord, shouldRefuseTerminalChord } from "@/lib/keybindings";
import {
  TERMINAL_LINK_DRAG_THRESHOLD_PX,
  TERMINAL_LINK_HOVER_CLOSE_GRACE_MS,
  TERMINAL_LINK_HOVER_OPEN_DELAY_MS,
  TERMINAL_LINK_HOVER_RETARGET_DELAY_MS,
  TERMINAL_LINK_HOVER_WARM_MS,
  classifyTerminalLink,
  dispatchTerminalLink,
  isExternalLinkClick,
  isSameTerminalLink,
  type HoveredTerminalLink,
  type TerminalLinkFileRef,
  type TerminalLinkKind,
  type TerminalLinkOpenMode,
} from "@/lib/terminal-links";
import { createGestureArm, createWheelAccumulator } from "@/lib/zoom-gesture";
import {
  IDLE_PROGRESS,
  PROGRESS_ERROR,
  PROGRESS_INDETERMINATE,
  PROGRESS_PAUSE,
  PROGRESS_REMOVE,
  PROGRESS_SET,
  reduceProgress,
  type TtyProgress,
} from "@/lib/tty-progress";
import type { ThemePalette } from "@/themes";
import {
  AccessibleTextLayer,
  type AccessibleTextLayerHandle,
  type AccessibleTextLayerSnapshot,
} from "./accessible-layer";
import { ClipboardConsentBar } from "./clipboard-consent-bar";
import {
  computeGridLinkAnchor,
  detectGridLinkAt,
  hoveredLinkSpanForRow,
  toHoveredTerminalLink,
  type DetectedGridLink,
} from "./grid-links";
import {
  ImeCompositionController,
  computeImeAnchorPosition,
  isImeComposingKeyEvent,
} from "./input-ime";
import {
  chunkPastePayloads,
  handleGridTerminalKeyDown,
  handleGridTerminalKeyUp,
} from "./input-keyboard";
import {
  FocusTransitionTracker,
  MouseMoveDeduper,
  clientToCellCoords,
  encodeMouseModifiers,
  mouseButtonFromButtonsMask,
  mouseButtonFromDomButton,
  shouldForwardMouseToTerminal,
  wheelEventToMouseKinds,
} from "./input-mouse";
import {
  extractSelectedText,
  normalizeSelection,
  selectLogicalLineAt,
  selectWordAt,
  selectionForViewportRow,
  type GridSelection,
} from "./selection";

function makeBlankRow(cols: number): GridRow {
  const cells = new Array(cols);
  for (let i = 0; i < cols; i++) {
    cells[i] = {
      contentKind: CellContentKind.Empty,
      charCode: 0,
      grapheme: "",
      width: CellWidth.Normal,
      style: DEFAULT_CELL_STYLE,
    };
  }
  return { flags: RowFlag.None, cells };
}

function progressTagToCode(state: string): number {
  switch (state) {
    case "hidden":
      return PROGRESS_REMOVE;
    case "normal":
      return PROGRESS_SET;
    case "error":
      return PROGRESS_ERROR;
    case "indeterminate":
      return PROGRESS_INDETERMINATE;
    case "paused":
      return PROGRESS_PAUSE;
    default:
      return PROGRESS_REMOVE;
  }
}

function readReducedMotion(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return false;
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

export interface GridTerminalExportHandle {
  exportTranscript: (format: "txt" | "md") => Promise<void>;
}

export interface GridTerminalProps {
  target: string;
  readOnly?: boolean;
  takeOwnership?: boolean;
  allowTakeover?: boolean;
  priority?: StreamPriority;
  maxFps?: number;
  fontSize?: number;
  fontFamily?: string;
  macOptionIsMeta?: boolean;
  preferredBackend?: PreferredBackend;
  paletteOverride?: ThemePalette;
  focused?: boolean;
  findOpen?: boolean;
  onFindOpenChange?: (open: boolean) => void;
  onExportHandle?: (handle: GridTerminalExportHandle | null) => void;
  onFocusRequest?: () => void;
  onAttachFiles?: (files: File[]) => void;
  onTitleChange?: (title: string) => void;
  onProgressChange?: (progress: TtyProgress) => void;
  onStateChange?: (state: TerminalStateKind, exitCode: number | null) => void;
  onOwnershipChange?: (isOwner: boolean, ownerConnected: boolean) => void;
  onBell?: () => void;
  mux?: GridTerminalMux;
  className?: string;
  testId?: string;
}

interface GridHoveredLink {
  detected: DetectedGridLink;
  link: HoveredTerminalLink;
  hyperlinkId: number;
  blockedReason: string | null;
}

interface PendingLinkPress {
  link: GridHoveredLink;
  x: number;
  y: number;
  external: boolean;
  coarse: boolean;
  anchor: { absRow: number; col: number };
}

const LINK_DISMISS_IGNORED_KEYS = new Set(["Meta", "Control", "Alt", "Shift"]);

export function GridTerminal({
  target,
  readOnly = false,
  takeOwnership = false,
  allowTakeover = true,
  priority,
  maxFps,
  fontSize: fontSizeProp,
  fontFamily = DEFAULT_TERMINAL_FONT_FAMILY,
  macOptionIsMeta = true,
  preferredBackend,
  paletteOverride,
  focused: focusedProp,
  findOpen: findOpenProp,
  onFindOpenChange,
  onExportHandle,
  onFocusRequest,
  onAttachFiles,
  onTitleChange,
  onProgressChange,
  onStateChange,
  onOwnershipChange,
  onBell,
  mux: muxProp,
  className = "",
  testId = "grid-terminal",
}: GridTerminalProps) {
  const paneId = useId();
  const { theme } = useTheme();
  const chromeState = useOptionalChromeState();
  const chromeDispatch = useOptionalChromeDispatch();
  const fontSize = fontSizeProp ?? chromeState?.terminalFontSize ?? 13;
  const fontSizeRef = useRef(fontSize);
  fontSizeRef.current = fontSize;
  const targetRef = useRef(target);
  targetRef.current = target;

  const activePalette = paletteOverride ?? theme.palette;
  const resolvedPalette = useMemo(() => new ResolvedPalette(activePalette), [activePalette]);
  const { bindings: appBindings, host: keybindingHost } = useKeybindings();
  const tabLinkCtx = useTabLinkContext();
  const shellHosts = useShellTerminalLinkHosts();
  const hostConn = useHostConnection();

  const mux =
    muxProp ??
    getGridTerminalMux(
      hostKeyForConnection(hostConn),
      resolveHostWsUrl("/ws/grid/terminals", hostConn),
    );

  const containerRef = useRef<HTMLDivElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const preeditRef = useRef<HTMLDivElement>(null);
  const accessibleLayerRef = useRef<AccessibleTextLayerHandle>(null);

  const engineRef = useRef<GridRendererEngine | null>(null);
  const streamRef = useRef<GridStreamHandle | null>(null);
  const gridStateRef = useRef<GridTerminalState>(new GridTerminalState());
  const scrollbackRef = useRef<ScrollbackManager>(new ScrollbackManager());
  const consentRef = useRef<ClipboardConsentController>(new ClipboardConsentController());
  const mouseMoveDeduperRef = useRef<MouseMoveDeduper>(new MouseMoveDeduper());
  const focusTrackerRef = useRef<FocusTransitionTracker>(new FocusTransitionTracker());

  const [subscribed, setSubscribed] = useState(false);
  const [isOwner, setIsOwner] = useState(false);
  const [takeoverNonce, setTakeoverNonce] = useState(0);
  const [termState, setTermState] = useState<TerminalStateKind>("running");
  const [exitCode, setExitCode] = useState<number | null>(null);
  const [progress, setProgress] = useState<TtyProgress>(IDLE_PROGRESS);
  const progressRef = useRef<TtyProgress>(IDLE_PROGRESS);
  const [pendingClipboard, setPendingClipboard] = useState<PendingClipboardRequest | null>(null);
  const [statusMessage, setStatusMessage] = useState("Connecting");
  const [localFocused, setLocalFocused] = useState(false);
  const [fileDragOver, setFileDragOver] = useState(false);
  const isFocused = focusedProp ?? localFocused;
  const onAttachFilesRef = useRef(onAttachFiles);
  onAttachFilesRef.current = onAttachFiles;

  const hadPresentedRef = useRef(false);
  const scrollOffsetRef = useRef(0);
  const [scrollOffset, setScrollOffset] = useState(0);
  const lastImePosRef = useRef({ left: -1, top: -1 });
  const [preeditText, setPreeditText] = useState("");
  const [hoveredLink, setHoveredLink] = useState<GridHoveredLink | null>(null);
  const hoveredLinkRef = useRef<GridHoveredLink | null>(null);
  const [cardLink, setCardLink] = useState<GridHoveredLink | null>(null);
  const cardLinkRef = useRef<GridHoveredLink | null>(null);
  cardLinkRef.current = cardLink;
  const pointerInCardRef = useRef(false);
  const hoverOpenTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const hoverCloseTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const hoverWarmUntilRef = useRef(0);
  const pendingLinkPressRef = useRef<PendingLinkPress | null>(null);
  const swallowNextMouseUpRef = useRef(false);
  const [mobileLink, setMobileLink] = useState<{
    uri: string;
    kind: TerminalLinkKind;
    fileRef?: TerminalLinkFileRef;
  } | null>(null);
  const [blockedToast, setBlockedToast] = useState<string | null>(null);

  // Find bar state
  const [internalFindOpen, setInternalFindOpen] = useState(false);
  const findOpen = findOpenProp ?? internalFindOpen;
  const setFindOpen = useCallback(
    (next: boolean) => {
      if (onFindOpenChange) onFindOpenChange(next);
      else setInternalFindOpen(next);
    },
    [onFindOpenChange],
  );
  const [findQuery, setFindQuery] = useState("");
  const [findCaseSensitive, setFindCaseSensitive] = useState(false);
  const [findRegex, setFindRegex] = useState(false);
  const [findMatches, setFindMatches] = useState<SearchMatch[]>([]);
  const [findMatchIdx, setFindMatchIdx] = useState(0);
  const [searchRowsCache, setSearchRowsCache] = useState<GridRow[]>([]);
  const [findRefreshTick, setFindRefreshTick] = useState(0);
  const findStateRef = useRef({ open: findOpen, query: findQuery });
  findStateRef.current = { open: findOpen, query: findQuery };
  const findRefreshTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const selectionRef = useRef<GridSelection | null>(null);
  const isDraggingSelRef = useRef(false);
  const [selectionVersion, setSelectionVersion] = useState(0);
  const lastResizeSentRef = useRef<{
    cols: number;
    rows: number;
    cw: number;
    ch: number;
    inc: number;
  } | null>(null);
  const explicitMouseModeRef = useRef<MouseTrackingMode | null>(null);
  const blinkVisibleRef = useRef(true);
  const cursorBlinkOnRef = useRef(true);

  const effectiveReadOnly = readOnly && takeoverNonce === 0;
  const interactiveOwner = subscribed && isOwner && !effectiveReadOnly;

  // Keep refs to callbacks to avoid resubscribing on render
  const callbacksRef = useRef({
    onTitleChange,
    onProgressChange,
    onStateChange,
    onOwnershipChange,
    onBell,
    appBindings,
    keybindingHost,
    resolvedPalette,
    isFocused,
    interactiveOwner,
    hoveredHyperlinkId: hoveredLink?.hyperlinkId ?? 0,
    hoveredDetectedLink: hoveredLink?.detected ?? null,
    findMatches,
    findMatchIdx,
    searchRowsCache,
  });
  callbacksRef.current = {
    onTitleChange,
    onProgressChange,
    onStateChange,
    onOwnershipChange,
    onBell,
    appBindings,
    keybindingHost,
    resolvedPalette,
    isFocused,
    interactiveOwner,
    hoveredHyperlinkId: hoveredLink?.hyperlinkId ?? 0,
    hoveredDetectedLink: hoveredLink?.detected ?? null,
    findMatches,
    findMatchIdx,
    searchRowsCache,
  };

  // Subscribe to ClipboardConsentController
  useEffect(() => {
    const ctl = consentRef.current;
    return ctl.subscribe(() => {
      setPendingClipboard(ctl.pendingRequest);
    });
  }, []);

  // Reset takeover override if readOnly prop explicitly flips
  useEffect(() => {
    setTakeoverNonce(0);
  }, [readOnly, target]);

  const requestPaneRender = useCallback(() => {
    engineRef.current?.requestRender(paneId);
  }, [paneId]);

  const syncScrollOffset = useCallback((next: number) => {
    if (scrollOffsetRef.current !== next) {
      scrollOffsetRef.current = next;
      setScrollOffset(next);
      accessibleLayerRef.current?.scheduleSync(true);
    }
  }, []);

  const updateImeAnchorPosition = useCallback((force = false) => {
    if (!force && !callbacksRef.current.isFocused) return;
    const frame = gridStateRef.current.getPresentedFrame();
    const metrics = engineRef.current?.cellMetrics ?? {
      cellWidthCss: 8,
      cellHeightCss: 16,
    };
    const vpW = viewportRef.current?.clientWidth || 640;
    const vpH = viewportRef.current?.clientHeight || 400;
    const pos = frame
      ? computeImeAnchorPosition(
          frame.cursor.col,
          frame.cursor.row,
          metrics.cellWidthCss,
          metrics.cellHeightCss,
          vpW,
          vpH,
        )
      : { left: 0, top: 0 };
    if (lastImePosRef.current.left !== pos.left || lastImePosRef.current.top !== pos.top) {
      lastImePosRef.current = pos;
      if (textareaRef.current) {
        textareaRef.current.style.left = `${pos.left}px`;
        textareaRef.current.style.top = `${pos.top}px`;
      }
      if (preeditRef.current) {
        preeditRef.current.style.left = `${pos.left}px`;
        preeditRef.current.style.top = `${pos.top}px`;
      }
    }
    if (preeditRef.current) {
      preeditRef.current.style.lineHeight = `${metrics.cellHeightCss}px`;
    }
  }, []);

  const scheduleFindRefresh = useCallback(() => {
    if (findRefreshTimerRef.current !== null) return;
    findRefreshTimerRef.current = setTimeout(() => {
      findRefreshTimerRef.current = null;
      if (findStateRef.current.open && findStateRef.current.query) {
        setFindRefreshTick((t) => t + 1);
      }
    }, 150);
  }, []);

  const getAccessibleSnapshot = useCallback((): AccessibleTextLayerSnapshot | null => {
    const frame = gridStateRef.current.getPresentedFrame();
    if (!frame) return null;
    const rows = scrollbackRef.current.buildViewportRows(
      frame.rowsData,
      frame.cols,
      makeBlankRow,
    );
    return { rows, maxVisibleRows: frame.rows };
  }, []);

  const scrollbackFetcher = useCallback(
    async (anchor: Parameters<GridStreamHandle["scrollbackGet"]>[0], limit: number) => {
      const handle = streamRef.current;
      if (!handle) throw new Error("No active stream");
      return handle.scrollbackGet(anchor, limit);
    },
    [],
  );

  // Register shared GPU/Canvas2D engine and pane provider
  useEffect(() => {
    const engine = acquireGridRendererEngine();
    engineRef.current = engine;
    if (preferredBackend) {
      engine.setPreferredBackend(preferredBackend);
    }

    const dpr = typeof window !== "undefined" ? window.devicePixelRatio || 1 : 1;
    engine.configureAtlas({ fontFamily, fontSizeCss: fontSize, dpr });

    const unregister = engine.registerPane(paneId, () => {
      const canvas = canvasRef.current;
      const frame = gridStateRef.current.getPresentedFrame();
      if (!canvas || !frame) return null;

      const sb = scrollbackRef.current;
      const rows = sb.buildViewportRows(frame.rowsData, frame.cols, makeBlankRow);
      const totalSb = sb.totalScrollbackLines;
      const topAbsRow = Math.max(0, totalSb - sb.offset);
      const normSel = normalizeSelection(selectionRef.current);

      const {
        resolvedPalette: pal,
        isFocused: focusedNow,
        hoveredHyperlinkId,
        hoveredDetectedLink,
        findMatches: matches,
        findMatchIdx: activeMatchIdx,
        searchRowsCache: allSearchRows,
      } = callbacksRef.current;
      // allSearchRows ends at the bottom of the live screen (sbCachedCount + frame.rows),
      // so absRow (0..totalSb+frame.rows-1) maps cleanly even when totalSb exceeds MAX_CACHED_SCROLLBACK_LINES.
      const cachedSbCount = Math.max(0, allSearchRows.length - frame.rows);
      const searchShift = cachedSbCount - totalSb;

      return {
        canvas,
        cols: frame.cols,
        rows: frame.rows,
        modes: frame.modes,
        cursor: frame.cursor,
        cursorVisibleNow:
          frame.cursor.visible &&
          !sb.isScrolledUp &&
          (cursorBlinkOnRef.current || !frame.cursor.blinking || readReducedMotion()),
        focused: focusedNow,
        blinkVisible: blinkVisibleRef.current || readReducedMotion(),
        rowsData: rows,
        palette: pal,
        hoveredHyperlinkId,
        getHoveredLinkForRow: hoveredDetectedLink
          ? (vRow: number) => hoveredLinkSpanForRow(hoveredDetectedLink, vRow, frame.cols)
          : undefined,
        getSelectionForRow: normSel
          ? (vRow: number) => selectionForViewportRow(normSel, topAbsRow + vRow, frame.cols)
          : undefined,
        getMatchesForRow:
          matches.length > 0
            ? (vRow: number) => {
                const targetSearchRow = topAbsRow + vRow + searchShift;
                if (targetSearchRow < 0) return [];
                const spans: Array<{ startCol: number; endCol: number; isActive: boolean }> = [];
                for (let i = 0; i < matches.length; i++) {
                  if (matches[i].rowIndex === targetSearchRow) {
                    spans.push({
                      startCol: matches[i].startCol,
                      endCol: matches[i].endCol,
                      isActive: i === activeMatchIdx,
                    });
                  }
                }
                return spans;
              }
            : undefined,
      };
    });

    return () => {
      unregister();
      engineRef.current = null;
      releaseGridRendererEngine();
    };
  }, [paneId, preferredBackend]);

  // Reconfigure atlas when font/DPR changes
  useEffect(() => {
    const engine = engineRef.current;
    if (!engine) return;
    const updateAtlas = () => {
      const dpr = typeof window !== "undefined" ? window.devicePixelRatio || 1 : 1;
      if (engine.configureAtlas({ fontFamily, fontSizeCss: fontSize, dpr })) {
        lastResizeSentRef.current = null;
        updateImeAnchorPosition();
        requestPaneRender();
      }
    };
    updateAtlas();
    window.addEventListener("resize", updateAtlas);
    return () => window.removeEventListener("resize", updateAtlas);
  }, [fontFamily, fontSize, requestPaneRender, updateImeAnchorPosition]);

  // Repaint on palette, selection, hover, focus, or search match updates
  useEffect(() => {
    requestPaneRender();
  }, [
    resolvedPalette,
    selectionVersion,
    hoveredLink,
    isFocused,
    findMatches,
    findMatchIdx,
    scrollOffset,
    requestPaneRender,
  ]);

  // Cursor / blink timer (disabled under prefers-reduced-motion)
  useEffect(() => {
    if (readReducedMotion()) {
      blinkVisibleRef.current = true;
      cursorBlinkOnRef.current = true;
      return;
    }
    const timer = setInterval(() => {
      cursorBlinkOnRef.current = !cursorBlinkOnRef.current;
      blinkVisibleRef.current = !blinkVisibleRef.current;
      requestPaneRender();
    }, 530);
    return () => clearInterval(timer);
  }, [requestPaneRender]);

  const priorityRef = useRef({ priority, maxFps });
  priorityRef.current = { priority, maxFps };
  const appliedPriorityRef = useRef<{
    handle: GridStreamHandle | null;
    priority: StreamPriority | undefined;
    maxFps: number | undefined;
  }>({ handle: null, priority: undefined, maxFps: undefined });

  // Subscribe to multiplexed /ws/grid/terminals stream
  useEffect(() => {
    const state = gridStateRef.current;
    const sb = scrollbackRef.current;
    const consent = consentRef.current;
    state.reset();
    sb.reset();
    consent.reset();
    explicitMouseModeRef.current = null;
    lastResizeSentRef.current = null;
    selectionRef.current = null;
    hadPresentedRef.current = false;
    lastImePosRef.current = { left: -1, top: -1 };
    if (findRefreshTimerRef.current !== null) {
      clearTimeout(findRefreshTimerRef.current);
      findRefreshTimerRef.current = null;
    }
    setSubscribed(false);
    setIsOwner(false);
    setTermState("running");
    setExitCode(null);
    progressRef.current = IDLE_PROGRESS;
    setProgress(IDLE_PROGRESS);
    syncScrollOffset(0);
    hoveredLinkRef.current = null;
    pendingLinkPressRef.current = null;
    setHoveredLink(null);
    setCardLink(null);
    setMobileLink(null);
    setStatusMessage("Connecting");

    state.setCallbacks({
      onPresent: (frame) => {
        const isInitial = !hadPresentedRef.current;
        hadPresentedRef.current = true;
        sb.onGridState(frame.scrollbackLines, frame.screen === "alternate");
        const nextOffset = sb.offset;
        const offsetChanged = nextOffset !== scrollOffsetRef.current;
        if (offsetChanged) {
          scrollOffsetRef.current = nextOffset;
          setScrollOffset(nextOffset);
        }
        updateImeAnchorPosition();
        accessibleLayerRef.current?.scheduleSync(isInitial || offsetChanged);
        if (findStateRef.current.open && findStateRef.current.query) {
          scheduleFindRefresh();
        }
        requestPaneRender();
      },
      onNeedResync: (lastSeenSeq) => {
        streamRef.current?.resync(lastSeenSeq);
      },
    });

    const wantTakeover = takeoverNonce > 0 || takeOwnership;
    const { priority: initialPriority, maxFps: initialMaxFps } = priorityRef.current;
    const handle = mux.subscribe(
      {
        target,
        priority: initialPriority,
        maxFps: initialMaxFps,
        readOnly: effectiveReadOnly,
        takeOwnership: wantTakeover,
        includeEvents: true,
      },
      {
        onSubscribed: (msg) => {
          lastResizeSentRef.current = null;
          setSubscribed(true);
          setIsOwner(msg.isOwner);
          setStatusMessage(
            msg.isOwner && !effectiveReadOnly
              ? "Interactive owner"
              : "Observing read-only",
          );
          callbacksRef.current.onOwnershipChange?.(msg.isOwner, true);
        },
        onUnsubscribed: (msg) => {
          lastResizeSentRef.current = null;
          setSubscribed(false);
          setIsOwner(false);
          setStatusMessage(`Disconnected (${msg.reason})`);
        },
        onError: (err) => {
          setStatusMessage(`Error: ${err.code}`);
        },
        onStateChanged: (msg) => {
          setTermState(msg.state);
          setExitCode(msg.exitCode);
          setStatusMessage(
            msg.state === "exited"
              ? `Terminal exited (${msg.exitCode ?? 0})`
              : `Terminal ${msg.state}`,
          );
          callbacksRef.current.onStateChange?.(msg.state, msg.exitCode);
        },
        onSnapshot: (snap) => {
          const prevTitle = state.getPresentedFrame()?.title;
          state.applySnapshot(snap);
          if (snap.title !== prevTitle) {
            callbacksRef.current.onTitleChange?.(snap.title);
          }
        },
        onUpdate: (upd) => {
          const prevTitle = state.getPresentedFrame()?.title;
          state.applyUpdate(upd);
          if (upd.title !== null && upd.title !== prevTitle) {
            callbacksRef.current.onTitleChange?.(upd.title);
          }
        },
        onTerminalEvent: (ev) => {
          const applied = state.applyTerminalEvent(
            BigInt(ev.eventSeq),
            ev.event,
          );
          if (!applied) return;

          switch (ev.event.type) {
            case "bell":
              setStatusMessage("Bell");
              callbacksRef.current.onBell?.();
              break;
            case "clipboardSet":
              setStatusMessage("Clipboard write requested");
              void consent.handleClipboardSet(ev.event.target, ev.event.dataBase64);
              break;
            case "progress": {
              const progressEv = ev.event;
              const code = progressTagToCode(progressEv.state);
              const next = reduceProgress(progressRef.current, code, progressEv.percent);
              progressRef.current = next;
              setProgress(next);
              callbacksRef.current.onProgressChange?.(next);
              break;
            }
            case "mouseModeChanged":
              explicitMouseModeRef.current = ev.event.tracking;
              break;
            case "ownershipChanged":
              setIsOwner(ev.event.isOwner);
              setStatusMessage(
                ev.event.isOwner ? "Interactive owner" : "Observing read-only",
              );
              callbacksRef.current.onOwnershipChange?.(
                ev.event.isOwner,
                ev.event.ownerConnected,
              );
              break;
          }
        },
      },
    );
    streamRef.current = handle;
    appliedPriorityRef.current = {
      handle,
      priority: initialPriority,
      maxFps: initialMaxFps,
    };
    const unsubMuxConn = mux.onConnectionChange?.((connected) => {
      if (!connected) {
        lastResizeSentRef.current = null;
        setSubscribed(false);
        setIsOwner(false);
        setStatusMessage("Reconnecting");
        callbacksRef.current.onOwnershipChange?.(false, false);
      }
    });

    return () => {
      unsubMuxConn?.();
      handle.unsubscribe();
      streamRef.current = null;
      appliedPriorityRef.current = {
        handle: null,
        priority: undefined,
        maxFps: undefined,
      };
      if (findRefreshTimerRef.current !== null) {
        clearTimeout(findRefreshTimerRef.current);
        findRefreshTimerRef.current = null;
      }
      state.dispose();
    };
  }, [
    mux,
    target,
    effectiveReadOnly,
    takeOwnership,
    takeoverNonce,
    requestPaneRender,
    syncScrollOffset,
    updateImeAnchorPosition,
    scheduleFindRefresh,
  ]);

  // Dynamically update stream priority/maxFps without re-subscribing
  useEffect(() => {
    const handle = streamRef.current;
    if (!handle) return;
    const prev = appliedPriorityRef.current;
    if (
      prev.handle === handle &&
      prev.priority === priority &&
      prev.maxFps === maxFps
    ) {
      return;
    }
    appliedPriorityRef.current = { handle, priority, maxFps };
    handle.setPriority(priority ?? (effectiveReadOnly ? "normal" : "high"), maxFps);
  }, [priority, maxFps, effectiveReadOnly]);

  // Synchronize Lane 2 relay focus priority & flush accessible mirror on focus
  const prevFocusedPropRef = useRef(false);
  useEffect(() => {
    const becameFocused = Boolean(focusedProp) && !prevFocusedPropRef.current;
    prevFocusedPropRef.current = Boolean(focusedProp);
    if (focusedProp) {
      if (becameFocused) {
        streamRef.current?.focus();
      }
      updateImeAnchorPosition();
      accessibleLayerRef.current?.scheduleSync(true);
    }
  }, [focusedProp, updateImeAnchorPosition]);

  // Owner-only ResizeObserver
  const sendResizeIfOwner = useCallback(() => {
    const handle = streamRef.current;
    const vp = viewportRef.current;
    const engine = engineRef.current;
    if (!handle || !vp || !engine) return;
    if (!interactiveOwner || !handle.subscribed) return;

    const rect = vp.getBoundingClientRect();
    const width = rect.width || vp.clientWidth;
    const height = rect.height || vp.clientHeight;
    if (width <= 0 || height <= 0) return;

    const m = engine.cellMetrics;
    const dpr = m.dpr || 1;
    const cellW = m.cellWidthPx / dpr;
    const cellH = m.cellHeightPx / dpr;
    const cols = Math.max(1, Math.min(MAX_GRID_COLS, Math.floor(width / cellW)));
    const rows = Math.max(1, Math.min(MAX_GRID_ROWS, Math.floor(height / cellH)));
    const cw = Math.round(m.cellWidthPx);
    const ch = Math.round(m.cellHeightPx);

    const prev = lastResizeSentRef.current;
    if (
      prev &&
      prev.cols === cols &&
      prev.rows === rows &&
      prev.cw === cw &&
      prev.ch === ch &&
      prev.inc === (subscribed ? 1 : 0)
    ) {
      return;
    }
    lastResizeSentRef.current = { cols, rows, cw, ch, inc: subscribed ? 1 : 0 };
    handle.resize(cols, rows, cw, ch);
  }, [interactiveOwner, subscribed]);

  useEffect(() => {
    if (!interactiveOwner) return;
    sendResizeIfOwner();
    const vp = viewportRef.current;
    if (!vp || typeof ResizeObserver === "undefined") return;
    let timer: ReturnType<typeof setTimeout> | null = null;
    const ro = new ResizeObserver(() => {
      if (timer !== null) clearTimeout(timer);
      timer = setTimeout(() => {
        timer = null;
        sendResizeIfOwner();
      }, 24);
    });
    ro.observe(vp);
    return () => {
      if (timer !== null) clearTimeout(timer);
      ro.disconnect();
    };
  }, [interactiveOwner, sendResizeIfOwner, fontSize, fontFamily]);

  // IME Composition Controller
  const imeControllerRef = useRef<ImeCompositionController | null>(null);
  if (!imeControllerRef.current) {
    imeControllerRef.current = new ImeCompositionController({
      onPreeditChange: (text) => setPreeditText(text),
      onCommit: (text) => {
        const handle = streamRef.current;
        if (!handle || !callbacksRef.current.interactiveOwner) return;
        scrollbackRef.current.jumpToBottom();
        syncScrollOffset(0);
        handle.inputText(text);
      },
    });
  }

  // Scroll helper
  const scrollViewportBy = useCallback(
    (deltaLines: number) => {
      const frame = gridStateRef.current.getPresentedFrame();
      const sb = scrollbackRef.current;
      const next = sb.scrollBy(deltaLines);
      syncScrollOffset(next);
      if (next > 0 && frame) {
        void sb
          .ensureVisibleRange(frame.rows, scrollbackFetcher)
          .then(() => {
            accessibleLayerRef.current?.scheduleSync(true);
            requestPaneRender();
          })
          .catch(() => {});
      }
    },
    [scrollbackFetcher, requestPaneRender, syncScrollOffset],
  );

  // Copy helper
  const copyCurrentSelection = useCallback(() => {
    const sel = selectionRef.current;
    const frame = gridStateRef.current.getPresentedFrame();
    if (!sel || !frame) return;
    const sb = scrollbackRef.current;
    const totalSb = sb.totalScrollbackLines;
    const getRow = (absRow: number): GridRow | undefined => {
      if (absRow >= totalSb) {
        return frame.rowsData[absRow - totalSb];
      }
      const offFromBottom = totalSb - 1 - absRow;
      return sb.getLineByOffsetFromBottom(offFromBottom);
    };
    const text = extractSelectedText(getRow, sel);
    if (text) {
      void copyToClipboard(text);
    }
  }, []);

  // Search runner across scrollback + live rows
  useEffect(() => {
    if (!findOpen || !findQuery) {
      if (findRefreshTimerRef.current !== null) {
        clearTimeout(findRefreshTimerRef.current);
        findRefreshTimerRef.current = null;
      }
      setFindMatches((prev) => (prev.length === 0 ? prev : []));
      setFindMatchIdx((prev) => (prev === 0 ? prev : 0));
      return;
    }
    let cancelled = false;
    const runSearch = async () => {
      const frame = gridStateRef.current.getPresentedFrame();
      if (!frame) return;
      const sb = scrollbackRef.current;
      let sbRows = sb.getCachedChronologicalRows();
      if (sb.totalScrollbackLines > 0 && streamRef.current) {
        try {
          sbRows = await sb.loadAllForInspection(scrollbackFetcher);
        } catch {
          // Fall back to already cached rows
        }
      }
      if (cancelled) return;
      const combined = [...sbRows, ...frame.rowsData];
      const matches = findMatchesInRows(combined, findQuery, {
        caseSensitive: findCaseSensitive,
        regex: findRegex,
      });
      setSearchRowsCache(combined);
      setFindMatches(matches);
      setFindMatchIdx(0);
    };
    void runSearch();
    return () => {
      cancelled = true;
    };
  }, [findOpen, findQuery, findCaseSensitive, findRegex, findRefreshTick, scrollbackFetcher]);

  const jumpToMatch = useCallback(
    (idx: number) => {
      if (findMatches.length === 0) return;
      const wrappedIdx = ((idx % findMatches.length) + findMatches.length) % findMatches.length;
      setFindMatchIdx(wrappedIdx);
      const match = findMatches[wrappedIdx];
      const frame = gridStateRef.current.getPresentedFrame();
      if (!frame) return;
      const totalCombined = searchRowsCache.length;
      const liveStart = Math.max(0, totalCombined - frame.rows);
      if (match.rowIndex < liveStart) {
        const linesAboveLiveBottom = totalCombined - 1 - match.rowIndex;
        const desiredOffset = Math.max(
          0,
          linesAboveLiveBottom - Math.floor(frame.rows / 2),
        );
        const next = scrollbackRef.current.scrollToOffset(desiredOffset);
        syncScrollOffset(next);
        void scrollbackRef.current
          .ensureVisibleRange(frame.rows, scrollbackFetcher)
          .then(() => {
            accessibleLayerRef.current?.scheduleSync(true);
            requestPaneRender();
          })
          .catch(() => {});
      } else {
        scrollbackRef.current.jumpToBottom();
        syncScrollOffset(0);
      }
    },
    [findMatches, searchRowsCache.length, scrollbackFetcher, requestPaneRender, syncScrollOffset],
  );

  const handleExport = useCallback(
    async (format: "txt" | "md") => {
      const frame = gridStateRef.current.getPresentedFrame();
      if (!frame) return;
      const sb = scrollbackRef.current;
      let sbRows = sb.getCachedChronologicalRows();
      if (sb.totalScrollbackLines > 0 && streamRef.current) {
        try {
          sbRows = await sb.loadAllForInspection(scrollbackFetcher);
        } catch {
          // Use cached rows on failure
        }
      }
      exportGridTranscript(sbRows, frame.rowsData, format, target, frame.title || target);
    },
    [target, scrollbackFetcher],
  );

  useEffect(() => {
    if (!onExportHandle) return;
    onExportHandle({ exportTranscript: handleExport });
    return () => {
      onExportHandle(null);
    };
  }, [onExportHandle, handleExport]);

  // Focus & Blur handlers
  const focusTerminal = useCallback(() => {
    setLocalFocused(true);
    onFocusRequest?.();
    streamRef.current?.focus();
    updateImeAnchorPosition(true);
    accessibleLayerRef.current?.scheduleSync(true);
    textareaRef.current?.focus({ preventScroll: true });
    const frame = gridStateRef.current.getPresentedFrame();
    if (frame) {
      focusTrackerRef.current.emitIfNeeded(
        true,
        frame.modes,
        callbacksRef.current.interactiveOwner,
        (f) => streamRef.current?.inputFocus(f),
      );
    }
  }, [onFocusRequest, updateImeAnchorPosition]);

  const handleTextareaBlur = useCallback(() => {
    setLocalFocused(false);
    const frame = gridStateRef.current.getPresentedFrame();
    if (frame) {
      focusTrackerRef.current.emitIfNeeded(
        false,
        frame.modes,
        callbacksRef.current.interactiveOwner,
        (f) => streamRef.current?.inputFocus(f),
      );
    }
  }, []);

  // Keyboard handlers on hidden IME textarea
  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
      const native = e.nativeEvent;
      if (isImeComposingKeyEvent(native)) return;
      const frame = gridStateRef.current.getPresentedFrame();
      const modes = frame?.modes ?? 0;

      handleGridTerminalKeyDown(native, {
        modes,
        platform: callbacksRef.current.keybindingHost.platform,
        macOptionIsMeta,
        isOwner: callbacksRef.current.interactiveOwner,
        target: {
          inputText: (text) => streamRef.current?.inputText(text),
          inputKey: (key, mods, kind) => streamRef.current?.inputKey(key, mods, kind),
        },
        actions: {
          hasSelection: () => selectionRef.current !== null,
          onCopySelection: copyCurrentSelection,
          onOpenFind: () => setFindOpen(true),
          onScrollPages: (pages) => {
            const rows = frame?.rows ?? 24;
            scrollViewportBy(pages * Math.max(1, rows - 2));
          },
          onScrollToTop: () => {
            const total = scrollbackRef.current.totalScrollbackLines;
            if (total > 0) {
              const next = scrollbackRef.current.scrollToOffset(total);
              syncScrollOffset(next);
              if (frame) {
                void scrollbackRef.current
                  .ensureVisibleRange(frame.rows, scrollbackFetcher)
                  .then(() => {
                    accessibleLayerRef.current?.scheduleSync(true);
                    requestPaneRender();
                  })
                  .catch(() => {});
              }
            }
          },
          onScrollToBottom: () => {
            if (scrollbackRef.current.isScrolledUp) {
              scrollbackRef.current.jumpToBottom();
              syncScrollOffset(0);
            }
          },
          shouldYieldToAppChord: (ev) => {
            const { appBindings: b, keybindingHost: h } = callbacksRef.current;
            if (h.shell && isHostCycleChord(ev, h.platform)) return true;
            return shouldRefuseTerminalChord(ev, b, h.platform);
          },
        },
      });
    },
    [macOptionIsMeta, copyCurrentSelection, setFindOpen, scrollViewportBy, scrollbackFetcher, syncScrollOffset, requestPaneRender],
  );

  const handleKeyUp = useCallback(
    (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
      const frame = gridStateRef.current.getPresentedFrame();
      handleGridTerminalKeyUp(e.nativeEvent, {
        modes: frame?.modes ?? 0,
        platform: callbacksRef.current.keybindingHost.platform,
        macOptionIsMeta,
        isOwner: callbacksRef.current.interactiveOwner,
        target: {
          inputText: (text) => streamRef.current?.inputText(text),
          inputKey: (key, mods, kind) => streamRef.current?.inputKey(key, mods, kind),
        },
      });
    },
    [macOptionIsMeta],
  );

  const handlePaste = useCallback((e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const pastedFiles = extractClipboardFiles(e.clipboardData);
    if (pastedFiles.length > 0 && onAttachFilesRef.current && !readOnly) {
      e.preventDefault();
      onAttachFilesRef.current(pastedFiles);
      return;
    }
    if (!callbacksRef.current.interactiveOwner) return;
    const text = e.clipboardData?.getData("text/plain") ?? "";
    if (!text) return;
    e.preventDefault();
    scrollbackRef.current.jumpToBottom();
    syncScrollOffset(0);
    for (const chunk of chunkPastePayloads(text, MAX_PASTE_LEN)) {
      streamRef.current?.inputPaste(chunk.data, chunk.encoding);
    }
  }, [readOnly, syncScrollOffset]);

  const handleFileDragOver = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      if (readOnly || !onAttachFilesRef.current) return;
      if (!hasFileDragPayload(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = "copy";
      setFileDragOver(true);
    },
    [readOnly],
  );

  const handleFileDragLeave = useCallback((e: React.DragEvent<HTMLDivElement>) => {
    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
    setFileDragOver(false);
  }, []);

  const handleFileDrop = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      if (readOnly || !onAttachFilesRef.current) return;
      const dropped = extractDroppedFiles(e.dataTransfer);
      if (dropped.length === 0) return;
      e.preventDefault();
      e.stopPropagation();
      setFileDragOver(false);
      onAttachFilesRef.current(dropped);
    },
    [readOnly],
  );

  // Link hover lifecycle, drag-cancel activation, and mobile TerminalLinkBar
  const clearHoverTimers = useCallback(() => {
    if (hoverOpenTimerRef.current !== null) {
      clearTimeout(hoverOpenTimerRef.current);
      hoverOpenTimerRef.current = null;
    }
    if (hoverCloseTimerRef.current !== null) {
      clearTimeout(hoverCloseTimerRef.current);
      hoverCloseTimerRef.current = null;
    }
  }, []);

  const dismissLinkCard = useCallback(() => {
    pointerInCardRef.current = false;
    clearHoverTimers();
    hoveredLinkRef.current = null;
    setHoveredLink((prev) => (prev === null ? prev : null));
    setCardLink((prev) => (prev === null ? prev : null));
  }, [clearHoverTimers]);

  const scheduleLinkCardClose = useCallback(() => {
    clearHoverTimers();
    hoverCloseTimerRef.current = setTimeout(() => {
      hoverCloseTimerRef.current = null;
      hoverWarmUntilRef.current = Date.now() + TERMINAL_LINK_HOVER_WARM_MS;
      pointerInCardRef.current = false;
      setCardLink(null);
    }, TERMINAL_LINK_HOVER_CLOSE_GRACE_MS);
  }, [clearHoverTimers]);

  const handleCardMouseEnter = useCallback(() => {
    pointerInCardRef.current = true;
    hoveredLinkRef.current = null;
    clearHoverTimers();
  }, [clearHoverTimers]);

  const handleCardMouseLeave = useCallback(() => {
    pointerInCardRef.current = false;
    scheduleLinkCardClose();
  }, [scheduleLinkCardClose]);

  const openTerminalLink = useCallback(
    (
      uri: string,
      mode: TerminalLinkOpenMode,
      linkTarget?: { kind?: TerminalLinkKind; fileRef?: TerminalLinkFileRef },
    ) => {
      dismissLinkCard();
      if (linkTarget?.kind === "file" || linkTarget?.fileRef) {
        dispatchTerminalLink({
          kind: "file",
          uri,
          path: linkTarget.fileRef?.path ?? uri,
          line: linkTarget.fileRef?.line,
          col: linkTarget.fileRef?.col,
          server: "",
          windowId: targetRef.current,
        });
        return;
      }
      const safety = validateSafeTerminalUrl(uri);
      if (!safety.safe) {
        setBlockedToast(`Blocked unsafe link: ${safety.reason}`);
        setStatusMessage("Blocked unsafe link");
        return;
      }
      dispatchTerminalLink({
        kind: "url",
        uri: safety.normalizedUrl,
        mode: safety.protocol === "mailto:" ? "external" : mode,
        server: "",
        windowId: targetRef.current,
      });
    },
    [dismissLinkCard],
  );
  const openTerminalLinkRef = useRef(openTerminalLink);
  openTerminalLinkRef.current = openTerminalLink;

  useEffect(() => {
    dismissLinkCard();
    setMobileLink(null);
  }, [target, dismissLinkCard]);

  useEffect(() => () => clearHoverTimers(), [clearHoverTimers]);

  // Dismiss hover card whenever scroll offset changes so anchors never drift
  useEffect(() => {
    if (hoveredLinkRef.current !== null || cardLinkRef.current !== null) {
      dismissLinkCard();
    }
  }, [scrollOffset, dismissLinkCard]);

  // Mouse handlers on viewport
  const getCellAtPointer = useCallback((clientX: number, clientY: number) => {
    const vp = viewportRef.current;
    const engine = engineRef.current;
    const frame = gridStateRef.current.getPresentedFrame();
    if (!vp || !engine || !frame) return null;
    const canvasRect = canvasRef.current?.getBoundingClientRect();
    const rect =
      canvasRect && (canvasRect.width > 0 || canvasRect.height > 0)
        ? canvasRect
        : vp.getBoundingClientRect();
    const m = engine.cellMetrics;
    const dpr = m.dpr || 1;
    const cellWidthCss = m.cellWidthPx / dpr;
    const cellHeightCss = m.cellHeightPx / dpr;
    const coords = clientToCellCoords(
      clientX,
      clientY,
      rect,
      cellWidthCss,
      cellHeightCss,
      frame.cols,
      frame.rows,
    );
    return { ...coords, rect, cellWidthCss, cellHeightCss, metrics: m, frame };
  }, []);

  const detectLinkAtHit = useCallback(
    (
      hit: NonNullable<ReturnType<typeof getCellAtPointer>>,
      clientX: number,
    ): GridHoveredLink | null => {
      const rows = scrollbackRef.current.buildViewportRows(
        hit.frame.rowsData,
        hit.frame.cols,
        makeBlankRow,
      );
      const detected = detectGridLinkAt(rows, hit.row, hit.col, (id) =>
        gridStateRef.current.getHyperlink(id),
      );
      if (!detected) return null;

      const vpRect = viewportRef.current?.getBoundingClientRect();
      const hasVpRect = Boolean(vpRect && (vpRect.width > 0 || vpRect.height > 0));
      const offsetLeft = hasVpRect && vpRect ? hit.rect.left - vpRect.left : 0;
      const offsetTop = hasVpRect && vpRect ? hit.rect.top - vpRect.top : 0;
      const anchor = computeGridLinkAnchor(
        detected,
        hit.cellWidthCss,
        hit.cellHeightCss,
        hit.frame.cols,
        offsetLeft,
        offsetTop,
      );
      const pointerX =
        hasVpRect && vpRect
          ? clientX - vpRect.left
          : clientX - hit.rect.left;
      return {
        detected,
        hyperlinkId: detected.hyperlinkId,
        blockedReason: detected.blockedReason,
        link: toHoveredTerminalLink(detected, anchor, pointerX),
      };
    },
    [],
  );

  const updateHoverFromHit = useCallback(
    (next: GridHoveredLink | null) => {
      const prev = hoveredLinkRef.current;
      if (next) {
        if (isSameTerminalLink(prev?.link, next.link)) {
          hoveredLinkRef.current = next;
          return;
        }
        hoveredLinkRef.current = next;
        setHoveredLink(next);
        if (evaluateMediaQuery(COARSE_POINTER_QUERY)) return;

        clearHoverTimers();
        const openCard = cardLinkRef.current;
        if (openCard) {
          if (isSameTerminalLink(openCard.link, next.link)) return;
          hoverOpenTimerRef.current = setTimeout(() => {
            hoverOpenTimerRef.current = null;
            if (isSameTerminalLink(hoveredLinkRef.current?.link, next.link)) {
              setCardLink(next);
            }
          }, TERMINAL_LINK_HOVER_RETARGET_DELAY_MS);
          return;
        }

        const warm = Date.now() < hoverWarmUntilRef.current;
        const delay = warm ? 0 : TERMINAL_LINK_HOVER_OPEN_DELAY_MS;
        if (delay === 0) {
          setCardLink(next);
          return;
        }
        hoverOpenTimerRef.current = setTimeout(() => {
          hoverOpenTimerRef.current = null;
          if (isSameTerminalLink(hoveredLinkRef.current?.link, next.link)) {
            setCardLink(next);
          }
        }, delay);
        return;
      }

      if (prev !== null) {
        hoveredLinkRef.current = null;
        setHoveredLink(null);
        if (evaluateMediaQuery(COARSE_POINTER_QUERY)) return;
        if (pointerInCardRef.current) return;
        if (cardLinkRef.current !== null) {
          scheduleLinkCardClose();
        } else {
          clearHoverTimers();
        }
      }
    },
    [clearHoverTimers, scheduleLinkCardClose],
  );

  const activeMouseTracking = useCallback((modes: number): MouseTrackingMode => {
    return explicitMouseModeRef.current ?? mouseTrackingFromModes(modes);
  }, []);

  // Window-level mouseup (completes drag-cancel link press or selection drag),
  // Escape/keydown dismiss, and container mouseleave dismiss.
  useEffect(() => {
    const rootEl = containerRef.current;
    if (!rootEl) return;

    function onWindowMouseUp(e: MouseEvent) {
      const press = pendingLinkPressRef.current;
      if (press) {
        pendingLinkPressRef.current = null;
        swallowNextMouseUpRef.current = true;
        if (
          Math.hypot(e.clientX - press.x, e.clientY - press.y) >
          TERMINAL_LINK_DRAG_THRESHOLD_PX
        ) {
          return;
        }
        dismissLinkCard();
        if (press.link.link.kind !== "file") {
          const safety = validateSafeTerminalUrl(press.link.link.uri);
          if (!safety.safe) {
            setBlockedToast(`Blocked unsafe link: ${safety.reason}`);
            setStatusMessage("Blocked unsafe link");
            return;
          }
        }
        if (press.coarse) {
          setMobileLink({
            uri: press.link.link.uri,
            kind: press.link.link.kind,
            fileRef: press.link.link.fileRef,
          });
          return;
        }
        openTerminalLinkRef.current(
          press.link.link.uri,
          press.external ? "external" : "internal",
          press.link.link,
        );
        return;
      }

      if (isDraggingSelRef.current) {
        isDraggingSelRef.current = false;
        const sel = selectionRef.current;
        if (sel && sel.anchor.absRow === sel.focus.absRow && sel.anchor.col === sel.focus.col) {
          selectionRef.current = null;
          setSelectionVersion((v) => v + 1);
        }
      }
    }

    function onKeyDown(e: KeyboardEvent) {
      if (LINK_DISMISS_IGNORED_KEYS.has(e.key)) return;
      dismissLinkCard();
      if (e.key === "Escape") setMobileLink(null);
    }

    function onRootMouseLeave() {
      dismissLinkCard();
    }

    window.addEventListener("mouseup", onWindowMouseUp, { capture: true });
    window.addEventListener("keydown", onKeyDown, { capture: true });
    rootEl.addEventListener("mouseleave", onRootMouseLeave);
    return () => {
      pendingLinkPressRef.current = null;
      window.removeEventListener("mouseup", onWindowMouseUp, { capture: true });
      window.removeEventListener("keydown", onKeyDown, { capture: true });
      rootEl.removeEventListener("mouseleave", onRootMouseLeave);
    };
  }, [dismissLinkCard]);

  // Coarse-pointer capture-phase contextmenu gate (matching TerminalClient)
  useEffect(() => {
    const vp = viewportRef.current;
    if (!vp) return;
    const coarse = () => evaluateMediaQuery(COARSE_POINTER_QUERY);
    function suppressContextMenu(e: Event) {
      if (!coarse()) return;
      e.preventDefault();
      e.stopPropagation();
    }
    vp.addEventListener("contextmenu", suppressContextMenu, { capture: true });
    return () => {
      vp.removeEventListener("contextmenu", suppressContextMenu, { capture: true });
    };
  }, []);

  // Ctrl/Cmd+wheel and touchpad-pinch zoom gestures -> global terminalFontSize
  const fontStepRef = useRef({
    increaseTerminalFont: chromeDispatch?.increaseTerminalFont,
    decreaseTerminalFont: chromeDispatch?.decreaseTerminalFont,
  });
  fontStepRef.current = {
    increaseTerminalFont: chromeDispatch?.increaseTerminalFont,
    decreaseTerminalFont: chromeDispatch?.decreaseTerminalFont,
  };
  useEffect(() => {
    const vp = viewportRef.current;
    if (!vp) return;
    const feed = createWheelAccumulator();
    const arm = createGestureArm();
    const step = (steps: number) => {
      const { increaseTerminalFont: up, decreaseTerminalFont: down } = fontStepRef.current;
      const fn = steps > 0 ? up : down;
      if (!fn) return;
      for (let i = 0; i < Math.abs(steps); i++) fn();
    };
    const onWheel = (e: WheelEvent) => {
      dismissLinkCard();
      if (!e.ctrlKey && !e.metaKey) return;
      e.preventDefault();
      e.stopPropagation();
      step(feed(e.deltaY));
    };
    const onGestureStart = () => arm.reset();
    const onGestureChange = (e: Event) => {
      const scale = (e as { scale?: unknown }).scale;
      if (typeof scale !== "number") return;
      e.preventDefault();
      step(arm.change(scale));
    };
    vp.addEventListener("wheel", onWheel, { passive: false, capture: true });
    vp.addEventListener("gesturestart", onGestureStart);
    vp.addEventListener("gesturechange", onGestureChange);
    return () => {
      vp.removeEventListener("wheel", onWheel, { capture: true });
      vp.removeEventListener("gesturestart", onGestureStart);
      vp.removeEventListener("gesturechange", onGestureChange);
    };
  }, [dismissLinkCard]);

  // Mobile single-finger touch-to-scroll (matching TerminalClient)
  useEffect(() => {
    const vp = viewportRef.current;
    if (!vp) return;

    let startY = 0;
    let accumulatedDelta = 0;
    let activeTouch = false;

    function onTouchStart(e: TouchEvent) {
      if (!evaluateMediaQuery(COARSE_POINTER_QUERY)) {
        activeTouch = false;
        return;
      }
      if (e.touches.length !== 1) {
        activeTouch = false;
        return;
      }
      startY = e.touches[0].clientY;
      accumulatedDelta = 0;
      activeTouch = true;
    }

    function onTouchMove(e: TouchEvent) {
      if (!evaluateMediaQuery(COARSE_POINTER_QUERY)) return;
      if (!activeTouch || e.touches.length !== 1) return;

      const currentY = e.touches[0].clientY;
      const dy = startY - currentY; // positive = swiped up (see newer content)
      accumulatedDelta += dy;
      startY = currentY;

      setMobileLink(null);
      dismissLinkCard();

      const lineHeight = Math.max(
        1,
        engineRef.current?.cellMetrics.cellHeightCss || fontSizeRef.current,
      );
      const lines = Math.trunc(accumulatedDelta / lineHeight);
      if (lines === 0) return;
      accumulatedDelta -= lines * lineHeight;

      const frame = gridStateRef.current.getPresentedFrame();
      const tracking = frame ? activeMouseTracking(frame.modes) : "off";
      if (
        frame &&
        shouldForwardMouseToTerminal(tracking, false) &&
        callbacksRef.current.interactiveOwner &&
        !scrollbackRef.current.isScrolledUp
      ) {
        const col = Math.floor(frame.cols / 2);
        const row = Math.floor(frame.rows / 2);
        const kind = lines > 0 ? "scrollDown" : "scrollUp";
        const count = Math.abs(lines);
        for (let i = 0; i < count; i++) {
          streamRef.current?.inputMouse(kind, "none", col, row, 0);
        }
        return;
      }

      scrollViewportBy(-lines);
    }

    function onTouchEnd() {
      activeTouch = false;
    }

    vp.addEventListener("touchstart", onTouchStart, { passive: true, capture: true });
    vp.addEventListener("touchmove", onTouchMove, { passive: true, capture: true });
    vp.addEventListener("touchend", onTouchEnd, { passive: true, capture: true });
    vp.addEventListener("touchcancel", onTouchEnd, { passive: true, capture: true });
    return () => {
      vp.removeEventListener("touchstart", onTouchStart, { capture: true });
      vp.removeEventListener("touchmove", onTouchMove, { capture: true });
      vp.removeEventListener("touchend", onTouchEnd, { capture: true });
      vp.removeEventListener("touchcancel", onTouchEnd, { capture: true });
    };
  }, [activeMouseTracking, dismissLinkCard, scrollViewportBy]);

  const handleViewportMouseDown = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      if (
        e.target instanceof HTMLElement &&
        e.target.closest(
          "button, a, input, select, [data-testid='terminal-link-card'], [data-testid='terminal-link-bar']",
        )
      ) {
        return;
      }
      e.preventDefault();
      swallowNextMouseUpRef.current = false;
      const hit = getCellAtPointer(e.clientX, e.clientY);
      const coarse = evaluateMediaQuery(COARSE_POINTER_QUERY);

      if (!hit) {
        setMobileLink(null);
        focusTerminal();
        return;
      }

      const sb = scrollbackRef.current;
      const tracking = activeMouseTracking(hit.frame.modes);

      // Single plain left-press on any link (OSC 8 > bare URL > file path):
      // arm drag-cancel press; actual open happens on mouseup within threshold.
      if (e.button === 0 && !e.shiftKey && e.detail <= 1) {
        const linkHit = detectLinkAtHit(hit, e.clientX);
        if (linkHit) {
          if (!coarse) focusTerminal();
          const absRow = Math.max(0, sb.totalScrollbackLines - sb.offset) + hit.row;
          pendingLinkPressRef.current = {
            link: linkHit,
            x: e.clientX,
            y: e.clientY,
            external: !coarse && isExternalLinkClick(e.nativeEvent, keybindingHost.platform),
            coarse,
            anchor: { absRow, col: hit.col },
          };
          return;
        }
      }

      setMobileLink(null);
      focusTerminal();

      if (shouldForwardMouseToTerminal(tracking, e.shiftKey) && interactiveOwner && !sb.isScrolledUp) {
        streamRef.current?.inputMouse(
          "press",
          mouseButtonFromDomButton(e.button),
          hit.col,
          hit.row,
          encodeMouseModifiers(e.nativeEvent),
        );
        return;
      }

      // Local selection
      if (e.button !== 0) return;
      const absRow = Math.max(0, sb.totalScrollbackLines - sb.offset) + hit.row;
      const rows = sb.buildViewportRows(hit.frame.rowsData, hit.frame.cols, makeBlankRow);
      const vpRow = rows[hit.row];

      if (e.detail === 2) {
        selectionRef.current = selectWordAt(vpRow, absRow, hit.col);
        setSelectionVersion((v) => v + 1);
        return;
      }
      if (e.detail >= 3) {
        const totalSb = sb.totalScrollbackLines;
        const getRow = (ar: number) =>
          ar >= totalSb ? hit.frame.rowsData[ar - totalSb] : sb.getLineByOffsetFromBottom(totalSb - 1 - ar);
        selectionRef.current = selectLogicalLineAt(
          getRow,
          0,
          totalSb + hit.frame.rows - 1,
          absRow,
        );
        setSelectionVersion((v) => v + 1);
        return;
      }

      if (e.shiftKey && selectionRef.current) {
        selectionRef.current = {
          anchor: selectionRef.current.anchor,
          focus: { absRow, col: hit.col },
        };
      } else {
        selectionRef.current = {
          anchor: { absRow, col: hit.col },
          focus: { absRow, col: hit.col },
        };
        isDraggingSelRef.current = true;
      }
      setSelectionVersion((v) => v + 1);
    },
    [
      focusTerminal,
      getCellAtPointer,
      activeMouseTracking,
      detectLinkAtHit,
      keybindingHost.platform,
      interactiveOwner,
    ],
  );

  const handleViewportMouseMove = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      const hit = getCellAtPointer(e.clientX, e.clientY);
      if (!hit) return;

      const sb = scrollbackRef.current;
      const tracking = activeMouseTracking(hit.frame.modes);

      // Dragging past threshold cancels pending link press and starts selection
      const press = pendingLinkPressRef.current;
      if (press) {
        if (
          Math.hypot(e.clientX - press.x, e.clientY - press.y) >
          TERMINAL_LINK_DRAG_THRESHOLD_PX
        ) {
          pendingLinkPressRef.current = null;
          dismissLinkCard();
          const absRow = Math.max(0, sb.totalScrollbackLines - sb.offset) + hit.row;
          selectionRef.current = {
            anchor: press.anchor,
            focus: { absRow, col: hit.col },
          };
          isDraggingSelRef.current = true;
          setSelectionVersion((v) => v + 1);
        }
        return;
      }

      if (isDraggingSelRef.current && selectionRef.current) {
        const absRow = Math.max(0, sb.totalScrollbackLines - sb.offset) + hit.row;
        selectionRef.current = {
          anchor: selectionRef.current.anchor,
          focus: { absRow, col: hit.col },
        };
        setSelectionVersion((v) => v + 1);
        return;
      }

      if (
        shouldForwardMouseToTerminal(tracking, e.shiftKey) &&
        interactiveOwner &&
        !sb.isScrolledUp &&
        (tracking === "anyEvent" || (tracking === "buttonEvent" && e.buttons !== 0))
      ) {
        const btn = mouseButtonFromButtonsMask(e.buttons);
        const mods = encodeMouseModifiers(e.nativeEvent);
        if (mouseMoveDeduperRef.current.shouldEmitMove(hit.col, hit.row, btn, mods)) {
          streamRef.current?.inputMouse("move", btn, hit.col, hit.row, mods);
        }
      }

      // Inspect cell for OSC 8 > bare URL > file path link hover
      updateHoverFromHit(detectLinkAtHit(hit, e.clientX));
    },
    [
      getCellAtPointer,
      activeMouseTracking,
      interactiveOwner,
      dismissLinkCard,
      detectLinkAtHit,
      updateHoverFromHit,
    ],
  );

  const handleViewportMouseUp = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      if (swallowNextMouseUpRef.current) {
        swallowNextMouseUpRef.current = false;
        return;
      }
      if (isDraggingSelRef.current) {
        isDraggingSelRef.current = false;
        const sel = selectionRef.current;
        if (sel && sel.anchor.absRow === sel.focus.absRow && sel.anchor.col === sel.focus.col) {
          selectionRef.current = null;
          setSelectionVersion((v) => v + 1);
        }
      }
      const hit = getCellAtPointer(e.clientX, e.clientY);
      if (!hit) return;
      const tracking = activeMouseTracking(hit.frame.modes);
      if (
        shouldForwardMouseToTerminal(tracking, e.shiftKey) &&
        interactiveOwner &&
        !scrollbackRef.current.isScrolledUp
      ) {
        streamRef.current?.inputMouse(
          "release",
          mouseButtonFromDomButton(e.button),
          hit.col,
          hit.row,
          encodeMouseModifiers(e.nativeEvent),
        );
      }
    },
    [getCellAtPointer, activeMouseTracking, interactiveOwner],
  );

  const handleViewportWheel = useCallback(
    (e: React.WheelEvent<HTMLDivElement>) => {
      if (e.ctrlKey || e.metaKey) return;
      const hit = getCellAtPointer(e.clientX, e.clientY);
      if (!hit) return;
      const tracking = activeMouseTracking(hit.frame.modes);
      if (
        shouldForwardMouseToTerminal(tracking, e.shiftKey) &&
        interactiveOwner &&
        !scrollbackRef.current.isScrolledUp
      ) {
        const kinds = wheelEventToMouseKinds(e.deltaX, e.deltaY);
        const mods = encodeMouseModifiers(e.nativeEvent);
        for (const k of kinds) {
          streamRef.current?.inputMouse(k, "none", hit.col, hit.row, mods);
        }
        return;
      }

      if (e.deltaY !== 0) {
        const lines = e.deltaY < 0 ? 3 : -3;
        scrollViewportBy(lines);
      }
    },
    [getCellAtPointer, activeMouseTracking, interactiveOwner, scrollViewportBy],
  );

  // Preedit coordinates are only needed during active IME composition.
  const metrics = engineRef.current?.cellMetrics ?? {
    cellWidthCss: 8,
    cellHeightCss: 16,
  };
  const preeditPos = useMemo(() => {
    if (!preeditText) return { left: 0, top: 0 };
    const frame = gridStateRef.current.getPresentedFrame();
    if (!frame) return { left: 0, top: 0 };
    const vpW = viewportRef.current?.clientWidth || 640;
    const vpH = viewportRef.current?.clientHeight || 400;
    return computeImeAnchorPosition(
      frame.cursor.col,
      frame.cursor.row,
      metrics.cellWidthCss,
      metrics.cellHeightCss,
      vpW,
      vpH,
    );
  }, [preeditText, metrics.cellWidthCss, metrics.cellHeightCss]);

  const selfOrigins = useMemo(
    () => [
      tabLinkCtx.canonicalUrl,
      tabLinkCtx.windowOrigin ||
        hostConn.origin ||
        (typeof window !== "undefined" ? window.location.origin : ""),
    ],
    [tabLinkCtx.canonicalUrl, tabLinkCtx.windowOrigin, hostConn.origin],
  );
  const cardClassification = useMemo(
    () =>
      cardLink
        ? classifyTerminalLink(cardLink.link.uri, selfOrigins, shellHosts, cardLink.link)
        : null,
    [cardLink, selfOrigins, shellHosts],
  );
  const mobileClassification = useMemo(
    () =>
      mobileLink
        ? classifyTerminalLink(mobileLink.uri, selfOrigins, shellHosts, mobileLink)
        : null,
    [mobileLink, selfOrigins, shellHosts],
  );

  return (
    <div
      ref={containerRef}
      data-testid={testId}
      data-target={target}
      data-is-owner={interactiveOwner ? "true" : "false"}
      data-term-state={termState}
      data-file-drag-over={fileDragOver ? "true" : undefined}
      onDragOver={handleFileDragOver}
      onDragLeave={handleFileDragLeave}
      onDrop={handleFileDrop}
      className={`relative flex flex-col w-full h-full overflow-hidden bg-bg-inset ${
        fileDragOver ? "ring-2 ring-accent ring-inset" : ""
      } ${className}`}
      style={{ backgroundColor: activePalette.background }}
    >
      {fileDragOver && (
        <div
          data-testid="grid-terminal-drop-overlay"
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 z-30 flex items-center justify-center bg-accent/10 backdrop-blur-[1px]"
        >
          <div className="rounded-md border border-accent bg-bg-card/95 px-3 py-1.5 font-mono text-xs font-medium text-text-primary shadow-lg">
            Drop files to attach
          </div>
        </div>
      )}
      {/* OSC 9;4 Progress bar */}
      {progress.kind !== "idle" && (
        <div
          data-testid="grid-terminal-progress"
          data-progress-kind={progress.kind}
          data-progress-value={progress.kind === "indeterminate" ? "" : String(progress.value)}
          className="h-[2px] w-full bg-bg-inset shrink-0 overflow-hidden"
        >
          <div
            className={`h-full transition-all duration-150 ${
              progress.kind === "error"
                ? "bg-signal-red"
                : progress.kind === "paused"
                  ? "bg-accent-amber"
                  : progress.kind === "indeterminate"
                    ? "bg-accent animate-pulse w-1/2"
                    : "bg-accent-green"
            }`}
            style={{
              width:
                progress.kind === "indeterminate" ? "50%" : `${progress.value}%`,
            }}
          />
        </div>
      )}

      {/* Find bar + export controls */}
      {findOpen && (
        <FindBar
          testId="grid-find-bar"
          query={findQuery}
          matchIndex={findMatchIdx}
          matchCount={findMatches.length}
          onQueryChange={setFindQuery}
          onNext={() => jumpToMatch(findMatchIdx + 1)}
          onPrev={() => jumpToMatch(findMatchIdx - 1)}
          onClose={() => setFindOpen(false)}
          scopeNote={
            scrollbackRef.current.totalScrollbackLines > 0
              ? `${scrollbackRef.current.totalScrollbackLines} scrollback lines`
              : "live grid"
          }
          toggles={
            <div className="flex items-center gap-1">
              <button
                type="button"
                data-testid="grid-find-case"
                onClick={() => setFindCaseSensitive((v) => !v)}
                aria-pressed={findCaseSensitive}
                className={`px-1.5 h-7 rounded text-xs font-mono border ${
                  findCaseSensitive
                    ? "border-accent-green text-accent-green bg-bg-card"
                    : "border-border text-text-secondary"
                }`}
                title="Case sensitive"
              >
                Aa
              </button>
              <button
                type="button"
                data-testid="grid-find-regex"
                onClick={() => setFindRegex((v) => !v)}
                aria-pressed={findRegex}
                className={`px-1.5 h-7 rounded text-xs font-mono border ${
                  findRegex
                    ? "border-accent-green text-accent-green bg-bg-card"
                    : "border-border text-text-secondary"
                }`}
                title="Regular expression"
              >
                .*
              </button>
              <button
                type="button"
                data-testid="grid-export-txt"
                onClick={() => void handleExport("txt")}
                className="px-1.5 h-7 rounded text-xs font-mono border border-border text-text-secondary hover:text-text-primary"
                title="Export transcript as .txt"
              >
                .txt
              </button>
              <button
                type="button"
                data-testid="grid-export-md"
                onClick={() => void handleExport("md")}
                className="px-1.5 h-7 rounded text-xs font-mono border border-border text-text-secondary hover:text-text-primary"
                title="Export transcript as .md"
              >
                .md
              </button>
            </div>
          }
        />
      )}

      {/* OSC 52 Clipboard consent prompt */}
      {pendingClipboard && (
        <ClipboardConsentBar
          request={pendingClipboard}
          onAllowOnce={() => void consentRef.current.allowOnce()}
          onAlwaysAllow={() => void consentRef.current.alwaysAllow()}
          onDeny={() => consentRef.current.deny()}
        />
      )}

      {/* Terminal viewport */}
      <div
        ref={viewportRef}
        data-testid="grid-terminal-viewport"
        className={`relative flex-1 min-h-0 w-full select-none coarse:touch-none ${
          interactiveOwner ? "overflow-hidden" : "overflow-auto"
        }`}
        style={{
          cursor: hoveredLink ? "pointer" : "text",
          backgroundColor: activePalette.background,
        }}
        onContextMenu={(e) => e.preventDefault()}
        onMouseDown={handleViewportMouseDown}
        onMouseMove={handleViewportMouseMove}
        onMouseUp={handleViewportMouseUp}
        onMouseLeave={() => {
          hoveredLinkRef.current = null;
          setHoveredLink(null);
          if (!pointerInCardRef.current) {
            if (cardLinkRef.current !== null) {
              scheduleLinkCardClose();
            } else {
              clearHoverTimers();
            }
          }
        }}
        onWheel={handleViewportWheel}
      >
        <canvas
          ref={canvasRef}
          data-testid="grid-terminal-canvas"
          className="block shrink-0"
          style={{ imageRendering: "pixelated" }}
        />

        {/* Cursor-anchored hidden IME textarea (positioned imperatively via ref) */}
        <textarea
          ref={textareaRef}
          data-testid="grid-ime-input"
          aria-label={`Terminal ${target} input`}
          autoCapitalize="off"
          autoComplete="off"
          autoCorrect="off"
          spellCheck={false}
          readOnly={!interactiveOwner}
          className="absolute left-0 top-0 w-px h-4 opacity-0 resize-none border-0 p-0 m-0 outline-none pointer-events-none"
          onKeyDown={handleKeyDown}
          onKeyUp={handleKeyUp}
          onPaste={handlePaste}
          onBlur={handleTextareaBlur}
          onCompositionStart={() => {
            updateImeAnchorPosition(true);
            imeControllerRef.current?.onCompositionStart();
          }}
          onCompositionUpdate={(e) =>
            imeControllerRef.current?.onCompositionUpdate(e.data ?? "")
          }
          onCompositionEnd={(e) =>
            imeControllerRef.current?.onCompositionEnd(e.data ?? "", textareaRef.current)
          }
          onInput={() => {
            if (textareaRef.current) {
              imeControllerRef.current?.onDirectInput(textareaRef.current);
            }
          }}
        />

        {/* IME preedit preview overlay */}
        {preeditText && (
          <div
            ref={preeditRef}
            data-testid="grid-ime-preedit"
            className="absolute z-20 px-1 bg-bg-card text-text-primary border-b-2 border-accent-green font-mono pointer-events-none"
            style={{
              left: `${preeditPos.left}px`,
              top: `${preeditPos.top}px`,
              fontSize: `${fontSize}px`,
              lineHeight: `${metrics.cellHeightCss}px`,
            }}
          >
            {preeditText}
          </div>
        )}

        {/* Adaptive hover card (OSC 8, bare URL, file path) or blocked-URL safety indicator */}
        {cardLink && cardClassification && (
          cardLink.blockedReason ? (
            <div
              data-testid="grid-blocked-link-badge"
              className="absolute z-30 px-2 py-1 rounded border border-signal-red bg-bg-card text-signal-red font-mono text-xs shadow-lg"
              style={{
                left: `${Math.max(8, cardLink.link.anchor.left)}px`,
                top: `${Math.max(8, cardLink.link.anchor.top - 28)}px`,
              }}
              onMouseEnter={handleCardMouseEnter}
              onMouseLeave={handleCardMouseLeave}
            >
              Blocked unsafe URL: {cardLink.blockedReason}
            </div>
          ) : (
            <TerminalLinkCard
              link={cardLink.link}
              classification={cardClassification}
              platform={keybindingHost.platform}
              containerRef={viewportRef}
              onOpenInternal={(uri) => openTerminalLink(uri, "internal", cardLink.link)}
              onOpenExternal={(uri) => openTerminalLink(uri, "external", cardLink.link)}
              onMouseEnter={handleCardMouseEnter}
              onMouseLeave={handleCardMouseLeave}
            />
          )
        )}

        {/* Blocked URL notification */}
        {blockedToast && (
          <div
            data-testid="grid-blocked-link-toast"
            role="alert"
            className="absolute top-2 right-2 z-30 flex items-center gap-2 px-2.5 py-1 rounded border border-signal-red bg-bg-card text-signal-red text-xs font-mono shadow-lg"
          >
            <span>{blockedToast}</span>
            <button
              type="button"
              onClick={() => setBlockedToast(null)}
              className="text-text-secondary hover:text-text-primary"
              aria-label="Dismiss blocked URL warning"
            >
              ×
            </button>
          </div>
        )}

        {/* Observer / Read-only pill + Take control */}
        {subscribed &&
          (effectiveReadOnly ||
            (!isOwner && priority !== "normal" && priority !== "paused")) && (
          <div
            data-testid="grid-observer-pill"
            className="absolute top-2 left-2 z-20 flex items-center gap-2 px-2.5 py-1 rounded border border-border bg-bg-card/90 text-xs font-mono text-text-secondary shadow"
          >
            <span>Observing · Read-only</span>
            {allowTakeover && (
              <button
                type="button"
                data-testid="grid-take-control"
                onClick={(e) => {
                  e.stopPropagation();
                  setTakeoverNonce((n) => n + 1);
                }}
                className="px-1.5 py-0.5 rounded border border-accent-green/60 text-accent-green hover:bg-bg-inset transition-colors"
              >
                Take control
              </button>
            )}
          </div>
        )}

        {/* Exited badge */}
        {termState === "exited" && (
          <div
            data-testid="grid-exited-badge"
            className="absolute bottom-2 left-2 z-20 px-2 py-1 rounded border border-border bg-bg-card/90 text-xs font-mono text-text-secondary"
          >
            Exited{exitCode !== null ? ` (code ${exitCode})` : ""}
          </div>
        )}

        {/* Scrollback Jump to bottom button */}
        {scrollOffset > 0 && (
          <button
            type="button"
            data-testid="grid-jump-to-bottom"
            onClick={(e) => {
              e.stopPropagation();
              scrollbackRef.current.jumpToBottom();
              syncScrollOffset(0);
            }}
            className="absolute bottom-2 right-2 z-20 px-2.5 py-1 rounded border border-border bg-bg-card/95 text-xs font-mono text-accent-green hover:bg-bg-inset shadow"
          >
            Jump to bottom ({scrollOffset})
          </button>
        )}

        {/* Bounded accessible DOM text mirror + polite live announcer */}
        <AccessibleTextLayer
          ref={accessibleLayerRef}
          getSnapshot={getAccessibleSnapshot}
          statusMessage={statusMessage}
          label={`Terminal ${target}`}
        />
      </div>

      {/* Coarse-pointer / mobile docked link action bar */}
      {mobileLink && mobileClassification && (
        <TerminalLinkBar
          uri={mobileLink.uri}
          classification={mobileClassification}
          onOpenInternal={(uri) => openTerminalLink(uri, "internal", mobileLink)}
          onOpenExternal={(uri) => openTerminalLink(uri, "external", mobileLink)}
          onDismiss={() => setMobileLink(null)}
        />
      )}
    </div>
  );
}
