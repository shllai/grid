package autostart

import (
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
	"runtime"
	"strconv"
	"strings"
	"time"

	"grid/internal/apphome"
	"grid/internal/buildid"
	"grid/internal/config"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/gui"
	"grid/internal/ports"
	"grid/internal/tmux"
)

const (
	diagnoseHTTPTimeout     = 800 * time.Millisecond
	diagnosePortTimeout     = 2 * time.Second
	diagnoseTmuxTimeout     = 2 * time.Second
	diagnoseDefaultLogLines = 30
)

// DiagnosticClassification is the closed-set host verdict emitted by DiagnoseHost.
type DiagnosticClassification string

const (
	DiagHealthy                DiagnosticClassification = "healthy"
	DiagServerDownEnginesAlive DiagnosticClassification = "server_down_engines_alive"
	DiagServerUpEngineLost     DiagnosticClassification = "server_up_engine_lost"
	DiagBothDown               DiagnosticClassification = "both_down"
	DiagIdle                   DiagnosticClassification = "idle"
	DiagStoreIncompatible      DiagnosticClassification = "store_incompatible"
	DiagStoreCorrupt           DiagnosticClassification = "store_corrupt"
)

// String returns the canonical wire string.
func (c DiagnosticClassification) String() string {
	//exhaustive:enforce
	switch c {
	case DiagHealthy:
		return "healthy"
	case DiagServerDownEnginesAlive:
		return "server_down_engines_alive"
	case DiagServerUpEngineLost:
		return "server_up_engine_lost"
	case DiagBothDown:
		return "both_down"
	case DiagIdle:
		return "idle"
	case DiagStoreIncompatible:
		return "store_incompatible"
	case DiagStoreCorrupt:
		return "store_corrupt"
	}
	return string(c)
}

// ParseDiagnosticClassification parses a canonical DiagnosticClassification string.
func ParseDiagnosticClassification(s string) (DiagnosticClassification, error) {
	switch s {
	case string(DiagHealthy):
		return DiagHealthy, nil
	case string(DiagServerDownEnginesAlive):
		return DiagServerDownEnginesAlive, nil
	case string(DiagServerUpEngineLost):
		return DiagServerUpEngineLost, nil
	case string(DiagBothDown):
		return DiagBothDown, nil
	case string(DiagIdle):
		return DiagIdle, nil
	case string(DiagStoreIncompatible):
		return DiagStoreIncompatible, nil
	case string(DiagStoreCorrupt):
		return DiagStoreCorrupt, nil
	default:
		return "", fmt.Errorf("autostart: invalid diagnostic classification %q", s)
	}
}

// DiagnoseOptions configures an offline DiagnoseHost run. Zero fields resolve
// against the active config and apphome state directories.
type DiagnoseOptions struct {
	GOOS              string
	Supervisor        SupervisorBackend
	GridDir           string
	MuxDir            string
	AgentStateDir     string
	LogsDir           string
	Host              string
	Port              int
	LogLines          int
	ProbeHTTP         func(ctx context.Context, host string, port int) (serverMode string, ok bool, err error)
	FindPortOwner     func(ctx context.Context, host string, port int) (*ports.PortOwner, error)
	ProbeLegacyDaemon func(ctx context.Context) (session string, running bool)
	ProbeSiblings     func(ctx context.Context) []SiblingStatus
}

// SiblingStatus reports read-only liveness for one sibling service.
type SiblingStatus struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
	Detail  string `json:"detail,omitempty"`
}

// DiagnoseServerReport summarizes the Grid server + OS supervisor state.
type DiagnoseServerReport struct {
	Running             bool             `json:"running"`
	ServerMode          string           `json:"server_mode,omitempty"`
	HTTPHealthy         bool             `json:"http_healthy"`
	Host                string           `json:"host"`
	Port                int              `json:"port"`
	PortOwner           *ports.PortOwner `json:"port_owner,omitempty"`
	LegacyTmuxRunning   bool             `json:"legacy_tmux_running"`
	LegacyTmuxSession   string           `json:"legacy_tmux_session,omitempty"`
	SupervisorSupported bool             `json:"supervisor_supported"`
	Supervisor          *SuperviseStatus `json:"supervisor,omitempty"`
	SupervisorError     string           `json:"supervisor_error,omitempty"`
	LogPath             string           `json:"log_path,omitempty"`
	LogTail             string           `json:"log_tail,omitempty"`
}

