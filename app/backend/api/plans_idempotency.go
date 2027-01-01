package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/planmachine"
)

type planStructuredError struct {
	status  int
	payload map[string]any
	err     error
}

func (e *planStructuredError) Error() string { return e.err.Error() }
func (e *planStructuredError) Unwrap() error { return e.err }

type planOpFlight struct {
	opID   string
	digest string
	done   chan struct{}
	status int
	raw    []byte
	err    error
}

type planOpExecution struct {
	opID          string
	flightKey     string
	digest        string
	flight        *planOpFlight
	untrackFlight func()
	sv            *gridpages.Service
	s             *Server
	finished      bool
}

// beginPlanOp enforces op_id validation, singleflight in-flight deduplication,
// and durable state.db idempotency replay checks for mutating /api/plans/*
// routes that accept an optional op_id. When opID == "", it returns (nil, false).
// When replayHandled is true, a replay or error response has already been
// written to w and the caller must return immediately.
func (s *Server) beginPlanOp(
	w http.ResponseWriter,
	r *http.Request,
	opName string,
	scopeKey string,
	opID string,
	payload any,
) (exec *planOpExecution, handled bool) {
	if opID == "" {
		return nil, false
	}
	if err := gridv2.ValidateOpID(opID); err != nil {
		writeGridV2Error(w, err)
		return nil, true
	}

	sv := s.getGridService()
	digestScope := scopeKey
	if sv != nil && sv.Store() != nil {
		if hostID, err := sv.HostID(r.Context()); err == nil && hostID != "" {
			digestScope = hostID + "\x00" + scopeKey
		}
	}
	digest, err := gridpages.DigestOperation(opName, digestScope, payload)
	if err != nil {
		writeGridV2Error(w, err)
		return nil, true
	}

	flightKey := opID
	s.plans.opFlightsMu.Lock()
	if s.plans.opFlights == nil {
		s.plans.opFlights = make(map[string]*planOpFlight)
	}
	if existing, ok := s.plans.opFlights[flightKey]; ok {
		s.plans.opFlightsMu.Unlock()
		if existing.digest != digest {
			writeGridV2Error(w, &gridpages.IdempotencyConflictError{OpID: opID})
			return nil, true
		}
		select {
		case <-existing.done:
		case <-r.Context().Done():
			writeErrorCode(w, http.StatusRequestTimeout, "client_cancelled", "request cancelled while waiting for in-flight operation")
			return nil, true
		}
		if existing.err != nil {
			var structured *planStructuredError
			if errors.As(existing.err, &structured) {
				writeJSON(w, structured.status, structured.payload)
				return nil, true
			}
			var protErr *planmachine.WorktreeProtectedError
			if errors.As(existing.err, &protErr) {
				writeJSON(w, http.StatusConflict, map[string]any{
					"code":     "worktree_protected",
					"error":    protErr.Error(),
					"worktree": protErr.Worktree,
				})
				return nil, true
			}
			var repoErr *planmachine.RepoResolutionError
			if errors.As(existing.err, &repoErr) {
				writeStructuredRepoError(w, http.StatusUnprocessableEntity, repoErr)
				return nil, true
			}
			s.writePlanError(w, existing.err)
			return nil, true
		}
		writeJSONRawReplay(w, existing.status, existing.raw)
		return nil, true
	}

	if sv != nil && sv.Store() != nil {
		resBytes, found, rerr := sv.Store().CheckOpReplay(r.Context(), gridpages.OpSpec{OpID: opID, Digest: digest})
		if rerr != nil {
			s.plans.opFlightsMu.Unlock()
			writeGridV2Error(w, rerr)
			return nil, true
		}
		if found {
			s.plans.opFlightsMu.Unlock()
			writeJSONRawReplay(w, http.StatusOK, resBytes)
			return nil, true
		}
	}

	flight := &planOpFlight{
		opID:   opID,
		digest: digest,
		done:   make(chan struct{}),
	}
	s.plans.opFlights[flightKey] = flight
	s.plans.opFlightsMu.Unlock()

	untrack := func() {}
	if sv != nil {
		untrack = sv.TrackInFlightOp(opID)
	}
	return &planOpExecution{
		opID:          opID,
		flightKey:     flightKey,
		digest:        digest,
		flight:        flight,
		untrackFlight: untrack,
		sv:            sv,
		s:             s,
	}, false
}

func (e *planOpExecution) abort(err error) {
	if e == nil || e.finished {
		return
	}
	e.finished = true
	e.untrackFlight()
	if e.flight != nil {
		e.flight.err = err
		close(e.flight.done)
		e.s.plans.opFlightsMu.Lock()
		delete(e.s.plans.opFlights, e.flightKey)
		e.s.plans.opFlightsMu.Unlock()
	}
}

func (e *planOpExecution) commit(ctx context.Context, resp any) ([]byte, error) {
	raw, err := json.Marshal(resp)
	if err != nil {
		e.abort(err)
		return nil, err
	}
	if e != nil && e.sv != nil && e.sv.Store() != nil && e.opID != "" {
		if recErr := e.sv.Store().RecordExternalOp(ctx, gridpages.OpSpec{OpID: e.opID, Digest: e.digest}, raw); recErr != nil {
			e.abort(recErr)
			return nil, recErr
		}
	}
	if e != nil && !e.finished {
		e.finished = true
		e.untrackFlight()
		if e.flight != nil {
			e.flight.status = http.StatusOK
			e.flight.raw = raw
			close(e.flight.done)
			e.s.plans.opFlightsMu.Lock()
			delete(e.s.plans.opFlights, e.flightKey)
			e.s.plans.opFlightsMu.Unlock()
		}
	}
	return raw, nil
}

func (e *planOpExecution) cleanupOnPanic() {
	if e != nil && !e.finished {
		e.abort(errors.New("operation aborted unexpectedly"))
	}
}

func writeJSONRawReplay(w http.ResponseWriter, status int, raw []byte) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err == nil && payload != nil {
		payload["idempotent_replay"] = true
		writeJSON(w, status, payload)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
