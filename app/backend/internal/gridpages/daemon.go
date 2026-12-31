package gridpages

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"grid/internal/apphome"
	"grid/internal/buildid"
	"grid/internal/fsatomic"
	"grid/internal/gmux"
)

// MuxSpawnModeEnv overrides MuxManager's default spawn mode when set.
const MuxSpawnModeEnv = "GRID_MUX_SPAWN_MODE"

// MuxSpawnMode selects how MuxManager launches the host gmuxd engine.
type MuxSpawnMode string

const (
	MuxSpawnAuto    MuxSpawnMode = "auto"
	MuxSpawnSystemd MuxSpawnMode = "systemd"
	MuxSpawnLaunchd MuxSpawnMode = "launchd"
	MuxSpawnDirect  MuxSpawnMode = "direct"
)

// String returns the canonical wire string.
func (m MuxSpawnMode) String() string {
	//exhaustive:enforce
	switch m {
	case MuxSpawnAuto:
		return "auto"
	case MuxSpawnSystemd:
		return "systemd"
	case MuxSpawnLaunchd:
		return "launchd"
	case MuxSpawnDirect:
		return "direct"
	}
	return string(m)
}

// ParseMuxSpawnMode parses a canonical MuxSpawnMode string.
func ParseMuxSpawnMode(s string) (MuxSpawnMode, error) {
	switch s {
	case string(MuxSpawnAuto):
		return MuxSpawnAuto, nil
	case string(MuxSpawnSystemd):
		return MuxSpawnSystemd, nil
	case string(MuxSpawnLaunchd):
		return MuxSpawnLaunchd, nil
	case string(MuxSpawnDirect):
		return MuxSpawnDirect, nil
	default:
		return "", fmt.Errorf("%w: unknown mux spawn mode %q", ErrValidation, s)
	}
}

const (
	defaultDaemonStartTimeout = 5 * time.Second
	defaultDialTimeout        = 2 * time.Second
	daemonPollInterval        = 25 * time.Millisecond
	muxLockTimeout            = 5 * time.Second
	muxLockPoll               = 10 * time.Millisecond
	muxOSCtlTimeout           = 5 * time.Second
	muxOSPreflightTimeout     = 3 * time.Second
	muxMetaFilename           = "gmuxd.meta.json"
	muxPIDFilename            = "gmuxd.pid"
	muxStartLockFilename      = "gmuxd.start.lock"
	muxManagedMarker          = "Managed by gridpages MuxManager"
)

var muxStrippedEnv = map[string]bool{
	"INVOCATION_ID":         true,
	"JOURNAL_STREAM":        true,
	"MANAGERPID":            true,
	"SYSTEMD_EXEC_PID":      true,
	"MEMORY_PRESSURE_WATCH": true,
	"MEMORY_PRESSURE_WRITE": true,
	"XPC_SERVICE_NAME":      true,
	"XPC_FLAGS":             true,
	"OSLogRateLimit":        true,
	"TMUX":                  true,
	"TMUX_PANE":             true,
	"SHLVL":                 true,
	"_":                     true,
}

// MuxMeta is the durable sidecar written atomically beside gmuxd.pid.
type MuxMeta struct {
	PID       int          `json:"pid"`
	SpawnMode MuxSpawnMode `json:"spawn_mode"`
	Unit      string       `json:"unit,omitempty"`
	BinPath   string       `json:"bin_path,omitempty"`
	StartedAt string       `json:"started_at"`
}

// muxOSSys holds injectable OS touchpoints so tests exercise systemd, launchd,
// auto-fallback, and direct modes deterministically on any host.
type muxOSSys struct {
	goos        string
	uid         func() int
	getenv      func(string) string
	environ     func() []string
	lookPath    func(string) (string, error)
	isDir       func(string) bool
	accountHome func() (string, error)
	defaultMux  func() (string, error)
	stateDir    func() (string, error)
	run         func(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, int, error)
	startDirect func(bin string, argv []string, logPath string) (int, error)
	now         func() time.Time
}

