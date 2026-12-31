package serverboot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/api"
	"grid/internal/config"
	"grid/internal/cron"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
	"grid/internal/settings"
	"grid/internal/tmux"
)

func TestManagedPollingEnabled(t *testing.T) {
	for _, tc := range []struct {
		name, ver, optIn string
		want             bool
	}{
		{name: "dev default", ver: "dev"},
		{name: "dev opt-in", ver: "dev", optIn: "1", want: true},
		{name: "release default", ver: "1.2.3", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(DevAlwaysOnEnv, tc.optIn)
			if got := ManagedPollingEnabled(tc.ver); got != tc.want {
				t.Errorf("ManagedPollingEnabled(%q) = %v, want %v", tc.ver, got, tc.want)
			}
		})
	}
}

func TestWarnReservedPorts(t *testing.T) {
	buf := new(bytes.Buffer)
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(orig) })

	WarnReservedPorts(config.Config{Port: 21000}, "dev")
	if buf.Len() != 0 {
		t.Errorf("dev build on rig port warned unexpectedly: %s", buf.String())
	}

	WarnReservedPorts(config.Config{Port: 21000}, "1.2.3")
	if !strings.Contains(buf.String(), "daemon :21000") || !strings.Contains(buf.String(), "block=rig") {
		t.Errorf("release build on rig port missing expected warning: %s", buf.String())
	}
}

func TestRepointLauncherAbsentAndForeign(t *testing.T) {
	called := false
	RepointLauncher(false, LauncherHooks{
		LauncherPath: func() (string, error) {
			called = true
			return "", nil
		},
	})
	if called {
		t.Fatal("RepointLauncher(false) must not probe launcher path")
	}

	res, err := RepointLauncherTarget(LauncherHooks{
		LauncherPath: func() (string, error) { return "/tmp/absent", nil },
		Lstat:        func(string) (os.FileInfo, error) { return nil, fs.ErrNotExist },
	}, func() (string, error) { return "/opt/grid", nil })
	if err != nil || res.Status != LauncherAbsent {
		t.Fatalf("absent status = (%v, %v), want LauncherAbsent", res.Status, err)
	}
}

func TestStartGHHooksWatcherSkipsDev(t *testing.T) {
	started := make(chan struct{}, 1)
	watchFn := func(context.Context, time.Duration) { started <- struct{}{} }

	StartGHHooksWatcher(context.Background(), "dev", watchFn)
	select {
	case <-started:
		t.Fatal("dev build must not start gh-hooks watcher")
	case <-time.After(100 * time.Millisecond):
	}

	StartGHHooksWatcher(context.Background(), "1.2.3", watchFn)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("release build did not start gh-hooks watcher")
	}
}

func TestRunIsolatedHeadlessLifecycle(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv(settings.ConfigDirEnv, filepath.Join(tmp, "config"))
	t.Setenv("TMUX_TMPDIR", filepath.Join(tmp, "tmux"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GRID_PORT", "")
	t.Setenv("GRID_HOST", "127.0.0.1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			Version:    "dev",
			ServerMode: api.ServerModeHeadless,
			BindAddr:   "127.0.0.1:0",
			Hooks: Hooks{
				TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
				OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
					readyCh <- addr
				},
			},
		})
	}()

	var addr string
	select {
	case addr = <-readyCh:
	case err := <-errCh:
		t.Fatalf("Run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for serverboot.Run OnServerReady")
	}

	resp, err := http.Get("http://" + addr + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/health status = %d, want 200", resp.StatusCode)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health["serverMode"] != "headless" {
		t.Errorf("serverMode = %v, want headless", health["serverMode"])
	}
	hostObj, _ := health["host"].(map[string]any)
	hostID, _ := hostObj["id"].(string)
	if !strings.HasPrefix(hostID, "host_") {
		t.Errorf("zero-workspace host.id = %q, want durable host_<ULID>", hostID)
	}
	if _, err := os.Stat(filepath.Join(tmp, "state", "grid", "grid", "state.db")); err != nil {
		t.Errorf("expected state.db initialized on zero-workspace start: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(tmp, "state", "grid", "mux")); err == nil && len(entries) != 0 {
		t.Errorf("zero-workspace start must spawn 0 gmuxd engines, found mux entries: %v", entries)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run shutdown error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for serverboot.Run shutdown")
	}
}

