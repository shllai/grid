package gridpages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridv2"
)

const (
	reconcileDialTimeout = 2 * time.Second
	reconcileRPCTimeout  = 3 * time.Second
)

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
	health    gridv2.DaemonHealth
	terminals map[uint64]gmux.TerminalInfo
	details   map[uint64]gmux.TerminalDetails
	manifest  map[uint64]gmuxManifestEntry
	agents    map[uint64]gridv2.AgentStateSidecar
}

// ReconcileWorkspace reads the singleton host Workspace fresh from state.db and
// joins it with existing host gmuxd state (never spawning gmuxd), read-only
// manifest.json fallback, viewer registrations, and agent-state sidecars.
func (sv *Service) ReconcileWorkspace(ctx context.Context) (gridv2.ReconciledWorkspace, error) {
	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		var ce *CorruptError
		if errors.As(err, &ce) {
			return gridv2.ReconciledWorkspace{
				StoreState: gridv2.StoreCorrupt,
				Error:      ce.Error(),
				Selection:  gridv2.WorkspaceSelection{VisibleTabIDs: []string{}},
			}, nil
		}
		return gridv2.ReconciledWorkspace{}, err
	}

	bindings, err := sv.store.ReadAllTerminalBindings(ctx)
	if err != nil {
		return gridv2.ReconciledWorkspace{}, err
	}

	expectActive := len(bindings) > 0
	snap := sv.probeHostMux(ctx, expectActive)
	engine := snap.health

	tabs := make(map[string]gridv2.ReconciledTab, len(doc.Tabs))
	lostCount := 0
	for tabID, tab := range doc.Tabs {
		rt := sv.reconcileTab(tab, bindings[tabID], snap)
		if rt.Kind == gridv2.TabTerminal && rt.Terminal != nil && rt.Terminal.Restorable {
			lostCount++
		}
		tabs[tabID] = rt
	}

	docCopy := doc
	return gridv2.ReconciledWorkspace{
		StoreState:        gridv2.StoreOK,
		Workspace:         &docCopy,
		Selection:         gridv2.DeriveSelection(doc),
		Tabs:              tabs,
		Engine:            &engine,
		LostTerminalCount: lostCount,
	}, nil
}

// ReconcileTab reads and reconciles a single Tab by its public tab_<12> ID.
func (sv *Service) ReconcileTab(ctx context.Context, tabID string) (gridv2.ReconciledTab, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.ReconciledTab{}, err
	}
	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.ReconciledTab{}, err
	}
	tab, ok := doc.Tabs[tabID]
	if !ok {
		retired, _ := sv.store.IsIDRetired(ctx, gridv2.PublicIDTab, tabID)
		return gridv2.ReconciledTab{}, &NotFoundError{Kind: gridv2.PublicIDTab, ID: tabID, Retired: retired}
	}

	var binding TerminalBinding
	var snap muxSnapshot
	if tab.Kind == gridv2.TabTerminal {
		binding, _, err = sv.store.ReadTabTerminalBinding(ctx, tabID)
		if err != nil {
			return gridv2.ReconciledTab{}, err
		}
		snap = sv.probeHostMux(ctx, true)
	}
	return sv.reconcileTab(tab, binding, snap), nil
}

// ValidateTerminalTab verifies that tabID is a well-formed public tab_<12> ID
// referencing an existing terminal Tab in the host workspace store.
func (sv *Service) ValidateTerminalTab(ctx context.Context, tabID string) (gridv2.Tab, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.Tab{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.Tab{}, err
	}
	tab, ok := doc.Tabs[tabID]
	if !ok {
		retired, _ := sv.store.IsIDRetired(ctx, gridv2.PublicIDTab, tabID)
		return gridv2.Tab{}, &NotFoundError{Kind: gridv2.PublicIDTab, ID: tabID, Retired: retired}
	}
	if tab.Kind != gridv2.TabTerminal {
		return gridv2.Tab{}, fmt.Errorf("%w: tab %s is a %s tab, not a terminal tab", ErrValidation, tabID, tab.Kind)
	}
	return tab, nil
}

