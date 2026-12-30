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
	"sort"
	"strconv"
	"strings"
	"time"

	"grid/internal/apphome"
	"grid/internal/buildid"
	"grid/internal/config"
	"grid/internal/gmux"
	"grid/internal/gridstore"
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

// DiagnoseTerminalReport summarizes one live/restorable terminal inside an engine.
type DiagnoseTerminalReport struct {
	TerminalID     uint64                      `json:"terminal_id"`
	Incarnation    uint64                      `json:"incarnation"`
	State          gridstore.TerminalLiveState `json:"state"`
	ShellPID       *uint32                     `json:"shell_pid,omitempty"`
	ForegroundPID  *uint32                     `json:"foreground_pid,omitempty"`
	ForegroundComm *string                     `json:"foreground_comm,omitempty"`
	Cwd            string                      `json:"cwd,omitempty"`
}

// DiagnoseEngineReport summarizes one per-workspace gmuxd engine probed offline.
type DiagnoseEngineReport struct {
	MuxID         string                       `json:"mux_id"`
	WorkspaceID   string                       `json:"workspace_id,omitempty"`
	WorkspaceSlug string                       `json:"workspace_slug,omitempty"`
	WorkspaceName string                       `json:"workspace_name,omitempty"`
	Status        gridstore.DaemonEngineStatus `json:"status"`
	Reachable     bool                         `json:"reachable"`
	PID           int                          `json:"pid,omitempty"`
	PIDAlive      *bool                        `json:"pid_alive,omitempty"`
	SocketPresent bool                         `json:"socket_present,omitempty"`
	SpawnMode     gridstore.MuxSpawnMode       `json:"spawn_mode,omitempty"`
	Unit          string                       `json:"unit,omitempty"`
	Error         string                       `json:"error,omitempty"`
	Terminals     []DiagnoseTerminalReport     `json:"terminals,omitempty"`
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
	Engines        []DiagnoseEngineReport   `json:"engines"`
	Siblings       []SiblingStatus          `json:"siblings,omitempty"`
}

type wsMetadata struct {
	id   string
	slug string
	name string
}

