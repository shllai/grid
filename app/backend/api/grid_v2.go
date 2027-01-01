package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

const gridV2MaxBodyBytes = 1 << 20 // 1 MiB

// GridV2HandlerOptions configures an isolated Grid Pages API v2 HTTP handler.
type GridV2HandlerOptions struct {
	// APIToken optionally enforces Bearer token authentication on non-health /api/* routes.
	APIToken string
	// ServerMode advertises the server mode on GET /api/health (default "headless").
	ServerMode string
	// MountExtraRoutes optionally mounts additional API v2 routes (e.g., SHL-203
	// /api/grid/plan-bindings* wired by SHL-206 at cutover).
	MountExtraRoutes func(r chi.Router)
	// ServiceFn optionally resolves *gridpages.Service dynamically per request
	// (used by api.Server when SetGridService is called after router construction).
	ServiceFn func() *gridpages.Service
	// StatePathFn optionally resolves operator/state.yaml for handoff summary construction.
	StatePathFn func() string
	// OnWorkspaceChanged optionally notifies SSE/state listeners after a
	// non-replay Host Operator mutation commits.
	OnWorkspaceChanged func()
}

// GridV2Handler serves the Grid Pages API v2 layout, Workspace, Page,
// Tab, resolve, op-lookup, and terminal HTTP routes backed by *gridpages.Service.
type GridV2Handler struct {
	svc    *gridpages.Service
	opts   GridV2HandlerOptions
	router chi.Router
}

func (h *GridV2Handler) service() *gridpages.Service {
	if h.opts.ServiceFn != nil {
		if sv := h.opts.ServiceFn(); sv != nil {
			return sv
		}
	}
	return h.svc
}

