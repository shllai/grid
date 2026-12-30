package gridstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// IdempotencyRingCap bounds the per-target op_id ring (per scope in state.db).
const IdempotencyRingCap = 128

// OpSpec identifies an idempotent mutation operation and its request payload digest.
type OpSpec struct {
	OpID   string
	Digest string
}

// DigestPayload computes a deterministic SHA-256 hex digest of a JSON-serializable payload.
func DigestPayload(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("gridstore: digest payload: %w", err)
	}
	return DigestBytes(b), nil
}

// DigestBytes computes a SHA-256 hex digest of raw bytes.
func DigestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// OpLookupStatus classifies the server-side state of an idempotent operation ID.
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

// IdempotencyEntry records one committed operation for safe client retries.
type IdempotencyEntry struct {
	Scope      string          `json:"scope,omitempty"`
	OpID       string          `json:"op_id"`
	Digest     string          `json:"digest"`
	Rev        int64           `json:"rev"`
	ResultJSON json.RawMessage `json:"result_json"`
	At         time.Time       `json:"at"`
}

// LookupOp looks up a committed idempotency entry by opID and optional scope
// ("host", ws_id/slug, or "" to search across scopes).
func (s *Store) LookupOp(opID, scope string) (IdempotencyEntry, bool, error) {
	if err := ValidateOpID(opID); err != nil {
		return IdempotencyEntry{}, false, err
	}
	resolvedScope := scope
	if resolvedScope != "" && resolvedScope != "host" {
		wsID, err := s.ResolveWorkspaceID(resolvedScope)
		if err != nil {
			return IdempotencyEntry{}, false, err
		}
		resolvedScope = wsID
	}

	var out IdempotencyEntry
	var found bool
	err := s.withReadTx(func(ctx context.Context, tx *sql.Tx) error {
		var row *sql.Row
		if resolvedScope != "" {
			row = tx.QueryRowContext(ctx,
				`SELECT scope, op_id, digest, rev, result_json, created_at
				 FROM idempotency
				 WHERE scope = ? AND op_id = ?`,
				resolvedScope, opID,
			)
		} else {
			row = tx.QueryRowContext(ctx,
				`SELECT scope, op_id, digest, rev, result_json, created_at
				 FROM idempotency
				 WHERE op_id = ?
				 ORDER BY seq DESC
				 LIMIT 1`,
				opID,
			)
		}
		var resStr, createdAt string
		if scanErr := row.Scan(&out.Scope, &out.OpID, &out.Digest, &out.Rev, &resStr, &createdAt); scanErr != nil {
			if errors.Is(scanErr, sql.ErrNoRows) {
				return nil
			}
			return scanErr
		}
		out.ResultJSON = json.RawMessage(resStr)
		if t, perr := time.Parse(time.RFC3339Nano, createdAt); perr == nil {
			out.At = t
		}
		found = true
		return nil
	})
	if err != nil {
		return IdempotencyEntry{}, false, err
	}
	return out, found, nil
}

// RecordOp persists an idempotency entry in state.db under scope ("host" or ws_id).
// If opID already exists with the same digest, it is a no-op; if with a different
// digest, returns *IdempotencyConflictError.
func (s *Store) RecordOp(scope string, op OpSpec, rev int64, resultJSON []byte) error {
	if op.OpID == "" {
		return nil
	}
	if err := ValidateOpID(op.OpID); err != nil {
		return err
	}
	if scope != "host" {
		if err := ValidateWorkspaceID(scope); err != nil {
			return err
		}
	}
	return s.withImmediateTx(func(ctx context.Context, tx *sql.Tx) error {
		if _, found, err := checkIdempotencyTx(ctx, tx, scope, op); err != nil {
			return err
		} else if found {
			return nil
		}
		return insertIdempotencyTx(ctx, tx, scope, IdempotencyEntry{
			OpID:       op.OpID,
			Digest:     op.Digest,
			Rev:        rev,
			ResultJSON: json.RawMessage(resultJSON),
			At:         time.Now().UTC(),
		})
	})
}

// CheckOpReplay inspects SQLite idempotency for scope ("host" or ws_id) without
// mutating state. Used by Service before spawning gmuxd PTYs.
func (s *Store) CheckOpReplay(scope string, op OpSpec) ([]byte, bool, error) {
	if op.OpID == "" {
		return nil, false, nil
	}
	if err := ValidateOpID(op.OpID); err != nil {
		return nil, false, err
	}
	if scope != "host" {
		if err := ValidateWorkspaceID(scope); err != nil {
			return nil, false, err
		}
	}
	var res []byte
	var found bool
	err := s.withReadTx(func(ctx context.Context, tx *sql.Tx) error {
		var cerr error
		res, found, cerr = checkIdempotencyTx(ctx, tx, scope, op)
		return cerr
	})
	if err != nil {
		return nil, false, err
	}
	return res, found, nil
}

func checkIdempotencyTx(ctx context.Context, tx *sql.Tx, scope string, op OpSpec) ([]byte, bool, error) {
	if op.OpID == "" {
		return nil, false, nil
	}
	var digest string
	var resultJSON string
	err := tx.QueryRowContext(ctx,
		`SELECT digest, result_json FROM idempotency WHERE scope = ? AND op_id = ?`,
		scope, op.OpID,
	).Scan(&digest, &resultJSON)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if digest != op.Digest {
		return nil, false, &IdempotencyConflictError{OpID: op.OpID}
	}
	return []byte(resultJSON), true, nil
}

func insertIdempotencyTx(ctx context.Context, tx *sql.Tx, scope string, entry IdempotencyEntry) error {
	var wsCol sql.NullString
	if scope != "host" {
		wsCol = sql.NullString{String: scope, Valid: true}
	}
	at := entry.At.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	resStr := string(entry.ResultJSON)
	if resStr == "" {
		resStr = "null"
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO idempotency (scope, workspace_id, op_id, digest, rev, result_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		scope, wsCol, entry.OpID, entry.Digest, entry.Rev, resStr, at.Format(time.RFC3339Nano),
	); err != nil {
		return fmt.Errorf("insert idempotency (%s/%s): %w", scope, entry.OpID, err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM idempotency
		 WHERE scope = ?
		   AND seq NOT IN (
		       SELECT seq FROM idempotency
		       WHERE scope = ?
		       ORDER BY seq DESC
		       LIMIT ?
		   )`,
		scope, scope, IdempotencyRingCap,
	); err != nil {
		return fmt.Errorf("prune idempotency (%s): %w", scope, err)
	}
	return nil
}

func countIdempotencyTx(ctx context.Context, tx *sql.Tx, scope string) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM idempotency WHERE scope = ?`, scope).Scan(&n)
	return n, err
}
