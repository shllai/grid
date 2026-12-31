package gridpages

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

// NewIntegratedStore constructs a writable schema v3 Store wired with
// SHL-203's plan_bindings/plan_issue_links SchemaInitializer, atomic
// TabBindingCleaner for Tab/Page close cleanup, and PlanBindingsReader so
// WorkspaceDoc.PlanBindings stays snapshot-consistent in one state.db.
func NewIntegratedStore(dir string, opts StoreOptions) *Store {
	if opts.BindingCleaner == nil {
		opts.BindingCleaner = planbindings.TabBindingCleaner
	}
	hasPlanInit := false
	for _, init := range opts.SchemaInitializers {
		if init != nil {
			hasPlanInit = true
			break
		}
	}
	if !hasPlanInit {
		opts.SchemaInitializers = append(opts.SchemaInitializers, planbindings.SchemaInitializer)
	}
	if opts.PlanBindingsReader == nil {
		opts.PlanBindingsReader = PlanBindingsReaderFunc(planbindings.ListBindingsTx)
	}
	return NewStore(dir, opts)
}

// PlanBindingsCoordinator adapts *Store to planbindings.WorkspaceCoordinator
// so multi-plan bindings share the exact same SQLite state.db connection,
// IMMEDIATE write lock, workspace.rev CAS sequence, idempotency receipt table,
// and active/retired Tab ownership registry as Page/Tab layout transactions.
type PlanBindingsCoordinator struct {
	store *Store
}

var (
	_ planbindings.WorkspaceCoordinator = (*PlanBindingsCoordinator)(nil)
	_ planbindings.TabKindChecker       = (*PlanBindingsCoordinator)(nil)
)

// NewPlanBindingsCoordinator constructs a planbindings.WorkspaceCoordinator
// backed by store.
func NewPlanBindingsCoordinator(store *Store) *PlanBindingsCoordinator {
	return &PlanBindingsCoordinator{store: store}
}

// HostID returns the durable host_<12> identifier from state.db.
func (c *PlanBindingsCoordinator) HostID(ctx context.Context) (string, error) {
	if c == nil || c.store == nil {
		return "", errors.New("gridpages: nil store in PlanBindingsCoordinator")
	}
	return c.store.HostID(ctx)
}

// ReadTx executes fn inside a read-only SQLite snapshot transaction with the
// current host_id and Workspace CAS rev.
func (c *PlanBindingsCoordinator) ReadTx(
	ctx context.Context,
	fn func(ctx context.Context, tx gridv2.SQLTx, hostID string, rev int64) error,
) error {
	if c == nil || c.store == nil {
		return errors.New("gridpages: nil store in PlanBindingsCoordinator")
	}
	return c.store.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		hostID, rev, err := readHostRevTx(ctx, tx, c.store.DBPath())
		if err != nil {
			return err
		}
		return fn(ctx, tx, hostID, rev)
	})
}

// MutateTx runs fn inside an IMMEDIATE write transaction enforcing
// idempotency-before-CAS against the shared state.db idempotency and workspace
// tables, bumping workspace.rev and recording the op_id receipt atomically.
func (c *PlanBindingsCoordinator) MutateTx(
	ctx context.Context,
	expectedRev int64,
	opID string,
	opDigest string,
	fn func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) (resultJSON []byte, err error),
) ([]byte, bool, error) {
	if c == nil || c.store == nil {
		return nil, false, errors.New("gridpages: nil store in PlanBindingsCoordinator")
	}
	if opID != "" {
		if err := gridv2.ValidateOpID(opID); err != nil {
			return nil, false, fmt.Errorf("%w: %v", planbindings.ErrValidation, err)
		}
	}
	var (
		outJSON []byte
		replay  bool
	)
	err := c.store.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if opID != "" {
			prev, found, rerr := checkOpReplayTx(ctx, tx, OpSpec{OpID: opID, Digest: opDigest})
			if rerr != nil {
				var ic *IdempotencyConflictError
				if errors.As(rerr, &ic) {
					return &planbindings.IdempotencyConflictError{OpID: ic.OpID}
				}
				return rerr
			}
			if found {
				outJSON = prev
				replay = true
				return nil
			}
		}

		hostID, currentRev, err := readHostRevTx(ctx, tx, c.store.DBPath())
		if err != nil {
			return err
		}
		if expectedRev <= 0 {
			return fmt.Errorf("%w: expected_rev must be >= 1", planbindings.ErrValidation)
		}
		if expectedRev != currentRev {
			return &planbindings.RevConflictError{
				ExpectedRev: expectedRev,
				CurrentRev:  currentRev,
			}
		}

		nextRev := currentRev + 1
		resJSON, err := fn(ctx, tx, hostID, nextRev)
		if err != nil {
			return err
		}

		now := c.store.nowUTC()
		if _, err := tx.ExecContext(ctx,
			`UPDATE workspace SET rev = ?, updated_at = ? WHERE id = 1`,
			nextRev, now.Format(time.RFC3339Nano),
		); err != nil {
			return fmt.Errorf("gridpages: bump workspace rev: %w", err)
		}
		if opID != "" {
			if err := recordOpTx(ctx, tx, OpSpec{OpID: opID, Digest: opDigest}, nextRev, resJSON, now); err != nil {
				return fmt.Errorf("gridpages: record plan binding op receipt: %w", err)
			}
		}
		outJSON = resJSON
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return outJSON, replay, nil
}

