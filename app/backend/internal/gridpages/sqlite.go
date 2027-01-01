package gridpages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"grid/internal/gridv2"
)

// Compile-time check that *Store implements gridv2.IDRegistry.
var _ gridv2.IDRegistry = (*Store)(nil)

// Store is the durable schema v3 SQLite authority for a single Grid host
// Workspace, its Pages, split Pane layouts, Tabs, public ID registry/retirement,
// and committed idempotency receipts.
type Store struct {
	dir      string
	readOnly bool
	opts     StoreOptions

	openMu        sync.Mutex
	db            *sql.DB
	writeCount    atomic.Int64
	checkpointMu  sync.Mutex
}

// NewStore constructs a lazy writable schema v3 Store rooted at dir (<dir>/state.db).
func NewStore(dir string, opts StoreOptions) *Store {
	if opts.BindingCleaner == nil {
		opts.BindingCleaner = gridv2.NopTabBindingCleaner
	}
	return &Store{
		dir:  dir,
		opts: opts,
	}
}

// OpenReadOnlyStore constructs a read-only schema v3 Store rooted at dir (<dir>/state.db).
// It never creates directories or mutates state.db and rejects all writes.
func OpenReadOnlyStore(dir string, opts StoreOptions) *Store {
	return &Store{
		dir:      dir,
		readOnly: true,
		opts:     opts,
	}
}

// IsReadOnly reports whether this Store was opened read-only.
func (s *Store) IsReadOnly() bool { return s.readOnly }

// Dir returns the store root directory.
func (s *Store) Dir() string { return s.dir }

// DBPath returns <dir>/state.db.
func (s *Store) DBPath() string { return filepath.Join(s.dir, "state.db") }

func (s *Store) nowUTC() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) bindingCleaner() gridv2.TabBindingCleaner {
	if s.opts.BindingCleaner != nil {
		return s.opts.BindingCleaner
	}
	return gridv2.NopTabBindingCleaner
}

func (s *Store) allocateOpts() []gridv2.AllocateOption {
	var out []gridv2.AllocateOption
	if s.opts.IDGenerator != nil {
		out = append(out, gridv2.WithIDGenerator(s.opts.IDGenerator))
	}
	if s.opts.RandReader != nil {
		out = append(out, gridv2.WithRandReader(s.opts.RandReader))
	}
	if s.opts.MaxIDReservationAttempts > 0 {
		out = append(out, gridv2.WithMaxAttempts(s.opts.MaxIDReservationAttempts))
	}
	return out
}

func sqliteDSN(dbPath string, readOnly bool) (string, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return "", fmt.Errorf("gridpages: resolve db path %s: %w", dbPath, err)
	}
	q := url.Values{}
	q.Add("_busy_timeout", strconv.Itoa(busyTimeoutMs))
	q.Add("_foreign_keys", "ON")
	if readOnly {
		q.Add("mode", "ro")
	} else {
		q.Add("_journal_mode", "WAL")
		q.Add("_synchronous", "FULL")
		q.Add("_pragma", fmt.Sprintf("wal_autocheckpoint(%d)", walAutoCheckpointPages))
		q.Add("_txlock", "immediate")
	}
	u := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absPath),
		RawQuery: q.Encode(),
	}
	return u.String(), nil
}

