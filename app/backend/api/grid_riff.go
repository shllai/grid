package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"grid/internal/config"
	"grid/internal/gridstore"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/validate"
)

const gridRiffServerTimeout = 90 * time.Second

type gridRiffFlight struct {
	opID   string
	scope  string
	digest string
	done   chan struct{}
	resp   gridRiffResp
	err    error
}

type gridRiffReq struct {
	OpID               string          `json:"op_id,omitempty"`
	Workspace          string          `json:"workspace,omitempty"`
	Group              string          `json:"group,omitempty"`
	RepoRoot           string          `json:"repo_root,omitempty"`
	Where              string          `json:"where,omitempty"`
	ExistingWorktree   string          `json:"existing_worktree,omitempty"`
	WorktreeName       string          `json:"worktree_name,omitempty"`
	WorktreeBase       string          `json:"worktree_base,omitempty"`
	WorktreeBranch     string          `json:"worktree_branch,omitempty"`
	CheckoutBranch     string          `json:"checkout_branch,omitempty"`
	WorktreeFetch      bool            `json:"worktree_fetch,omitempty"`
	WorktreeNoUpstream bool            `json:"worktree_no_upstream,omitempty"`
	TabTitle           string          `json:"tab_title,omitempty"`
	Task               string          `json:"task,omitempty"`
	PlanIssue          string          `json:"plan_issue,omitempty"`
	Owner              string          `json:"owner,omitempty"`
	Marker             string          `json:"marker,omitempty"`
	Note               string          `json:"note,omitempty"`
	AgentPreset        string          `json:"agent_preset,omitempty"`
	Approval           string          `json:"approval,omitempty"`
	Layout             string          `json:"layout,omitempty"`
	LayoutExplicit     bool            `json:"layout_explicit,omitempty"`
	Count              int             `json:"count,omitempty"`
	RiffPreset         string          `json:"riff_preset,omitempty"`
	RemainingArgs      []string        `json:"remaining_args,omitempty"`
	Panes              []riff.PaneSpec `json:"panes,omitempty"`
	WtArgs             []string        `json:"wt_args,omitempty"`
}

type gridRiffResp struct {
	OpID             string            `json:"op_id,omitempty"`
	Results          []riff.GridResult `json:"results"`
	IdempotentReplay bool              `json:"idempotent_replay"`
}

// SetRiffGridSpawnFn overrides the internal riff.SpawnGrid hook for tests.
func (s *Server) SetRiffGridSpawnFn(fn func(context.Context, riff.GridOptions) (riff.GridResult, error)) {
	s.riffGridSpawnFn = fn
}

func (s *Server) getRiffGridSpawnFn() func(context.Context, riff.GridOptions) (riff.GridResult, error) {
	if s.riffGridSpawnFn != nil {
		return s.riffGridSpawnFn
	}
	return riff.SpawnGrid
}

func resolveGridWorkspaceDocForRiff(store *gridstore.Store, explicit string) (gridstore.WorkspaceDoc, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		wsID, err := store.ResolveWorkspaceID(trimmed)
		if err != nil {
			if errors.Is(err, gridstore.ErrNotFound) {
				return gridstore.WorkspaceDoc{}, &riff.ExitCodeError{
					Code: riff.ExitPrecondition,
					Msg:  fmt.Sprintf("xk riff: resolve Grid workspace %q: %v", trimmed, err),
				}
			}
			return gridstore.WorkspaceDoc{}, err
		}
		doc, err := store.ReadWorkspace(wsID)
		if err != nil {
			return gridstore.WorkspaceDoc{}, err
		}
		if doc.Protected {
			return gridstore.WorkspaceDoc{}, &riff.ExitCodeError{
				Code: riff.ExitPrecondition,
				Msg:  fmt.Sprintf("xk riff: %s is a protected system workspace — create or switch to a regular workspace", doc.Slug),
			}
		}
		return doc, nil
	}

	slugs, err := store.ListUserWorkspaceSlugs()
	if err != nil {
		return gridstore.WorkspaceDoc{}, err
	}
	if len(slugs) == 0 {
		return gridstore.WorkspaceDoc{}, &riff.ExitCodeError{
			Code: riff.ExitPrecondition,
			Msg:  "xk riff: no Grid workspace found (create one or pass --workspace)",
		}
	}
	wsID, err := store.ResolveWorkspaceID(slugs[0])
	if err != nil {
		return gridstore.WorkspaceDoc{}, err
	}
	return store.ReadWorkspace(wsID)
}

