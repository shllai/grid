---
type: memory
description: "Wire bounds and framing, stream ownership, socket resolution, multiplexing, restart survival and pinned engine tests."
---
# gmux relay and HMXP v1

**Domain**: grid

`internal/gmux` implements Grid's authenticated Go client for `shllai/gmux` (`gmuxd`) Unix domain sockets over frozen Wire Protocol v1 (`HMXP`). It pairs with the `/ws/grid/terminals` multiplexed WebSocket relay in [api-and-sockets](/grid/api-and-sockets.md) and the frontend HMXP v1 client and shared GPU renderer in [ui/grid-terminal](/grid/ui/grid-terminal.md) (261227-v7e7-hexomux-go-relay-hmxp, 261227-s3gt-grid-browser-terminal-renderer, SHL-139).

## Wire Protocol v1 Codec & Client (`internal/gmux`)

### Framing, Bounds, and Interleaved Fragmentation (`wire.go`, `frame.go`)

- **Fixed 20-byte little-endian header**: `magic = "HMXP"`, `version = 1`, `opcode u16`, `flags u16`, `reserved = 0`, `request_id u32`, `payload_len u32`.
- **Flags & strict rejection**: `FlagFragmented (0x0001)`, `FlagFragmentFirst (0x0002)`, `FlagFragmentLast (0x0004)`. Decoders reject wrong magic, unsupported versions, unknown flag bits (`0xFFF8`), `First`/`Last` flags without `FlagFragmented`, non-zero `reserved`, invalid booleans (anything outside `0|1`), invalid UTF-8, out-of-bounds lengths, unknown enum tags, and trailing unread payload bytes.
- **Protocol bounds**: `MinFramePayloadLen = 16 KiB`, `DefaultMaxFramePayloadLen = 256 KiB`, `MaxFramePayloadLen = 1 MiB`, `MaxReassembledMessageLen = 8 MiB`, `MaxFragmentCount = 64`, `MaxInflightFragmentStreams = 64`, `MaxGridCols = 1024`, `MaxGridRows = 512`, `MaxGraphemeBytes = 64`, `MaxTextInputLen = 64 KiB`, `MaxPasteLen = 256 KiB`, `MaxScrollbackPageRows = 512`.
- **Interleaved reassembly**: `FragmentPayload` splits oversized payloads using 8-byte `FragmentHeader` prefixes (`stream_id`, `fragment_index`, `fragment_count`). `Reassembler.Push` passes unfragmented frames (`PONG`, `GRID_UPDATE`) through immediately while maintaining independent per-`stream_id` reassembly buffers with strict index monotonicity and matching `opcode`/`request_id`/`fragment_count` checks.

### Complete v1 Types, Grid Codec & Messages (`types.go`, `grid.go`, `messages.go`)

- **Closed-set enums**: Every wire enum is a named Go type with constants, `Decode*`, `String()`, and `Parse*` functions (`Opcode`, `ErrorCode`, `Priority`, `TerminalStateKind`, `ScreenBuffer`, `CursorShape`, `CellWidth`, `ColorKind`, `CellContentKind`, `SignalKind`, `WaitStatusKind`, `KeyCodeKind`, `KeyEventKind`, `ClipboardTarget`, `ProgressState`, `MouseTrackingMode`, `MouseEventKind`, `MouseButtonKind`, `ScrollbackAnchorKind`, `TerminalEventKind`, `LifecycleEventKind`), keeping all switches `exhaustive`-clean.
- **Capabilities (`Capabilities uint64`)**: Covers bits `1<<0` through `1<<14` (`CapFragmentation`, `CapScrollback`, `CapEventsMouse`, `CapEventsFocus`, `CapEventsHyperlinks`, `CapEventsClipboard`, `CapEventsBell`, `CapEventsProgress`, `CapKittyKeyboard`, `CapSynchronizedOutput`, `CapPriorityScheduling`, `CapRestorableState`, `CapTerminalMetadata`, `CapOwnershipTakeover`, `CapLifecycleEvents`), grouped as `CapV1Base` and `CapAllV1`.
- **GridRow RLE + style reuse (`grid.go`)**: Encodes and decodes `RowFlags`, RLE repeat counts (`1..=65535`), `reuse_prev_style` / `default_style` bits, `Color` (`Default`/`Indexed`/`RGB`), `CellAttrs` (`wire_attrs` with optional `underline_color` and `hyperlink_id`, rejecting reserved bit 15), `CellWidth` (`Normal`/`Wide`/`SpacerTail`/`SpacerHead`), and `CellContent` (`Empty`/`ASCII`/`Rune`/`Grapheme`), validating that decoded cell repeats sum strictly to `cols`.
- **Full v1 opcode coverage (`0x0001..=0x0803`)**: Session/control (`Hello`, `Welcome`, `Ping`, `Pong`, `Ok`, `Error`/`*WireError`), terminal lifecycle (`TerminalCreate`, `TerminalList`, `TerminalClose`, `TerminalRespawn`, `TerminalSignal`, `TerminalWait`, `TerminalStateChanged`), subscriptions (`Subscribe`, `Unsubscribe`, `Resync`, `SetPriority`), grid frames (`GridSnapshot`, `GridUpdate`), interactive inputs/resize (`InputText`, `InputKey`, `InputPaste`, `InputRaw`, `Resize`), scrollback (`ScrollbackGet`, `ScrollbackPage`), ordered terminal events & UI inputs (`TerminalEvent` all 7 variants, `InputMouse`, `InputFocus`), metadata (`TerminalDescribe`, `TerminalSetLabels`), and global lifecycle push (`SubscribeLifecycle`, `UnsubscribeLifecycle`, `LifecycleEvent` all 6 variants).

