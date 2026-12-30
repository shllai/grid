package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerRunning_RecognizesSupervisedHTTPHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","serverMode":"headless"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := strings.Cut(u.Host, ":")
	t.Setenv("GRID_HOST", host)
	t.Setenv("GRID_PORT", port)
	// Point serverSocket at a nonexistent test socket so isRunningCtx is false.
	origSocket := serverSocket
	serverSocket = "grid-test-absent-sock"
	t.Cleanup(func() { serverSocket = origSocket })
	t.Setenv("TMUX_TMPDIR", t.TempDir())

	if !ServerRunning(context.Background()) {
		t.Fatal("ServerRunning() = false, want true when supervised /api/health is healthy")
	}

	// Non-Grid HTTP listener must not pass as healthy Grid server.
	nonGrid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer nonGrid.Close()
	u2, _ := url.Parse(nonGrid.URL)
	host2, port2, _ := strings.Cut(u2.Host, ":")
	t.Setenv("GRID_HOST", host2)
	t.Setenv("GRID_PORT", port2)

	if ServerRunning(context.Background()) {
		t.Fatal("ServerRunning() = true for 503 non-healthy listener, want false")
	}

	// Foreground transition `grid serve` (`serverMode: "transition"`) without a
	// legacy tmux `grid-daemon` session must NOT satisfy supervised ServerRunning.
	transitionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","serverMode":"transition"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer transitionSrv.Close()
	u3, _ := url.Parse(transitionSrv.URL)
	host3, port3, _ := strings.Cut(u3.Host, ":")
	t.Setenv("GRID_HOST", host3)
	t.Setenv("GRID_PORT", port3)

	if ServerRunning(context.Background()) {
		t.Fatal("ServerRunning() = true for transition serverMode without tmux daemon, want false")
	}
}

func TestRunJob_SucceedsUnderSupervisedServerWithoutTmuxDaemonSession(t *testing.T) {
	origSocket := serverSocket
	serverSocket = "grid-test-sup-jobs"
	t.Cleanup(func() { serverSocket = origSocket })
	t.Setenv("TMUX_TMPDIR", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","serverMode":"headless"}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	host, port, _ := strings.Cut(u.Host, ":")
	t.Setenv("GRID_HOST", host)
	t.Setenv("GRID_PORT", port)

	origSessionExists := jobSessionExists
	origRunTmux := jobRunTmux
	origRunTmuxOut := jobRunTmuxOutput
	origValidate := jobValidateExe
	t.Cleanup(func() {
		jobSessionExists = origSessionExists
		jobRunTmux = origRunTmux
		jobRunTmuxOutput = origRunTmuxOut
		jobValidateExe = origValidate
	})

	jobSessionExists = func(context.Context, string) bool { return false }
	jobValidateExe = func([]string) error { return nil }
	var calls [][]string
	jobRunTmuxOutput = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		return []byte("@42\n"), nil
	}
	jobRunTmux = func(_ context.Context, args ...string) error {
		calls = append(calls, args)
		return nil
	}

	tgt, started, err := RunJob(context.Background(), "supjob", []string{"/bin/echo", "hi"})
	if err != nil {
		t.Fatalf("RunJob under supervised server failed: %v", err)
	}
	if !started || tgt.WindowID != "@42" || tgt.Session != JobsSessionName {
		t.Fatalf("RunJob target = (%+v, started=%v)", tgt, started)
	}
}

func TestEnsureSiblings_SilentNoOpWhenTmuxAbsent(t *testing.T) {
	origLook := daemonTmuxLookPath
	origCodeExists := codeServerSessionExists
	t.Cleanup(func() {
		daemonTmuxLookPath = origLook
		codeServerSessionExists = origCodeExists
	})

	daemonTmuxLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	codeServerSessionExists = func(context.Context) bool {
		t.Fatal("EnsureSiblings must not probe tmux when tmux is absent")
		return false
	}

	EnsureSiblings(context.Background())
}

func TestMaybeRunSiblingBirthScope(t *testing.T) {
	origInside := siblingInsideSystemdFn
	origLook := siblingSystemdLookPath
	origAlive := siblingServerAliveFn
	origRun := siblingRunScopeFn
	t.Cleanup(func() {
		siblingInsideSystemdFn = origInside
		siblingSystemdLookPath = origLook
		siblingServerAliveFn = origAlive
		siblingRunScopeFn = origRun
	})

	t.Run("uses scope when inside systemd and server absent", func(t *testing.T) {
		siblingInsideSystemdFn = func() bool { return true }
		siblingSystemdLookPath = func(string) (string, error) { return "/usr/bin/systemd-run", nil }
		siblingServerAliveFn = func(context.Context, string) error { return errors.New("no server") }
		var gotArgs []string
		siblingRunScopeFn = func(_ context.Context, _ string, _ []string, tmuxArgs []string) ([]byte, error) {
			gotArgs = tmuxArgs
			return []byte("@9\n"), nil
		}

		out, ok, err := maybeRunSiblingBirthScope(context.Background(), "", nil, []string{"-L", "grid-daemon", "new-session", "-d"})
		if err != nil || !ok || string(out) != "@9\n" {
			t.Fatalf("got (%q, %v, %v), want (@9, true, nil)", out, ok, err)
		}
		if len(gotArgs) == 0 || gotArgs[0] != "-L" {
			t.Errorf("unexpected tmuxArgs: %v", gotArgs)
		}
	})

	t.Run("skips scope when tmux server already alive", func(t *testing.T) {
		siblingInsideSystemdFn = func() bool { return true }
		siblingSystemdLookPath = func(string) (string, error) { return "/usr/bin/systemd-run", nil }
		siblingServerAliveFn = func(context.Context, string) error { return nil }
		siblingRunScopeFn = func(context.Context, string, []string, []string) ([]byte, error) {
			t.Fatal("must not wrap in scope when server is already alive")
			return nil, nil
		}

		_, ok, err := maybeRunSiblingBirthScope(context.Background(), "", nil, []string{"-L", "grid-daemon", "new-session", "-d"})
		if err != nil || ok {
			t.Fatalf("got (%v, %v), want (false, nil)", ok, err)
		}
	})

	t.Run("falls back cleanly when systemd-run missing", func(t *testing.T) {
		siblingInsideSystemdFn = func() bool { return true }
		siblingSystemdLookPath = func(string) (string, error) { return "", exec.ErrNotFound }

		_, ok, err := maybeRunSiblingBirthScope(context.Background(), "", nil, []string{"-L", "grid-daemon", "new-session", "-d"})
		if err != nil || ok {
			t.Fatalf("got (%v, %v), want (false, nil)", ok, err)
		}
	})
}