func defaultMuxOSSys() muxOSSys {
	return muxOSSys{
		goos:        runtime.GOOS,
		uid:         os.Getuid,
		getenv:      os.Getenv,
		environ:     os.Environ,
		lookPath:    exec.LookPath,
		isDir:       muxIsDir,
		accountHome: muxAccountHome,
		defaultMux:  apphome.MuxDir,
		stateDir:    apphome.StateDir,
		run:         muxExecRun,
		startDirect: muxStartDirect,
		now:         time.Now,
	}
}

func muxIsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func muxAccountHome() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func muxExecRun(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && ctx.Err() == nil {
		return out, exitErr.ExitCode(), nil
	}
	if err != nil {
		return out, -1, err
	}
	return out, 0, nil
}

func muxStartDirect(bin string, argv []string, logPath string) (int, error) {
	// Context is Background intentionally: gmuxd runs detached (Setsid) so
	// it survives Go daemon restarts/shutdowns per Constitution §II & §VI.
	cmd := exec.CommandContext(context.Background(), bin, argv...)
	cmd.Stdin = nil
	logFile, logErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, fileMode)
	if logErr == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	} else {
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return 0, err
	}
	if logFile != nil {
		_ = logFile.Close()
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

// MuxManager supervises the single lazy host gmuxd instance under <state>/mux/.
// Empty workspaces and non-terminal tabs never start gmuxd; running gmuxd
// processes are isolated from gridd's supervision lifecycle via independent
// systemd user units (Linux), independent state-home launchd jobs (macOS), or
// detached Setsid fallback (Constitution II & VI).
type MuxManager struct {
	resolver     gmux.SocketResolver
	muxDir       string
	binPath      string
	dialOpts     gmux.DialOptions
	startTimeout time.Duration
	spawnMode    MuxSpawnMode
	sys          muxOSSys
}

// Compile-time check that *MuxManager satisfies MuxEngine.
var _ MuxEngine = (*MuxManager)(nil)

// NewDefaultMuxManager constructs a MuxManager using apphome.MuxDir() and
// MuxSpawnAuto (honoring GRID_MUX_SPAWN_MODE when set).
func NewDefaultMuxManager() *MuxManager {
	return &MuxManager{
		resolver:     gmux.HostSocketResolver{},
		dialOpts:     gmux.DialOptions{Capabilities: gmux.CapAllV1, ClientName: "grid-pages"},
		startTimeout: defaultDaemonStartTimeout,
		spawnMode:    MuxSpawnAuto,
		sys:          defaultMuxOSSys(),
	}
}

// NewMuxManager constructs a MuxManager rooted at muxDir (used in tests and custom layouts).
// Defaults to MuxSpawnDirect unless overridden via SetSpawnMode or GRID_MUX_SPAWN_MODE.
func NewMuxManager(muxDir, binPath string) *MuxManager {
	return &MuxManager{
		resolver:     gmux.BaseDirSocketResolver{BaseDir: muxDir},
		muxDir:       muxDir,
		binPath:      binPath,
		dialOpts:     gmux.DialOptions{Capabilities: gmux.CapAllV1, ClientName: "grid-pages"},
		startTimeout: defaultDaemonStartTimeout,
		spawnMode:    MuxSpawnDirect,
		sys:          defaultMuxOSSys(),
	}
}

// SetSpawnMode configures the MuxSpawnMode on m.
func (m *MuxManager) SetSpawnMode(mode MuxSpawnMode) {
	m.spawnMode = mode
}

// SystemdHostMuxUnitName returns the deterministic transient systemd unit name
// for the host gmuxd engine (grid-mux.service).
func SystemdHostMuxUnitName() string {
	return buildid.Current().SystemdMuxUnit
}

// LaunchdHostMuxLabel returns the deterministic launchd job label for the
// host gmuxd engine (ai.shll.grid.mux).
func LaunchdHostMuxLabel() string {
	return buildid.Current().LaunchdMuxLabel
}

// SocketPath returns the host gmuxd Unix socket path (<state>/mux/gmux.sock).
func (m *MuxManager) SocketPath() (string, error) {
	return m.resolver.SocketPath()
}

// StateDir returns the host gmuxd state directory (<state>/mux).
func (m *MuxManager) StateDir() (string, error) {
	sockPath, err := m.SocketPath()
	if err != nil {
		return "", err
	}
	return filepath.Dir(sockPath), nil
}

func (m *MuxManager) resolvedStateRoot() (string, error) {
	if m.muxDir != "" {
		return filepath.Dir(m.muxDir), nil
	}
	return m.sys.stateDir()
}

// StartLockPath returns <muxDir>/gmuxd.start.lock.
func (m *MuxManager) StartLockPath() (string, error) {
	dir, err := m.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, muxStartLockFilename), nil
}

