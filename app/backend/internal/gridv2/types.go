package gridv2

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrInvalidEnum indicates a closed-set string failed parsing.
	ErrInvalidEnum = errors.New("gridv2: invalid enum value")
	// ErrValidation indicates a domain payload failed contract validation.
	ErrValidation = errors.New("gridv2: validation failed")
	// ErrLayoutInvalid indicates a Page layout tree violated structural invariants.
	ErrLayoutInvalid = errors.New("gridv2: invalid layout tree")

	orgSlugPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	projectSlugPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	issueKeyPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)
)

// TabKind is the closed set of public Tab kinds in Grid Pages API v2.
type TabKind string

const (
	TabTerminal TabKind = "terminal"
	TabWebview  TabKind = "webview"
	TabPlan     TabKind = "plan"
	TabSettings TabKind = "settings"
)

// String returns the canonical wire string.
func (k TabKind) String() string {
	//exhaustive:enforce
	switch k {
	case TabTerminal:
		return "terminal"
	case TabWebview:
		return "webview"
	case TabPlan:
		return "plan"
	case TabSettings:
		return "settings"
	}
	return string(k)
}

// ParseTabKind parses a canonical TabKind string.
func ParseTabKind(s string) (TabKind, error) {
	switch s {
	case string(TabTerminal):
		return TabTerminal, nil
	case string(TabWebview):
		return TabWebview, nil
	case string(TabPlan):
		return TabPlan, nil
	case string(TabSettings):
		return TabSettings, nil
	default:
		return "", fmt.Errorf("%w: unknown tab kind %q", ErrInvalidEnum, s)
	}
}

// LayoutNodeType identifies the tagged union variant in a Page layout tree.
type LayoutNodeType string

const (
	LayoutSplit LayoutNodeType = "split"
	LayoutPane  LayoutNodeType = "pane"
)

// String returns the canonical wire string.
func (t LayoutNodeType) String() string {
	//exhaustive:enforce
	switch t {
	case LayoutSplit:
		return "split"
	case LayoutPane:
		return "pane"
	}
	return string(t)
}

// ParseLayoutNodeType parses a canonical LayoutNodeType string.
func ParseLayoutNodeType(s string) (LayoutNodeType, error) {
	switch s {
	case string(LayoutSplit):
		return LayoutSplit, nil
	case string(LayoutPane):
		return LayoutPane, nil
	default:
		return "", fmt.Errorf("%w: unknown layout node type %q", ErrInvalidEnum, s)
	}
}

// SplitDir identifies the split orientation ("h" = left/right, "v" = top/bottom).
type SplitDir string

const (
	SplitHorizontal SplitDir = "h"
	SplitVertical   SplitDir = "v"
)

// String returns the canonical wire string.
func (d SplitDir) String() string {
	//exhaustive:enforce
	switch d {
	case SplitHorizontal:
		return "h"
	case SplitVertical:
		return "v"
	}
	return string(d)
}

// ParseSplitDir parses a canonical SplitDir string.
func ParseSplitDir(s string) (SplitDir, error) {
	switch s {
	case string(SplitHorizontal):
		return SplitHorizontal, nil
	case string(SplitVertical):
		return SplitVertical, nil
	default:
		return "", fmt.Errorf("%w: unknown split dir %q", ErrInvalidEnum, s)
	}
}

// SplitSide identifies which side of a split receives the new or moved Tab.
type SplitSide string

const (
	SplitBefore SplitSide = "before"
	SplitAfter  SplitSide = "after"
)

// String returns the canonical wire string.
func (s SplitSide) String() string {
	//exhaustive:enforce
	switch s {
	case SplitBefore:
		return "before"
	case SplitAfter:
		return "after"
	}
	return string(s)
}

// ParseSplitSide parses a canonical SplitSide string.
func ParseSplitSide(s string) (SplitSide, error) {
	switch s {
	case string(SplitBefore):
		return SplitBefore, nil
	case string(SplitAfter):
		return SplitAfter, nil
	default:
		return "", fmt.Errorf("%w: unknown split side %q", ErrInvalidEnum, s)
	}
}

// TabPlacementMode selects how a newly created Tab is placed on the host Workspace
// without exposing internal Pane identifiers on the wire.
type TabPlacementMode string

const (
	// PlacementSolo creates a new solo Page containing the new Tab.
	PlacementSolo TabPlacementMode = "solo"
	// PlacementTopLeft places the new Tab in the target Page's deterministic
	// top-left Pane (used by Page-row +, CLI, agents, and plan spawns).
	PlacementTopLeft TabPlacementMode = "top_left"
	// PlacementFocused places the new Tab in the target Page's focused Pane,
	// falling back to top-left (used by Cmd+T).
	PlacementFocused TabPlacementMode = "focused"
	// PlacementTabPane places the new Tab in the Pane containing anchor_tab_id.
	PlacementTabPane TabPlacementMode = "tab_pane"
)

// String returns the canonical wire string.
func (m TabPlacementMode) String() string {
	//exhaustive:enforce
	switch m {
	case PlacementSolo:
		return "solo"
	case PlacementTopLeft:
		return "top_left"
	case PlacementFocused:
		return "focused"
	case PlacementTabPane:
		return "tab_pane"
	}
	return string(m)
}

// ParseTabPlacementMode parses a canonical TabPlacementMode string.
func ParseTabPlacementMode(s string) (TabPlacementMode, error) {
	switch s {
	case string(PlacementSolo):
		return PlacementSolo, nil
	case string(PlacementTopLeft):
		return PlacementTopLeft, nil
	case string(PlacementFocused):
		return PlacementFocused, nil
	case string(PlacementTabPane):
		return PlacementTabPane, nil
	default:
		return "", fmt.Errorf("%w: unknown tab placement mode %q", ErrInvalidEnum, s)
	}
}

// TabMoveMode selects the same-host destination of a Tab move without exposing
// internal Pane identifiers on the wire.
type TabMoveMode string

const (
	// MoveNewPage detaches the Tab into a new solo Page on the same host.
	MoveNewPage TabMoveMode = "new_page"
	// MovePageTopLeft moves the Tab into target_page_id's top-left Pane.
	MovePageTopLeft TabMoveMode = "page_top_left"
	// MoveTabPane moves (or reorders) the Tab into the Pane containing target_tab_id.
	MoveTabPane TabMoveMode = "tab_pane"
	// MoveSplitTab moves the Tab into a new split Pane adjacent to target_tab_id.
	MoveSplitTab TabMoveMode = "split_tab"
)

// String returns the canonical wire string.
func (m TabMoveMode) String() string {
	//exhaustive:enforce
	switch m {
	case MoveNewPage:
		return "new_page"
	case MovePageTopLeft:
		return "page_top_left"
	case MoveTabPane:
		return "tab_pane"
	case MoveSplitTab:
		return "split_tab"
	}
	return string(m)
}

