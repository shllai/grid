package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/user"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"grid/internal/announce"
	"grid/internal/autopilot"
	"grid/internal/config"
	"grid/internal/cron"
	"grid/internal/daemon"
	"grid/internal/daemon/autostart"
	"grid/internal/fabsysconfig"
	"grid/internal/gigfacts"
	"grid/internal/gigsettings"
	"grid/internal/gmux"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/gui"
	"grid/internal/hop"
	"grid/internal/hosts"
	"grid/internal/mcp"
	"grid/internal/metrics"
	"grid/internal/openaimcp"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/planbindings"
	"grid/internal/ports"
	"grid/internal/prstatus"
	"grid/internal/riff"
	"grid/internal/sessions"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/tmux"
	"grid/internal/updatecheck"
	"grid/internal/validate"
)

// SessionFetcher fetches enriched session data.
type SessionFetcher interface {
	FetchSessions(ctx context.Context, server string) ([]sessions.ProjectSession, error)
}

// TmuxOps defines tmux operations used by handlers.
type TmuxOps interface {
	KillSessionCtx(ctx context.Context, server, session string) error
	KillWindow(windowID, server string) error
	SendKeysToPane(ctx context.Context, paneID, server string, keys ...string) error
	SelectWindowInSession(session, windowID, server string) error
	ListWindows(ctx context.Context, session, server string) ([]tmux.WindowInfo, error)
	ResolveWindowSession(ctx context.Context, server, windowID string) (string, error)
	EnsureIsoSession(ctx context.Context, server, windowID string) (string, error)
	SessionClientCount(ctx context.Context, server, session string) (int, error)
	SetSessionAgentPreset(session string, name string, server string) error
	UnsetSessionAgentPreset(session string, server string) error
	GetSessionAgentPreset(ctx context.Context, server, session string) (string, error)
	SetServerAgentPreset(ctx context.Context, server, name string) error
	UnsetServerAgentPreset(ctx context.Context, server string) error
	GetServerAgentPreset(ctx context.Context, server string) (string, error)
	SetWindowAgentPreset(ctx context.Context, server, windowID, name string) error
	UnsetWindowAgentPreset(ctx context.Context, server, windowID string) error
	ListServers(ctx context.Context) ([]string, error)
	ListSessions(ctx context.Context, server string) ([]tmux.SessionInfo, error)
	ComparePRNudgeState(ctx context.Context, windowID, server, expected, value string) (bool, error)
	ReadServerMarks(ctx context.Context, server string) (tmux.ServerMarks, error)
	ClearPaneMode(ctx context.Context, paneID, server string) error
	SetAgentSendBuffer(ctx context.Context, text, server string) error
	PasteAgentSendBuffer(ctx context.Context, paneID, server string) error
	PasteAgentSendBufferRaw(ctx context.Context, paneID, server string) error
	PaneAgentState(ctx context.Context, paneID, server string) (tmux.AgentState, error)
	SendEnterToPane(ctx context.Context, paneID, server string) error
	CapturePane(ctx context.Context, paneID string, lines int, server string) (tmux.PaneCapture, error)
}

// RiffEngine is the web-facing seam onto the extracted spawn engine
// (internal/riff). It is a DEDICATED dependency — deliberately NOT folded into
// TmuxOps — so the shared mockTmuxOps (used by every handler test) is untouched
// and the plan chart handler gets its own focused mock.
type RiffEngine interface {
	Spawn(ctx context.Context, opts riff.Options) (riff.Result, error)
}

// prodRiffEngine wraps the internal/riff package for production use.
type prodRiffEngine struct{}

func (prodRiffEngine) Spawn(ctx context.Context, opts riff.Options) (riff.Result, error) {
	return riff.Spawn(ctx, opts)
}

