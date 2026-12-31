package api

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"grid/internal/gridv2"
	"grid/internal/sessions"
	"grid/internal/tmux"
	"grid/internal/validate"
)

// Auto-name on idle runs as an ephemeral one-shot headless chore inside gridd
// whenever an agent-bearing terminal Tab or window transitions busy → idle
// (busy = `active` or `waiting`; idle = exactly `idle`). It never injects
// automated prompts into any interactive Plan Operator or Host Operator Tab
// and never couples background chores to whether an interactive Operator exists.
//
// Rate limits: a per-Tab/window cooldown (15m, stamped on every attempt), a
// per-host/server min-gap (60s), and at most ONE candidate per host/server per
// tick (excess transitions are dropped unstamped so their next transition may
// fire).

const (
	// autoNameCooldown is the per-Tab spacing between auto-name attempts.
	autoNameCooldown = 15 * time.Minute
	// autoNameMinGap is the per-host spacing between consecutive auto-name
	// headless runs.
	autoNameMinGap = 60 * time.Second
)

// autoNameTracker holds the in-memory per-Tab/window transition/cooldown state.
type autoNameTracker struct {
	mu           sync.Mutex
	prev         map[string]tmux.AgentState // waitingKey(scope, id) → last observed AgentState
	attempted    map[string]time.Time       // waitingKey(scope, id) → last auto-request attempt
	lastSent     map[string]time.Time       // scope → last emitted auto-delivery candidate
	cooldown     time.Duration
	minGap       time.Duration
	now          func() time.Time
	deliver      func(ctx context.Context, subjectServer, operatorServer string, subject, operator *tmux.WindowInfo) error
	deliverGrid  func(ctx context.Context, hostID string, tab gridv2.ReconciledTab) error
}

func newAutoNameTracker() *autoNameTracker {
	return &autoNameTracker{
		prev:      make(map[string]tmux.AgentState),
		attempted: make(map[string]time.Time),
		lastSent:  make(map[string]time.Time),
		cooldown:  autoNameCooldown,
		minGap:    autoNameMinGap,
		now:       time.Now,
	}
}

type autoNameCandidate struct {
	subject        *tmux.WindowInfo
	operator       *tmux.WindowInfo
	operatorServer string
}

func agentStateFromReconciledTab(rt gridv2.ReconciledTab) tmux.AgentState {
	if rt.Kind != gridv2.TabTerminal || rt.Terminal == nil || rt.Terminal.State != gridv2.TerminalLive {
		return tmux.AgentStateUnknown
	}
	if rt.Terminal.Agent == nil {
		return tmux.AgentStateUnknown
	}
	switch rt.Terminal.Agent.State {
	case "active":
		return tmux.AgentStateActive
	case "waiting":
		return tmux.AgentStateWaiting
	case "idle":
		return tmux.AgentStateIdle
	default:
		return tmux.AgentStateUnknown
	}
}

// decideGrid advances transition tracking for Grid Pages terminal Tabs on one
// host Workspace and returns at most one busy → idle candidate to rename via an
// ephemeral one-shot headless chore.
func (t *autoNameTracker) decideGrid(rec gridv2.ReconciledWorkspace) *gridv2.ReconciledTab {
	if rec.Workspace == nil || len(rec.Tabs) == 0 {
		return nil
	}
	now := t.now()
	hostID := rec.Workspace.HostID

	operatorTabIDs := make(map[string]bool)
	if rec.Workspace.HostOperatorTabID != "" {
		operatorTabIDs[rec.Workspace.HostOperatorTabID] = true
	}
	for _, b := range rec.Workspace.PlanBindings {
		if b.OperatorTabID != "" {
			operatorTabIDs[b.OperatorTabID] = true
		}
	}

	tabIDs := make([]string, 0, len(rec.Tabs))
	for id := range rec.Tabs {
		tabIDs = append(tabIDs, id)
	}
	sort.Strings(tabIDs)

	t.mu.Lock()
	defer t.mu.Unlock()

	var cand *gridv2.ReconciledTab
	for _, id := range tabIDs {
		rt := rec.Tabs[id]
		if rt.Kind != gridv2.TabTerminal || rt.Terminal == nil {
			continue
		}
		state := agentStateFromReconciledTab(rt)
		key := waitingKey(hostID, id)
		prev, seen := t.prev[key]
		t.prev[key] = state
		if cand != nil || !seen {
			continue
		}
		wasBusy := prev == tmux.AgentStateActive || prev == tmux.AgentStateWaiting
		if !wasBusy || state != tmux.AgentStateIdle {
			continue
		}
		if operatorTabIDs[id] || rt.Role == string(validate.RoleOperator) {
			continue
		}
		if rt.Terminal.Agent == nil {
			continue
		}
		if last, ok := t.attempted[key]; ok && now.Sub(last) < t.cooldown {
			continue
		}
		if last, ok := t.lastSent[hostID]; ok && now.Sub(last) < t.minGap {
			continue
		}
		t.attempted[key] = now
		t.lastSent[hostID] = now
		rtCopy := rt
		cand = &rtCopy
	}
	return cand
}