func TestRunLauncherRepointSkippedInHeadlessMode(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mode           api.ServerMode
		selfPath       string
		wantRepointed  bool
	}{
		{
			name:          "managed headless gridd leaves CLI launcher untouched",
			mode:          api.ServerModeHeadless,
			selfPath:      "/home/u/.local/share/shll/libexec/grid/1.0.0/gridd",
			wantRepointed: false,
		},
		{
			name:          "managed transition grid serve repairs stale CLI launcher",
			mode:          api.ServerModeTransition,
			selfPath:      "/home/u/.local/share/shll/libexec/grid/1.0.0/grid",
			wantRepointed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("HOME", tmp)
			t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
			t.Setenv(settings.ConfigDirEnv, filepath.Join(tmp, "config"))
			t.Setenv("TMUX_TMPDIR", filepath.Join(tmp, "tmux"))
			t.Setenv("PATH", t.TempDir())
			t.Setenv("GRID_PORT", "")
			t.Setenv("GRID_HOST", "127.0.0.1")

			binDir := filepath.Join(tmp, "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatal(err)
			}
			launcher := filepath.Join(binDir, "grid")
			initialTarget := "/home/u/.local/share/shll/libexec/grid/0.9.0/grid"
			if err := os.Symlink(initialTarget, launcher); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			readyCh := make(chan struct{}, 1)
			errCh := make(chan error, 1)
			go func() {
				errCh <- Run(ctx, Options{
					Version:    "dev",
					ServerMode: tc.mode,
					BindAddr:   "127.0.0.1:0",
					Hooks: Hooks{
						TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
						Launcher: LauncherHooks{
							ResolveSelf:  func() (string, error) { return tc.selfPath, nil },
							LauncherPath: func() (string, error) { return launcher, nil },
						},
						OnServerReady: func(_ context.Context, _ string, _ *api.Server) {
							readyCh <- struct{}{}
						},
					},
				})
			}()

			select {
			case <-readyCh:
			case err := <-errCh:
				t.Fatalf("Run exited early: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for Run")
			}

			cancel()
			if err := <-errCh; err != nil {
				t.Fatalf("Run shutdown error: %v", err)
			}

			gotTarget, err := os.Readlink(launcher)
			if err != nil {
				t.Fatalf("Readlink(%s): %v", launcher, err)
			}
			wantTarget := initialTarget
			if tc.wantRepointed {
				wantTarget = tc.selfPath
			}
			if gotTarget != wantTarget {
				t.Errorf("launcher target = %q, want %q", gotTarget, wantTarget)
			}
		})
	}
}

func TestRunHeadlessInvokesEnsureSiblingsHook(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv(settings.ConfigDirEnv, filepath.Join(tmp, "config"))
	t.Setenv("TMUX_TMPDIR", filepath.Join(tmp, "tmux"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GRID_PORT", "")
	t.Setenv("GRID_HOST", "127.0.0.1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	siblingsCh := make(chan struct{}, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, Options{
			Version:    "dev",
			ServerMode: api.ServerModeHeadless,
			BindAddr:   "127.0.0.1:0",
			Hooks: Hooks{
				TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
				EnsureSiblings:   func(context.Context) { siblingsCh <- struct{}{} },
			},
		})
	}()

	select {
	case <-siblingsCh:
	case err := <-errCh:
		t.Fatalf("Run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for EnsureSiblings hook")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Run shutdown error: %v", err)
	}
}