### Stateful Unix Socket Client & Host Socket Resolution (`client.go`, `resolver.go`)

- **Handshake & concurrency**: `Dial(ctx, socketPath, opts)` connects over `AF_UNIX`, executes an unfragmented `HELLO` → `WELCOME` exchange under `ctx`, records `NegotiatedCapabilities`, `MaxFramePayloadLen`, `MaxPasteLen`, and `ServerInstanceID`, and runs a background read loop. Concurrent RPCs correlate via monotonic non-zero `request_id` (`0` reserved for push frames) and automatically fragment outbound requests above `MaxFramePayloadLen` when `CapFragmentation` is negotiated.
- **Push dispatch**: `OnGridSnapshot` and `OnGridUpdate` deliver both the decoded Go struct and the raw reassembled HMXP v1 payload bytes so `/ws/grid/terminals` forwards binary grid frames (scrubbing the 16-byte `TerminalRef` header on outbound relay frames). `GetScrollback` similarly returns `(ScrollbackPageMsg, rawPayload, error)`. Server-initiated `PING` frames receive automatic `PONG` replies.
- **Single host socket resolution**: `SocketResolver.SocketPath() (string, error)` defaults to `HostSocketResolver` (`<apphome.StateDir()>/mux/gmux.sock`); `BaseDirSocketResolver` resolves `<BaseDir>/gmux.sock` for isolated tests (no `mux_id` path segments).

## Per-`wsClient` Host Socket Topology & Daemon Restart Survival

- Each `/ws/grid/terminals` WebSocket connection lazily opens at most one `gmux.Client` Unix socket to the single host `gmuxd` and closes it when its last subscription ends or the WebSocket disconnects.
- Because `gmuxd` enforces interactive ownership (`ReadOnly`, `TAKE_OWNERSHIP`, `OwnershipChanged`) and per-subscriber `SET_PRIORITY`/`max_fps` pacing per Unix socket connection, separate browser tabs hold separate `gmux.Client` sockets while multiplexing all subscribed streams on the host over one Unix socket per tab.
- **Daemon restart survival**: `(*Client).Close()` closes only the Go client's Unix domain socket and never issues `TERMINAL_CLOSE` or terminates `gmuxd`. A restarted Go daemon reconnects to the live host `gmuxd` socket, resolves public entity `target` IDs (`sfc_<ULID>`, `res_<ULID>`, `tab_<ULID>`) back to their private `(terminal_id, last_incarnation)` bindings in `state.db`, reattaches browser clients with fresh `GRID_SNAPSHOT`s, and rebuilds ephemeral viewer accounting in `GmuxViewerRegistry`.

## Pinned `shllai/gmux` (`gmux` / `gmuxd`) Test Infrastructure