// ParseTabMoveMode parses a canonical TabMoveMode string.
func ParseTabMoveMode(s string) (TabMoveMode, error) {
	switch s {
	case string(MoveNewPage):
		return MoveNewPage, nil
	case string(MovePageTopLeft):
		return MovePageTopLeft, nil
	case string(MoveTabPane):
		return MoveTabPane, nil
	case string(MoveSplitTab):
		return MoveSplitTab, nil
	default:
		return "", fmt.Errorf("%w: unknown tab move mode %q", ErrInvalidEnum, s)
	}
}

// PlanViewportMode selects a Plan Tab's independent view mode.
type PlanViewportMode string

const (
	PlanViewportDAG  PlanViewportMode = "dag"
	PlanViewportList PlanViewportMode = "list"
)

// String returns the canonical wire string.
func (m PlanViewportMode) String() string {
	//exhaustive:enforce
	switch m {
	case PlanViewportDAG:
		return "dag"
	case PlanViewportList:
		return "list"
	}
	return string(m)
}

// ParsePlanViewportMode parses a canonical PlanViewportMode string.
func ParsePlanViewportMode(s string) (PlanViewportMode, error) {
	switch s {
	case string(PlanViewportDAG):
		return PlanViewportDAG, nil
	case string(PlanViewportList):
		return PlanViewportList, nil
	default:
		return "", fmt.Errorf("%w: unknown plan viewport mode %q", ErrInvalidEnum, s)
	}
}

// TerminalLiveState represents the reconciled runtime state of a terminal Tab.
type TerminalLiveState string

const (
	TerminalLive              TerminalLiveState = "live"
	TerminalExited            TerminalLiveState = "exited"
	TerminalRestorable        TerminalLiveState = "restorable"
	TerminalMissing           TerminalLiveState = "missing"
	TerminalDaemonUnavailable TerminalLiveState = "daemon_unavailable"
)

// String returns the canonical wire string.
func (s TerminalLiveState) String() string {
	//exhaustive:enforce
	switch s {
	case TerminalLive:
		return "live"
	case TerminalExited:
		return "exited"
	case TerminalRestorable:
		return "restorable"
	case TerminalMissing:
		return "missing"
	case TerminalDaemonUnavailable:
		return "daemon_unavailable"
	}
	return string(s)
}

// ParseTerminalLiveState parses a canonical TerminalLiveState string.
func ParseTerminalLiveState(s string) (TerminalLiveState, error) {
	switch s {
	case string(TerminalLive):
		return TerminalLive, nil
	case string(TerminalExited):
		return TerminalExited, nil
	case string(TerminalRestorable):
		return TerminalRestorable, nil
	case string(TerminalMissing):
		return TerminalMissing, nil
	case string(TerminalDaemonUnavailable):
		return TerminalDaemonUnavailable, nil
	default:
		return "", fmt.Errorf("%w: unknown terminal live state %q", ErrInvalidEnum, s)
	}
}

// IsRestorableTerminalState reports whether a terminal Tab in state is lost or
// exited and eligible for respawn/restore.
func IsRestorableTerminalState(state TerminalLiveState) bool {
	//exhaustive:enforce
	switch state {
	case TerminalLive:
		return false
	case TerminalExited, TerminalRestorable, TerminalMissing, TerminalDaemonUnavailable:
		return true
	}
	return false
}

// BatchRespawnStatus classifies the per-tab outcome in POST /api/grid/tabs/respawn-batch.
type BatchRespawnStatus string

const (
	BatchRespawnRespawned BatchRespawnStatus = "respawned"
	BatchRespawnSkipped   BatchRespawnStatus = "skipped"
	BatchRespawnError     BatchRespawnStatus = "error"
)

// String returns the canonical wire string.
func (s BatchRespawnStatus) String() string {
	//exhaustive:enforce
	switch s {
	case BatchRespawnRespawned:
		return "respawned"
	case BatchRespawnSkipped:
		return "skipped"
	case BatchRespawnError:
		return "error"
	}
	return string(s)
}

// ParseBatchRespawnStatus parses a canonical BatchRespawnStatus string.
func ParseBatchRespawnStatus(s string) (BatchRespawnStatus, error) {
	switch s {
	case string(BatchRespawnRespawned):
		return BatchRespawnRespawned, nil
	case string(BatchRespawnSkipped):
		return BatchRespawnSkipped, nil
	case string(BatchRespawnError):
		return BatchRespawnError, nil
	default:
		return "", fmt.Errorf("%w: unknown batch respawn status %q", ErrInvalidEnum, s)
	}
}

// TabLiveState represents the reconciled runtime state of a non-terminal Tab.
type TabLiveState string

const (
	TabStateLoading     TabLiveState = "loading"
	TabStateReady       TabLiveState = "ready"
	TabStateUnreachable TabLiveState = "unreachable"
	TabStateBlocked     TabLiveState = "blocked"
)

// String returns the canonical wire string.
func (s TabLiveState) String() string {
	//exhaustive:enforce
	switch s {
	case TabStateLoading:
		return "loading"
	case TabStateReady:
		return "ready"
	case TabStateUnreachable:
		return "unreachable"
	case TabStateBlocked:
		return "blocked"
	}
	return string(s)
}

// ParseTabLiveState parses a canonical TabLiveState string.
func ParseTabLiveState(s string) (TabLiveState, error) {
	switch s {
	case string(TabStateLoading):
		return TabStateLoading, nil
	case string(TabStateReady):
		return TabStateReady, nil
	case string(TabStateUnreachable):
		return TabStateUnreachable, nil
	case string(TabStateBlocked):
		return TabStateBlocked, nil
	default:
		return "", fmt.Errorf("%w: unknown tab live state %q", ErrInvalidEnum, s)
	}
}

// StoreHealth reports whether the host's SQLite store opened cleanly.
type StoreHealth string

const (
	StoreOK      StoreHealth = "ok"
	StoreCorrupt StoreHealth = "corrupt"
)

// String returns the canonical wire string.
func (h StoreHealth) String() string {
	//exhaustive:enforce
	switch h {
	case StoreOK:
		return "ok"
	case StoreCorrupt:
		return "corrupt"
	}
	return string(h)
}

// ParseStoreHealth parses a canonical StoreHealth string.
func ParseStoreHealth(s string) (StoreHealth, error) {
	switch s {
	case string(StoreOK):
		return StoreOK, nil
	case string(StoreCorrupt):
		return StoreCorrupt, nil
	default:
		return "", fmt.Errorf("%w: unknown store health %q", ErrInvalidEnum, s)
	}
}

// DaemonEngineStatus classifies the single lazy host gmuxd engine's health.
type DaemonEngineStatus string

const (
	EngineRunning     DaemonEngineStatus = "running"
	EngineNotStarted  DaemonEngineStatus = "not_started"
	EngineLost        DaemonEngineStatus = "engine_lost"
	EngineUnreachable DaemonEngineStatus = "unreachable"
)