// DiagnoseTerminalReport summarizes one live/restorable terminal inside the host
// gmuxd engine using public Grid Pages entity identifiers only.
type DiagnoseTerminalReport struct {
	PageID         string                   `json:"page_id,omitempty"`
	TabID          string                   `json:"tab_id,omitempty"`
	State          gridv2.TerminalLiveState `json:"state"`
	ShellPID       int                      `json:"shell_pid,omitempty"`
	ForegroundPID  int                      `json:"foreground_pid,omitempty"`
	ForegroundComm string                   `json:"foreground_comm,omitempty"`
	Cwd            string                   `json:"cwd,omitempty"`
}

// DiagnoseEngineReport summarizes the single host gmuxd engine probed offline.
type DiagnoseEngineReport struct {
	Status        gridv2.DaemonEngineStatus `json:"status"`
	Reachable     bool                      `json:"reachable"`
	PID           int                       `json:"pid,omitempty"`
	PIDAlive      bool                      `json:"pid_alive,omitempty"`
	SocketPresent bool                      `json:"socket_present,omitempty"`
	SpawnMode     string                    `json:"spawn_mode,omitempty"`
	Unit          string                    `json:"unit,omitempty"`
	Error         string                    `json:"error,omitempty"`
	Terminals     []DiagnoseTerminalReport  `json:"terminals,omitempty"`
}

// DiagnoseReport is the complete offline diagnostic document.
type DiagnoseReport struct {
	Classification DiagnosticClassification `json:"classification"`
	Summary        string                   `json:"summary"`
	RecoveryHint   string                   `json:"recovery_hint,omitempty"`
	StoreState     string                   `json:"store_state"`
	StoreError     string                   `json:"store_error,omitempty"`
	HostID         string                   `json:"host_id,omitempty"`
	Server         DiagnoseServerReport     `json:"server"`
	Engine         DiagnoseEngineReport     `json:"engine"`
	Siblings       []SiblingStatus          `json:"siblings,omitempty"`
}

type diagTerminalOwner struct {
	pageID string
	tabID  string
}

