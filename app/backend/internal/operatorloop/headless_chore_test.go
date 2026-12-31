package operatorloop

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/cron"
	"grid/internal/operator"
	"grid/internal/riff"
	"grid/internal/tmux"
)

func TestParseHeadlessChoreKind_ClosedSet(t *testing.T) {
	for _, raw := range []string{"fix-tab-name", "triage"} {
		k, err := ParseHeadlessChoreKind(raw)
		if err != nil || k.String() != raw {
			t.Fatalf("ParseHeadlessChoreKind(%q) = (%q, %v)", raw, k, err)
		}
	}
	if _, err := ParseHeadlessChoreKind("interactive"); err == nil {
		t.Fatal("expected unknown kind to fail")
	}
}

func TestHeadlessChoreRunner_FixTabNameTimeoutConcurrencyAndSanitize(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	var seq atomic.Int32

	// 1. Normal one-shot fix-tab-name execution persists durable Record + sanitized title.
	runner := NewHeadlessChoreRunner(HeadlessChoreRunnerOptions{
		StatePathFn:       func() (string, error) { return statePath, nil },
		MaxConcurrentRuns: func() int { return 1 },
		FixTabNameTimeout: 2 * time.Second,
		Now:               func() time.Time { return now },
		NewRunID: func(ts time.Time) (string, error) {
			return fmt.Sprintf("%s-a%03d", ts.Format(runIDTimeLayout), seq.Add(1)), nil
		},
		ResolvePresetFn: func(context.Context, string, string, string) (string, error) { return "fast", nil },
		ExecStreamFn: func(_ context.Context, opts riff.StreamOptions) (*riff.StreamResult, error) {
			if opts.Role != riff.RoleFast {
				t.Errorf("Role = %q, want %q", opts.Role, riff.RoleFast)
			}
			return &riff.StreamResult{
				CLI:      "claude",
				Model:    "haiku",
				Text:     "  `auth-race-fix` \n\nextra prose ignored",
				ExitCode: 0,
			}, nil
		},
	})

	res, err := runner.RunFixTabName(context.Background(), FixTabNameRequest{
		Scope:        "host_y8m4k2qx7n3p",
		TabID:        "tab_7kf3m9x2qp4d",
		CurrentTitle: "Terminal",
		Cwd:          t.TempDir(),
	})
	if err != nil {
		t.Fatalf("RunFixTabName: %v", err)
	}
	if res.Unchanged || res.Title != "auth-race-fix" {
		t.Fatalf("unexpected FixTabNameResult: %+v", res)
	}
	dir, _ := DirForStatePath(statePath, "host_y8m4k2qx7n3p")
	recPath, _ := RecordPath(dir, res.RunID)
	rec, err := ReadRecord(recPath)
	if err != nil {
		t.Fatalf("ReadRecord: %v", err)
	}
	if !rec.Ended() || rec.ExitCode == nil || *rec.ExitCode != 0 || rec.Outcome != "renamed: auth-race-fix" {
		t.Fatalf("unexpected durable Record: %+v", rec)
	}

	// 2. Bounded concurrency + hard timeout enforcement.
	started := make(chan struct{})
	release := make(chan struct{})
	slowRunner := NewHeadlessChoreRunner(HeadlessChoreRunnerOptions{
		StatePathFn:       func() (string, error) { return statePath, nil },
		MaxConcurrentRuns: func() int { return 1 },
		FixTabNameTimeout: 120 * time.Millisecond,
		Now:               func() time.Time { return now },
		NewRunID: func(ts time.Time) (string, error) {
			return fmt.Sprintf("%s-b%03d", ts.Format(runIDTimeLayout), seq.Add(1)), nil
		},
		ResolvePresetFn: func(context.Context, string, string, string) (string, error) { return "fast", nil },
		ExecStreamFn: func(ctx context.Context, _ riff.StreamOptions) (*riff.StreamResult, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
				return &riff.StreamResult{ExitCode: exitTimedOut}, ctx.Err()
			case <-release:
				return &riff.StreamResult{Text: "UNCHANGED", ExitCode: 0}, nil
			}
		},
	})

	var wg sync.WaitGroup
	var firstErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, firstErr = slowRunner.RunFixTabName(context.Background(), FixTabNameRequest{
			Scope:        "host_y8m4k2qx7n3p",
			TabID:        "tab_7kf3m9x2qp4d",
			CurrentTitle: "Terminal",
		})
	}()

	<-started
	_, busyErr := slowRunner.RunFixTabName(context.Background(), FixTabNameRequest{
		Scope:        "host_y8m4k2qx7n3p",
		TabID:        "tab_9fx2r6m3vw7b",
		CurrentTitle: "Terminal 2",
	})
	if !errors.Is(busyErr, ErrHeadlessChoreBusy) {
		t.Fatalf("concurrent over-cap chore err = %v, want ErrHeadlessChoreBusy", busyErr)
	}
	wg.Wait()
	close(release)
	if !errors.Is(firstErr, context.DeadlineExceeded) {
		t.Fatalf("timed-out chore err = %v, want DeadlineExceeded", firstErr)
	}
}

