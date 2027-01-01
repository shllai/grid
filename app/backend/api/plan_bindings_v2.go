package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
	"grid/internal/planbindings"
)

const maxPlanBindingV2BodyBytes = 64 * 1024

// PlanBindingsHandlerOption configures a PlanBindingsHandler.
type PlanBindingsHandlerOption func(*PlanBindingsHandler)

// WithPlanBindingsChanged notifies listeners whenever a non-replay plan binding
// mutation commits (bind, unbind, or operator assignment).
func WithPlanBindingsChanged(fn func(planKey string)) PlanBindingsHandlerOption {
	return func(h *PlanBindingsHandler) {
		h.onChanged = fn
	}
}

// WithPlanBindingsWake wakes a plan's deterministic tick loop after a new bind
// or operator assignment commits.
func WithPlanBindingsWake(fn func(planKey operator.PlanKey, reason string)) PlanBindingsHandlerOption {
	return func(h *PlanBindingsHandler) {
		h.onWake = fn
	}
}

// WithPlanBindingsServiceFn resolves *planbindings.Service dynamically per
// request (used when mounting routes on api.Server before SetPlanBindings runs).
func WithPlanBindingsServiceFn(fn func() *planbindings.Service) PlanBindingsHandlerOption {
	return func(h *PlanBindingsHandler) {
		h.svcFn = fn
	}
}

// WithPlanBindingsHandoff builds and optionally delivers an OperatorHandoffSummary
// when an Operator Tab assignment or takeover commits.
func WithPlanBindingsHandoff(fn func(ctx context.Context, req gridv2.SetPlanOperatorReq, resp *gridv2.PlanBindingMutationResp)) PlanBindingsHandlerOption {
	return func(h *PlanBindingsHandler) {
		h.onHandoff = fn
	}
}

// WithPlanBindingsTakeoverReconcile reconciles active operator claims held by
// PreviousOperatorTabID when Plan Operator ownership changes or clears.
func WithPlanBindingsTakeoverReconcile(fn func(ctx context.Context, req gridv2.SetPlanOperatorReq, resp gridv2.PlanBindingMutationResp)) PlanBindingsHandlerOption {
	return func(h *PlanBindingsHandler) {
		h.onTakeoverReconcile = fn
	}
}

// PlanBindingsHandler serves the Grid Pages API v2 multi-plan binding routes:
//   - GET  /api/grid/plan-bindings
//   - POST /api/grid/plan-bindings/bind
//   - POST /api/grid/plan-bindings/unbind
//   - POST /api/grid/plan-bindings/operator
//
// It enforces X-Grid-Api-Version: 2 via gridv2.NegotiateAPIVersionRequest and
// returns canonical gridv2.APIError envelopes on all errors.
type PlanBindingsHandler struct {
	svc                 *planbindings.Service
	svcFn               func() *planbindings.Service
	onChanged           func(planKey string)
	onWake              func(planKey operator.PlanKey, reason string)
	onTakeoverReconcile func(ctx context.Context, req gridv2.SetPlanOperatorReq, resp gridv2.PlanBindingMutationResp)
	onHandoff           func(ctx context.Context, req gridv2.SetPlanOperatorReq, resp *gridv2.PlanBindingMutationResp)
	router              chi.Router
}

func (h *PlanBindingsHandler) service() *planbindings.Service {
	if h.svcFn != nil {
		if sv := h.svcFn(); sv != nil {
			return sv
		}
	}
	return h.svc
}

// NewPlanBindingsHandler constructs a standalone API v2 plan-bindings HTTP
// handler backed by svc.
func NewPlanBindingsHandler(svc *planbindings.Service, opts ...PlanBindingsHandlerOption) *PlanBindingsHandler {
	h := &PlanBindingsHandler{svc: svc}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	h.router = r
	return h
}

// ServeHTTP implements http.Handler.
func (h *PlanBindingsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.router.ServeHTTP(w, r)
}

// RegisterRoutes mounts the four API v2 plan-binding routes onto r with
// X-Grid-Api-Version: 2 negotiation middleware.
func (h *PlanBindingsHandler) RegisterRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(apiV2VersionGuardMiddleware)
		r.Get(gridv2.PathPlanBindings, h.handleList)
		r.Post(gridv2.PathPlanBindingsBind, h.handleBind)
		r.Post(gridv2.PathPlanBindingsUnbind, h.handleUnbind)
		r.Post(gridv2.PathPlanBindingsOperator, h.handleSetOperator)
	})
}