// DiagnoseHost inspects supervisor state, port ownership, state.db (read-only),
// the host mux socket via direct HMXP, sibling tmux sessions, and bounded gridd logs
// completely offline without requiring gridd to be running.
func DiagnoseHost(ctx context.Context, opts DiagnoseOptions) (DiagnoseReport, error) {
	cfg := config.Load()
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.Host == "" {
		opts.Host = cfg.Host
	}
	if opts.Port == 0 {
		opts.Port = cfg.Port
	}
	if opts.LogLines <= 0 {
		opts.LogLines = diagnoseDefaultLogLines
	}
	if opts.GridDir == "" {
		opts.GridDir, _ = apphome.GridDir()
	}
	if opts.MuxDir == "" {
		opts.MuxDir, _ = apphome.MuxDir()
	}
	if opts.AgentStateDir == "" {
		opts.AgentStateDir, _ = apphome.AgentStateDir()
	}
	explicitLogsDir := opts.LogsDir != ""
	if opts.LogsDir == "" {
		opts.LogsDir, _ = apphome.LogsDir()
	}
	if opts.ProbeHTTP == nil {
		opts.ProbeHTTP = ProbeLocalHealth
	}
	if opts.FindPortOwner == nil {
		opts.FindPortOwner = defaultDiagnosePortOwner
	}
	if opts.ProbeLegacyDaemon == nil {
		opts.ProbeLegacyDaemon = probeLegacyTmuxDaemon
	}
	if opts.ProbeSiblings == nil {
		opts.ProbeSiblings = func(pctx context.Context) []SiblingStatus {
			return defaultDiagnoseSiblings(pctx, cfg)
		}
	}

	report := DiagnoseReport{
		StoreState: "uninitialized",
		Server: DiagnoseServerReport{
			Host: opts.Host,
			Port: opts.Port,
		},
	}

	// 1. Server probes (OS supervisor + legacy tmux daemon + port owner + HTTP health).
	sup := opts.Supervisor
	if sup == nil {
		if b, err := SupervisorFor(opts.GOOS); err == nil {
			sup = b
		}
	}
	if sup != nil {
		report.Server.SupervisorSupported = true
		if st, err := sup.Status(ctx); err != nil {
			report.Server.SupervisorError = err.Error()
		} else {
			report.Server.Supervisor = &st
			if !explicitLogsDir && st.LogPath != "" {
				report.Server.LogPath = st.LogPath
			}
		}
	}
	if report.Server.LogPath == "" && opts.LogsDir != "" {
		report.Server.LogPath = filepath.Join(opts.LogsDir, superviseSystemdLogName)
	}

	if sess, ok := opts.ProbeLegacyDaemon(ctx); ok {
		report.Server.LegacyTmuxRunning = true
		report.Server.LegacyTmuxSession = sess
	}
	portCtx, portCancel := context.WithTimeout(ctx, diagnosePortTimeout)
	if owner, err := opts.FindPortOwner(portCtx, opts.Host, opts.Port); err == nil && owner != nil {
		report.Server.PortOwner = owner
	}
	portCancel()

	httpCtx, httpCancel := context.WithTimeout(ctx, diagnoseHTTPTimeout)
	if mode, ok, _ := opts.ProbeHTTP(httpCtx, opts.Host, opts.Port); ok {
		report.Server.HTTPHealthy = true
		report.Server.ServerMode = mode
		report.Server.Running = true
	}
	httpCancel()

	if !report.Server.Running && report.Server.Supervisor != nil && report.Server.Supervisor.Active == SuperviseActiveRunning {
		report.Server.Running = true
	}

	// 2. Read-only state.db inspection (never creates state.db if absent).
	expectedActive, owners, hostID, storeState, storeErr := inspectStoreReadOnly(ctx, opts.GridDir)
	report.HostID = hostID
	report.StoreState = storeState
	report.StoreError = storeErr
	var unusableStore error
	if !report.Server.HTTPHealthy {
		unusableStore = probeUnusableStore(ctx, opts.GridDir)
	}
	if unusableStore != nil {
		markSupervisorFailed(report.Server.Supervisor)
	}

	// 3. Probe the single host gmuxd engine over HMXP (read-only, never spawning).
	muxMgr := gridpages.NewMuxManager(opts.MuxDir, "")
	health, terms := gridpages.ProbeHostMux(ctx, muxMgr, expectedActive, opts.AgentStateDir)
	eng := DiagnoseEngineReport{
		Status:        health.Status,
		Reachable:     health.Reachable,
		PID:           health.PID,
		PIDAlive:      health.PIDAlive,
		SocketPresent: health.SocketPresent,
		SpawnMode:     health.SpawnMode,
		Unit:          health.Unit,
		Error:         health.Error,
	}
	for _, pt := range terms {
		owner := owners[pt.TerminalID]
		eng.Terminals = append(eng.Terminals, DiagnoseTerminalReport{
			PageID:         owner.pageID,
			TabID:          owner.tabID,
			State:          pt.Terminal.State,
			ShellPID:       pt.Terminal.ShellPID,
			ForegroundPID:  pt.Terminal.ForegroundPID,
			ForegroundComm: pt.Terminal.ForegroundComm,
			Cwd:            pt.Terminal.Cwd,
		})
	}
	report.Engine = eng

	// 4. Optional tmux sibling summary.
	report.Siblings = opts.ProbeSiblings(ctx)

	// 5. Log tail when server is down or failed.
	if !report.Server.Running || (report.Server.Supervisor != nil && report.Server.Supervisor.Active == SuperviseActiveFailed) {
		if !explicitLogsDir && sup != nil {
			if tail, err := sup.Logs(ctx, opts.LogLines); err == nil && tail != "" {
				report.Server.LogTail = tail
			}
		}
		if report.Server.LogTail == "" && report.Server.LogPath != "" {
			if tail, err := tailLogFile(report.Server.LogPath, opts.LogLines); err == nil {
				report.Server.LogTail = tail
			}
		}
	}

	// 6. Verdict classification & recovery guidance.
	if unusableStore != nil {
		report.Classification, report.Summary, report.RecoveryHint = classifyUnusableStore(unusableStore, opts.GridDir, report.Server, report.Engine)
	} else {
		report.Classification, report.Summary, report.RecoveryHint = classifyDiagnosis(report.Server, report.Engine)
	}
	return report, nil
}

// probeUnusableStore repeats, read-only, the store check gridd makes at startup
// and returns its error only when retrying gridd cannot succeed.
func probeUnusableStore(ctx context.Context, gridDir string) error {
	if gridDir == "" {
		return nil
	}
	store := gridpages.OpenReadOnlyStore(gridDir, gridpages.StoreOptions{})
	defer func() { _ = store.Close() }()
	if _, err := store.HostID(ctx); gridpages.IsUnusableStoreError(err) {
		return err
	}
	return nil
}

// markSupervisorFailed corrects the supervisor's view of a gridd that gave up on
// state.db: under launchd that exit is 0, which otherwise reads as a clean stop.
// A job that has not run since it was loaded keeps its own status.
func markSupervisorFailed(st *SuperviseStatus) {
	if st == nil || !st.Registered || st.LastExitCode == nil {
		return
	}
	st.Active = SuperviseActiveFailed
	st.LastResult = SuperviseActiveFailed
}