// probeExistingSchemaReadOnly inspects an existing state.db file without
// opening it in write mode or altering its journal/mtime/bytes.
func probeExistingSchemaReadOnly(ctx context.Context, dbPath string) error {
	dsn, err := sqliteDSN(dbPath, true)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return wrapSQLiteErr(dbPath, err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		return wrapSQLiteErr(dbPath, err)
	}

	var hasMeta int
	err = db.QueryRowContext(ctx,
		`SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'meta'`,
	).Scan(&hasMeta)
	if errors.Is(err, sql.ErrNoRows) {
		// An existing non-v3 SQLite file lacking meta is incompatible; fail closed.
		return &IncompatibleSchemaError{
			Path:             dbPath,
			StoredVersion:    0,
			SupportedVersion: SchemaVersion,
		}
	}
	if err != nil {
		return wrapSQLiteErr(dbPath, err)
	}

	var raw string
	err = db.QueryRowContext(ctx,
		`SELECT value FROM meta WHERE key = 'schema_version'`,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return &IncompatibleSchemaError{
			Path:             dbPath,
			StoredVersion:    0,
			SupportedVersion: SchemaVersion,
		}
	}
	if err != nil {
		return wrapSQLiteErr(dbPath, err)
	}

	stored, convErr := strconv.Atoi(strings.TrimSpace(raw))
	if convErr != nil {
		return &CorruptError{
			Path: dbPath,
			Err:  fmt.Errorf("invalid meta.schema_version %q: %w", raw, convErr),
		}
	}
	if stored != SchemaVersion {
		return &IncompatibleSchemaError{
			Path:             dbPath,
			StoredVersion:    stored,
			SupportedVersion: SchemaVersion,
		}
	}

	// Verify core schema v3 tables exist so a spoofed meta row fails honestly.
	for _, tbl := range []string{"id_registry", "workspace", "pages", "tabs", "idempotency"} {
		var present int
		err := db.QueryRowContext(ctx,
			`SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?`,
			tbl,
		).Scan(&present)
		if errors.Is(err, sql.ErrNoRows) {
			return &CorruptError{
				Path: dbPath,
				Err:  fmt.Errorf("schema v3 missing required table %q", tbl),
			}
		}
		if err != nil {
			return wrapSQLiteErr(dbPath, err)
		}
	}
	return nil
}

func (s *Store) ensureOpen(ctx context.Context) (*sql.DB, error) {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	if s.db != nil {
		return s.db, nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	openCtx, cancel := context.WithTimeout(ctx, sqliteTimeout)
	defer cancel()

	dbPath := s.DBPath()
	_, statErr := os.Lstat(dbPath)
	existed := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}

	if s.readOnly {
		if !existed {
			return nil, &NotFoundError{Detail: fmt.Sprintf("store %s does not exist", dbPath)}
		}
		if err := probeExistingSchemaReadOnly(openCtx, dbPath); err != nil {
			return nil, err
		}
		dsn, err := sqliteDSN(dbPath, true)
		if err != nil {
			return nil, err
		}
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, wrapSQLiteErr(dbPath, err)
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		if err := db.PingContext(openCtx); err != nil {
			_ = db.Close()
			return nil, wrapSQLiteErr(dbPath, err)
		}
		s.db = db
		return s.db, nil
	}

	if existed {
		// Probe read-only BEFORE opening writable so non-v3 DBs are never touched.
		if err := probeExistingSchemaReadOnly(openCtx, dbPath); err != nil {
			return nil, err
		}
	} else {
		if s.opts.CanonicalOrigin != "" {
			if _, err := gridv2.ValidateHTTPSFQDNOrigin(s.opts.CanonicalOrigin); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrValidation, err)
			}
		}
		if err := os.MkdirAll(s.dir, dirMode); err != nil {
			return nil, fmt.Errorf("gridpages: create store dir %s: %w", s.dir, err)
		}
	}

	dsn, err := sqliteDSN(dbPath, false)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, wrapSQLiteErr(dbPath, err)
	}
	// Single connection per Store prevents in-process write-upgrade races while
	// BEGIN IMMEDIATE + busy_timeout coordinates concurrent Store instances/processes.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	cleanupFresh := func() {
		_ = db.Close()
		if !existed {
			_ = os.Remove(dbPath)
			_ = os.Remove(dbPath + "-wal")
			_ = os.Remove(dbPath + "-shm")
		}
	}

	if err := db.PingContext(openCtx); err != nil {
		cleanupFresh()
		return nil, wrapSQLiteErr(dbPath, err)
	}

	if !existed {
		_ = os.Chmod(dbPath, fileMode)
		if err := s.initFreshSchemaV3(openCtx, db); err != nil {
			cleanupFresh()
			return nil, wrapSQLiteErr(dbPath, err)
		}
	} else {
		if err := ensureHostOperatorColumn(openCtx, db); err != nil {
			_ = db.Close()
			return nil, wrapSQLiteErr(dbPath, err)
		}
	}

	s.db = db
	return s.db, nil
}