// Server holds handler dependencies.
type Server struct {
	logger   *slog.Logger
	sessions SessionFetcher
	tmux     TmuxOps
	riff     RiffEngine
	hop      HopOps
	hostname string
	// fabSys wraps the fab CLI for /api/fab-config. Nil means "the real fab
	// binary" (fabSysClient builds it lazily); tests inject a Client over a
	// fake runner so no fab write can reach the developer's real config.
	fabSys *fabsysconfig.Client
	// gigSettings wraps the gig CLI for /api/gig/*. Nil means "the real gig
	// binary" (gigSettingsClient builds it lazily).
	gigSettings *gigsettings.Client
	// gigFactsRefresh, when non-nil, reloads gig's agent-CLI facts and
	// re-applies them to the delivery engines. POST /api/gig/models/refresh
	// calls it after its model refresh, so a hand-edited CLI definition takes
	// effect without a daemon restart; the response body is unchanged.
	gigFactsRefresh func(context.Context) error
	// gigFactsSnapshot, when non-nil, answers ONE coherent view of the
	// agent-CLI facts the daemon holds and its facts-load status (the
	// capability gates — fork, closed-resume, operator transcript
	// availability — read can.fork/can.resume and chat.locate from it,
	// server-side per Constitution X, never a gig run per request). Nil (the
	// test router) means nothing is locatable, resumable or forkable, and no
	// facts-load failure is reported.
	gigFactsSnapshot func() gigfacts.Snapshot
	// chatLocator is the daemon's gig chat locator: operator transcript
	// paths resolve through it (cached files cost nothing; an OpenCode
	// window runs gig's export once per request). Nil (the test router)
	// resolves nothing.
	chatLocator *gigfacts.ChatLocator
	// sshUser is the username the daemon runs as (os/user.Current at startup,
	// or SetSSHUser in tests), surfaced on GET /api/health so remote clients
	// can derive an SSH destination (`user@location.hostname`) when the
	// ssh_host setting is unset. Pure derivation per Constitution X — no
	// config. Empty on lookup failure = the frontend omits the `user@` prefix.
	sshUser string
	// codeServerPort is the RESOLVED code-server port (preset
	// GRID_CODE_SERVER_PORT, else the GRID_PORT+2 convention). Seeded from
	// config.Load() at startup; handed to the SSE hub, which probes it and
	// broadcasts the host-level {"reachable"} signal. Never leaves the server
	// — the frontend embeds via the stable /code/ route.
	codeServerPort int
	// listenPort is the RESOLVED daemon listen port (code default <
	// config.yaml `port` < GRID_PORT), seeded from the same startup
	// config.Load() as codeServerPort. handleHealth advertises it as the
	// `tunnel` capability signal. Startup-fixed on purpose: the listener is
	// bound at startup, so a mid-run config.yaml edit must not move the
	// advertised port away from it (the change takes effect on the next
	// daemon restart — the registry key's `live: false` contract).
	listenPort int
	// autoNameEnabled arms the auto-name-on-idle trigger (the `auto_name` key
	// in the settings store, default off — the trigger injects prompts into
	// the operator on its own, so it is strictly opt-in). Seeded from
	// settings.Load() at startup as initSSEHub's initial apply; a settings
	// POST re-applies through the same seam, so a toggle takes live effect
	// without a daemon restart. A nil hub tracker is the feature-absent state
	// both tick sites already understand.
	autoNameEnabled   bool
	prNudgeAllowed    bool
	prNudgeEnabled    bool
	prNudgeSettingsMu sync.Mutex
	prNudgeFlights    sync.Map // (server, window) reservations shared across tracker toggles
	metrics           *metrics.Collector
	services          *ports.Collector
	prStatus          *prstatus.Collector
	updateChecker     *updatecheck.Checker
	telemetry         stateClientRecorder
	announcements     *announce.Store
	announcementsMu   sync.Mutex
	sseHub            *sseHub
	sseOnce           sync.Once
	// sseHubRef publishes the initialized hub to the PR change detector.
	sseHubRef atomic.Pointer[sseHub]
	// attachReloaded guards the pre-attach managed-conf reload: at most one
	// attempt per tmux server (keys are server names) per daemon lifetime.
	// The entry is released on a managed-check read failure so a transient
	// wobble retries on a later attach. See reloadConfigForAttach.
	attachReloaded sync.Map
	// attachRegistry annotates relay-forked attach pids with their conn facts
	// (viewer kind "rk"); prodSessionFetcher reads it through Lookup. Nil on
	// test-constructed Servers — Lookup is nil-receiver safe.
	attachRegistry *attachRegistry
	// version is the running daemon version (ldflags-injected main.version),
	// seeded once at startup via SetVersion. Read by handleRestart's dev guard
	// (a "dev" build must not bounce the real daemon out from under `just dev`'s
	// air process). In-memory only (Constitution II) — same lifetime as the
	// SSE version slot.
	version string

	// On-demand PR-refresh kicks (used by onPRChange and kickStatusRefresh).
	refreshCollectorFn    func(context.Context)
	refreshBranchFn       func(context.Context)
	refreshStatusMu       sync.Mutex
	refreshStatusInFlight bool
	refreshStatusLast     time.Time

	// nowFn is a clock seam (defaults to time.Now) so time-dependent behavior
	// is deterministically testable without real sleeps.
	nowFn func() time.Time

	// cronFactsFn gathers per-entry resolved-target facts for GET /api/cron —
	// a live tmux read (production wires cron.GatherFactsLive). Nil (the test
	// router) degrades to no facts: every entry derives orphaned with no
	// backoff next-fire.
	cronFactsFn func(ctx context.Context, server string, entries []cron.Entry) cron.ServerFacts

	// cronRunsDirFn resolves a server's operator-loop runs directory so GET
	// /api/cron can join a delivery's run id to its record (run log and
	// transcript paths). Nil (the test router) joins nothing.
	cronRunsDirFn          func(ctx context.Context, server string) (string, error)
	cronSessionRespawnerFn func(context.Context, cron.Fire) cron.Outcome
	cronTickRunFn          func(context.Context, cron.Deps) (cron.TickResult, error)

	// plans holds the /api/plans dependencies (see api/plans.go).
	plans planDeps

	// cronDirFn resolves the cron state dir for legacy cron routes. Nil selects
	// cron.DefaultDir; tests point it at a temp dir.
	cronDirFn func() (string, error)

	// hostWakePathFn resolves operator/host.wake for POST /api/operator/wake
	// and plan wakes. Nil selects operator.HostWakePath.
	hostWakePathFn func() (string, error)

	// hostLoopLogPathFn resolves operator/loop.log for GET /api/operator/activity.
	// Nil selects operatorloop.HostLogPath.
	hostLoopLogPathFn func() (string, error)

	// hostWakeNotify, when wired by `xk serve`, signals the HostLoop
	// goroutine immediately after an HTTP wake write lands on disk.
	hostWakeNotify func()

	// listRunWindowsFn lists a server's live operator run windows for GET
	// /api/operator/activity's in-flight run. Nil falls back to
	// tmux.ListOperatorRunWindows; tests inject a fixed list or an error.
	listRunWindowsFn func(ctx context.Context, server string) ([]tmux.RunWindow, error)

	// operatorStateFn reads one server's operator state for GET
	// /api/operator/notes. Nil falls back to sessions.ReadOperatorStateForServer
	// (a live tmux socket-path query); tests inject a fixed state.
	operatorStateFn func(ctx context.Context, server string) (cron.OperatorState, bool)

	// operatorStatePathFn resolves rk's host operator state file for POST
	// /api/operator/notes and workspace GC on server kill. Nil falls back to
	// operator.HostStatePath; tests point it at a temp file.
	operatorStatePathFn func(ctx context.Context, server string) (string, error)
	autopilotEnvFn      func(ctx context.Context, workspace string, dryRun bool) (autopilot.Env, error)

	// The gui*Fn group is the injectable seam layer behind GET /api/gui/{id},
	// POST /api/gui/{id}/restart, POST /api/gui/{id}/launch,
	// POST /api/gui/{id}/resize, and the gui.enabled/gui.geometry settings POST
	// side effects (see api/gui.go and settings.go). Nil falls back to the
	// production daemon/gui calls, mirroring the hub's gui seams in sse.go.
	// The openAIMCP*Fn group is the seam layer behind POST
	// /api/openai-mcp/{key,restart} and the openai_mcp.* settings POST side
	// effects (see api/openaimcp.go). Nil falls back to the production
	// daemon/openaimcp calls.
	openAIMCPEnsureFn  func() (daemon.OpenAIMCPEnsureOutcome, error)
	openAIMCPKillFn    func() (bool, error)
	openAIMCPRestartFn func() error
	openAIMCPLayoutFn  func() (openaimcp.Layout, error)

	guiEnsureFn         func() (daemon.GUIEnsureOutcome, error)
	guiKillFn           func() (bool, error)
	guiRestartFn        func() error
	guiDaemonUpFn       func() bool
	guiSessionExistsFn  func(ctx context.Context) bool
	guiSessionOptionsFn func(ctx context.Context) (display, backend, wm string, ok bool)
	guiSessionCreatedFn func(ctx context.Context) (time.Time, bool)
	guiPanePidsFn       func(ctx context.Context) map[int]bool
	guiProbeFn          func(ctx context.Context, network, addr string) (gui.Info, error)
	guiAppsFn           func(display string, exclude map[int]bool) ([]gui.App, error)
	guiLookPathFn       func(name string) (string, error)
	guiStatFn           func(path string) (os.FileInfo, error)
	guiLaunchFn         func(argv, env []string) (int, error)
	guiXrandrRunFn      gui.DisplayRunner

	// autostartStatusFn and autostartSetFn are the seams behind GET/POST
	// /api/daemon/autostart (see api/autostart.go). Nil falls back to the
	// production autostart backend for runtime.GOOS; tests inject fakes so no
	// request reaches a real service manager. autostartMu serializes
	// concurrent On/Off mutations.
	autostartMu       sync.Mutex
	autostartStatusFn func(ctx context.Context) (autostart.Status, error)
	autostartSetFn    func(ctx context.Context, enabled bool) (autostart.Status, error)

	// tintCacheMu guards tintCache.
	tintCacheMu sync.Mutex
	// tintCache memoizes accent-tinted PWA assets (see api/pwa.go) keyed
	// "asset|descriptor". Each entry is a pure function of the fixed stock
	// bytes + descriptor — a memoization, not persistent state (Constitution
	// §II) — and the key space is bounded (10 owned families × 4 assets).
	// Lazily initialized by tintCached.
	tintCache map[string][]byte

	// mcpHandler is the MCP streamable-HTTP handler behind /mcp, wired by
	// `rk serve` via SetMCPHandler (the api package cannot import cmd/xk's
	// rootCmd, so the MCP server is built there). Nil answers 503 — see
	// handleMCP.
	mcpHandler http.Handler

	// tailnet is the embedded tsnet manager wired by `rk serve` via SetTailnet.
	// Nil degrades /api/tailscale/* and /api/health canonicalUrl to local-only.
	tailnet tailnetController

	// Injectable store/probe seams for /api/hosts (nil uses production
	// defaults: hosts.DefaultPath and a bounded HTTP client).
	hostsPathFn        func() (string, error)
	hostsHTTPClient    *http.Client
	hostsClientOnce    sync.Once
	defaultHostsClient *http.Client

	// peerResolver caches Tailscale IP → canonical peer name lookups for
	// /ws/terminals viewer display (lazily initialized on first upgrade).
	peerResolverOnce sync.Once
	peerResolver     *peerResolver

	// Gmux Grid relay dependencies (/ws/grid/terminals).
	gmuxResolver    gmux.SocketResolver
	gmuxViewersOnce sync.Once
	gmuxViewers     *GmuxViewerRegistry
	gmuxSchedCfg    GmuxSchedConfig

	// Grid Pages schema v3 store & lifecycle service (/api/grid/*).
	gridServiceMu       sync.Mutex
	gridService         *gridpages.Service
	allowDefaultGridSvc bool

	// Riff singleflight deduplication (/api/grid/riff + /api/grid/ops/{opId}).
	riffFlightsMu   sync.Mutex
	riffFlights     map[string]*gridRiffFlight
	riffGridSpawnFn func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error)

	// Ephemeral one-shot headless chore runner inside gridd (fix-tab-name + triage).
	lifecycleCtx    context.Context
	headlessChoreMu sync.Mutex
	headlessChore   *operatorloop.HeadlessChoreRunner

	// Runtime mode (transition browser UI vs headless gridd) and optional embedded SPA FS.
	serverMode  ServerMode
	spaFS       fs.FS
	spaEmbedded bool
	apiToken    string
}

// RouterOptions configures optional server mode and embedded frontend assets.
type RouterOptions struct {
	ServerMode ServerMode
	SPAFS      fs.FS
}