// IsSocketPresent reports whether gmux.sock exists without dialing or spawning.
func (m *MuxManager) IsSocketPresent() bool {
	sockPath, err := m.SocketPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(sockPath)
	return err == nil
}

// DialExisting connects to an already-running host gmuxd socket without ever spawning one.
func (m *MuxManager) DialExisting(ctx context.Context) (*gmux.Client, error) {
	sockPath, err := m.SocketPath()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(sockPath); err != nil {
		return nil, err
	}
	dialCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dialCtx, cancel = context.WithTimeout(ctx, defaultDialTimeout)
		defer cancel()
	}
	return gmux.Dial(dialCtx, sockPath, m.dialOpts)
}

// EnsureRunning returns an active HMXP client for the single host gmuxd,
// lazily spawning `gmuxd --state-dir <muxDir> --shards 2` using the resolved
// MuxSpawnMode if not running.
func (m *MuxManager) EnsureRunning(ctx context.Context) (*gmux.Client, error) {
	if c, err := m.tryDialPing(ctx); err == nil {
		return c, nil
	}

	stateDir, err := m.StateDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, dirMode); err != nil {
		return nil, fmt.Errorf("gridpages: mkdir mux state: %w", err)
	}
	lockPath, err := m.StartLockPath()
	if err != nil {
		return nil, err
	}
	unlock, err := fsatomic.AcquireLock(lockPath, muxLockTimeout, muxLockPoll)
	if err != nil {
		return nil, err
	}
	defer unlock()

	// Double-check after acquiring lock in case another caller just spawned gmuxd.
	if c, err := m.tryDialPing(ctx); err == nil {
		return c, nil
	}

	bin, err := m.resolveBinary()
	if err != nil {
		return nil, err
	}
	if err := validateSafeMuxPath("gmuxd binary", bin); err != nil {
		return nil, err
	}
	if err := validateSafeMuxPath("mux state dir", stateDir); err != nil {
		return nil, err
	}

	mode, err := m.resolveEffectiveMode(ctx)
	if err != nil {
		return nil, err
	}

	argv := []string{"--state-dir", stateDir, "--shards", "2"}

	var unit string
	var pid int
	var launched bool

	//exhaustive:enforce
	switch mode {
	case MuxSpawnSystemd:
		unit, err = m.spawnSystemd(ctx, stateDir, bin, argv)
		if err != nil {
			return nil, err
		}
	case MuxSpawnLaunchd:
		unit, err = m.spawnLaunchd(ctx, stateDir, bin, argv)
		if err != nil {
			return nil, err
		}
	case MuxSpawnDirect:
		pid, err = m.sys.startDirect(bin, argv, filepath.Join(stateDir, "gmuxd.log"))
		if err != nil {
			return nil, fmt.Errorf("gridpages: start gmuxd: %w", err)
		}
		launched = true
		writeMuxPIDAndMeta(stateDir, MuxMeta{
			PID:       pid,
			SpawnMode: MuxSpawnDirect,
			BinPath:   bin,
			StartedAt: m.sys.now().UTC().Format(time.RFC3339),
		})
	case MuxSpawnAuto:
		// resolveEffectiveMode always resolves MuxSpawnAuto to a concrete mode.
		return nil, fmt.Errorf("gridpages: internal error resolving auto spawn mode")
	}

	c, err := m.waitForPing(ctx)
	if err != nil {
		return nil, err
	}

	if !launched {
		//exhaustive:enforce
		switch mode {
		case MuxSpawnSystemd:
			pid = m.querySystemdMainPID(ctx, unit)
		case MuxSpawnLaunchd:
			pid = m.queryLaunchdPID(ctx, unit)
		case MuxSpawnAuto, MuxSpawnDirect:
			// Not reached when !launched.
		}
		writeMuxPIDAndMeta(stateDir, MuxMeta{
			PID:       pid,
			SpawnMode: mode,
			Unit:      unit,
			BinPath:   bin,
			StartedAt: m.sys.now().UTC().Format(time.RFC3339),
		})
	}
	return c, nil
}

