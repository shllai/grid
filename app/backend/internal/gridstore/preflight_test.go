package gridstore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"grid/internal/cron"
	"grid/internal/operator"
)

func TestPreflightEnumParsers(t *testing.T) {
	for _, s := range []WriterPreflightStatus{
		WriterPreflightClean,
		WriterPreflightUpgradeReady,
		WriterPreflightObsoleteWriters,
		WriterPreflightIncompatibleSchema,
	} {
		parsed, err := ParseWriterPreflightStatus(s.String())
		if err != nil || parsed != s {
			t.Fatalf("ParseWriterPreflightStatus(%q) = (%q, %v)", s, parsed, err)
		}
	}
	if _, err := ParseWriterPreflightStatus("bogus"); !errors.Is(err, ErrInvalidEnum) {
		t.Fatalf("expected ErrInvalidEnum, got %v", err)
	}

	for _, k := range []ObsoleteWriterKind{
		ObsoleteWriterServer,
		ObsoleteWriterSchemaV1,
		ObsoleteWriterLegacyCronLoop,
		ObsoleteWriterForeignLock,
		ObsoleteWriterStaleLockOwner,
	} {
		parsed, err := ParseObsoleteWriterKind(k.String())
		if err != nil || parsed != k {
			t.Fatalf("ParseObsoleteWriterKind(%q) = (%q, %v)", k, parsed, err)
		}
	}
	if _, err := ParseObsoleteWriterKind("bogus"); !errors.Is(err, ErrInvalidEnum) {
		t.Fatalf("expected ErrInvalidEnum, got %v", err)
	}
}