func apiV2VersionGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, apiErr := gridv2.NegotiateAPIVersionRequest(r.Method, r.URL.Path, r.Header); status != 0 {
			writeJSON(w, status, apiErr)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *PlanBindingsHandler) handleList(w http.ResponseWriter, r *http.Request) {
	sv := h.service()
	if sv == nil {
		writeJSON(w, gridv2.ErrCodeEngineUnavailable.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "plan bindings service unavailable",
		})
		return
	}
	resp, err := sv.List(r.Context())
	if err != nil {
		status, apiErr := planbindings.MapAPIError(err)
		writeJSON(w, status, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *PlanBindingsHandler) handleBind(w http.ResponseWriter, r *http.Request) {
	sv := h.service()
	if sv == nil {
		writeJSON(w, gridv2.ErrCodeEngineUnavailable.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "plan bindings service unavailable",
		})
		return
	}
	var req gridv2.BindPlanReq
	if !decodeStrictV2JSON(w, r, &req) {
		return
	}
	resp, err := sv.Bind(r.Context(), req)
	if err != nil {
		status, apiErr := planbindings.MapAPIError(err)
		writeJSON(w, status, apiErr)
		return
	}
	if !resp.IdempotentReplay {
		if h.onChanged != nil {
			h.onChanged(resp.Binding.PlanKey)
		}
		if h.onWake != nil {
			if pk, perr := planbindings.ParsePlanKey(resp.Binding.PlanKey); perr == nil {
				h.onWake(pk, planBindWakeReason)
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *PlanBindingsHandler) handleUnbind(w http.ResponseWriter, r *http.Request) {
	sv := h.service()
	if sv == nil {
		writeJSON(w, gridv2.ErrCodeEngineUnavailable.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "plan bindings service unavailable",
		})
		return
	}
	var req gridv2.UnbindPlanReq
	if !decodeStrictV2JSON(w, r, &req) {
		return
	}
	resp, err := sv.Unbind(r.Context(), req)
	if err != nil {
		status, apiErr := planbindings.MapAPIError(err)
		writeJSON(w, status, apiErr)
		return
	}
	if !resp.IdempotentReplay && h.onChanged != nil {
		h.onChanged(resp.UnboundPlanKey)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *PlanBindingsHandler) handleSetOperator(w http.ResponseWriter, r *http.Request) {
	sv := h.service()
	if sv == nil {
		writeJSON(w, gridv2.ErrCodeEngineUnavailable.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "plan bindings service unavailable",
		})
		return
	}
	var req gridv2.SetPlanOperatorReq
	if !decodeStrictV2JSON(w, r, &req) {
		return
	}
	resp, err := sv.SetOperator(r.Context(), req)
	if err != nil {
		status, apiErr := planbindings.MapAPIError(err)
		writeJSON(w, status, apiErr)
		return
	}
	if !resp.IdempotentReplay {
		if resp.PreviousOperatorTabID != "" && resp.PreviousOperatorTabID != req.OperatorTabID && h.onTakeoverReconcile != nil {
			h.onTakeoverReconcile(r.Context(), req, resp)
		}
		if req.OperatorTabID != "" {
			if h.onHandoff != nil {
				h.onHandoff(r.Context(), req, &resp)
			} else {
				resp.HandoffSummary = buildAndDeliverOperatorHandoff(r.Context(), nil, "", operatorHandoffOpts{
					Role:                  gridv2.OperatorRolePlan,
					PlanKey:               resp.Binding.PlanKey,
					PreviousOperatorTabID: resp.PreviousOperatorTabID,
					OperatorTabID:         req.OperatorTabID,
					Note:                  req.HandoffNote,
					Deliver:               req.DeliverHandoff,
				})
			}
		}
		if h.onChanged != nil {
			h.onChanged(resp.Binding.PlanKey)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func decodeStrictV2JSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeJSON(w, gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "request body is required",
		})
		return false
	}
	limited := io.LimitReader(r.Body, maxPlanBindingV2BodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		writeJSON(w, gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "read request body failed",
		})
		return false
	}
	if len(raw) == 0 {
		writeJSON(w, gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "request body is required",
		})
		return false
	}
	if len(raw) > maxPlanBindingV2BodyBytes {
		writeJSON(w, gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "request body too large",
		})
		return false
	}
	dec := json.NewDecoder(io.NopCloser(bytesReader(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeJSON(w, gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "invalid JSON body: " + err.Error(),
		})
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeJSON(w, gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "unexpected trailing data in JSON body",
		})
		return false
	}
	return true
}

func bytesReader(b []byte) io.Reader {
	return &sliceReader{b: b}
}

