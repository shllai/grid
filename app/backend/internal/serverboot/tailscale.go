package serverboot

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"grid/api"
	"grid/internal/apphome"
	"grid/internal/hosts"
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
// controlled Tailscale backend.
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

// SetupTailnetTransport starts local gridd's loopback-only authenticated private
// tailnet transport over mgr.DialContext, publishes its 0600 descriptor at
// <state>/tailnet-transport.json, wires it into apiServer, and ensures active
// tunnels close promptly whenever embedded Tailscale becomes unavailable
// (disable, logout, key expiry, or shutdown).
func SetupTailnetTransport(
	apiServer *api.Server,
	mgr *tailnet.Manager,
	daemonOrigin string,
	logger *slog.Logger,
) *tailnet.TransportServer {
	if apiServer == nil || mgr == nil {
		return nil
	}
	descPath, err := apphome.TailnetTransportPath()
	if err != nil {
		logger.Warn("tailnet transport descriptor path unavailable", "err", err)
		return nil
	}
	hostsPath, err := hosts.DefaultPath()
	if err != nil {
		logger.Warn("hosts.yaml path unavailable for tailnet transport policy", "err", err)
	}
	policy := tailnet.NewDestinationPolicy(tailnet.DestinationPolicyOptions{
		HostsPath: hostsPath,
		TailnetSuffix: func() string {
			return mgr.Status().Tailnet
		},
	})
	tsSrv := tailnet.NewTransportServer(tailnet.TransportServerOptions{
		Dialer:         mgr,
		Policy:         policy,
		DescriptorPath: descPath,
		DaemonOrigin:   daemonOrigin,
		Logger:         logger,
	})
	if _, err := tsSrv.Start(); err != nil {
		logger.Warn("failed to start private tailnet transport", "err", err)
		return nil
	}
	apiServer.SetTailnetTransport(tsSrv)

	var wasDialable atomic.Bool
	wasDialable.Store(mgr.CanDial())
	mgr.OnStatusChange(func(st tailnet.Status) {
		apiServer.SetTailscaleStatus(st)
		prev := wasDialable.Swap(st.CanReachHosts)
		if prev && !st.CanReachHosts {
			tsSrv.CloseActiveTunnels()
		}
	})
	return tsSrv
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
