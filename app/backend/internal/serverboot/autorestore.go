package serverboot

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"grid/internal/daemon/autostart"
	"grid/internal/settings"
	"grid/internal/snapshot"
)

const autostartStatusProbeTimeout = 5 * time.Second

// AutorestoreHooks provides injectable seams for boot-cohort autorestore.
type AutorestoreHooks struct {
	EnabledFn   func() bool
	BackendFor  func(string) (autostart.Backend, error)
	RunFn       func(context.Context, snapshot.AutorestoreOptions) snapshot.AutorestoreSummary
}

func (h AutorestoreHooks) withDefaults() AutorestoreHooks {
	if h.EnabledFn == nil {
		h.EnabledFn = func() bool { return settings.Load().DaemonAutorestore }
	}
	if h.BackendFor == nil {
		h.BackendFor = autostart.For
	}
	if h.RunFn == nil {
		h.RunFn = snapshot.RunAutorestoreOnBoot
	}
	return h
}

// StartAutorestoreOnBoot runs boot-cohort autorestore asynchronously after
// ReconcileOnStartup and snapshotter.Start when daemon.autorestore is true and
// the OS service manager holds an active autostart registration.
func StartAutorestoreOnBoot(ctx context.Context, snapStore *snapshot.Store, liveServers []string, bootID string, logger *slog.Logger, hooks AutorestoreHooks) {
	h := hooks.withDefaults()
	if snapStore == nil || !h.EnabledFn() {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	go func() {
		backend, err := h.BackendFor(runtime.GOOS)
		if err != nil {
			logger.Debug("snapshot: boot autorestore skipped (autostart unsupported)", "err", err)
			return
		}
		stCtx, cancel := context.WithTimeout(ctx, autostartStatusProbeTimeout)
		st, err := backend.Status(stCtx)
		cancel()
		if err != nil {
			logger.Debug("snapshot: boot autorestore skipped (autostart status probe failed)", "err", err)
			return
		}
		if !st.IsActive() {
			logger.Debug("snapshot: boot autorestore skipped (autostart inactive)", "summary", st.Summary())
			return
		}
		h.RunFn(ctx, snapshot.AutorestoreOptions{
			Enabled:          true,
			AutostartEnabled: true,
			CurrentBootID:    bootID,
			Store:            snapStore,
			LiveServers:      liveServers,
			Logger:           logger,
		})
	}()
}
