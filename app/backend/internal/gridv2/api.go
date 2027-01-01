package gridv2

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// API v2 HTTP route path templates.
// Reads use GET; all mutations use POST with X-Grid-Api-Version: 2, CAS
// expected_rev, and optional idempotent op_id.
const (
	PathHealth = "/api/health"

	// Singleton host Workspace & resolution
	PathWorkspace         = "/api/grid/workspace"
	PathWorkspaceUpdate   = "/api/grid/workspace/update"
	PathWorkspaceSelect   = "/api/grid/workspace/select"
	PathWorkspaceOperator = "/api/grid/workspace/operator"
	PathResolve           = "/api/grid/resolve"
	PathOpLookup          = "/api/grid/ops/{opId}"

	// Pages (pg_<12>)
	PathPages             = "/api/grid/pages"
	PathPagesOrder        = "/api/grid/pages/order"
	PathPageUpdate        = "/api/grid/pages/{pageId}/update"
	PathPageLayoutWeights = "/api/grid/pages/{pageId}/layout/weights"
	PathPageClose         = "/api/grid/pages/{pageId}/close"

	// Tabs (tab_<12>)
	PathTabs             = "/api/grid/tabs"
	PathTabsRespawnBatch = "/api/grid/tabs/respawn-batch"
	PathTabGet           = "/api/grid/tabs/{tabId}"
	PathTabUpdate        = "/api/grid/tabs/{tabId}/update"
	PathTabSplit         = "/api/grid/tabs/{tabId}/split"
	PathTabMove          = "/api/grid/tabs/{tabId}/move"
	PathTabClose         = "/api/grid/tabs/{tabId}/close"
	PathTabRespawn       = "/api/grid/tabs/{tabId}/respawn"
	PathTabUpload        = "/api/grid/tabs/{tabId}/upload"

	// Terminals (addressed strictly by public tab_<12>)
	PathTerminals        = "/api/grid/terminals"
	PathTerminalsCapture = "/api/grid/terminals/capture"
	PathTerminalsSend    = "/api/grid/terminals/send"
	PathTerminalsAwait   = "/api/grid/terminals/await"
	PathTerminalsKill    = "/api/grid/terminals/kill"

	// Independent multi-plan host bindings (qualified plan_key)
	PathPlanBindings         = "/api/grid/plan-bindings"
	PathPlanBindingsBind     = "/api/grid/plan-bindings/bind"
	PathPlanBindingsUnbind   = "/api/grid/plan-bindings/unbind"
	PathPlanBindingsOperator = "/api/grid/plan-bindings/operator"
)

// OpLookupPath builds the concrete path for GET /api/grid/ops/{opId}.
func OpLookupPath(opID string) string {
	return "/api/grid/ops/" + url.PathEscape(opID)
}

// PageUpdatePath builds the concrete path for POST /api/grid/pages/{pageId}/update.
func PageUpdatePath(pageID string) string {
	return "/api/grid/pages/" + url.PathEscape(pageID) + "/update"
}

// PageLayoutWeightsPath builds the concrete path for POST /api/grid/pages/{pageId}/layout/weights.
func PageLayoutWeightsPath(pageID string) string {
	return "/api/grid/pages/" + url.PathEscape(pageID) + "/layout/weights"
}

// PageClosePath builds the concrete path for POST /api/grid/pages/{pageId}/close.
func PageClosePath(pageID string) string {
	return "/api/grid/pages/" + url.PathEscape(pageID) + "/close"
}

// TabGetPath builds the concrete path for GET /api/grid/tabs/{tabId}.
func TabGetPath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID)
}

// TabUpdatePath builds the concrete path for POST /api/grid/tabs/{tabId}/update.
func TabUpdatePath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID) + "/update"
}

// TabSplitPath builds the concrete path for POST /api/grid/tabs/{tabId}/split.
func TabSplitPath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID) + "/split"
}

// TabMovePath builds the concrete path for POST /api/grid/tabs/{tabId}/move.
func TabMovePath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID) + "/move"
}

// TabClosePath builds the concrete path for POST /api/grid/tabs/{tabId}/close.
func TabClosePath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID) + "/close"
}

// TabRespawnPath builds the concrete path for POST /api/grid/tabs/{tabId}/respawn.
func TabRespawnPath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID) + "/respawn"
}

// TabUploadPath builds the concrete path for POST /api/grid/tabs/{tabId}/upload.
func TabUploadPath(tabID string) string {
	return "/api/grid/tabs/" + url.PathEscape(tabID) + "/upload"
}

