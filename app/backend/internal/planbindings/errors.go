package planbindings

import (
	"errors"
	"fmt"
	"net/http"

	"grid/internal/gridv2"
)

var (
	// ErrValidation indicates an invalid plan_key, tab_id, host_id, op_id, or payload.
	ErrValidation = errors.New("planbindings: validation failed")
	// ErrNotFound indicates an unknown plan binding or unknown/retired Tab.
	ErrNotFound = errors.New("planbindings: not found")
	// ErrPlanAlreadyBound indicates plan_key is already bound on this host.
	ErrPlanAlreadyBound = errors.New("planbindings: plan already bound")
	// ErrForeignTab indicates a Tab belongs to another host or target_host_id mismatches this host.
	ErrForeignTab = errors.New("planbindings: foreign tab")
	// ErrRevConflict indicates a CAS expected_rev mismatch against the host Workspace rev.
	ErrRevConflict = errors.New("planbindings: rev conflict")
	// ErrIdempotencyConflict indicates an op_id was reused with a different request payload.
	ErrIdempotencyConflict = errors.New("planbindings: idempotency conflict")
	// ErrStoreCorrupt indicates corrupt durable store contents.
	ErrStoreCorrupt = errors.New("planbindings: store corrupt")
)

// PlanAlreadyBoundError reports a bind attempt for an already bound plan_key.
type PlanAlreadyBoundError struct {
	PlanKey string
}

func (e *PlanAlreadyBoundError) Error() string {
	return fmt.Sprintf("plan %s is already bound on this host", e.PlanKey)
}

func (e *PlanAlreadyBoundError) Unwrap() error { return ErrPlanAlreadyBound }

// PlanNotBoundError reports an operation targeting a plan_key that is not bound on this host.
type PlanNotBoundError struct {
	PlanKey string
}

func (e *PlanNotBoundError) Error() string {
	return fmt.Sprintf("plan %s is not bound on this host", e.PlanKey)
}

func (e *PlanNotBoundError) Unwrap() error { return ErrNotFound }

// TabNotFoundError reports an unknown or durably retired Tab ID on this host.
type TabNotFoundError struct {
	TabID   string
	Retired bool
}

func (e *TabNotFoundError) Error() string {
	if e.Retired {
		return fmt.Sprintf("tab %s not found (retired)", e.TabID)
	}
	return fmt.Sprintf("tab %s not found on this host", e.TabID)
}

func (e *TabNotFoundError) Unwrap() error { return ErrNotFound }

// ForeignTabError reports a Tab owned by a different host or a target_host_id mismatch.
type ForeignTabError struct {
	HostID       string
	TargetHostID string
	TabID        string
}

func (e *ForeignTabError) Error() string {
	if e.TabID != "" && e.TargetHostID != "" {
		return fmt.Sprintf("tab %s on target host %s does not belong to host %s", e.TabID, e.TargetHostID, e.HostID)
	}
	if e.TabID != "" {
		return fmt.Sprintf("tab %s does not belong to host %s", e.TabID, e.HostID)
	}
	return fmt.Sprintf("target host %s does not match host %s", e.TargetHostID, e.HostID)
}

func (e *ForeignTabError) Unwrap() error { return ErrForeignTab }

// RevConflictError reports a CAS expected_rev mismatch against the host Workspace.
type RevConflictError struct {
	ExpectedRev int64
	CurrentRev  int64
	Detail      string
}

func (e *RevConflictError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return fmt.Sprintf("workspace revision conflict: expected %d, current is %d", e.ExpectedRev, e.CurrentRev)
}

func (e *RevConflictError) Unwrap() error { return ErrRevConflict }

// IdempotencyConflictError reports reuse of an op_id with a different payload digest.
type IdempotencyConflictError struct {
	OpID string
}

func (e *IdempotencyConflictError) Error() string {
	return fmt.Sprintf("op_id %s was already used with a different payload", e.OpID)
}

func (e *IdempotencyConflictError) Unwrap() error { return ErrIdempotencyConflict }

// StoreCorruptError reports unreadable or invariant-violating durable rows.
type StoreCorruptError struct {
	Path string
	Err  error
}

func (e *StoreCorruptError) Error() string {
	if e.Path != "" {
		return fmt.Sprintf("corrupt store %s: %v", e.Path, e.Err)
	}
	return fmt.Sprintf("corrupt store state: %v", e.Err)
}

