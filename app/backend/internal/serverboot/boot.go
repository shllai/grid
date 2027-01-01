package serverboot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"grid/api"
	"grid/internal/announce"
	"grid/internal/apphome"
	"grid/internal/config"
	"grid/internal/cron"
	"grid/internal/daemon"
	"grid/internal/gridpages"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/sessions"
	"grid/internal/settings"
	"grid/internal/snapshot"
	"grid/internal/stdioexec"
	"grid/internal/tailnet"
	"grid/internal/telemetry"
	"grid/internal/tmux"
	"grid/internal/tmuxctl"
	"grid/internal/updatecheck"
)

const (
	bootIDBytes     = 8
	daemonLogDirMode  = 0o755
	daemonLogFileMode = 0o644
	// DevAlwaysOnEnv opts a dev build into managed background actuation.
	DevAlwaysOnEnv = "GRID_DEV_ALWAYS_ON"
)

// Options configures a foreground Grid server run (shared by gridd and grid serve).
type Options struct {
	Version          string
	TelemetryRelease bool
	ServerMode       api.ServerMode
	SPAFS            fs.FS
	BindAddr         string
	Hooks            Hooks
}

// Hooks supplies optional entrypoint-specific collaborators (for example,
// grid serve's Cobra-backed /mcp handler or Host Operator loop).
type Hooks struct {
	TmuxVersionProbe      func(context.Context) (tmux.Version, bool)
	GHHooksWatch          func(context.Context, time.Duration)
	WireMCP               func(ctx context.Context, apiServer *api.Server, cfg config.Config, version string, logger *slog.Logger, dynamicOrigins func() []string)
	BuildHostOperatorLoop func(snapStore *snapshot.Store) (*operatorloop.HostLoop, bool)
	CronSessionRespawner  func(snapStore *snapshot.Store) func(context.Context, cron.Fire) cron.Outcome
	WirePlanCallbacks     func(ctx context.Context, apiServer *api.Server)
	Autorestore           AutorestoreHooks
	Launcher              LauncherHooks
	GigFacts               *GigFactsRuntime
	EnsureSiblings         func(context.Context)
	OnServerReady          func(ctx context.Context, addr string, apiServer *api.Server)
	TailscaleOptions       func(*tailnet.ManagerOptions)
	TailscaleWatchInterval time.Duration
}

// ManagedPollingEnabled reports whether background actuation is enabled for version.
func ManagedPollingEnabled(version string) bool {
	return version != "dev" || os.Getenv(DevAlwaysOnEnv) == "1"
}

// StartGHHooksWatcher starts the grid-gh-hooks watcher for non-dev builds.
func StartGHHooksWatcher(ctx context.Context, version string, watchFn func(context.Context, time.Duration)) {
	if version == "dev" {
		return
	}
	if watchFn == nil {
		watchFn = daemon.WatchGHHooksSettings
	}
	go watchFn(ctx, daemon.GHHooksWatchInterval)
}

// SetupSlog constructs the default slog logger, teeing to GRID_DAEMON_LOG when set.
func SetupSlog(level slog.Level) *slog.Logger {
	var out io.Writer = os.Stderr
	logPath := os.Getenv(daemon.LogEnvVar)
	var openErr error
	if logPath != "" {
		if err := os.MkdirAll(filepath.Dir(logPath), daemonLogDirMode); err != nil {
			openErr = err
		} else {
			f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, daemonLogFileMode)
			if err != nil {
				openErr = err
			} else {
				out = io.MultiWriter(os.Stderr, f)
			}
		}
	}

	logger := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level}))
	if openErr != nil {
		logger.Warn("daemon log unavailable", "path", logPath, "err", openErr)
	}
	return logger
}

func newBootID() string {
	b := make([]byte, bootIDBytes)
	if _, err := rand.Read(b); err != nil {
		slog.Warn("boot id generation failed; boot-based reload disabled", "err", err)
		return ""
	}
	return hex.EncodeToString(b)
}

type announcedTelemetryNotice struct{ store *announce.Store }