// NewGridV2Handler constructs an isolated API v2 HTTP handler with version-2
// negotiation and optional token auth middleware.
func NewGridV2Handler(svc *gridpages.Service, opts GridV2HandlerOptions) *GridV2Handler {
	if opts.ServerMode == "" {
		opts.ServerMode = "headless"
	}
	h := &GridV2Handler{
		svc:  svc,
		opts: opts,
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	h.router = r
	return h
}

// ServeHTTP implements http.Handler.
func (h *GridV2Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.router.ServeHTTP(w, r)
}

// RegisterRoutes mounts the API v2 middleware, health, and all layout/Tab/terminal routes on r.
func (h *GridV2Handler) RegisterRoutes(r chi.Router) {
	r.Use(h.versionGuardMiddleware)
	r.Use(h.authMiddleware)

	r.Get(gridv2.PathHealth, h.handleHealth)
	h.RegisterDataRoutes(r)
}

// RegisterDataRoutes mounts the Grid Pages API v2 data routes (/api/grid/*)
// onto a router that already enforces auth and API v2 version negotiation.
func (h *GridV2Handler) RegisterDataRoutes(r chi.Router) {
	r.Get(gridv2.PathWorkspace, h.handleGetWorkspace)
	r.Post(gridv2.PathWorkspaceUpdate, h.handleUpdateWorkspace)
	r.Post(gridv2.PathWorkspaceSelect, h.handleSelect)
	r.Post(gridv2.PathWorkspaceOperator, h.handleSetHostOperator)
	r.Get(gridv2.PathResolve, h.handleResolve)
	r.Get(gridv2.PathOpLookup, h.handleLookupOp)

	r.Post(gridv2.PathPages, h.handleCreatePage)
	r.Post(gridv2.PathPagesOrder, h.handleReorderPages)
	r.Post(gridv2.PathPageUpdate, h.handleUpdatePage)
	r.Post(gridv2.PathPageLayoutWeights, h.handleSetSplitWeights)
	r.Post(gridv2.PathPageClose, h.handleClosePage)

	r.Post(gridv2.PathTabs, h.handleCreateTab)
	r.Post(gridv2.PathTabsRespawnBatch, h.handleRespawnTabsBatch)
	r.Get(gridv2.PathTabGet, h.handleGetTab)
	r.Post(gridv2.PathTabUpdate, h.handleUpdateTab)
	r.Post(gridv2.PathTabSplit, h.handleSplitTab)
	r.Post(gridv2.PathTabMove, h.handleMoveTab)
	r.Post(gridv2.PathTabClose, h.handleCloseTab)
	r.Post(gridv2.PathTabRespawn, h.handleRespawnTab)
	r.Post(gridv2.PathTabUpload, h.handleUploadTab)

	r.Get(gridv2.PathTerminals, h.handleListTerminals)
	r.Post(gridv2.PathTerminalsCapture, h.handleCaptureTerminal)
	r.Post(gridv2.PathTerminalsSend, h.handleSendTerminal)
	r.Post(gridv2.PathTerminalsAwait, h.handleAwaitTerminal)
	r.Post(gridv2.PathTerminalsKill, h.handleKillTerminal)

	if h.opts.MountExtraRoutes != nil {
		h.opts.MountExtraRoutes(r)
	}
}

func (h *GridV2Handler) versionGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, apiErr := gridv2.NegotiateAPIVersionRequest(r.Method, r.URL.Path, r.Header); apiErr != nil {
			writeGridV2JSON(w, status, apiErr)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *GridV2Handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.opts.APIToken == "" ||
			!strings.HasPrefix(r.URL.Path, "/api/") ||
			r.Method == http.MethodOptions ||
			(r.Method == http.MethodGet && r.URL.Path == gridv2.PathHealth) {
			next.ServeHTTP(w, r)
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		token, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(h.opts.APIToken)) != 1 {
			writeGridV2JSON(w, http.StatusUnauthorized, gridv2.APIError{
				Code:  gridv2.ErrCodeUnauthorized,
				Error: "missing or invalid API token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeGridV2JSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeGridV2Error(w http.ResponseWriter, err error) {
	status, apiErr := gridpages.ToAPIError(err)
	writeGridV2JSON(w, status, apiErr)
}

func decodeGridV2Body(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "request body is required",
		})
		return false
	}
	limited := io.LimitReader(r.Body, gridV2MaxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "failed to read request body",
		})
		return false
	}
	if len(raw) > gridV2MaxBodyBytes {
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "request body exceeds size limit",
		})
		return false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "invalid JSON body: " + err.Error(),
		})
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "unexpected trailing data in JSON body",
		})
		return false
	}
	return true
}

func (h *GridV2Handler) requireService(w http.ResponseWriter) (*gridpages.Service, bool) {
	sv := h.service()
	if sv == nil || sv.Store() == nil {
		writeGridV2JSON(w, http.StatusServiceUnavailable, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "grid v2 service is unavailable",
		})
		return nil, false
	}
	return sv, true
}

// GET /api/health
func (h *GridV2Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"status":         "ok",
		"server_mode":    h.opts.ServerMode,
		"api":            gridv2.CurrentAPIVersionInfo(),
		"schema_version": gridv2.SchemaVersionCurrent,
	}
	if sv := h.service(); sv != nil && sv.Store() != nil {
		if hostID, err := sv.HostID(r.Context()); err == nil {
			resp["host_id"] = hostID
		} else {
			var schemaErr *gridpages.IncompatibleSchemaError
			if errors.As(err, &schemaErr) {
				resp["status"] = "incompatible_schema"
				resp["stored_schema_version"] = schemaErr.StoredVersion
			}
		}
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// GET /api/grid/workspace
func (h *GridV2Handler) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	rec, err := sv.ReconcileWorkspace(r.Context())
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, rec)
}

