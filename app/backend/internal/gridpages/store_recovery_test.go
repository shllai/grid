package gridpages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDescribeUnusableStore_KeepsCasesDistinctAndNeverAdvisesDeletion(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		problem  string
		recovery string
	}{
		{"older", &IncompatibleSchemaError{StoredVersion: 2, SupportedVersion: 3}, "older, incompatible Grid", "backup folder"},
		{"newer", &IncompatibleSchemaError{StoredVersion: 4, SupportedVersion: 3}, "newer Grid", "`grid update`"},
		{"unversioned", &IncompatibleSchemaError{SupportedVersion: 3}, "no store schema version", "backup folder"},
		{"damaged", &CorruptError{Err: os.ErrInvalid}, "is damaged", "backup folder"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problem, recovery := DescribeUnusableStore(tt.err, "/state/state.db", "STOP", "START")
			if !strings.Contains(problem, tt.problem) || !strings.Contains(recovery, tt.recovery) || !strings.Contains(recovery, "`START`") {
				t.Errorf("problem = %q, recovery = %q", problem, recovery)
			}
			if tt.name == "newer" && strings.Contains(recovery, "backup") {
				t.Errorf("a newer store needs an upgrade, not a move: %q", recovery)
			}
			for _, banned := range []string{"delete", "remove", "reset"} {
				if strings.Contains(recovery, banned) {
					t.Errorf("recovery advises %q: %q", banned, recovery)
				}
			}
		})
	}
}

func TestEvaluateWriterPreflight_DamagedStoreIsNotCalledAnotherVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.db"), []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	rep := EvaluateWriterPreflight(context.Background(), WriterPreflightOptions{GridDir: dir})
	if len(rep.Findings) != 1 || !strings.Contains(rep.Findings[0].Detail, "is damaged") || !strings.Contains(rep.Findings[0].Remedy, "backup folder") {
		t.Fatalf("findings = %+v", rep.Findings)
	}
}
