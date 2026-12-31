package gridv2

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
)

const (
	// DefaultMaxIDReservationAttempts is the default collision retry ceiling
	// for AllocateID before failing with ErrIDReservationExhausted.
	DefaultMaxIDReservationAttempts = 16
)

var (
	// ErrIDCollision is returned by IDReserver.ReserveIDTx when the candidate
	// public ID is already reserved (either active or durably retired).
	ErrIDCollision = errors.New("gridv2: public id collision")

	// ErrIDReservationExhausted is returned when AllocateID exceeds its
	// configured collision retry budget without reserving a unique ID.
	ErrIDReservationExhausted = errors.New("gridv2: id reservation retries exhausted")
)

// SQLTx is the minimal transactional SQL executor satisfied by *sql.Tx.
// Publishing this narrow boundary lets the layout/store PR (SHL-204) and the
// multi-plan bindings PR (SHL-203) share one atomic SQLite transaction without
// importing each other's packages, and lets unit tests inject lightweight mocks.
type SQLTx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Compile-time assertion that *sql.Tx satisfies SQLTx.
var _ SQLTx = (*sql.Tx)(nil)

// IDReserver atomically claims a freshly generated public ID inside an open
// transaction. Implementations MUST check both active and retired IDs and
// return ErrIDCollision (exact or wrapped) whenever id is unavailable so a
// stale link can never resolve to a newly created entity.
type IDReserver interface {
	ReserveIDTx(ctx context.Context, tx SQLTx, kind PublicIDKind, id string) error
}

// IDReserverFunc adapts a function to IDReserver.
type IDReserverFunc func(ctx context.Context, tx SQLTx, kind PublicIDKind, id string) error

// ReserveIDTx implements IDReserver.
func (f IDReserverFunc) ReserveIDTx(ctx context.Context, tx SQLTx, kind PublicIDKind, id string) error {
	return f(ctx, tx, kind, id)
}

// IDRetirer durably retires a public ID inside an open transaction so it stays
// permanently unavailable for reuse after close/deletion.
type IDRetirer interface {
	RetireIDTx(ctx context.Context, tx SQLTx, kind PublicIDKind, id string) error
}

// IDRegistry combines transactional reservation and durable retirement.
type IDRegistry interface {
	IDReserver
	IDRetirer
}

// TabBindingCleanupResult reports the plan and host operator references cleared
// atomically when a Tab is closed.
type TabBindingCleanupResult struct {
	ClearedHostOperator     bool     `json:"cleared_host_operator,omitempty"`
	ClearedOperatorPlanKeys []string `json:"cleared_operator_plan_keys,omitempty"`
	DeletedIssueLinks       int      `json:"deleted_issue_links,omitempty"`
}

// TabBindingCleaner removes plan binding references (plan_bindings.operator_tab_id
// and plan_issue_links rows) for a closing Tab inside the caller's open SQLite
// transaction. Clearing affects only the closed Tab; the plan binding itself
// and sibling Tabs remain intact.
//
// Ownership:
//   - SHL-203 implements TabBindingCleaner against plan_bindings / plan_issue_links.
//   - SHL-204 invokes TabBindingCleaner inside the Tab/Page close transaction.
//   - SHL-206 wires them together at gridd startup.
type TabBindingCleaner interface {
	CleanupTabBindingsTx(ctx context.Context, tx SQLTx, tabID string) (TabBindingCleanupResult, error)
}

// TabBindingCleanerFunc adapts a function to TabBindingCleaner.
type TabBindingCleanerFunc func(ctx context.Context, tx SQLTx, tabID string) (TabBindingCleanupResult, error)

// CleanupTabBindingsTx implements TabBindingCleaner.
func (f TabBindingCleanerFunc) CleanupTabBindingsTx(ctx context.Context, tx SQLTx, tabID string) (TabBindingCleanupResult, error) {
	return f(ctx, tx, tabID)
}

// NopTabBindingCleaner is a no-op TabBindingCleaner for isolated layout tests.
var NopTabBindingCleaner TabBindingCleaner = TabBindingCleanerFunc(
	func(_ context.Context, _ SQLTx, tabID string) (TabBindingCleanupResult, error) {
		if err := ValidateTabID(tabID); err != nil {
			return TabBindingCleanupResult{}, err
		}
		return TabBindingCleanupResult{}, nil
	},
)

// SchemaInitializer applies a module's DDL inside an open SQLite transaction
// during fresh schema v3 initialization (implemented by SHL-203 for plan tables
// and invoked by SHL-206 at startup).
type SchemaInitializer interface {
	InitSchemaTx(ctx context.Context, tx SQLTx) error
}

// SchemaInitializerFunc adapts a function to SchemaInitializer.
type SchemaInitializerFunc func(ctx context.Context, tx SQLTx) error

// InitSchemaTx implements SchemaInitializer.
func (f SchemaInitializerFunc) InitSchemaTx(ctx context.Context, tx SQLTx) error {
	return f(ctx, tx)
}

// IDGenerator produces candidate public IDs for AllocateID.
type IDGenerator func(kind PublicIDKind) (string, error)

type allocateConfig struct {
	generator   IDGenerator
	randReader  io.Reader
	maxAttempts int
}

// AllocateOption configures AllocateID.
type AllocateOption func(*allocateConfig)

// WithIDGenerator overrides the candidate ID generator (primarily for deterministic
// collision-retry tests).
func WithIDGenerator(fn IDGenerator) AllocateOption {
	return func(c *allocateConfig) {
		c.generator = fn
	}
}

// WithRandReader overrides the entropy source used by the default ID generator.
func WithRandReader(r io.Reader) AllocateOption {
	return func(c *allocateConfig) {
		c.randReader = r
	}
}

// WithMaxAttempts overrides the collision retry ceiling (must be >= 1).
func WithMaxAttempts(n int) AllocateOption {
	return func(c *allocateConfig) {
		c.maxAttempts = n
	}
}

// AllocateID generates a candidate public ID for kind, validates it, and reserves
// it through reserver within tx. On ErrIDCollision it retries up to maxAttempts
// (default DefaultMaxIDReservationAttempts). Non-collision errors, invalid
// generated IDs, and context cancellation abort immediately without retrying.
func AllocateID(
	ctx context.Context,
	tx SQLTx,
	kind PublicIDKind,
	reserver IDReserver,
	opts ...AllocateOption,
) (string, error) {
	if _, err := kind.Prefix(); err != nil {
		return "", err
	}
	if reserver == nil {
		return "", errors.New("gridv2: nil IDReserver")
	}
	cfg := allocateConfig{
		maxAttempts: DefaultMaxIDReservationAttempts,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.maxAttempts < 1 {
		return "", fmt.Errorf("gridv2: invalid maxAttempts %d (must be >= 1)", cfg.maxAttempts)
	}
	gen := cfg.generator
	if gen == nil {
		gen = func(k PublicIDKind) (string, error) {
			return NewPublicIDWithReader(k, cfg.randReader)
		}
	}

	for attempt := 1; attempt <= cfg.maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate, err := gen(kind)
		if err != nil {
			return "", fmt.Errorf("gridv2: generate %s id: %w", kind, err)
		}
		if err := ValidatePublicID(kind, candidate); err != nil {
			return "", fmt.Errorf("gridv2: generated invalid %s id: %w", kind, err)
		}
		err = reserver.ReserveIDTx(ctx, tx, kind, candidate)
		if err == nil {
			return candidate, nil
		}
		if errors.Is(err, ErrIDCollision) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("%w: failed to reserve %s id after %d attempts", ErrIDReservationExhausted, kind, cfg.maxAttempts)
}