// ListReconciledTerminals lists all reconciled terminal Tabs on the host in
// deterministic Page/Pane/Tab DFS order, addressed strictly by public tab_<12>.
func (sv *Service) ListReconciledTerminals(ctx context.Context) ([]gridv2.ReconciledTab, error) {
	rec, err := sv.ReconcileWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	if rec.StoreState != gridv2.StoreOK || rec.Workspace == nil {
		return nil, &CorruptError{Path: sv.store.DBPath(), Err: errors.New(rec.Error)}
	}
	out := make([]gridv2.ReconciledTab, 0)
	for _, pgID := range rec.Workspace.PageOrder {
		pg := rec.Workspace.Pages[pgID]
		for _, tabID := range gridv2.AllTabIDs(pg.Layout) {
			rt, ok := rec.Tabs[tabID]
			if !ok || rt.Kind != gridv2.TabTerminal {
				continue
			}
			out = append(out, rt)
		}
	}
	return out, nil
}

// TerminalPaneSnapshot summarizes one reconciled terminal Tab on the host
// Workspace keyed strictly by public tab_<12> (zero tmux calls).
type TerminalPaneSnapshot struct {
	PageID     string
	TabID      string
	Cwd        string
	Command    string
	AgentState string
	StateAt    int64
	PID        int
	Dead       bool
}

// SnapshotTerminalPanes snapshots every terminal Tab on the host Workspace
// using ReconcileWorkspace (zero tmux calls), keyed by public tab_<12>.
func (sv *Service) SnapshotTerminalPanes(ctx context.Context) (map[string]TerminalPaneSnapshot, error) {
	if sv == nil || sv.store == nil {
		return nil, errors.New("gridpages: service not configured")
	}
	rec, err := sv.ReconcileWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	if rec.StoreState != gridv2.StoreOK {
		return nil, &CorruptError{Path: sv.store.DBPath(), Err: errors.New(rec.Error)}
	}
	doc := rec.Workspace
	out := make(map[string]TerminalPaneSnapshot)
	for _, pgID := range doc.PageOrder {
		pg, ok := doc.Pages[pgID]
		if !ok {
			continue
		}
		for _, tabID := range gridv2.AllTabIDs(pg.Layout) {
			rtab, ok := rec.Tabs[tabID]
			if !ok || rtab.Kind != gridv2.TabTerminal || rtab.Terminal == nil {
				continue
			}
			rt := rtab.Terminal
			cwd := rt.Cwd
			if cwd == "" {
				cwd = doc.DefaultCwd
			}
			cmd := ""
			if rt.ForegroundComm != "" {
				cmd = rt.ForegroundComm
			} else if len(rt.Argv) > 0 {
				cmd = filepath.Base(rt.Argv[0])
			}
			agentState := ""
			var stateAt int64
			var pid int
			if rt.Agent != nil {
				agentState = rt.Agent.State
				stateAt = rt.Agent.StateAt
				pid = rt.Agent.PID
			}
			if pid == 0 && rt.ShellPID > 0 {
				pid = rt.ShellPID
			}
			out[tabID] = TerminalPaneSnapshot{
				PageID:     pgID,
				TabID:      tabID,
				Cwd:        cwd,
				Command:    cmd,
				AgentState: agentState,
				StateAt:    stateAt,
				PID:        pid,
				Dead:       rt.State != gridv2.TerminalLive,
			}
		}
	}
	return out, nil
}

// SnapshotHostPaneCwds returns live terminal CWDs across the host Workspace.
func (sv *Service) SnapshotHostPaneCwds(ctx context.Context) ([]string, error) {
	panes, err := sv.SnapshotTerminalPanes(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(panes))
	out := make([]string, 0, len(panes))
	for _, p := range panes {
		if p.Dead || p.Cwd == "" {
			continue
		}
		if _, dup := seen[p.Cwd]; dup {
			continue
		}
		seen[p.Cwd] = struct{}{}
		out = append(out, p.Cwd)
	}
	sort.Strings(out)
	return out, nil
}