func superviseRecoveryCommand(srv DiagnoseServerReport, verb string) string {
	bin := buildid.Current().BinaryName
	if srv.Supervisor != nil && srv.Supervisor.Registered {
		return bin + " daemon supervise " + verb
	}
	return bin + " daemon " + verb
}

// classifyUnusableStore explains a state.db that gridd refuses to open. Recovery
// keeps the file: moving it aside is the user's decision and never automatic.
func classifyUnusableStore(err error, gridDir string, srv DiagnoseServerReport, eng DiagnoseEngineReport) (DiagnosticClassification, string, string) {
	dbPath := filepath.Join(gridDir, "state.db")
	startCmd := superviseRecoveryCommand(srv, "start")
	moveAside := fmt.Sprintf("stop the server with `%s`, move %s (and state.db-wal and state.db-shm, if present) together to a backup folder, then run `%s`; Grid starts with an empty workspace",
		superviseRecoveryCommand(srv, "stop"), dbPath, startCmd)
	alive := ""
	if eng.Status == gridv2.EngineRunning {
		alive = fmt.Sprintf("; host gmuxd engine and %d terminal(s) remain alive", len(eng.Terminals))
	}

	var schema *gridpages.IncompatibleSchemaError
	if !errors.As(err, &schema) {
		return DiagStoreCorrupt,
			fmt.Sprintf("Grid server cannot start: the saved workspace is damaged (%v)%s", err, alive),
			"to keep the damaged file and start again, " + moveAside
	}
	if schema.StoredVersion > schema.SupportedVersion {
		return DiagStoreIncompatible,
			fmt.Sprintf("Grid server cannot start: the saved workspace was written by a newer Grid (store schema v%d; this version supports v%d)%s", schema.StoredVersion, schema.SupportedVersion, alive),
			fmt.Sprintf("upgrade Grid with `%s update`, then run `%s`", buildid.Current().BinaryName, startCmd)
	}
	origin := fmt.Sprintf("is from an older, incompatible Grid (store schema v%d", schema.StoredVersion)
	if schema.StoredVersion <= 0 {
		origin = "is not in a format this Grid recognizes (no store schema version"
	}
	return DiagStoreIncompatible,
		fmt.Sprintf("Grid server cannot start: the saved workspace %s; this version needs v%d)%s", origin, schema.SupportedVersion, alive),
		"the old workspace cannot be migrated. To keep it as a backup and start again, " + moveAside
}

func inspectStoreReadOnly(ctx context.Context, gridDir string) (expectedActive bool, owners map[uint64]diagTerminalOwner, hostID string, storeState string, storeErr string) {
	owners = make(map[uint64]diagTerminalOwner)
	if gridDir == "" {
		return false, owners, "", "uninitialized", ""
	}
	dbPath := filepath.Join(gridDir, "state.db")
	info, err := os.Stat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, owners, "", "uninitialized", ""
		}
		return false, owners, "", "error", err.Error()
	}
	if info.IsDir() {
		return false, owners, "", "corrupt", "state.db is a directory"
	}

	store := gridpages.OpenReadOnlyStore(gridDir, gridpages.StoreOptions{})
	defer func() { _ = store.Close() }()

	doc, err := store.ReadWorkspace(ctx)
	if err != nil {
		var incompat *gridpages.IncompatibleSchemaError
		if errors.As(err, &incompat) {
			return false, owners, "", "incompatible_schema", incompat.Error()
		}
		var ce *gridpages.CorruptError
		if errors.As(err, &ce) {
			return false, owners, "", "corrupt", ce.Error()
		}
		return false, owners, "", "error", err.Error()
	}
	hostID = doc.HostID

	bindings, err := store.ReadAllTerminalBindings(ctx)
	if err != nil {
		return false, owners, hostID, "error", err.Error()
	}
	for tabID, b := range bindings {
		if b.TerminalID == 0 {
			continue
		}
		expectedActive = true
		pageID := ""
		if tab, ok := doc.Tabs[tabID]; ok {
			pageID = tab.PageID
		}
		owners[b.TerminalID] = diagTerminalOwner{
			pageID: pageID,
			tabID:  tabID,
		}
	}
	return expectedActive, owners, hostID, "ok", ""
}