func (s *Store) initFreshSchemaV3(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range schemaV3DDL {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("gridpages: apply schema v3 DDL: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES ('schema_version', ?), ('sole_writer', 'server')`,
		strconv.Itoa(SchemaVersion),
	); err != nil {
		return fmt.Errorf("gridpages: write schema meta: %w", err)
	}

	hostID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDHost, s, s.allocateOpts()...)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES ('host_id', ?)`,
		hostID,
	); err != nil {
		return fmt.Errorf("gridpages: write meta host_id: %w", err)
	}

	normOrigin := ""
	if s.opts.CanonicalOrigin != "" {
		normOrigin, err = gridv2.ValidateHTTPSFQDNOrigin(s.opts.CanonicalOrigin)
		if err != nil {
			return err
		}
	}

	nowStr := s.nowUTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO workspace (
			id, host_id, schema_version, rev, updated_at,
			name, canonical_origin, default_cwd, agent_preset, operator_root,
			host_operator_tab_id, selected_page_id, page_order_json
		) VALUES (1, ?, ?, 1, ?, ?, ?, ?, '', '', '', '', '[]')`,
		hostID,
		SchemaVersion,
		nowStr,
		s.opts.DefaultName,
		normOrigin,
		s.opts.DefaultCwd,
	); err != nil {
		return fmt.Errorf("gridpages: insert singleton workspace: %w", err)
	}

	for _, init := range s.opts.SchemaInitializers {
		if init == nil {
			continue
		}
		if err := init.InitSchemaTx(ctx, tx); err != nil {
			return fmt.Errorf("gridpages: run schema initializer: %w", err)
		}
	}

	return tx.Commit()
}