// ProbedTerminal pairs a server-private gmuxd terminal_id with its reconciled
// public telemetry for offline diagnostics (e.g., autostart.DiagnoseHost).
type ProbedTerminal struct {
	TerminalID uint64
	Terminal   gridv2.ReconciledTerminal
}

// ProbeHostMux inspects the single host gmuxd read-only (never spawning gmuxd)
// and returns its structured DaemonHealth alongside any live/restorable/exited
// terminals reported by HMXP.
func ProbeHostMux(ctx context.Context, mux MuxEngine, expectActive bool, agentStateDir string) (gridv2.DaemonHealth, []ProbedTerminal) {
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
			Terminal: sv.reconcileTerminal(
				gridv2.Tab{Kind: gridv2.TabTerminal},
				TerminalBinding{TerminalID: tid},
				snap,
			),
		})
	}
	return snap.health, terms
}

func (sv *Service) probeHostMux(ctx context.Context, expectActive bool) muxSnapshot {
	snap := muxSnapshot{
		terminals: make(map[uint64]gmux.TerminalInfo),
		details:   make(map[uint64]gmux.TerminalDetails),
		manifest:  make(map[uint64]gmuxManifestEntry),
		agents:    ReadAllAgentStates(sv.agentStateDir),
	}
	if sv.mux == nil {
		snap.health = gridv2.DaemonHealth{
			Reachable: false,
			Status:    gridv2.EngineNotStarted,
		}
		return snap
	}

	stateDir, _ := sv.mux.StateDir()
	var (
		pid       int
		spawnMode string
		unit      string
	)
	if meta := readMuxMetaFile(stateDir); meta != nil {
		pid = meta.PID
		spawnMode = meta.SpawnMode.String()
		unit = meta.Unit
	}
	if pid <= 0 {
		pid = readMuxPIDFile(stateDir)
	}
	pidAlive := pid > 0 && isOSPIDAlive(pid)
	sockPresent := sv.mux.IsSocketPresent()

	snap.health = gridv2.DaemonHealth{
		PID:           pid,
		PIDAlive:      pidAlive,
		SocketPresent: sockPresent,
		SpawnMode:     spawnMode,
		Unit:          unit,
	}

	// Load read-only manifest.json fallback whenever available.
	if stateDir != "" {
		snap.manifest = readManifestFallback(filepath.Join(stateDir, "manifest.json"))
	}

	if !sockPresent {
		if expectActive || pid > 0 || len(snap.manifest) > 0 {
			if pidAlive {
				snap.health.Status = gridv2.EngineUnreachable
			} else {
				snap.health.Status = gridv2.EngineLost
			}
		} else {
			snap.health.Status = gridv2.EngineNotStarted
		}
		return snap
	}

	dialCtx, cancel := context.WithTimeout(ctx, reconcileDialTimeout)
	defer cancel()
	client, err := sv.mux.DialExisting(dialCtx)
	if err != nil {
		snap.health.Error = err.Error()
		if pidAlive {
			snap.health.Status = gridv2.EngineUnreachable
		} else {
			snap.health.Status = gridv2.EngineLost
		}
		return snap
	}
	defer func() { _ = client.Close() }()

	rpcCtx, rpcCancel := context.WithTimeout(ctx, reconcileRPCTimeout)
	defer rpcCancel()
	terms, err := client.ListTerminals(rpcCtx)
	if err != nil {
		snap.health.Error = err.Error()
		snap.health.Status = gridv2.EngineUnreachable
		return snap
	}

	snap.health.Reachable = true
	snap.health.Status = gridv2.EngineRunning
	hasMeta := client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata)
	for _, tm := range terms {
		snap.terminals[tm.Ref.TerminalID] = tm
		if hasMeta {
			if det, derr := client.DescribeTerminal(rpcCtx, tm.Ref.TerminalID, nil); derr == nil {
				snap.details[tm.Ref.TerminalID] = det
			}
		}
	}
	return snap
}