func TestHostLoop_HeadlessTriageAndRestartOrphanCleanup(t *testing.T) {
	r := newHostLoopRig(t)
	r.seedState(func(st *operator.State) {
		st.Attempts = []operator.Attempt{{
			ID: "a-1", Workspace: "host_y8m4k2qx7n3p", Escalated: map[string]interface{}{},
			Notes:   []operator.Note{{At: r.now.Add(-time.Minute).Format(time.RFC3339), By: operator.ByUser, Text: "check this"}},
			AddedAt: r.now.Add(-time.Hour).Format(time.RFC3339), UpdatedAt: r.now.Add(-time.Minute).Format(time.RFC3339),
		}}
	})

	// Seed an unfinished pre-restart durable run record on disk (simulating gridd crash/restart).
	scopeDir, err := DirForStatePath(r.statePath, "host_y8m4k2qx7n3p")
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(scopeDir); err != nil {
		t.Fatal(err)
	}
	orphanID := r.now.Add(-2*time.Hour).Format(runIDTimeLayout) + "-orph"
	orphanPath, err := RecordPath(scopeDir, orphanID)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteRecord(orphanPath, Record{
		ID:        orphanID,
		Server:    "host_y8m4k2qx7n3p",
		Entry:     hostLoopEntryID,
		FiredAt:   "2026-12-31T10:00:00Z",
		StartedAt: "2026-12-31T10:00:01Z",
		Reason:    string(cron.FireSchedule),
	}); err != nil {
		t.Fatal(err)
	}

	var triageCalls atomic.Int32
	runner := NewHeadlessChoreRunner(HeadlessChoreRunnerOptions{
		StatePathFn:       func() (string, error) { return r.statePath, nil },
		MaxConcurrentRuns: func() int { return 2 },
		Now:               func() time.Time { return r.now },
		NewRunID: func(ts time.Time) (string, error) {
			return fmt.Sprintf("%s-c%03d", ts.Format(runIDTimeLayout), triageCalls.Load()+1), nil
		},
		ResolvePresetFn: func(context.Context, string, string, string) (string, error) { return "fast", nil },
		ExecTriageFn: func(_ context.Context, opts ExecOptions) (ExecResult, error) {
			triageCalls.Add(1)
			dir, _ := DirForStatePath(opts.StatePath, opts.Server)
			rp, _ := RecordPath(dir, opts.RunID)
			zero := 0
			_ = UpdateRecord(rp, func(rec *Record) {
				rec.StartedAt = FormatTime(r.now)
				rec.EndedAt = FormatTime(r.now.Add(time.Second))
				rec.ExitCode = &zero
				rec.Outcome = "triaged"
			})
			return ExecResult{ExitCode: 0, Outcome: "triaged"}, nil
		},
	})

	// Orphan cleanup runs cleanly without querying tmux.
	if marked := runner.ReconcileOrphanedRuns(r.statePath); marked != 1 {
		t.Fatalf("ReconcileOrphanedRuns marked = %d, want 1", marked)
	}
	orphanRec, err := ReadRecord(orphanPath)
	if err != nil || !orphanRec.Ended() || orphanRec.Lost != "gridd restarted" {
		t.Fatalf("orphan record after restart cleanup = (%+v, %v)", orphanRec, err)
	}

	// HostLoop with HeadlessRunner (and NO LaunchWindow/tmux!) dispatches triage ephemerally.
	deps := r.baseDeps()
	deps.HeadlessRunner = runner
	deps.ListRunWindows = nil // proves HostLoop uses HeadlessRunner.ListRunWindows, never tmux
	deps.LaunchWindow = nil   // proves HostLoop uses HeadlessRunner.LaunchTriage, never _rk-operator
	deps.ListServers = func(context.Context) ([]string, error) {
		return []string{"host_y8m4k2qx7n3p"}, nil
	}
	deps.CheckHost = func(_ context.Context, _ string, servers []string, _ operator.CheckOptions) (operator.HostCheckResult, error) {
		return operator.HostCheckResult{
			ByServer: map[string]operator.CheckResult{
				"host_y8m4k2qx7n3p": {
					Changed: true,
					Changes: []operator.CheckDelta{{Kind: operator.DeltaNote, ID: "a-1", At: r.now.Format(time.RFC3339)}},
				},
			},
		}, nil
	}

	loop := NewHostLoop(deps)
	// First step transcribes the orphaned pre-restart record.
	loop.Step(context.Background())
	// Advance past ladder gap so CheckHost + headless triage fires cleanly.
	r.now = r.now.Add(HostLoopMax + time.Second)
	loop.Step(context.Background())
	runner.Wait()

	if triageCalls.Load() != 1 {
		t.Fatalf("triageCalls = %d, want 1", triageCalls.Load())
	}

	// Transcribe on next step writes the finished run to loop.log without tmux.
	loop.Step(context.Background())
	lines := ReadHostLog(r.logPath)
	if len(lines) < 2 {
		t.Fatalf("expected transcribed orphan + triage lines in loop.log, got %+v", lines)
	}
	_ = tmux.WindowInfo{}
}