func (s *Server) writeRiffError(w http.ResponseWriter, err error) {
	var ece *riff.ExitCodeError
	if errors.As(err, &ece) {
		var status int
		var code string
		switch ece.Code {
		case riff.ExitValidation:
			status = http.StatusBadRequest
			code = "validation"
		case riff.ExitPrecondition:
			status = http.StatusPreconditionFailed
			code = "precondition"
		case riff.ExitSubprocess:
			status = http.StatusBadGateway
			code = "subprocess"
		default:
			status = http.StatusInternalServerError
			code = "operational"
		}
		writeJSON(w, status, map[string]any{
			"error":     ece.Msg,
			"code":      code,
			"exit_code": ece.Code,
		})
		return
	}
	s.writeGridError(w, err)
}

// POST /api/grid/riff
func (s *Server) handleGridRiff(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridRiffReq
	if !decodeGridBody(w, r, &req) {
		return
	}

	req.OpID = strings.TrimSpace(req.OpID)
	if req.OpID != "" {
		if err := gridstore.ValidateOpID(req.OpID); err != nil {
			s.writeGridError(w, err)
			return
		}
	}

	if req.Count == 0 {
		req.Count = 1
	}
	if req.Count < 1 {
		s.writeRiffError(w, &riff.ExitCodeError{
			Code: riff.ExitValidation,
			Msg:  fmt.Sprintf("xk riff: --count requires a positive integer (got %d)", req.Count),
		})
		return
	}

	layoutInput := strings.TrimSpace(req.Layout)
	if layoutInput == "" {
		layoutInput = "auto"
	}
	canonicalLayout, err := riff.ResolveLayout(layoutInput)
	if err != nil {
		s.writeRiffError(w, &riff.ExitCodeError{Code: riff.ExitValidation, Msg: err.Error()})
		return
	}

	if req.AgentPreset != "" {
		if msg := validate.ValidateAgentPresetName(req.AgentPreset); msg != "" {
			s.writeRiffError(w, &riff.ExitCodeError{
				Code: riff.ExitValidation,
				Msg:  fmt.Sprintf("--agent-preset: %s", msg),
			})
			return
		}
	}

	approval, err := riff.ParseApprovalMode(req.Approval)
	if err != nil {
		s.writeRiffError(w, &riff.ExitCodeError{
			Code: riff.ExitValidation,
			Msg:  fmt.Sprintf("--approval: %v", err),
		})
		return
	}

	wsDoc, err := resolveGridWorkspaceDocForRiff(sv.Store(), req.Workspace)
	if err != nil {
		s.writeRiffError(w, err)
		return
	}

	available := settings.RiffPresetMap(settings.LoadRiffPresets())
	positional := ""
	if len(req.RemainingArgs) > 0 {
		positional = req.RemainingArgs[0]
	}
	preset, remaining, err := riff.ResolveActiveRiffPreset(req.RemainingArgs, positional, req.RiffPreset, available)
	if err != nil {
		s.writeRiffError(w, &riff.ExitCodeError{Code: riff.ExitValidation, Msg: err.Error()})
		return
	}

	passthrough := append(append([]string(nil), remaining...), req.WtArgs...)
	spec, err := riff.ResolveEffectiveSpec(req.Panes, req.LayoutExplicit || strings.TrimSpace(req.Layout) != "", canonicalLayout, req.Count, preset, passthrough)
	if err != nil {
		s.writeRiffError(w, err)
		return
	}

	repoRoot := strings.TrimSpace(req.RepoRoot)
	if repoRoot == "" && strings.TrimSpace(req.ExistingWorktree) == "" {
		repoRoot = strings.TrimSpace(wsDoc.DefaultCwd)
	}
	if repoRoot == "" && strings.TrimSpace(req.ExistingWorktree) == "" {
		s.writeRiffError(w, &riff.ExitCodeError{
			Code: riff.ExitPrecondition,
			Msg:  "xk riff: not inside a git repository — pass --repo <path>",
		})
		return
	}
	if repoRoot != "" && req.Where != "checkout" && strings.TrimSpace(req.ExistingWorktree) == "" {
		abs, aerr := filepath.Abs(repoRoot)
		if aerr != nil {
			s.writeRiffError(w, &riff.ExitCodeError{
				Code: riff.ExitValidation,
				Msg:  fmt.Sprintf("invalid --repo value %q: %v", repoRoot, aerr),
			})
			return
		}
		if root := config.FindGitRoot(abs); root != abs {
			s.writeRiffError(w, &riff.ExitCodeError{
				Code: riff.ExitValidation,
				Msg:  fmt.Sprintf("--repo %q is not a git toplevel (resolved root: %q)", repoRoot, root),
			})
			return
		}
		repoRoot = abs
	}

	digest, err := gridstore.DigestPayload(req)
	if err != nil {
		s.writeGridError(w, err)
		return
	}

	var flight *gridRiffFlight
	flightKey := wsDoc.ID + "\x00" + req.OpID

	if req.OpID != "" {
		s.riffFlightsMu.Lock()
		if s.riffFlights == nil {
			s.riffFlights = make(map[string]*gridRiffFlight)
		}
		if existing, ok := s.riffFlights[flightKey]; ok {
			s.riffFlightsMu.Unlock()
			if existing.digest != digest {
				s.writeGridError(w, &gridstore.IdempotencyConflictError{OpID: req.OpID})
				return
			}
			select {
			case <-existing.done:
			case <-r.Context().Done():
				writeErrorCode(w, http.StatusRequestTimeout, "client_cancelled", "request cancelled while waiting for in-flight riff")
				return
			}
			if existing.err != nil {
				s.writeRiffError(w, existing.err)
				return
			}
			replay := existing.resp
			replay.IdempotentReplay = true
			writeJSON(w, http.StatusOK, replay)
			return
		}

		resBytes, found, rerr := sv.Store().CheckOpReplay(wsDoc.ID, gridstore.OpSpec{OpID: req.OpID, Digest: digest})
		if rerr != nil {
			s.riffFlightsMu.Unlock()
			s.writeGridError(w, rerr)
			return
		}
		if found {
			s.riffFlightsMu.Unlock()
			var replay gridRiffResp
			if uerr := json.Unmarshal(resBytes, &replay); uerr != nil {
				s.writeGridError(w, fmt.Errorf("decode stored idempotent riff receipt for %s: %w", req.OpID, uerr))
				return
			}
			replay.IdempotentReplay = true
			writeJSON(w, http.StatusOK, replay)
			return
		}

		flight = &gridRiffFlight{
			opID:   req.OpID,
			scope:  wsDoc.ID,
			digest: digest,
			done:   make(chan struct{}),
		}
		s.riffFlights[flightKey] = flight
		s.riffFlightsMu.Unlock()
	}

	flightFinished := false
	finishFlight := func(resp gridRiffResp, ferr error) {
		if flight == nil || flightFinished {
			return
		}
		flightFinished = true
		flight.resp = resp
		flight.err = ferr
		close(flight.done)
		s.riffFlightsMu.Lock()
		delete(s.riffFlights, flightKey)
		s.riffFlightsMu.Unlock()
	}
	defer func() {
		if flight != nil && !flightFinished {
			finishFlight(gridRiffResp{}, errors.New("riff aborted unexpectedly"))
		}
	}()

	spawnCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), gridRiffServerTimeout)
	defer cancel()

	if req.AgentPreset != "" {
		for _, p := range spec.Panes {
			if p.Kind == riff.PaneKindSkill {
				if perr := riff.CheckPickedPreset(spawnCtx, req.AgentPreset, repoRoot); perr != nil {
					e := &riff.ExitCodeError{Code: riff.ExitValidation, Msg: "xk riff: " + perr.Error()}
					finishFlight(gridRiffResp{}, e)
					s.writeRiffError(w, e)
					return
				}
				break
			}
		}
	}

	origin := s.CanonicalOrigin()
	if origin == "" {
		origin = requestOrigin(r)
	}

	spawnFn := s.getRiffGridSpawnFn()
	results := make([]riff.GridResult, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		res, serr := spawnFn(spawnCtx, riff.GridOptions{
			Store:              sv.Store(),
			Mux:                sv.Mux(),
			Workspace:          wsDoc.Slug,
			Group:              strings.TrimSpace(req.Group),
			RepoRoot:           repoRoot,
			Where:              req.Where,
			ExistingWorktree:   req.ExistingWorktree,
			WorktreeName:       req.WorktreeName,
			WorktreeBase:       req.WorktreeBase,
			WorktreeBranch:     req.WorktreeBranch,
			CheckoutBranch:     req.CheckoutBranch,
			WorktreeFetch:      req.WorktreeFetch,
			WorktreeNoUpstream: req.WorktreeNoUpstream,
			TabTitle:           req.TabTitle,
			Task:               req.Task,
			PlanIssue:          req.PlanIssue,
			Owner:              req.Owner,
			Marker:             req.Marker,
			Note:               req.Note,
			Origin:             origin,
			AgentPreset:        req.AgentPreset,
			Approval:           approval,
			EffectiveSpec:      spec,
		})
		if serr != nil {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), gridTerminalRPCTimeout)
			for _, prev := range results {
				if docNow, rerr := sv.Store().ReadWorkspace(prev.WorkspaceID); rerr == nil {
					_, _, _ = sv.CloseTab(rbCtx, prev.WorkspaceID, prev.TabID, gridstore.CloseReq{
						ExpectedRev: docNow.Rev,
						Mode:        string(gridstore.CloseTerminate),
					})
				}
			}
			rbCancel()
			finishFlight(gridRiffResp{}, serr)
			s.writeRiffError(w, serr)
			return
		}
		results = append(results, res)
	}

	resp := gridRiffResp{
		OpID:             req.OpID,
		Results:          results,
		IdempotentReplay: false,
	}

	if req.OpID != "" {
		rev := wsDoc.Rev
		if wsNow, rerr := sv.Store().ReadWorkspace(wsDoc.ID); rerr == nil {
			rev = wsNow.Rev
		}
		if rawResp, merr := json.Marshal(resp); merr == nil {
			if recErr := sv.Store().RecordOp(wsDoc.ID, gridstore.OpSpec{OpID: req.OpID, Digest: digest}, rev, rawResp); recErr != nil {
				finishFlight(gridRiffResp{}, recErr)
				s.writeGridError(w, recErr)
				return
			}
		}
	}

	finishFlight(resp, nil)
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/grid/ops/{opId}?scope=...
func (s *Server) handleGridOpLookup(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	opID := strings.TrimSpace(chi.URLParam(r, "opId"))
	if err := gridstore.ValidateOpID(opID); err != nil {
		s.writeGridError(w, err)
		return
	}

	rawScope := strings.TrimSpace(r.URL.Query().Get("scope"))
	resolvedScope := rawScope
	if resolvedScope != "" && resolvedScope != "host" {
		wsID, err := sv.Store().ResolveWorkspaceID(resolvedScope)
		if err != nil {
			s.writeGridError(w, err)
			return
		}
		resolvedScope = wsID
	}

	// Check in-flight singleflight map first.
	s.riffFlightsMu.Lock()
	var inFlightScope string
	foundInFlight := false
	for _, fl := range s.riffFlights {
		if fl.opID == opID && (resolvedScope == "" || fl.scope == resolvedScope) {
			foundInFlight = true
			inFlightScope = fl.scope
			break
		}
	}
	s.riffFlightsMu.Unlock()

	if foundInFlight {
		writeJSON(w, http.StatusOK, map[string]any{
			"op_id":  opID,
			"scope":  inFlightScope,
			"status": gridstore.OpStatusInFlight.String(),
		})
		return
	}

	entry, found, err := sv.Store().LookupOp(opID, resolvedScope)
	if err != nil {
		s.writeGridError(w, err)
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{
			"op_id":  opID,
			"status": gridstore.OpStatusUnknown.String(),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"op_id":             entry.OpID,
		"scope":             entry.Scope,
		"status":            gridstore.OpStatusCommitted.String(),
		"rev":               entry.Rev,
		"result":            entry.ResultJSON,
		"idempotent_replay": true,
	})
}