type tailnetController interface {
	Status() tailnet.Status
	ApplyConfig(ctx context.Context, cfg tailnet.Config)
	SetInstanceName(instanceName string)
	Login(ctx context.Context, authKey string) (tailnet.Status, error)
	Logout(ctx context.Context) (tailnet.Status, error)
	Rename(ctx context.Context, hostname string) (tailnet.Status, error)
	Retry(ctx context.Context) (tailnet.Status, error)
	CanDial() bool
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// SetNowFn overrides the server clock (for tests).
func (s *Server) SetNowFn(fn func() time.Time) {
	s.nowFn = fn
}

// now returns the server clock, defaulting to time.Now when unseeded (the test
// router leaves nowFn nil).
func (s *Server) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// initSSEHub initializes the hub before publishing it to background callers.
func (s *Server) initSSEHub() {
	s.sseOnce.Do(func() {
		// A nil *prstatus.Collector must be passed as a nil interface so the
		// hub's nil check (no PR fields attached) works — wrap only when set.
		var pc PRStatusSnapshotter
		if s.prStatus != nil {
			pc = s.prStatus
		}
		s.sseHub = newSSEHub(s.sessions, s.metrics, s.services, pc)
		s.sseHub.codeServerPort = s.codeServerPort
		s.sseHub.canonicalURLFn = s.CanonicalOrigin
		s.sseHub.getOperatorQueue().deliver = s.operatorQueueDeliver()
		s.sseHub.gridAutoNameFn = s.gridAutoNameStep
		s.sseHub.setAutoNameWithGrid(s.autoNameEnabled, s.autoNameDeliver(), s.autoNameGridDeliver())
		s.sseHub.setPRNudge(s.prNudgeAllowed && s.prNudgeEnabled, s.deliverPRNudge)
		s.sseHubRef.Store(s.sseHub)
	})
}

// wakeAllSSE schedules observation of a detector-triggered PR refresh on
// every polled server, including servers without clients.
func (s *Server) wakeAllSSE() {
	h := s.sseHubRef.Load()
	if h == nil {
		return
	}
	h.wakeAll()
}

// WakeSSE wakes the SSE hub for a single server so background writers (such as
// the async ChatStats worker) surface newly stamped pane options immediately.
func (s *Server) WakeSSE(server string) {
	h := s.sseHubRef.Load()
	if h == nil {
		return
	}
	h.wake(server)
}

// SetChatStatsObserver wires the daemon's async ChatStats worker into the SSE
// hub's per-server observation and retention sweeps.
func (s *Server) SetChatStatsObserver(obs ChatStatsObserver) {
	s.initSSEHub()
	s.sseHub.setChatStats(obs)
}

// operatorQueueDeliver fetches fresh sessions inside the detached delivery
// worker, revalidates the queued request, renders current facts, and enters the
// shared prompt-level delivery core.
func (s *Server) operatorQueueDeliver() operatorQueueDeliver {
	return func(ctx context.Context, operatorServer string, request queuedOperatorRequest) error {
		tmpl, ok := operatorTemplates[request.template]
		if !ok {
			return fmt.Errorf("operator template %q is no longer registered", request.template)
		}
		subjectServer := request.subjectServer
		if subjectServer == "" {
			subjectServer = operatorServer
		}
		opSnapshot, err := s.sessions.FetchSessions(ctx, operatorServer)
		if err != nil {
			return fmt.Errorf("%w: %v", errOperatorQueueFetch, err)
		}
		operator := findOperatorWindow(opSnapshot)
		if operator == nil {
			return &operatorReject{http.StatusNotFound, "no operator on this server"}
		}
		subjectSnapshot := opSnapshot
		if subjectServer != operatorServer {
			subjectSnapshot, err = s.sessions.FetchSessions(ctx, subjectServer)
			if err != nil {
				return fmt.Errorf("%w: %v", errOperatorQueueFetch, err)
			}
		}
		if request.windowID != "" {
			if tmpl.serverScoped {
				return fmt.Errorf("operator template %q is not window-scoped", request.template)
			}
			subject := findOperatorSubject(subjectSnapshot, request.windowID)
			if subject == nil {
				return &operatorReject{http.StatusNotFound, "window not found"}
			}
			if subject.Role == validate.RoleOperator || subject == operator {
				return errors.New("operator window cannot be its own request subject")
			}
			return s.deliverOperatorRequest(ctx, subjectServer, operatorServer, subject, operator, tmpl, request.text)
		}
		if !tmpl.serverScoped {
			return fmt.Errorf("operator template %q is not server-scoped", request.template)
		}
		facts := s.buildServerOperatorFacts(ctx, subjectSnapshot, request.text)
		facts.Server = subjectServer
		facts.OperatorServer = operatorServer
		if request.session != "" {
			if !tmpl.acceptsSession {
				return fmt.Errorf("operator template %q does not accept a session scope", request.template)
			}
			var known bool
			facts, known = filterServerOperatorFacts(subjectSnapshot, facts, request.session)
			if !known {
				return fmt.Errorf("no session %s on this server", request.session)
			}
		}
		if tmpl.requiresWaiting && !hasWaitingOperatorFacts(facts) {
			return errors.New("nothing is waiting on this server")
		}
		return s.deliverOperatorPrompt(ctx, operatorServer, operator, tmpl.renderServer(facts), tmpl.chatDelivery)
	}
}

// SetHeadlessChoreRunner overrides the ephemeral one-shot headless chore runner (primarily for tests).
func (s *Server) SetHeadlessChoreRunner(r *operatorloop.HeadlessChoreRunner) {
	s.headlessChoreMu.Lock()
	s.headlessChore = r
	parent := s.lifecycleCtx
	s.headlessChoreMu.Unlock()
	if r != nil && parent != nil {
		r.SetParentContext(parent)
	}
}

// ShutdownHeadlessChores cancels all active in-flight ephemeral headless chores
// owned by this Server and waits for them to exit cleanly.
func (s *Server) ShutdownHeadlessChores() {
	if s == nil {
		return
	}
	s.headlessChoreMu.Lock()
	r := s.headlessChore
	s.headlessChoreMu.Unlock()
	if r != nil {
		r.Shutdown()
	}
}

func (s *Server) headlessChoreRunner() *operatorloop.HeadlessChoreRunner {
	s.headlessChoreMu.Lock()
	defer s.headlessChoreMu.Unlock()
	if s.headlessChore == nil {
		r := operatorloop.NewHeadlessChoreRunner(operatorloop.HeadlessChoreRunnerOptions{
			StatePathFn: func() (string, error) {
				if p := s.operatorStatePathForHandoff(); p != "" {
					return p, nil
				}
				return operator.HostStatePath()
			},
		})
		if s.lifecycleCtx != nil {
			r.SetParentContext(s.lifecycleCtx)
		}
		s.headlessChore = r
	}
	return s.headlessChore
}

func (s *Server) gridAutoNameStep(ctx context.Context) {
	sv := s.getGridService()
	if sv == nil || sv.Store() == nil {
		return
	}
	h := s.sseHubRef.Load()
	if h == nil {
		return
	}
	autoName := h.getAutoName()
	if autoName == nil {
		return
	}
	rec, err := sv.ReconcileWorkspace(ctx)
	if err != nil || rec.StoreState != gridv2.StoreOK {
		return
	}
	autoName.advanceGrid(rec)
}

func (s *Server) autoNameGridDeliver() func(ctx context.Context, hostID string, tab gridv2.ReconciledTab) error {
	return func(ctx context.Context, hostID string, tab gridv2.ReconciledTab) error {
		sv := s.getGridService()
		if sv == nil {
			return nil
		}
		return s.runGridFixTabName(ctx, sv, hostID, tab)
	}
}

// autoNameDeliver builds the auto-name delivery closure using an ephemeral
// one-shot headless chore inside gridd (never injecting into an interactive
// Operator window).
func (s *Server) autoNameDeliver() func(ctx context.Context, subjectServer, operatorServer string, subject, operator *tmux.WindowInfo) error {
	return func(ctx context.Context, subjectServer, _ string, subject, _ *tmux.WindowInfo) error {
		if subject == nil {
			return nil
		}
		var transcriptTail, scrollbackTail string
		if subject.AgentSessionRef != "" && s.locatesChats(subject.AgentProvider) {
			if path, err := s.resolveTranscriptPath(ctx, subject.AgentProvider, subject.AgentSessionRef); err == nil {
				transcriptTail = readLastNLines(path, 30)
			}
		}
		if transcriptTail == "" {
			if paneID := sessions.ResolveAgentContextPane(subject.Panes); paneID != "" && s.tmux != nil {
				if capRes, cerr := s.tmux.CapturePane(ctx, paneID, 30, subjectServer); cerr == nil {
					scrollbackTail = capRes.Text
				}
			}
		}
		res, err := s.headlessChoreRunner().RunFixTabName(ctx, operatorloop.FixTabNameRequest{
			Scope:          subjectServer,
			TabID:          subject.WindowID,
			CurrentTitle:   subject.Name,
			Cwd:            subject.WorktreePath,
			FabChange:      subject.FabChange,
			FabStage:       subject.FabStage,
			TranscriptTail: transcriptTail,
			ScrollbackTail: scrollbackTail,
		})
		if err != nil || res.Unchanged || res.Title == "" {
			return err
		}
		return tmux.RenameWindow(subject.WindowID, res.Title, subjectServer)
	}
}

const maxTranscriptTailBytes int64 = 64 * 1024

func readLastNLines(path string, n int) string {
	if path == "" || n <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return ""
	}
	size := info.Size()
	seeked := false
	if size > maxTranscriptTailBytes {
		if _, serr := f.Seek(size-maxTranscriptTailBytes, io.SeekStart); serr == nil {
			seeked = true
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTranscriptTailBytes))
	if err != nil {
		return ""
	}
	text := string(raw)
	if seeked {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// serverFromRequest extracts and validates the server query parameter from the
// request, defaulting to "default" if absent or invalid.
func serverFromRequest(r *http.Request) string {
	s := r.URL.Query().Get("server")
	if s == "" {
		return "default"
	}
	if validate.ValidateServerName(s) != "" {
		return "default"
	}
	return s
}

// prodSessionFetcher wraps the sessions package for production use. The
// provider, when set (after the tmuxctl Supervisor is up — see
// SetActiveWindowProvider), supplies the Tier-1 event-tracked active window. A
// nil provider degrades FetchSessions to Tier-2-only (base-pointer) behavior.
// The resolver joins relay-forked attach pids onto their conn facts (viewer
// kind "rk"); nil degrades every viewer to kind "tty".
type prodSessionFetcher struct {
	provider sessions.ActiveWindowProvider
	resolver sessions.AttachResolver
}

func (p *prodSessionFetcher) FetchSessions(ctx context.Context, server string) ([]sessions.ProjectSession, error) {
	return sessions.FetchSessions(ctx, server, p.provider, p.resolver)
}

func (p *prodSessionFetcher) FetchLiveSessions(ctx context.Context, server string) ([]sessions.ProjectSession, error) {
	return sessions.FetchLiveSessions(ctx, server, p.provider, p.resolver)
}

// ListWindowLayouts is the tmux-only read for mutation-lock holders.
func (p *prodSessionFetcher) ListWindowLayouts(ctx context.Context, server string) ([]tmux.WindowInfo, error) {
	return tmux.ListServerWindowLayouts(ctx, server)
}

// prodTmuxOps wraps the tmux package for production use.
type prodTmuxOps struct{}

func (p *prodTmuxOps) KillSessionCtx(ctx context.Context, server, session string) error {
	return tmux.KillSessionCtx(ctx, server, session)
}
func (p *prodTmuxOps) KillWindow(windowID, server string) error {
	return tmux.KillWindow(windowID, server)
}
func (p *prodTmuxOps) SendKeysToPane(ctx context.Context, paneID, server string, keys ...string) error {
	return tmux.SendKeysToPane(ctx, paneID, server, keys...)
}
func (p *prodTmuxOps) SelectWindowInSession(session, windowID, server string) error {
	return tmux.SelectWindowInSession(session, windowID, server)
}
func (p *prodTmuxOps) ListWindows(ctx context.Context, session, server string) ([]tmux.WindowInfo, error) {
	return tmux.ListWindows(ctx, session, server)
}
func (p *prodTmuxOps) ResolveWindowSession(ctx context.Context, server, windowID string) (string, error) {
	return tmux.ResolveWindowSession(ctx, server, windowID)
}
func (p *prodTmuxOps) EnsureIsoSession(ctx context.Context, server, windowID string) (string, error) {
	return tmux.EnsureIsoSession(ctx, server, windowID)
}
func (p *prodTmuxOps) SessionClientCount(ctx context.Context, server, session string) (int, error) {
	return tmux.SessionClientCount(ctx, server, session)
}
func (p *prodTmuxOps) SetSessionAgentPreset(session string, name string, server string) error {
	return tmux.SetSessionAgentPreset(session, name, server)
}
func (p *prodTmuxOps) UnsetSessionAgentPreset(session string, server string) error {
	return tmux.UnsetSessionAgentPreset(session, server)
}
func (p *prodTmuxOps) GetSessionAgentPreset(ctx context.Context, server, session string) (string, error) {
	return tmux.GetSessionAgentPreset(ctx, server, session)
}
func (p *prodTmuxOps) SetServerAgentPreset(ctx context.Context, server, name string) error {
	return tmux.SetServerAgentPreset(ctx, server, name)
}
func (p *prodTmuxOps) UnsetServerAgentPreset(ctx context.Context, server string) error {
	return tmux.UnsetServerAgentPreset(ctx, server)
}
func (p *prodTmuxOps) GetServerAgentPreset(ctx context.Context, server string) (string, error) {
	return tmux.GetServerAgentPreset(ctx, server)
}
func (p *prodTmuxOps) SetWindowAgentPreset(ctx context.Context, server, windowID, name string) error {
	return tmux.SetWindowAgentPreset(ctx, server, windowID, name)
}
func (p *prodTmuxOps) UnsetWindowAgentPreset(ctx context.Context, server, windowID string) error {
	return tmux.UnsetWindowAgentPreset(ctx, server, windowID)
}
func (p *prodTmuxOps) ListServers(ctx context.Context) ([]string, error) {
	return tmux.ListServers(ctx)
}
func (p *prodTmuxOps) ListSessions(ctx context.Context, server string) ([]tmux.SessionInfo, error) {
	return tmux.ListSessions(ctx, server)
}
func (p *prodTmuxOps) ComparePRNudgeState(ctx context.Context, windowID, server, expected, value string) (bool, error) {
	return tmux.ComparePRNudgeState(ctx, windowID, server, expected, value)
}
func (p *prodTmuxOps) ReadServerMarks(ctx context.Context, server string) (tmux.ServerMarks, error) {
	return tmux.ReadServerMarks(ctx, server)
}
func (p *prodTmuxOps) ClearPaneMode(ctx context.Context, paneID, server string) error {
	return tmux.ClearPaneModeCtx(ctx, paneID, server)
}
func (p *prodTmuxOps) SetAgentSendBuffer(ctx context.Context, text, server string) error {
	return tmux.SetAgentSendBufferCtx(ctx, text, server)
}
func (p *prodTmuxOps) PasteAgentSendBuffer(ctx context.Context, paneID, server string) error {
	return tmux.PasteAgentSendBufferCtx(ctx, paneID, server)
}
func (p *prodTmuxOps) PasteAgentSendBufferRaw(ctx context.Context, paneID, server string) error {
	return tmux.PasteAgentSendBufferRawCtx(ctx, paneID, server)
}
func (p *prodTmuxOps) PaneAgentState(ctx context.Context, paneID, server string) (tmux.AgentState, error) {
	return tmux.PaneAgentState(ctx, paneID, server)
}
func (p *prodTmuxOps) SendEnterToPane(ctx context.Context, paneID, server string) error {
	return tmux.SendEnterToPaneCtx(ctx, paneID, server)
}
func (p *prodTmuxOps) CapturePane(ctx context.Context, paneID string, lines int, server string) (tmux.PaneCapture, error) {
	return tmux.CapturePaneInputCtx(ctx, paneID, lines, server)
}

// NewRouter creates the chi router with all middleware and routes.
// Uses production dependencies (live tmux, real session fetcher).
// The ctx controls the lifecycle of background goroutines (e.g., metrics collector).
// cfg is the caller's single startup-resolved config snapshot — the Server
// never re-loads config, so the bound listener, /api/health's advertised
// tunnel port, and the /code/ proxy target can never diverge.
// allowPRNudge is the caller's build-level actuation gate.
func NewRouter(ctx context.Context, logger *slog.Logger, cfg config.Config, allowPRNudge bool) chi.Router {
	router, _ := NewRouterAndServer(ctx, logger, cfg, allowPRNudge)
	return router
}

// prDetectorSource merges branch- and fab-derived candidates by canonical URL,
// keeping only OPEN PRs. Collector state overrides the refresher's fallback state.
func prDetectorSource(branchEntries []prstatus.SeedBranchPR, urlEntries []prstatus.BranchPR, snapshot map[string]prstatus.PRStatus) []string {
	candidates := make([]prstatus.BranchPR, 0, len(branchEntries)+len(urlEntries))
	for _, entry := range branchEntries {
		candidates = append(candidates, entry.PR)
	}
	candidates = append(candidates, urlEntries...)

	seen := make(map[string]bool, len(candidates))
	urls := make([]string, 0, len(candidates))
	for _, pr := range candidates {
		if pr.URL == "" || seen[pr.URL] {
			continue
		}
		state := pr.State
		if st, ok := snapshot[pr.URL]; ok {
			state = st.State
		}
		if !strings.EqualFold(state, "open") {
			continue
		}
		seen[pr.URL] = true
		urls = append(urls, pr.URL)
	}
	return urls
}

// NewRouterAndServer is the variant of NewRouter that also returns the
// underlying *Server, so callers (`rk serve`) can wire in additional hooks
// such as the tmuxctl WindowChangeSubscriber once their Supervisor is up.
// cfg is the caller's startup-resolved config snapshot (see NewRouter).
func NewRouterAndServer(ctx context.Context, logger *slog.Logger, cfg config.Config, allowPRNudge bool) (chi.Router, *Server) {
	return NewRouterAndServerWithOptions(ctx, logger, cfg, allowPRNudge, RouterOptions{})
}

// NewRouterAndServerWithOptions constructs the router and *Server with explicit
// ServerMode and optional embedded SPA filesystem.
func NewRouterAndServerWithOptions(ctx context.Context, logger *slog.Logger, cfg config.Config, allowPRNudge bool, opts RouterOptions) (chi.Router, *Server) {
	hostname, _ := os.Hostname()

	// The daemon's own username, for the frontend's derived SSH destination
	// (the fallback when the ssh_host setting is unset). Best-effort: a failed
	// lookup leaves it empty and the health response omits the field.
	sshUser := ""
	if u, err := user.Current(); err == nil {
		sshUser = u.Username
	}

	mc := metrics.NewCollector(metricsPollInterval)
	mc.Start(ctx)

	svc := ports.NewCollector(servicesPollInterval)
	svc.Start(ctx)

	pc := prstatus.NewCollector(prStatusPollInterval)
	// Seed the branch refresher's viewer head-index from the collector's ONE
	// batched GraphQL call: the batch already carries every recent
	// viewer-authored PR's head repo + ref, so the refresher can JOIN most
	// observed pairs instead of spawning a `gh pr list` per pair. Wired BEFORE
	// pc.Start so the collector's immediate first refresh has somewhere to land.
	//
	// The cold-start guarantee does NOT rest on this ordering: the collector's first
	// fetch completes at an unpredictable time relative to the first SSE
	// registrations (and on the restart path the registrations win), so
	// StoreViewerIndex itself wakes the refresher after a non-empty store. Either
	// arrival order converges on one debounced index-served pass. NewTestRouter
	// leaves this unwired — an unseeded index simply misses and every pair falls
	// back to gh.
	pc.SetViewerPRSink(prstatus.DefaultBranchRefresher.StoreViewerIndex)

	// Disk seed: pre-fill both pollers' last-good state from
	// $XDG_STATE_HOME/hexokit/prstatus.json and attach the write hooks, BEFORE either
	// Start — the cold-start machinery above is network-gated, so a restart while
	// gh is slow/offline/rate-limited would otherwise start blank. The seed is
	// never authoritative (the immediate first fetch replaces it wholesale,
	// authoritative negatives included) and a missing/corrupt file is a silent
	// cold start. NewTestRouter leaves this unwired — unit tests never touch the
	// real state dir.
	prstatus.AttachSeedCache(pc, prstatus.DefaultBranchRefresher)

	pc.Start(ctx)

	// Branch→PR refresher: resolves observed (repo, branch) pairs
	// to their open PR on a background tick so the SSE hot path (which only
	// registers pairs + joins the snapshot) never spawns gh. Started next to the
	// viewer-wide collector; both exit on ctx cancellation.
	prstatus.DefaultBranchRefresher.Start(ctx)

	registry := &attachRegistry{byPID: map[int]sessions.AttachMeta{}}
	startupSettings := settings.Load()
	s := &Server{
		logger:              logger,
		lifecycleCtx:        ctx,
		sessions:            &prodSessionFetcher{resolver: registry.Lookup},
		tmux:                &prodTmuxOps{},
		riff:                prodRiffEngine{},
		hop:                 hop.NewClient(),
		hostname:            hostname,
		sshUser:             sshUser,
		codeServerPort:      cfg.ResolvedCodeServerPort(), // 0 = degenerate config (probe off)
		listenPort:          cfg.Port,
		autoNameEnabled:     startupSettings.AutoName,
		prNudgeAllowed:      allowPRNudge,
		prNudgeEnabled:      startupSettings.PRNudge,
		metrics:             mc,
		services:            svc,
		prStatus:            pc,
		cronFactsFn:         cron.GatherFactsLive,
		cronRunsDirFn:       operatorloop.Dir,
		attachRegistry:      registry,
		allowDefaultGridSvc: true,
		serverMode:          opts.ServerMode,
	}
	s.setSPAFS(opts.SPAFS)
	s.refreshCollectorFn = func(ctx context.Context) {
		if s.prStatus != nil {
			s.prStatus.RefreshNow(ctx)
		}
	}
	s.refreshBranchFn = prstatus.DefaultBranchRefresher.RefreshNow

	// Conditional-REST change detector: polls the live OPEN PRs' REST
	// endpoints with ETag/If-None-Match at a tight cadence (304s are free
	// against the primary rate limit) and, on a flip, drives the existing
	// re-derivation chain — one batched collector refresh, a TARGETED branch
	// re-resolve of the changed URLs (never a full RefreshNow: that is one
	// `gh pr list` per registered pair), and a hub wake so clients see the new snapshot
	// without waiting out the SSE safety tick. The detector writes no PR
	// state itself; the timed pollers stay the reconciliation safety net.
	// NewTestRouter leaves this unwired — unit tests never touch the network.
	det := prstatus.NewDetector(prChangeDetectInterval)
	det.SetSource(func() []string {
		return prDetectorSource(
			prstatus.DefaultBranchRefresher.ObservedEntries(),
			prstatus.DefaultBranchRefresher.ObservedURLEntries(),
			pc.Snapshot(),
		)
	})
	watch := newPlanWatcher(s)
	det.SetOnChange(s.onPRChange(watch))
	s.initSSEHub()
	go s.sseHub.poll(ctx)
	det.Start(ctx)
	go watch.run(ctx)
	return s.buildRouter(), s
}

// onPRChange is the PR detector's handler: it re-derives the changed PRs, wakes
// the hub, then has the plan watcher announce the plans affected.
func (s *Server) onPRChange(watch *planWatcher) func(context.Context, []prstatus.DetectedChange) {
	return func(ctx context.Context, changed []prstatus.DetectedChange) {
		urls := make([]string, 0, len(changed))
		for _, ch := range changed {
			urls = append(urls, ch.URL)
		}
		if s.refreshCollectorFn != nil {
			s.refreshCollectorFn(ctx)
		}
		prstatus.DefaultBranchRefresher.RefreshURLs(ctx, urls)
		s.wakeAllSSE()
		watch.pass(ctx)
	}
}

// NewTestRouter creates a chi router with injectable dependencies for testing.
// The riff engine is left nil (the riff handler tests inject one directly via
// NewTestRouterWithRiff); riff-unrelated tests never reach it.
func NewTestRouter(logger *slog.Logger, sf SessionFetcher, ops TmuxOps, hostname string) chi.Router {
	s := &Server{
		logger:   logger,
		sessions: sf,
		tmux:     ops,
		hostname: hostname,
	}
	seedTestPorts(s)
	return s.buildRouter()
}

// seedTestPorts seeds the startup-resolved ports the way NewRouterAndServer
// does, so test routers resolve them exactly once at construction — a later
// env/config change inside the test must not move /code/ or `tunnel`, just
// like a mid-run edit cannot move them in production.
func seedTestPorts(s *Server) {
	cfg := config.Load()
	s.listenPort = cfg.Port
	s.codeServerPort = cfg.ResolvedCodeServerPort()
}

// NewTestRouterAndServerWithOptions constructs a test router and *Server with
// explicit ServerMode and optional embedded SPA filesystem.
func NewTestRouterAndServerWithOptions(logger *slog.Logger, sf SessionFetcher, ops TmuxOps, hostname string, opts RouterOptions) (chi.Router, *Server) {
	s := &Server{
		logger:     logger,
		sessions:   sf,
		tmux:       ops,
		hostname:   hostname,
		serverMode: opts.ServerMode,
	}
	s.setSPAFS(opts.SPAFS)
	seedTestPorts(s)
	return s.buildRouter(), s
}

// NewTestRouterAndServer is NewTestRouter plus the *Server, so tests can
// drive the setter-wired surfaces (SetMCPHandler).
func NewTestRouterAndServer(logger *slog.Logger, sf SessionFetcher, ops TmuxOps, hostname string) (chi.Router, *Server) {
	s := &Server{
		logger:   logger,
		sessions: sf,
		tmux:     ops,
		hostname: hostname,
	}
	seedTestPorts(s)
	return s.buildRouter(), s
}

// NewTestRouterWithRiff is NewTestRouter plus an injected RiffEngine, used by the
// riff handler tests to supply a mock engine without touching the shared
// TmuxOps/mockTmuxOps surface.
func NewTestRouterWithRiff(logger *slog.Logger, sf SessionFetcher, ops TmuxOps, engine RiffEngine, hostname string) chi.Router {
	router, _ := NewTestRouterWithRiffAndServer(logger, sf, ops, engine, hostname)
	return router
}

// NewTestRouterWithRiffAndServer is NewTestRouterWithRiff plus the *Server, so
// tests can wire the chat rig (facts + locator) behind the capability gates.
func NewTestRouterWithRiffAndServer(logger *slog.Logger, sf SessionFetcher, ops TmuxOps, engine RiffEngine, hostname string) (chi.Router, *Server) {
	s := &Server{
		logger:   logger,
		sessions: sf,
		tmux:     ops,
		riff:     engine,
		hostname: hostname,
	}
	seedTestPorts(s)
	return s.buildRouter(), s
}

// NewTestRouterWithHop is NewTestRouter plus an injected HopOps, used by the
// hop handler tests to stub the hop CLI wrapper.
func NewTestRouterWithHop(logger *slog.Logger, sf SessionFetcher, ops TmuxOps, hopOps HopOps, hostname string) chi.Router {
	s := &Server{
		logger:   logger,
		sessions: sf,
		tmux:     ops,
		hop:      hopOps,
		hostname: hostname,
	}
	seedTestPorts(s)
	return s.buildRouter()
}

// SetSSHUser seeds the derived daemon username surfaced on GET /api/health.
// Production wiring reads it from os/user.Current in NewRouterAndServer;
// tests use this seam directly (mirrors SetVersion).
func (s *Server) SetSSHUser(user string) {
	s.sshUser = user
}

// SetMCPHandler wires the MCP streamable-HTTP handler behind /mcp (the
// SetVersion/SetUpdateChecker precedent — called by `rk serve` before
// ListenAndServe). Until set, /mcp answers 503 (see handleMCP).
func (s *Server) SetMCPHandler(h http.Handler) {
	s.mcpHandler = h
}

// SetTailnet wires the embedded tsnet manager backing /api/tailscale/*,
// POST /api/settings tailscale.* reconciliation, and GET /api/health
// canonicalUrl.
func (s *Server) SetTailnet(tc tailnetController) {
	s.tailnet = tc
}

// SetGridService injects a *gridpages.Service (primarily for serverboot and tests).
func (s *Server) SetGridService(sv *gridpages.Service) {
	s.gridServiceMu.Lock()
	s.gridService = sv
	s.gridServiceMu.Unlock()
	if sv != nil && sv.Store() != nil {
		sv.SetTabCloseHook(s.handleGridTabClosed)
		s.SetPlanBindings(planbindings.NewService(gridpages.NewPlanBindingsCoordinator(sv.Store())))
	} else {
		s.SetPlanBindings(nil)
	}
}

func (s *Server) handleGridTabClosed(_ context.Context, closedTabID string, cleanup gridv2.TabBindingCleanupResult) {
	statePath := s.operatorStatePathForHandoff()
	if statePath != "" {
		if _, err := operator.ReconcileTabClose(statePath, closedTabID, operator.ReconcileTabCloseOptions{
			ClearedHostOperator:     cleanup.ClearedHostOperator,
			ClearedOperatorPlanKeys: cleanup.ClearedOperatorPlanKeys,
		}); err != nil && s.logger != nil {
			s.logger.Warn("tab close reconciliation failed", "tab_id", closedTabID, "err", err)
		}
	}
	if len(cleanup.ClearedOperatorPlanKeys) > 0 {
		s.NotifyPlansChanged(cleanup.ClearedOperatorPlanKeys...)
	}
	s.wakeAllSSE()
	s.notifyHostWake()
}

// GridService returns the server's singleton *gridpages.Service.
func (s *Server) GridService() *gridpages.Service {
	return s.getGridService()
}

// InitGridService binds an explicit schema v3 *gridpages.Store and *gridpages.MuxManager
// as the server's singleton Grid Pages + multi-plan bindings services.
func (s *Server) InitGridService(store *gridpages.Store, muxMgr *gridpages.MuxManager) *gridpages.Service {
	if store == nil {
		return nil
	}
	if muxMgr == nil {
		muxMgr = gridpages.NewDefaultMuxManager()
	}
	sv := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{
		Viewers: s.GmuxViewers().GridV2Lookup(),
	})
	s.SetGridService(sv)
	return sv
}

// CloseGridService closes the server's Grid Pages SQLite store on shutdown.
func (s *Server) CloseGridService() error {
	s.gridServiceMu.Lock()
	sv := s.gridService
	s.gridService = nil
	s.gridServiceMu.Unlock()
	s.SetPlanBindings(nil)
	if sv == nil {
		return nil
	}
	return sv.Close()
}

func (s *Server) healthGridService() *gridpages.Service {
	s.gridServiceMu.Lock()
	sv := s.gridService
	allowDefault := s.allowDefaultGridSvc
	s.gridServiceMu.Unlock()
	if sv != nil {
		return sv
	}
	if !allowDefault {
		return nil
	}
	return s.getGridService()
}

func (s *Server) getGridService() *gridpages.Service {
	s.gridServiceMu.Lock()
	defer s.gridServiceMu.Unlock()
	return s.gridService
}

func (s *Server) requireGridService(w http.ResponseWriter) *gridpages.Service {
	sv := s.getGridService()
	if sv == nil || sv.Store() == nil {
		writeJSON(w, http.StatusServiceUnavailable, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "grid service unavailable",
		})
		return nil
	}
	return sv
}

