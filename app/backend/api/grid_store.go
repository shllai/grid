package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"grid/internal/gridstore"
	"grid/internal/gmux"
	"grid/internal/tabaddr"
)

type viewerLookupAdapter struct {
	reg *GmuxViewerRegistry
}

func (a viewerLookupAdapter) ViewersFor(muxID string, terminalID uint64) []gridstore.ViewerSummary {
	if a.reg == nil {
		return nil
	}
	raw := a.reg.ViewersFor(muxID, terminalID)
	if len(raw) == 0 {
		return nil
	}
	out := make([]gridstore.ViewerSummary, 0, len(raw))
	for _, v := range raw {
		out = append(out, gridstore.ViewerSummary{
			ClientID:     v.ClientID,
			MuxID:        v.MuxID,
			TerminalID:   v.TerminalID,
			Incarnation:  v.Incarnation,
			IsOwner:      v.IsOwner,
			Priority:     v.Priority.String(),
			Device:       v.Device,
			Peer:         v.Peer,
			ConnectedAt:  v.ConnectedAt,
			LastActiveAt: v.LastActiveAt,
		})
	}
	return out
}

// SetGridService injects a custom gridstore.Service (used by tests and daemon startup).
func (s *Server) SetGridService(sv *gridstore.Service) {
	s.gridServiceMu.Lock()
	s.gridService = sv
	s.gridServiceMu.Unlock()
}

// GridService returns the currently bound singleton gridstore.Service, or nil.
func (s *Server) GridService() *gridstore.Service {
	s.gridServiceMu.Lock()
	sv := s.gridService
	s.gridServiceMu.Unlock()
	return sv
}

// InitGridService constructs and binds the server's singleton gridstore.Service
// wired with the server's viewer registry and surface probes.
func (s *Server) InitGridService(store *gridstore.Store, muxMgr *gridstore.MuxManager) *gridstore.Service {
	if muxMgr == nil {
		muxMgr = gridstore.NewDefaultMuxManager()
	}
	sv := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{
		Viewers: viewerLookupAdapter{reg: s.GmuxViewers()},
		Probes: gridstore.ServiceProbes{
			CodeServerAvailable: s.probeGridCodeServer,
			GUIAvailable:        s.probeGridGUI,
		},
	})
	s.SetGridService(sv)
	return sv
}

// CloseGridService checkpoints and closes the active gridstore.Service if initialized.
func (s *Server) CloseGridService() error {
	s.gridServiceMu.Lock()
	sv := s.gridService
	s.gridService = nil
	s.gridServiceMu.Unlock()
	if sv == nil {
		return nil
	}
	return sv.Close()
}

func (s *Server) healthGridService() *gridstore.Service {
	s.gridServiceMu.Lock()
	sv := s.gridService
	allowDefault := s.allowDefaultGridSvc
	s.gridServiceMu.Unlock()
	if sv != nil {
		return sv
	}
	if !allowDefault {
		return nil
	}
	return s.getGridService()
}

func (s *Server) getGridService() *gridstore.Service {
	s.gridServiceMu.Lock()
	defer s.gridServiceMu.Unlock()
	if s.gridService != nil {
		return s.gridService
	}
	store, err := gridstore.OpenDefaultStore()
	if err != nil {
		s.logger.Warn("gridstore default store unavailable", "error", err)
		return nil
	}
	muxMgr := gridstore.NewDefaultMuxManager()
	s.gridService = gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{
		Viewers: viewerLookupAdapter{reg: s.GmuxViewers()},
		Probes: gridstore.ServiceProbes{
			CodeServerAvailable: s.probeGridCodeServer,
			GUIAvailable:        s.probeGridGUI,
		},
	})
	return s.gridService
}

func (s *Server) probeGridCodeServer(ctx context.Context) bool {
	if s.codeServerPort <= 0 {
		return false
	}
	d := net.Dialer{Timeout: 200 * time.Millisecond}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.codeServerPort)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (s *Server) probeGridGUI(ctx context.Context) bool {
	if s.guiDaemonUpFn != nil {
		return s.guiDaemonUpFn()
	}
	if s.guiSessionExistsFn != nil {
		return s.guiSessionExistsFn(ctx)
	}
	return false
}

func decodeGridBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON body")
		return false
	}
	return true
}

func (s *Server) writeGridError(w http.ResponseWriter, err error) {
	var rc *gridstore.RevConflictError
	if errors.As(err, &rc) {
		body := map[string]any{
			"error":       rc.Error(),
			"code":        "rev_conflict",
			"current_rev": rc.CurrentRev,
		}
		if rc.CurrentWorkspace != nil {
			body["workspace"] = rc.CurrentWorkspace
		}
		if rc.CurrentHost != nil {
			body["host"] = rc.CurrentHost
		}
		writeJSON(w, http.StatusConflict, body)
		return
	}

	var ic *gridstore.IdempotencyConflictError
	if errors.As(err, &ic) {
		writeErrorCode(w, http.StatusConflict, "idempotency_conflict", ic.Error())
		return
	}

	var ise *gridstore.IncompatibleSchemaError
	if errors.As(err, &ise) {
		writeJSON(w, http.StatusUpgradeRequired, map[string]any{
			"error":                  ise.Error(),
			"code":                   "incompatible_schema_version",
			"storedSchemaVersion":    ise.Found,
			"supportedSchemaVersion": ise.Supported,
		})
		return
	}

	var ce *gridstore.CorruptError
	if errors.As(err, &ce) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": ce.Error(),
			"code":  "store_corrupt",
			"path":  ce.Path,
		})
		return
	}

	switch {
	case errors.Is(err, gridstore.ErrNotFound):
		writeErrorCode(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, gridstore.ErrProtected):
		writeErrorCode(w, http.StatusConflict, "protected", err.Error())
	case errors.Is(err, gridstore.ErrDuplicateSlug):
		writeErrorCode(w, http.StatusConflict, "duplicate_slug", err.Error())
	case errors.Is(err, gridstore.ErrInvalidID),
		errors.Is(err, gridstore.ErrInvalidSlug),
		errors.Is(err, gridstore.ErrInvalidTag),
		errors.Is(err, gridstore.ErrInvalidOpID),
		errors.Is(err, gridstore.ErrInvalidEnum),
		errors.Is(err, gridstore.ErrValidation),
		errors.Is(err, gridstore.ErrLayoutNotFound),
		errors.Is(err, gridstore.ErrLayoutInvalid),
		errors.Is(err, gmux.ErrInvalidMuxID):
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		s.logger.Error("grid store request failed", "error", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) requireGridService(w http.ResponseWriter) *gridstore.Service {
	sv := s.getGridService()
	if sv == nil {
		writeError(w, http.StatusServiceUnavailable, "grid store unavailable")
		return nil
	}
	return sv
}

// GET /api/grid/host
func (s *Server) handleGridHost(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	res, err := sv.ReconcileHost(r.Context())
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// POST /api/grid/workspaces
func (s *Server) handleGridWorkspaceCreate(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridstore.CreateWorkspaceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	host, ws, replay, err := sv.CreateWorkspace(r.Context(), req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host":              host,
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/order
func (s *Server) handleGridWorkspacesOrder(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridstore.ReorderWorkspacesReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	host, replay, err := sv.ReorderWorkspaces(r.Context(), req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host":              host,
		"idempotent_replay": replay,
	})
}

// GET /api/grid/workspaces/{wsId}
func (s *Server) handleGridWorkspaceGet(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	res, err := sv.ReconcileWorkspace(r.Context(), wsID)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// POST /api/grid/workspaces/{wsId}/update
func (s *Server) handleGridWorkspaceUpdate(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.UpdateWorkspaceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.UpdateWorkspace(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/delete
func (s *Server) handleGridWorkspaceDelete(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.DeleteWorkspaceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	host, replay, err := sv.DeleteWorkspace(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host":              host,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/tabs
func (s *Server) handleGridTabCreate(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.CreateTabReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, tab, replay, err := sv.CreateTab(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"tab":               tab,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/tabs/order
func (s *Server) handleGridTabsOrder(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.ReorderTabsReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.ReorderTabs(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/tabs/{tabId}/update
func (s *Server) handleGridTabUpdate(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	tabID := chi.URLParam(r, "tabId")
	var req gridstore.UpdateTabReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.UpdateTab(r.Context(), wsID, tabID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/tabs/{tabId}/close
func (s *Server) handleGridTabClose(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	tabID := chi.URLParam(r, "tabId")
	var req gridstore.CloseReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.CloseTab(r.Context(), wsID, tabID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/surfaces/add
func (s *Server) handleGridSurfaceAdd(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.AddSurfaceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, sfc, replay, err := sv.AddSurface(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"surface":           sfc,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/surfaces/move
func (s *Server) handleGridSurfaceMove(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.MoveSurfaceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.MoveSurface(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/surfaces/{surfaceId}/update
func (s *Server) handleGridSurfaceUpdate(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	sfcID := chi.URLParam(r, "surfaceId")
	var req gridstore.UpdateSurfaceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.UpdateSurface(r.Context(), wsID, sfcID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/surfaces/{surfaceId}/close
func (s *Server) handleGridSurfaceClose(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	sfcID := chi.URLParam(r, "surfaceId")
	var req gridstore.CloseReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.CloseSurface(r.Context(), wsID, sfcID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/layout
func (s *Server) handleGridLayout(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	var req gridstore.UpdateLayoutReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.UpdateLayout(r.Context(), wsID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/resources/{resId}/respawn
func (s *Server) handleGridResourceRespawn(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	resID := chi.URLParam(r, "resId")
	var req gridstore.RespawnResourceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, term, replay, err := sv.RespawnResource(r.Context(), wsID, resID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"terminal":          term,
		"idempotent_replay": replay,
	})
}

// POST /api/grid/workspaces/{wsId}/resources/{resId}/attach
func (s *Server) handleGridResourceAttach(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	resID := chi.URLParam(r, "resId")
	var req gridstore.AttachResourceReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, sfc, replay, err := sv.AttachResource(r.Context(), wsID, resID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"surface":           sfc,
		"idempotent_replay": replay,
	})
}

// GET /api/grid/workspaces/{wsId}/closed
func (s *Server) handleGridClosedList(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	entries, err := sv.ListClosed(r.Context(), wsID)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// POST /api/grid/workspaces/{wsId}/closed/{closedId}/reopen
func (s *Server) handleGridClosedReopen(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	wsID := chi.URLParam(r, "wsId")
	closedID := chi.URLParam(r, "closedId")
	var req gridstore.ReopenClosedReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	ws, replay, err := sv.ReopenClosed(r.Context(), wsID, closedID, req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":         ws,
		"idempotent_replay": replay,
	})
}

// GET /api/grid/resolve?ref=... | ?workspace=...&tab=...&fragment=...&expected_incarnation=...
func (s *Server) handleGridResolve(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	q := r.URL.Query()
	rawRef := strings.TrimSpace(q.Get("ref"))
	ws := strings.TrimSpace(q.Get("workspace"))
	tab := strings.TrimSpace(q.Get("tab"))
	frag := strings.TrimSpace(q.Get("fragment"))
	origin := ""

	var expectedIncarnation uint64
	if rawExp := strings.TrimSpace(q.Get("expected_incarnation")); rawExp != "" {
		parsed, err := strconv.ParseUint(rawExp, 10, 64)
		if err != nil || parsed == 0 {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", "expected_incarnation must be a positive integer")
			return
		}
		expectedIncarnation = parsed
	}

	if rawRef != "" {
		parsed, err := tabaddr.ParseRef(rawRef)
		if err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid ref: %v", err))
			return
		}
		origin = parsed.Origin
		ws = parsed.Server
		if parsed.TabID != "" {
			tab = parsed.TabID
		} else {
			tab = parsed.WindowID
		}
		switch {
		case parsed.SurfaceID != "":
			frag = parsed.SurfaceID
		case parsed.PaneID != "":
			frag = parsed.PaneID
		case parsed.Surface != "" && parsed.Index > 0:
			frag = fmt.Sprintf("%s/%d", parsed.Surface, parsed.Index)
		case parsed.Surface != "":
			frag = parsed.Surface
		}
	}

	resolved, err := sv.Store().ResolveTargetWithOrigin(origin, ws, tab, frag)
	if err != nil {
		s.writeGridError(w, err)
		return
	}

	type gridResolveResponse struct {
		gridstore.ResolvedTarget
		TerminalID     uint64                      `json:"terminal_id,omitempty"`
		Incarnation    uint64                      `json:"incarnation,omitempty"`
		TerminalState  gridstore.TerminalLiveState `json:"terminal_state,omitempty"`
		OwnerConnected bool                        `json:"owner_connected,omitempty"`
		OwnerClientID  string                      `json:"owner_client_id,omitempty"`
		ViewerCount    int                         `json:"viewer_count,omitempty"`
		Viewers        []gridstore.ViewerSummary   `json:"viewers,omitempty"`
	}

	resp := gridResolveResponse{ResolvedTarget: resolved}
	if resolved.ResourceID != "" {
		if doc, rerr := sv.Store().ReadWorkspace(resolved.WorkspaceID); rerr == nil {
			if res, ok := doc.Resources[resolved.ResourceID]; ok && res.Kind == gridstore.SurfaceTerminal && res.Terminal != nil {
				tr := res.Terminal
				resp.TerminalID = tr.TerminalID
				resp.Incarnation = tr.LastIncarnation
				resp.TerminalState = gridstore.TerminalDaemonUnavailable

				if sv.Mux() != nil && sv.Mux().IsSocketPresent(tr.MuxID) {
					ctx, cancel := context.WithTimeout(r.Context(), gridTerminalRPCTimeout)
					defer cancel()
					if client, derr := sv.Mux().DialExisting(ctx, tr.MuxID); derr == nil {
						defer client.Close()
						if terms, lerr := client.ListTerminals(ctx); lerr == nil {
							var found *gmux.TerminalInfo
							for i := range terms {
								if terms[i].Ref.TerminalID == tr.TerminalID {
									found = &terms[i]
									break
								}
							}
							if found == nil {
								writeErrorCode(w, http.StatusConflict, "stale_target", fmt.Sprintf("terminal %d not found in mux %s", tr.TerminalID, tr.MuxID))
								return
							}
							resp.Incarnation = found.Ref.Incarnation
							resp.TerminalState = mapGmuxState(found.State.Kind)
							if found.State.Kind != gmux.TerminalStateRunning {
								writeErrorCode(w, http.StatusConflict, "stale_target", fmt.Sprintf("terminal %d in mux %s is %s", tr.TerminalID, tr.MuxID, found.State.Kind))
								return
							}
							if tr.LastIncarnation > 0 && found.Ref.Incarnation != tr.LastIncarnation {
								writeErrorCode(w, http.StatusConflict, "stale_target", fmt.Sprintf("terminal %d incarnation %d does not match stored incarnation %d", tr.TerminalID, found.Ref.Incarnation, tr.LastIncarnation))
								return
							}
							if expectedIncarnation > 0 && found.Ref.Incarnation != expectedIncarnation {
								writeErrorCode(w, http.StatusConflict, "stale_target", fmt.Sprintf("terminal %d incarnation %d does not match expected_incarnation %d", tr.TerminalID, found.Ref.Incarnation, expectedIncarnation))
								return
							}
							var detPtr *gmux.TerminalDetails
							if client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata) {
								if det, detErr := client.DescribeTerminal(ctx, tr.TerminalID, nil); detErr == nil {
									detPtr = &det
								}
							}
							resp.OwnerConnected, resp.OwnerClientID, resp.ViewerCount, resp.Viewers = s.ownershipForTerminal(tr.MuxID, tr.TerminalID, detPtr)
						}
					}
				} else if expectedIncarnation > 0 && resp.Incarnation != expectedIncarnation {
					writeErrorCode(w, http.StatusConflict, "stale_target", fmt.Sprintf("terminal %d incarnation %d does not match expected_incarnation %d", tr.TerminalID, resp.Incarnation, expectedIncarnation))
					return
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}
