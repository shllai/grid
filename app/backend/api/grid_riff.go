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

	"grid/internal/config"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/validate"
)

const (
	gridRiffServerTimeout   = 90 * time.Second
	gridRiffRollbackTimeout = 10 * time.Second
)

type gridRiffFlight struct {
	opID   string
	digest string
	done   chan struct{}
	resp   gridRiffResp
	err    error
}

type gridRiffReq struct {
	OpID               string          `json:"op_id,omitempty"`
	PageID             string          `json:"page_id,omitempty"`
	Solo               bool            `json:"solo,omitempty"`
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
	PlanKey            string          `json:"plan_key,omitempty"`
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
	writeGridV2Error(w, err)
}

// POST /api/grid/riff
func (s *Server) handleGridRiff(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridRiffReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}

	req.OpID = strings.TrimSpace(req.OpID)
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			writeGridV2Error(w, err)
			return
		}
	}
	req.PageID = strings.TrimSpace(req.PageID)
	if req.PageID != "" {
		if err := gridv2.ValidatePageID(req.PageID); err != nil {
			writeGridV2Error(w, err)
			return
		}
	}

	if req.Count == 0 {
		req.Count = 1
	}
	if req.Count < 1 {
		s.writeRiffError(w, &riff.ExitCodeError{
			Code: riff.ExitValidation,
			Msg:  fmt.Sprintf("grid riff: --count requires a positive integer (got %d)", req.Count),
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

	wsDoc, err := sv.Store().ReadWorkspace(r.Context())
	if err != nil {
		writeGridV2Error(w, err)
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
			Msg:  "grid riff: not inside a git repository — pass --repo <path>",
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

	digest, err := gridpages.DigestOperation("riff", wsDoc.HostID, req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}

	var flight *gridRiffFlight
	flightKey := wsDoc.HostID + "\x00" + req.OpID

	if req.OpID != "" {
		s.riffFlightsMu.Lock()
		if s.riffFlights == nil {
			s.riffFlights = make(map[string]*gridRiffFlight)
		}
		if existing, ok := s.riffFlights[flightKey]; ok {
			s.riffFlightsMu.Unlock()
			if existing.digest != digest {
				writeGridV2Error(w, &gridpages.IdempotencyConflictError{OpID: req.OpID})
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

		resBytes, found, rerr := sv.Store().CheckOpReplay(r.Context(), gridpages.OpSpec{OpID: req.OpID, Digest: digest})
		if rerr != nil {
			s.riffFlightsMu.Unlock()
			writeGridV2Error(w, rerr)
			return
		}
		if found {
			s.riffFlightsMu.Unlock()
			var replay gridRiffResp
			if uerr := json.Unmarshal(resBytes, &replay); uerr != nil {
				writeGridV2Error(w, fmt.Errorf("decode stored idempotent riff receipt for %s: %w", req.OpID, uerr))
				return
			}
			replay.IdempotentReplay = true
			writeJSON(w, http.StatusOK, replay)
			return
		}

		flight = &gridRiffFlight{
			opID:   req.OpID,
			digest: digest,
			done:   make(chan struct{}),
		}
		s.riffFlights[flightKey] = flight
		s.riffFlightsMu.Unlock()
	}

	untrackInFlight := sv.TrackInFlightOp(req.OpID)
	flightFinished := false
	finishFlight := func(resp gridRiffResp, ferr error) {
		if flightFinished {
			return
		}
		flightFinished = true
		untrackInFlight()
		if flight != nil {
			flight.resp = resp
			flight.err = ferr
			close(flight.done)
			s.riffFlightsMu.Lock()
			delete(s.riffFlights, flightKey)
			s.riffFlightsMu.Unlock()
		}
	}
	defer func() {
		if !flightFinished {
			finishFlight(gridRiffResp{}, errors.New("riff aborted unexpectedly"))
		}
	}()

	spawnCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), gridRiffServerTimeout)
	defer cancel()

	if req.AgentPreset != "" {
		for _, p := range spec.Panes {
			if p.Kind == riff.PaneKindSkill {
				if perr := riff.CheckPickedPreset(spawnCtx, req.AgentPreset, repoRoot); perr != nil {
					e := &riff.ExitCodeError{Code: riff.ExitValidation, Msg: "grid riff: " + perr.Error()}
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
		origin = wsDoc.CanonicalOrigin
	}

	spawnFn := s.getRiffGridSpawnFn()
	results := make([]riff.GridResult, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		res, serr := spawnFn(spawnCtx, riff.GridOptions{
			Service:            sv,
			Store:              sv.Store(),
			Mux:                sv.Mux(),
			PageID:             req.PageID,
			Solo:               req.Solo,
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
			PlanKey:            req.PlanKey,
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
			rbCtx, rbCancel := context.WithTimeout(context.Background(), gridRiffRollbackTimeout)
			for _, prev := range results {
				for _, tid := range prev.TabIDs {
					if docNow, rerr := sv.Store().ReadWorkspace(rbCtx); rerr == nil {
						_, _ = sv.CloseTab(rbCtx, tid, gridv2.CloseTabReq{
							ExpectedRev:       docNow.Rev,
							ConfirmActiveWork: true,
						})
					}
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
		if rawResp, merr := json.Marshal(resp); merr == nil {
			if recErr := sv.Store().RecordExternalOp(spawnCtx, gridpages.OpSpec{OpID: req.OpID, Digest: digest}, rawResp); recErr != nil {
				finishFlight(gridRiffResp{}, recErr)
				writeGridV2Error(w, recErr)
				return
			}
		}
	}

	finishFlight(resp, nil)
	writeJSON(w, http.StatusOK, resp)
}
