package planbindings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"grid/internal/gridv2"
)

const (
	sqliteBusyTimeoutMs = 5000
	idempotencyRingCap  = 128
)

var standaloneHostDDL = []string{
	`CREATE TABLE IF NOT EXISTS host_workspace (
		id             INTEGER PRIMARY KEY CHECK (id = 1),
		schema_version INTEGER NOT NULL,
		host_id        TEXT    NOT NULL,
		rev            INTEGER NOT NULL CHECK (rev >= 1),
		updated_at     TEXT    NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS host_tabs (
		tab_id     TEXT PRIMARY KEY,
		page_id    TEXT NOT NULL,
		pane_id    TEXT NOT NULL,
		kind       TEXT NOT NULL DEFAULT 'terminal',
		updated_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS host_retired_tabs (
		tab_id     TEXT PRIMARY KEY,
		retired_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS host_foreign_tabs (
		tab_id          TEXT PRIMARY KEY,
		foreign_host_id TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS host_idempotency (
		seq         INTEGER PRIMARY KEY AUTOINCREMENT,
		op_id       TEXT    NOT NULL UNIQUE,
		digest      TEXT    NOT NULL,
		rev         INTEGER NOT NULL,
		result_json TEXT    NOT NULL,
		created_at  TEXT    NOT NULL
	);`,
}

// SQLiteHostOption configures OpenSQLiteHost.
type SQLiteHostOption func(*sqliteHostConfig)

type sqliteHostConfig struct {
	hostID  string
	cleaner gridv2.TabBindingCleaner
	now     func() time.Time
}

// WithHostID sets an explicit host_<12> ID when initializing a fresh SQLiteHost.
func WithHostID(hostID string) SQLiteHostOption {
	return func(c *sqliteHostConfig) {
		c.hostID = hostID
	}
}

// WithTabBindingCleaner overrides the TabBindingCleaner invoked during CloseTab
// (defaults to TabBindingCleaner / CleanupTabBindingsTx).
func WithTabBindingCleaner(cleaner gridv2.TabBindingCleaner) SQLiteHostOption {
	return func(c *sqliteHostConfig) {
		if cleaner != nil {
			c.cleaner = cleaner
		}
	}
}

// WithSQLiteClock overrides the clock used by SQLiteHost.
func WithSQLiteClock(now func() time.Time) SQLiteHostOption {
	return func(c *sqliteHostConfig) {
		if now != nil {
			c.now = now
		}
	}
}

// SQLiteHost is a self-contained SQLite WorkspaceCoordinator that initializes
// SchemaInitializer (plan_bindings + plan_issue_links) and invokes
// TabBindingCleaner atomically inside Tab close transactions.
//
// It lets SHL-203 exercise real SQLite WAL transactions, CAS revisions,
// idempotent op_id replay, Tab moves, Tab close cleanup, and rollback in
// isolation without coupling to SHL-204's core layout files.
type SQLiteHost struct {
	db      *sql.DB
	dbPath  string
	cleaner gridv2.TabBindingCleaner
	now     func() time.Time
	mu      sync.Mutex
}

var (
	_ WorkspaceCoordinator = (*SQLiteHost)(nil)
	_ TabKindChecker       = (*SQLiteHost)(nil)
)