func (g announcedTelemetryNotice) ShownAt() (time.Time, bool) {
	if g.store == nil {
		return time.Time{}, false
	}
	shown, ok := g.store.FirstShownAt(announce.TelemetryNoticeID)
	return shown, ok && !shown.IsZero()
}

// DaemonTelemetryConfig builds telemetry configuration for the running daemon.
func DaemonTelemetryConfig(version string, release bool) telemetry.Config {
	var gate announcedTelemetryNotice
	if path, err := apphome.AnnouncementsPath(); err == nil {
		gate.store = announce.NewStore(path, announce.Registry())
	}
	return telemetry.Config{Version: version, Release: release, Gate: gate}
}

// Run executes the shared foreground Grid HTTP/WebSocket server lifecycle until
// parentCtx is canceled or SIGINT/SIGTERM is received, then shuts down cleanly.
func Run(parentCtx context.Context, opts Options) error {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.ServerMode == "" {
		opts.ServerMode = api.ServerModeTransition
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	cfg := config.Load()
	if stored := settings.Load(); stored.CanonicalOriginError != "" {
		return fmt.Errorf("invalid canonical_origin in config.yaml: %s", stored.CanonicalOriginError)
	}
	addr := opts.BindAddr
	if addr == "" {
		addr = fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	}

	gridDir, err := apphome.GridDir()
	if err != nil {
		return fmt.Errorf("resolving grid dir: %w", err)
	}
	writerLock, err := gridpages.AcquireWriterLock(gridDir, gridpages.WriterLockOwner{
		ServerMode: opts.ServerMode.String(),
		Version:    opts.Version,
		BindAddr:   addr,
	})
	if err != nil {
		return err
	}
	var (
		opOwnerRelease   func()
		cronOwnerRelease func()
	)
	releaseOwnership := func() {
		if cronOwnerRelease != nil {
			cronOwnerRelease()
			cronOwnerRelease = nil
		}
		if opOwnerRelease != nil {
			opOwnerRelease()
			opOwnerRelease = nil
		}
		if writerLock != nil {
			if rerr := writerLock.Release(); rerr != nil {
				slog.Warn("writer lock release error", "err", rerr)
			}
			writerLock = nil
		}
	}
	defer releaseOwnership()

	opStatePath, err := operator.HostStatePath()
	if err != nil {
		return fmt.Errorf("resolving operator state path: %w", err)
	}
	opOwnerRelease, err = operator.AcquireProcessOwner(opStatePath)
	if err != nil {
		return fmt.Errorf("acquiring operator state process lock: %w", err)
	}

	cronDir, err := cron.DefaultDir()
	if err != nil {
		return fmt.Errorf("resolving cron dir: %w", err)
	}
	cronOwnerRelease, err = cron.AcquireProcessOwner(cronDir)
	if err != nil {
		return fmt.Errorf("acquiring cron process lock: %w", err)
	}

	hostname, _ := os.Hostname()
	gridStore := gridpages.NewIntegratedStore(gridDir, gridpages.StoreOptions{
		DefaultName: hostname,
	})
	hostID, err := gridStore.HostID(parentCtx)
	if err != nil {
		_ = gridStore.Close()
		return fmt.Errorf("opening grid store: %w", err)
	}
	if err := writerLock.UpdateOwner(gridpages.WriterLockOwner{HostID: hostID}); err != nil {
		slog.Warn("writer lock host_id update failed", "err", err)
	}

	refreshed, err := tmux.EnsureConfig()
	if err != nil {
		_ = gridStore.Close()
		return fmt.Errorf("ensuring tmux config: %w", err)
	}

	launcherHooks := opts.Hooks.Launcher.withDefaults()
	selfManaged := ResolveManagedInstalled(launcherHooks.ResolveSelf)
	if !opts.ServerMode.IsHeadless() {
		RepointLauncher(selfManaged, launcherHooks)
		if refreshed {
			sweepCtx, sweepCancel := context.WithTimeout(parentCtx, 30*time.Second)
			tmux.RefreshSweep(sweepCtx)
			sweepCancel()
		}
	}

	logLevel := slog.LevelInfo
	if l := os.Getenv("LOG_LEVEL"); l != "" {
		if strings.EqualFold(l, "debug") {
			logLevel = slog.LevelDebug
		}
	} else if strings.EqualFold(settings.Load().LogLevel, "debug") {
		logLevel = slog.LevelDebug
	}
	logger := SetupSlog(logLevel)
	slog.SetDefault(logger)

	WarnReservedPorts(cfg, opts.Version)

	probeTmux := opts.Hooks.TmuxVersionProbe
	if probeTmux == nil {
		probeTmux = tmux.CurrentVersion
	}
	vctx, vcancel := context.WithTimeout(parentCtx, tmux.TmuxTimeout)
	v, vok := probeTmux(vctx)
	vcancel()
	if vok && v.BelowFloor() {
		slog.Warn(tmux.UpgradeHint(runtime.GOOS, exec.LookPath, v.Raw))
	}

	ctx, stop := signal.NotifyContext(parentCtx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	stdioexec.EnableDefaultPool()
	defer func() {
		if err := stdioexec.CloseDefaultPool(); err != nil {
			slog.Warn("stdioexec shutdown error", "err", err)
		}
	}()
	tmux.EnableCommandPipe()
	defer func() {
		if err := tmux.CloseCommandPipes(); err != nil {
			slog.Warn("tmux command pipe shutdown error", "err", err)
		}
	}()

	gigRuntime := opts.Hooks.GigFacts
	if gigRuntime == nil {
		gigRuntime = NewGigFactsRuntime()
	}
	gigRuntime.Start(ctx)
	go gigRuntime.Watch(ctx)

	started := time.Now().Unix()
	allowBackgroundActuation := ManagedPollingEnabled(opts.Version)

	router, apiServer := api.NewRouterAndServerWithOptions(ctx, logger, cfg, allowBackgroundActuation, api.RouterOptions{
		ServerMode: opts.ServerMode,
		SPAFS:      opts.SPAFS,
	})
	apiServer.InitGridService(gridStore, gridpages.NewDefaultMuxManager())
	if opts.Hooks.WirePlanCallbacks != nil {
		opts.Hooks.WirePlanCallbacks(ctx, apiServer)
	}
	apiServer.SetGigFactsRefresher(gigRuntime.Refresh)
	sessions.SetConversationLocator(gigRuntime.ChatLocator)
	sessions.SetAgentFacts(gigRuntime.Store.Get)
	apiServer.SetChatLocator(gigRuntime.ChatLocator)
	apiServer.SetGigFactsSnapshot(gigRuntime.Store.Snapshot)

	apiServer.SetVersion(opts.Version, newBootID(), selfManaged, started, cfg.Port)
	if path, err := apphome.AnnouncementsPath(); err != nil {
		logger.Warn("announcements state path unavailable", "error", err)
	} else {
		apiServer.SetAnnouncements(announce.NewStore(path, announce.Registry()))
	}
	updateChecker := updatecheck.New(opts.Version, selfManaged)
	updateChecker.OnQualify = apiServer.WireUpdateAvailableBroadcast()
	updateChecker.Start(ctx)
	apiServer.SetUpdateChecker(updateChecker)

	chatStatsWorker := daemon.NewChatStatsWorker(ctx, daemon.ChatStatsConfig{
		OnStamped: apiServer.WakeSSE,
	})
	defer chatStatsWorker.Close()
	apiServer.SetChatStatsObserver(chatStatsWorker)

	supervisor := tmuxctl.NewSupervisor(api.NewHubSinkFactoryWithOptions(api.HubSinkOptions{
		OnWakeSSE:       apiServer.WakeSSE,
		OnChatStatsPane: chatStatsWorker.NotifyPane,
	}))

	if err := telemetry.RemoveLegacyState(); err != nil {
		logger.Debug("telemetry: remove the retired install state", "error", err)
	}
	usage := telemetry.New(DaemonTelemetryConfig(opts.Version, opts.TelemetryRelease))
	apiServer.SetTelemetryRecorder(usage.Recorder())
	go usage.Run(ctx)

	tailnetMgr := SetupTailscaleWithOptions(ctx, apiServer, router, cfg.Port, logger, opts.Hooks.TailscaleOptions)
	if opts.Hooks.WireMCP != nil {
		opts.Hooks.WireMCP(ctx, apiServer, cfg, opts.Version, logger, tailnetMgr.MCPAllowedOrigins)
	}

	tmuxctl.SetStampOrigin(fmt.Sprintf("http://%s:%d", cfg.Host, cfg.Port))

	var snapStore *snapshot.Store
	var snapshotter *snapshot.Snapshotter
	supervisor.OnSocketRemoved = tmux.EvictCommandPipe
	if snapDir, err := snapshot.DefaultDir(); err != nil {
		slog.Warn("layout snapshots disabled: state dir unresolvable", "err", err)
	} else {
		snapshot.MigrateLegacyDir(snapDir)
		snapStore = snapshot.NewStore(snapDir)
		snapshotter = snapshot.NewSnapshotter(supervisor, snapStore)
		supervisor.OnSocketRemoved = func(name string) {
			tmux.EvictCommandPipe(name)
			snapshotter.OnServerRemoved(name)
		}
	}

	if cronDir == "" {
		slog.Warn("cron ticker disabled: state dir unresolvable")
	} else {
		deps := cron.Deps{Dir: cronDir, Deliverer: cron.NewEngineDeliverer()}
		if snapStore != nil && opts.Hooks.CronSessionRespawner != nil {
			respawner := opts.Hooks.CronSessionRespawner(snapStore)
			deps.SessionRespawner = respawner
			apiServer.SetCronSessionRespawner(respawner)
		}
		cron.NewTicker(deps).Start(ctx)
	}

	go daemon.WatchOpenAIMCPSettings(ctx, daemon.OpenAIMCPWatchInterval)
	tsWatchInterval := opts.Hooks.TailscaleWatchInterval
	if tsWatchInterval <= 0 {
		tsWatchInterval = TailscaleSettingsWatchInterval
	}
	go WatchOriginAndTailscaleSettings(ctx, apiServer, tailnetMgr, tsWatchInterval)
	StartGHHooksWatcher(ctx, opts.Version, opts.Hooks.GHHooksWatch)

	supervisorErr := supervisor.Start(ctx)
	if supervisorErr != nil {
		slog.Warn("tmuxctl supervisor failed to start; falling back to safety-net poll", "err", supervisorErr)
	} else {
		apiServer.SetActiveWindowProvider(supervisor)
		apiServer.SetWindowChangeSubscriber(api.NewSupervisorSubscriber(supervisor))
	}
	if snapStore != nil {
		var liveServers []string
		if supervisorErr == nil {
			liveServers = supervisor.Sockets()
		} else if listed, err := tmux.ListServers(ctx); err == nil {
			liveServers = listed
		}
		bootID := snapshot.HostBootID(ctx)
		if err := snapStore.ReconcileOnStartup(liveServers, bootID); err != nil {
			slog.Warn("snapshot: startup cohort reconcile failed", "err", err)
		}
		if !opts.ServerMode.IsHeadless() {
			if markerPath, err := apphome.HomeSeededPath(); err != nil {
				slog.Warn("home workspace seed skipped: state dir unresolvable", "err", err)
			} else {
				seeded, err := daemon.SeedHomeWorkspaceIfFresh(ctx, daemon.SeedHomeOptions{
					MarkerPath:  markerPath,
					LiveServers: liveServers,
					SnapStore:   snapStore,
				})
				if err != nil {
					slog.Warn("home workspace seed error", "seeded", seeded, "err", err)
				}
				if seeded && supervisorErr == nil {
					supervisor.ObserveSocket(daemon.DefaultHomeServer)
				}
			}
		}
		snapshotter.Start(ctx)
		if allowBackgroundActuation {
			StartAutorestoreOnBoot(ctx, snapStore, liveServers, bootID, logger, opts.Hooks.Autorestore)
		}
	}

	loopCtx, cancelLoop := context.WithCancel(ctx)
	var hostLoop *operatorloop.HostLoop
	if opts.Hooks.BuildHostOperatorLoop != nil {
		if hl, ok := opts.Hooks.BuildHostOperatorLoop(snapStore); ok {
			hostLoop = hl
			apiServer.SetHostWakeNotify(hostLoop.NotifyWake)
			hostLoop.Start(loopCtx)
		}
	}
	if allowBackgroundActuation {
		apiServer.WatchManagedSockets(ctx, supervisor)
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		shutdownCleanup(ctx, supervisorErr, supervisor, tailnetMgr, nil, nil, apiServer, chatStatsWorker, cancelLoop, hostLoop)
		releaseOwnership()
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	if err := writerLock.UpdateOwner(gridpages.WriterLockOwner{BindAddr: ln.Addr().String()}); err != nil {
		slog.Warn("writer lock bind_addr update failed", "err", err)
	}

	tailnetTransport := SetupTailnetTransport(apiServer, tailnetMgr, "http://"+ln.Addr().String(), logger)

	server := &http.Server{
		Addr:    ln.Addr().String(),
		Handler: router,
	}

	if opts.Hooks.OnServerReady != nil {
		opts.Hooks.OnServerReady(ctx, ln.Addr().String(), apiServer)
	}

	serveErrCh := make(chan error, 1)
	go func() {
		slog.Info("server starting", "addr", ln.Addr().String(), "mode", opts.ServerMode.String())
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErrCh <- err
			return
		}
		serveErrCh <- nil
	}()

	if opts.ServerMode.IsHeadless() {
		if opts.Hooks.EnsureSiblings != nil {
			go opts.Hooks.EnsureSiblings(ctx)
		} else if allowBackgroundActuation || (daemon.InsideSystemd() && !daemon.IsIsolatedRig()) {
			go daemon.EnsureSiblings(ctx)
		}
	}

	var runErr error
	select {
	case <-ctx.Done():
		slog.Info("shutting down...")
	case sErr := <-serveErrCh:
		if sErr != nil {
			runErr = fmt.Errorf("server error: %w", sErr)
			slog.Error("server error", "err", sErr)
		}
	}

	shutdownCleanup(ctx, supervisorErr, supervisor, tailnetMgr, tailnetTransport, server, apiServer, chatStatsWorker, cancelLoop, hostLoop)
	releaseOwnership()
	return runErr
}

func shutdownCleanup(
	_ context.Context,
	supervisorErr error,
	supervisor *tmuxctl.Supervisor,
	tailnetMgr *tailnet.Manager,
	tailnetTransport *tailnet.TransportServer,
	server *http.Server,
	apiServer *api.Server,
	chatStatsWorker *daemon.ChatStatsWorker,
	cancelLoop context.CancelFunc,
	hostLoop *operatorloop.HostLoop,
) {
	if supervisorErr == nil && supervisor != nil {
		supCtx, supCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := supervisor.Stop(supCtx); err != nil {
			slog.Warn("tmuxctl supervisor stop error", "err", err)
		}
		supCancel()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if tailnetTransport != nil {
		if err := tailnetTransport.Close(shutdownCtx); err != nil {
			slog.Warn("tailnet transport shutdown error", "err", err)
		}
	}
	if tailnetMgr != nil {
		if err := tailnetMgr.Close(shutdownCtx); err != nil {
			slog.Warn("tailnet shutdown error", "err", err)
		}
	}
	if server != nil {
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown error", "err", err)
		}
	}
	if cancelLoop != nil {
		cancelLoop()
	}
	if hostLoop != nil {
		hostLoop.Wait()
	}
	if apiServer != nil {
		apiServer.ShutdownHeadlessChores()
		apiServer.StopPlanKicks(shutdownCtx)
		if err := apiServer.CloseGridService(); err != nil {
			slog.Warn("gridpages shutdown error", "err", err)
		}
	}
	if chatStatsWorker != nil {
		chatStatsWorker.Close()
	}
	if err := tmux.CloseCommandPipes(); err != nil {
		slog.Warn("tmux command pipe shutdown error", "err", err)
	}
	if err := stdioexec.CloseDefaultPool(); err != nil {
		slog.Warn("stdioexec shutdown error", "err", err)
	}
}
