// Package gridpages implements Grid Pages schema v3 durable storage,
// atomic Page/Pane/Tab layout transactions, public ID reservation and durable
// retirement, single host gmuxd terminal lifecycle, and live reconciliation.
//
// Plan tables (plan_bindings, plan_issue_links) and their queries are owned by
// the multi-plan bindings module (SHL-203) and plug into Store via the narrow
// gridv2.SchemaInitializer, gridv2.TabBindingCleaner, and PlanBindingsReader
// transaction boundaries.
package gridpages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"grid/internal/gridv2"
)

const (
	// SchemaVersion is the Grid Pages SQLite state.db schema version (3).
	SchemaVersion = gridv2.SchemaVersionCurrent

	// IdempotencyRingCap bounds committed op_id receipts retained in state.db.
	IdempotencyRingCap = 256

	dirMode  = 0o700
	fileMode = 0o600

	sqliteTimeout            = 5 * time.Second
	walCheckpointEveryWrites = 64
	walAutoCheckpointPages   = 1000
	busyTimeoutMs            = 5000
)

// schemaV3DDL creates the core schema v3 tables owned by SHL-204.
// Plan tables (plan_bindings, plan_issue_links) are initialized via
// StoreOptions.SchemaInitializers inside the same fresh-init transaction.
var schemaV3DDL = []string{
	`CREATE TABLE IF NOT EXISTS meta (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS id_registry (
		id         TEXT PRIMARY KEY,
		kind       TEXT NOT NULL CHECK (kind IN ('host', 'page', 'tab')),
		state      TEXT NOT NULL CHECK (state IN ('active', 'retired')),
		created_at TEXT NOT NULL,
		retired_at TEXT NOT NULL DEFAULT ''
	);`,
	`CREATE INDEX IF NOT EXISTS idx_id_registry_kind_state
		ON id_registry(kind, state);`,
	`CREATE TABLE IF NOT EXISTS workspace (
		id                   INTEGER PRIMARY KEY CHECK (id = 1),
		host_id              TEXT    NOT NULL UNIQUE REFERENCES id_registry(id),
		schema_version       INTEGER NOT NULL DEFAULT 3 CHECK (schema_version = 3),
		rev                  INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
		updated_at           TEXT    NOT NULL,
		name                 TEXT    NOT NULL DEFAULT '',
		canonical_origin     TEXT    NOT NULL DEFAULT '',
		default_cwd          TEXT    NOT NULL DEFAULT '',
		agent_preset         TEXT    NOT NULL DEFAULT '',
		operator_root        TEXT    NOT NULL DEFAULT '',
		host_operator_tab_id TEXT    NOT NULL DEFAULT '',
		selected_page_id     TEXT    NOT NULL DEFAULT '',
		page_order_json      TEXT    NOT NULL DEFAULT '[]'
	);`,
	`CREATE TABLE IF NOT EXISTS pages (
		id              TEXT PRIMARY KEY REFERENCES id_registry(id),
		title           TEXT NOT NULL DEFAULT '',
		focused_pane_id TEXT NOT NULL DEFAULT '',
		focused_tab_id  TEXT NOT NULL DEFAULT '',
		layout_json     TEXT NOT NULL,
		created_at      TEXT NOT NULL,
		updated_at      TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS tabs (
		id               TEXT    PRIMARY KEY REFERENCES id_registry(id),
		page_id          TEXT    NOT NULL REFERENCES pages(id),
		kind             TEXT    NOT NULL CHECK (kind IN ('terminal', 'webview', 'plan', 'settings')),
		title            TEXT    NOT NULL DEFAULT '',
		spec_json        TEXT    NOT NULL DEFAULT '{}',
		terminal_id      INTEGER NOT NULL DEFAULT 0 CHECK (terminal_id >= 0),
		last_incarnation INTEGER NOT NULL DEFAULT 0 CHECK (last_incarnation >= 0),
		created_at       TEXT    NOT NULL,
		updated_at       TEXT    NOT NULL
	);`,
	`CREATE INDEX IF NOT EXISTS idx_tabs_page_id
		ON tabs(page_id);`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_tabs_terminal_id
		ON tabs(terminal_id) WHERE terminal_id != 0;`,
	`CREATE TABLE IF NOT EXISTS idempotency (
		seq         INTEGER PRIMARY KEY AUTOINCREMENT,
		op_id       TEXT    NOT NULL UNIQUE,
		digest      TEXT    NOT NULL,
		rev         INTEGER NOT NULL CHECK (rev >= 1),
		result_json TEXT    NOT NULL,
		created_at  TEXT    NOT NULL
	);`,
	`CREATE INDEX IF NOT EXISTS idx_idempotency_seq
		ON idempotency(seq DESC);`,
}

// PlanBindingsReader reads durable host plan bindings inside an open SQLite
// transaction so WorkspaceDoc.PlanBindings stays snapshot-consistent without
// gridpages owning plan tables.
type PlanBindingsReader interface {
	ListPlanBindingsTx(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error)
}

// PlanBindingsReaderFunc adapts a function to PlanBindingsReader.
type PlanBindingsReaderFunc func(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error)

// ListPlanBindingsTx implements PlanBindingsReader.
func (f PlanBindingsReaderFunc) ListPlanBindingsTx(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error) {
	return f(ctx, tx)
}

// StoreOptions configures a schema v3 Store.
type StoreOptions struct {
	// DefaultName is used when initializing a fresh singleton host Workspace.
	DefaultName string
	// CanonicalOrigin is an optional validated HTTPS FQDN origin for canonical Tab URLs.
	CanonicalOrigin string
	// DefaultCwd is an optional default working directory for fresh Workspace init.
	DefaultCwd string
	// BindingCleaner is invoked atomically inside CloseTab and ClosePage SQLite
	// transactions before deleting and retiring closed Tabs. Defaults to
	// gridv2.NopTabBindingCleaner when nil.
	BindingCleaner gridv2.TabBindingCleaner
	// SchemaInitializers run inside the same fresh schema v3 initialization
	// transaction (e.g., SHL-203 plan tables wired by SHL-206).
	SchemaInitializers []gridv2.SchemaInitializer
	// PlanBindingsReader optionally populates WorkspaceDoc.PlanBindings inside
	// read and mutation transactions.
	PlanBindingsReader PlanBindingsReader
	// IDGenerator optionally overrides random public ID generation (primarily for
	// deterministic collision-retry tests).
	IDGenerator gridv2.IDGenerator
	// RandReader optionally overrides crypto/rand entropy for ID generation.
	RandReader io.Reader
	// MaxIDReservationAttempts overrides gridv2.DefaultMaxIDReservationAttempts when > 0.
	MaxIDReservationAttempts int
	// Now optionally overrides the wall clock (UTC timestamps).
	Now func() time.Time
}

// TerminalBinding holds the server-private gmuxd terminal binding for one
// terminal Tab. These identifiers are stored in private SQLite columns and
// never appear in public API v2 wire JSON.
type TerminalBinding struct {
	TabID           string
	Kind            gridv2.TabKind
	TerminalID      uint64
	LastIncarnation uint64
	BindingCleanup  *gridv2.TabBindingCleanupResult
}

// storedTabSpec is the JSON blob persisted in tabs.spec_json. It contains only
// public Tab metadata and spawn descriptors; private terminal_id and
// last_incarnation live in dedicated columns on the tabs table.
type storedTabSpec struct {
	Terminal    *gridv2.TerminalTabSpec `json:"terminal,omitempty"`
	Webview     *gridv2.WebviewTabSpec  `json:"webview,omitempty"`
	Plan        *gridv2.PlanTabSpec     `json:"plan,omitempty"`
	Settings    *gridv2.SettingsTabSpec `json:"settings,omitempty"`
	Tags        []string                `json:"tags,omitempty"`
	Color       string                  `json:"color,omitempty"`
	Marker      string                  `json:"marker,omitempty"`
	Flair       string                  `json:"flair,omitempty"`
	Note        *gridv2.TabNote         `json:"note,omitempty"`
	Role        string                  `json:"role,omitempty"`
	Owner       string                  `json:"owner,omitempty"`
	AgentPreset string                  `json:"agent_preset,omitempty"`
	PlanKey     string                  `json:"plan_key,omitempty"`
	PlanIssue   string                  `json:"plan_issue,omitempty"`
}

// OpSpec identifies an idempotent mutation key and its canonical payload digest.
type OpSpec struct {
	OpID   string
	Digest string
}

// DigestOperation computes a deterministic SHA-256 hex digest covering the
// operation name, target entity ID (if any), and request payload.
func DigestOperation(opName, targetID string, payload any) (string, error) {
	envelope := struct {
		Op      string `json:"op"`
		Target  string `json:"target,omitempty"`
		Payload any    `json:"payload"`
	}{
		Op:      opName,
		Target:  targetID,
		Payload: payload,
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return "", fmt.Errorf("gridpages: digest %s: %w", opName, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
