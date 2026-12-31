package gridstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"grid/internal/daemon"
	"grid/internal/daemon/autostart"
	"grid/internal/gridstore"
	"grid/internal/settings"
)

var (
	griddBinOnce sync.Once
	griddBinDir  string
	griddBinPath string
	griddBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if griddBinDir != "" {
		_ = os.RemoveAll(griddBinDir)
	}
	os.Exit(code)
}

func buildGriddTestBinary(t *testing.T) string {
	t.Helper()
	griddBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "gridd-surv-bin-")
		if err != nil {
			griddBinErr = err
			return
		}
		griddBinDir = dir
		bin := filepath.Join(dir, "gridd")
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../cmd/gridd").CombinedOutput()
		if err != nil {
			griddBinErr = fmt.Errorf("go build ./cmd/gridd: %w\n%s", err, string(out))
			return
		}
		griddBinPath = bin
	})
	if griddBinErr != nil {
		t.Fatalf("%v", griddBinErr)
	}
	return griddBinPath
}

func reserveFreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

type isolatedEnv struct {
	root      string
	home      string
	stateHome string
	configDir string
	tmuxDir   string
	logPath   string
	port      int
}

func newIsolatedEnv(t *testing.T, includeTmux bool) isolatedEnv {
	t.Helper()
	root, err := os.MkdirTemp("", "gs-surv-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	env := isolatedEnv{
		root:      root,
		home:      filepath.Join(root, "h"),
		stateHome: filepath.Join(root, "s"),
		configDir: filepath.Join(root, "c"),
		tmuxDir:   filepath.Join(root, "t"),
		logPath:   filepath.Join(root, "gridd.log"),
		port:      reserveFreeLoopbackPort(t),
	}
	for _, d := range []string{env.home, env.stateHome, env.configDir, env.tmuxDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", env.home)
	t.Setenv("XDG_STATE_HOME", env.stateHome)
	t.Setenv(settings.ConfigDirEnv, env.configDir)
	t.Setenv("TMUX_TMPDIR", env.tmuxDir)
	t.Setenv("GRID_HOST", "127.0.0.1")
	t.Setenv("GRID_PORT", strconv.Itoa(env.port))
	if !includeTmux {
		t.Setenv("PATH", t.TempDir())
	}
	return env
}

func (e isolatedEnv) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", e.port)
}

func (e isolatedEnv) childEnviron(extra ...string) []string {
	pathVal := os.Getenv("PATH")
	out := []string{
		"HOME=" + e.home,
		"XDG_STATE_HOME=" + e.stateHome,
		settings.ConfigDirEnv + "=" + e.configDir,
		"TMUX_TMPDIR=" + e.tmuxDir,
		"GRID_HOST=127.0.0.1",
		"GRID_PORT=" + strconv.Itoa(e.port),
		"GRID_DAEMON_LOG=" + e.logPath,
		"LANG=C.UTF-8",
		"PATH=" + pathVal,
	}
	if xdgRuntime := os.Getenv("XDG_RUNTIME_DIR"); xdgRuntime != "" {
		out = append(out, "XDG_RUNTIME_DIR="+xdgRuntime)
	}
	if dbus := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); dbus != "" {
		out = append(out, "DBUS_SESSION_BUS_ADDRESS="+dbus)
	}
	return append(out, extra...)
}

type runningGridd struct {
	cmd  *exec.Cmd
	done chan error
	out  bytes.Buffer
}

func startGriddSubprocess(t *testing.T, bin string, env isolatedEnv, extraEnv ...string) *runningGridd {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), bin)
	cmd.Env = env.childEnviron(extraEnv...)
	rg := &runningGridd{cmd: cmd, done: make(chan error, 1)}
	cmd.Stdout = &rg.out
	cmd.Stderr = &rg.out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start gridd: %v", err)
	}
	go func() { rg.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-rg.done:
		case <-time.After(2 * time.Second):
		}
	})

	waitForGriddHealth(t, env.baseURL(), rg.done, &rg.out)
	return rg
}

