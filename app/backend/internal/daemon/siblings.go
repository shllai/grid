package daemon

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"grid/internal/buildid"
	"grid/internal/config"
	"grid/internal/daemon/autostart"
	"grid/internal/selfpath"
	"grid/internal/tmux"
)

const (
	siblingsScopeUnit            = "grid-siblings.scope"
	supervisedServerModeHeadless = "headless"
)

var (
	supervisedServerProbeFn = defaultSupervisedServerHealthy
	siblingSystemdLookPath  = exec.LookPath
	siblingInsideSystemdFn  = InsideSystemd
	siblingServerAliveFn    = tmux.ServerAlive
	siblingRunScopeFn       = defaultRunSiblingScope
	readSelfCgroupFn        = func() ([]byte, error) { return os.ReadFile("/proc/self/cgroup") }
	selfStablePathFn        = selfpath.Stable
	selfLiveLauncherFn      = selfpath.LiveLauncherFor
	selfLookPathFn          = exec.LookPath
	selfHomeDirFn           = os.UserHomeDir
	insideSystemdGOOS       = runtime.GOOS
)

// InsideSystemd reports whether the current Linux process is running inside a
// systemd service unit (via INVOCATION_ID or /proc/self/cgroup).
func InsideSystemd() bool {
	if insideSystemdGOOS != "linux" {
		return false
	}
	if strings.TrimSpace(os.Getenv("INVOCATION_ID")) != "" {
		return true
	}
	data, err := readSelfCgroupFn()
	if err != nil {
		return false
	}
	return isSystemdServiceCgroup(data)
}

func isSystemdServiceCgroup(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		cgPath := strings.TrimSpace(parts[2])
		if cgPath == "" || cgPath == "/" {
			continue
		}
		leaf := path.Base(cgPath)
		if strings.HasSuffix(leaf, ".service") {
			return true
		}
	}
	return false
}

// IsIsolatedRig reports whether the current process runs under a temporary
// test/demo HOME differing from the OS account home.
func IsIsolatedRig() bool {
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" {
		return false
	}
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		return false
	}
	eval := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Clean(r)
		}
		return filepath.Clean(p)
	}
	return eval(home) != eval(u.HomeDir)
}

// gridCLIPath resolves the stable `grid` CLI binary even when called from the
// headless `gridd` server process (whose selfpath.Stable() points to `gridd`).
func gridCLIPath() (string, error) {
	p, err := selfStablePathFn()
	if err != nil {
		return "", err
	}
	cliName := buildid.Current().BinaryName
	if filepath.Base(p) == cliName {
		return p, nil
	}
	sibling := filepath.Join(filepath.Dir(p), cliName)
	if info, serr := os.Stat(sibling); serr == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0 {
		return sibling, nil
	}
	if lp, lerr := selfLookPathFn(cliName); lerr == nil {
		return lp, nil
	}
	return "", fmt.Errorf("%s CLI binary not found next to %s or on PATH", cliName, p)
}

// gridCLILauncherOrPath resolves the Grid-owned launcher symlink when live,
// otherwise falling back to gridCLIPath (never returning `gridd`).
func gridCLILauncherOrPath() (string, error) {
	if home, err := selfHomeDirFn(); err == nil {
		if p, ok := selfLiveLauncherFn(home); ok {
			return p, nil
		}
	}
	return gridCLIPath()
}

func defaultSupervisedServerHealthy(ctx context.Context) bool {
	cfg := config.Load()
	mode, ok, _ := autostart.ProbeLocalHealth(ctx, cfg.Host, cfg.Port)
	return ok && mode == supervisedServerModeHeadless
}

// ServerRunning reports whether either the legacy tmux `grid-daemon` session
// is live OR a local Grid server (such as OS-supervised `gridd`) is answering
// healthy on the configured host:port.
func ServerRunning(ctx context.Context) bool {
	if isRunningCtx(ctx) {
		return true
	}
	return supervisedServerProbeFn(ctx)
}

// IsServerAlive is the context-free form of ServerRunning.
func IsServerAlive() bool {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	return ServerRunning(ctx)
}

// EnsureSiblings best-effort ensures enabled sibling tmux services
// (`grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`) when
// optional `tmux` is available on PATH. Returns silently when tmux is absent.
func EnsureSiblings(_ context.Context) {
	if _, err := daemonTmuxLookPath("tmux"); err != nil {
		return
	}
	ensureCodeServer()
	ensureGUI()
	ensureOpenAIMCP()
	ensureGHHooks()
}

func defaultRunSiblingScope(ctx context.Context, dir string, env []string, tmuxArgs []string) ([]byte, error) {
	// Best-effort reset of any prior failed scope before birthing.
	_, _ = exec.CommandContext(ctx, "systemctl", "--user", "reset-failed", siblingsScopeUnit).CombinedOutput()

	runArgs := []string{
		"--user",
		"--scope",
		"--unit=" + siblingsScopeUnit,
		"--description=Grid sibling services",
		"--property=CollectMode=inactive-or-failed",
		"--",
		"tmux",
	}
	runArgs = append(runArgs, tmuxArgs...)

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "systemd-run", runArgs...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%w: %s", err, msg)
		}
		return out, err
	}
	return out, nil
}

// maybeRunSiblingBirthScope isolates birthing a fresh `grid-daemon` tmux
// server for sibling services inside its own transient systemd scope when
// called from inside a Linux systemd unit. Returns (out, true, nil) on scope
// launch success, or (_, false, _) when direct tmux execution should run.
func maybeRunSiblingBirthScope(ctx context.Context, dir string, env []string, fullArgs []string) ([]byte, bool, error) {
	if !siblingInsideSystemdFn() || IsIsolatedRig() {
		return nil, false, nil
	}
	if _, err := siblingSystemdLookPath("systemd-run"); err != nil {
		return nil, false, nil
	}
	if siblingServerAliveFn(ctx, ActiveServerSocket()) == nil {
		return nil, false, nil
	}
	if dir == "" {
		dir = tmux.ServerBirthDir()
	}
	out, err := siblingRunScopeFn(ctx, dir, env, fullArgs)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}