func (m *MuxManager) waitForPing(ctx context.Context) (*gmux.Client, error) {
	waitTimeout := m.startTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultDaemonStartTimeout
	}
	deadline := time.Now().Add(waitTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	var lastErr error
	for {
		c, err := m.tryDialPing(ctx)
		if err == nil {
			return c, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(daemonPollInterval):
		}
	}
	if lastErr == nil {
		lastErr = errors.New("socket did not become ready")
	}
	return nil, fmt.Errorf("gridpages: timed out waiting for gmuxd: %w", lastErr)
}

func (m *MuxManager) resolveEffectiveMode(ctx context.Context) (MuxSpawnMode, error) {
	mode := m.spawnMode
	if envMode := strings.TrimSpace(m.sys.getenv(MuxSpawnModeEnv)); envMode != "" {
		parsed, err := ParseMuxSpawnMode(envMode)
		if err != nil {
			return "", err
		}
		mode = parsed
	}
	if mode == "" {
		mode = MuxSpawnAuto
	}

	//exhaustive:enforce
	switch mode {
	case MuxSpawnDirect:
		return MuxSpawnDirect, nil
	case MuxSpawnSystemd:
		if err := m.systemdPreflight(ctx); err != nil {
			return "", err
		}
		return MuxSpawnSystemd, nil
	case MuxSpawnLaunchd:
		if err := m.launchdPreflight(ctx); err != nil {
			return "", err
		}
		return MuxSpawnLaunchd, nil
	case MuxSpawnAuto:
		if m.isIsolatedTestRig() {
			return MuxSpawnDirect, nil
		}
		switch m.sys.goos {
		case "linux":
			if m.systemdPreflight(ctx) == nil {
				return MuxSpawnSystemd, nil
			}
		case "darwin":
			if m.launchdPreflight(ctx) == nil {
				return MuxSpawnLaunchd, nil
			}
		}
		return MuxSpawnDirect, nil
	}
	return MuxSpawnDirect, nil
}

func (m *MuxManager) isIsolatedTestRig() bool {
	acctHome, acctErr := m.sys.accountHome()
	home := strings.TrimSpace(m.sys.getenv("HOME"))
	if home != "" && acctErr == nil && acctHome != "" {
		if evalPath(home) != evalPath(acctHome) {
			return true
		}
	}
	if xdg := strings.TrimSpace(m.sys.getenv("XDG_STATE_HOME")); xdg != "" && acctErr == nil && acctHome != "" {
		if evalPath(xdg) != evalPath(filepath.Join(acctHome, ".local", "state")) {
			return true
		}
	}
	if m.muxDir != "" {
		if def, err := m.sys.defaultMux(); err == nil && def != "" && evalPath(m.muxDir) != evalPath(def) {
			return true
		}
	}
	return false
}

func evalPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

