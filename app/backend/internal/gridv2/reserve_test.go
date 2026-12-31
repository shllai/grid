package gridv2

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// memoryIDRegistry is a pure in-memory IDRegistry simulating active + durably
// retired public IDs inside a transaction boundary.
type memoryIDRegistry struct {
	mu      sync.Mutex
	active  map[string]PublicIDKind
	retired map[string]PublicIDKind
	calls   int
}

func newMemoryIDRegistry() *memoryIDRegistry {
	return &memoryIDRegistry{
		active:  make(map[string]PublicIDKind),
		retired: make(map[string]PublicIDKind),
	}
}

func (m *memoryIDRegistry) ReserveIDTx(_ context.Context, _ SQLTx, kind PublicIDKind, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if _, ok := m.active[id]; ok {
		return fmt.Errorf("%w: active id %s", ErrIDCollision, id)
	}
	if _, ok := m.retired[id]; ok {
		return fmt.Errorf("%w: retired id %s", ErrIDCollision, id)
	}
	m.active[id] = kind
	return nil
}

func (m *memoryIDRegistry) RetireIDTx(_ context.Context, _ SQLTx, kind PublicIDKind, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, id)
	m.retired[id] = kind
	return nil
}

func TestAllocateID_RetriesCollisionsAndNeverReusesRetiredIDs(t *testing.T) {
	ctx := context.Background()
	reg := newMemoryIDRegistry()

	activeID := "tab_000000000001"
	retiredID := "tab_000000000002"
	freshID := "tab_000000000003"

	if err := reg.ReserveIDTx(ctx, nil, PublicIDTab, activeID); err != nil {
		t.Fatalf("seed active: %v", err)
	}
	if err := reg.ReserveIDTx(ctx, nil, PublicIDTab, retiredID); err != nil {
		t.Fatalf("seed retired: %v", err)
	}
	if err := reg.RetireIDTx(ctx, nil, PublicIDTab, retiredID); err != nil {
		t.Fatalf("retire: %v", err)
	}
	reg.calls = 0

	seq := []string{activeID, retiredID, freshID}
	idx := 0
	got, err := AllocateID(ctx, nil, PublicIDTab, reg, WithIDGenerator(func(k PublicIDKind) (string, error) {
		if k != PublicIDTab {
			t.Fatalf("generator kind = %q, want tab", k)
		}
		id := seq[idx]
		idx++
		return id, nil
	}))
	if err != nil {
		t.Fatalf("AllocateID() error: %v", err)
	}
	if got != freshID {
		t.Fatalf("AllocateID() = %q, want %q", got, freshID)
	}
	if reg.calls != 3 {
		t.Fatalf("ReserveIDTx calls = %d, want 3 (active collision + retired collision + success)", reg.calls)
	}
}

func TestAllocateID_Exhaustion(t *testing.T) {
	ctx := context.Background()
	reg := newMemoryIDRegistry()
	colliding := "pg_3mx8k4qp9w2d"
	if err := reg.ReserveIDTx(ctx, nil, PublicIDPage, colliding); err != nil {
		t.Fatalf("seed: %v", err)
	}
	reg.calls = 0

	_, err := AllocateID(ctx, nil, PublicIDPage, reg,
		WithMaxAttempts(4),
		WithIDGenerator(func(PublicIDKind) (string, error) { return colliding, nil }),
	)
	if !errors.Is(err, ErrIDReservationExhausted) {
		t.Fatalf("err = %v, want ErrIDReservationExhausted", err)
	}
	if reg.calls != 4 {
		t.Fatalf("ReserveIDTx calls = %d, want 4", reg.calls)
	}
}

