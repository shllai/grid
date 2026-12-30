package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"grid/internal/buildid"
	"grid/internal/config"
	"grid/internal/selfpath"
	"grid/internal/tmux"
)

const (
	siblingsScopeUnit      = "grid-siblings.scope"
	healthProbeBodyMaxByte = 4096
)

var (
	supervisedServerProbeFn = defaultSupervisedServerHealthy
	siblingSystemdLookPath  = exec.LookPath
	siblingInsideSystemdFn  = defaultInsideSystemd
	siblingServerAliveFn    = tmux.ServerAlive
	siblingRunScopeFn       = defaultRunSiblingScope
)

func defaultInsideSystemd() bool {
	return runtime.GOOS == "linux" && strings.TrimSpace(os.Getenv("INVOCATION_ID")) != ""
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
	p, err := selfpath.Stable()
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
	if lp, lerr := exec.LookPath(cliName); lerr == nil {
		return lp, nil
	}
	return p, nil
}

func defaultSupervisedServerHealthy(ctx context.Context) bool {
	cfg := config.Load()
	if cfg.Port <= 0 {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, portProbeTimeout)
	defer cancel()

	addr := net.JoinHostPort(probeHost(cfg.Host), strconv.Itoa(cfg.Port))
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+addr+"/api/health", nil)
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: portProbeTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, healthProbeBodyMaxByte))
	if err != nil {
		return false
	}
	var payload struct {
		Status     string `json:"status"`
		ServerMode string `json:"serverMode"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	return payload.Status == "ok" || payload.ServerMode != ""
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
