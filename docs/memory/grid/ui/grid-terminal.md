---
type: memory
description: "Grid terminal renderer and HMXP v1 state, host-keyed streams, shared GPU atlas, canvas sizing, sequence checks, recovery and the dev harness."
---
# Grid terminal transport and rendering

**Domain**: grid/ui

## Overview

`GridTerminal` in `app/frontend/src/components/grid-terminal/grid-terminal.tsx` renders live gmuxd streams from the HMXP v1 protocol over `/ws/grid/terminals`. See [terminal input and compose](/grid/ui/terminal-input.md) for focus, stream ownership and clipboard consent.

## TypeScript HMXP v1 Codec & State (`src/lib/gmux/`)

### Wire Codec & Envelope Demux (`types.ts`, `codec.ts`)

- **WebSocket binary envelopes (`decodeWsBinaryFrame`)**: Demuxes `[u32 BE streamId][u8 1][GRID_SNAPSHOT]`, `[u32 BE streamId][u8 2][GRID_UPDATE]`, and `[u32 BE streamId][u8 3][u32 BE reqId][SCROLLBACK_PAGE]`.
- **Strict HMXP v1 validation (`WireReader`, `Reassembler`, `decodeHmxpStream`)**: Enforces all v1 bounds (`MaxGridCols = 1024`, `MaxGridRows = 512`, `MaxGraphemeBytes = 64`, `MaxTitleLen = 512`, `MaxScrollbackPageRows = 512`), strict `0|1` booleans, fatal UTF-8 (`TextDecoder("utf-8", { fatal: true })`), unknown enum rejection, reserved-bit rejection (cell header bit 7, cell attrs bit 15, unknown row/scrollback flags), RLE column-sum equality, and zero trailing bytes. Decodes all 8 frozen golden `.hmx` binary fixtures in `app/backend/internal/gmux/testdata/*.hmx`.

### Authoritative Grid Buffer & Event Dedup (`grid-state.ts`)

- **`GridTerminalState`**: Applies atomic `GRID_SNAPSHOT` frames and contiguous `GRID_UPDATE` deltas (`baseSeq === currentFrameSeq` and `frameSeq > baseSeq` with matching `incarnation` and dimensions). Any sequence gap or mismatch marks the stream out-of-sync, emits `onNeedResync(lastSeenSeq)`, and ignores subsequent deltas until a fresh `GRID_SNAPSHOT` arrives.
- **Synchronized output (`?2026`, `TerminalMode.SynchronizedOutput = 1<<11`)**: Buffers updates in working state (copy-on-write on `rowsData`) while `SynchronizedOutput` is set and commits the presented frame once cleared or after a bounded `150 ms` safety deadline (`SYNC_OUTPUT_SAFETY_TIMEOUT_MS`), preventing torn mid-frame output or wedged displays.
- **Ordered event deduplication & hyperlinks**: Tracks monotonic `lastEventSeq` on the active stream generation (resetting when the binary `GRID_SNAPSHOT` generation advances), ignoring replayed `terminalEvent`s with `eventSeq <= lastEventSeq`. Maintains a bounded LRU hyperlink table (`MAX_HYPERLINK_ENTRIES = 4096`) per generation populated by `hyperlinkDefine` events.

### Multiplexed Transport Client (`grid-mux.ts`)