// Close checkpoints the WAL (writable stores) and closes the SQLite database handle.
func (s *Store) Close() error {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	if s.db == nil {
		return nil
	}
	if !s.readOnly {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		cancel()
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) maybeCheckpointWAL(db *sql.DB) {
	if s.readOnly || db == nil {
		return
	}
	n := s.writeCount.Add(1)
	if n%walCheckpointEveryWrites != 0 {
		return
	}
	if !s.checkpointMu.TryLock() {
		return
	}
	defer s.checkpointMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
}

// WithImmediateTx executes fn inside a BEGIN IMMEDIATE SQLite write transaction.
// Exposed for coordinated modules (e.g., SHL-203 plan bindings) sharing state.db.
func (s *Store) WithImmediateTx(ctx context.Context, fn func(ctx context.Context, tx gridv2.SQLTx) error) error {
	if s.readOnly {
		return ErrReadOnly
	}
	if ctx == nil {
		ctx = context.Background()
	}
	db, err := s.ensureOpen(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return wrapSQLiteErr(s.DBPath(), err)
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback()
		return wrapSQLiteErr(s.DBPath(), err)
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return wrapSQLiteErr(s.DBPath(), err)
	}
	s.maybeCheckpointWAL(db)
	return nil
}

func (s *Store) withReadTx(ctx context.Context, fn func(ctx context.Context, tx gridv2.SQLTx) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db, err := s.ensureOpen(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return wrapSQLiteErr(s.DBPath(), err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(ctx, tx); err != nil {
		return wrapSQLiteErr(s.DBPath(), err)
	}
	return nil
}

// ReserveIDTx atomically claims a fresh public ID in id_registry within tx.
// Returns gridv2.ErrIDCollision if id is already active or durably retired.
func (s *Store) ReserveIDTx(ctx context.Context, tx gridv2.SQLTx, kind gridv2.PublicIDKind, id string) error {
	if err := gridv2.ValidatePublicID(kind, id); err != nil {
		return err
	}
	nowStr := s.nowUTC().Format(time.RFC3339Nano)
	_, err := tx.ExecContext(ctx,
		`INSERT INTO id_registry (id, kind, state, created_at, retired_at) VALUES (?, ?, 'active', ?, '')`,
		id, kind.String(), nowStr,
	)
	if err != nil {
		if isSQLiteUniqueConstraint(err) {
			return fmt.Errorf("%w: %s", gridv2.ErrIDCollision, id)
		}
		return err
	}
	return nil
}

// RetireIDTx durably marks id as retired in id_registry within tx so it remains
// permanently unavailable for reuse.
func (s *Store) RetireIDTx(ctx context.Context, tx gridv2.SQLTx, kind gridv2.PublicIDKind, id string) error {
	if err := gridv2.ValidatePublicID(kind, id); err != nil {
		return err
	}
	nowStr := s.nowUTC().Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx,
		`UPDATE id_registry SET state = 'retired', retired_at = ? WHERE id = ? AND kind = ?`,
		nowStr, id, kind.String(),
	)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO id_registry (id, kind, state, created_at, retired_at) VALUES (?, ?, 'retired', ?, ?)`,
			id, kind.String(), nowStr, nowStr,
		)
		return err
	}
	return nil
}

// IsIDRetired reports whether id is durably retired in id_registry.
func (s *Store) IsIDRetired(ctx context.Context, kind gridv2.PublicIDKind, id string) (bool, error) {
	if err := gridv2.ValidatePublicID(kind, id); err != nil {
		return false, err
	}
	var retired bool
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var rerr error
		retired, rerr = isIDRetiredTx(ctx, tx, kind, id)
		return rerr
	})
	return retired, err
}

func isIDRetiredTx(ctx context.Context, tx gridv2.SQLTx, kind gridv2.PublicIDKind, id string) (bool, error) {
	var state string
	err := tx.QueryRowContext(ctx,
		`SELECT state FROM id_registry WHERE id = ? AND kind = ?`,
		id, kind.String(),
	).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return state == "retired", nil
}

// HostID returns the stable host_<12> identifier persisted in state.db.
func (s *Store) HostID(ctx context.Context) (string, error) {
	var hostID string
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if err := tx.QueryRowContext(ctx, `SELECT host_id FROM workspace WHERE id = 1`).Scan(&hostID); err != nil {
			return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("missing singleton workspace row: %w", err)}
		}
		if err := gridv2.ValidateHostID(hostID); err != nil {
			return &CorruptError{Path: s.DBPath(), Err: err}
		}
		return nil
	})
	return hostID, err
}

// SyncCanonicalOrigin updates the host's registered HTTPS FQDN origin (or clears
// it when origin == "") if and only if it differs from the currently persisted
// value. When the origin changes, workspace.rev and updated_at are bumped
// atomically so clients holding a stale WorkspaceDoc observe the update.
func (s *Store) SyncCanonicalOrigin(ctx context.Context, origin string) (bool, error) {
	norm := ""
	if origin != "" {
		var err error
		norm, err = gridv2.ValidateHTTPSFQDNOrigin(origin)
		if err != nil {
			return false, err
		}
	}
	var changed bool
	err := s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var current string
		if err := tx.QueryRowContext(ctx, `SELECT canonical_origin FROM workspace WHERE id = 1`).Scan(&current); err != nil {
			return err
		}
		if current == norm {
			return nil
		}
		nowStr := s.nowUTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE workspace SET canonical_origin = ?, rev = rev + 1, updated_at = ? WHERE id = 1`,
			norm, nowStr,
		); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}

// SetCanonicalOrigin updates the host's registered HTTPS FQDN origin (or clears
// it when origin == "") so server-formatted Tab canonical_url values stay in sync.
func (s *Store) SetCanonicalOrigin(ctx context.Context, origin string) error {
	_, err := s.SyncCanonicalOrigin(ctx, origin)
	return err
}

// ReadWorkspace reads the complete singleton host WorkspaceDoc fresh from state.db.
func (s *Store) ReadWorkspace(ctx context.Context) (gridv2.WorkspaceDoc, error) {
	var doc gridv2.WorkspaceDoc
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var rerr error
		doc, rerr = s.readWorkspaceTx(ctx, tx)
		return rerr
	})
	return doc, err
}