// SetGmuxResolver sets the SocketResolver used by /ws/grid/terminals.
func (s *Server) SetGmuxResolver(r gmux.SocketResolver) {
	s.gmuxResolver = r
}

func (s *Server) getGmuxResolver() gmux.SocketResolver {
	if s.gmuxResolver != nil {
		return s.gmuxResolver
	}
	return gmux.HostSocketResolver{}
}

// GmuxViewers returns the Server's ephemeral GmuxViewerRegistry.
func (s *Server) GmuxViewers() *GmuxViewerRegistry {
	s.gmuxViewersOnce.Do(func() {
		s.gmuxViewers = NewGmuxViewerRegistry()
	})
	return s.gmuxViewers
}

// SetGmuxSchedConfig overrides /ws/grid/terminals queue bounds (used in tests).
func (s *Server) SetGmuxSchedConfig(cfg GmuxSchedConfig) {
	s.gmuxSchedCfg = cfg
}

// NotifyHostsChanged broadcasts a host-global `event: hosts` frame with a
// monotonically increasing generation counter to all connected /ws/state clients.
func (s *Server) NotifyHostsChanged() {
	h := s.sseHubRef.Load()
	if h == nil && s.sseHub != nil {
		h = s.sseHub
	}
	if h == nil {
		return
	}
	h.notifyHostsChanged()
}