// ErrorCode is the closed set of machine-readable API v2 error codes.
type ErrorCode string

const (
	ErrCodeInvalidRequest                 ErrorCode = "invalid_request"
	ErrCodeInvalidAPIVersion              ErrorCode = "invalid_api_version"
	ErrCodeUnauthorized                   ErrorCode = "unauthorized"
	ErrCodeNotFound                       ErrorCode = "not_found"
	ErrCodeRevConflict                    ErrorCode = "rev_conflict"
	ErrCodeIdempotencyConflict            ErrorCode = "idempotency_conflict"
	ErrCodeActiveWorkConfirmationRequired ErrorCode = "active_work_confirmation_required"
	ErrCodePlanAlreadyBound               ErrorCode = "plan_already_bound"
	ErrCodeStaleTarget                    ErrorCode = "stale_target"
	ErrCodeCrossHostMoveForbidden         ErrorCode = "cross_host_move_forbidden"
	ErrCodeForeignTab                     ErrorCode = "foreign_tab"
	ErrCodeIncompatibleAPIVersion         ErrorCode = "incompatible_api_version"
	ErrCodeIncompatibleSchemaVersion      ErrorCode = "incompatible_schema_version"
	ErrCodeStoreCorrupt                   ErrorCode = "store_corrupt"
	ErrCodeIDReservationExhausted         ErrorCode = "id_reservation_exhausted"
	ErrCodeEngineUnavailable              ErrorCode = "engine_unavailable"
)

// String returns the canonical wire string.
func (c ErrorCode) String() string {
	//exhaustive:enforce
	switch c {
	case ErrCodeInvalidRequest:
		return "invalid_request"
	case ErrCodeInvalidAPIVersion:
		return "invalid_api_version"
	case ErrCodeUnauthorized:
		return "unauthorized"
	case ErrCodeNotFound:
		return "not_found"
	case ErrCodeRevConflict:
		return "rev_conflict"
	case ErrCodeIdempotencyConflict:
		return "idempotency_conflict"
	case ErrCodeActiveWorkConfirmationRequired:
		return "active_work_confirmation_required"
	case ErrCodePlanAlreadyBound:
		return "plan_already_bound"
	case ErrCodeStaleTarget:
		return "stale_target"
	case ErrCodeCrossHostMoveForbidden:
		return "cross_host_move_forbidden"
	case ErrCodeForeignTab:
		return "foreign_tab"
	case ErrCodeIncompatibleAPIVersion:
		return "incompatible_api_version"
	case ErrCodeIncompatibleSchemaVersion:
		return "incompatible_schema_version"
	case ErrCodeStoreCorrupt:
		return "store_corrupt"
	case ErrCodeIDReservationExhausted:
		return "id_reservation_exhausted"
	case ErrCodeEngineUnavailable:
		return "engine_unavailable"
	}
	return string(c)
}

// ParseErrorCode parses a canonical ErrorCode string.
func ParseErrorCode(s string) (ErrorCode, error) {
	switch ErrorCode(s) {
	case ErrCodeInvalidRequest,
		ErrCodeInvalidAPIVersion,
		ErrCodeUnauthorized,
		ErrCodeNotFound,
		ErrCodeRevConflict,
		ErrCodeIdempotencyConflict,
		ErrCodeActiveWorkConfirmationRequired,
		ErrCodePlanAlreadyBound,
		ErrCodeStaleTarget,
		ErrCodeCrossHostMoveForbidden,
		ErrCodeForeignTab,
		ErrCodeIncompatibleAPIVersion,
		ErrCodeIncompatibleSchemaVersion,
		ErrCodeStoreCorrupt,
		ErrCodeIDReservationExhausted,
		ErrCodeEngineUnavailable:
		return ErrorCode(s), nil
	default:
		return "", fmt.Errorf("%w: unknown error code %q", ErrInvalidEnum, s)
	}
}