func TestAllocateID_AbortsOnNonCollisionAndInvalidCandidate(t *testing.T) {
	ctx := context.Background()

	// Non-collision DB error must abort on attempt 1 without retrying.
	boom := errors.New("sqlite busy")
	calls := 0
	_, err := AllocateID(ctx, nil, PublicIDHost, IDReserverFunc(func(_ context.Context, _ SQLTx, _ PublicIDKind, _ string) error {
		calls++
		return boom
	}), WithMaxAttempts(5))
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	// Invalid candidate ID must fail closed before calling ReserveIDTx.
	calls = 0
	_, err = AllocateID(ctx, nil, PublicIDTab, IDReserverFunc(func(_ context.Context, _ SQLTx, _ PublicIDKind, _ string) error {
		calls++
		return nil
	}), WithIDGenerator(func(PublicIDKind) (string, error) {
		return "tab_UPPERCASE123", nil
	}))
	if !errors.Is(err, ErrInvalidID) {
		t.Fatalf("err = %v, want ErrInvalidID", err)
	}
	if calls != 0 {
		t.Fatalf("ReserveIDTx called %d times on invalid candidate, want 0", calls)
	}
}

func TestAllocateID_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := AllocateID(ctx, nil, PublicIDTab, newMemoryIDRegistry())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

type fakeSQLTx struct {
	execs []string
}

func (f *fakeSQLTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	return nil, nil
}

func (f *fakeSQLTx) QueryContext(_ context.Context, _ string, _ ...any) (*sql.Rows, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSQLTx) QueryRowContext(_ context.Context, _ string, _ ...any) *sql.Row {
	return nil
}

func TestTabBindingCleanerAndSchemaInitializer_TxBoundaries(t *testing.T) {
	ctx := context.Background()
	tx := &fakeSQLTx{}

	// NopTabBindingCleaner validates tabID and succeeds with zero changes.
	res, err := NopTabBindingCleaner.CleanupTabBindingsTx(ctx, tx, "tab_7kf3m9x2qp4d")
	if err != nil {
		t.Fatalf("NopTabBindingCleaner valid error: %v", err)
	}
	if len(res.ClearedOperatorPlanKeys) != 0 || res.DeletedIssueLinks != 0 {
		t.Fatalf("unexpected nop result: %+v", res)
	}
	if _, err := NopTabBindingCleaner.CleanupTabBindingsTx(ctx, tx, "bad"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("NopTabBindingCleaner invalid err = %v, want ErrInvalidID", err)
	}

	// Custom transactional cleaner shares the caller's open SQLTx.
	cleaner := TabBindingCleanerFunc(func(ctx context.Context, tx SQLTx, tabID string) (TabBindingCleanupResult, error) {
		if err := ValidateTabID(tabID); err != nil {
			return TabBindingCleanupResult{}, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE plan_bindings SET operator_tab_id = NULL WHERE operator_tab_id = ?", tabID); err != nil {
			return TabBindingCleanupResult{}, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM plan_issue_links WHERE tab_id = ?", tabID); err != nil {
			return TabBindingCleanupResult{}, err
		}
		return TabBindingCleanupResult{
			ClearedOperatorPlanKeys: []string{"shllai:960a9fcf1722"},
			DeletedIssueLinks:       2,
		}, nil
	})
	got, err := cleaner.CleanupTabBindingsTx(ctx, tx, "tab_7kf3m9x2qp4d")
	if err != nil {
		t.Fatalf("custom cleaner error: %v", err)
	}
	if len(got.ClearedOperatorPlanKeys) != 1 || got.DeletedIssueLinks != 2 || len(tx.execs) != 2 {
		t.Fatalf("unexpected cleanup result=%+v execs=%d", got, len(tx.execs))
	}

	// SchemaInitializer runs DDL inside the caller's open SQLTx.
	init := SchemaInitializerFunc(func(ctx context.Context, tx SQLTx) error {
		_, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS plan_bindings (plan_key TEXT PRIMARY KEY)")
		return err
	})
	if err := init.InitSchemaTx(ctx, tx); err != nil {
		t.Fatalf("InitSchemaTx error: %v", err)
	}
	if len(tx.execs) != 3 {
		t.Fatalf("execs = %d, want 3", len(tx.execs))
	}
}