func hasWorkspaceColumnTx(ctx context.Context, tx gridv2.SQLTx, colName string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(workspace)`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == colName {
			return true, nil
		}
	}
	return false, rows.Err()
}

func ensureHostOperatorColumn(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	hasCol, err := hasWorkspaceColumnTx(ctx, tx, "host_operator_tab_id")
	if err != nil {
		return err
	}
	if !hasCol {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE workspace ADD COLUMN host_operator_tab_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("gridpages: backfill workspace.host_operator_tab_id: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Store) readWorkspaceTx(ctx context.Context, tx gridv2.SQLTx) (gridv2.WorkspaceDoc, error) {
	var (
		doc            gridv2.WorkspaceDoc
		updatedAtRaw   string
		pageOrderJSON  string
	)
	hasHostOpCol, err := hasWorkspaceColumnTx(ctx, tx, "host_operator_tab_id")
	if err != nil {
		return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("inspect workspace columns: %w", err)}
	}
	if hasHostOpCol {
		err = tx.QueryRowContext(ctx, `
			SELECT schema_version, host_id, rev, updated_at,
			       name, canonical_origin, default_cwd, agent_preset, operator_root,
			       host_operator_tab_id, selected_page_id, page_order_json
			FROM workspace
			WHERE id = 1
		`).Scan(
			&doc.SchemaVersion,
			&doc.HostID,
			&doc.Rev,
			&updatedAtRaw,
			&doc.Name,
			&doc.CanonicalOrigin,
			&doc.DefaultCwd,
			&doc.AgentPreset,
			&doc.OperatorRoot,
			&doc.HostOperatorTabID,
			&doc.SelectedPageID,
			&pageOrderJSON,
		)
	} else {
		err = tx.QueryRowContext(ctx, `
			SELECT schema_version, host_id, rev, updated_at,
			       name, canonical_origin, default_cwd, agent_preset, operator_root,
			       selected_page_id, page_order_json
			FROM workspace
			WHERE id = 1
		`).Scan(
			&doc.SchemaVersion,
			&doc.HostID,
			&doc.Rev,
			&updatedAtRaw,
			&doc.Name,
			&doc.CanonicalOrigin,
			&doc.DefaultCwd,
			&doc.AgentPreset,
			&doc.OperatorRoot,
			&doc.SelectedPageID,
			&pageOrderJSON,
		)
	}
	if err != nil {
		return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("read singleton workspace: %w", err)}
	}
	updatedAt, err := parseTimestamp(updatedAtRaw)
	if err != nil {
		return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("workspace updated_at: %w", err)}
	}
	doc.UpdatedAt = updatedAt

	if err := json.Unmarshal([]byte(pageOrderJSON), &doc.PageOrder); err != nil {
		return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("decode page_order_json: %w", err)}
	}
	if doc.PageOrder == nil {
		doc.PageOrder = []string{}
	}

	doc.Pages = make(map[string]gridv2.Page)
	pageRows, err := tx.QueryContext(ctx, `
		SELECT id, title, focused_pane_id, focused_tab_id, layout_json, created_at, updated_at
		FROM pages
	`)
	if err != nil {
		return gridv2.WorkspaceDoc{}, err
	}
	defer func() { _ = pageRows.Close() }()
	for pageRows.Next() {
		var (
			pg           gridv2.Page
			layoutJSON   string
			createdRaw   string
			pgUpdatedRaw string
		)
		if err := pageRows.Scan(&pg.ID, &pg.Title, &pg.FocusedPaneID, &pg.FocusedTabID, &layoutJSON, &createdRaw, &pgUpdatedRaw); err != nil {
			return gridv2.WorkspaceDoc{}, err
		}
		var root gridv2.LayoutNode
		if err := json.Unmarshal([]byte(layoutJSON), &root); err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("decode page %s layout_json: %w", pg.ID, err)}
		}
		pg.Layout = &root
		if pg.CreatedAt, err = parseTimestamp(createdRaw); err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("page %s created_at: %w", pg.ID, err)}
		}
		if pg.UpdatedAt, err = parseTimestamp(pgUpdatedRaw); err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("page %s updated_at: %w", pg.ID, err)}
		}
		doc.Pages[pg.ID] = pg
	}
	if err := pageRows.Err(); err != nil {
		return gridv2.WorkspaceDoc{}, err
	}

	doc.Tabs = make(map[string]gridv2.Tab)
	tabRows, err := tx.QueryContext(ctx, `
		SELECT id, page_id, kind, title, spec_json, created_at, updated_at
		FROM tabs
	`)
	if err != nil {
		return gridv2.WorkspaceDoc{}, err
	}
	defer func() { _ = tabRows.Close() }()
	for tabRows.Next() {
		var (
			tab           gridv2.Tab
			kindRaw       string
			specJSON      string
			createdRaw    string
			tabUpdatedRaw string
		)
		if err := tabRows.Scan(&tab.ID, &tab.PageID, &kindRaw, &tab.Title, &specJSON, &createdRaw, &tabUpdatedRaw); err != nil {
			return gridv2.WorkspaceDoc{}, err
		}
		kind, err := gridv2.ParseTabKind(kindRaw)
		if err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("tab %s kind: %w", tab.ID, err)}
		}
		tab.Kind = kind
		var spec storedTabSpec
		if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("decode tab %s spec_json: %w", tab.ID, err)}
		}
		applyStoredSpec(&tab, spec)
		addr, err := gridv2.FormatTabAddress(doc.CanonicalOrigin, tab.ID)
		if err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("format tab %s address: %w", tab.ID, err)}
		}
		tab.CanonicalURL = addr.CanonicalURL
		if tab.CreatedAt, err = parseTimestamp(createdRaw); err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("tab %s created_at: %w", tab.ID, err)}
		}
		if tab.UpdatedAt, err = parseTimestamp(tabUpdatedRaw); err != nil {
			return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("tab %s updated_at: %w", tab.ID, err)}
		}
		doc.Tabs[tab.ID] = tab
	}
	if err := tabRows.Err(); err != nil {
		return gridv2.WorkspaceDoc{}, err
	}

	if s.opts.PlanBindingsReader != nil {
		bindings, err := s.opts.PlanBindingsReader.ListPlanBindingsTx(ctx, tx)
		if err != nil {
			return gridv2.WorkspaceDoc{}, err
		}
		if bindings == nil {
			bindings = []gridv2.PlanBinding{}
		}
		doc.PlanBindings = bindings
	} else {
		doc.PlanBindings = []gridv2.PlanBinding{}
	}

	if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
		return gridv2.WorkspaceDoc{}, &CorruptError{Path: s.DBPath(), Err: err}
	}
	return doc, nil
}

// ReadTabTerminalBinding reads the server-private terminal_id and last_incarnation
// for tabID directly from state.db. Returns *NotFoundError (with Retired=true
// if durably retired) when tabID does not exist.
func (s *Store) ReadTabTerminalBinding(ctx context.Context, tabID string) (TerminalBinding, gridv2.TabKind, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return TerminalBinding{}, "", err
	}
	var (
		binding TerminalBinding
		kind    gridv2.TabKind
	)
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var (
			kindRaw string
			tid     int64
			inc     int64
		)
		err := tx.QueryRowContext(ctx,
			`SELECT kind, terminal_id, last_incarnation FROM tabs WHERE id = ?`,
			tabID,
		).Scan(&kindRaw, &tid, &inc)
		if errors.Is(err, sql.ErrNoRows) {
			retired, _ := isIDRetiredTx(ctx, tx, gridv2.PublicIDTab, tabID)
			return &NotFoundError{Kind: gridv2.PublicIDTab, ID: tabID, Retired: retired}
		}
		if err != nil {
			return err
		}
		parsedKind, perr := gridv2.ParseTabKind(kindRaw)
		if perr != nil {
			return &CorruptError{Path: s.DBPath(), Err: perr}
		}
		kind = parsedKind
		binding = TerminalBinding{
			TabID:           tabID,
			TerminalID:      uint64(tid),
			LastIncarnation: uint64(inc),
		}
		return nil
	})
	return binding, kind, err
}

// ReadAllTerminalBindings reads all server-private terminal bindings keyed by tab_<12>.
func (s *Store) ReadAllTerminalBindings(ctx context.Context) (map[string]TerminalBinding, error) {
	out := make(map[string]TerminalBinding)
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT id, terminal_id, last_incarnation FROM tabs WHERE kind = ?`,
			gridv2.TabTerminal.String(),
		)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				tabID string
				tid   int64
				inc   int64
			)
			if err := rows.Scan(&tabID, &tid, &inc); err != nil {
				return err
			}
			out[tabID] = TerminalBinding{
				TabID:           tabID,
				TerminalID:      uint64(tid),
				LastIncarnation: uint64(inc),
			}
		}
		return rows.Err()
	})
	return out, err
}