- `configs/gmux/pinned-version.env` pins `GMUX_VERSION=0.1.4` with SHA256 digests for `darwin/linux` × `amd64/arm64`.
- `scripts/ensure-pinned-gmux.sh` mirrors `scripts/ensure-pinned-tmux.sh`: downloads, SHA256-verifies fail-closed, verifies both `gmux --version` and `gmuxd --version`, and caches binaries under `${XDG_CACHE_HOME:-$HOME/.cache}/grid/gmux/<ver>/bin`.
- `scripts/test-backend.sh`, `scripts/test-backend-race.sh`, `scripts/test-e2e.sh` (including `just demo`), and `just setup` prepend the cached bin dir to `PATH` (unless `GRID_TEST_STOCK_GMUX=1`), enabling hermetic real-`gmuxd` Go, Playwright E2E, and demo tests without Rust or Zig toolchains (261227-v7e7-hexomux-go-relay-hmxp, 261227-s3gt-grid-browser-terminal-renderer, SHL-139).
- Hermetic golden v1 binary fixtures (`app/backend/internal/gmux/testdata/*.hmx` and `manifest.txt`) pin wire compatibility across all screen modes, truecolor attributes, wide CJK, emoji graphemes, interleaved fragmentation, ownership, and lifecycle streams.

## Protocol checks

### HMXP v1 Framing, Bounds, and Reassembly
`internal/gmux` enforces all HMXP v1 framing headers, bounds, and interleaved fragmentation invariants, rejecting malformed packets fail-closed.

#### Scenario: Interleaved Fragmented Streams
- **GIVEN** an oversized logical payload fragmented into chunks exceeding `max_frame_payload_len` and a second stream or unfragmented `PONG` interleaved mid-stream
- **WHEN** `Reassembler.Push` processes the frames
- **THEN** unfragmented frames deliver immediately and the fragmented message reassembles byte-identically upon `FlagFragmentLast`.

### Host Socket Resolution & Daemon Restart Survival
`HostSocketResolver` and `BaseDirSocketResolver` resolve the single host `gmux.sock` path cleanly, and closing or restarting the Go server leaves host `gmuxd` terminals running.

#### Scenario: Go Server Restart
- **GIVEN** a running host `gmuxd` terminal attached through Go `api.Server` #1 via its public `sfc_<ULID>` target
- **WHEN** `Server` #1 shuts down and `Server` #2 starts against the same `state.db` and `SocketResolver`
- **THEN** the host `gmuxd` process keeps the same PID and child shell PID, and reconnecting clients re-subscribe by public `target`, receive a fresh `GRID_SNAPSHOT`, and resume input.

## Design Decisions

### One Lazy `gmux.Client` Unix Socket per WebSocket Connection
**Decision**: Open one lazy `gmux.Client` Unix socket per `/ws/grid/terminals` WebSocket connection to the single host `gmuxd` rather than sharing one Go-to-`gmuxd` socket across all browser tabs.
**Why**: `gmuxd` enforces interactive ownership (`ReadOnly`, `TAKE_OWNERSHIP`, `OwnershipChanged`) and per-subscriber `SET_PRIORITY`/`max_fps` pacing per Unix socket connection. One socket per WebSocket connection lets `gmuxd` remain the sole authority on ownership and pacing with zero viewer PTYs, zero duplicate ownership lock state in Go, and automatic ownership release on viewer disconnect, while a browser tab watching N terminals on the host still uses only 1 Unix socket.
**Rejected**: Multiplexing all browser tabs onto one shared `gmuxd` socket and reimplementing ownership arbitration in Go — that would duplicate protocol state, risk split-brain with CLI/external `gmux` clients, and defeat `gmuxd`'s per-connection pacing.
*Introduced by*: 261227-v7e7-hexomux-go-relay-hmxp (updated for single host `gmuxd` by 261231-7k8f-host-gmuxd-remove-detach-hide-ids)

### Dual JSON + Raw HMXP v1 Binary WebSocket Framing
**Decision**: Carry control operations, input commands, errors, state transitions, and ordered `TERMINAL_EVENT`s as JSON text frames while carrying `GRID_SNAPSHOT`, `GRID_UPDATE`, and `SCROLLBACK_PAGE` as binary frames (`[u32 BE streamId][u8 kind][...raw HMXP v1 payload]`).
**Why**: Mirrors `/ws/terminals`'s proven dual-frame design, avoids allocating and JSON-marshaling thousands of terminal cells per frame in Go, and lets GR1b's browser/TypeScript decoder consume the exact frozen HMXP v1 binary payload format directly.
**Rejected**: Re-encoding grid rows as JSON — high CPU/GC overhead in Go and bandwidth bloat on high-rate redraws.
*Introduced by*: 261227-v7e7-hexomux-go-relay-hmxp
