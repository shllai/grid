package gridstore

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"grid/internal/gmux"
)

const (
	reconcileDialTimeout = 2 * time.Second
	reconcileRPCTimeout  = 3 * time.Second
)

// ViewerSummary is an ephemeral view subscription summary injected from api.GmuxViewerRegistry.
type ViewerSummary struct {
	ClientID     string    `json:"client_id"`
	TargetID     string    `json:"target_id"`
	IsOwner      bool      `json:"is_owner"`
	Priority     string    `json:"priority"`
	Device       string    `json:"device,omitempty"`
	Peer         string    `json:"peer,omitempty"`
	ConnectedAt  time.Time `json:"connected_at"`
	LastActiveAt time.Time `json:"last_active_at"`
}

// ViewerLookup provides active viewer summaries for a public entity targetID (sfc_<ULID>).
type ViewerLookup interface {
	ViewersFor(targetID string) []ViewerSummary
}

// ServiceProbes provides optional host availability probes for non-terminal surfaces.
type ServiceProbes struct {
	CodeServerAvailable func(ctx context.Context) bool
	GUIAvailable        func(ctx context.Context) bool
}

// DaemonHealth reports the host gmuxd engine state during read-only
// reconciliation without spawning gmuxd.
type DaemonHealth struct {
	Reachable     bool               `json:"reachable"`
	Status        DaemonEngineStatus `json:"status,omitempty"`
	PID           int                `json:"pid,omitempty"`
	PIDAlive      *bool              `json:"pid_alive,omitempty"`
	SocketPresent bool               `json:"socket_present,omitempty"`
	SpawnMode     MuxSpawnMode       `json:"spawn_mode,omitempty"`
	Unit          string             `json:"unit,omitempty"`
	Error         string             `json:"error,omitempty"`
}

// ReconciledHost is the response returned by ReconcileHost.
type ReconciledHost struct {
	StoreState StoreHealth               `json:"store_state"`
	Error      string                    `json:"error,omitempty"`
	Path       string                    `json:"path,omitempty"`
	Host       HostDoc                   `json:"host"`
	Workspaces []ReconciledHostWorkspace `json:"workspaces"`
}

// ReconciledHostWorkspace summarizes one workspace on the host without spawning gmuxd.
type ReconciledHostWorkspace struct {
	ID         string      `json:"id"`
	Slug       string      `json:"slug"`
	Name       string      `json:"name"`
	DefaultCwd string      `json:"default_cwd,omitempty"`
	Ephemeral  bool        `json:"ephemeral,omitempty"`
	Protected  bool        `json:"protected,omitempty"`
	StoreState StoreHealth `json:"store_state"`
	Error      string      `json:"error,omitempty"`
	Path       string      `json:"path,omitempty"`
	Rev        int64       `json:"rev,omitempty"`
	TabCount   int         `json:"tab_count"`
	MuxRunning bool        `json:"mux_running"`
}

// ReconciledTerminal carries the joined durable + live gmuxd + agent-sidecar state
// without exposing private engine or terminal identifiers.
type ReconciledTerminal struct {
	State           TerminalLiveState  `json:"state"`
	Cols            uint16             `json:"cols,omitempty"`
	Rows            uint16             `json:"rows,omitempty"`
	Title           string             `json:"title,omitempty"`
	ExitCode        *int32             `json:"exit_code,omitempty"`
	Signal          *uint32            `json:"signal,omitempty"`
	Cwd             string             `json:"cwd,omitempty"`
	Argv            []string           `json:"argv,omitempty"`
	ShellPID        *uint32            `json:"shell_pid,omitempty"`
	ForegroundPID   *uint32            `json:"foreground_pid,omitempty"`
	ForegroundComm  *string            `json:"foreground_comm,omitempty"`
	Labels          map[string]string  `json:"labels,omitempty"`
	OwnerConnected  bool               `json:"owner_connected,omitempty"`
	SubscriberCount uint32             `json:"subscriber_count,omitempty"`
	Viewers         []ViewerSummary    `json:"viewers,omitempty"`
	Agent           *AgentStateSidecar `json:"agent,omitempty"`
	ManifestCwd     string             `json:"manifest_cwd,omitempty"`
	ManifestArgv    []string           `json:"manifest_argv,omitempty"`
}