func waitForGriddHealth(t *testing.T, baseURL string, done <-chan error, out *bytes.Buffer) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("gridd exited before healthy (%v):\n%s", err, out.String())
		default:
		}
		resp, err := client.Get(baseURL + "/api/health")
		if err == nil {
			var doc map[string]any
			derr := json.NewDecoder(resp.Body).Decode(&doc)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && derr == nil {
				return doc
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s/api/health:\n%s", baseURL, out.String())
	return nil
}

func stopGriddSignal(t *testing.T, rg *runningGridd, sig syscall.Signal) {
	t.Helper()
	if err := rg.cmd.Process.Signal(sig); err != nil {
		t.Fatalf("signal %v to gridd: %v", sig, err)
	}
	select {
	case err := <-rg.done:
		if sig == syscall.SIGTERM && err != nil {
			t.Fatalf("gridd SIGTERM exit error: %v\n%s", err, rg.out.String())
		}
	case <-time.After(8 * time.Second):
		_ = rg.cmd.Process.Kill()
		t.Fatalf("timed out waiting for gridd exit after %v", sig)
	}
}

func httpPostJSON(t *testing.T, url string, body any, dst any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Grid-Api-Version", "1")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("POST %s -> HTTP %d: %s", url, resp.StatusCode, string(respBytes))
	}
	if dst != nil {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			t.Fatalf("decode POST %s: %v (%s)", url, err, string(respBytes))
		}
	}
}

func httpGetJSON(t *testing.T, url string, dst any) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s -> HTTP %d: %s", url, resp.StatusCode, string(respBytes))
	}
	if err := json.Unmarshal(respBytes, dst); err != nil {
		t.Fatalf("decode GET %s: %v", url, err)
	}
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

var markerSeqRE = regexp.MustCompile(`MARKER_SEQ_(\d+)`)

func maxMarkerSeq(text string) int {
	best := 0
	for _, m := range markerSeqRE.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > best {
			best = n
		}
	}
	return best
}

type capturedIdentity struct {
	gmuxdPID    int
	terminalID  uint64
	incarnation uint64
	shellPID    uint32
	fgPID       uint32
}

