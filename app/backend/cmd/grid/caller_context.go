package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/mcp"
)

// GridCallerContext holds the verified Grid Pages caller context (HostID,
// PageID, TabID) inferred from $GMUX_SOCKET and $GMUX_TERMINAL_ID for a
// resolved target host and reconciled Workspace.
type GridCallerContext struct {
	HostID string
	PageID string
	TabID  string
	Found  bool
}

// Package-level seams for testing caller context resolution without mutating
// global process state or requiring a live host daemon.
var (
	callerGmuxEnvFn = func() (termID, sock string) {
		return strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID")), strings.TrimSpace(os.Getenv("GMUX_SOCKET"))
	}
	callerGmuxSocketPathFn = func() (string, error) {
		return (gmux.HostSocketResolver{}).SocketPath()
	}
	callerGridStoreFn  = gridpages.OpenDefaultReadOnlyStore
	callerSocketDialFn = func(sockPath string) error {
		conn, err := net.DialTimeout("unix", sockPath, 150*time.Millisecond)
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}
)

func canonicalizeSocketPath(raw string) string {
	cleaned := filepath.Clean(strings.TrimSpace(raw))
	if cleaned == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	// Resolve symlinks on the parent directory if the leaf does not exist yet
	// (e.g. /var -> /private/var on macOS).
	dir, base := filepath.Split(cleaned)
	if dir != "" {
		if resolvedDir, err := filepath.EvalSymlinks(filepath.Clean(dir)); err == nil {
			return filepath.Join(resolvedDir, base)
		}
	}
	return cleaned
}

// isLocalHostTarget reports whether the resolved Grid host target can possibly
// refer to the invoking machine's local daemon. Remote default hosts and
// explicit remote --host targets always return false so local $GMUX_* state
// never leaks into remote commands.
func isLocalHostTarget(tgt gridclient.Target) bool {
	//exhaustive:enforce
	switch tgt.Source {
	case gridclient.TargetSourceLocal:
		return true
	case gridclient.TargetSourceFlag:
		return isLoopbackHTTPOrigin(tgt.Origin)
	case gridclient.TargetSourceDefault:
		return false
	}
	return false
}

// validateLocalGmuxSocket verifies that envSock exists on disk as a Unix
// socket and resolves to this host's expected gmuxd socket path. Stale
// (deleted or non-socket) and unrelated sockets are rejected.
func validateLocalGmuxSocket(envSock string) bool {
	trimmed := strings.TrimSpace(envSock)
	if trimmed == "" {
		return false
	}
	fi, err := os.Stat(trimmed)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return false
	}
	expectedSock, err := callerGmuxSocketPathFn()
	if err != nil || strings.TrimSpace(expectedSock) == "" {
		return false
	}
	return canonicalizeSocketPath(trimmed) == canonicalizeSocketPath(expectedSock)
}