// ProbedTerminal pairs an internal gmuxd terminal_id with its public ReconciledTerminal
// for offline host diagnostics (never serialized directly to HTTP responses).
type ProbedTerminal struct {
	TerminalID uint64
	Terminal   ReconciledTerminal
}

// ReconciledSurface carries reconciled runtime state for one Surface.
type ReconciledSurface struct {
	Surface
	State    SurfaceLiveState    `json:"state,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Terminal *ReconciledTerminal `json:"terminal,omitempty"`
}

// ReconciledWorkspace joins WorkspaceDoc with live host gmuxd, manifest.json,
// viewers, and agent sidecars.
type ReconciledWorkspace struct {
	StoreState StoreHealth                  `json:"store_state"`
	Error      string                       `json:"error,omitempty"`
	Path       string                       `json:"path,omitempty"`
	Workspace  *WorkspaceDoc                `json:"workspace,omitempty"`
	Surfaces   map[string]ReconciledSurface `json:"surfaces,omitempty"`
	Engine     *DaemonHealth                `json:"engine,omitempty"`
}

// gmuxManifest mirrors gmuxd's read-only manifest.json schema.
type gmuxManifest struct {
	SchemaVersion int                 `json:"schema_version"`
	Terminals     []gmuxManifestEntry `json:"terminals"`
}

type gmuxManifestEntry struct {
	TerminalID  uint64            `json:"terminal_id"`
	Incarnation uint64            `json:"incarnation"`
	Cwd         string            `json:"cwd"`
	Argv        []string          `json:"argv"`
	Cols        uint16            `json:"cols"`
	Rows        uint16            `json:"rows"`
	Labels      map[string]string `json:"labels"`
}

type muxSnapshot struct {
	health    DaemonHealth
	terminals map[uint64]gmux.TerminalInfo
	details   map[uint64]gmux.TerminalDetails
	manifest  map[uint64]gmuxManifestEntry
	agents    map[uint64]AgentStateSidecar
}

// ReconcileHost reads host state and each workspace's disk metadata without ever spawning gmuxd.
func (sv *Service) ReconcileHost(ctx context.Context) (ReconciledHost, error) {
	host, err := sv.store.ReadHost()
	if err != nil {
		var ce *CorruptError
		if errors.As(err, &ce) {
			return ReconciledHost{
				StoreState: StoreCorrupt,
				Error:      ce.Error(),
				Path:       ce.Path,
			}, nil
		}
		return ReconciledHost{}, err
	}

	muxRunning := sv.isMuxReachable(ctx)
	out := ReconciledHost{
		StoreState: StoreOK,
		Host:       host,
		Workspaces: make([]ReconciledHostWorkspace, 0, len(host.WorkspaceOrder)),
	}
	for _, wsID := range host.WorkspaceOrder {
		summary := host.Workspaces[wsID]
		entry := ReconciledHostWorkspace{
			ID:         summary.ID,
			Slug:       summary.Slug,
			Name:       summary.Name,
			StoreState: StoreOK,
			MuxRunning: muxRunning,
		}
		wsDoc, rerr := sv.store.ReadWorkspace(wsID)
		if rerr != nil {
			var ce *CorruptError
			if errors.As(rerr, &ce) {
				entry.StoreState = StoreCorrupt
				entry.Error = ce.Error()
				entry.Path = ce.Path
			} else {
				entry.StoreState = StoreCorrupt
				entry.Error = rerr.Error()
			}
		} else {
			entry.Rev = wsDoc.Rev
			entry.TabCount = len(wsDoc.TabOrder)
			entry.DefaultCwd = wsDoc.DefaultCwd
			entry.Ephemeral = wsDoc.Ephemeral
			entry.Protected = wsDoc.Protected
		}
		out.Workspaces = append(out.Workspaces, entry)
	}
	return out, nil
}

func (sv *Service) isMuxReachable(ctx context.Context) bool {
	if sv.mux == nil || !sv.mux.IsSocketPresent() {
		return false
	}
	dctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	c, err := sv.mux.DialExisting(dctx)
	if err != nil {
		return false
	}
	defer c.Close()
	_, err = c.Ping(dctx)
	return err == nil
}

// ReconcileWorkspace reads wsIDOrSlug fresh from state.db and joins it with
// existing host gmuxd terminals (never spawning gmuxd), manifest.json, viewer
// registry, and agent-state sidecars.
func (sv *Service) ReconcileWorkspace(ctx context.Context, wsIDOrSlug string) (ReconciledWorkspace, error) {
	wsID, err := sv.store.ResolveWorkspaceID(wsIDOrSlug)
	if err != nil {
		return ReconciledWorkspace{}, err
	}
	doc, err := sv.store.ReadWorkspace(wsID)
	if err != nil {
		var ce *CorruptError
		if errors.As(err, &ce) {
			return ReconciledWorkspace{
				StoreState: StoreCorrupt,
				Error:      ce.Error(),
				Path:       ce.Path,
			}, nil
		}
		return ReconciledWorkspace{}, err
	}

	expectActive := hasTerminalResource(doc)
	var snap muxSnapshot
	var engine *DaemonHealth
	if expectActive || hasHostMuxDiskState(sv.mux) {
		snap = sv.probeHostMux(ctx, expectActive)
		h := snap.health
		engine = &h
	}

	surfaces := make(map[string]ReconciledSurface, len(doc.Surfaces))
	for id, sfc := range doc.Surfaces {
		res := doc.Resources[sfc.ResourceID]
		surfaces[id] = sv.reconcileSurface(ctx, sfc, res, snap)
	}

	return ReconciledWorkspace{
		StoreState: StoreOK,
		Workspace:  &doc,
		Surfaces:   surfaces,
		Engine:     engine,
	}, nil
}

func hasTerminalResource(doc WorkspaceDoc) bool {
	for _, res := range doc.Resources {
		if res.Kind == SurfaceTerminal && res.Terminal != nil {
			return true
		}
	}
	return false
}

func hasHostMuxDiskState(mux *MuxManager) bool {
	if mux == nil {
		return false
	}
	if mux.IsSocketPresent() {
		return true
	}
	stateDir, err := mux.StateDir()
	if err != nil {
		return false
	}
	for _, name := range []string{muxPIDFilename, muxMetaFilename} {
		if _, err := os.Stat(filepath.Join(stateDir, name)); err == nil {
			return true
		}
	}
	return false
}

// ProbeHostMux inspects the single host gmuxd read-only (never spawning gmuxd)
// and returns its structured DaemonHealth alongside any live/restorable/exited
// terminals reported by HMXP.
func ProbeHostMux(ctx context.Context, mux *MuxManager, expectActive bool, agentStateDir string) (DaemonHealth, []ProbedTerminal) {
	sv := &Service{mux: mux, agentStateDir: agentStateDir}
	snap := sv.probeHostMux(ctx, expectActive)
	if !snap.health.Reachable {
		return snap.health, nil
	}
	tids := make([]uint64, 0, len(snap.terminals))
	for tid := range snap.terminals {
		tids = append(tids, tid)
	}
	sort.Slice(tids, func(i, j int) bool { return tids[i] < tids[j] })
	terms := make([]ProbedTerminal, 0, len(tids))
	for _, tid := range tids {
		terms = append(terms, ProbedTerminal{
			TerminalID: tid,
			Terminal:   sv.buildLiveTerminal("", snap.terminals[tid], snap),
		})
	}
	return snap.health, terms
}

func (sv *Service) probeHostMux(ctx context.Context, expectActive bool) muxSnapshot {
	snap := muxSnapshot{
		health:    DaemonHealth{},
		terminals: make(map[uint64]gmux.TerminalInfo),
		details:   make(map[uint64]gmux.TerminalDetails),
		manifest:  sv.readManifest(),
		agents:    ReadAllAgentStates(sv.agentStateDir),
	}
	if sv.mux == nil {
		snap.health.Status = EngineUnreachable
		snap.health.Error = "mux manager not configured"
		return snap
	}

	if stateDir, err := sv.mux.StateDir(); err == nil {
		if _, serr := os.Stat(filepath.Join(stateDir, "gmux.sock")); serr == nil {
			snap.health.SocketPresent = true
		}
		if meta, merr := ReadMuxMeta(stateDir); merr == nil {
			snap.health.SpawnMode = meta.SpawnMode
			snap.health.Unit = meta.Unit
			if meta.PID > 0 {
				snap.health.PID = meta.PID
			}
		}
		if pid, perr := ReadMuxPID(stateDir); perr == nil && pid > 0 {
			snap.health.PID = pid
		}
		if snap.health.PID > 0 {
			alive := isMuxProcessAlive(snap.health.PID)
			snap.health.PIDAlive = &alive
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, reconcileDialTimeout)
	defer cancel()
	client, err := sv.mux.DialExisting(dialCtx)
	if err != nil {
		snap.health.Error = err.Error()
		snap.health.Status = classifyOfflineEngine(snap.health, err, expectActive)
		return snap
	}
	defer client.Close()

	rpcCtx, rpcCancel := context.WithTimeout(ctx, reconcileRPCTimeout)
	defer rpcCancel()
	terms, err := client.ListTerminals(rpcCtx)
	if err != nil {
		snap.health.Error = err.Error()
		snap.health.Status = classifyOfflineEngine(snap.health, err, expectActive)
		return snap
	}
	snap.health.Reachable = true
	snap.health.Status = EngineRunning
	hasMeta := client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata)
	for _, t := range terms {
		snap.terminals[t.Ref.TerminalID] = t
		if hasMeta {
			if det, derr := client.DescribeTerminal(rpcCtx, t.Ref.TerminalID, nil); derr == nil {
				snap.details[t.Ref.TerminalID] = det
			}
		}
	}
	return snap
}

func classifyOfflineEngine(h DaemonHealth, dialErr error, expectActive bool) DaemonEngineStatus {
	if h.PIDAlive != nil && !*h.PIDAlive {
		return EngineLost
	}
	if h.SocketPresent {
		if errors.Is(dialErr, syscall.ECONNREFUSED) && (h.PIDAlive == nil || !*h.PIDAlive) {
			return EngineLost
		}
		if h.PID == 0 && !errors.Is(dialErr, context.DeadlineExceeded) {
			return EngineLost
		}
		return EngineUnreachable
	}
	if h.PIDAlive != nil && *h.PIDAlive {
		return EngineUnreachable
	}
	if expectActive {
		return EngineLost
	}
	return EngineNotStarted
}

func (sv *Service) readManifest() map[uint64]gmuxManifestEntry {
	out := make(map[uint64]gmuxManifestEntry)
	if sv.mux == nil {
		return out
	}
	stateDir, err := sv.mux.StateDir()
	if err != nil {
		return out
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "manifest.json"))
	if err != nil {
		return out
	}
	var mf gmuxManifest
	if err := json.Unmarshal(data, &mf); err != nil {
		return out
	}
	for _, entry := range mf.Terminals {
		out[entry.TerminalID] = entry
	}
	return out
}

func (sv *Service) reconcileSurface(
	ctx context.Context,
	sfc Surface,
	res Resource,
	snap muxSnapshot,
) ReconciledSurface {
	out := ReconciledSurface{Surface: sfc}
	//exhaustive:enforce
	switch sfc.Kind {
	case SurfaceTerminal:
		if res.Terminal == nil {
			out.State = SurfaceUnreachable
			out.Reason = "missing terminal resource payload"
			return out
		}
		term := sv.reconcileTerminal(sfc.ID, res.Terminal, snap)
		out.Terminal = &term
	case SurfaceWebview, SurfaceVSCode, SurfaceGUI:
		st, reason := sv.reconcileNonTerminal(ctx, res)
		out.State = st
		out.Reason = reason
	}
	return out
}

func (sv *Service) reconcileNonTerminal(ctx context.Context, res Resource) (SurfaceLiveState, string) {
	//exhaustive:enforce
	switch res.Kind {
	case SurfaceTerminal:
		return SurfaceReady, ""
	case SurfaceWebview:
		if res.Webview == nil || strings.TrimSpace(res.Webview.URL) == "" {
			return SurfaceUnreachable, "empty webview url"
		}
		raw := strings.TrimSpace(res.Webview.URL)
		if strings.HasPrefix(raw, "/") {
			return SurfaceReady, ""
		}
		u, err := url.Parse(raw)
		if err != nil {
			return SurfaceUnreachable, err.Error()
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			return SurfaceReady, ""
		default:
			return SurfaceBlocked, "blocked webview URL scheme: " + u.Scheme
		}
	case SurfaceVSCode:
		if sv.probes.CodeServerAvailable != nil && sv.probes.CodeServerAvailable(ctx) {
			return SurfaceReady, ""
		}
		return SurfaceCodeServerUnavailable, "code-server is not running"
	case SurfaceGUI:
		if sv.probes.GUIAvailable != nil && sv.probes.GUIAvailable(ctx) {
			return SurfaceReady, ""
		}
		return SurfaceGUIUnavailable, "gui runtime is not available"
	}
	return SurfaceUnreachable, "unknown surface kind"
}

func (sv *Service) reconcileTerminal(surfaceID string, tr *TerminalResource, snap muxSnapshot) ReconciledTerminal {
	if !snap.health.Reachable {
		rt := ReconciledTerminal{
			State: TerminalDaemonUnavailable,
		}
		if tr.Spawn != nil {
			rt.Cols = tr.Spawn.Cols
			rt.Rows = tr.Spawn.Rows
			rt.Cwd = tr.Spawn.Cwd
			rt.Argv = append([]string(nil), tr.Spawn.Argv...)
		}
		if mf, ok := snap.manifest[tr.TerminalID]; ok {
			rt.ManifestCwd = mf.Cwd
			rt.ManifestArgv = append([]string(nil), mf.Argv...)
			if rt.Cwd == "" {
				rt.Cwd = mf.Cwd
			}
			if len(rt.Argv) == 0 {
				rt.Argv = append([]string(nil), mf.Argv...)
			}
		}
		if sc, ok := snap.agents[tr.TerminalID]; ok {
			scCopy := sc
			rt.Agent = &scCopy
		}
		if sv.viewers != nil && surfaceID != "" {
			rt.Viewers = sv.viewers.ViewersFor(surfaceID)
		}
		return rt
	}

	info, found := snap.terminals[tr.TerminalID]
	if !found {
		rt := ReconciledTerminal{
			State: TerminalMissing,
		}
		if tr.Spawn != nil {
			rt.Cols = tr.Spawn.Cols
			rt.Rows = tr.Spawn.Rows
			rt.Cwd = tr.Spawn.Cwd
			rt.Argv = append([]string(nil), tr.Spawn.Argv...)
		}
		if sc, ok := snap.agents[tr.TerminalID]; ok {
			scCopy := sc
			rt.Agent = &scCopy
		}
		if sv.viewers != nil && surfaceID != "" {
			rt.Viewers = sv.viewers.ViewersFor(surfaceID)
		}
		return rt
	}

	return sv.buildLiveTerminal(surfaceID, info, snap)
}

func (sv *Service) buildLiveTerminal(surfaceID string, info gmux.TerminalInfo, snap muxSnapshot) ReconciledTerminal {
	var state TerminalLiveState
	//exhaustive:enforce
	switch info.State.Kind {
	case gmux.TerminalStateRunning:
		state = TerminalLive
	case gmux.TerminalStateExited:
		state = TerminalExited
	case gmux.TerminalStateRestorable:
		state = TerminalRestorable
	}

	rt := ReconciledTerminal{
		State:    state,
		Cols:     info.Cols,
		Rows:     info.Rows,
		Title:    info.Title,
		ExitCode: info.State.ExitCode,
		Signal:   info.State.Signal,
	}
	if det, ok := snap.details[info.Ref.TerminalID]; ok {
		rt.Cwd = det.Cwd
		rt.Argv = append([]string(nil), det.Argv...)
		rt.ShellPID = det.ShellPID
		rt.ForegroundPID = det.ForegroundPID
		rt.ForegroundComm = det.ForegroundComm
		rt.Labels = det.Labels
		rt.OwnerConnected = det.OwnerConnected
		rt.SubscriberCount = det.SubscriberCount
	}
	if mf, ok := snap.manifest[info.Ref.TerminalID]; ok {
		rt.ManifestCwd = mf.Cwd
		rt.ManifestArgv = append([]string(nil), mf.Argv...)
		if rt.Cwd == "" {
			rt.Cwd = mf.Cwd
		}
		if len(rt.Argv) == 0 {
			rt.Argv = append([]string(nil), mf.Argv...)
		}
	}
	if sc, ok := snap.agents[info.Ref.TerminalID]; ok {
		scCopy := sc
		rt.Agent = &scCopy
	}
	if sv.viewers != nil && surfaceID != "" {
		rt.Viewers = sv.viewers.ViewersFor(surfaceID)
	}
	return rt
}
