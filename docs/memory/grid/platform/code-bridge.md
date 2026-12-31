---
type: memory
description: "Code-server proxy and extension packaging, editor discovery, target resolution, Unix socket command protocol and its failure modes."
---
# VS Code and the command bridge

**Domain**: grid/platform

## Editor service and bridge assets

The `/code/*` reverse proxy belongs to the host API. The optional `grid-code-server` [sibling](/grid/platform/tmux-sessions.md) supplies the editor. `internal/codeserver` manages the installed server and extension. A reachable editor page only establishes that the HTTP path works. To execute commands an editor must also activate the bridge extension.

`internal/codebridge.Embedded` looks for `grid-code-bridge.vsix` and its `VERSION` sidecar in `<exe-dir>/code-bridge/` and `<exe-dir>/../share/grid/code-bridge/`, considering symlink resolution. It can fall back to the embedded build filesystem. The [archive layout](/grid/platform/build-and-release.md) therefore works independently of the process working directory.

## Resolving an editor

The extension writes per-host JSON records under the Grid state home's `cb/hosts/` directory. Here a host means a VS Code extension host. `grid code editors` lists the live set. A record on disk alone can outlive an editor. Discovery verifies liveness with a bounded `__ping` on the recorded Unix socket. Cleanup paths use strict reads to avoid treating unreadable state as an empty registry.

`internal/codebridge/resolve.go` selects a live editor by explicit editor ID, tab and server, or folder. A requested editor ID must match. Folder matching favors exact matches and then the longest path-component prefix. Multiple candidates can yield `ErrAmbiguous`. With no matching folder and only one live editor the resolver reports a fallback. Check the candidate list before acting in a different workspace.

## Command delivery

`grid code commands` asks the extension for `__commands`. `grid code exec` parses argument literals and sends a newline-delimited JSON request over the editor's socket. A single-key `{"$uri":"file:///…"}` object represents a VS Code URI. The extension defaults to a 30-second timeout when the request omits an override. Invoking editor commands can affect files and interactive terminals. Keep the socket and registry private to the user. The HTTP proxy and local command channel have separate failure paths.