func (m *MuxManager) systemdPreflight(ctx context.Context) error {
	if m.sys.goos != "linux" {
		return fmt.Errorf("gridpages: systemd mux spawn requires linux (got %s)", m.sys.goos)
	}
	if !m.sys.isDir("/run/systemd/system") {
		return errors.New("gridpages: /run/systemd/system absent")
	}
	if _, err := m.sys.lookPath("systemd-run"); err != nil {
		return fmt.Errorf("gridpages: systemd-run not found: %w", err)
	}
	if _, err := m.sys.lookPath("systemctl"); err != nil {
		return fmt.Errorf("gridpages: systemctl not found: %w", err)
	}
	out, code, err := m.sys.run(ctx, muxOSPreflightTimeout, "systemctl", "--user", "show-environment")
	if err != nil {
		return fmt.Errorf("gridpages: systemd user manager unreachable: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("gridpages: systemd user manager unreachable (exit %d): %s", code, strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *MuxManager) launchdPreflight(ctx context.Context) error {
	if m.sys.goos != "darwin" {
		return fmt.Errorf("gridpages: launchd mux spawn requires darwin (got %s)", m.sys.goos)
	}
	if _, err := m.sys.lookPath("launchctl"); err != nil {
		return fmt.Errorf("gridpages: launchctl not found: %w", err)
	}
	domain := m.launchdDomain()
	out, code, err := m.sys.run(ctx, muxOSPreflightTimeout, "launchctl", "print", domain)
	if err != nil {
		return fmt.Errorf("gridpages: launchd domain %s unreachable: %w", domain, err)
	}
	if code != 0 {
		return fmt.Errorf("gridpages: launchd domain %s unreachable (exit %d): %s", domain, code, strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *MuxManager) launchdDomain() string {
	return "gui/" + strconv.Itoa(m.sys.uid())
}

func (m *MuxManager) launchdMuxPlistPath(label string) (string, error) {
	stateRoot, err := m.resolvedStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(stateRoot, "launchd", "mux", label+".plist"), nil
}

func (m *MuxManager) spawnSystemd(ctx context.Context, stateDir, bin string, argv []string) (string, error) {
	unit := SystemdHostMuxUnitName()
	if unit == "" {
		return "", errors.New("gridpages: empty systemd mux unit name")
	}
	logPath := filepath.Join(stateDir, "gmuxd.log")
	if err := validateSafeMuxPath("gmuxd log path", logPath); err != nil {
		return "", err
	}

	// Clear any dead/failed prior unit with the same name before launching.
	_, _, _ = m.sys.run(ctx, muxOSCtlTimeout, "systemctl", "--user", "reset-failed", unit)

	runArgs := []string{
		"--user",
		"--no-block",
		"--unit=" + unit,
		"--description=Grid terminal engine",
		"--property=KillMode=process",
		"--property=CollectMode=inactive-or-failed",
		"--property=StandardOutput=append:" + logPath,
		"--property=StandardError=append:" + logPath,
	}
	for _, kv := range cleanMuxEnv(m.sys.environ()) {
		runArgs = append(runArgs, "--setenv="+kv)
	}
	runArgs = append(runArgs, "--", bin)
	runArgs = append(runArgs, argv...)

	out, code, err := m.sys.run(ctx, muxOSCtlTimeout, "systemd-run", runArgs...)
	if err != nil {
		return "", fmt.Errorf("gridpages: systemd-run %s: %w", unit, err)
	}
	if code != 0 {
		return "", fmt.Errorf("gridpages: systemd-run %s failed (exit %d): %s", unit, code, strings.TrimSpace(string(out)))
	}
	return unit, nil
}

func (m *MuxManager) querySystemdMainPID(ctx context.Context, unit string) int {
	out, code, err := m.sys.run(ctx, muxOSCtlTimeout, "systemctl", "--user", "show", unit, "-p", "MainPID", "--value")
	if err != nil || code != 0 {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func (m *MuxManager) spawnLaunchd(ctx context.Context, stateDir, bin string, argv []string) (string, error) {
	label := LaunchdHostMuxLabel()
	if label == "" {
		return "", errors.New("gridpages: empty launchd mux label")
	}
	plistPath, err := m.launchdMuxPlistPath(label)
	if err != nil {
		return "", fmt.Errorf("gridpages: resolve launchd mux plist path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), dirMode); err != nil {
		return "", fmt.Errorf("gridpages: mkdir launchd mux dir: %w", err)
	}
	logPath := filepath.Join(stateDir, "gmuxd.log")
	if err := validateSafeMuxPath("gmuxd log path", logPath); err != nil {
		return "", err
	}

	progArgs := append([]string{bin}, argv...)
	envMap := cleanMuxLaunchdEnvMap(m.sys.getenv)
	plist := renderLaunchdMuxPlist(label, progArgs, logPath, envMap)
	if err := fsatomic.WriteFile(plistPath, plist, fileMode); err != nil {
		return "", fmt.Errorf("gridpages: write launchd mux plist: %w", err)
	}

	service := m.launchdDomain() + "/" + label
	if _, code, err := m.sys.run(ctx, muxOSCtlTimeout, "launchctl", "print", service); err == nil && code == 0 {
		_, _, _ = m.sys.run(ctx, muxOSCtlTimeout, "launchctl", "bootout", service)
	}

	out, code, err := m.sys.run(ctx, muxOSCtlTimeout, "launchctl", "bootstrap", m.launchdDomain(), plistPath)
	if err != nil {
		return "", fmt.Errorf("gridpages: launchctl bootstrap %s: %w", label, err)
	}
	if code != 0 {
		return "", fmt.Errorf("gridpages: launchctl bootstrap %s failed (exit %d): %s", label, code, strings.TrimSpace(string(out)))
	}
	return label, nil
}

func (m *MuxManager) queryLaunchdPID(ctx context.Context, label string) int {
	service := m.launchdDomain() + "/" + label
	out, code, err := m.sys.run(ctx, muxOSCtlTimeout, "launchctl", "print", service)
	if err != nil || code != 0 {
		return 0
	}
	return parseLaunchdPrintPID(out)
}

func parseLaunchdPrintPID(out []byte) int {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "pid ="); ok {
			pid, err := strconv.Atoi(strings.TrimSpace(v))
			if err == nil && pid > 0 {
				return pid
			}
		}
	}
	return 0
}

func cleanMuxEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || muxStrippedEnv[k] {
			continue
		}
		if strings.ContainsAny(k, "\n\r\x00=") || strings.ContainsAny(v, "\n\r\x00") {
			continue
		}
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func cleanMuxLaunchdEnvMap(getenv func(string) string) map[string]string {
	keys := []string{"PATH", "HOME", "XDG_STATE_HOME", "GRID_CONFIG_DIR", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR"}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v := getenv(k); v != "" && !strings.ContainsAny(v, "\n\r\x00") {
			out[k] = v
		}
	}
	return out
}

func renderLaunchdMuxPlist(label string, programArgs []string, logPath string, envVars map[string]string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- ` + muxManagedMarker + ` -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + xmlEscape(label) + `</string>
  <key>ProgramArguments</key>
  <array>
`)
	for _, arg := range programArgs {
		b.WriteString("    <string>" + xmlEscape(arg) + "</string>\n")
	}
	b.WriteString(`  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <false/>
  <key>AbandonProcessGroup</key>
  <true/>
  <key>StandardOutPath</key>
  <string>` + xmlEscape(logPath) + `</string>
  <key>StandardErrorPath</key>
  <string>` + xmlEscape(logPath) + `</string>
`)
	if len(envVars) > 0 {
		keys := make([]string, 0, len(envVars))
		for k := range envVars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		for _, k := range keys {
			b.WriteString("    <key>" + xmlEscape(k) + "</key>\n")
			b.WriteString("    <string>" + xmlEscape(envVars[k]) + "</string>\n")
		}
		b.WriteString("  </dict>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func validateSafeMuxPath(what, p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("gridpages: %s %q must be absolute", what, p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("gridpages: %s %q contains a control character", what, p)
		}
	}
	return nil
}

func writeMuxPIDAndMeta(stateDir string, meta MuxMeta) {
	if meta.PID > 0 {
		_ = fsatomic.WriteFile(filepath.Join(stateDir, muxPIDFilename), []byte(fmt.Sprintf("%d\n", meta.PID)), fileMode)
	}
	if data, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = fsatomic.WriteFile(filepath.Join(stateDir, muxMetaFilename), append(data, '\n'), fileMode)
	}
}

// ReadMuxPID reads gmuxd.pid under stateDir.
func ReadMuxPID(stateDir string) (int, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, muxPIDFilename))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("gridpages: invalid gmuxd.pid in %s", stateDir)
	}
	return pid, nil
}