// hasStateClients reports whether any /ws/state connection is open.
func (s *Server) hasStateClients() bool {
	h := s.sseHubRef.Load()
	return h != nil && h.stateClientCount() > 0
}

// NotifyPlansChanged broadcasts `event: plans` for the named project slugs to
// all connected /ws/state clients. Safe to call before the hub exists.
func (s *Server) NotifyPlansChanged(slugs ...string) {
	if h := s.sseHubRef.Load(); h != nil && len(slugs) > 0 {
		h.notifyPlansChanged(slugs)
	}
}

// SetHostWakeNotify wires the HostLoop's immediate-wake callback onto Server.
func (s *Server) SetHostWakeNotify(fn func()) {
	s.hostWakeNotify = fn
}

func (s *Server) notifyHostWake() {
	if s.hostWakeNotify != nil {
		s.hostWakeNotify()
	}
}

// SetTailscaleStatus updates the SSE hub's host-global `event: tailscale` slot
// and broadcasts on change. Safe to call before any client connects.
func (s *Server) SetTailscaleStatus(st tailnet.Status) {
	s.initSSEHub()
	s.sseHub.setTailscaleStatus(st)
}

func (s *Server) canonicalURL() string {
	if s.tailnet == nil {
		return ""
	}
	return s.tailnet.Status().CanonicalURL
}

