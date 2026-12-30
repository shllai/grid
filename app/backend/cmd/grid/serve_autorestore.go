package main

import (
	"context"
	"log/slog"

	"grid/internal/daemon/autostart"
	"grid/internal/serverboot"
	"grid/internal/settings"
	"grid/internal/snapshot"
)

var (
	autorestoreEnabledFn = func() bool { return settings.Load().DaemonAutorestore }
	autostartBackendFor  = autostart.For
	runAutorestoreFn     = snapshot.RunAutorestoreOnBoot
)

func startAutorestoreOnBoot(ctx context.Context, snapStore *snapshot.Store, liveServers []string, bootID string, logger *slog.Logger) {
	serverboot.StartAutorestoreOnBoot(ctx, snapStore, liveServers, bootID, logger, serverboot.AutorestoreHooks{
		EnabledFn:  autorestoreEnabledFn,
		BackendFor: autostartBackendFor,
		RunFn:      runAutorestoreFn,
	})
}
