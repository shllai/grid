package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"sync"

	"grid/internal/daemon"
	"grid/internal/tmux"
	"grid/internal/validate"
)

func activeDaemonServerName() string {
	return daemon.ActiveServerSocket()
}

func daemonCreateForbiddenMessage(server string) string {
	return server + " is the system workspace — create or switch to a regular workspace to add groups or tabs"
}

// rejectDaemonWorkspaceCreate refuses user-facing group/tab/workspace creation
// targeting the daemon system server with 403 Forbidden. Returns true when
// rejected so callers can return immediately before any tmux or state mutation.
func rejectDaemonWorkspaceCreate(w http.ResponseWriter, server string) bool {
	if server != activeDaemonServerName() {
		return false
	}
	writeError(w, http.StatusForbidden, daemonCreateForbiddenMessage(server))
	return true
}

// serverInfo is the per-server response entry from GET /api/servers.
type serverInfo struct {
	Name         string `json:"name"`
	SessionCount int    `json:"sessionCount"`
	// WindowCount is the total window count across this server's sessions
	// (#{session_windows} summed over the sessions parseSessions keeps —
	// group copies are already filtered, so shared windows are not
	// double-counted). Derived from tmux at request time, no cache.
	WindowCount int `json:"windowCount"`
	// Rank is this server's user-defined display rank (@rk_srv_rank).
	// nil (JSON null) when unset or unreadable — the frontend sorts unranked
	// servers after ranked ones. The array's alphabetical order is unchanged
	// (an asserted API contract); rank drives display order client-side only.
	Rank *int `json:"rank"`
	// Ephemeral is true when the server carries the @rk_ephemeral mark (a
	// scratch server the reaper sweeps with `rk mux reap --ephemeral`). Read
	// at request time; a read failure or a server gone mid-walk yields false.
	Ephemeral bool `json:"ephemeral"`
	// Protected is true when the server is kill-guarded: the rk-daemon
	// production server by derivation, or any server carrying the
	// @rk_protected mark. Read at request time; a read failure or a server
	// gone mid-walk yields false.
	Protected bool `json:"protected"`
	// Managed is true when the server is rk-managed: the rk-daemon
	// production server by derivation, or any server carrying the
	// @rk_srv_managed provenance mark (rk-born or adopted). Read at request
	// time; a read failure or a server gone mid-walk yields false.
	Managed bool `json:"managed"`
	// AgentPreset is the workspace's agent preset (@rk_srv_agent_preset);
	// omitted when unset, unreadable, or the server is gone mid-walk.
	AgentPreset string `json:"agent_preset,omitempty"`
	// DefaultWindowID is the active tmux window ID ("@N") of the server's
	// first visible session, resolved from ListSessions at zero extra
	// subprocess cost so cold workspace switches can land directly in a tab.
	DefaultWindowID string `json:"defaultWindowId,omitempty"`
	// Path is the session working directory (#{session_path}) of the server's
	// first visible session, omitted when unset or unreadable.
	Path string `json:"path,omitempty"`
}

func (s *Server) handleServersList(w http.ResponseWriter, r *http.Request) {
	// Surface EVERY tmux server discovered, including leaked rk-test-*
	// orphans. The test-socket hide filter was deleted: `rk mux reap` is now
	// the sole mechanism that keeps this list clean, so the dev UI shows the
	// operator exactly what the reaper will reap. Accepted cost: a per-orphan
	// state-socket subscription until the operator runs `rk mux reap`.
	names, err := s.tmux.ListServers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if len(names) == 0 {
		writeJSON(w, http.StatusOK, []serverInfo{})
		return
	}

	// Fan out ListSessions + ReadServerMarks concurrently — exactly two tmux
	// execs per server (the marks read is one batched show-options dump). A
	// failure for one server yields sessionCount: 0 / windowCount: 0 /
	// rank: null / ephemeral: false / protected: false / managed: false for
	// that entry; no 5xx to the client. The rk-daemon production server's
	// protected and managed flags are DERIVED from its constant socket name
	// (IsGuardedServer/IsManagedServer's short-circuit), so they hold even
	// when the marks read fails. The window count sums #{session_windows}
	// over the sessions ListSessions already returns — no extra subprocess.
	counts := make(map[string]int, len(names))
	windowCounts := make(map[string]int, len(names))
	defaultWindowIDs := make(map[string]string, len(names))
	paths := make(map[string]string, len(names))
	ranks := make(map[string]*int, len(names))
	ephemeral := make(map[string]bool, len(names))
	protected := make(map[string]bool, len(names))
	managed := make(map[string]bool, len(names))
	agentPresets := make(map[string]string, len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			sessions, err := s.tmux.ListSessions(r.Context(), name)
			n, windows := 0, 0
			defaultWindowID, path := "", ""
			if err == nil {
				n = len(sessions)
				for _, sess := range sessions {
					windows += sess.Windows
					if defaultWindowID == "" && sess.ActiveWindowID != "" {
						defaultWindowID = sess.ActiveWindowID
					}
					if path == "" && sess.Path != "" {
						path = sess.Path
					}
				}
			} else {
				s.logger.Warn("servers: ListSessions failed", "server", name, "err", err)
			}
			marks, merr := s.tmux.ReadServerMarks(r.Context(), name)
			if merr != nil {
				s.logger.Warn("servers: ReadServerMarks failed", "server", name, "err", merr)
				marks = tmux.ServerMarks{}
			}
			daemonSock := activeDaemonServerName()
			mu.Lock()
			counts[name] = n
			windowCounts[name] = windows
			defaultWindowIDs[name] = defaultWindowID
			paths[name] = path
			ranks[name] = marks.Rank
			ephemeral[name] = marks.Ephemeral
			protected[name] = marks.Protected || name == daemonSock
			managed[name] = marks.Managed || name == daemonSock
			agentPresets[name] = marks.AgentPreset
			mu.Unlock()
		}(name)
	}
	wg.Wait()

	out := make([]serverInfo, 0, len(names))
	for _, name := range names {
		out = append(out, serverInfo{
			Name:            name,
			SessionCount:    counts[name],
			WindowCount:     windowCounts[name],
			Rank:            ranks[name],
			Ephemeral:       ephemeral[name],
			Protected:       protected[name],
			Managed:         managed[name],
			AgentPreset:     agentPresets[name],
			DefaultWindowID: defaultWindowIDs[name],
			Path:            paths[name],
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	writeJSON(w, http.StatusOK, out)
}

// handleServerWake wakes the SSE hub's derive tick for one server — the
// mutation-signal endpoint for out-of-process writers (the rk tab CLI) whose
// direct tmux option writes emit no control-mode event and would otherwise
// wait for the safety poll.
// POST /api/servers/wake ← {"name": "srv"} → 200 {"ok": true}
//
// Never touches tmux: a wake for a server with no connected clients is a
// harmless no-op inside the hub, so no existence check is needed.
func (s *Server) handleServerWake(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if errMsg := validate.ValidateServerName(body.Name); errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}

	s.initSSEHub()
	s.sseHub.wake(body.Name)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