func (sv *Service) reconcileTab(tab gridv2.Tab, binding TerminalBinding, snap muxSnapshot) gridv2.ReconciledTab {
	rt := gridv2.ReconciledTab{Tab: tab}
	//exhaustive:enforce
	switch tab.Kind {
	case gridv2.TabTerminal:
		term := sv.reconcileTerminal(tab, binding, snap)
		rt.Terminal = &term
	case gridv2.TabWebview:
		rt.State = gridv2.TabStateReady
	case gridv2.TabPlan:
		rt.State = gridv2.TabStateReady
	case gridv2.TabSettings:
		rt.State = gridv2.TabStateReady
	}
	rt.Title = gridv2.ResolveTabDisplayTitle(tab, rt.Terminal)
	return rt
}

func (sv *Service) reconcileTerminal(tab gridv2.Tab, binding TerminalBinding, snap muxSnapshot) gridv2.ReconciledTerminal {
	var out gridv2.ReconciledTerminal

	if tab.Terminal != nil && tab.Terminal.Spawn != nil {
		out.Cwd = tab.Terminal.Spawn.Cwd
		if len(tab.Terminal.Spawn.Argv) > 0 {
			out.Argv = append([]string(nil), tab.Terminal.Spawn.Argv...)
		}
		out.Cols = tab.Terminal.Spawn.Cols
		out.Rows = tab.Terminal.Spawn.Rows
	}

	var viewers []gridv2.ViewerSummary
	if sv.viewers != nil {
		viewers = sv.viewers.ViewersFor(tab.ID)
	}
	if len(viewers) > 0 {
		out.Viewers = viewers
		out.SubscriberCount = len(viewers)
		for _, v := range viewers {
			if v.IsOwner {
				out.OwnerConnected = true
				break
			}
		}
	}

	if binding.TerminalID == 0 {
		if !snap.health.Reachable && snap.health.Status != gridv2.EngineNotStarted {
			out.State = gridv2.TerminalDaemonUnavailable
		} else {
			out.State = gridv2.TerminalMissing
		}
		return sv.finalizeReconciledTerminal(out, tab, binding, snap)
	}

	if sc, ok := snap.agents[binding.TerminalID]; ok {
		scCopy := sc
		out.Agent = &scCopy
	}

	if snap.health.Reachable {
		tm, ok := snap.terminals[binding.TerminalID]
		if !ok {
			if me, inManifest := snap.manifest[binding.TerminalID]; inManifest {
				out.State = gridv2.TerminalRestorable
				applyManifestEntry(&out, me)
			} else {
				out.State = gridv2.TerminalMissing
			}
			return sv.finalizeReconciledTerminal(out, tab, binding, snap)
		}
		out.State = mapGmuxTerminalState(tm.State.Kind)
		out.Cols = tm.Cols
		out.Rows = tm.Rows
		out.Title = tm.Title
		if tm.State.ExitCode != nil {
			ec := int(*tm.State.ExitCode)
			out.ExitCode = &ec
		}
		if tm.State.Signal != nil {
			sig := int(*tm.State.Signal)
			out.Signal = &sig
		}

		if det, hasDet := snap.details[binding.TerminalID]; hasDet {
			if det.Cwd != "" {
				out.Cwd = det.Cwd
			}
			if len(det.Argv) > 0 {
				out.Argv = append([]string(nil), det.Argv...)
			}
			if det.ShellPID != nil {
				out.ShellPID = int(*det.ShellPID)
			}
			if det.ForegroundPID != nil {
				out.ForegroundPID = int(*det.ForegroundPID)
			}
			if det.ForegroundComm != nil {
				out.ForegroundComm = *det.ForegroundComm
			}
			if len(det.Labels) > 0 {
				out.Labels = make(map[string]string, len(det.Labels))
				for k, v := range det.Labels {
					out.Labels[k] = v
				}
			}
			if det.OwnerConnected {
				out.OwnerConnected = true
			}
			if int(det.SubscriberCount) > out.SubscriberCount {
				out.SubscriberCount = int(det.SubscriberCount)
			}
		}

		out.ActiveWork = computeTerminalActiveWork(out)
		return sv.finalizeReconciledTerminal(out, tab, binding, snap)
	}

	// Engine offline: check read-only manifest.json fallback.
	if me, ok := snap.manifest[binding.TerminalID]; ok {
		out.State = gridv2.TerminalRestorable
		applyManifestEntry(&out, me)
		return sv.finalizeReconciledTerminal(out, tab, binding, snap)
	}
	out.State = gridv2.TerminalDaemonUnavailable
	return sv.finalizeReconciledTerminal(out, tab, binding, snap)
}