// String returns the canonical wire string.
func (s DaemonEngineStatus) String() string {
	//exhaustive:enforce
	switch s {
	case EngineRunning:
		return "running"
	case EngineNotStarted:
		return "not_started"
	case EngineLost:
		return "engine_lost"
	case EngineUnreachable:
		return "unreachable"
	}
	return string(s)
}

// ParseDaemonEngineStatus parses a canonical DaemonEngineStatus string.
func ParseDaemonEngineStatus(s string) (DaemonEngineStatus, error) {
	switch s {
	case string(EngineRunning):
		return EngineRunning, nil
	case string(EngineNotStarted):
		return EngineNotStarted, nil
	case string(EngineLost):
		return EngineLost, nil
	case string(EngineUnreachable):
		return EngineUnreachable, nil
	default:
		return "", fmt.Errorf("%w: unknown daemon engine status %q", ErrInvalidEnum, s)
	}
}

// OperatorRole is the closed set of Operator role assignments on a host Workspace.
type OperatorRole string

const (
	OperatorRolePlan OperatorRole = "plan"
	OperatorRoleHost OperatorRole = "host"
)

// String returns the canonical wire string.
func (r OperatorRole) String() string {
	//exhaustive:enforce
	switch r {
	case OperatorRolePlan:
		return "plan"
	case OperatorRoleHost:
		return "host"
	}
	return string(r)
}

// ParseOperatorRole parses a canonical OperatorRole string.
func ParseOperatorRole(s string) (OperatorRole, error) {
	switch s {
	case string(OperatorRolePlan):
		return OperatorRolePlan, nil
	case string(OperatorRoleHost):
		return OperatorRoleHost, nil
	default:
		return "", fmt.Errorf("%w: unknown operator role %q", ErrInvalidEnum, s)
	}
}

// OpLookupStatus classifies the server-side state of an idempotent op_id.
type OpLookupStatus string

const (
	OpStatusCommitted OpLookupStatus = "committed"
	OpStatusInFlight  OpLookupStatus = "in_flight"
	OpStatusUnknown   OpLookupStatus = "unknown"
)

// String returns the canonical wire string.
func (s OpLookupStatus) String() string {
	//exhaustive:enforce
	switch s {
	case OpStatusCommitted:
		return "committed"
	case OpStatusInFlight:
		return "in_flight"
	case OpStatusUnknown:
		return "unknown"
	}
	return string(s)
}

// ParseOpLookupStatus parses a canonical OpLookupStatus string.
func ParseOpLookupStatus(s string) (OpLookupStatus, error) {
	switch s {
	case string(OpStatusCommitted):
		return OpStatusCommitted, nil
	case string(OpStatusInFlight):
		return OpStatusInFlight, nil
	case string(OpStatusUnknown):
		return OpStatusUnknown, nil
	default:
		return "", fmt.Errorf("%w: unknown op lookup status %q", ErrInvalidEnum, s)
	}
}

// WorkspaceDoc is the durable singleton Workspace for one Grid host (schema v3).
type WorkspaceDoc struct {
	SchemaVersion     int             `json:"schema_version"`
	HostID            string          `json:"host_id"`
	Rev               int64           `json:"rev"`
	UpdatedAt         time.Time       `json:"updated_at"`
	Name              string          `json:"name,omitempty"`
	CanonicalOrigin   string          `json:"canonical_origin,omitempty"`
	DefaultCwd        string          `json:"default_cwd,omitempty"`
	AgentPreset       string          `json:"agent_preset,omitempty"`
	OperatorRoot      string          `json:"operator_root,omitempty"`
	HostOperatorTabID string          `json:"host_operator_tab_id,omitempty"`
	SelectedPageID    string          `json:"selected_page_id,omitempty"`
	PageOrder         []string        `json:"page_order"`
	Pages             map[string]Page `json:"pages"`
	Tabs              map[string]Tab  `json:"tabs"`
	PlanBindings      []PlanBinding   `json:"plan_bindings"`
}

// Page owns a split layout tree of Panes and Tabs on a single host.
type Page struct {
	ID            string      `json:"id"`
	Title         string      `json:"title"`
	FocusedPaneID string      `json:"focused_pane_id,omitempty"`
	FocusedTabID  string      `json:"focused_tab_id,omitempty"`
	Layout        *LayoutNode `json:"layout"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

// LayoutNode is a tagged union node in a Page's layout tree ("split" or "pane").
// Pane IDs ("pane_<ULID>") are strictly internal to layout and never exposed as
// public user, agent, CLI, or MCP addresses.
type LayoutNode struct {
	Type LayoutNodeType `json:"type"`

	// Split fields (when Type == LayoutSplit)
	Dir      SplitDir      `json:"dir,omitempty"`
	Weights  []float64     `json:"weights,omitempty"`
	Children []*LayoutNode `json:"children,omitempty"`

	// Pane fields (when Type == LayoutPane)
	ID          string   `json:"id,omitempty"`
	ActiveTabID string   `json:"active_tab_id,omitempty"`
	TabIDs      []string `json:"tab_ids,omitempty"`
}

// TabNote is a user or operator note attached to a Tab.
type TabNote struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
}

// TerminalSpawnSpec captures the argv/cwd/env/size descriptor used to launch or
// explicitly respawn a terminal Tab. Private gmuxd IDs are never stored here.
type TerminalSpawnSpec struct {
	Cwd  string            `json:"cwd,omitempty"`
	Argv []string          `json:"argv,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
	Cols uint16            `json:"cols,omitempty"`
	Rows uint16            `json:"rows,omitempty"`
}

// TerminalTabSpec configures a terminal Tab (strictly one terminal per Tab).
// Engine and terminal numeric IDs remain private inside gridd and state.db.
type TerminalTabSpec struct {
	Spawn *TerminalSpawnSpec `json:"spawn,omitempty"`
}

// WebviewTabSpec configures a webview Tab (strictly one URL per Tab).
type WebviewTabSpec struct {
	URL         string `json:"url"`
	PresentRoot string `json:"present_root,omitempty"`
}

// PlanTabViewport holds independent per-Tab pan/zoom/filter state for a Plan Tab.
type PlanTabViewport struct {
	Mode    PlanViewportMode  `json:"mode,omitempty"`
	PanX    float64           `json:"pan_x,omitempty"`
	PanY    float64           `json:"pan_y,omitempty"`
	Zoom    float64           `json:"zoom,omitempty"`
	Filters map[string]string `json:"filters,omitempty"`
}

// PlanTabSpec configures a read-many Plan Tab referencing a Linear project.
type PlanTabSpec struct {
	ProjectRef string           `json:"project_ref"`
	Viewport   *PlanTabViewport `json:"viewport,omitempty"`
}

// SettingsTabSpec configures a first-class registry-driven Settings Tab.
type SettingsTabSpec struct {
	Section string `json:"section,omitempty"`
}

