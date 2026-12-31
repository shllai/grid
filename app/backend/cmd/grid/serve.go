package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"grid/api"
	"grid/internal/config"
	"grid/internal/daemon"
	"grid/internal/mcp"
	"grid/internal/portpolicy"
	"grid/internal/selfpath"
	"grid/internal/serverboot"
	"grid/internal/serverruntime"
	"grid/internal/tailnet"
	"grid/internal/telemetry"

	"github.com/spf13/cobra"
)

func daemonTelemetryConfig() telemetry.Config {
	return serverboot.DaemonTelemetryConfig(version, telemetryRelease == "true")
}

func resolveManagedInstalled() bool {
	return serverboot.ResolveManagedInstalled(serveResolveSelf)
}

func warnReservedPorts(cfg config.Config) {
	serverboot.WarnReservedPorts(cfg, version)
}

// Serve-time launcher re-point seams: tests substitute fakes so no test
// touches real symlinks in $HOME.
var (
	serveResolveSelf    = selfpath.Resolve
	serveLauncherPath   = selfpath.Launcher
	serveLstat          = os.Lstat
	serveReadlink       = os.Readlink
	serveReplaceSymlink = selfpath.ReplaceSymlink
)

const (
	launcherAbsent    = serverboot.LauncherAbsent
	launcherForeign   = serverboot.LauncherForeign
	launcherCurrent   = serverboot.LauncherCurrent
	launcherRepointed = serverboot.LauncherRepointed
)

type launcherRepointResult = serverboot.LauncherRepointResult

func currentLauncherHooks() serverboot.LauncherHooks {
	return serverboot.LauncherHooks{
		ResolveSelf:    serveResolveSelf,
		LauncherPath:   serveLauncherPath,
		Lstat:          serveLstat,
		Readlink:       serveReadlink,
		ReplaceSymlink: serveReplaceSymlink,
	}
}

func repointLauncherTarget(resolveTarget func() (string, error)) (launcherRepointResult, error) {
	return serverboot.RepointLauncherTarget(currentLauncherHooks(), resolveTarget)
}

func repointLauncher(managedDaemon bool) {
	serverboot.RepointLauncher(managedDaemon, currentLauncherHooks())
}

// ghHooksWatchFn is the watch's seam (tests stub it).
var ghHooksWatchFn = daemon.WatchGHHooksSettings

func startGHHooksWatcher(ctx context.Context) {
	serverboot.StartGHHooksWatcher(ctx, version, ghHooksWatchFn)
}

const devAlwaysOnEnv = serverboot.DevAlwaysOnEnv

func managedPollingEnabled() bool {
	return serverboot.ManagedPollingEnabled(version)
}

func newServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the HTTP server in the foreground (local/dev entrypoint)",
		Long: fmt.Sprintf(`Start the Grid HTTP server in the foreground.

Headless 'gridd' (managed by 'grid daemon supervise') + packaged Grid.app is
the default production architecture. 'grid serve' serves no embedded browser
SPA; it serves local filesystem SPA assets from app/frontend/dist when present
on disk (for local development and E2E harnesses) alongside the full HTTP/WS API
and resource endpoints (/code/*, /present/*, /proxy/*).

Environment variables:
  GRID_HOST      Host to bind (default "127.0.0.1")
  GRID_PORT      Port to bind (default %[1]d)

Port resolution (lowest to highest): default %[1]d < 'port:' in
~/.config/grid/config.yaml < GRID_PORT.

Examples:
  grid serve                                  # foreground on 127.0.0.1:%[1]d
  GRID_HOST=0.0.0.0 GRID_PORT=8080 grid serve # bind all interfaces, port 8080
  gridd                                       # default headless foreground server

To manage the default OS-supervised gridd daemon, see 'grid daemon supervise'.`, portpolicy.DaemonDefault),
		RunE: runServe,
	}
}

func runServe(cmd *cobra.Command, _ []string) error {
	rt := serverruntime.New(serverruntime.Options{
		ResolveSelf:      selfpath.Stable,
		GigFactsSnapshot: gigFactsStore.Snapshot,
	})
	return serverboot.Run(context.Background(), serverboot.Options{
		Version:          version,
		TelemetryRelease: telemetryRelease == "true",
		ServerMode:       api.ServerModeTransition,
		Hooks: serverboot.Hooks{
			TmuxVersionProbe: tmuxVersionProbe,
			GHHooksWatch:     ghHooksWatchFn,
			WireMCP: func(ctx context.Context, apiServer *api.Server, cfg config.Config, ver string, logger *slog.Logger, dynamicOrigins func() []string) {
				wireMCP(ctx, cmd, apiServer, cfg, ver, logger, dynamicOrigins)
			},
			BuildHostOperatorLoop: rt.BuildHostOperatorLoop,
			CronSessionRespawner:  rt.CronSessionRespawner,
			WirePlanCallbacks: func(ctx context.Context, apiServer *api.Server) {
				rt.AttachServer(ctx, apiServer)
			},
			Autorestore: serverboot.AutorestoreHooks{
				EnabledFn:  autorestoreEnabledFn,
				BackendFor: autostartBackendFor,
				RunFn:      runAutorestoreFn,
			},
			Launcher: currentLauncherHooks(),
			GigFacts: &serverboot.GigFactsRuntime{
				Store:       gigFactsStore,
				ChatLocator: chatLocator,
			},
		},
	})
}

func setupTailscale(ctx context.Context, apiServer *api.Server, router http.Handler, listenPort int, logger *slog.Logger) *tailnet.Manager {
	return serverboot.SetupTailscale(ctx, apiServer, router, listenPort, logger)
}

func watchTailscaleSettings(ctx context.Context, mgr *tailnet.Manager, every time.Duration) {
	serverboot.WatchTailscaleSettings(ctx, mgr, every)
}

func wireMCP(ctx context.Context, cmd *cobra.Command, apiServer *api.Server, cfg config.Config, version string, logger *slog.Logger, dynamicOrigins func() []string) {
	exe, _ := os.Executable()
	mcpServer, err := mcp.New(mcp.Config{
		Root:         cmd.Root(),
		Exe:          exe,
		Runner:       inProcessMCPRunner{},
		Version:      version,
		Instructions: string(skillBundle),
		Logger:       logger,
	})
	if err != nil {
		slog.Warn("mcp: /mcp disabled — policy table did not resolve", "err", err)
		return
	}
	hostname, _ := os.Hostname()
	addrs, _ := net.InterfaceAddrs()
	tailnetID := mcp.LiveTailnetIdentity(ctx)
	policy := mcp.NewOriginPolicy(mcp.DeriveAllowedOrigins(cfg.Host, cfg.Port, hostname, addrs, tailnetID))
	if dynamicOrigins != nil {
		policy = policy.WithDynamicOrigins(dynamicOrigins)
	}
	slog.Info("mcp: /mcp mounted", "tools", len(mcpServer.Tools()), "origins", policy.Origins())
	apiServer.SetMCPHandler(mcpServer.HTTPHandler(policy, logger))
}