// advanceGrid evaluates Grid Pages terminal Tabs on a tick, retains live Tab
// keys, and dispatches at most one ephemeral one-shot headless fix-tab-name
// chore outside the tracker lock.
func (t *autoNameTracker) advanceGrid(rec gridv2.ReconciledWorkspace) {
	if rec.Workspace == nil {
		return
	}
	cand := t.decideGrid(rec)
	live := make(map[string]bool, len(rec.Tabs))
	for id, rt := range rec.Tabs {
		if rt.Kind == gridv2.TabTerminal {
			live[waitingKey(rec.Workspace.HostID, id)] = true
		}
	}
	t.retain(live, map[string]bool{rec.Workspace.HostID: true})
	if cand != nil && t.deliverGrid != nil {
		hostID := rec.Workspace.HostID
		go func(c gridv2.ReconciledTab) {
			if err := t.deliverGrid(context.Background(), hostID, c); err != nil {
				slog.Debug("auto-name headless chore skipped", "err", err, "host", hostID, "tab", c.ID)
			}
		}(*cand)
	}
}

// decide advances the tracker for one tmux server's windows at `now` and returns
// the single candidate to rename via an ephemeral one-shot headless chore.
// Independent of whether an interactive Operator window exists.
func (t *autoNameTracker) decide(server string, wins []*tmux.WindowInfo) *autoNameCandidate {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()

	var cand *autoNameCandidate
	for _, w := range wins {
		key := waitingKey(server, w.WindowID)
		prev, seen := t.prev[key]
		t.prev[key] = w.AgentState
		if cand != nil || !seen {
			continue
		}
		wasBusy := prev == tmux.AgentStateActive || prev == tmux.AgentStateWaiting
		if !wasBusy || w.AgentState != tmux.AgentStateIdle {
			continue
		}
		if w.Role == validate.RoleOperator || (w.AgentSessionRef == "" && sessions.ResolveAgentContextPane(w.Panes) == "") {
			continue
		}
		if last, ok := t.attempted[key]; ok && now.Sub(last) < t.cooldown {
			continue
		}
		if last, ok := t.lastSent[server]; ok && now.Sub(last) < t.minGap {
			continue
		}
		t.attempted[key] = now
		t.lastSent[server] = now
		cand = &autoNameCandidate{subject: w}
	}
	return cand
}

func (t *autoNameTracker) retain(live map[string]bool, polled map[string]bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	reapKey := func(key string) bool {
		server, _, _ := strings.Cut(key, "\x00")
		return polled[server] && !live[key]
	}
	for key := range t.prev {
		if reapKey(key) {
			delete(t.prev, key)
			delete(t.attempted, key)
		}
	}
	for key := range t.attempted {
		if reapKey(key) {
			delete(t.attempted, key)
		}
	}
	liveServers := make(map[string]bool, len(live))
	for key := range live {
		server, _, _ := strings.Cut(key, "\x00")
		liveServers[server] = true
	}
	for server := range t.lastSent {
		if polled[server] && !liveServers[server] {
			delete(t.lastSent, server)
		}
	}
}

func (t *autoNameTracker) advance(server string, wins []*tmux.WindowInfo) {
	cand := t.decide(server, wins)
	if cand != nil && t.deliver != nil {
		go func(c *autoNameCandidate) {
			if err := t.deliver(context.Background(), server, c.operatorServer, c.subject, c.operator); err != nil {
				slog.Debug("auto-name headless chore skipped", "err", err, "server", server, "window", c.subject.WindowID)
			}
		}(cand)
	}
}
