package gridpages

import (
	"errors"
	"fmt"
	"net/http"

	"grid/internal/gridv2"
)

var (
	// ErrNotFound indicates a requested Page, Tab, or target does not exist.
	ErrNotFound = errors.New("gridpages: not found")
	// ErrRevConflict indicates a CAS expected_rev mismatch against WorkspaceDoc.Rev.
	ErrRevConflict = errors.New("gridpages: revision conflict")
	// ErrIdempotencyConflict indicates an op_id was reused with a different request payload.
	ErrIdempotencyConflict = errors.New("gridpages: idempotency conflict")
	// ErrActiveWorkConfirmationRequired indicates an explicit close of an active terminal
	// requires confirm_active_work=true.
	ErrActiveWorkConfirmationRequired = errors.New("gridpages: active work confirmation required")
	// ErrCrossHostMoveForbidden indicates a Tab move targeted a different host_id.
	ErrCrossHostMoveForbidden = errors.New("gridpages: cross-host move forbidden")
	// ErrForeignTab indicates a Tab or target_host_id belongs to another host.
	ErrForeignTab = errors.New("gridpages: foreign tab")
	// ErrStaleTarget indicates a terminal's live incarnation no longer matches durable state.
	ErrStaleTarget = errors.New("gridpages: stale terminal target")
	// ErrIncompatibleSchema indicates state.db has a schema_version != 3.
	ErrIncompatibleSchema = errors.New("gridpages: incompatible schema version")
	// ErrCorrupt indicates state.db or a persisted document is corrupt.
	ErrCorrupt = errors.New("gridpages: corrupt store")
	// ErrEngineUnavailable indicates the host gmuxd engine is unavailable.
	ErrEngineUnavailable = errors.New("gridpages: engine unavailable")
	// ErrReadOnly indicates a write was attempted on a read-only Store.
	ErrReadOnly = errors.New("gridpages: store is read-only")
	// ErrValidation indicates an invalid request payload or layout operation.
	ErrValidation = errors.New("gridpages: validation failed")
)

// NotFoundError carries structured context for missing or durably retired entities.
type NotFoundError struct {
	Kind    gridv2.PublicIDKind
	ID      string
	Retired bool
	Detail  string
}

func (e *NotFoundError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	if e.Retired {
		return fmt.Sprintf("%s %s not found (retired)", e.Kind, e.ID)
	}
	if e.ID != "" {
		return fmt.Sprintf("%s %s not found", e.Kind, e.ID)
	}
	return "resource not found"
}

func (e *NotFoundError) Unwrap() error { return ErrNotFound }

// RevConflictError reports a CAS expected_rev mismatch with the current revision.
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

// IdempotencyConflictError reports reuse of an op_id with a mismatched request digest.
type IdempotencyConflictError struct {
	OpID string
}

func (e *IdempotencyConflictError) Error() string {
	return fmt.Sprintf("op_id %s was already used with a different payload", e.OpID)
}

func (e *IdempotencyConflictError) Unwrap() error { return ErrIdempotencyConflict }

// ActiveWorkConfirmationError reports that closing a terminal Tab with active work
// requires confirm_active_work=true.
type ActiveWorkConfirmationError struct {
	TabID string
}

func (e *ActiveWorkConfirmationError) Error() string {
	return fmt.Sprintf("tab %s has active work; pass confirm_active_work=true to terminate", e.TabID)
}

func (e *ActiveWorkConfirmationError) Unwrap() error { return ErrActiveWorkConfirmationRequired }

// CrossHostMoveError reports a rejected cross-host Tab move attempt.
type CrossHostMoveError struct {
	HostID       string
	TargetHostID string
	TabID        string
}

func (e *CrossHostMoveError) Error() string {
	return fmt.Sprintf("cannot move tab %s from %s to %s", e.TabID, e.HostID, e.TargetHostID)
}

func (e *CrossHostMoveError) Unwrap() error { return ErrCrossHostMoveForbidden }

// ForeignTabError reports a Tab or target_host_id owned by a different host.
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

// StaleTargetError reports a terminal whose live state or incarnation drifted.
type StaleTargetError struct {
	TabID  string
	Reason string
}

func (e *StaleTargetError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return fmt.Sprintf("terminal target %s incarnation changed", e.TabID)
}

func (e *StaleTargetError) Unwrap() error { return ErrStaleTarget }

// IncompatibleSchemaError reports an existing state.db whose schema_version != 3.
type IncompatibleSchemaError struct {
	Path             string
	StoredVersion    int
	SupportedVersion int
}

func (e *IncompatibleSchemaError) Error() string {
	return fmt.Sprintf("store schema version %d is incompatible with supported version %d", e.StoredVersion, e.SupportedVersion)
}

func (e *IncompatibleSchemaError) Unwrap() error { return ErrIncompatibleSchema }

