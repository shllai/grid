package gridstore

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
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	sqliteTimeout            = 5 * time.Second
	walCheckpointEveryWrites = 64
	walAutoCheckpointPages   = 1000
	busyTimeoutMs            = 5000
)

var schemaDDL = []string{
	`CREATE TABLE IF NOT EXISTS meta (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS host (
		id                   INTEGER PRIMARY KEY CHECK (id = 1),
		schema_version       INTEGER NOT NULL DEFAULT 1,
		rev                  INTEGER NOT NULL DEFAULT 0 CHECK (rev >= 0),
		updated_at           TEXT    NOT NULL,
		workspace_order_json TEXT    NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS workspaces (
		id                TEXT    PRIMARY KEY,
		slug              TEXT    NOT NULL UNIQUE,
		name              TEXT    NOT NULL,
		mux_id            TEXT    NOT NULL,
		schema_version    INTEGER NOT NULL DEFAULT 1,
		rev               INTEGER NOT NULL CHECK (rev >= 0),
		updated_at        TEXT    NOT NULL,
		plan_project_slug TEXT    NOT NULL DEFAULT '',
		doc_json          TEXT    NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS plan_issue_links (
		workspace_id   TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
		tab_id         TEXT NOT NULL,
		surface_id     TEXT NOT NULL DEFAULT '',
		plan_issue_key TEXT NOT NULL,
		PRIMARY KEY (workspace_id, tab_id, surface_id)
	);`,
	`CREATE INDEX IF NOT EXISTS idx_plan_issue_links_ws_key
		ON plan_issue_links(workspace_id, plan_issue_key);`,
	`CREATE TABLE IF NOT EXISTS idempotency (
		seq          INTEGER PRIMARY KEY AUTOINCREMENT,
		scope        TEXT    NOT NULL,
		workspace_id TEXT    REFERENCES workspaces(id) ON DELETE CASCADE,
		op_id        TEXT    NOT NULL,
		digest       TEXT    NOT NULL,
		rev          INTEGER NOT NULL,
		result_json  TEXT    NOT NULL,
		created_at   TEXT    NOT NULL,
		UNIQUE (scope, op_id),
		CHECK ((scope = 'host' AND workspace_id IS NULL) OR (scope = workspace_id))
	);`,
	`CREATE INDEX IF NOT EXISTS idx_idempotency_scope_seq
		ON idempotency(scope, seq DESC);`,
	`CREATE TABLE IF NOT EXISTS closed (
		workspace_id TEXT    NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
		id           TEXT    NOT NULL,
		closed_at_ns INTEGER NOT NULL,
		kind         TEXT    NOT NULL CHECK (kind IN ('tab', 'surface')),
		entry_json   TEXT    NOT NULL,
		PRIMARY KEY (workspace_id, id)
	);`,
	`CREATE INDEX IF NOT EXISTS idx_closed_ws_time
		ON closed(workspace_id, closed_at_ns DESC);`,
}

// DBPath returns the SQLite database file path (<dir>/state.db).
func (s *Store) DBPath() string {
	return filepath.Join(s.dir, "state.db")
}

func sqliteDSN(dbPath string) (string, error) {
	return sqliteDSNWithMode(dbPath, false)
}

func sqliteReadOnlyDSN(dbPath string) (string, error) {
	return sqliteDSNWithMode(dbPath, true)
}

func sqliteDSNWithMode(dbPath string, readOnly bool) (string, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return "", fmt.Errorf("gridstore: resolve db path %s: %w", dbPath, err)
	}
	q := url.Values{}
	q.Add("_busy_timeout", fmt.Sprintf("%d", busyTimeoutMs))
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