// OpenSQLiteHost opens or creates a standalone SQLiteHost at dbPath.
func OpenSQLiteHost(dbPath string, opts ...SQLiteHostOption) (*SQLiteHost, error) {
	cfg := sqliteHostConfig{
		cleaner: TabBindingCleaner,
		now:     func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.hostID != "" {
		if err := gridv2.ValidateHostID(cfg.hostID); err != nil {
			return nil, fmt.Errorf("%w: invalid host_id: %v", ErrValidation, err)
		}
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("planbindings: resolve db path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return nil, fmt.Errorf("planbindings: mkdir db dir: %w", err)
	}

	q := url.Values{}
	q.Add("_busy_timeout", fmt.Sprintf("%d", sqliteBusyTimeoutMs))
	q.Add("_foreign_keys", "ON")
	q.Add("_journal_mode", "WAL")
	q.Add("_synchronous", "FULL")
	q.Add("_txlock", "immediate")
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absPath),
		RawQuery: q.Encode(),
	}).String()

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("planbindings: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("planbindings: ping sqlite: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("planbindings: begin init tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range standaloneHostDDL {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("planbindings: init standalone tables: %w", err)
		}
	}
	if err := SchemaInitializer.InitSchemaTx(ctx, tx); err != nil {
		_ = db.Close()
		return nil, err
	}

	var existingHost string
	err = tx.QueryRowContext(ctx, `SELECT host_id FROM host_workspace WHERE id = 1`).Scan(&existingHost)
	if errors.Is(err, sql.ErrNoRows) {
		hostID := cfg.hostID
		if hostID == "" {
			hostID, err = gridv2.NewPublicID(gridv2.PublicIDHost)
			if err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("planbindings: generate host id: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO host_workspace (id, schema_version, host_id, rev, updated_at)
			VALUES (1, ?, ?, 1, ?)
		`, gridv2.SchemaVersionCurrent, hostID, formatTime(cfg.now())); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("planbindings: seed host_workspace: %w", err)
		}
	} else if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("planbindings: read host_workspace: %w", err)
	}

	if err := tx.Commit(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("planbindings: commit init tx: %w", err)
	}

	return &SQLiteHost{
		db:      db,
		dbPath:  absPath,
		cleaner: cfg.cleaner,
		now:     cfg.now,
	}, nil
}

// Close closes the underlying SQLite connection.
func (h *SQLiteHost) Close() error {
	if h == nil || h.db == nil {
		return nil
	}
	return h.db.Close()
}

// HostID returns the durable host_<12> ID stored in state.db.
func (h *SQLiteHost) HostID(ctx context.Context) (string, error) {
	var hostID string
	err := h.ReadTx(ctx, func(_ context.Context, _ gridv2.SQLTx, id string, _ int64) error {
		hostID = id
		return nil
	})
	return hostID, err
}

// ReadTx executes fn inside a read transaction along with host_id and rev.
func (h *SQLiteHost) ReadTx(ctx context.Context, fn func(ctx context.Context, tx gridv2.SQLTx, hostID string, rev int64) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	tx, err := h.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var hostID string
	var rev int64
	if err := tx.QueryRowContext(ctx, `SELECT host_id, rev FROM host_workspace WHERE id = 1`).Scan(&hostID, &rev); err != nil {
		return &StoreCorruptError{Path: h.dbPath, Err: err}
	}
	return fn(ctx, tx, hostID, rev)
}

// MutateTx runs a CAS + idempotent write transaction on the singleton host Workspace.
func (h *SQLiteHost) MutateTx(
	ctx context.Context,
	expectedRev int64,
	opID string,
	opDigest string,
	fn func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) ([]byte, error),
) ([]byte, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if opID != "" {
		var savedDigest, savedResult string
		err := tx.QueryRowContext(ctx, `
			SELECT digest, result_json FROM host_idempotency WHERE op_id = ?
		`, opID).Scan(&savedDigest, &savedResult)
		if err == nil {
			if savedDigest != opDigest {
				return nil, false, &IdempotencyConflictError{OpID: opID}
			}
			return []byte(savedResult), true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}

	var hostID string
	var curRev int64
	if err := tx.QueryRowContext(ctx, `SELECT host_id, rev FROM host_workspace WHERE id = 1`).Scan(&hostID, &curRev); err != nil {
		return nil, false, &StoreCorruptError{Path: h.dbPath, Err: err}
	}
	if expectedRev != curRev {
		return nil, false, &RevConflictError{ExpectedRev: expectedRev, CurrentRev: curRev}
	}

	nextRev := curRev + 1
	resultJSON, err := fn(ctx, tx, hostID, nextRev)
	if err != nil {
		return nil, false, err
	}

	ts := formatTime(h.now())
	res, err := tx.ExecContext(ctx, `
		UPDATE host_workspace SET rev = ?, updated_at = ? WHERE id = 1 AND rev = ?
	`, nextRev, ts, curRev)
	if err != nil {
		return nil, false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return nil, false, &RevConflictError{ExpectedRev: expectedRev, CurrentRev: curRev}
	}

	if opID != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO host_idempotency (op_id, digest, rev, result_json, created_at)
			VALUES (?, ?, ?, ?, ?)
		`, opID, opDigest, nextRev, string(resultJSON), ts); err != nil {
			return nil, false, err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM host_idempotency
			WHERE seq NOT IN (
				SELECT seq FROM host_idempotency ORDER BY seq DESC LIMIT ?
			)
		`, idempotencyRingCap); err != nil {
			return nil, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return resultJSON, false, nil
}

// CheckTabOwnershipTx implements TabOwnershipChecker against host_tabs,
// host_retired_tabs, and host_foreign_tabs inside tx.
func (h *SQLiteHost) CheckTabOwnershipTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (TabOwnership, error) {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM host_tabs WHERE tab_id = ?`, tabID).Scan(&exists); err == nil {
		return TabOwned, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return TabUnknown, err
	}

	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM host_foreign_tabs WHERE tab_id = ?`, tabID).Scan(&exists); err == nil {
		return TabForeign, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return TabUnknown, err
	}

	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM host_retired_tabs WHERE tab_id = ?`, tabID).Scan(&exists); err == nil {
		return TabRetired, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return TabUnknown, err
	}

	return TabUnknown, nil
}

// CheckTabKindTx implements TabKindChecker against host_tabs inside tx.
func (h *SQLiteHost) CheckTabKindTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (gridv2.TabKind, error) {
	var kindRaw string
	err := tx.QueryRowContext(ctx, `SELECT kind FROM host_tabs WHERE tab_id = ?`, tabID).Scan(&kindRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", &TabNotFoundError{TabID: tabID}
	}
	if err != nil {
		return "", err
	}
	return gridv2.ParseTabKind(kindRaw)
}

// AddTab registers an active terminal Tab owned by this host Workspace.
func (h *SQLiteHost) AddTab(ctx context.Context, tabID, pageID, paneID string) error {
	return h.AddTabWithKind(ctx, tabID, pageID, paneID, gridv2.TabTerminal)
}