func TestHeadlessChoreRunner_ShutdownCancelsInFlight(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	fixStarted := make(chan struct{})
	triageStarted := make(chan struct{})
	fixCanceled := make(chan struct{})
	triageCanceled := make(chan struct{})

	runner := NewHeadlessChoreRunner(HeadlessChoreRunnerOptions{
		StatePathFn: func() (string, error) { return statePath, nil },
		MaxConcurrentRuns: func() int {
			return 4
		},
		FixTabNameTimeout: 30 * time.Second,
		TriageTimeout:     30 * time.Second,
		ResolvePresetFn:   func(context.Context, string, string, string) (string, error) { return "fast", nil },
		ExecStreamFn: func(ctx context.Context, _ riff.StreamOptions) (*riff.StreamResult, error) {
			close(fixStarted)
			<-ctx.Done()
			close(fixCanceled)
			return nil, ctx.Err()
		},
		ExecTriageFn: func(ctx context.Context, _ ExecOptions) (ExecResult, error) {
			close(triageStarted)
			<-ctx.Done()
			close(triageCanceled)
			return ExecResult{}, ctx.Err()
		},
	})

	fixErrCh := make(chan error, 1)
	go func() {
		_, err := runner.RunFixTabName(context.Background(), FixTabNameRequest{
			Scope:        "host_y8m4k2qx7n3p",
			TabID:        "tab_7kf3m9x2qp4d",
			CurrentTitle: "Shell",
		})
		fixErrCh <- err
	}()

	if err := runner.LaunchTriage(context.Background(), statePath, "host_y8m4k2qx7n3p", "", Record{
		ID:     "2026-01-01T00-00-00Z-c001",
		Server: "host_y8m4k2qx7n3p",
		Entry:  "headless-triage",
	}); err != nil {
		t.Fatalf("LaunchTriage: %v", err)
	}

	<-fixStarted
	<-triageStarted

	shutdownDone := make(chan struct{})
	go func() {
		runner.Shutdown()
		close(shutdownDone)
	}()

	select {
	case <-fixCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("fix-tab-name chore was not cancelled by Shutdown()")
	}
	select {
	case <-triageCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("triage chore was not cancelled by Shutdown()")
	}
	select {
	case <-shutdownDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown() did not return after in-flight chores exited")
	}

	if err := <-fixErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("RunFixTabName err = %v, want context.Canceled", err)
	}
	// Post-shutdown launches are rejected cleanly without spawning new work.
	if _, err := runner.RunFixTabName(context.Background(), FixTabNameRequest{
		TabID: "tab_7kf3m9x2qp4d",
	}); !errors.Is(err, ErrHeadlessChoreBusy) {
		t.Fatalf("post-shutdown RunFixTabName err = %v, want ErrHeadlessChoreBusy", err)
	}
}