// CheckTabOwnershipTx verifies inside tx whether tabID is an active Tab on this
// host, durably retired in id_registry, or unknown.
func (c *PlanBindingsCoordinator) CheckTabOwnershipTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (planbindings.TabOwnership, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return planbindings.TabUnknown, fmt.Errorf("%w: %v", planbindings.ErrValidation, err)
	}
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM tabs WHERE id = ?`, tabID).Scan(&exists)
	if err == nil {
		return planbindings.TabOwned, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return planbindings.TabUnknown, fmt.Errorf("gridpages: check tab ownership %s: %w", tabID, err)
	}
	retired, rerr := isIDRetiredTx(ctx, tx, gridv2.PublicIDTab, tabID)
	if rerr != nil {
		return planbindings.TabUnknown, fmt.Errorf("gridpages: check tab retired %s: %w", tabID, rerr)
	}
	if retired {
		return planbindings.TabRetired, nil
	}
	return planbindings.TabUnknown, nil
}

// CheckTabKindTx returns the durable TabKind of tabID inside tx.
func (c *PlanBindingsCoordinator) CheckTabKindTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (gridv2.TabKind, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return "", fmt.Errorf("%w: %v", planbindings.ErrValidation, err)
	}
	var kindRaw string
	err := tx.QueryRowContext(ctx, `SELECT kind FROM tabs WHERE id = ?`, tabID).Scan(&kindRaw)
	if errors.Is(err, sql.ErrNoRows) {
		retired, _ := isIDRetiredTx(ctx, tx, gridv2.PublicIDTab, tabID)
		return "", &planbindings.TabNotFoundError{TabID: tabID, Retired: retired}
	}
	if err != nil {
		return "", fmt.Errorf("gridpages: check tab kind %s: %w", tabID, err)
	}
	kind, perr := gridv2.ParseTabKind(kindRaw)
	if perr != nil {
		return "", &planbindings.StoreCorruptError{Path: c.store.DBPath(), Err: perr}
	}
	return kind, nil
}

func readHostRevTx(ctx context.Context, tx gridv2.SQLTx, dbPath string) (string, int64, error) {
	var (
		hostID string
		rev    int64
	)
	if err := tx.QueryRowContext(ctx, `SELECT host_id, rev FROM workspace WHERE id = 1`).Scan(&hostID, &rev); err != nil {
		return "", 0, &planbindings.StoreCorruptError{
			Path: dbPath,
			Err:  fmt.Errorf("read singleton workspace host_id/rev: %w", err),
		}
	}
	if err := gridv2.ValidateHostID(hostID); err != nil {
		return "", 0, &planbindings.StoreCorruptError{Path: dbPath, Err: err}
	}
	if rev < 1 {
		return "", 0, &planbindings.StoreCorruptError{Path: dbPath, Err: fmt.Errorf("invalid workspace rev %d", rev)}
	}
	return hostID, rev, nil
}
