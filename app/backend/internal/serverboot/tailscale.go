package serverboot

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"grid/api"
	"grid/internal/apphome"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

// TailscaleSettingsWatchInterval is how often external config.yaml edits to
// tailscale.* are reconciled.
const TailscaleSettingsWatchInterval = 5 * time.Second

// SetupTailscale initializes and starts the embedded tsnet Manager and wires
// it into apiServer.
func SetupTailscale(ctx context.Context, apiServer *api.Server, router http.Handler, listenPort int, logger *slog.Logger) *tailnet.Manager {
	return SetupTailscaleWithOptions(ctx, apiServer, router, listenPort, logger, nil)
}

// SetupTailscaleWithOptions initializes and starts the embedded tsnet Manager,
// allowing callers (primarily tests) to customize ManagerOptions with a
// controlled Tailscale backend or host-serve detector.
func SetupTailscaleWithOptions(
	ctx context.Context,
	apiServer *api.Server,
	router http.Handler,
	listenPort int,
	logger *slog.Logger,
	customize func(*tailnet.ManagerOptions),
) *tailnet.Manager {
	stateDir, err := apphome.TailnetDir()
	if err != nil {
		logger.Warn("tailnet state dir unavailable; embedded tsnet disabled", "err", err)
	}
	hostname, _ := os.Hostname()
	stored := settings.Load()
	opts := tailnet.ManagerOptions{
		StateDir:     stateDir,
		OSHostname:   hostname,
		InstanceName: stored.InstanceName,
		ListenPort:   listenPort,
		Router:       router,
		Logger:       logger,
	}
	if customize != nil {
		customize(&opts)
	}
	mgr := tailnet.NewManager(opts)
	_ = apiServer.ApplyCanonicalOriginSettings(stored)
	mgr.OnStatusChange(apiServer.SetTailscaleStatus)
	apiServer.SetTailnet(mgr)
	mgr.Start(ctx, stored.TailscaleConfig())
	apiServer.SetTailscaleStatus(mgr.Status())
	return mgr
}

// WatchTailscaleSettings polls config.yaml mtime and reconciles tailscale.*
// edits live without restarting the server.
func WatchTailscaleSettings(ctx context.Context, mgr *tailnet.Manager, every time.Duration) {
	WatchOriginAndTailscaleSettings(ctx, nil, mgr, every)
}

// WatchOriginAndTailscaleSettings polls config.yaml mtime and reconciles
// explicit canonical_origin and tailscale.* edits live without restarting.
func WatchOriginAndTailscaleSettings(ctx context.Context, apiServer *api.Server, mgr *tailnet.Manager, every time.Duration) {
	if (apiServer == nil && mgr == nil) || every <= 0 {
		return
	}
	last := settings.Stamp()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			stamp := settings.Stamp()
			if stamp == last {
				continue
			}
			last = stamp
			loaded := settings.Load()
			if apiServer != nil {
				_ = apiServer.ApplyCanonicalOriginSettings(loaded)
			}
			if mgr != nil {
				mgr.SetInstanceName(loaded.InstanceName)
				mgr.ApplyConfig(ctx, loaded.TailscaleConfig())
			}
		}
	}
}