func TestEvaluateWriterPreflightMatrix(t *testing.T) {
	ctx := context.Background()

	t.Run("absent_state_is_upgrade_ready_and_side_effect_free", func(t *testing.T) {
		root := t.TempDir()
		gridDir := filepath.Join(root, "grid")
		report := EvaluateWriterPreflight(ctx, WriterPreflightOptions{GridDir: gridDir})
		if report.Status != WriterPreflightUpgradeReady {
			t.Fatalf("status = %q, want %q (%+v)", report.Status, WriterPreflightUpgradeReady, report)
		}
		if _, err := os.Stat(gridDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("preflight created %s (err=%v)", gridDir, err)
		}
	})

	t.Run("schema_v1_without_obsolete_writers_is_upgrade_ready", func(t *testing.T) {
		root := t.TempDir()
		gridDir := filepath.Join(root, "grid")
		v1 := NewStoreWithOptions(gridDir, StoreOptions{MaxSchemaVersion: SchemaVersion1})
		if _, _, _, err := v1.CreateWorkspace(newTestWorkspace(NewWorkspaceID()), 0, OpSpec{}); err != nil {
			t.Fatal(err)
		}
		_ = v1.Close()

		report := EvaluateWriterPreflight(ctx, WriterPreflightOptions{GridDir: gridDir})
		if report.Status != WriterPreflightUpgradeReady {
			t.Fatalf("status = %q, want %q (%+v)", report.Status, WriterPreflightUpgradeReady, report)
		}
		if report.SchemaVersion != SchemaVersion1 || len(report.Findings) != 1 || report.Findings[0].Kind != ObsoleteWriterSchemaV1 {
			t.Fatalf("unexpected v1 report: %+v", report)
		}
	})

	t.Run("clean_v2_with_sole_writer_server", func(t *testing.T) {
		root := t.TempDir()
		gridDir := filepath.Join(root, "grid")
		s := NewStore(gridDir)
		if _, err := s.ReadHost(); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()

		lock, err := AcquireWriterLock(gridDir, WriterLockOwner{ServerMode: "headless", BindAddr: "127.0.0.1:6133"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lock.Release() }()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":     "ok",
				"serverMode": "headless",
				"capabilities": map[string]any{
					"soleWriter": true,
				},
			})
		}))
		defer srv.Close()

		report := EvaluateWriterPreflight(ctx, WriterPreflightOptions{
			GridDir:   gridDir,
			HealthURL: srv.URL,
		})
		if report.Status != WriterPreflightClean || !report.SoleWriterActive || report.SchemaVersion != SchemaVersion2 || len(report.Findings) != 0 {
			t.Fatalf("unexpected clean report: %+v", report)
		}
	})

	t.Run("obsolete_server_and_legacy_cron_and_foreign_locks", func(t *testing.T) {
		root := t.TempDir()
		gridDir := filepath.Join(root, "grid")
		opDir := filepath.Join(root, "operator")
		cronDir := filepath.Join(root, "cron")

		s := NewStore(gridDir)
		_, _ = s.ReadHost()
		_ = s.Close()

		// Stale server.lock metadata (not held).
		if err := os.WriteFile(filepath.Join(gridDir, WriterLockFileName), []byte(`{"lock_version":1,"pid":888888}`), fileMode); err != nil {
			t.Fatal(err)
		}

		// Legacy cron operator-loop entry.
		if _, err := cron.Add(cronDir, "ws-alpha", cron.Entry{
			Name:     cron.LoopSeedName,
			Run:      cron.RunOperatorLoop,
			Schedule: cron.Schedule{Kind: cron.ScheduleBackoff, Min: cron.Duration{Duration: time.Minute}, Max: cron.Duration{Duration: 5 * time.Minute}},
		}); err != nil {
			t.Fatal(err)
		}

		// Foreign operator state lock, pass lock, and cron tick lock held while server.lock is not held.
		relOp, err := operator.AcquireProcessOwner(filepath.Join(opDir, operator.HostStateFileName))
		if err != nil {
			t.Fatal(err)
		}
		defer relOp()

		passLockPath := filepath.Join(opDir, "pass-ws-alpha.lock")
		passF, err := os.OpenFile(passLockPath, os.O_CREATE|os.O_RDWR, fileMode)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = passF.Close() }()
		if err := syscall.Flock(int(passF.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}

		relCron, err := cron.AcquireProcessOwner(cronDir)
		if err != nil {
			t.Fatal(err)
		}
		defer relCron()

		// Older server advertising soleWriter=false.
		oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":       "ok",
				"capabilities": map[string]any{"soleWriter": false},
			})
		}))
		defer oldSrv.Close()

		report := EvaluateWriterPreflight(ctx, WriterPreflightOptions{
			GridDir:          gridDir,
			OperatorStateDir: opDir,
			CronDir:          cronDir,
			HealthURL:        oldSrv.URL,
		})
		if report.Status != WriterPreflightObsoleteWriters {
			t.Fatalf("status = %q, want %q (%+v)", report.Status, WriterPreflightObsoleteWriters, report)
		}
		seenKinds := map[ObsoleteWriterKind]int{}
		for _, f := range report.Findings {
			seenKinds[f.Kind]++
			if f.Remedy == "" || f.Target == "" || f.Detail == "" {
				t.Fatalf("incomplete finding: %+v", f)
			}
		}
		if seenKinds[ObsoleteWriterServer] != 1 {
			t.Fatalf("expected obsolete_server finding, got %+v", seenKinds)
		}
		if seenKinds[ObsoleteWriterLegacyCronLoop] != 1 {
			t.Fatalf("expected legacy_cron_operator_loop finding, got %+v", seenKinds)
		}
		if seenKinds[ObsoleteWriterStaleLockOwner] != 1 {
			t.Fatalf("expected stale_lock_owner finding, got %+v", seenKinds)
		}
		if seenKinds[ObsoleteWriterForeignLock] < 4 {
			t.Fatalf("expected >= 4 foreign_state_lock findings (state.yaml, pass, cron.lock, cron dir), got %+v", report.Findings)
		}
	})

	t.Run("incompatible_future_schema", func(t *testing.T) {
		root := t.TempDir()
		gridDir := filepath.Join(root, "grid")
		s := NewStore(gridDir)
		db, err := s.ensureOpen()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE meta SET value = '99' WHERE key = 'schema_version'`); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()

		report := EvaluateWriterPreflight(ctx, WriterPreflightOptions{GridDir: gridDir})
		if report.Status != WriterPreflightIncompatibleSchema || report.SchemaVersion != 99 {
			t.Fatalf("unexpected incompatible report: %+v", report)
		}
	})
}