func TestInsideSystemd_CgroupDetectionWhenInvocationIDUnset(t *testing.T) {
	origGOOS := insideSystemdGOOS
	origRead := readSelfCgroupFn
	t.Cleanup(func() {
		insideSystemdGOOS = origGOOS
		readSelfCgroupFn = origRead
	})
	insideSystemdGOOS = "linux"
	t.Setenv("INVOCATION_ID", "")

	cases := []struct {
		name   string
		cgroup string
		want   bool
	}{
		{"gridd.service leaf", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/gridd.service\n", true},
		{"system slice service", "1:name=systemd:/system.slice/grid.service\n", true},
		{"interactive user session scope under user@1000.service", "0::/user.slice/user-1000.slice/user@1000.service/session-12.scope\n", false},
		{"tmux scope under app.slice", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/tmux-spawn-1.scope\n", false},
		{"root cgroup", "0::/\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readSelfCgroupFn = func() ([]byte, error) { return []byte(tc.cgroup), nil }
			if got := InsideSystemd(); got != tc.want {
				t.Errorf("InsideSystemd() = %v, want %v (cgroup=%q)", got, tc.want, tc.cgroup)
			}
		})
	}

	// Prove cgroup detection with INVOCATION_ID unset drives maybeRunSiblingBirthScope.
	origLook := siblingSystemdLookPath
	origAlive := siblingServerAliveFn
	origRun := siblingRunScopeFn
	t.Cleanup(func() {
		siblingSystemdLookPath = origLook
		siblingServerAliveFn = origAlive
		siblingRunScopeFn = origRun
	})
	readSelfCgroupFn = func() ([]byte, error) {
		return []byte("0::/user.slice/user-1000.slice/user@1000.service/app.slice/gridd.service\n"), nil
	}
	siblingSystemdLookPath = func(string) (string, error) { return "/usr/bin/systemd-run", nil }
	siblingServerAliveFn = func(context.Context, string) error { return errors.New("not alive") }
	scopeCalled := false
	siblingRunScopeFn = func(context.Context, string, []string, []string) ([]byte, error) {
		scopeCalled = true
		return nil, nil
	}
	_, ok, err := maybeRunSiblingBirthScope(context.Background(), "", nil, []string{"-L", "grid-daemon", "new-session", "-d"})
	if err != nil || !ok || !scopeCalled {
		t.Fatalf("expected cgroup-detected systemd scope birth; got ok=%v scopeCalled=%v err=%v", ok, scopeCalled, err)
	}
}

func TestCodeServerSelfPath_ResolvesGridCLIWhenRunningAsGridd(t *testing.T) {
	origStable := selfStablePathFn
	origLauncher := selfLiveLauncherFn
	origLook := selfLookPathFn
	origHome := selfHomeDirFn
	t.Cleanup(func() {
		selfStablePathFn = origStable
		selfLiveLauncherFn = origLauncher
		selfLookPathFn = origLook
		selfHomeDirFn = origHome
	})

	dir := t.TempDir()
	griddBin := filepath.Join(dir, "gridd")
	gridBin := filepath.Join(dir, "grid")
	if err := os.WriteFile(griddBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gridBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	selfHomeDirFn = func() (string, error) { return dir, nil }
	selfLiveLauncherFn = func(string) (string, bool) { return "", false }
	selfStablePathFn = func() (string, error) { return griddBin, nil }
	selfLookPathFn = func(string) (string, error) { return "", exec.ErrNotFound }

	got, err := codeServerSelfPath()
	if err != nil {
		t.Fatalf("codeServerSelfPath() error = %v", err)
	}
	if got != gridBin {
		t.Errorf("codeServerSelfPath() = %q, want sibling grid CLI %q (never gridd)", got, gridBin)
	}

	// When sibling grid is missing and PATH has no grid, must error rather than returning gridd.
	_ = os.Remove(gridBin)
	if gotBad, err := codeServerSelfPath(); err == nil {
		t.Fatalf("expected error when grid CLI absent, got %q", gotBad)
	}
}