func (sv *Service) finalizeReconciledTerminal(
	out gridv2.ReconciledTerminal,
	tab gridv2.Tab,
	binding TerminalBinding,
	snap muxSnapshot,
) gridv2.ReconciledTerminal {
	if out.Cwd == "" && binding.TerminalID != 0 {
		if me, ok := snap.manifest[binding.TerminalID]; ok && me.Cwd != "" {
			out.Cwd = me.Cwd
		}
	}
	if out.Cwd == "" && tab.Terminal != nil && tab.Terminal.Spawn != nil && tab.Terminal.Spawn.Cwd != "" {
		out.Cwd = tab.Terminal.Spawn.Cwd
	}
	out.LastCwd = out.Cwd
	out.Restorable = gridv2.IsRestorableTerminalState(out.State)
	if out.Restorable {
		if ra, _ := sv.resolveResumableAgent(out.Agent); ra != nil {
			out.ResumableAgent = ra
		}
	}
	return out
}

func applyManifestEntry(out *gridv2.ReconciledTerminal, me gmuxManifestEntry) {
	if me.Cwd != "" {
		out.Cwd = me.Cwd
	}
	if len(me.Argv) > 0 {
		out.Argv = append([]string(nil), me.Argv...)
	}
	if me.Cols > 0 {
		out.Cols = me.Cols
	}
	if me.Rows > 0 {
		out.Rows = me.Rows
	}
}

func mapGmuxTerminalState(kind gmux.TerminalStateKind) gridv2.TerminalLiveState {
	//exhaustive:enforce
	switch kind {
	case gmux.TerminalStateRunning:
		return gridv2.TerminalLive
	case gmux.TerminalStateExited:
		return gridv2.TerminalExited
	case gmux.TerminalStateRestorable:
		return gridv2.TerminalRestorable
	}
	return gridv2.TerminalMissing
}

// computeTerminalActiveWork reports whether a live terminal Tab has active work
// that warrants explicit confirmation (confirm_active_work=true) before closing.
func computeTerminalActiveWork(rt gridv2.ReconciledTerminal) bool {
	if rt.State != gridv2.TerminalLive {
		return false
	}
	if rt.Agent != nil && (rt.Agent.State == "active" || rt.Agent.State == "waiting") {
		return true
	}
	if rt.ForegroundPID > 0 && rt.ShellPID > 0 && rt.ForegroundPID != rt.ShellPID {
		return true
	}
	return false
}

func readManifestFallback(path string) map[uint64]gmuxManifestEntry {
	out := make(map[uint64]gmuxManifestEntry)
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var m gmuxManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return out
	}
	for _, entry := range m.Terminals {
		if entry.TerminalID != 0 {
			out[entry.TerminalID] = entry
		}
	}
	return out
}

func isOSPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// SortedTerminalTabIDs returns terminal Tab IDs sorted deterministically.
func SortedTerminalTabIDs(tabs map[string]gridv2.Tab) []string {
	var ids []string
	for id, t := range tabs {
		if t.Kind == gridv2.TabTerminal {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