- **Host-keyed `GridTerminalMux` pool (`getGridTerminalMux(hostKey?, wsUrl?)`, `disposeGridTerminalMux(hostKey)`)**: Maintains one `/ws/grid/terminals` WebSocket (`binaryType = "arraybuffer"`) per `hostKey` (derived from `HostConnection` via `hostKeyForConnection` and `resolveHostWsUrl("/ws/grid/terminals", conn)`) in `muxPool` (`Map<string, GridTerminalMux>`) with monotonic non-zero `u32` `streamId` and `reqId` allocation across all client→server JSON ops (`subscribe`, `unsubscribe`, `resync`, `setPriority`, `focus`, `inputText`, `inputKey`, `inputPaste`, `inputRaw`, `inputMouse`, `inputFocus`, `resize`, `scrollbackGet`, `ping`). Subscriptions address terminals solely by public entity `target` (`sfc_<ULID>`, `res_<ULID>`, or `tab_<ULID>`) with zero `muxId`/`terminalId`/`incarnation` fields on wire frames. Disposing or interrupting one host's mux leaves sibling hosts' streams undisturbed, and overlapping `target` streams across hosts stay isolated.
- **Connection state & write gating**: `onConnectionChange(cb)` notifies subscribers on WebSocket open/close/disconnect transitions, and `canWriteStream()` enforces `!closed && !readOnly && isOwner && subscribed`, blocking input and resize frames client-side whenever a stream is read-only, unsubscribed, or demoted via `ownershipChanged`. `<GridTerminal>` clears `lastResizeSentRef.current` on `onSubscribed` and disconnect so reconnects/respawns with unchanged viewport dimensions always send an initial resize.
- **Lifecycle hygiene**: Exponential-backoff reconnect (`1s` → `30s`) re-subscribes active streams without escalating to `takeOwnership: true` (emitting `resync(lastSeenSeq)` on sequence gaps), paired with `30s` heartbeat / `60s` liveness timeout (`< 90s` server deadline), `visibilitychange` priority throttling (`paused` when hidden, restored on `visible`), and `online`/`pageshow` wake probes; independent stream handles let panes switch public `target` IDs without disturbing sibling streams.

- **`GridTerminal` imperative frame pipeline (`src/components/grid-terminal/grid-terminal.tsx`)**: Holds presented frames exclusively in `gridStateRef` and schedules repaints directly through `GridRendererEngine.requestRender(paneId)` without per-frame React `setState` reconciliation. `scrollOffset` state updates only when numeric offset changes (`scrollOffsetRef` guard), hidden IME `<textarea>` anchor coordinates update imperatively on `textareaRef.current.style` when focused, and FindBar live search refresh runs throttled (`150 ms`) only while `findOpen && findQuery` is active.
- **Dynamic priority & focus updates**: `priority` and `maxFps` prop updates apply to active streams via `GridStreamHandle.setPriority(...)`, and `focused` transitions apply via `handle.focus()`, without unsubscribing or re-subscribing the HMXP stream. Unfocused `normal`/`paused` Grid splits suppress the `Observing · Read-only` pill unless `readOnly` is active or `priority === "high"` without ownership.

## Shared GPU Glyph-Atlas Renderer (`src/lib/gmux/renderer/`)