func classifyDiagnosis(srv DiagnoseServerReport, eng DiagnoseEngineReport) (DiagnosticClassification, string, string) {
	var engineRunning, engineLost bool
	liveTermCount := len(eng.Terminals)
	//exhaustive:enforce
	switch eng.Status {
	case gridv2.EngineRunning:
		engineRunning = true
	case gridv2.EngineLost:
		engineLost = true
	case gridv2.EngineUnreachable:
		// Transient timeout / unreachable while PID is alive — not confirmed lost.
	case gridv2.EngineNotStarted:
		// Cleanly idle / not yet spawned.
	}

	recoverServerCmd := superviseRecoveryCommand(srv, "start")

	if srv.Running {
		if engineLost {
			return DiagServerUpEngineLost,
				"real engine loss: server is up, but the host gmuxd engine died",
				"reconcile/respawn affected terminals from the workspace or inspect gmuxd.log"
		}
		runningCount := 0
		if engineRunning {
			runningCount = 1
		}
		return DiagHealthy,
			fmt.Sprintf("healthy: server running; %d active engine(s), %d terminal(s)", runningCount, liveTermCount),
			""
	}

	if engineLost {
		return DiagBothDown,
			"server down and host gmuxd engine lost",
			"restart the server with `" + recoverServerCmd + "` and respawn lost terminals"
	}
	if engineRunning {
		return DiagServerDownEnginesAlive,
			fmt.Sprintf("server loss only: Grid server is down, while host gmuxd engine and %d terminal(s) remain alive", liveTermCount),
			"live terminals are unaffected — reconnect by running `" + recoverServerCmd + "`"
	}
	return DiagIdle,
		"idle: Grid server is stopped and host gmuxd engine is not running",
		"start the server with `" + recoverServerCmd + "`"
}

func diagnoseProbeHost(host string) string {
	switch host {
	case "", "0.0.0.0", "::", "[::]", "[::1]":
		return "127.0.0.1"
	}
	return host
}

// ProbeLocalHealth probes a local Grid server's GET /api/health endpoint
// under a short bounded timeout, returning its serverMode and whether it
// answered healthy.
func ProbeLocalHealth(ctx context.Context, host string, port int) (string, bool, error) {
	if port <= 0 {
		return "", false, errors.New("invalid port")
	}
	probeCtx, cancel := context.WithTimeout(ctx, diagnoseHTTPTimeout)
	defer cancel()
	addr := net.JoinHostPort(diagnoseProbeHost(host), strconv.Itoa(port))
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+addr+"/api/health", nil)
	if err != nil {
		return "", false, err
	}
	client := &http.Client{Timeout: diagnoseHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", false, err
	}
	var payload struct {
		Status     string `json:"status"`
		ServerMode string `json:"serverMode"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", false, err
	}
	if payload.Status != "ok" && payload.ServerMode == "" {
		return "", false, errors.New("not a grid health response")
	}
	return payload.ServerMode, true, nil
}

func defaultDiagnosePortOwner(ctx context.Context, host string, port int) (*ports.PortOwner, error) {
	return ports.FindPortOwner(ctx, host, port)
}

func defaultDiagnoseSiblings(ctx context.Context, cfg config.Config) []SiblingStatus {
	known := []string{"grid-jobs", "grid-code-server", "grid-gui", "grid-openai-mcp", "grid-gh-hooks"}
	live := map[string]bool{}
	tmuxAvailable := false
	if _, err := exec.LookPath("tmux"); err == nil {
		tmuxAvailable = true
		p := buildid.Current()
		tctx, cancel := context.WithTimeout(ctx, diagnoseTmuxTimeout)
		out, err := tmux.RunOutput(tctx, []string{"-N", "-L", p.DaemonSocket, "list-sessions", "-F", "#{session_name}"}, tmux.RunOpts{})
		cancel()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if name := strings.TrimSpace(line); name != "" {
					live[name] = true
				}
			}
		}
	}

	out := make([]SiblingStatus, 0, len(known))
	for _, name := range known {
		st := SiblingStatus{Name: name, Present: live[name]}
		switch name {
		case "grid-code-server":
			if csPort := cfg.ResolvedCodeServerPort(); csPort > 0 {
				if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(csPort)), 250*time.Millisecond); err == nil {
					_ = conn.Close()
					st.Detail = fmt.Sprintf("port :%d reachable", csPort)
				}
			}
		case "grid-gui":
			if sock, err := gui.SocketPath("host"); err == nil {
				if _, serr := os.Stat(sock); serr == nil {
					st.Detail = "host.sock present"
				}
			}
		}
		if !tmuxAvailable && st.Detail == "" {
			st.Detail = "tmux not installed"
		}
		out = append(out, st)
	}
	return out
}