func (e *StoreCorruptError) Unwrap() error { return ErrStoreCorrupt }

// MapAPIError maps a planbindings error to its canonical API v2 HTTP status
// code and gridv2.APIError wire envelope.
func MapAPIError(err error) (int, gridv2.APIError) {
	if err == nil {
		return http.StatusOK, gridv2.APIError{}
	}

	var revErr *RevConflictError
	if errors.As(err, &revErr) {
		cur := revErr.CurrentRev
		return gridv2.ErrCodeRevConflict.HTTPStatus(), gridv2.APIError{
			Code:       gridv2.ErrCodeRevConflict,
			Error:      revErr.Error(),
			CurrentRev: &cur,
		}
	}

	var idemErr *IdempotencyConflictError
	if errors.As(err, &idemErr) {
		return gridv2.ErrCodeIdempotencyConflict.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeIdempotencyConflict,
			Error: idemErr.Error(),
			OpID:  idemErr.OpID,
		}
	}

	var alreadyErr *PlanAlreadyBoundError
	if errors.As(err, &alreadyErr) {
		return gridv2.ErrCodePlanAlreadyBound.HTTPStatus(), gridv2.APIError{
			Code:    gridv2.ErrCodePlanAlreadyBound,
			Error:   alreadyErr.Error(),
			PlanKey: alreadyErr.PlanKey,
		}
	}

	var foreignErr *ForeignTabError
	if errors.As(err, &foreignErr) {
		return gridv2.ErrCodeForeignTab.HTTPStatus(), gridv2.APIError{
			Code:         gridv2.ErrCodeForeignTab,
			Error:        foreignErr.Error(),
			HostID:       foreignErr.HostID,
			TargetHostID: foreignErr.TargetHostID,
			TabID:        foreignErr.TabID,
		}
	}

	var tabNotFound *TabNotFoundError
	if errors.As(err, &tabNotFound) {
		return gridv2.ErrCodeNotFound.HTTPStatus(), gridv2.APIError{
			Code:    gridv2.ErrCodeNotFound,
			Error:   tabNotFound.Error(),
			TabID:   tabNotFound.TabID,
			Retired: tabNotFound.Retired,
		}
	}

	var planNotBound *PlanNotBoundError
	if errors.As(err, &planNotBound) {
		return gridv2.ErrCodeNotFound.HTTPStatus(), gridv2.APIError{
			Code:    gridv2.ErrCodeNotFound,
			Error:   planNotBound.Error(),
			PlanKey: planNotBound.PlanKey,
		}
	}

	var corruptErr *StoreCorruptError
	if errors.As(err, &corruptErr) {
		return gridv2.ErrCodeStoreCorrupt.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeStoreCorrupt,
			Error: corruptErr.Error(),
			Path:  corruptErr.Path,
		}
	}

	switch {
	case errors.Is(err, ErrValidation), errors.Is(err, gridv2.ErrValidation), errors.Is(err, gridv2.ErrInvalidID), errors.Is(err, gridv2.ErrInvalidEnum):
		return gridv2.ErrCodeInvalidRequest.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: err.Error(),
		}
	case errors.Is(err, ErrNotFound):
		return gridv2.ErrCodeNotFound.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeNotFound,
			Error: err.Error(),
		}
	case errors.Is(err, ErrPlanAlreadyBound):
		return gridv2.ErrCodePlanAlreadyBound.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodePlanAlreadyBound,
			Error: err.Error(),
		}
	case errors.Is(err, ErrForeignTab):
		return gridv2.ErrCodeForeignTab.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeForeignTab,
			Error: err.Error(),
		}
	case errors.Is(err, ErrRevConflict):
		return gridv2.ErrCodeRevConflict.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeRevConflict,
			Error: err.Error(),
		}
	case errors.Is(err, ErrIdempotencyConflict):
		return gridv2.ErrCodeIdempotencyConflict.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeIdempotencyConflict,
			Error: err.Error(),
		}
	case errors.Is(err, ErrStoreCorrupt):
		return gridv2.ErrCodeStoreCorrupt.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeStoreCorrupt,
			Error: err.Error(),
		}
	default:
		return gridv2.ErrCodeEngineUnavailable.HTTPStatus(), gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: err.Error(),
		}
	}
}