- **Reference-counted `GridRendererEngine`**: Shared per browser tab (`acquireGridRendererEngine` / `releaseGridRendererEngine`) with rAF-coalesced dirty-pane scheduling and diagnostics on `window.__rkGridRenderer`.
- **O(1) canvas architecture & 1:1 CSS pixel sizing (`types-renderer.ts`)**: Every pane mounts a `"2d"` display `<canvas>`. `WebGPUBackend` renders onto a single shared offscreen WebGPU `<canvas>` (`GPUDevice`) and blits to each pane's `"2d"` canvas via `drawImage`; `WebGL2Backend` renders onto a single shared offscreen `WebGL2RenderingContext` and blits to each pane's `"2d"` canvas; `Canvas2DBackend` renders directly onto the pane's `"2d"` canvas. Keeping pane display canvases strictly `"2d"` prevents browser context-mode lock-in across `WebGPU` ↔ `WebGL2` ↔ `Canvas2D` transitions and limits WebGL contexts to 1 regardless of pane count. All three backends invoke `syncPaneCanvasSize(canvas, targetW, targetH, dpr)` to size both the backing buffer (`targetW = max(1, cols * cellWidthPx)` × `targetH = max(1, rows * cellHeightPx)`) and inline CSS box (`${targetW / dpr}px` × `${targetH / dpr}px`). `<canvas>` renders top-left aligned (`block shrink-0`, never `w-full h-full`) inside a container and `grid-terminal-viewport` painted with `activePalette.background` so rendered CSS line height (`cellHeightPx / dpr`) remains constant across viewport heights, split drags, and sidebar resizes.
- **Software-GL detection & `auto` Canvas2D routing (`webgl2-backend.ts`, `webgpu-backend.ts`, `engine.ts`)**: `detectSoftwareWebGLRenderer` inspects `WEBGL_debug_renderer_info` (`UNMASKED_RENDERER_WEBGL` / `UNMASKED_VENDOR_WEBGL`) and `gl.RENDERER` / `gl.VENDOR` for software rasterizers (`SwiftShader`, `llvmpipe`, `softpipe`, `Software`, `Basic Render Driver`, `Mesa OffScreen`, `Microsoft Basic Render`), and `WebGPUBackend.create()` checks `adapter.isFallbackAdapter`. Under `preferredBackend === "auto"`, `GridRendererEngine` skips software WebGL2 (explicitly calling `WEBGL_lose_context.loseContext()` and zeroing probe canvas dimensions so `webglContextCount === 0` with zero offscreen `drawImage` `ReadPixels` stalls) and software WebGPU fallback adapters, selecting `Canvas2DBackend` directly. Explicit `preferredBackend="webgl2"` or `"webgpu"` overrides still select their requested GPU backend.
- **`Canvas2DBackend` fast path (`canvas2d-backend.ts`)**: Skips default-styled empty cells, caches CSS color strings up to `MAX_COLOR_CSS_CACHE = 4096`, aligns monospace runs via cached `ctx.letterSpacing`, batches contiguous printable ASCII runs into single `ctx.fillText` calls without per-cell `save/clip/restore`, and resets `letterSpacing` to `"0px"` before non-ASCII, wide, or emoji glyphs.
- **Context-loss recovery**: `WebGL2Backend` caches the `WEBGL_lose_context` handle before loss (since `gl.getExtension` returns `null` while lost per the WebGL spec), falls back immediately to `Canvas2DBackend` on `webglcontextlost`, and rebuilds shaders/buffers/atlas texture on `webglcontextrestored`; `dispose()` releases GL buffers/programs/textures, triggers `loseContext()`, and zeroes canvas dimensions. `WebGPUBackend` handles `device.lost` by falling back cleanly to `WebGL2Backend` / `Canvas2DBackend`.

### Glyph Atlas, Palette & Cell Fidelity (`glyph-atlas.ts`, `palette.ts`, `gpu-instances.ts`)

- **DPR-aware `GlyphAtlas`**: Shelf-packed RGBA canvas texture (`1024×1024` initial, growing to `2048×2048`) keyed by `(text, bold, italic, wide)` with cache invalidation on `fontFamily`, `fontSizeCss`, or `devicePixelRatio` changes. Monochrome glyphs rasterize white for 24-bit RGB shader tinting; pictorial/ZWJ emoji clusters (`isColorEmojiText`) rasterize in full RGBA (`isColorGlyph = true`); `CellWidth.Wide` allocates two cells while `SpacerTail`/`SpacerHead` skip glyph draw. `PaneInstanceBuilder.build()` checks `atlas.atlasGeneration` after the cell loop and rebuilds once if mid-frame growth/compaction occurred.
- **`ResolvedPalette`**: Resolves `ThemePalette` (`ThemeContext`) + ANSI 0–15 + xterm 16–231 cube + 232–255 grayscale + 24-bit RGB, SGR `Bold`/`Faint`/`Italic`/`Inverse`/`Invisible`/`Blink` (paused under `prefers-reduced-motion`)/`Strikethrough`/`Overline`, all 5 underline variants (`Single`/`Double`/`Curly`/`Dotted`/`Dashed`) with independent `underlineColor`, `ModeReverseVideo`, selection/search highlights (via shared `blendRgb`), and all 4 cursor shapes (`block`, `underline`, `bar`, `hollowBlock`).

## Design decisions