type sliceReader struct {
	b []byte
	i int
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

// SetPlanBindings wires the schema v3 multi-plan bindings service onto Server
// so plan enumeration and API v2 plan-binding routes use plan_bindings instead
// of the legacy singleton workspace plan reference.
func (s *Server) SetPlanBindings(svc *planbindings.Service) {
	s.plans.v2BindingsMu.Lock()
	s.plans.v2Bindings = svc
	s.plans.v2BindingsMu.Unlock()
}

// PlanBindingsService returns the Server's multi-plan bindings service, lazily
// constructing one over GridService().Store() when not explicitly injected.
func (s *Server) PlanBindingsService() *planbindings.Service {
	s.plans.v2BindingsMu.Lock()
	defer s.plans.v2BindingsMu.Unlock()
	if s.plans.v2Bindings != nil {
		return s.plans.v2Bindings
	}
	if sv := s.getGridService(); sv != nil && sv.Store() != nil {
		s.plans.v2Bindings = planbindings.NewService(gridpages.NewPlanBindingsCoordinator(sv.Store()))
	}
	return s.plans.v2Bindings
}

// PlanBindings implements serverruntime.ServerBridge.
func (s *Server) PlanBindings() *planbindings.Service {
	return s.PlanBindingsService()
}

// RegisterPlanBindingsV2Routes mounts the API v2 plan-binding endpoints onto r
// backed by s.PlanBindingsService() and wired to Server change/kick hooks.
func (s *Server) RegisterPlanBindingsV2Routes(r chi.Router) {
	h := NewPlanBindingsHandler(
		nil,
		WithPlanBindingsServiceFn(s.PlanBindingsService),
		WithPlanBindingsTakeoverReconcile(func(_ context.Context, req gridv2.SetPlanOperatorReq, resp gridv2.PlanBindingMutationResp) {
			statePath := s.operatorStatePathForHandoff()
			if statePath == "" {
				return
			}
			pk, err := planbindings.ParsePlanKey(resp.Binding.PlanKey)
			if err != nil {
				return
			}
			if _, rerr := operator.ReconcileOperatorTakeover(statePath, pk, resp.PreviousOperatorTabID, req.OperatorTabID, s.now); rerr != nil && s.logger != nil {
				s.logger.Warn("plan operator takeover claim reconciliation failed", "plan", pk.String(), "err", rerr)
			}
		}),
		WithPlanBindingsHandoff(func(ctx context.Context, req gridv2.SetPlanOperatorReq, resp *gridv2.PlanBindingMutationResp) {
			resp.HandoffSummary = buildAndDeliverOperatorHandoff(ctx, s.getGridService(), s.operatorStatePathForHandoff(), operatorHandoffOpts{
				Role:                  gridv2.OperatorRolePlan,
				PlanKey:               resp.Binding.PlanKey,
				PreviousOperatorTabID: resp.PreviousOperatorTabID,
				OperatorTabID:         req.OperatorTabID,
				Note:                  req.HandoffNote,
				Deliver:               req.DeliverHandoff,
			})
		}),
		WithPlanBindingsChanged(func(planKey string) {
			s.PlanChanged(planKey)
		}),
		WithPlanBindingsWake(func(planKey operator.PlanKey, _ string) {
			hostID := ""
			if pb := s.PlanBindingsService(); pb != nil {
				if id, err := pb.HostID(context.Background()); err == nil {
					hostID = id
				}
			}
			s.kickPlanTick(hostID, planKey, false)
		}),
	)
	h.RegisterRoutes(r)
}

// planBindingsByRef returns plan_ref -> []host_or_workspace for all bound plans.
// When SetPlanBindings has been configured (schema v3 / Grid Pages), all
// independent host plan_bindings are returned directly; otherwise it falls back
// to legacy workspace-level enumeration.
func (s *Server) planBindingsByRef(ctx context.Context) (byRef map[string][]string, failed []string, err error) {
	if s.plans.listServers == nil && s.plans.boundProject == nil {
		if pb := s.PlanBindingsService(); pb != nil {
			resp, lerr := pb.List(ctx)
			if lerr != nil {
				return nil, nil, lerr
			}
			byRef = make(map[string][]string, len(resp.Bindings))
			for _, b := range resp.Bindings {
				ref := cmp.Or(normalizeStoredPlanBinding(b.PlanKey), b.PlanKey)
				if ref == "" {
					continue
				}
				if !slices.Contains(byRef[ref], resp.HostID) {
					byRef[ref] = append(byRef[ref], resp.HostID)
				}
			}
			return byRef, nil, nil
		}
	}
	bindings, failed, err := s.planBindings(ctx)
	if err != nil {
		return nil, nil, err
	}
	byRef = make(map[string][]string, len(bindings))
	for server, refs := range bindings {
		for _, ref := range refs {
			if !slices.Contains(byRef[ref], server) {
				byRef[ref] = append(byRef[ref], server)
			}
		}
	}
	return byRef, failed, nil
}