// AddTabWithKind registers an active Tab of kind owned by this host Workspace.
func (h *SQLiteHost) AddTabWithKind(ctx context.Context, tabID, pageID, paneID string, kind gridv2.TabKind) error {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidatePageID(pageID); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidatePaneID(paneID); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	parsedKind, err := gridv2.ParseTabKind(string(kind))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO host_tabs (tab_id, page_id, pane_id, kind, updated_at)
		VALUES (?, ?, ?, ?, ?)
	`, tabID, pageID, paneID, parsedKind.String(), formatTime(h.now())); err != nil {
		return err
	}
	return tx.Commit()
}

// RegisterForeignTab records a Tab known to belong to another host so
// ownership checks fail with TabForeign (HTTP 422 foreign_tab).
func (h *SQLiteHost) RegisterForeignTab(ctx context.Context, tabID, foreignHostID string) error {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidateHostID(foreignHostID); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT OR REPLACE INTO host_foreign_tabs (tab_id, foreign_host_id)
		VALUES (?, ?)
	`, tabID, foreignHostID); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveTab relocates an owned Tab to a new Page and Pane on the same host
// without altering its tab_<12> ID or touching plan_bindings / plan_issue_links.
func (h *SQLiteHost) MoveTab(ctx context.Context, tabID, targetPageID, targetPaneID string) (int64, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidatePageID(targetPageID); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidatePaneID(targetPaneID); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrValidation, err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	ts := formatTime(h.now())
	res, err := tx.ExecContext(ctx, `
		UPDATE host_tabs SET page_id = ?, pane_id = ?, updated_at = ? WHERE tab_id = ?
	`, targetPageID, targetPaneID, ts, tabID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, &TabNotFoundError{TabID: tabID}
	}

	var nextRev int64
	if err := tx.QueryRowContext(ctx, `
		UPDATE host_workspace SET rev = rev + 1, updated_at = ? WHERE id = 1 RETURNING rev
	`, ts).Scan(&nextRev); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return nextRev, nil
}

// TabLocation returns the current (page_id, pane_id) of an active Tab.
func (h *SQLiteHost) TabLocation(ctx context.Context, tabID string) (pageID, paneID string, ok bool, err error) {
	err = h.ReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx, _ string, _ int64) error {
		qerr := tx.QueryRowContext(ctx, `SELECT page_id, pane_id FROM host_tabs WHERE tab_id = ?`, tabID).Scan(&pageID, &paneID)
		if errors.Is(qerr, sql.ErrNoRows) {
			ok = false
			return nil
		}
		if qerr != nil {
			return qerr
		}
		ok = true
		return nil
	})
	return pageID, paneID, ok, err
}

// CloseTab atomically removes tabID from host_tabs, retires it in
// host_retired_tabs, invokes TabBindingCleaner.CleanupTabBindingsTx in the SAME
// SQLite transaction, and bumps host_workspace.rev.
func (h *SQLiteHost) CloseTab(ctx context.Context, tabID string) (gridv2.TabBindingCleanupResult, int64, error) {
	return h.CloseTabWithHook(ctx, tabID, nil)
}

// CloseTabWithHook runs CloseTab and optionally invokes beforeCommit inside the
// same SQLite transaction prior to COMMIT; returning a non-nil error from
// beforeCommit rolls back both the Tab removal/retirement and plan cleanup.
func (h *SQLiteHost) CloseTabWithHook(
	ctx context.Context,
	tabID string,
	beforeCommit func(ctx context.Context, tx gridv2.SQLTx) error,
) (gridv2.TabBindingCleanupResult, int64, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, fmt.Errorf("%w: %v", ErrValidation, err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `DELETE FROM host_tabs WHERE tab_id = ?`, tabID)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}
	if n == 0 {
		var retired int
		if rerr := tx.QueryRowContext(ctx, `SELECT 1 FROM host_retired_tabs WHERE tab_id = ?`, tabID).Scan(&retired); rerr == nil {
			return gridv2.TabBindingCleanupResult{}, 0, &TabNotFoundError{TabID: tabID, Retired: true}
		}
		return gridv2.TabBindingCleanupResult{}, 0, &TabNotFoundError{TabID: tabID}
	}

	ts := formatTime(h.now())
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO host_retired_tabs (tab_id, retired_at) VALUES (?, ?)
	`, tabID, ts); err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}

	cleanupRes, err := h.cleaner.CleanupTabBindingsTx(ctx, tx, tabID)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}

	var nextRev int64
	if err := tx.QueryRowContext(ctx, `
		UPDATE host_workspace SET rev = rev + 1, updated_at = ? WHERE id = 1 RETURNING rev
	`, ts).Scan(&nextRev); err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}

	if beforeCommit != nil {
		if err := beforeCommit(ctx, tx); err != nil {
			return gridv2.TabBindingCleanupResult{}, 0, err
		}
	}

	if err := tx.Commit(); err != nil {
		return gridv2.TabBindingCleanupResult{}, 0, err
	}
	return cleanupRes, nextRev, nil
}