// HTTPStatus returns the canonical HTTP status code for an API v2 ErrorCode.
func (c ErrorCode) HTTPStatus() int {
	//exhaustive:enforce
	switch c {
	case ErrCodeInvalidRequest, ErrCodeInvalidAPIVersion:
		return http.StatusBadRequest
	case ErrCodeUnauthorized:
		return http.StatusUnauthorized
	case ErrCodeNotFound:
		return http.StatusNotFound
	case ErrCodeRevConflict,
		ErrCodeIdempotencyConflict,
		ErrCodeActiveWorkConfirmationRequired,
		ErrCodePlanAlreadyBound,
		ErrCodeStaleTarget:
		return http.StatusConflict
	case ErrCodeCrossHostMoveForbidden, ErrCodeForeignTab:
		return http.StatusUnprocessableEntity
	case ErrCodeIncompatibleAPIVersion, ErrCodeIncompatibleSchemaVersion:
		return http.StatusUpgradeRequired
	case ErrCodeStoreCorrupt, ErrCodeIDReservationExhausted:
		return http.StatusInternalServerError
	case ErrCodeEngineUnavailable:
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// APIError is the canonical JSON error envelope for all API v2 non-2xx responses.
type APIError struct {
	Code                   ErrorCode         `json:"code"`
	Error                  string            `json:"error"`
	CurrentRev             *int64            `json:"current_rev,omitempty"`
	API                    *HealthAPIVersion `json:"api,omitempty"`
	ClientAPIVersion       *int              `json:"client_api_version,omitempty"`
	StoredSchemaVersion    *int              `json:"stored_schema_version,omitempty"`
	SupportedSchemaVersion *int              `json:"supported_schema_version,omitempty"`
	HostID                 string            `json:"host_id,omitempty"`
	TargetHostID           string            `json:"target_host_id,omitempty"`
	OpID                   string            `json:"op_id,omitempty"`
	TabID                  string            `json:"tab_id,omitempty"`
	PlanKey                string            `json:"plan_key,omitempty"`
	Path                   string            `json:"path,omitempty"`
	Retired                bool              `json:"retired,omitempty"`
}

// --- Workspace & Selection Payloads ---

// UpdateWorkspaceReq updates host Workspace metadata with CAS and optional op_id.
type UpdateWorkspaceReq struct {
	ExpectedRev  int64   `json:"expected_rev"`
	OpID         string  `json:"op_id,omitempty"`
	Name         *string `json:"name,omitempty"`
	DefaultCwd   *string `json:"default_cwd,omitempty"`
	AgentPreset  *string `json:"agent_preset,omitempty"`
	OperatorRoot *string `json:"operator_root,omitempty"`
}

// WorkspaceMutationResp is returned by Workspace-level mutations.
type WorkspaceMutationResp struct {
	Workspace        WorkspaceDoc       `json:"workspace"`
	Selection        WorkspaceSelection `json:"selection"`
	IdempotentReplay bool               `json:"idempotent_replay"`
}

// SelectReq updates host-scoped Page and/or Tab selection.
// Setting TabID selects its owning Page, activates it in its Pane, and focuses it.
// Setting PageID alone selects that Page while preserving its focused Tab.
type SelectReq struct {
	ExpectedRev int64  `json:"expected_rev"`
	OpID        string `json:"op_id,omitempty"`
	PageID      string `json:"page_id,omitempty"`
	TabID       string `json:"tab_id,omitempty"`
}

// OpLookupResp is returned by GET /api/grid/ops/{opId}.
type OpLookupResp struct {
	OpID   string          `json:"op_id"`
	Status OpLookupStatus  `json:"status"`
	Rev    *int64          `json:"rev,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	At     *time.Time      `json:"at,omitempty"`
}

// --- Page Payloads ---

// CreatePageReq creates a new solo Page containing one initial Tab.
type CreatePageReq struct {
	ExpectedRev int64      `json:"expected_rev"`
	OpID        string     `json:"op_id,omitempty"`
	Title       string     `json:"title,omitempty"`
	Select      *bool      `json:"select,omitempty"`
	Tab         NewTabSpec `json:"tab"`
}

// CreatePageResp is returned by POST /api/grid/pages.
type CreatePageResp struct {
	Workspace        WorkspaceDoc       `json:"workspace"`
	Page             Page               `json:"page"`
	Tab              Tab                `json:"tab"`
	Selection        WorkspaceSelection `json:"selection"`
	IdempotentReplay bool               `json:"idempotent_replay"`
}

// ReorderPagesReq reorders workspace.page_order (exact permutation of all pg_<12> IDs).
type ReorderPagesReq struct {
	ExpectedRev int64    `json:"expected_rev"`
	OpID        string   `json:"op_id,omitempty"`
	PageOrder   []string `json:"page_order"`
}

// UpdatePageReq updates Page metadata.
type UpdatePageReq struct {
	ExpectedRev int64   `json:"expected_rev"`
	OpID        string  `json:"op_id,omitempty"`
	Title       *string `json:"title,omitempty"`
}

// PageMutationResp is returned by Page-level mutations.
type PageMutationResp struct {
	Workspace        WorkspaceDoc       `json:"workspace"`
	Page             Page               `json:"page"`
	Selection        WorkspaceSelection `json:"selection"`
	IdempotentReplay bool               `json:"idempotent_replay"`
}

// SetSplitWeightsReq updates split weights for the split node reached by Path
// (child indices from root; empty Path targets the root split node).
type SetSplitWeightsReq struct {
	ExpectedRev int64     `json:"expected_rev"`
	OpID        string    `json:"op_id,omitempty"`
	Path        []int     `json:"path"`
	Weights     []float64 `json:"weights"`
}

// ClosePageReq explicitly closes a Page and all of its Tabs (never detaches).
type ClosePageReq struct {
	ExpectedRev       int64  `json:"expected_rev"`
	OpID              string `json:"op_id,omitempty"`
	ConfirmActiveWork bool   `json:"confirm_active_work,omitempty"`
}

// ClosePageResp is returned by POST /api/grid/pages/{pageId}/close.
type ClosePageResp struct {
	Workspace        WorkspaceDoc            `json:"workspace"`
	ClosedPageID     string                  `json:"closed_page_id"`
	ClosedTabIDs     []string                `json:"closed_tab_ids"`
	BindingCleanup   TabBindingCleanupResult `json:"binding_cleanup"`
	Selection        WorkspaceSelection      `json:"selection"`
	IdempotentReplay bool                    `json:"idempotent_replay"`
}

// --- Tab Payloads ---

// CreateTabReq creates a new Tab using Placement (solo, top_left, focused, or tab_pane).
type CreateTabReq struct {
	ExpectedRev int64        `json:"expected_rev"`
	OpID        string       `json:"op_id,omitempty"`
	Placement   TabPlacement `json:"placement"`
	Tab         NewTabSpec   `json:"tab"`
}

// TabMutationResp is returned by Tab create, update, split, and respawn mutations.
type TabMutationResp struct {
	Workspace        WorkspaceDoc       `json:"workspace"`
	Page             Page               `json:"page"`
	Tab              Tab                `json:"tab"`
	Selection        WorkspaceSelection `json:"selection"`
	IdempotentReplay bool               `json:"idempotent_replay"`
}

// UpdateTabReq performs a partial-merge update on mutable Tab metadata and
// kind-specific fields. Tab.Kind is immutable.
type UpdateTabReq struct {
	ExpectedRev int64            `json:"expected_rev"`
	OpID        string           `json:"op_id,omitempty"`
	Title       *string          `json:"title,omitempty"`
	Tags        *[]string        `json:"tags,omitempty"`
	Color       *string          `json:"color,omitempty"`
	Marker      *string          `json:"marker,omitempty"`
	Flair       *string          `json:"flair,omitempty"`
	Note        *TabNote         `json:"note,omitempty"`
	ClearNote   bool             `json:"clear_note,omitempty"`
	WebviewURL  *string          `json:"webview_url,omitempty"`
	Viewport    *PlanTabViewport `json:"viewport,omitempty"`
	Section     *string          `json:"section,omitempty"`
}

// SplitTabReq splits the Pane containing {tabId} along Dir and places a newly
// created Tab into the new sibling Pane.
type SplitTabReq struct {
	ExpectedRev int64      `json:"expected_rev"`
	OpID        string     `json:"op_id,omitempty"`
	Dir         SplitDir   `json:"dir"`
	Side        SplitSide  `json:"side,omitempty"`
	Ratio       *float64   `json:"ratio,omitempty"`
	Focus       *bool      `json:"focus,omitempty"`
	Tab         NewTabSpec `json:"tab"`
}

// MoveTabReq atomically moves {tabId} within the same host Workspace.
// Supplying TargetHostID != current host_id is rejected with 422 cross_host_move_forbidden.
type MoveTabReq struct {
	ExpectedRev  int64         `json:"expected_rev"`
	OpID         string        `json:"op_id,omitempty"`
	TargetHostID string        `json:"target_host_id,omitempty"`
	Target       TabMoveTarget `json:"target"`
	Focus        *bool         `json:"focus,omitempty"`
}

// MoveTabResp is returned by POST /api/grid/tabs/{tabId}/move.
type MoveTabResp struct {
	Workspace         WorkspaceDoc       `json:"workspace"`
	SourcePageID      string             `json:"source_page_id"`
	SourcePageRemoved bool               `json:"source_page_removed"`
	TargetPageID      string             `json:"target_page_id"`
	Tab               Tab                `json:"tab"`
	Selection         WorkspaceSelection `json:"selection"`
	IdempotentReplay  bool               `json:"idempotent_replay"`
}

// CloseTabReq explicitly closes {tabId} (terminating a terminal session if kind=="terminal",
// atomically cleaning up plan bindings/links, and retiring the ID; never detaches).
type CloseTabReq struct {
	ExpectedRev       int64  `json:"expected_rev"`
	OpID              string `json:"op_id,omitempty"`
	ConfirmActiveWork bool   `json:"confirm_active_work,omitempty"`
}

// CloseTabResp is returned by POST /api/grid/tabs/{tabId}/close.
type CloseTabResp struct {
	Workspace        WorkspaceDoc            `json:"workspace"`
	ClosedTabID      string                  `json:"closed_tab_id"`
	ClosedPageID     string                  `json:"closed_page_id,omitempty"`
	BindingCleanup   TabBindingCleanupResult `json:"binding_cleanup"`
	Selection        WorkspaceSelection      `json:"selection"`
	IdempotentReplay bool                    `json:"idempotent_replay"`
}

// RespawnTabReq explicitly respawns a lost or exited terminal Tab while keeping
// its tab_<12> ID and layout placement.
type RespawnTabReq struct {
	ExpectedRev int64  `json:"expected_rev"`
	OpID        string `json:"op_id,omitempty"`
	Cols        uint16 `json:"cols,omitempty"`
	Rows        uint16 `json:"rows,omitempty"`
}

// RespawnTabsBatchReq explicitly respawns one or more lost/exited terminal Tabs
// in a single CAS-guarded, idempotent batch while preserving tab_<12> IDs,
// Page/Pane placement, cwds, and Operator bindings.
type RespawnTabsBatchReq struct {
	ExpectedRev  int64    `json:"expected_rev"`
	OpID         string   `json:"op_id,omitempty"`
	TabIDs       []string `json:"tab_ids"`
	ResumeAgents bool     `json:"resume_agents,omitempty"`
	Cols         uint16   `json:"cols,omitempty"`
	Rows         uint16   `json:"rows,omitempty"`
}

// RespawnTabBatchResult reports the per-tab outcome in POST /api/grid/tabs/respawn-batch.
type RespawnTabBatchResult struct {
	TabID         string             `json:"tab_id"`
	Status        BatchRespawnStatus `json:"status"`
	Reason        string             `json:"reason,omitempty"`
	Error         string             `json:"error,omitempty"`
	Cwd           string             `json:"cwd,omitempty"`
	ResumedAgent  *ResumableAgent    `json:"resumed_agent,omitempty"`
	ResumeSkipped string             `json:"resume_skipped,omitempty"`
}

// RespawnTabsBatchResp is returned by POST /api/grid/tabs/respawn-batch.
type RespawnTabsBatchResp struct {
	Workspace        WorkspaceDoc            `json:"workspace"`
	Selection        WorkspaceSelection      `json:"selection"`
	Results          []RespawnTabBatchResult `json:"results"`
	IdempotentReplay bool                    `json:"idempotent_replay"`
}

// --- Plan Binding Payloads ---

// ListPlanBindingsResp is returned by GET /api/grid/plan-bindings.
type ListPlanBindingsResp struct {
	HostID     string          `json:"host_id"`
	Rev        int64           `json:"rev"`
	Bindings   []PlanBinding   `json:"bindings"`
	IssueLinks []PlanIssueLink `json:"issue_links"`
}

// BindPlanReq binds a qualified Linear plan_key (<org_slug>:<project_slug>) to
// this host with an optional Operator Tab on this host.
type BindPlanReq struct {
	ExpectedRev   int64  `json:"expected_rev"`
	OpID          string `json:"op_id,omitempty"`
	PlanKey       string `json:"plan_key"`
	OperatorTabID string `json:"operator_tab_id,omitempty"`
	OperatorRoot  string `json:"operator_root,omitempty"`
}

// UnbindPlanReq removes one plan_key binding from this host while leaving all
// other plans and Tabs intact.
type UnbindPlanReq struct {
	ExpectedRev int64  `json:"expected_rev"`
	OpID        string `json:"op_id,omitempty"`
	PlanKey     string `json:"plan_key"`
}

// OperatorHandoffAttempt summarizes one active attempt included in an
// OperatorHandoffSummary during Plan or Host Operator takeover.
type OperatorHandoffAttempt struct {
	IssueKey string `json:"issue_key,omitempty"`
	PlanKey  string `json:"plan_key,omitempty"`
	TabID    string `json:"tab_id,omitempty"`
	Stage    string `json:"stage,omitempty"`
	PRNumber int    `json:"pr_number,omitempty"`
	Status   string `json:"status,omitempty"`
}

// OperatorHandoffSummary is the compact structured handoff snapshot returned on
// atomic Plan Operator or Host Operator takeover.
type OperatorHandoffSummary struct {
	Role           OperatorRole             `json:"role"`
	PlanKey        string                   `json:"plan_key,omitempty"`
	FromTabID      string                   `json:"from_tab_id,omitempty"`
	FromTabTitle   string                   `json:"from_tab_title,omitempty"`
	ToTabID        string                   `json:"to_tab_id,omitempty"`
	ToTabTitle     string                   `json:"to_tab_title,omitempty"`
	BoundPlans     []string                 `json:"bound_plans,omitempty"`
	ActiveAttempts []OperatorHandoffAttempt `json:"active_attempts,omitempty"`
	OpenClaims     int                      `json:"open_claims,omitempty"`
	NeedsYouCount  int                      `json:"needs_you_count,omitempty"`
	NeedsYouKeys   []string                 `json:"needs_you_keys,omitempty"`
	Note           string                   `json:"note,omitempty"`
	Text           string                   `json:"text"`
	Delivered      bool                     `json:"delivered"`
}

// SetHostOperatorReq assigns or clears (operator_tab_id == "") the optional
// Host Operator terminal Tab on this host Workspace.
type SetHostOperatorReq struct {
	ExpectedRev           int64   `json:"expected_rev"`
	OpID                  string  `json:"op_id,omitempty"`
	OperatorTabID         string  `json:"operator_tab_id"`
	ExpectedOperatorTabID *string `json:"expected_operator_tab_id,omitempty"`
	TargetHostID          string  `json:"target_host_id,omitempty"`
	HandoffNote           string  `json:"handoff_note,omitempty"`
	DeliverHandoff        bool    `json:"deliver_handoff,omitempty"`
}

// SetHostOperatorResp is returned by POST /api/grid/workspace/operator.
type SetHostOperatorResp struct {
	Workspace             WorkspaceDoc            `json:"workspace"`
	Selection             WorkspaceSelection      `json:"selection"`
	PreviousOperatorTabID string                  `json:"previous_operator_tab_id,omitempty"`
	HandoffSummary        *OperatorHandoffSummary `json:"handoff_summary,omitempty"`
	IdempotentReplay      bool                    `json:"idempotent_replay"`
}

// SetPlanOperatorReq assigns or clears (operator_tab_id == "") the Operator Tab
// for an existing plan binding on this host.
type SetPlanOperatorReq struct {
	ExpectedRev           int64   `json:"expected_rev"`
	OpID                  string  `json:"op_id,omitempty"`
	PlanKey               string  `json:"plan_key"`
	OperatorTabID         string  `json:"operator_tab_id"`
	ExpectedOperatorTabID *string `json:"expected_operator_tab_id,omitempty"`
	TargetHostID          string  `json:"target_host_id,omitempty"`
	HandoffNote           string  `json:"handoff_note,omitempty"`
	DeliverHandoff        bool    `json:"deliver_handoff,omitempty"`
}

// PlanBindingMutationResp is returned by bind and operator-assignment mutations.
type PlanBindingMutationResp struct {
	HostID                string                  `json:"host_id"`
	Rev                   int64                   `json:"rev"`
	Binding               PlanBinding             `json:"binding"`
	Bindings              []PlanBinding           `json:"bindings"`
	PreviousOperatorTabID string                  `json:"previous_operator_tab_id,omitempty"`
	HandoffSummary        *OperatorHandoffSummary `json:"handoff_summary,omitempty"`
	IdempotentReplay      bool                    `json:"idempotent_replay"`
}

// UnbindPlanResp is returned by POST /api/grid/plan-bindings/unbind.
type UnbindPlanResp struct {
	HostID           string        `json:"host_id"`
	Rev              int64         `json:"rev"`
	UnboundPlanKey   string        `json:"unbound_plan_key"`
	Bindings         []PlanBinding `json:"bindings"`
	IdempotentReplay bool          `json:"idempotent_replay"`
}