// ReadMuxMeta reads gmuxd.meta.json under stateDir.
func ReadMuxMeta(stateDir string) (MuxMeta, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, muxMetaFilename))
	if err != nil {
		return MuxMeta{}, err
	}
	var meta MuxMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return MuxMeta{}, err
	}
	return meta, nil
}

func (m *MuxManager) tryDialPing(ctx context.Context) (*gmux.Client, error) {
	pingCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, err := m.DialExisting(pingCtx)
	if err != nil {
		return nil, err
	}
	if _, err := c.Ping(pingCtx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (m *MuxManager) resolveBinary() (string, error) {
	if m.binPath != "" {
		return m.binPath, nil
	}
	bin, err := m.sys.lookPath("gmuxd")
	if err != nil {
		return "", fmt.Errorf("gridpages: locate gmuxd: %w", err)
	}
	return bin, nil
}

// Stop terminates the host gmuxd engine according to its recorded spawn mode
// (stopping its transient systemd unit or launchd job before falling back to
// PID signaling), and removes gmuxd.pid, gmuxd.meta.json, and gmux.sock
// best-effort.
func (m *MuxManager) Stop() error {
	stateDir, err := m.StateDir()
	if err != nil {
		return err
	}
	pidPath := filepath.Join(stateDir, muxPIDFilename)
	metaPath := filepath.Join(stateDir, muxMetaFilename)
	sockPath := filepath.Join(stateDir, "gmux.sock")

	meta, metaErr := ReadMuxMeta(stateDir)
	if metaErr == nil && meta.Unit != "" {
		stopCtx, cancel := context.WithTimeout(context.Background(), muxOSCtlTimeout)
		//exhaustive:enforce
		switch meta.SpawnMode {
		case MuxSpawnSystemd:
			if expected := SystemdHostMuxUnitName(); expected != "" && meta.Unit == expected {
				_, _, _ = m.sys.run(stopCtx, muxOSCtlTimeout, "systemctl", "--user", "stop", expected)
				_, _, _ = m.sys.run(stopCtx, muxOSCtlTimeout, "systemctl", "--user", "reset-failed", expected)
			}
		case MuxSpawnLaunchd:
			if expected := LaunchdHostMuxLabel(); expected != "" && meta.Unit == expected {
				_, _, _ = m.sys.run(stopCtx, muxOSCtlTimeout, "launchctl", "bootout", m.launchdDomain()+"/"+expected)
				if plistPath, perr := m.launchdMuxPlistPath(expected); perr == nil {
					_ = os.Remove(plistPath)
				}
			}
		case MuxSpawnAuto, MuxSpawnDirect:
			// Direct/auto fallback has no external service unit to stop.
		}
		cancel()
	}

	pid, pidErr := ReadMuxPID(stateDir)
	if pidErr != nil && metaErr == nil && meta.PID > 0 {
		pid = meta.PID
		pidErr = nil
	}
	if pidErr != nil {
		if os.IsNotExist(pidErr) {
			_ = os.Remove(metaPath)
			_ = os.Remove(sockPath)
			return nil
		}
		return fmt.Errorf("gridpages: read gmuxd.pid: %w", pidErr)
	}

	if pid > 0 && isMuxProcessAlive(pid) {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if !isMuxProcessAlive(pid) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if isMuxProcessAlive(pid) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
			killDeadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(killDeadline) {
				if !isMuxProcessAlive(pid) {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	}

	_ = os.Remove(pidPath)
	_ = os.Remove(metaPath)
	_ = os.Remove(sockPath)
	return nil
}

func isMuxProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// StopForTest terminates the detached host gmuxd recorded in gmuxd.pid
// (used by test t.Cleanup hooks so no gmuxd processes outlive tests).
func (m *MuxManager) StopForTest() {
	_ = m.Stop()
}