func TestRunRejectsDuplicateAndSimultaneousStartups(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	stateDir := filepath.Join(tmp, "state")
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv(settings.ConfigDirEnv, filepath.Join(tmp, "config"))
	t.Setenv("TMUX_TMPDIR", filepath.Join(tmp, "tmux"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GRID_PORT", "")
	t.Setenv("GRID_HOST", "127.0.0.1")

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()

	readyCh := make(chan string, 1)
	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- Run(ctx1, Options{
			Version:    "dev",
			ServerMode: api.ServerModeHeadless,
			BindAddr:   "127.0.0.1:0",
			Hooks: Hooks{
				TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
				OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
					readyCh <- addr
				},
			},
		})
	}()

	var addr1 string
	select {
	case addr1 = <-readyCh:
	case err := <-errCh1:
		t.Fatalf("primary Run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for primary serverboot.Run")
	}

	// Verify Schema v3 + sole_writer=server initialized at startup, and locks are held.
	ro := gridpages.OpenReadOnlyStore(filepath.Join(stateDir, "grid", "grid"), gridpages.StoreOptions{})
	meta, err := ro.ReadMetaInfo(context.Background())
	_ = ro.Close()
	if err != nil || meta.SchemaVersion != gridv2.SchemaVersionCurrent || !meta.SoleWriter {
		t.Fatalf("unexpected startup store meta: (%+v, %v)", meta, err)
	}
	if held, err := operator.ProbeStateLock(filepath.Join(stateDir, "grid", "operator", operator.HostStateFileName)); err != nil || !held {
		t.Fatalf("expected operator state lock held at startup: (%v, %v)", held, err)
	}
	if tickHeld, entriesHeld, err := cron.ProbeLocks(filepath.Join(stateDir, "grid", "cron")); err != nil || !tickHeld || !entriesHeld {
		t.Fatalf("expected cron locks held at startup: (%v, %v, %v)", tickHeld, entriesHeld, err)
	}

	// Second startup (transition mode, different port) targeting same state dir MUST fail fast with *WriterLockError.
	err2 := Run(context.Background(), Options{
		Version:    "dev",
		ServerMode: api.ServerModeTransition,
		BindAddr:   "127.0.0.1:0",
		Hooks: Hooks{
			TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
			OnServerReady: func(context.Context, string, *api.Server) {
				t.Error("duplicate startup must never invoke OnServerReady")
			},
		},
	})
	var wle *gridpages.WriterLockError
	if !errors.As(err2, &wle) {
		t.Fatalf("expected *gridpages.WriterLockError on duplicate startup, got %v", err2)
	}
	if wle.Owner == nil || wle.Owner.BindAddr != addr1 || wle.Owner.ServerMode != "headless" {
		t.Fatalf("unexpected WriterLockError owner: %+v (want bind=%s)", wle.Owner, addr1)
	}

	cancel1()
	if err := <-errCh1; err != nil {
		t.Fatalf("primary Run shutdown error: %v", err)
	}

	// Simultaneous race: two fresh Run calls against the same unlocked state dir.
	simRoot := t.TempDir()
	t.Setenv("HOME", simRoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(simRoot, "state"))
	t.Setenv(settings.ConfigDirEnv, filepath.Join(simRoot, "config"))
	t.Setenv("TMUX_TMPDIR", filepath.Join(simRoot, "tmux"))

	raceCtx, raceCancel := context.WithCancel(context.Background())
	defer raceCancel()
	var (
		wg        sync.WaitGroup
		winners   atomic.Int32
		rejected  atomic.Int32
		winnerCh  = make(chan string, 2)
		raceErrCh = make(chan error, 2)
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		mode := api.ServerModeHeadless
		if i == 1 {
			mode = api.ServerModeTransition
		}
		go func(m api.ServerMode) {
			defer wg.Done()
			err := Run(raceCtx, Options{
				Version:    "dev",
				ServerMode: m,
				BindAddr:   "127.0.0.1:0",
				Hooks: Hooks{
					TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
					OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
						winners.Add(1)
						winnerCh <- addr
					},
				},
			})
			raceErrCh <- err
		}(mode)
	}

	select {
	case <-winnerCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for simultaneous Run winner")
	}
	// The loser must fail with *WriterLockError without waiting for raceCancel.
	select {
	case err := <-raceErrCh:
		var lwle *gridpages.WriterLockError
		if !errors.As(err, &lwle) {
			t.Fatalf("simultaneous loser error = %v, want *WriterLockError", err)
		}
		rejected.Add(1)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for simultaneous loser to fail fast")
	}
	raceCancel()
	wg.Wait()

	if winners.Load() != 1 || rejected.Load() != 1 {
		t.Fatalf("simultaneous start winners=%d rejected=%d, want 1/1", winners.Load(), rejected.Load())
	}
}