// POST /api/grid/workspace/update
func (h *GridV2Handler) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.UpdateWorkspaceReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.UpdateWorkspace(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/workspace/select
func (h *GridV2Handler) handleSelect(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.SelectReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.Select(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/workspace/operator
func (h *GridV2Handler) handleSetHostOperator(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.SetHostOperatorReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.SetHostOperator(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	if !resp.IdempotentReplay {
		if req.OperatorTabID != "" {
			var statePath string
			if h.opts.StatePathFn != nil {
				statePath = h.opts.StatePathFn()
			}
			wsCopy := resp.Workspace
			resp.HandoffSummary = buildAndDeliverOperatorHandoff(r.Context(), sv, statePath, operatorHandoffOpts{
				Role:                  gridv2.OperatorRoleHost,
				PreviousOperatorTabID: resp.PreviousOperatorTabID,
				OperatorTabID:         req.OperatorTabID,
				Note:                  req.HandoffNote,
				Deliver:               req.DeliverHandoff,
				Workspace:             &wsCopy,
			})
		}
		if h.opts.OnWorkspaceChanged != nil {
			h.opts.OnWorkspaceChanged()
		}
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// GET /api/grid/resolve?target=...
func (h *GridV2Handler) handleResolve(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	resolved, err := sv.ResolveTarget(r.Context(), target)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resolved)
}

// GET /api/grid/ops/{opId}
func (h *GridV2Handler) handleLookupOp(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	opID := chi.URLParam(r, "opId")
	resp, err := sv.LookupOp(r.Context(), opID)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/pages
func (h *GridV2Handler) handleCreatePage(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.CreatePageReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.CreatePage(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/pages/order
func (h *GridV2Handler) handleReorderPages(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.ReorderPagesReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.ReorderPages(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/pages/{pageId}/update
func (h *GridV2Handler) handleUpdatePage(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	pageID := chi.URLParam(r, "pageId")
	var req gridv2.UpdatePageReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.UpdatePage(r.Context(), pageID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/pages/{pageId}/layout/weights
func (h *GridV2Handler) handleSetSplitWeights(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	pageID := chi.URLParam(r, "pageId")
	var req gridv2.SetSplitWeightsReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.SetSplitWeights(r.Context(), pageID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/pages/{pageId}/close
func (h *GridV2Handler) handleClosePage(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	pageID := chi.URLParam(r, "pageId")
	var req gridv2.ClosePageReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.ClosePage(r.Context(), pageID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/tabs
func (h *GridV2Handler) handleCreateTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.CreateTabReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.CreateTab(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// GET /api/grid/tabs/{tabId}
func (h *GridV2Handler) handleGetTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	tabID := chi.URLParam(r, "tabId")
	rt, err := sv.ReconcileTab(r.Context(), tabID)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, rt)
}

// POST /api/grid/tabs/{tabId}/update
func (h *GridV2Handler) handleUpdateTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	tabID := chi.URLParam(r, "tabId")
	var req gridv2.UpdateTabReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.UpdateTab(r.Context(), tabID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/tabs/{tabId}/split
func (h *GridV2Handler) handleSplitTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	tabID := chi.URLParam(r, "tabId")
	var req gridv2.SplitTabReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.SplitTab(r.Context(), tabID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/tabs/{tabId}/move
func (h *GridV2Handler) handleMoveTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	tabID := chi.URLParam(r, "tabId")
	var req gridv2.MoveTabReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.MoveTab(r.Context(), tabID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/tabs/{tabId}/close
func (h *GridV2Handler) handleCloseTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	tabID := chi.URLParam(r, "tabId")
	var req gridv2.CloseTabReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.CloseTab(r.Context(), tabID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/tabs/{tabId}/respawn
func (h *GridV2Handler) handleRespawnTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	tabID := chi.URLParam(r, "tabId")
	var req gridv2.RespawnTabReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.RespawnTab(r.Context(), tabID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	if !resp.IdempotentReplay && h.opts.OnWorkspaceChanged != nil {
		h.opts.OnWorkspaceChanged()
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/tabs/respawn-batch
func (h *GridV2Handler) handleRespawnTabsBatch(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridv2.RespawnTabsBatchReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.RespawnTabsBatch(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	if !resp.IdempotentReplay && h.opts.OnWorkspaceChanged != nil {
		h.opts.OnWorkspaceChanged()
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}