// CheckOpReplay checks whether op.OpID has already committed.
// Returns (resultJSON, true, nil) on exact digest match, *IdempotencyConflictError
// on digest mismatch, or (nil, false, nil) if op.OpID is empty or unknown.
func (s *Store) CheckOpReplay(ctx context.Context, op OpSpec) ([]byte, bool, error) {
	if op.OpID == "" {
		return nil, false, nil
	}
	if err := gridv2.ValidateOpID(op.OpID); err != nil {
		return nil, false, err
	}
	var (
		result []byte
		found  bool
	)
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var rerr error
		result, found, rerr = checkOpReplayTx(ctx, tx, op)
		return rerr
	})
	return result, found, err
}

func checkOpReplayTx(ctx context.Context, tx gridv2.SQLTx, op OpSpec) ([]byte, bool, error) {
	if op.OpID == "" {
		return nil, false, nil
	}
	if err := gridv2.ValidateOpID(op.OpID); err != nil {
		return nil, false, err
	}
	var (
		storedDigest string
		resultJSON   string
	)
	err := tx.QueryRowContext(ctx,
		`SELECT digest, result_json FROM idempotency WHERE op_id = ?`,
		op.OpID,
	).Scan(&storedDigest, &resultJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if storedDigest != op.Digest {
		return nil, false, &IdempotencyConflictError{OpID: op.OpID}
	}
	return []byte(resultJSON), true, nil
}

func recordOpTx(ctx context.Context, tx gridv2.SQLTx, op OpSpec, rev int64, resultJSON []byte, now time.Time) error {
	if op.OpID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO idempotency (op_id, digest, rev, result_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		op.OpID, op.Digest, rev, string(resultJSON), now.UTC().Format(time.RFC3339Nano),
	); err != nil {
		return err
	}
	// Prune oldest receipts beyond IdempotencyRingCap.
	_, err := tx.ExecContext(ctx, `
		DELETE FROM idempotency
		WHERE seq NOT IN (
			SELECT seq FROM idempotency ORDER BY seq DESC LIMIT ?
		)
	`, IdempotencyRingCap)
	return err
}

// LookupCommittedOp returns the durable idempotency receipt for opID, or
// status="unknown" if no committed entry exists.
func (s *Store) LookupCommittedOp(ctx context.Context, opID string) (gridv2.OpLookupResp, error) {
	if err := gridv2.ValidateOpID(opID); err != nil {
		return gridv2.OpLookupResp{}, err
	}
	resp := gridv2.OpLookupResp{
		OpID:   opID,
		Status: gridv2.OpStatusUnknown,
	}
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var (
			rev        int64
			resultJSON string
			createdRaw string
		)
		err := tx.QueryRowContext(ctx,
			`SELECT rev, result_json, created_at FROM idempotency WHERE op_id = ?`,
			opID,
		).Scan(&rev, &resultJSON, &createdRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		at, perr := parseTimestamp(createdRaw)
		if perr != nil {
			return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("idempotency %s created_at: %w", opID, perr)}
		}
		resp.Status = gridv2.OpStatusCommitted
		resp.Rev = &rev
		resp.Result = json.RawMessage(resultJSON)
		resp.At = &at
		return nil
	})
	return resp, err
}