// DiagnoseHost inspects supervisor state, port ownership, state.db (read-only),
// mux/* sockets via direct HMXP, sibling tmux sessions, and bounded gridd logs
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
	if opts.LogsDir == "" {
		opts.LogsDir, _ = apphome.LogsDir()
	}
	if opts.ProbeHTTP == nil {
		opts.ProbeHTTP = defaultDiagnoseHTTPProbe
	}
	if opts.FindPortOwner == nil {
		opts.FindPortOwner = defaultDiagnosePortOwner
	}
	if opts.ProbeLegacyDaemon == nil {
		opts.ProbeLegacyDaemon = defaultDiagnoseLegacyDaemon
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
		Engines: []DiagnoseEngineReport{},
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
			if st.LogPath != "" {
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
	wsByMux, expectedMux, hostID, storeState, storeErr := inspectStoreReadOnly(opts.GridDir)
	report.HostID = hostID
	report.StoreState = storeState
	report.StoreError = storeErr

	// 3. Scan mux/* and probe every referenced or on-disk engine over HMXP.
	muxIDs := collectDiagnoseMuxIDs(opts.MuxDir, wsByMux, expectedMux)
	muxMgr := gridstore.NewMuxManager(opts.MuxDir, "")
	for _, muxID := range muxIDs {
		health, terms := gridstore.ProbeMux(ctx, muxMgr, muxID, expectedMux[muxID], opts.AgentStateDir)
		eng := DiagnoseEngineReport{
			MuxID:         muxID,
			Status:        health.Status,
			Reachable:     health.Reachable,
			PID:           health.PID,
			PIDAlive:      health.PIDAlive,
			SocketPresent: health.SocketPresent,
			SpawnMode:     health.SpawnMode,
			Unit:          health.Unit,
			Error:         health.Error,
		}
		if ws, ok := wsByMux[muxID]; ok {
			eng.WorkspaceID = ws.id
			eng.WorkspaceSlug = ws.slug
			eng.WorkspaceName = ws.name
		}
		for _, t := range terms {
			eng.Terminals = append(eng.Terminals, DiagnoseTerminalReport{
				TerminalID:     t.TerminalID,
				Incarnation:    t.Incarnation,
				State:          t.State,
				ShellPID:       t.ShellPID,
				ForegroundPID:  t.ForegroundPID,
				ForegroundComm: t.ForegroundComm,
				Cwd:            t.Cwd,
			})
		}
		report.Engines = append(report.Engines, eng)
	}

	// 4. Optional tmux sibling summary.
	report.Siblings = opts.ProbeSiblings(ctx)

	// 5. Log tail when server is down or failed.
	if !report.Server.Running || (report.Server.Supervisor != nil && report.Server.Supervisor.Active == SuperviseActiveFailed) {
		if sup != nil {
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
	report.Classification, report.Summary, report.RecoveryHint = classifyDiagnosis(report.Server, report.Engines)
	return report, nil
}

func inspectStoreReadOnly(gridDir string) (wsByMux map[string]wsMetadata, expectedMux map[string]bool, hostID string, storeState string, storeErr string) {
	wsByMux = map[string]wsMetadata{}
	expectedMux = map[string]bool{}
	if gridDir == "" {
		return wsByMux, expectedMux, "", "uninitialized", ""
	}
	dbPath := filepath.Join(gridDir, "state.db")
	info, err := os.Stat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return wsByMux, expectedMux, "", "uninitialized", ""
		}
		return wsByMux, expectedMux, "", "error", err.Error()
	}
	if info.IsDir() {
		return wsByMux, expectedMux, "", "corrupt", "state.db is a directory"
	}

	store := gridstore.NewStore(gridDir)
	defer func() { _ = store.Close() }()

	if hid, herr := store.HostID(); herr == nil {
		hostID = hid
	}
	hostDoc, err := store.ReadHost()
	if err != nil {
		var ce *gridstore.CorruptError
		if errors.As(err, &ce) {
			return wsByMux, expectedMux, hostID, "corrupt", ce.Error()
		}
		return wsByMux, expectedMux, hostID, "error", err.Error()
	}
	for _, wsID := range hostDoc.WorkspaceOrder {
		summary := hostDoc.Workspaces[wsID]
		meta := wsMetadata{id: summary.ID, slug: summary.Slug, name: summary.Name}
		if summary.MuxID != "" {
			wsByMux[summary.MuxID] = meta
		}
		doc, rerr := store.ReadWorkspace(wsID)
		if rerr != nil {
			continue
		}
		for _, res := range doc.Resources {
			if res.Kind == gridstore.SurfaceTerminal && res.Terminal != nil && res.Terminal.MuxID != "" {
				expectedMux[res.Terminal.MuxID] = true
				if _, ok := wsByMux[res.Terminal.MuxID]; !ok {
					wsByMux[res.Terminal.MuxID] = meta
				}
			}
		}
	}
	return wsByMux, expectedMux, hostID, "ok", ""
}

func collectDiagnoseMuxIDs(muxDir string, wsByMux map[string]wsMetadata, expectedMux map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id == "" || seen[id] || gmux.ValidateMuxID(id) != nil {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for id := range wsByMux {
		add(id)
	}
	for id := range expectedMux {
		add(id)
	}
	if muxDir != "" {
		if entries, err := os.ReadDir(muxDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					add(e.Name())
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func classifyDiagnosis(srv DiagnoseServerReport, engines []DiagnoseEngineReport) (DiagnosticClassification, string, string) {
	var runningCount, lostCount, liveTermCount int
	var lostMux []string
	for _, e := range engines {
		//exhaustive:enforce
		switch e.Status {
		case gridstore.EngineRunning:
			runningCount++
			liveTermCount += len(e.Terminals)
		case gridstore.EngineLost:
			lostCount++
			lostMux = append(lostMux, e.MuxID)
		case gridstore.EngineUnreachable:
			// Transient timeout / unreachable while PID is alive — not confirmed lost.
		case gridstore.EngineNotStarted:
			// Cleanly idle / not yet spawned.
		}
	}

	bin := buildid.Current().BinaryName
	recoverServerCmd := bin + " daemon start"
	if srv.Supervisor != nil && srv.Supervisor.Registered {
		recoverServerCmd = bin + " daemon supervise start"
	}

	if srv.Running {
		if lostCount > 0 {
			return DiagServerUpEngineLost,
				fmt.Sprintf("real engine loss: server is up, but %d gmuxd engine(s) died (%s)", lostCount, strings.Join(lostMux, ", ")),
				"reconcile/respawn affected terminals from the workspace or inspect gmuxd.log"
		}
		return DiagHealthy,
			fmt.Sprintf("healthy: server running; %d active engine(s), %d terminal(s)", runningCount, liveTermCount),
			""
	}

	if lostCount > 0 {
		return DiagBothDown,
			fmt.Sprintf("server down and %d engine(s) lost (%s); %d engine(s) still running", lostCount, strings.Join(lostMux, ", "), runningCount),
			"restart the server with `" + recoverServerCmd + "` and respawn lost terminals"
	}
	if runningCount > 0 {
		return DiagServerDownEnginesAlive,
			fmt.Sprintf("server loss only: Grid server is down, while %d gmuxd engine(s) and %d terminal(s) remain alive", runningCount, liveTermCount),
			"live terminals are unaffected — reconnect by running `" + recoverServerCmd + "`"
	}
	return DiagIdle,
		"idle: Grid server is stopped and no workspace engines are running",
		"start the server with `" + recoverServerCmd + "`"
}

func diagnoseProbeHost(host string) string {
	switch host {
	case "", "0.0.0.0", "::", "[::]", "[::1]":
		return "127.0.0.1"
	}
	return host
}

func defaultDiagnoseHTTPProbe(ctx context.Context, host string, port int) (string, bool, error) {
	if port <= 0 {
		return "", false, errors.New("invalid port")
	}
	addr := net.JoinHostPort(diagnoseProbeHost(host), strconv.Itoa(port))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/health", nil)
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

func defaultDiagnoseLegacyDaemon(ctx context.Context) (string, bool) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return "", false
	}
	p := buildid.Current()
	tctx, cancel := context.WithTimeout(ctx, diagnoseTmuxTimeout)
	defer cancel()
	out, err := tmux.RunOutput(tctx, []string{"-N", "-L", p.DaemonSocket, "list-sessions", "-F", "#{session_name}"}, tmux.RunOpts{})
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == p.DaemonSession {
			return p.DaemonSession, true
		}
	}
	return "", false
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