func resolveLocalTerminalOwner(ctx context.Context) (gridv2.WorkspaceDoc, gridv2.Page, *gridv2.Tab, string, bool) {
	if startedAsMCPToolChild || mcp.IsToolChild(ctx) {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	termStr, envSock := callerGmuxEnvFn()
	if termStr == "" || envSock == "" {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	tid, err := strconv.ParseUint(termStr, 10, 64)
	if err != nil || tid == 0 {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	if !validateLocalGmuxSocket(envSock) {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	store, err := callerGridStoreFn()
	if err != nil {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	if store.IsReadOnly() {
		defer func() { _ = store.Close() }()
	}
	wsDoc, pg, tabPtr, found, err := store.ResolveTerminalOwner(ctx, tid)
	if err != nil || !found || tabPtr == nil || pg.ID == "" || wsDoc.HostID == "" {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	if tabPtr.Kind != gridv2.TabTerminal || tabPtr.PageID != pg.ID {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, "", false
	}
	return wsDoc, pg, tabPtr, envSock, true
}

// resolveGridCallerContext resolves and validates the caller's Grid Pages
// context against the already-resolved target host client and Workspace.
//
// Resolution fails closed (Found: false) whenever:
//   - running as an MCP tool child
//   - targeting a remote default_host or explicit remote --host
//   - $GMUX_SOCKET or $GMUX_TERMINAL_ID is absent or invalid
//   - $GMUX_SOCKET is missing, not a Unix socket, or does not match this host's gmux.sock
//   - the local read-only store has no terminal Tab bound to $GMUX_TERMINAL_ID
//   - the target host's Workspace host_id differs from the local store's host_id
//   - the target host's gmuxd engine is reported unreachable (stale socket)
//   - the Page or terminal Tab no longer exists in the target Workspace layout
//     or is no longer running
//
// If rec is non-nil it is reused; otherwise GetWorkspace is fetched from client.
func resolveGridCallerContext(ctx context.Context, client *gridclient.Client, rec *gridv2.ReconciledWorkspace) GridCallerContext {
	if client == nil || !isLocalHostTarget(client.Target()) {
		return GridCallerContext{}
	}
	wsDoc, pg, tabPtr, _, ok := resolveLocalTerminalOwner(ctx)
	if !ok {
		return GridCallerContext{}
	}
	if rec == nil {
		fetched, err := client.GetWorkspace(ctx)
		if err != nil {
			return GridCallerContext{}
		}
		rec = &fetched
	}
	if rec.Workspace == nil || rec.Workspace.HostID != wsDoc.HostID {
		return GridCallerContext{}
	}
	if rec.Engine != nil && !rec.Engine.Reachable {
		return GridCallerContext{}
	}
	livePage, hasPage := rec.Workspace.Pages[pg.ID]
	if !hasPage {
		return GridCallerContext{}
	}
	liveTab, hasTab := rec.Workspace.Tabs[tabPtr.ID]
	if !hasTab || liveTab.PageID != pg.ID || liveTab.Kind != gridv2.TabTerminal {
		return GridCallerContext{}
	}
	if !slices.Contains(gridv2.AllTabIDs(livePage.Layout), tabPtr.ID) {
		return GridCallerContext{}
	}
	if rt, ok := rec.Tabs[tabPtr.ID]; ok && rt.Terminal != nil {
		if rt.Terminal.State != "" && rt.Terminal.State != gridv2.TerminalLive {
			return GridCallerContext{}
		}
	}
	return GridCallerContext{
		HostID: wsDoc.HostID,
		PageID: pg.ID,
		TabID:  tabPtr.ID,
		Found:  true,
	}
}

// resolveImplicitGridPageID selects the target Page ID when no explicit
// --page / --solo / --anchor override was passed:
//  1. Verified caller Page (only if caller belongs to the resolved host & Workspace)
//  2. Target Workspace's SelectedPageID
//  3. First Page in Workspace.PageOrder
//  4. Empty string (empty Workspace — callers create a solo Page)
func resolveImplicitGridPageID(ctx context.Context, client *gridclient.Client, rec *gridv2.ReconciledWorkspace) string {
	if caller := resolveGridCallerContext(ctx, client, rec); caller.Found && caller.PageID != "" {
		return caller.PageID
	}
	if rec == nil {
		return ""
	}
	return pickDefaultPageID(rec.Workspace)
}

// resolveOfflineLocalCallerTab resolves the caller's own terminal Tab directly
// from the local read-only state.db ONLY when targeting the local daemon
// (Source == TargetSourceLocal) while gridd is offline and the local gmuxd
// socket is still live and listening.
func resolveOfflineLocalCallerTab(ctx context.Context, client *gridclient.Client) (gridv2.WorkspaceDoc, *gridv2.Tab, bool) {
	if client == nil || client.Target().Source != gridclient.TargetSourceLocal {
		return gridv2.WorkspaceDoc{}, nil, false
	}
	wsDoc, pg, tabPtr, envSock, ok := resolveLocalTerminalOwner(ctx)
	if !ok {
		return gridv2.WorkspaceDoc{}, nil, false
	}
	if err := callerSocketDialFn(envSock); err != nil {
		return gridv2.WorkspaceDoc{}, nil, false
	}
	if !slices.Contains(gridv2.AllTabIDs(pg.Layout), tabPtr.ID) {
		return gridv2.WorkspaceDoc{}, nil, false
	}
	return wsDoc, tabPtr, true
}