// CorruptError reports an unreadable or invariant-violating durable store without modifying it.
type CorruptError struct {
	Path string
	Err  error
}

func (e *CorruptError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("corrupt store state: %v", e.Err)
	}
	return "corrupt store state"
}

func (e *CorruptError) Unwrap() error { return ErrCorrupt }

// EngineUnavailableError reports an unavailable host gmuxd engine.
type EngineUnavailableError struct {
	Err error
}

func (e *EngineUnavailableError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("host gmuxd engine is unavailable: %v", e.Err)
	}
	return "host gmuxd engine is unavailable"
}

func (e *EngineUnavailableError) Unwrap() error { return ErrEngineUnavailable }

// ToAPIError maps any gridpages or gridv2 error to its canonical HTTP status
// code and closed gridv2.APIError wire envelope.
func ToAPIError(err error) (int, gridv2.APIError) {
	if err == nil {
		return http.StatusOK, gridv2.APIError{}
	}

	var notFound *NotFoundError
	if errors.As(err, &notFound) {
		ae := gridv2.APIError{
			Code:    gridv2.ErrCodeNotFound,
			Error:   notFound.Error(),
			Retired: notFound.Retired,
		}
		if notFound.Kind == gridv2.PublicIDTab {
			ae.TabID = notFound.ID
		}
		return ae.Code.HTTPStatus(), ae
	}

	var revErr *RevConflictError
	if errors.As(err, &revErr) {
		cur := revErr.CurrentRev
		ae := gridv2.APIError{
			Code:       gridv2.ErrCodeRevConflict,
			Error:      revErr.Error(),
			CurrentRev: &cur,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var idemErr *IdempotencyConflictError
	if errors.As(err, &idemErr) {
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeIdempotencyConflict,
			Error: idemErr.Error(),
			OpID:  idemErr.OpID,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var activeErr *ActiveWorkConfirmationError
	if errors.As(err, &activeErr) {
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeActiveWorkConfirmationRequired,
			Error: activeErr.Error(),
			TabID: activeErr.TabID,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var crossErr *CrossHostMoveError
	if errors.As(err, &crossErr) {
		ae := gridv2.APIError{
			Code:         gridv2.ErrCodeCrossHostMoveForbidden,
			Error:        crossErr.Error(),
			HostID:       crossErr.HostID,
			TargetHostID: crossErr.TargetHostID,
			TabID:        crossErr.TabID,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var foreignErr *ForeignTabError
	if errors.As(err, &foreignErr) {
		ae := gridv2.APIError{
			Code:         gridv2.ErrCodeForeignTab,
			Error:        foreignErr.Error(),
			HostID:       foreignErr.HostID,
			TargetHostID: foreignErr.TargetHostID,
			TabID:        foreignErr.TabID,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var staleErr *StaleTargetError
	if errors.As(err, &staleErr) {
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeStaleTarget,
			Error: staleErr.Error(),
			TabID: staleErr.TabID,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var schemaErr *IncompatibleSchemaError
	if errors.As(err, &schemaErr) {
		stored := schemaErr.StoredVersion
		supported := schemaErr.SupportedVersion
		ae := gridv2.APIError{
			Code:                   gridv2.ErrCodeIncompatibleSchemaVersion,
			Error:                  schemaErr.Error(),
			StoredSchemaVersion:    &stored,
			SupportedSchemaVersion: &supported,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var corruptErr *CorruptError
	if errors.As(err, &corruptErr) {
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeStoreCorrupt,
			Error: corruptErr.Error(),
			Path:  corruptErr.Path,
		}
		return ae.Code.HTTPStatus(), ae
	}

	var engErr *EngineUnavailableError
	if errors.As(err, &engErr) {
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: engErr.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	}

	switch {
	case errors.Is(err, gridv2.ErrIDReservationExhausted):
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeIDReservationExhausted,
			Error: err.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	case errors.Is(err, ErrNotFound):
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeNotFound,
			Error: err.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	case errors.Is(err, ErrValidation),
		errors.Is(err, gridv2.ErrValidation),
		errors.Is(err, gridv2.ErrLayoutInvalid),
		errors.Is(err, gridv2.ErrInvalidID),
		errors.Is(err, gridv2.ErrInvalidOpID),
		errors.Is(err, gridv2.ErrInvalidTag),
		errors.Is(err, gridv2.ErrInvalidEnum),
		errors.Is(err, gridv2.ErrInvalidOrigin),
		errors.Is(err, gridv2.ErrInvalidTabURL):
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: err.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	case errors.Is(err, ErrEngineUnavailable):
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: err.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	case errors.Is(err, ErrCorrupt):
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeStoreCorrupt,
			Error: err.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	default:
		ae := gridv2.APIError{
			Code:  gridv2.ErrCodeStoreCorrupt,
			Error: err.Error(),
		}
		return ae.Code.HTTPStatus(), ae
	}
}