func TestHeadlessChoreRunner_ShutdownConcurrentRaceStress(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	const iterations = 25

	for iter := range iterations {
		var seq atomic.Int64
		runner := NewHeadlessChoreRunner(HeadlessChoreRunnerOptions{
			StatePathFn:       func() (string, error) { return statePath, nil },
			MaxConcurrentRuns: func() int { return 8 },
			FixTabNameTimeout: 5 * time.Second,
			TriageTimeout:     5 * time.Second,
			NewRunID: func(now time.Time) (string, error) {
				id := seq.Add(1)
				return fmt.Sprintf("%s-s%03d-%03d", now.Format(runIDTimeLayout), iter, id), nil
			},
			ResolvePresetFn: func(_ context.Context, _ string, _ string, preset string) (string, error) {
				if preset == "fail-resolve" {
					return "", errors.New("resolve failed")
				}
				return "fast", nil
			},
			ExecStreamFn: func(ctx context.Context, _ riff.StreamOptions) (*riff.StreamResult, error) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(2 * time.Millisecond):
					return &riff.StreamResult{Text: "renamed-tab", ExitCode: 0}, nil
				}
			},
			ExecTriageFn: func(ctx context.Context, _ ExecOptions) (ExecResult, error) {
				select {
				case <-ctx.Done():
					return ExecResult{}, ctx.Err()
				case <-time.After(2 * time.Millisecond):
					return ExecResult{ExitCode: 0, Outcome: "ok"}, nil
				}
			},
		})

		var callers sync.WaitGroup
		start := make(chan struct{})
		for g := range 6 {
			callers.Add(1)
			go func(idx int) {
				defer callers.Done()
				<-start
				switch idx % 2 {
				case 0:
					_, _ = runner.RunFixTabName(context.Background(), FixTabNameRequest{
						Scope:        "host_y8m4k2qx7n3p",
						TabID:        "tab_7kf3m9x2qp4d",
						CurrentTitle: "Shell",
					})
				default:
					runID := fmt.Sprintf("2026-01-01T00-00-00Z-t%02d-%02d", iter, idx)
					_ = runner.LaunchTriage(context.Background(), statePath, "host_y8m4k2qx7n3p", "", Record{
						ID:     runID,
						Server: "host_y8m4k2qx7n3p",
						Entry:  "headless-triage",
					})
				}
			}(g)
		}

		callers.Add(1)
		go func() {
			defer callers.Done()
			<-start
			runner.Shutdown()
		}()

		close(start)
		callers.Wait()

		if live := runner.LiveRuns(); len(live) != 0 {
			t.Fatalf("iter %d: expected 0 live runs after Shutdown(), got %+v", iter, live)
		}
	}
}


