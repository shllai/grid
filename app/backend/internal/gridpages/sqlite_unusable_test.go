package gridpages

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestIsUnusableStoreError(t *testing.T) {
	// A real SQLITE_BUSY from a second writer, wrapped the way HostID wraps reads.
	path := filepath.Join(t.TempDir(), "busy.db")
	holder, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	if _, err := holder.Exec(`BEGIN EXCLUSIVE; CREATE TABLE t (x)`); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, busy := other.Exec(`CREATE TABLE u (x)`)
	if busy == nil {
		t.Fatal("expected a lock error")
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"schema mismatch", fmt.Errorf("open: %w", &IncompatibleSchemaError{StoredVersion: 2, SupportedVersion: 3}), true},
		{"structural damage", &CorruptError{Err: errors.New("missing required table")}, true},
		{"missing row", &CorruptError{Err: fmt.Errorf("missing singleton workspace row: %w", sql.ErrNoRows)}, true},
		{"timed out read", &CorruptError{Err: fmt.Errorf("read: %w", context.DeadlineExceeded)}, false},
		{"lock contention", &CorruptError{Err: fmt.Errorf("read: %w", busy)}, false},
		{"unrelated", errors.New("permission denied"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsUnusableStoreError(tt.err); got != tt.want {
				t.Errorf("IsUnusableStoreError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