func (s *Store) ensureOpen() (*sql.DB, error) {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	if s.db != nil {
		return s.db, nil
	}

	dbPath := s.DBPath()
	_, statErr := os.Lstat(dbPath)
	existed := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}

	if s.readOnly {
		if !existed {
			return nil, errReadOnlyDBMissing
		}
		dsn, err := sqliteReadOnlyDSN(dbPath)
		if err != nil {
			return nil, err
		}
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, wrapSQLiteErr(dbPath, err)
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return nil, wrapSQLiteErr(dbPath, err)
		}
		s.db = db
		return s.db, nil
	}

	if err := s.EnsureDirs(); err != nil {
		return nil, err
	}

	var legacy *legacySnapshot
	if !existed {
		var lerr error
		legacy, lerr = loadLegacyDir(s.dir)
		if lerr != nil {
			return nil, lerr
		}
	}

	dsn, err := sqliteDSN(dbPath)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, wrapSQLiteErr(dbPath, err)
	}
	// Single connection per Store prevents in-process write-upgrade races while
	// BEGIN IMMEDIATE + busy_timeout=5000 coordinates cross-process writers.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
	defer cancel()

	cleanupFreshOnFail := func() {
		_ = db.Close()
		if !existed {
			_ = os.Remove(dbPath)
			_ = os.Remove(dbPath + "-wal")
			_ = os.Remove(dbPath + "-shm")
		}
	}

	if err := db.PingContext(ctx); err != nil {
		cleanupFreshOnFail()
		return nil, wrapSQLiteErr(dbPath, err)
	}
	if !existed {
		_ = os.Chmod(dbPath, fileMode)
	}

	incompatErr, err := bootstrapSchema(ctx, db, dbPath, s.maxSupportedSchema())
	if err != nil {
		cleanupFreshOnFail()
		return nil, wrapSQLiteErr(dbPath, err)
	}

	if !existed && legacy != nil && incompatErr == nil {
		if err := importLegacyIntoDB(ctx, db, legacy); err != nil {
			cleanupFreshOnFail()
			return nil, wrapSQLiteErr(dbPath, err)
		}
	}

	s.incompatibleSchemaErr = incompatErr
	s.db = db
	return s.db, nil
}

func readMetaSchemaVersion(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int, bool, error) {
	var hasMeta int
	err := db.QueryRowContext(ctx,
		`SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'meta'`,
	).Scan(&hasMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var raw string
	err = db.QueryRowContext(ctx,
		`SELECT value FROM meta WHERE key = 'schema_version'`,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	v, convErr := strconv.Atoi(strings.TrimSpace(raw))
	if convErr != nil {
		return 0, true, &CorruptError{Err: fmt.Errorf("invalid meta schema_version %q: %w", raw, convErr)}
	}
	return v, true, nil
}

func bootstrapSchema(ctx context.Context, db *sql.DB, dbPath string, maxSupported int) (*IncompatibleSchemaError, error) {
	if maxSupported <= 0 {
		maxSupported = SchemaVersionCurrent
	}
	if ver, hasVer, err := readMetaSchemaVersion(ctx, db); err != nil {
		return nil, err
	} else if hasVer && ver > maxSupported {
		// Leave newer-schema databases completely untouched on disk while keeping
		// read-only diagnostic queries working.
		return &IncompatibleSchemaError{
			Path:      dbPath,
			Found:     ver,
			Supported: maxSupported,
		}, nil
	}

	var dummy int
	hadPlanIssueLinksTable := db.QueryRowContext(ctx,
		`SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'plan_issue_links'`,
	).Scan(&dummy) == nil

	for _, stmt := range schemaDDL {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return nil, err
		}
	}

	hasPlanProjectSlug, err := tableHasColumn(ctx, db, "workspaces", "plan_project_slug")
	if err != nil {
		return nil, err
	}
	if !hasPlanProjectSlug {
		if _, err := db.ExecContext(ctx,
			`ALTER TABLE workspaces ADD COLUMN plan_project_slug TEXT NOT NULL DEFAULT ''`,
		); err != nil {
			return nil, err
		}
	}
	if !hasPlanProjectSlug || !hadPlanIssueLinksTable {
		if err := backfillPlanColumns(ctx, db); err != nil {
			return nil, err
		}
	}

	if _, err := db.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS idx_workspaces_plan_project ON workspaces(plan_project_slug) WHERE plan_project_slug != ''`,
	); err != nil {
		return nil, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if maxSupported >= SchemaVersion2 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO meta (key, value) VALUES ('schema_version', ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value
			 WHERE CAST(meta.value AS INTEGER) < ?`,
			strconv.Itoa(SchemaVersion2), SchemaVersion2,
		); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO meta (key, value) VALUES ('sole_writer', ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			SoleWriterServer,
		); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO meta (key, value) VALUES ('schema_version', ?)`,
			strconv.Itoa(SchemaVersion1),
		); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta (key, value) VALUES ('host_id', ?)`, NewHostID()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return nil, nil
}

func tableHasColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func backfillPlanColumns(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT id, doc_json FROM workspaces`)
	if err != nil {
		return err
	}
	type wsRow struct {
		id  string
		raw string
	}
	var all []wsRow
	for rows.Next() {
		var r wsRow
		if err := rows.Scan(&r.id, &r.raw); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, r := range all {
		var doc WorkspaceDoc
		if err := json.Unmarshal([]byte(r.raw), &doc); err != nil {
			continue
		}
		if doc.ID == "" {
			doc.ID = r.id
		}
		if doc.PlanProject != "" {
			if _, err := tx.ExecContext(ctx,
				`UPDATE workspaces SET plan_project_slug = ? WHERE id = ?`,
				doc.PlanProject, doc.ID,
			); err != nil {
				return err
			}
		}
		if err := syncPlanIssueLinksTx(ctx, tx, doc); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Close runs a bounded WAL truncate checkpoint and closes the underlying SQLite DB.
func (s *Store) Close() error {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	if s.db == nil {
		return nil
	}
	var cpErr error
	if !s.readOnly && s.incompatibleSchemaErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, cpErr = s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
		cancel()
	}

	closeErr := s.db.Close()
	s.db = nil
	s.incompatibleSchemaErr = nil
	return errors.Join(cpErr, closeErr)
}

func (s *Store) noteCommittedWrite() {
	s.cpMu.Lock()
	s.writesSinceCP++
	shouldCheckpoint := s.writesSinceCP >= walCheckpointEveryWrites
	if shouldCheckpoint {
		s.writesSinceCP = 0
	}
	s.cpMu.Unlock()

	if !shouldCheckpoint {
		return
	}

	s.openMu.Lock()
	db := s.db
	s.openMu.Unlock()
	if db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, _ = db.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	cancel()
}

func (s *Store) withImmediateTx(fn func(ctx context.Context, tx *sql.Tx) error) error {
	if s.readOnly {
		return ErrReadOnlyStore
	}
	db, err := s.ensureOpen()
	if err != nil {
		return err
	}
	s.openMu.Lock()
	incompatErr := s.incompatibleSchemaErr
	s.openMu.Unlock()
	if incompatErr != nil {
		return incompatErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
	defer cancel()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return wrapSQLiteErr(s.DBPath(), err)
	}
	defer func() { _ = tx.Rollback() }()

	maxSupported := s.maxSupportedSchema()
	if ver, hasVer, verr := readMetaSchemaVersion(ctx, tx); verr != nil {
		return wrapSQLiteErr(s.DBPath(), verr)
	} else if hasVer && ver > maxSupported {
		return &IncompatibleSchemaError{
			Path:      s.DBPath(),
			Found:     ver,
			Supported: maxSupported,
		}
	}

	if err := fn(ctx, tx); err != nil {
		return wrapSQLiteErr(s.DBPath(), err)
	}
	if err := tx.Commit(); err != nil {
		return wrapSQLiteErr(s.DBPath(), err)
	}
	s.noteCommittedWrite()
	return nil
}

func (s *Store) withReadTx(fn func(ctx context.Context, tx *sql.Tx) error) error {
	db, err := s.ensureOpen()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
	defer cancel()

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

func isSQLiteCorrupt(err error) bool {
	if err == nil {
		return false
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		base := se.Code() & 0xff
		if base == sqlite3.SQLITE_CORRUPT || base == sqlite3.SQLITE_NOTADB || base == sqlite3.SQLITE_FORMAT {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "file is not a database") ||
		strings.Contains(msg, "database disk image is malformed")
}

func isSQLiteUniqueConstraint(err error, fragment string) bool {
	if err == nil {
		return false
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		if (se.Code() & 0xff) == sqlite3.SQLITE_CONSTRAINT {
			return fragment == "" || strings.Contains(err.Error(), fragment)
		}
	}
	return false
}

func wrapSQLiteErr(dbPath string, err error) error {
	if err == nil {
		return nil
	}
	var ce *CorruptError
	if errors.As(err, &ce) {
		return err
	}
	if isSQLiteCorrupt(err) {
		return &CorruptError{Path: dbPath, Err: err}
	}
	return err
}