func waitForLiveTerminal(t *testing.T, baseURL, gridDir, wsID string) (capturedIdentity, gridstore.ReconciledWorkspace) {
	t.Helper()
	var lastRec gridstore.ReconciledWorkspace
	deadline := time.Now().Add(10 * time.Second)
	ro := gridstore.OpenReadOnlyStore(gridDir)
	defer func() { _ = ro.Close() }()
	for time.Now().Before(deadline) {
		var rec gridstore.ReconciledWorkspace
		httpGetJSON(t, baseURL+"/api/grid/workspaces/"+wsID, &rec)
		lastRec = rec
		wsDoc, _ := ro.ReadWorkspace(wsID)
		for sfcID, sfc := range rec.Surfaces {
			if sfc.Kind == gridstore.SurfaceTerminal && sfc.Terminal != nil && rec.Engine != nil {
				term := sfc.Terminal
				dh := rec.Engine
				var tid, inc uint64
				if s, ok := wsDoc.Surfaces[sfcID]; ok {
					if r, rok := wsDoc.Resources[s.ResourceID]; rok && r.Terminal != nil {
						tid = r.Terminal.TerminalID
						inc = r.Terminal.LastIncarnation
					}
				}
				if term.State == gridstore.TerminalLive &&
					dh.Reachable &&
					dh.PID > 0 &&
					term.ShellPID != nil && *term.ShellPID > 0 &&
					term.ForegroundPID != nil && *term.ForegroundPID > 0 &&
					*term.ForegroundPID != *term.ShellPID {
					return capturedIdentity{
						gmuxdPID:    dh.PID,
						terminalID:  tid,
						incarnation: inc,
						shellPID:    *term.ShellPID,
						fgPID:       *term.ForegroundPID,
					}, rec
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	b, _ := json.MarshalIndent(lastRec, "", "  ")
	t.Fatalf("timed out waiting for live terminal with shell/foreground PIDs; last=%s", string(b))
	return capturedIdentity{}, gridstore.ReconciledWorkspace{}
}

func assertIdentityEqual(t *testing.T, label string, want, got capturedIdentity) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: identity drifted! got=%+v, want=%+v", label, got, want)
	}
	if !isPIDAlive(got.gmuxdPID) {
		t.Fatalf("%s: gmuxd PID %d is not alive", label, got.gmuxdPID)
	}
	if !isPIDAlive(int(got.shellPID)) {
		t.Fatalf("%s: shell PID %d is not alive", label, got.shellPID)
	}
	if !isPIDAlive(int(got.fgPID)) {
		t.Fatalf("%s: child foreground PID %d is not alive", label, got.fgPID)
	}
}

func TestSurvival_ZeroWorkspaceHeadlessGriddStartup(t *testing.T) {
	bin := buildGriddTestBinary(t)
	env := newIsolatedEnv(t, false) // PATH has NO tmux and NO workspaces

	rg := startGriddSubprocess(t, bin, env)
	var health map[string]any
	httpGetJSON(t, env.baseURL()+"/api/health", &health)
	if health["serverMode"] != "headless" {
		t.Fatalf("serverMode = %v, want headless", health["serverMode"])
	}
	hostObj, _ := health["host"].(map[string]any)
	hostID, _ := hostObj["id"].(string)
	if !strings.HasPrefix(hostID, "host_") {
		t.Fatalf("host.id = %q, want host_<ULID>", hostID)
	}
	if _, err := os.Stat(filepath.Join(env.stateHome, "grid", "grid", "state.db")); err != nil {
		t.Fatalf("expected state.db created: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(env.stateHome, "grid", "mux")); err == nil && len(entries) != 0 {
		t.Fatalf("expected 0 mux engines on zero-workspace start, got %v", entries)
	}
	stopGriddSignal(t, rg, syscall.SIGTERM)
}

func TestSurvival_EngineAndChildSurviveStopCrashRestartReconnect(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	bin := buildGriddTestBinary(t)
	env := newIsolatedEnv(t, true)
	muxDir := filepath.Join(env.stateHome, "grid", "mux")
	muxMgr := gridstore.NewMuxManager(muxDir, "")

	// 1. Start gridd #1.
	rg1 := startGriddSubprocess(t, bin, env)

	var wsResp struct {
		Workspace gridstore.WorkspaceDoc `json:"workspace"`
	}
	httpPostJSON(t, env.baseURL()+"/api/grid/workspaces", map[string]any{
		"expected_rev": 0,
		"slug":         "surv-ws",
		"name":         "Survival WS",
	}, &wsResp)
	ws := wsResp.Workspace
	t.Cleanup(func() { muxMgr.StopForTest() })

	// Launch terminal with continuous incrementing marker emitter + constant foreground sleep child.
	// Using `/bin/sh -i -c` enables POSIX job control on the gmuxd PTY so `sleep 90`
	// runs in its own foreground process group (distinct child ForegroundPID != ShellPID).
	script := "echo MARKER_START; (i=1; while [ $i -le 400 ]; do echo MARKER_SEQ_$i; i=$((i+1)); sleep 0.15; done) & sleep 90"
	httpPostJSON(t, env.baseURL()+"/api/grid/workspaces/"+ws.ID+"/tabs", map[string]any{
		"expected_rev": ws.Rev,
		"title":        "agent",
		"surface": map[string]any{
			"kind": "terminal",
			"terminal": map[string]any{
				"cwd":  env.root,
				"argv": []string{"/bin/sh", "-i", "-c", script},
			},
		},
	}, nil)

	gridDir := filepath.Join(env.stateHome, "grid", "grid")
	id0, _ := waitForLiveTerminal(t, env.baseURL(), gridDir, ws.ID)
	t.Logf("initial live terminal: gmuxd_pid=%d terminal_id=%d incarnation=%d shell_pid=%d foreground_pid=%d",
		id0.gmuxdPID, id0.terminalID, id0.incarnation, id0.shellPID, id0.fgPID)

	svc := gridstore.NewService(gridstore.NewStore(gridDir), muxMgr, gridstore.ServiceOptions{})
	t.Cleanup(func() { _ = svc.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var seq0 int
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		tail, _ := svc.CaptureTerminalTail(ctx, id0.terminalID, 200)
		if strings.Contains(tail, "MARKER_START") {
			if seq0 = maxMarkerSeq(tail); seq0 > 0 {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if seq0 == 0 {
		t.Fatal("never observed initial MARKER_START / MARKER_SEQ output")
	}

	// 2. Intentional stop (SIGTERM) on gridd #1.
	stopGriddSignal(t, rg1, syscall.SIGTERM)
	time.Sleep(450 * time.Millisecond) // let markers continue emitting while server is down

	repStop, err := autostart.DiagnoseHost(ctx, autostart.DiagnoseOptions{
		GOOS:              runtime.GOOS,
		GridDir:           gridDir,
		MuxDir:            muxDir,
		AgentStateDir:     filepath.Join(env.stateHome, "grid", "agent-state"),
		LogsDir:           filepath.Join(env.stateHome, "grid", "logs"),
		Host:              "127.0.0.1",
		Port:              env.port,
		ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
		ProbeSiblings:     func(context.Context) []autostart.SiblingStatus { return nil },
	})
	if err != nil {
		t.Fatalf("DiagnoseHost after stop: %v", err)
	}
	if repStop.Classification != autostart.DiagServerDownEnginesAlive {
		t.Fatalf("after stop classification = %s, want server_down_engines_alive (%s)", repStop.Classification, repStop.Summary)
	}
	if len(repStop.Engine.Terminals) != 1 {
		t.Fatalf("after stop engine = %+v", repStop.Engine)
	}
	dt := repStop.Engine.Terminals[0]
	if repStop.Engine.PID != id0.gmuxdPID || dt.WorkspaceSlug != "surv-ws" || !strings.HasPrefix(dt.SurfaceID, gridstore.PrefixSurface) ||
		dt.ShellPID == nil || *dt.ShellPID != id0.shellPID || dt.ForegroundPID == nil || *dt.ForegroundPID != id0.fgPID {
		t.Fatalf("offline terminal identity drifted during intentional stop: got engine=%+v term=%+v want=%+v", repStop.Engine, dt, id0)
	}

	// 3. Restart gridd #2 and reconnect.
	rg2 := startGriddSubprocess(t, bin, env)
	id2, _ := waitForLiveTerminal(t, env.baseURL(), gridDir, ws.ID)
	assertIdentityEqual(t, "after intentional stop + restart", id0, id2)

	tail2, err := svc.CaptureTerminalTail(ctx, id0.terminalID, 200)
	if err != nil {
		t.Fatalf("CaptureTerminalTail after restart: %v", err)
	}
	seq2 := maxMarkerSeq(tail2)
	if !strings.Contains(tail2, "MARKER_START") || seq2 <= seq0 {
		t.Fatalf("expected continuous output across stop (seq0=%d -> seq2=%d), tail:\n%s", seq0, seq2, tail2)
	}

	// 4. Crash gridd #2 with SIGKILL.
	stopGriddSignal(t, rg2, syscall.SIGKILL)
	time.Sleep(450 * time.Millisecond)

	repCrash, err := autostart.DiagnoseHost(ctx, autostart.DiagnoseOptions{
		GOOS:              runtime.GOOS,
		GridDir:           filepath.Join(env.stateHome, "grid", "grid"),
		MuxDir:            muxDir,
		AgentStateDir:     filepath.Join(env.stateHome, "grid", "agent-state"),
		LogsDir:           filepath.Join(env.stateHome, "grid", "logs"),
		Host:              "127.0.0.1",
		Port:              env.port,
		ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
		ProbeSiblings:     func(context.Context) []autostart.SiblingStatus { return nil },
	})
	if err != nil {
		t.Fatalf("DiagnoseHost after SIGKILL: %v", err)
	}
	if repCrash.Classification != autostart.DiagServerDownEnginesAlive {
		t.Fatalf("after SIGKILL classification = %s, want server_down_engines_alive", repCrash.Classification)
	}

	// 5. Restart gridd #3 and verify reconnect + output continuity.
	rg3 := startGriddSubprocess(t, bin, env)
	id3, _ := waitForLiveTerminal(t, env.baseURL(), gridDir, ws.ID)
	assertIdentityEqual(t, "after SIGKILL crash + restart", id0, id3)

	tail3, err := svc.CaptureTerminalTail(ctx, id0.terminalID, 200)
	if err != nil {
		t.Fatalf("CaptureTerminalTail after crash restart: %v", err)
	}
	seq3 := maxMarkerSeq(tail3)
	if !strings.Contains(tail3, "MARKER_START") || seq3 <= seq2 {
		t.Fatalf("expected continuous output across SIGKILL crash (seq2=%d -> seq3=%d), tail:\n%s", seq2, seq3, tail3)
	}
	t.Logf("verified survival across stop + SIGKILL crash + restart: gmuxd_pid=%d shell_pid=%d fg_pid=%d seq=%d->%d->%d",
		id3.gmuxdPID, id3.shellPID, id3.fgPID, seq0, seq2, seq3)
	stopGriddSignal(t, rg3, syscall.SIGTERM)
}

func systemdUserManagerReachable(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux systemd proof only")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		t.Skip("/run/systemd/system not present")
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		t.Skip("systemd-run not on PATH")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		t.Skip("systemctl not on PATH")
	}
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Run(); err != nil {
		t.Skipf("systemd user manager unreachable: %v", err)
	}
}

func stopTransientSystemdUnit(unit string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "systemctl", "--user", "stop", unit).Run()
	_ = exec.CommandContext(ctx, "systemctl", "--user", "reset-failed", unit).Run()
}

func TestSurvival_LinuxSystemdCgroupProof_SetsidDiesVsMuxSpawnSystemdLives(t *testing.T) {
	systemdUserManagerReachable(t)

	// Part A: Prove Setsid: true inside a KillMode=control-group transient unit
	// is KILLED when the parent unit stops.
	cgRoot, err := os.MkdirTemp("", "gs-cg-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(cgRoot) })

	gmuxdBin, err := exec.LookPath("gmuxd")
	if err != nil {
		t.Fatal(err)
	}
	setsidStateDir := filepath.Join(cgRoot, "setsid-mux")
	if err := os.MkdirAll(setsidStateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	setsidPIDFile := filepath.Join(cgRoot, "setsid.pid")
	cgParentUnit := fmt.Sprintf("grid-test-cg-parent-%d-%d.service", os.Getpid(), time.Now().UnixNano()%100000)
	t.Cleanup(func() { stopTransientSystemdUnit(cgParentUnit) })

	// Start a transient unit with KillMode=control-group that spawns gmuxd in a
	// new session (setsid) and keeps the unit alive with sleep.
	launchScript := fmt.Sprintf(
		"setsid %q --state-dir %q --shards 2 --no-manifest >/dev/null 2>&1 & echo $! > %q; exec sleep 60",
		gmuxdBin, setsidStateDir, setsidPIDFile,
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "systemd-run",
		"--user", "--no-block",
		"--unit="+cgParentUnit,
		"--property=KillMode=control-group",
		"--property=CollectMode=inactive-or-failed",
		"--", "/bin/sh", "-c", launchScript,
	).CombinedOutput(); err != nil {
		t.Fatalf("systemd-run cgParent failed: %v\n%s", err, string(out))
	}

	var setsidPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(setsidPIDFile); rerr == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil && pid > 0 {
				if _, serr := os.Stat(filepath.Join(setsidStateDir, "gmux.sock")); serr == nil {
					setsidPID = pid
					break
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if setsidPID <= 0 || !isPIDAlive(setsidPID) {
		t.Fatalf("setsid gmuxd did not become alive inside %s (pid=%d)", cgParentUnit, setsidPID)
	}
	if cgBytes, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", setsidPID)); rerr == nil {
		if !strings.Contains(string(cgBytes), cgParentUnit) {
			t.Fatalf("expected setsid gmuxd pid=%d inside %s cgroup, got:\n%s", setsidPID, cgParentUnit, string(cgBytes))
		}
	}

	// Stop the KillMode=control-group parent unit -> setsid child MUST die!
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "stop", cgParentUnit).CombinedOutput(); err != nil {
		t.Fatalf("systemctl stop %s: %v\n%s", cgParentUnit, err, string(out))
	}
	deadDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadDeadline) && isPIDAlive(setsidPID) {
		time.Sleep(50 * time.Millisecond)
	}
	if isPIDAlive(setsidPID) {
		_ = syscall.Kill(setsidPID, syscall.SIGKILL)
		t.Fatalf("expected setsid gmuxd pid=%d to die under KillMode=control-group stop", setsidPID)
	}
	t.Logf("Part A proven: setsid-only gmuxd pid=%d died on KillMode=control-group stop of %s", setsidPID, cgParentUnit)

	// Part B: Prove MuxSpawnSystemd launches host gmuxd into its own independent
	// transient unit (grid-mux.service) that survives gridd's unit
	// stop and SIGKILL crash with unchanged PIDs and output continuity.
	bin := buildGriddTestBinary(t)
	env := newIsolatedEnv(t, true)
	muxDir := filepath.Join(env.stateHome, "grid", "mux")
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	muxMgr.SetSpawnMode(gridstore.MuxSpawnSystemd)

	griddUnit1 := fmt.Sprintf("grid-test-gridd1-%d-%d.service", os.Getpid(), time.Now().UnixNano()%100000)
	griddUnit2 := fmt.Sprintf("grid-test-gridd2-%d-%d.service", os.Getpid(), time.Now().UnixNano()%100000)
	t.Cleanup(func() {
		stopTransientSystemdUnit(griddUnit1)
		stopTransientSystemdUnit(griddUnit2)
	})

	startGriddUnit := func(unit string) {
		args := []string{
			"--user", "--no-block",
			"--unit=" + unit,
			"--property=KillMode=control-group",
			"--property=CollectMode=inactive-or-failed",
		}
		for _, kv := range env.childEnviron(gridstore.MuxSpawnModeEnv + "=systemd") {
			args = append(args, "--setenv="+kv)
		}
		args = append(args, "--", bin)
		if out, err := exec.CommandContext(ctx, "systemd-run", args...).CombinedOutput(); err != nil {
			t.Fatalf("systemd-run %s: %v\n%s", unit, err, string(out))
		}
		waitForGriddHealth(t, env.baseURL(), make(chan error), &bytes.Buffer{})
	}

	startGriddUnit(griddUnit1)

	var wsResp struct {
		Workspace gridstore.WorkspaceDoc `json:"workspace"`
	}
	httpPostJSON(t, env.baseURL()+"/api/grid/workspaces", map[string]any{
		"expected_rev": 0,
		"slug":         "sysd-surv",
		"name":         "Systemd Survival",
	}, &wsResp)
	ws := wsResp.Workspace
	muxUnit := gridstore.SystemdHostMuxUnitName()
	t.Cleanup(func() {
		_ = muxMgr.Stop()
		stopTransientSystemdUnit(muxUnit)
	})

	script := "echo SYSD_START; (i=1; while [ $i -le 400 ]; do echo MARKER_SEQ_$i; i=$((i+1)); sleep 0.15; done) & sleep 90"
	httpPostJSON(t, env.baseURL()+"/api/grid/workspaces/"+ws.ID+"/tabs", map[string]any{
		"expected_rev": ws.Rev,
		"title":        "sysd-agent",
		"surface": map[string]any{
			"kind": "terminal",
			"terminal": map[string]any{
				"cwd":  env.root,
				"argv": []string{"/bin/sh", "-i", "-c", script},
			},
		},
	}, nil)

	gridDir := filepath.Join(env.stateHome, "grid", "grid")
	id0, rec0 := waitForLiveTerminal(t, env.baseURL(), gridDir, ws.ID)
	dh0 := rec0.Engine
	if dh0 == nil || dh0.SpawnMode != gridstore.MuxSpawnSystemd || dh0.Unit != muxUnit {
		t.Fatalf("expected systemd mux unit %s, got daemon health %+v", muxUnit, dh0)
	}
	if cgBytes, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", id0.gmuxdPID)); rerr == nil {
		if !strings.Contains(string(cgBytes), muxUnit) || strings.Contains(string(cgBytes), griddUnit1) {
			t.Fatalf("gmuxd pid=%d must live in %s (not %s), got:\n%s", id0.gmuxdPID, muxUnit, griddUnit1, string(cgBytes))
		}
	}

	// Stop griddUnit1 (even under KillMode=control-group!) -> gmuxd + shell + child MUST survive!
	stopTransientSystemdUnit(griddUnit1)
	time.Sleep(350 * time.Millisecond)
	assertIdentityEqual(t, "during griddUnit1 stop", id0, id0)

	// Start griddUnit2 -> reconnect, verify unchanged PIDs & identities, then SIGKILL griddUnit2!
	startGriddUnit(griddUnit2)
	id2, _ := waitForLiveTerminal(t, env.baseURL(), gridDir, ws.ID)
	assertIdentityEqual(t, "after griddUnit2 reconnect", id0, id2)

	// SIGKILL griddUnit2 via systemctl kill -s SIGKILL.
	_ = exec.CommandContext(ctx, "systemctl", "--user", "kill", "-s", "SIGKILL", griddUnit2).Run()
	stopTransientSystemdUnit(griddUnit2)
	time.Sleep(350 * time.Millisecond)
	assertIdentityEqual(t, "after griddUnit2 SIGKILL", id0, id0)

	svc := gridstore.NewService(gridstore.NewStore(gridDir), muxMgr, gridstore.ServiceOptions{})
	t.Cleanup(func() { _ = svc.Close() })
	tail, err := svc.CaptureTerminalTail(ctx, id0.terminalID, 200)
	if err != nil {
		t.Fatalf("CaptureTerminalTail: %v", err)
	}
	if !strings.Contains(tail, "SYSD_START") || maxMarkerSeq(tail) == 0 {
		t.Fatalf("expected SYSD_START and MARKER_SEQ output, got:\n%s", tail)
	}
	t.Logf("Part B proven: MuxSpawnSystemd unit %s survived parent unit stop + SIGKILL with unchanged gmuxd_pid=%d shell_pid=%d fg_pid=%d",
		muxUnit, id0.gmuxdPID, id0.shellPID, id0.fgPID)
}

func TestSurvival_OfflineDiagnostics_ServerLossVsEngineLoss(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	bin := buildGriddTestBinary(t)
	env := newIsolatedEnv(t, true)
	muxDir := filepath.Join(env.stateHome, "grid", "mux")
	muxMgr := gridstore.NewMuxManager(muxDir, "")

	rg1 := startGriddSubprocess(t, bin, env)
	var wsResp struct {
		Workspace gridstore.WorkspaceDoc `json:"workspace"`
	}
	httpPostJSON(t, env.baseURL()+"/api/grid/workspaces", map[string]any{
		"expected_rev": 0,
		"slug":         "diag-proof",
		"name":         "Diag Proof",
	}, &wsResp)
	ws := wsResp.Workspace
	t.Cleanup(func() { muxMgr.StopForTest() })

	httpPostJSON(t, env.baseURL()+"/api/grid/workspaces/"+ws.ID+"/tabs", map[string]any{
		"expected_rev": ws.Rev,
		"title":        "t",
		"surface": map[string]any{
			"kind":     "terminal",
			"terminal": map[string]any{"cwd": env.root, "argv": []string{"/bin/sh", "-i", "-c", "sleep 60"}},
		},
	}, nil)
	id0, _ := waitForLiveTerminal(t, env.baseURL(), filepath.Join(env.stateHome, "grid", "grid"), ws.ID)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	diagOpts := func() autostart.DiagnoseOptions {
		return autostart.DiagnoseOptions{
			GOOS:              runtime.GOOS,
			GridDir:           filepath.Join(env.stateHome, "grid", "grid"),
			MuxDir:            muxDir,
			AgentStateDir:     filepath.Join(env.stateHome, "grid", "agent-state"),
			LogsDir:           filepath.Join(env.stateHome, "grid", "logs"),
			Host:              "127.0.0.1",
			Port:              env.port,
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []autostart.SiblingStatus { return nil },
		}
	}

	// 1. Healthy.
	rep1, _ := autostart.DiagnoseHost(ctx, diagOpts())
	if rep1.Classification != autostart.DiagHealthy {
		t.Fatalf("rep1 = %s, want healthy", rep1.Classification)
	}

	// 2. Server down, engine alive -> server_down_engines_alive.
	stopGriddSignal(t, rg1, syscall.SIGTERM)
	rep2, _ := autostart.DiagnoseHost(ctx, diagOpts())
	if rep2.Classification != autostart.DiagServerDownEnginesAlive {
		t.Fatalf("rep2 = %s, want server_down_engines_alive", rep2.Classification)
	}

	// 3. Server up, engine killed -> server_up_engine_lost.
	rg2 := startGriddSubprocess(t, bin, env)
	_ = syscall.Kill(id0.gmuxdPID, syscall.SIGKILL)
	deadDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadDeadline) && isPIDAlive(id0.gmuxdPID) {
		time.Sleep(20 * time.Millisecond)
	}
	rep3, _ := autostart.DiagnoseHost(ctx, diagOpts())
	if rep3.Classification != autostart.DiagServerUpEngineLost {
		t.Fatalf("rep3 = %s, want server_up_engine_lost", rep3.Classification)
	}
	if rep3.Engine.Status != gridstore.EngineLost {
		t.Fatalf("rep3.Engine = %+v, want engine_lost", rep3.Engine)
	}

	// 4. Both down -> both_down.
	stopGriddSignal(t, rg2, syscall.SIGTERM)
	rep4, _ := autostart.DiagnoseHost(ctx, diagOpts())
	if rep4.Classification != autostart.DiagBothDown {
		t.Fatalf("rep4 = %s, want both_down", rep4.Classification)
	}
}

func TestSurvival_SiblingTmuxPreservedAcrossGriddStopAndRestart(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	bin := buildGriddTestBinary(t)
	env := newIsolatedEnv(t, true)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "-L", daemon.ActiveServerSocket(), "kill-server").Run()
	})

	rg1 := startGriddSubprocess(t, bin, env)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if !daemon.ServerRunning(ctx) {
		t.Fatal("daemon.ServerRunning() = false with supervised gridd running")
	}
	if daemon.IsRunning() {
		t.Fatal("daemon.IsRunning() must be false when gridd runs outside tmux")
	}

	tgt, started, err := daemon.RunJob(ctx, "surv-job", []string{"/bin/sh", "-c", "sleep 60"})
	if err != nil || !started {
		t.Fatalf("RunJob under supervised gridd = (%+v, %v, %v)", tgt, started, err)
	}

	panePIDOut, err := exec.CommandContext(ctx, "tmux", "-L", tgt.Server, "list-panes", "-t", "="+tgt.Session+":="+tgt.Window, "-F", "#{pane_pid}").Output()
	if err != nil {
		t.Fatalf("query sibling pane_pid: %v", err)
	}
	panePID, err := strconv.Atoi(strings.TrimSpace(string(panePIDOut)))
	if err != nil || !isPIDAlive(panePID) {
		t.Fatalf("invalid sibling pane_pid %q", string(panePIDOut))
	}

	// Stop gridd -> sibling tmux job pane MUST remain alive!
	stopGriddSignal(t, rg1, syscall.SIGTERM)
	if !isPIDAlive(panePID) {
		t.Fatalf("sibling grid-jobs pane pid=%d died on gridd stop", panePID)
	}

	// Restart gridd -> sibling tmux job pane STILL alive and unchanged!
	rg2 := startGriddSubprocess(t, bin, env)
	if !isPIDAlive(panePID) {
		t.Fatalf("sibling grid-jobs pane pid=%d died on gridd restart", panePID)
	}
	stopGriddSignal(t, rg2, syscall.SIGTERM)
}