func extractStoredSpec(tab gridv2.Tab) storedTabSpec {
	return storedTabSpec{
		Terminal:    tab.Terminal,
		Webview:     tab.Webview,
		Plan:        tab.Plan,
		Settings:    tab.Settings,
		Tags:        tab.Tags,
		Color:       tab.Color,
		Marker:      tab.Marker,
		Flair:       tab.Flair,
		Note:        tab.Note,
		Role:        tab.Role,
		Owner:       tab.Owner,
		AgentPreset: tab.AgentPreset,
		PlanKey:     tab.PlanKey,
		PlanIssue:   tab.PlanIssue,
	}
}

func applyStoredSpec(tab *gridv2.Tab, spec storedTabSpec) {
	tab.Terminal = spec.Terminal
	tab.Webview = spec.Webview
	tab.Plan = spec.Plan
	tab.Settings = spec.Settings
	tab.Tags = spec.Tags
	tab.Color = spec.Color
	tab.Marker = spec.Marker
	tab.Flair = spec.Flair
	tab.Note = spec.Note
	tab.Role = spec.Role
	tab.Owner = spec.Owner
	tab.AgentPreset = spec.AgentPreset
	tab.PlanKey = spec.PlanKey
	tab.PlanIssue = spec.PlanIssue
}

func parseTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func isSQLiteUniqueConstraint(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		code := se.Code()
		if code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY ||
			code == sqlite3.SQLITE_CONSTRAINT_UNIQUE ||
			code == sqlite3.SQLITE_CONSTRAINT {
			return true
		}
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "PRIMARY KEY constraint failed")
}

