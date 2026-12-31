---
type: memory
description: "GUI supervisor and OS backends, viewer WebSocket transport, macOS input filtering, Linux human activity guard and diagnostic close codes."
---
# Host graphical display

**Domain**: grid/platform

## Lifecycle

`internal/daemon/gui.go` owns `grid-gui` on the [sibling socket](/grid/platform/tmux-sessions.md). `internal/gui` provides platform resolution, display selection, geometry, status assembly, application discovery and RFB probing. It stays independent of the daemon package so startup can call into it without a dependency cycle.

- Linux selects `Xtigervnc` first and uses `Xvnc` as the fallback. An alternatives entry for Xvnc may resolve to a different implementation. The private desktop uses a Unix socket. The window manager can be absent.
- macOS uses Screen Sharing at `127.0.0.1:5900`. The supervisor probes the existing service. Grid displays this as a view-only mirror.
- The supervisor stamps `@rk_gui_display` and `@rk_gui_backend` once the backend is up. `@rk_gui_wm` is optional. `@rk_gui_lock` pins resolution. Check `grid gui status` when a session exists but has no usable display.

## Control and streaming

`GET /api/gui/{id}` returns status. The restart, launch, resize and ping actions use POST. The launch endpoint accepts only the terminal and browser roles. `internal/gui/launch.go` resolves the first installed entry in the role's ordered list, shared with the CLI and desktop menu.

`api/gui_ws.go` opens one `/ws/gui/{id}` WebSocket per viewer and forwards binary RFB data. Invalid IDs close with 4400, disabled GUI with 4403 and backend dial failures with 4404. After upgrade the relay owns its context. A read failure closes both sides, and the state hub tracks active viewers.

`api/gui_filter.go` parses client messages after the handshake. It drops pointer, key and extended key input on macOS. On Linux it observes input while forwarding the stream and updates the last-human-input timestamp used by agent safeguards. The hub can skip redundant probes while a viewer has a live connection.