// Tab is the single public addressable unit for views, sends, CLI/MCP, and
// role bindings on a host.
type Tab struct {
	ID           string           `json:"id"`
	PageID       string           `json:"page_id"`
	Kind         TabKind          `json:"kind"`
	Title        string           `json:"title"`
	CanonicalURL string           `json:"canonical_url,omitempty"`
	Terminal     *TerminalTabSpec `json:"terminal,omitempty"`
	Webview      *WebviewTabSpec  `json:"webview,omitempty"`
	Plan         *PlanTabSpec     `json:"plan,omitempty"`
	Settings     *SettingsTabSpec `json:"settings,omitempty"`
	Tags         []string         `json:"tags,omitempty"`
	Color        string           `json:"color,omitempty"`
	Marker       string           `json:"marker,omitempty"`
	Flair        string           `json:"flair,omitempty"`
	Note         *TabNote         `json:"note,omitempty"`
	Role         string           `json:"role,omitempty"`
	Owner        string           `json:"owner,omitempty"`
	AgentPreset  string           `json:"agent_preset,omitempty"`
	PlanKey      string           `json:"plan_key,omitempty"`
	PlanIssue    string           `json:"plan_issue,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

// Address returns the Tab's server-formatted TabAddress.
func (t Tab) Address() TabAddress {
	return TabAddress{
		TabID:        t.ID,
		CanonicalURL: t.CanonicalURL,
	}
}

// WorkspaceSelection summarizes host-scoped Page/Tab selection and visibility
// without exposing internal Pane identifiers.
type WorkspaceSelection struct {
	SelectedPageID string   `json:"selected_page_id,omitempty"`
	FocusedTabID   string   `json:"focused_tab_id,omitempty"`
	VisibleTabIDs  []string `json:"visible_tab_ids"`
}

// PlanBinding binds one Linear plan (qualified by organization and project) to
// this host Workspace with an optional Operator Tab. Multiple independent plans
// may be bound on the same host concurrently.
type PlanBinding struct {
	PlanKey       string    `json:"plan_key"`
	OrgSlug       string    `json:"org_slug"`
	ProjectSlug   string    `json:"project_slug"`
	OperatorTabID string    `json:"operator_tab_id,omitempty"`
	OperatorRoot  string    `json:"operator_root,omitempty"`
	BoundAt       time.Time `json:"bound_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PlanIssueLink associates a Linear issue within a qualified plan to a Tab on
// this host. Scoped by plan_key so identical issue keys across orgs never collide.
type PlanIssueLink struct {
	PlanKey  string    `json:"plan_key"`
	IssueKey string    `json:"issue_key"`
	TabID    string    `json:"tab_id"`
	Role     string    `json:"role,omitempty"`
	LinkedAt time.Time `json:"linked_at"`
}

// ViewerSummary describes one connected /ws/grid/terminals viewer for a Tab.
type ViewerSummary struct {
	ClientID     string    `json:"client_id"`
	TargetTabID  string    `json:"target_tab_id"`
	IsOwner      bool      `json:"is_owner"`
	Priority     string    `json:"priority"`
	Device       string    `json:"device,omitempty"`
	Peer         string    `json:"peer,omitempty"`
	ConnectedAt  time.Time `json:"connected_at"`
	LastActiveAt time.Time `json:"last_active_at"`
}

// AgentStateSidecar carries reconciled agent status for a terminal Tab.
type AgentStateSidecar struct {
	PID          int    `json:"pid,omitempty"`
	State        string `json:"state,omitempty"`
	StateAt      int64  `json:"state_at,omitempty"`
	AgentSession string `json:"agent_session,omitempty"`
	AgentResult  string `json:"agent_result,omitempty"`
	AgentTurn    string `json:"agent_turn,omitempty"`
	ContextUsage string `json:"context_usage,omitempty"`
	StepStart    string `json:"step_start,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

// DaemonHealth reports the health of the single lazy host gmuxd engine.
type DaemonHealth struct {
	Reachable     bool               `json:"reachable"`
	Status        DaemonEngineStatus `json:"status,omitempty"`
	PID           int                `json:"pid,omitempty"`
	PIDAlive      bool               `json:"pid_alive,omitempty"`
	SocketPresent bool               `json:"socket_present,omitempty"`
	SpawnMode     string             `json:"spawn_mode,omitempty"`
	Unit          string             `json:"unit,omitempty"`
	Error         string             `json:"error,omitempty"`
}

// ResumableAgent describes a verified resumable agent conversation captured on
// a terminal Tab prior to gmuxd loss or exit, resolved using gig facts.
type ResumableAgent struct {
	Agent      string `json:"agent"`
	SessionID  string `json:"session_id"`
	SessionRef string `json:"session_ref"`
}

// ReconciledTerminal holds the live runtime telemetry for a terminal Tab.
// Private engine/terminal identifiers (mux_id, terminal_id, incarnation) are
// strictly excluded.
type ReconciledTerminal struct {
	State           TerminalLiveState  `json:"state"`
	Cols            uint16             `json:"cols,omitempty"`
	Rows            uint16             `json:"rows,omitempty"`
	Title           string             `json:"title,omitempty"`
	ExitCode        *int               `json:"exit_code,omitempty"`
	Signal          *int               `json:"signal,omitempty"`
	Cwd             string             `json:"cwd,omitempty"`
	LastCwd         string             `json:"last_cwd,omitempty"`
	Argv            []string           `json:"argv,omitempty"`
	ShellPID        int                `json:"shell_pid,omitempty"`
	ForegroundPID   int                `json:"foreground_pid,omitempty"`
	ForegroundComm  string             `json:"foreground_comm,omitempty"`
	Labels          map[string]string  `json:"labels,omitempty"`
	OwnerConnected  bool               `json:"owner_connected,omitempty"`
	SubscriberCount int                `json:"subscriber_count,omitempty"`
	Viewers         []ViewerSummary    `json:"viewers,omitempty"`
	Agent           *AgentStateSidecar `json:"agent,omitempty"`
	ActiveWork      bool               `json:"active_work,omitempty"`
	Restorable      bool               `json:"restorable"`
	ResumableAgent  *ResumableAgent    `json:"resumable_agent,omitempty"`
}

// ReconciledTab combines durable Tab metadata with live runtime state.
type ReconciledTab struct {
	Tab
	State    TabLiveState        `json:"state,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Terminal *ReconciledTerminal `json:"terminal,omitempty"`
}

// ReconciledWorkspace is returned by GET /api/grid/workspace.
type ReconciledWorkspace struct {
	StoreState        StoreHealth              `json:"store_state"`
	Error             string                   `json:"error,omitempty"`
	Workspace         *WorkspaceDoc            `json:"workspace,omitempty"`
	Selection         WorkspaceSelection       `json:"selection"`
	Tabs              map[string]ReconciledTab `json:"tabs,omitempty"`
	Engine            *DaemonHealth            `json:"engine,omitempty"`
	LostTerminalCount int                      `json:"lost_terminal_count"`
}

// ResolvedTab is returned by GET /api/grid/resolve for a public Tab ID or
// canonical HTTPS URL targeting this host.
type ResolvedTab struct {
	HostID       string  `json:"host_id"`
	PageID       string  `json:"page_id"`
	TabID        string  `json:"tab_id"`
	Kind         TabKind `json:"kind"`
	Title        string  `json:"title"`
	CanonicalURL string  `json:"canonical_url,omitempty"`
}

// NewTabSpec specifies the initial properties of a Tab to create.
type NewTabSpec struct {
	Kind        TabKind          `json:"kind"`
	Title       string           `json:"title,omitempty"`
	Terminal    *TerminalTabSpec `json:"terminal,omitempty"`
	Webview     *WebviewTabSpec  `json:"webview,omitempty"`
	Plan        *PlanTabSpec     `json:"plan,omitempty"`
	Settings    *SettingsTabSpec `json:"settings,omitempty"`
	Tags        []string         `json:"tags,omitempty"`
	Color       string           `json:"color,omitempty"`
	Marker      string           `json:"marker,omitempty"`
	Flair       string           `json:"flair,omitempty"`
	Note        *TabNote         `json:"note,omitempty"`
	Role        string           `json:"role,omitempty"`
	Owner       string           `json:"owner,omitempty"`
	AgentPreset string           `json:"agent_preset,omitempty"`
	PlanKey     string           `json:"plan_key,omitempty"`
	PlanIssue   string           `json:"plan_issue,omitempty"`
}

// TabPlacement defines where a newly created Tab is placed on the host Workspace.
type TabPlacement struct {
	Mode        TabPlacementMode `json:"mode"`
	PageID      string           `json:"page_id,omitempty"`
	AnchorTabID string           `json:"anchor_tab_id,omitempty"`
	Index       *int             `json:"index,omitempty"`
	PageTitle   string           `json:"page_title,omitempty"`
	Focus       *bool            `json:"focus,omitempty"`
}

// TabMoveTarget defines the same-host destination of a Tab move.
type TabMoveTarget struct {
	Mode         TabMoveMode `json:"mode"`
	TargetPageID string      `json:"target_page_id,omitempty"`
	TargetTabID  string      `json:"target_tab_id,omitempty"`
	Index        *int        `json:"index,omitempty"`
	Dir          SplitDir    `json:"dir,omitempty"`
	Side         SplitSide   `json:"side,omitempty"`
	Ratio        *float64    `json:"ratio,omitempty"`
	PageTitle    string      `json:"page_title,omitempty"`
}

// ParsePlanKey parses a strictly qualified "<org_slug>:<project_slug>" plan key.
func ParsePlanKey(key string) (orgSlug string, projectSlug string, err error) {
	org, proj, ok := strings.Cut(key, ":")
	if !ok || strings.Contains(proj, ":") {
		return "", "", fmt.Errorf("%w: plan_key %q must be qualified as <org_slug>:<project_slug>", ErrValidation, key)
	}
	if !orgSlugPattern.MatchString(org) {
		return "", "", fmt.Errorf("%w: invalid org_slug %q in plan_key %q", ErrValidation, org, key)
	}
	if !projectSlugPattern.MatchString(proj) {
		return "", "", fmt.Errorf("%w: invalid project_slug %q in plan_key %q", ErrValidation, proj, key)
	}
	return org, proj, nil
}

// ValidatePlanKey validates a strictly qualified "<org_slug>:<project_slug>" plan key.
func ValidatePlanKey(key string) error {
	_, _, err := ParsePlanKey(key)
	return err
}

// ValidatePlanProjectRef validates a Plan Tab's project_ref (either qualified
// "<org_slug>:<project_slug>" or bare "<project_slug>").
func ValidatePlanProjectRef(ref string) error {
	if strings.Contains(ref, ":") {
		return ValidatePlanKey(ref)
	}
	if !projectSlugPattern.MatchString(ref) {
		return fmt.Errorf("%w: invalid project_ref %q", ErrValidation, ref)
	}
	return nil
}

// ValidateIssueKey validates a Linear issue identifier such as "SHL-202".
func ValidateIssueKey(key string) error {
	if !issueKeyPattern.MatchString(key) {
		return fmt.Errorf("%w: invalid issue_key %q", ErrValidation, key)
	}
	return nil
}

// TopLeftPane returns the deterministic top-left leaf Pane node in root by
// always descending children[0]. Returns nil if root is nil or malformed.
func TopLeftPane(root *LayoutNode) *LayoutNode {
	cur := root
	for cur != nil {
		if cur.Type == LayoutPane {
			return cur
		}
		if cur.Type != LayoutSplit || len(cur.Children) == 0 {
			return nil
		}
		cur = cur.Children[0]
	}
	return nil
}

// VisibleTabIDs returns the ordered list of active Tab IDs across all leaf
// Panes in root (left-to-right, top-to-bottom DFS).
func VisibleTabIDs(root *LayoutNode) []string {
	out := []string{}
	var walk func(n *LayoutNode)
	walk = func(n *LayoutNode) {
		if n == nil {
			return
		}
		if n.Type == LayoutPane {
			if n.ActiveTabID != "" {
				out = append(out, n.ActiveTabID)
			}
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

// AllTabIDs returns all Tab IDs referenced in root in DFS pane/tab order.
func AllTabIDs(root *LayoutNode) []string {
	out := []string{}
	var walk func(n *LayoutNode)
	walk = func(n *LayoutNode) {
		if n == nil {
			return
		}
		if n.Type == LayoutPane {
			out = append(out, n.TabIDs...)
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

// FindPaneByTab locates the leaf Pane node containing tabID within root.
func FindPaneByTab(root *LayoutNode, tabID string) *LayoutNode {
	if root == nil || tabID == "" {
		return nil
	}
	if root.Type == LayoutPane {
		for _, id := range root.TabIDs {
			if id == tabID {
				return root
			}
		}
		return nil
	}
	for _, c := range root.Children {
		if found := FindPaneByTab(c, tabID); found != nil {
			return found
		}
	}
	return nil
}

// FindPaneByID locates a leaf Pane node by its internal pane_<ULID> ID.
func FindPaneByID(root *LayoutNode, paneID string) *LayoutNode {
	if root == nil || paneID == "" {
		return nil
	}
	if root.Type == LayoutPane {
		if root.ID == paneID {
			return root
		}
		return nil
	}
	for _, c := range root.Children {
		if found := FindPaneByID(c, paneID); found != nil {
			return found
		}
	}
	return nil
}

// IsSoloPage reports whether page contains exactly one Tab in a single Pane.
func IsSoloPage(page Page) bool {
	if page.Layout == nil || page.Layout.Type != LayoutPane {
		return false
	}
	return len(page.Layout.TabIDs) == 1
}

// DeriveSelection computes the host-scoped WorkspaceSelection for doc.
func DeriveSelection(doc WorkspaceDoc) WorkspaceSelection {
	sel := WorkspaceSelection{
		SelectedPageID: doc.SelectedPageID,
		VisibleTabIDs:  []string{},
	}
	if doc.SelectedPageID == "" {
		return sel
	}
	page, ok := doc.Pages[doc.SelectedPageID]
	if !ok || page.Layout == nil {
		return sel
	}
	sel.VisibleTabIDs = VisibleTabIDs(page.Layout)
	if page.FocusedTabID != "" {
		sel.FocusedTabID = page.FocusedTabID
	} else if p := FindPaneByID(page.Layout, page.FocusedPaneID); p != nil {
		sel.FocusedTabID = p.ActiveTabID
	} else if tl := TopLeftPane(page.Layout); tl != nil {
		sel.FocusedTabID = tl.ActiveTabID
	}
	return sel
}

// ValidateNewTabSpec validates a Tab creation specification against the closed
// TabKind set and kind-specific invariants.
func ValidateNewTabSpec(spec NewTabSpec) error {
	if _, err := ParseTabKind(string(spec.Kind)); err != nil {
		return err
	}
	if err := validateTabKindPayload(spec.Kind, spec.Terminal, spec.Webview, spec.Plan, spec.Settings); err != nil {
		return err
	}
	for _, tag := range spec.Tags {
		if err := ValidateTag(tag); err != nil {
			return err
		}
	}
	if spec.PlanKey != "" {
		if err := ValidatePlanKey(spec.PlanKey); err != nil {
			return err
		}
	}
	if spec.PlanIssue != "" {
		if err := ValidateIssueKey(spec.PlanIssue); err != nil {
			return err
		}
	}
	return nil
}

func validateWebviewURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return fmt.Errorf("%w: webview url %q must be a valid http(s) URL or same-origin /path", ErrValidation, raw)
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("%w: webview url %q contains control or whitespace characters", ErrValidation, raw)
		}
	}
	if strings.HasPrefix(raw, "/") {
		if strings.HasPrefix(raw, "//") {
			return fmt.Errorf("%w: webview url %q must not be protocol-relative", ErrValidation, raw)
		}
		if _, err := url.Parse(raw); err != nil {
			return fmt.Errorf("%w: webview url %q is invalid: %v", ErrValidation, raw, err)
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w: webview url %q must be a valid http(s) URL or same-origin /path", ErrValidation, raw)
	}
	return nil
}

func validateTabKindPayload(
	kind TabKind,
	term *TerminalTabSpec,
	web *WebviewTabSpec,
	plan *PlanTabSpec,
	settings *SettingsTabSpec,
) error {
	//exhaustive:enforce
	switch kind {
	case TabTerminal:
		if web != nil || plan != nil || settings != nil {
			return fmt.Errorf("%w: terminal tab must not set webview, plan, or settings spec", ErrValidation)
		}
		return nil
	case TabWebview:
		if term != nil || plan != nil || settings != nil {
			return fmt.Errorf("%w: webview tab must not set terminal, plan, or settings spec", ErrValidation)
		}
		if web == nil || strings.TrimSpace(web.URL) == "" {
			return fmt.Errorf("%w: webview tab requires a non-empty url", ErrValidation)
		}
		if err := validateWebviewURL(web.URL); err != nil {
			return err
		}
		return nil
	case TabPlan:
		if term != nil || web != nil || settings != nil {
			return fmt.Errorf("%w: plan tab must not set terminal, webview, or settings spec", ErrValidation)
		}
		if plan == nil || strings.TrimSpace(plan.ProjectRef) == "" {
			return fmt.Errorf("%w: plan tab requires project_ref", ErrValidation)
		}
		if err := ValidatePlanProjectRef(plan.ProjectRef); err != nil {
			return err
		}
		if plan.Viewport != nil {
			if plan.Viewport.Mode != "" {
				if _, err := ParsePlanViewportMode(string(plan.Viewport.Mode)); err != nil {
					return err
				}
			}
			if plan.Viewport.Zoom < 0 || math.IsNaN(plan.Viewport.Zoom) || math.IsInf(plan.Viewport.Zoom, 0) {
				return fmt.Errorf("%w: plan viewport zoom must be finite and non-negative", ErrValidation)
			}
		}
		return nil
	case TabSettings:
		if term != nil || web != nil || plan != nil {
			return fmt.Errorf("%w: settings tab must not set terminal, webview, or plan spec", ErrValidation)
		}
		return nil
	}
	return fmt.Errorf("%w: unknown tab kind %q", ErrInvalidEnum, kind)
}

// ValidateTab validates a durable Tab record, including its IDs, kind payload,
// and optional server-formatted canonical URL.
func ValidateTab(tab Tab, registeredOrigin string) error {
	if err := ValidateTabID(tab.ID); err != nil {
		return err
	}
	if err := ValidatePageID(tab.PageID); err != nil {
		return err
	}
	if _, err := ParseTabKind(string(tab.Kind)); err != nil {
		return err
	}
	if err := validateTabKindPayload(tab.Kind, tab.Terminal, tab.Webview, tab.Plan, tab.Settings); err != nil {
		return err
	}
	if tab.CanonicalURL != "" {
		origin, parsedID, err := ParseCanonicalTabURL(tab.CanonicalURL)
		if err != nil {
			return err
		}
		if parsedID != tab.ID {
			return fmt.Errorf("%w: canonical_url tab_id %q does not match tab.id %q", ErrValidation, parsedID, tab.ID)
		}
		if registeredOrigin != "" {
			normOrigin, oerr := ValidateHTTPSFQDNOrigin(registeredOrigin)
			if oerr != nil {
				return oerr
			}
			if origin != normOrigin {
				return fmt.Errorf("%w: canonical_url origin %q does not match host origin %q", ErrValidation, origin, normOrigin)
			}
		}
	}
	for _, tag := range tab.Tags {
		if err := ValidateTag(tag); err != nil {
			return err
		}
	}
	if tab.PlanKey != "" {
		if err := ValidatePlanKey(tab.PlanKey); err != nil {
			return err
		}
	}
	if tab.PlanIssue != "" {
		if err := ValidateIssueKey(tab.PlanIssue); err != nil {
			return err
		}
	}
	return nil
}

// ValidatePlacement validates a TabPlacement request struct.
func ValidatePlacement(p TabPlacement) error {
	if _, err := ParseTabPlacementMode(string(p.Mode)); err != nil {
		return err
	}
	if p.Index != nil && *p.Index < 0 {
		return fmt.Errorf("%w: placement index %d must be >= 0", ErrValidation, *p.Index)
	}
	//exhaustive:enforce
	switch p.Mode {
	case PlacementSolo:
		if p.PageID != "" || p.AnchorTabID != "" {
			return fmt.Errorf("%w: solo placement must not specify page_id or anchor_tab_id", ErrValidation)
		}
	case PlacementTopLeft:
		if err := ValidatePageID(p.PageID); err != nil {
			return fmt.Errorf("%w: top_left placement requires valid page_id: %v", ErrValidation, err)
		}
		if p.AnchorTabID != "" {
			return fmt.Errorf("%w: top_left placement must not specify anchor_tab_id", ErrValidation)
		}
	case PlacementFocused:
		if p.PageID != "" {
			if err := ValidatePageID(p.PageID); err != nil {
				return fmt.Errorf("%w: focused placement has invalid page_id: %v", ErrValidation, err)
			}
		}
		if p.AnchorTabID != "" {
			return fmt.Errorf("%w: focused placement must not specify anchor_tab_id", ErrValidation)
		}
	case PlacementTabPane:
		if err := ValidateTabID(p.AnchorTabID); err != nil {
			return fmt.Errorf("%w: tab_pane placement requires valid anchor_tab_id: %v", ErrValidation, err)
		}
	}
	return nil
}

// ValidateMoveTarget validates a TabMoveTarget request struct.
func ValidateMoveTarget(t TabMoveTarget) error {
	if _, err := ParseTabMoveMode(string(t.Mode)); err != nil {
		return err
	}
	if t.Index != nil && *t.Index < 0 {
		return fmt.Errorf("%w: move index %d must be >= 0", ErrValidation, *t.Index)
	}
	if t.Ratio != nil {
		r := *t.Ratio
		if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 || r >= 1 {
			return fmt.Errorf("%w: split ratio %v must be in (0, 1)", ErrValidation, r)
		}
	}
	//exhaustive:enforce
	switch t.Mode {
	case MoveNewPage:
		if t.TargetPageID != "" || t.TargetTabID != "" {
			return fmt.Errorf("%w: new_page move must not specify target_page_id or target_tab_id", ErrValidation)
		}
	case MovePageTopLeft:
		if err := ValidatePageID(t.TargetPageID); err != nil {
			return fmt.Errorf("%w: page_top_left move requires valid target_page_id: %v", ErrValidation, err)
		}
		if t.TargetTabID != "" {
			return fmt.Errorf("%w: page_top_left move must not specify target_tab_id", ErrValidation)
		}
	case MoveTabPane:
		if err := ValidateTabID(t.TargetTabID); err != nil {
			return fmt.Errorf("%w: tab_pane move requires valid target_tab_id: %v", ErrValidation, err)
		}
	case MoveSplitTab:
		if err := ValidateTabID(t.TargetTabID); err != nil {
			return fmt.Errorf("%w: split_tab move requires valid target_tab_id: %v", ErrValidation, err)
		}
		if _, err := ParseSplitDir(string(t.Dir)); err != nil {
			return fmt.Errorf("%w: split_tab move requires valid dir: %v", ErrValidation, err)
		}
		if t.Side != "" {
			if _, err := ParseSplitSide(string(t.Side)); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateLayoutTree verifies structural invariants of a Page layout tree:
//   - Split nodes have valid dir, >= 2 non-nil children, and matching positive finite weights.
//   - Pane nodes have valid unique internal pane_<ULID> IDs, >= 1 unique valid tab_<12> IDs,
//     and an active_tab_id present in tab_ids.
//
// Returns the set of pane IDs and tab IDs referenced by root.
func ValidateLayoutTree(root *LayoutNode) (paneIDs map[string]struct{}, tabIDs map[string]struct{}, err error) {
	if root == nil {
		return nil, nil, fmt.Errorf("%w: layout root cannot be nil", ErrLayoutInvalid)
	}
	paneIDs = make(map[string]struct{})
	tabIDs = make(map[string]struct{})

	var walk func(n *LayoutNode) error
	walk = func(n *LayoutNode) error {
		if n == nil {
			return fmt.Errorf("%w: nil child node", ErrLayoutInvalid)
		}
		if _, perr := ParseLayoutNodeType(string(n.Type)); perr != nil {
			return fmt.Errorf("%w: %v", ErrLayoutInvalid, perr)
		}
		//exhaustive:enforce
		switch n.Type {
		case LayoutSplit:
			if _, derr := ParseSplitDir(string(n.Dir)); derr != nil {
				return fmt.Errorf("%w: %v", ErrLayoutInvalid, derr)
			}
			if len(n.Children) < 2 {
				return fmt.Errorf("%w: split node requires at least 2 children, got %d", ErrLayoutInvalid, len(n.Children))
			}
			if len(n.Weights) != len(n.Children) {
				return fmt.Errorf("%w: split weights len %d != children len %d", ErrLayoutInvalid, len(n.Weights), len(n.Children))
			}
			for i, w := range n.Weights {
				if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
					return fmt.Errorf("%w: split weight[%d] = %v must be positive finite", ErrLayoutInvalid, i, w)
				}
			}
			for _, child := range n.Children {
				if cerr := walk(child); cerr != nil {
					return cerr
				}
			}
		case LayoutPane:
			if err := ValidatePaneID(n.ID); err != nil {
				return fmt.Errorf("%w: %v", ErrLayoutInvalid, err)
			}
			if _, dup := paneIDs[n.ID]; dup {
				return fmt.Errorf("%w: duplicate pane id %q", ErrLayoutInvalid, n.ID)
			}
			paneIDs[n.ID] = struct{}{}
			if len(n.TabIDs) == 0 {
				return fmt.Errorf("%w: pane %q must contain at least one tab", ErrLayoutInvalid, n.ID)
			}
			activeFound := false
			for _, tid := range n.TabIDs {
				if err := ValidateTabID(tid); err != nil {
					return fmt.Errorf("%w: pane %q has invalid tab id: %v", ErrLayoutInvalid, n.ID, err)
				}
				if _, dup := tabIDs[tid]; dup {
					return fmt.Errorf("%w: duplicate tab id %q in layout", ErrLayoutInvalid, tid)
				}
				tabIDs[tid] = struct{}{}
				if tid == n.ActiveTabID {
					activeFound = true
				}
			}
			if !activeFound {
				return fmt.Errorf("%w: pane %q active_tab_id %q is not in tab_ids", ErrLayoutInvalid, n.ID, n.ActiveTabID)
			}
		}
		return nil
	}

	if err := walk(root); err != nil {
		return nil, nil, err
	}
	return paneIDs, tabIDs, nil
}

// ValidatePlanBinding validates one host PlanBinding entry.
func ValidatePlanBinding(b PlanBinding) error {
	org, proj, err := ParsePlanKey(b.PlanKey)
	if err != nil {
		return err
	}
	if b.OrgSlug != org {
		return fmt.Errorf("%w: plan_binding org_slug %q != %q from plan_key", ErrValidation, b.OrgSlug, org)
	}
	if b.ProjectSlug != proj {
		return fmt.Errorf("%w: plan_binding project_slug %q != %q from plan_key", ErrValidation, b.ProjectSlug, proj)
	}
	if b.OperatorTabID != "" {
		if err := ValidateTabID(b.OperatorTabID); err != nil {
			return fmt.Errorf("%w: invalid operator_tab_id: %v", ErrValidation, err)
		}
	}
	return nil
}

// ValidatePlanIssueLink validates one plan-scoped PlanIssueLink entry.
func ValidatePlanIssueLink(l PlanIssueLink) error {
	if err := ValidatePlanKey(l.PlanKey); err != nil {
		return err
	}
	if err := ValidateIssueKey(l.IssueKey); err != nil {
		return err
	}
	if err := ValidateTabID(l.TabID); err != nil {
		return err
	}
	return nil
}

// ValidateWorkspaceDoc validates full cross-entity consistency of a WorkspaceDoc.
func ValidateWorkspaceDoc(doc WorkspaceDoc) error {
	if doc.SchemaVersion != SchemaVersionCurrent {
		return fmt.Errorf("%w: schema_version %d != %d", ErrValidation, doc.SchemaVersion, SchemaVersionCurrent)
	}
	if err := ValidateHostID(doc.HostID); err != nil {
		return err
	}
	if doc.Rev < 1 {
		return fmt.Errorf("%w: rev %d must be >= 1", ErrValidation, doc.Rev)
	}
	if doc.CanonicalOrigin != "" {
		norm, err := ValidateHTTPSFQDNOrigin(doc.CanonicalOrigin)
		if err != nil {
			return err
		}
		if doc.CanonicalOrigin != norm {
			return fmt.Errorf("%w: canonical_origin %q must be normalized as %q", ErrValidation, doc.CanonicalOrigin, norm)
		}
	}

	if len(doc.PageOrder) != len(doc.Pages) {
		return fmt.Errorf("%w: page_order len %d != pages len %d", ErrValidation, len(doc.PageOrder), len(doc.Pages))
	}
	seenPages := make(map[string]struct{}, len(doc.PageOrder))
	seenTabsAcrossPages := make(map[string]string, len(doc.Tabs))
	seenPanesAcrossPages := make(map[string]struct{})

	for _, pgID := range doc.PageOrder {
		if err := ValidatePageID(pgID); err != nil {
			return err
		}
		if _, dup := seenPages[pgID]; dup {
			return fmt.Errorf("%w: duplicate page_id %q in page_order", ErrValidation, pgID)
		}
		seenPages[pgID] = struct{}{}
		pg, ok := doc.Pages[pgID]
		if !ok {
			return fmt.Errorf("%w: page_order references missing page %q", ErrValidation, pgID)
		}
		if pg.ID != pgID {
			return fmt.Errorf("%w: page map key %q != page.id %q", ErrValidation, pgID, pg.ID)
		}
		paneIDs, tabIDs, err := ValidateLayoutTree(pg.Layout)
		if err != nil {
			return fmt.Errorf("page %s: %w", pgID, err)
		}
		for paneID := range paneIDs {
			if _, dup := seenPanesAcrossPages[paneID]; dup {
				return fmt.Errorf("%w: duplicate pane_id %q across pages", ErrLayoutInvalid, paneID)
			}
			seenPanesAcrossPages[paneID] = struct{}{}
		}
		for tabID := range tabIDs {
			if prevPg, dup := seenTabsAcrossPages[tabID]; dup {
				return fmt.Errorf("%w: tab %q appears in both pages %q and %q", ErrLayoutInvalid, tabID, prevPg, pgID)
			}
			seenTabsAcrossPages[tabID] = pgID
		}
		if pg.FocusedPaneID != "" {
			fp := FindPaneByID(pg.Layout, pg.FocusedPaneID)
			if fp == nil {
				return fmt.Errorf("%w: page %q focused_pane_id %q not in layout", ErrLayoutInvalid, pgID, pg.FocusedPaneID)
			}
			if pg.FocusedTabID != "" && pg.FocusedTabID != fp.ActiveTabID {
				return fmt.Errorf("%w: page %q focused_tab_id %q != focused pane active_tab_id %q", ErrLayoutInvalid, pgID, pg.FocusedTabID, fp.ActiveTabID)
			}
		} else if pg.FocusedTabID != "" {
			if _, ok := tabIDs[pg.FocusedTabID]; !ok {
				return fmt.Errorf("%w: page %q focused_tab_id %q not in layout", ErrLayoutInvalid, pgID, pg.FocusedTabID)
			}
		}
	}

	if doc.SelectedPageID != "" {
		if _, ok := doc.Pages[doc.SelectedPageID]; !ok {
			return fmt.Errorf("%w: selected_page_id %q not found in pages", ErrValidation, doc.SelectedPageID)
		}
	} else if len(doc.PageOrder) > 0 {
		return fmt.Errorf("%w: selected_page_id must be set when pages exist", ErrValidation)
	}

	if len(seenTabsAcrossPages) != len(doc.Tabs) {
		return fmt.Errorf("%w: layout references %d tabs but workspace.tabs has %d", ErrValidation, len(seenTabsAcrossPages), len(doc.Tabs))
	}
	for tabID, tab := range doc.Tabs {
		if tab.ID != tabID {
			return fmt.Errorf("%w: tabs map key %q != tab.id %q", ErrValidation, tabID, tab.ID)
		}
		if err := ValidateTab(tab, doc.CanonicalOrigin); err != nil {
			return err
		}
		ownerPage, ok := seenTabsAcrossPages[tabID]
		if !ok {
			return fmt.Errorf("%w: tab %q is not placed in any page layout", ErrValidation, tabID)
		}
		if tab.PageID != ownerPage {
			return fmt.Errorf("%w: tab %q page_id %q != layout owner %q", ErrValidation, tabID, tab.PageID, ownerPage)
		}
	}

	if doc.HostOperatorTabID != "" {
		if err := ValidateTabID(doc.HostOperatorTabID); err != nil {
			return fmt.Errorf("%w: invalid host_operator_tab_id: %v", ErrValidation, err)
		}
		tab, ok := doc.Tabs[doc.HostOperatorTabID]
		if !ok {
			return fmt.Errorf("%w: host_operator_tab_id %q does not exist on host", ErrValidation, doc.HostOperatorTabID)
		}
		if tab.Kind != TabTerminal {
			return fmt.Errorf("%w: host_operator_tab_id %q must be terminal tab, got %s", ErrValidation, doc.HostOperatorTabID, tab.Kind)
		}
	}

	seenPlans := make(map[string]struct{}, len(doc.PlanBindings))
	for _, binding := range doc.PlanBindings {
		if err := ValidatePlanBinding(binding); err != nil {
			return err
		}
		if _, dup := seenPlans[binding.PlanKey]; dup {
			return fmt.Errorf("%w: duplicate plan_binding %q", ErrValidation, binding.PlanKey)
		}
		seenPlans[binding.PlanKey] = struct{}{}
		if binding.OperatorTabID != "" {
			tab, ok := doc.Tabs[binding.OperatorTabID]
			if !ok {
				return fmt.Errorf("%w: plan_binding %q operator_tab_id %q does not exist on host", ErrValidation, binding.PlanKey, binding.OperatorTabID)
			}
			if tab.Kind != TabTerminal {
				return fmt.Errorf("%w: plan_binding %q operator_tab_id %q must be terminal tab, got %s", ErrValidation, binding.PlanKey, binding.OperatorTabID, tab.Kind)
			}
		}
	}

	return nil
}