// CanonicalOrigin returns the daemon's normalized canonical HTTPS origin
// when tailnet is ready, or "" when local-only. Zero subprocess calls.
func (s *Server) CanonicalOrigin() string {
	raw := strings.TrimSpace(s.canonicalURL())
	if raw == "" {
		return ""
	}
	norm, err := hosts.NormalizeOrigin(raw)
	if err != nil {
		return ""
	}
	return norm
}

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()

	// Middleware stack
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", HeaderAPIVersion},
		ExposedHeaders:   []string{"X-Gig-Export-Id"},
		AllowCredentials: false,
		MaxAge:           300,
	}))
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(s.apiAuthMiddleware)
	r.Use(s.apiVersionGuardMiddleware)

	// API routes
	r.Get("/api/health", s.handleHealth)
	r.Get("/api/daemon/autostart", s.handleDaemonAutostart)
	r.Post("/api/daemon/autostart", s.handleDaemonAutostartPost)
	r.Get("/api/sessions", s.handleSessionsList)
	// Cron — server-scoped schedule entries: entries + derived facts (GET) and
	// the create/delete/mute/pin/edit mutations (POST per §IX), each mutation waking the
	// SSE hub explicitly (file writes emit no tmux event). See api/cron.go.
	r.Get("/api/cron", s.handleCronList)
	r.Post("/api/cron/create", s.handleCronCreate)
	r.Post("/api/cron/delete", s.handleCronDelete)
	r.Post("/api/cron/mute", s.handleCronMute)
	r.Post("/api/cron/pin", s.handleCronPin)
	r.Post("/api/cron/edit", s.handleCronEdit)
	r.Post("/api/cron/tick", s.handleCronTick)
	r.Get("/api/operator/notes", s.handleOperatorNotes)
	r.Post("/api/operator/notes", s.handleOperatorNoteAdd)
	r.Get("/api/operator/autopilot/status", s.handleAutopilotStatus)
	r.Post("/api/operator/autopilot/queue", s.handleAutopilotQueue)
	r.Post("/api/operator/autopilot/step", s.handleAutopilotStep)
	r.Post("/api/operator/autopilot/stop", s.handleAutopilotStop)
	r.Post("/api/operator/autopilot/rm", s.handleAutopilotRemove)
	r.Post("/api/operator/autopilot/resume", s.handleAutopilotResume)
	r.Post("/api/operator/autopilot/pause", s.handleAutopilotPause)
	r.Get("/api/operator/track", s.handleOperatorTrackGet)
	r.Post("/api/operator/track/add", s.handleOperatorTrackAdd)
	r.Post("/api/operator/track/update", s.handleOperatorTrackUpdate)
	r.Post("/api/operator/track/observe", s.handleOperatorTrackObserve)
	r.Post("/api/operator/track/rm", s.handleOperatorTrackRm)
	r.Post("/api/operator/track/note", s.handleOperatorTrackNote)
	r.Post("/api/operator/track/pause", s.handleOperatorTrackPause)
	r.Post("/api/operator/track/resume", s.handleOperatorTrackResume)
	r.Post("/api/operator/check", s.handleOperatorCheck)
	r.Post("/api/operator/brief", s.handleOperatorBrief)
	r.Post("/api/operator/adopt", s.handleOperatorAdopt)
	// Activity rows (loop lines joined with check and run records) and a run's
	// brief / log contents — read-only. See api/operator_activity.go.
	r.Get("/api/operator/activity", s.handleOperatorActivity)
	r.Get("/api/operator/runs/{server}/{id}/brief", s.handleOperatorRunFile(operatorloop.BriefPath, false))
	r.Get("/api/operator/runs/{server}/{id}/log", s.handleOperatorRunFile(operatorloop.LogPath, true))
	r.Post("/api/windows/{windowId}/open-url", s.handleOpenURL)
	r.Post("/api/windows/{windowId}/send", s.handleWindowSend)
	// Operator actuation seam — templated work items delivered to the server's
	// operator window via the shared injection engine (see api/send.go and
	// api/operator.go).
	r.Post("/api/windows/{windowId}/operator-request", s.handleOperatorRequest)
	// Server-scoped half of the seam — templates with no subject window. See
	// api/operator.go.
	r.Post("/api/operator-request", s.handleServerOperatorRequest)
	// Start the server's operator window — execs this daemon's own binary as
	// `rk operator -L <server> --json` and answers on the JSON receipt. See
	// api/operator_start.go.
	r.Post("/api/operator/start", s.handleOperatorStart)
	// The trigger door's HTTP half — writes the server's wake marker the cron
	// tick consumes. See api/operator_wake.go.
	r.Post("/api/operator/wake", s.handleOperatorWake)
	r.Get("/api/directories", s.handleDirectories)
	r.Get("/api/worktrees", s.handleWorktrees)
	r.Post("/api/sessions/{session}/upload", s.handleUpload)
	r.Post("/api/preview-scope", s.handlePreviewScope)
	r.Get("/api/plans", s.handlePlanList)
	r.Get("/api/plans/discover", s.handlePlanDiscover)
	r.Get("/api/plans/issues/{key}", s.handlePlanIssueShow)
	r.Post("/api/plans/projects/create", s.handlePlanProjectCreate)
	r.Post("/api/plans/unbind", s.handlePlanUnbind)
	r.Post("/api/plans/tick", s.handlePlanTick)
	r.Get("/api/plans/{id}", s.handlePlanGet)
	r.Get("/api/plans/{id}/artifacts/*", s.handlePlanArtifact)
	r.Get("/api/plans/{id}/milestones", s.handlePlanMilestonesList)
	r.Post("/api/plans/{id}/milestones/create", s.handlePlanMilestoneCreate)
	r.Post("/api/plans/{id}/milestones/assign", s.handlePlanMilestoneAssign)
	r.Post("/api/plans/{id}/bind", s.handlePlanBind)
	r.Post("/api/plans/{id}/execution-host", s.handlePlanExecutionHost)
	r.Post("/api/plans/{id}/link", s.handlePlanLink)
	r.Post("/api/plans/{id}/unlink", s.handlePlanUnlink)
	r.Post("/api/plans/{id}/tick", s.handlePlanTick)
	r.Post("/api/plans/{id}/refresh", s.handlePlanRefresh)
	r.Post("/api/plans/{id}/policy/preview", s.handlePlanPolicyPreview)
	r.Post("/api/plans/{id}/policy", s.handlePlanPolicy)
	r.Post("/api/plans/{id}/pause", s.handlePlanPause)
	r.Post("/api/plans/{id}/retarget/preview", s.handlePlanRetargetPreview)
	r.Post("/api/plans/{id}/retarget", s.handlePlanRetarget)
	r.Post("/api/plans/{id}/propose", s.handlePlanPropose)
	r.Post("/api/plans/{id}/map", s.handlePlanMapUpdate)
	r.Post("/api/plans/{id}/issues/create", s.handlePlanIssueCreate)
	r.Post("/api/plans/{id}/issues/{key}/answer", s.handlePlanAnswer)
	r.Post("/api/plans/{id}/issues/{key}/reject", s.handlePlanReject)
	r.Post("/api/plans/{id}/issues/{key}/state", s.handlePlanState)
	r.Post("/api/plans/{id}/issues/{key}/claim", s.handlePlanClaim)
	r.Post("/api/plans/{id}/issues/{key}/report", s.handlePlanReport)
	r.Post("/api/plans/{id}/issues/{key}/mode", s.handlePlanIssueMode)
	r.Post("/api/plans/{id}/issues/{key}/chart", s.handlePlanChart)
	r.Post("/api/plans/{id}/issues/{key}/preflight", s.handlePlanPreflight)
	r.Post("/api/plans/{id}/issues/{key}/worktree/cleanup", s.handlePlanWorktreeCleanup)
	r.Post("/api/plans/{id}/issues/{key}/retry", s.handlePlanRetry)
	r.Post("/api/plans/{id}/issues/{key}/clone-and-retry", s.handlePlanCloneAndRetry)
	r.Post("/api/plans/{id}/issues/{key}/result", s.handlePlanResult)
	r.Post("/api/plans/{id}/issues/{key}/comment", s.handlePlanIssueComment)
	r.Post("/api/plans/{id}/issues/{key}/block", s.handlePlanIssueBlock)
	r.Post("/api/plans/{id}/issues/{key}/unblock", s.handlePlanIssueUnblock)
	r.Post("/api/plans/{id}/issues/{key}/duplicate", s.handlePlanIssueDuplicate)
	r.Post("/api/plans/{id}/issues/{key}/supersede", s.handlePlanIssueSupersede)
	r.Post("/api/plans/{id}/issues/{key}/relate", s.handlePlanIssueRelate)
	r.Post("/api/plans/{id}/issues/{key}/unrelate", s.handlePlanIssueUnrelate)

	// Linear multi-account authentication & OAuth 2.0 PKCE (uniform GET/POST,
	// write-only secrets). See api/linear_auth.go.
	r.Get("/api/linear/auth/status", s.handleLinearAuthStatus)
	r.Post("/api/linear/auth/key", s.handleLinearAuthKey)
	r.Post("/api/linear/auth/oauth/start", s.handleLinearOAuthStart)
	r.Get("/api/linear/auth/oauth/callback", s.handleLinearOAuthCallback)
	r.Post("/api/linear/auth/oauth/complete", s.handleLinearOAuthComplete)
	r.Post("/api/linear/auth/remove", s.handleLinearAuthRemove)

	r.Post("/api/update", s.handleUpdate)
	r.Post("/api/updates/check", s.handleUpdatesCheck)
	r.Post("/api/announcements/{id}/shown", s.handleAnnouncementShown)
	r.Post("/api/announcements/{id}/dismiss", s.handleAnnouncementDismiss)
	r.Post("/api/announcements/posts/{id}/read", s.handleAnnouncementRead)
	r.Post("/api/restart", s.handleRestart)
	r.Post("/api/code-server/restart", s.handleCodeServerRestart)

	// Riff presets list (GET). See api/riff.go.
	r.Get("/api/riff/presets", s.handleRiffPresets)

	// hop personal repo registry (Constitution III & IX). See api/hop.go.
	r.Get("/api/hop/repos", s.handleHopRepos)
	r.Post("/api/hop/scan", s.handleHopScan)
	r.Post("/api/hop/add", s.handleHopAdd)
	r.Post("/api/hop/clone", s.handleHopClone)
	r.Post("/api/hop/rm", s.handleHopRm)

	// Server list + wake routes
	r.Get("/api/servers", s.handleServersList)
	r.Post("/api/servers/wake", s.handleServerWake)

	// Settings (global, not per-server) — one registry-driven surface:
	// GET returns registry metadata + current values; POST is a partial merge
	// (present keys set, null unsets) per Constitution IX.
	r.Get("/api/settings", s.handleGetSettings)
	r.Post("/api/settings", s.handlePostSettings)
	r.Post("/api/settings/instance-color/init", s.handleInitInstanceColor)

	// fab-kit's machine-wide config (~/.fab-kit/config.yaml) — the Dispatch
	// section of the Agents tab. Wraps the `fab config` CLI; GET re-reads fab
	// every time, POST is a partial merge (null unsets). Agent presets live in
	// gig: the routes below wrap its CLI the same way.
	r.Get("/api/fab-config", s.handleGetFabConfig)
	r.Post("/api/fab-config", s.handlePostFabConfig)
	r.Get("/api/gig/presets", s.handleGetGigPresets)
	r.Get("/api/gig/presets/show", s.handleShowGigPreset)
	r.Get("/api/gig/models", s.handleGetGigModels)
	r.Post("/api/gig/models/refresh", s.handleRefreshGigModels)
	r.Get("/api/gig/clis/status", s.handleGetGigClisStatus)
	r.Post("/api/gig/clis/install", s.handleInstallGigCli)
	r.Post("/api/gig/clis/upgrade", s.handleUpgradeGigCli)
	r.Get("/api/gig/quota", s.handleGetGigQuota)
	r.Get("/api/gig/mcp", s.handleGetGigMcp)
	r.Post("/api/gig/mcp/install", s.handleInstallGigMcp)
	r.Post("/api/gig/mcp/remove", s.handleRemoveGigMcp)
	r.Post("/api/gig/presets/put", s.handlePutGigPreset)
	r.Post("/api/gig/presets/duplicate", s.handleDuplicateGigPreset)
	r.Post("/api/gig/presets/rename", s.handleRenameGigPreset)
	r.Post("/api/gig/presets/delete", s.handleDeleteGigPreset)
	r.Post("/api/gig/presets/use", s.handleUseGigPreset)

	// GUI surface — the status document (GET, incl. the apps list the
	// off-confirm renders), the supervisor restart, the allowlisted
	// terminal/browser launcher, the live desktop resize, and the no-op ping
	// (POST per §IX). On/off ride POST /api/settings (the gui.enabled side
	// effect). See api/gui.go.
	r.Get("/api/gui/{id}", s.handleGuiStatus)
	r.Post("/api/gui/{id}/restart", s.handleGuiRestart)
	r.Post("/api/gui/{id}/launch", s.handleGuiLaunch)
	r.Post("/api/gui/{id}/resize", s.handleGuiResize)
	r.Post("/api/gui/{id}/ping", s.handleGuiPing)
	// ChatGPT connector: the write-only runtime key and the restart verb (POST
	// per §IX). On/off and the tunnel ID ride POST /api/settings. See
	// api/openaimcp.go and docs/specs/openai-mcp.md.
	r.Post("/api/openai-mcp/key", s.handleOpenAIMCPKey)
	r.Post("/api/openai-mcp/restart", s.handleOpenAIMCPRestart)

	// Embedded Tailscale (tsnet) lifecycle & status (uniform POST per §IX).
	r.Get("/api/tailscale/status", s.handleTailscaleStatus)
	r.Post("/api/tailscale/login", s.handleTailscaleLogin)
	r.Post("/api/tailscale/logout", s.handleTailscaleLogout)
	r.Post("/api/tailscale/rename", s.handleTailscaleRename)
	r.Post("/api/tailscale/retry", s.handleTailscaleRetry)

	// Shared direct/tailnet host store + unified host view (uniform POST per §IX).
	r.Get("/api/hosts", s.handleHostsList)
	r.Post("/api/hosts/add", s.handleHostsAdd)
	r.Post("/api/hosts/remove", s.handleHostsRemove)
	r.Post("/api/hosts/check", s.handleHostsCheck)
	r.Post("/api/hosts/update-url", s.handleHostsUpdateURL)
	r.Post("/api/hosts/link", s.handleHostsLink)

	// Web Push: VAPID key (read), subscribe + notify (mutations, POST per §IX)
	r.Get("/api/push/vapid-public-key", s.handlePushVAPIDPublicKey)
	r.Post("/api/push/subscribe", s.handlePushSubscribe)
	r.Post("/api/notify", s.handleNotify)

	// Frame-refusal probe — read-only header fetch for the web tile's
	// embedding check (absolute external URLs only). See api/framecheck.go.
	r.Get("/api/frame-check", s.handleFrameCheck)

	// Reverse proxy for iframe windows
	r.HandleFunc("/proxy/{port}/*", s.handleProxy)
	r.HandleFunc("/proxy/{port}", s.handleProxy)

	// Content route for `rk present` file/dir targets — the serve root is
	// derived from tmux at request time (Constitution II/X). One handler
	// serves BOTH arms, sniffed on the first path segment's shape (chi cannot
	// distinguish /present/{seg}/* forms, so the sniff is the disambiguator):
	// ^@[0-9]+$ → the legacy slot form /present/@N/{n}/{path}?server= (one
	// release — n-less maps to slot 1, slot-1 dual-reads the retired
	// @rk_win_present_root); otherwise → the new content-keyed form
	// /present/{server}/{roothash}/{path} resolving against the server's
	// declared roots (see api/present.go).
	r.HandleFunc("/present/{windowId}/*", s.handlePresent)
	r.HandleFunc("/present/{windowId}", s.handlePresent)

	// The stable code-server route — same proxy machinery as
	// /proxy/{port} with a FIXED pathname (workspace-state identity); the port
	// is resolved server-side and never appears in a URL.
	r.HandleFunc("/code/*", s.handleCode)
	r.HandleFunc("/code", s.handleCode)

	// State socket — muxed session-state + host-metrics stream (replaces the
	// retired GET /api/sessions/stream SSE edge; see api/state_ws.go).
	r.Get("/ws/state", s.handleStateWS)

	// Terminals socket — muxed terminal I/O: ONE WebSocket per tab carrying all
	// pane relay streams (replaces the retired per-pane GET /relay/{windowId} +
	// handleRelay; see api/terminals_ws.go).
	r.Get("/ws/terminals", s.handleTerminalsWS)

	// Grid terminals socket — authenticated multiplexed HMXP v1 relay to
	// gmuxd Unix domain sockets (see api/gmux_ws.go).
	r.Get("/ws/grid/terminals", s.handleGridTerminalsWS)

	// Grid Pages API v2 routes (Workspace, Pages, Tabs, Terminals, Resolve, Ops, Plan Bindings, Riff).
	v2Handler := NewGridV2Handler(nil, GridV2HandlerOptions{
		ServerMode:  s.ServerMode().String(),
		ServiceFn:   s.getGridService,
		StatePathFn: s.operatorStatePathForHandoff,
		OnWorkspaceChanged: func() {
			s.wakeAllSSE()
			s.notifyHostWake()
		},
	})
	v2Handler.RegisterDataRoutes(r)
	s.RegisterPlanBindingsV2Routes(r)
	r.Post("/api/grid/riff", s.handleGridRiff)

	// GUI relay — the raw RFB byte stream of the host desktop over WS (binary
	// frames only; the backend never listens on TCP itself). See api/gui_ws.go.
	r.Get("/ws/gui/{id}", s.handleGuiWS)

	// Web-tile tunnel — dials target TCP from this host and pipes bytes over
	// the socket (Origin-less clients only). See api/tunnel_ws.go.
	r.Get("/ws/tunnel", s.handleTunnelWS)

	// MCP streamable-HTTP transport — POST (client→server), GET (SSE stream),
	// DELETE (session end) on ONE path, the single recorded Constitution IX
	// exception (docs/specs/api.md § MCP). chi's Handle matches every method;
	// the SDK handler answers 405 for anything else. CORS stays
	// [GET POST OPTIONS]: MCP clients are not browsers, and rs/cors passes a
	// non-preflight DELETE through without headers. See api/mcp.go.
	r.Handle(mcp.HTTPRoutePath, http.HandlerFunc(s.handleMCP))

	if !s.ServerMode().IsHeadless() {
		// PWA identity assets — explicit GET routes registered BEFORE the SPA
		// catch-all so the instance accent (config.yaml instance_color, read per
		// request) can tint the manifest, Dock icons, and tab favicon; with no
		// owned accent these serve the stock bytes byte-identically. See api/pwa.go.
		r.Get("/manifest.json", s.handleManifest)
		r.Get("/generated-icons/favicon.svg", s.handleFavicon)
		r.Get("/generated-icons/icon-192.png", s.handleGeneratedIcon)
		r.Get("/generated-icons/icon-512.png", s.handleGeneratedIcon)
		r.Get("/generated-icons/icon-512-maskable.png", s.handleGeneratedIcon)
	}

	// SPA static serving — catch-all, must be last
	s.mountSPA(r)

	return r
}

// writeJSON writes a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The status line is already sent; an encode failure is a dropped client with no recourse.
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error response.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeErrorCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": msg, "code": code})
}