### Imperative Ref-Backed `<GridTerminal>` Frame Pipeline with Pull-Based `<AccessibleTextLayer>`
Store presented grid frames exclusively in `gridStateRef` (never React `useState`), trigger canvas repaints via `GridRendererEngine.requestRender(paneId)`, update IME `<textarea>` position via direct DOM `style` writes when focused, and drive `<AccessibleTextLayer>` via an imperative `scheduleSync` handle with a `250 ms` trailing debounce and shallow line-equality check.
Eliminates 10–60 Hz React reconciliation and DOM tree rebuilds per pane, which saturated Chromium's main thread to ~98% at 4–16 active panes during `SHL-101`.
**Rejected option** — Throttling `setPresented` in React state (still re-renders the entire `<GridTerminal>` component tree and children during active streams) or removing `<AccessibleTextLayer>` (breaks screen-reader accessibility and Playwright accessible text assertions).
*Introduced by*: 261228-vuei-grid-terminal-perf-webview-teardown

### Software-GL Avoidance Scoped to `preferredBackend="auto"`
Detect software WebGL2 rasterizers (`SwiftShader`, `llvmpipe`, `softpipe`, `Software`, `Basic Render Driver`, `Mesa OffScreen`, `Microsoft Basic Render`) via `WEBGL_debug_renderer_info` + `gl.RENDERER` and skip WebGL2 (explicitly calling `WEBGL_lose_context.loseContext()` and zeroing probe canvas dimensions) in `GridRendererEngine` when `preferredBackend === "auto"`, while honoring explicit `preferredBackend === "webgl2"`.
Eliminates Chromium's `GPU stall due to ReadPixels` on offscreen WebGL2 → 2D `drawImage` blits on software GL environments without breaking hardware GPU rendering or explicit WebGL2 context-loss E2E/unit tests running in headless Chromium.
**Rejected option** — Unconditionally banning WebGL2 on software GL even for explicit overrides (breaks headless WebGL context-loss testing) or removing the shared offscreen blit architecture (hits Chromium's ~16-context WebGL eviction limit on hardware GPUs).
*Introduced by*: 261228-vuei-grid-terminal-perf-webview-teardown

### Exact 1:1 CSS Pixel Canvas Sizing Across All Renderer Backends
Synchronize `canvas.style.width = "${targetW / dpr}px"` and `canvas.style.height = "${targetH / dpr}px"` alongside `canvas.width` / `canvas.height` via shared `syncPaneCanvasSize` across `Canvas2DBackend`, `WebGL2Backend`, and `WebGPUBackend`, render `<canvas>` as `block shrink-0` (never `w-full h-full`), and derive owner `cols`/`rows` and pointer hit-testing from `cellWidthPx / dpr` × `cellHeightPx / dpr`.
Every backend sizes the backing buffer to integer cell device pixels (`cols * cellWidthPx × rows * cellHeightPx`); CSS `w-full h-full` stretched rows whenever container height was not an exact cell multiple and stretched read-only observer views. Explicit CSS dimensions from `target / dpr` guarantee constant 1:1 cell geometry across viewport resizes, fractional DPRs, and observer scrolling.
**Rejected option** — Padding the backing buffer to arbitrary viewport pixels (forces GPU/2D reallocations on every 1px resize and breaks observer scroll/clip).
*Introduced by*: 261230-rr6o-terminal-sizing-split-priority-sidebar-resize

### Host-keyed `GridTerminalMux` pool over a bare process-wide singleton
Key `GridTerminalMux` instances in a `Map<string, GridTerminalMux>` pool (`getGridTerminalMux(hostKey, wsUrl)`) indexed by `HostConnection` identity rather than holding a single global socket instance.
Isolates `/ws/grid/terminals` WebSockets, `streamId`/`reqId` spaces, reconnect timers, and overlapping `target` subscriptions across concurrent or switched hosts (including bundled-UI multi-host sessions), while preserving zero-config default behavior in browser/viewer mode.
**Rejected option** — A single process-wide `GridTerminalMux` singleton (causes stream/reconnect cross-talk and URL collisions when switching or running multiple hosts).
*Introduced by*: 261230-n0oq-packaged-electron-ui-two-hosts

Test the renderer at the dev-only `/__grid-terminal` harness and exercise software fallback, context restoration and burst repaint behavior in `grid-terminal.spec.ts` and `grid-terminal-perf.spec.ts`.

## Implementation references

`261230-n0oq-packaged-electron-ui-two-hosts`, `261228-vuei-grid-terminal-perf-webview-teardown`, `261230-rr6o-terminal-sizing-split-priority-sidebar-resize`