func isCorruptSQLiteCode(code int) bool {
	primary := code & 0xff
	return primary == sqlite3.SQLITE_CORRUPT ||
		primary == sqlite3.SQLITE_NOTADB ||
		primary == sqlite3.SQLITE_FORMAT
}

// IsUnusableStoreError reports whether err, returned while opening state.db,
// will recur on every retry: the file has another schema version or is damaged.
// CorruptError also wraps failed reads, so timeouts, lock contention and I/O
// errors inside one are not treated as damage.
func IsUnusableStoreError(err error) bool {
	if errors.Is(err, ErrIncompatibleSchema) {
		return true
	}
	var corrupt *CorruptError
	if !errors.As(err, &corrupt) {
		return false
	}
	if errors.Is(corrupt.Err, context.DeadlineExceeded) || errors.Is(corrupt.Err, context.Canceled) {
		return false
	}
	var se *sqlite.Error
	if errors.As(corrupt.Err, &se) {
		return isCorruptSQLiteCode(se.Code())
	}
	return true
}

func wrapSQLiteErr(dbPath string, err error) error {
	if err == nil {
		return nil
	}
	// Preserve already-typed domain errors.
	var (
		nf  *NotFoundError
		rc  *RevConflictError
		ic  *IdempotencyConflictError
		aw  *ActiveWorkConfirmationError
		ch  *CrossHostMoveError
		ft  *ForeignTabError
		st  *StaleTargetError
		is  *IncompatibleSchemaError
		ce  *CorruptError
		eu  *EngineUnavailableError
	)
	if errors.As(err, &nf) ||
		errors.As(err, &rc) ||
		errors.As(err, &ic) ||
		errors.As(err, &aw) ||
		errors.As(err, &ch) ||
		errors.As(err, &ft) ||
		errors.As(err, &st) ||
		errors.As(err, &is) ||
		errors.As(err, &ce) ||
		errors.As(err, &eu) {
		return err
	}

	var se *sqlite.Error
	if errors.As(err, &se) && isCorruptSQLiteCode(se.Code()) {
		return &CorruptError{Path: dbPath, Err: err}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "file is not a database") ||
		strings.Contains(msg, "database disk image is malformed") {
		return &CorruptError{Path: dbPath, Err: err}
	}
	return err
}
