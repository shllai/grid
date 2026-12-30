package serverruntime

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"grid/internal/config"
	"grid/internal/cron"
	"grid/internal/gigfacts"
	"grid/internal/inject"
	"grid/internal/push"
	"grid/internal/riff"
	"grid/internal/snapshot"
	"grid/internal/tmux"
)

const (
	cronSessionRespawnBuffer  = "rk-cron-respawn-session"
	cronSessionSpawnTimeout   = 90 * time.Second
	cronSessionDeliverTimeout = 25 * time.Second
	cronSessionCmdTimeout     = 5 * time.Second
)

type cronRespawnHooks struct {
	listClosed       func(store *snapshot.Store, server string) ([]snapshot.ClosedWindow, error)
	deleteClosed     func(store *snapshot.Store, server, id string) error
	findGitRoot      func(dir string) string
	spawn            func(ctx context.Context, opts riff.Options) (riff.Result, error)
	setWindowOptions func(ctx context.Context, windowID, server string, ops []tmux.WindowOptionOp) error
	deliver          func(ctx context.Context, engine *inject.Engine, t inject.Tmux, server, paneID, text string, opts inject.ReadyOpts) (inject.Readiness, error)
	notify           func(ctx context.Context, title, body, url string) error
}

// CronSessionRespawner returns the production cron.Deps.SessionRespawner
// bound to snapStore and the Runtime's gig facts and notification bridge.
func (r *Runtime) CronSessionRespawner(snapStore *snapshot.Store) func(context.Context, cron.Fire) cron.Outcome {
	return func(ctx context.Context, fire cron.Fire) cron.Outcome {
		return r.cronRespawnSession(ctx, snapStore, fire)
	}
}

func (r *Runtime) cronRespawnSession(ctx context.Context, store *snapshot.Store, fire cron.Fire) cron.Outcome {
	server := fire.TargetServer()
	ref := fire.Entry.Target.Session

	if store == nil {
		return r.cronSessionRespawnEscalate(ctx, fire, "", "closed-window store unavailable")
	}
	listClosed := func(st *snapshot.Store, srv string) ([]snapshot.ClosedWindow, error) {
		return st.ListClosed(srv)
	}
	deleteClosed := func(st *snapshot.Store, srv, id string) error {
		return st.DeleteClosed(srv, id)
	}
	findGitRoot := config.FindGitRoot
	spawnFn := riff.Spawn
	setWindowOpts := tmux.SetWindowOptions
	deliverFn := func(ctx context.Context, engine *inject.Engine, t inject.Tmux, srv, paneID, text string, opts inject.ReadyOpts) (inject.Readiness, error) {
		return inject.DeliverWhenReady(ctx, t, srv, paneID, text, inject.SendOpts{Submit: true, Unattended: true}, engine, opts)
	}
	if r != nil && r.respawnHooks != nil {
		if r.respawnHooks.listClosed != nil {
			listClosed = r.respawnHooks.listClosed
		}
		if r.respawnHooks.deleteClosed != nil {
			deleteClosed = r.respawnHooks.deleteClosed
		}
		if r.respawnHooks.findGitRoot != nil {
			findGitRoot = r.respawnHooks.findGitRoot
		}
		if r.respawnHooks.spawn != nil {
			spawnFn = r.respawnHooks.spawn
		}
		if r.respawnHooks.setWindowOptions != nil {
			setWindowOpts = r.respawnHooks.setWindowOptions
		}
		if r.respawnHooks.deliver != nil {
			deliverFn = r.respawnHooks.deliver
		}
	}

	closed, err := listClosed(store, server)
	if err != nil {
		return r.cronSessionRespawnEscalate(ctx, fire, "", "list closed: "+err.Error())
	}
	var rec *snapshot.ClosedWindow
	for i := range closed {
		if closed[i].AgentRef == ref {
			rec = &closed[i]
			break
		}
	}
	if rec == nil {
		return r.cronSessionRespawnEscalate(ctx, fire, "", fmt.Sprintf("no closed-window record carries session %s", ref))
	}

	if !r.gigFactsSnapshot().Facts.CanResume(rec.AgentProvider) {
		return r.cronSessionRespawnEscalate(ctx, fire, "",
			fmt.Sprintf("cannot resume a %q chat — %s cannot resume chats", rec.AgentProvider, rec.AgentProvider))
	}
	if !gigfacts.ValidChatRef(rec.AgentProvider + ":" + rec.AgentRef) {
		return r.cronSessionRespawnEscalate(ctx, fire, "", "malformed agent session ref "+rec.AgentRef)
	}

	cwd := ""
	if len(rec.Window.Panes) > 0 {
		cwd = rec.Window.Panes[0].Cwd
	}
	if findGitRoot(cwd) == "" {
		return r.cronSessionRespawnEscalate(ctx, fire, "", fmt.Sprintf("cwd %q is not inside a git repository", cwd))
	}

	sctx, scancel := context.WithTimeout(ctx, cronSessionSpawnTimeout)
	defer scancel()
	res, err := spawnFn(sctx, riff.Options{
		Server:         server,
		Session:        rec.Session,
		Where:          "checkout",
		RepoRoot:       cwd,
		Chat:           rec.AgentProvider + ":" + rec.AgentRef,
		ChatMode:       riff.ChatResume,
		WindowNameBase: rec.Window.Name,
	})
	if err != nil {
		return r.cronSessionRespawnEscalate(ctx, fire, "", "spawn: "+err.Error())
	}

	stampCtx, stampCancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer stampCancel()
	if wops := snapshot.WindowOptionOps(rec.Window); len(wops) > 0 {
		if serr := setWindowOpts(stampCtx, res.WindowID, server, wops); serr != nil {
			slog.Warn("cron session respawn: options not re-stamped on spawned window",
				"server", server, "window", res.WindowID, "err", serr)
		}
	}
	if derr := deleteClosed(store, server, rec.ID); derr != nil {
		slog.Warn("cron session respawn: closed-window record not dropped after resume",
			"server", server, "id", rec.ID, "err", derr)
	}

	dctx, dcancel := context.WithTimeout(ctx, cronSessionDeliverTimeout+cronSessionCmdTimeout)
	defer dcancel()
	engine := inject.NewEngine(cronSessionRespawnBuffer)
	readiness, err := deliverFn(
		dctx,
		engine,
		runtimeReadyTmux{},
		server,
		res.PaneID,
		inject.Sanitize(fire.Text()),
		inject.ReadyOpts{
			Deadline: cronSessionDeliverTimeout,
			State:    runtimeBoundedPaneAgentState,
		},
	)
	if err != nil {
		if inject.IsComposerHold(err) {
			outcome := cron.BlockedDelivery(fire, time.Now(), err.Error())
			outcome.Restored = true
			return outcome
		}
		if readiness != 0 {
			return r.cronSessionRespawnEscalate(ctx, fire, res.WindowID, "send: "+err.Error())
		}
		return r.cronSessionRespawnEscalate(ctx, fire, res.WindowID, "readiness: "+err.Error())
	}
	return cron.Outcome{Status: "respawned", Detail: "resumed " + rec.AgentRef + " in " + res.WindowID, Restored: true}
}

func (r *Runtime) cronSessionRespawnEscalate(ctx context.Context, fire cron.Fire, windowID, detail string) cron.Outcome {
	server := fire.TargetServer()
	name := fire.Entry.Name
	if name == "" {
		name = fire.Entry.ID
	}
	title := "cron: " + name
	body := fmt.Sprintf("session respawn failed on %s: %s", server, detail)
	deepLink := cron.PushURL(server, windowID)
	if r != nil && r.respawnHooks != nil && r.respawnHooks.notify != nil {
		if err := r.respawnHooks.notify(ctx, title, body, deepLink); err != nil {
			slog.Warn("cron session respawn escalation notify failed", "server", server, "entry", fire.Entry.ID, "err", err)
		}
		return cron.Outcome{Status: "respawn-failed", Detail: detail, Restored: windowID != ""}
	}
	if srv, _ := r.currentServer(); srv != nil {
		srv.Notify(ctx, title, body, deepLink)
	} else if _, err := push.Notify(ctx, title, body, deepLink); err != nil {
		slog.Warn("cron session respawn escalation notify failed", "server", server, "entry", fire.Entry.ID, "err", err)
	}
	return cron.Outcome{Status: "respawn-failed", Detail: detail, Restored: windowID != ""}
}

func runtimeBoundedPaneAgentState(ctx context.Context, paneID, server string) (string, error) {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	state, err := tmux.PaneAgentState(rctx, paneID, server)
	return state.String(), err
}

type runtimeReadyTmux struct{}

func (runtimeReadyTmux) ClearPaneMode(ctx context.Context, paneID, server string) error {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.ClearPaneModeCtx(rctx, paneID, server)
}

func (runtimeReadyTmux) CapturePane(ctx context.Context, paneID string, lines int, server string) (tmux.PaneCapture, error) {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.CapturePaneInputCtx(rctx, paneID, lines, server)
}

func (runtimeReadyTmux) PaneAgentState(ctx context.Context, paneID, server string) (tmux.AgentState, error) {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.PaneAgentState(rctx, paneID, server)
}

func (runtimeReadyTmux) SetBuffer(ctx context.Context, name, text, server string) error {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.SetBufferCtx(rctx, name, text, server)
}

func (runtimeReadyTmux) PasteBuffer(ctx context.Context, name, paneID, server string) error {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.PasteBufferCtx(rctx, name, paneID, server)
}

func (runtimeReadyTmux) PasteBufferRaw(ctx context.Context, name, paneID, server string) error {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.PasteBufferRawCtx(rctx, name, paneID, server)
}

func (runtimeReadyTmux) SendEnter(ctx context.Context, paneID, server string) error {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.SendKeysToPane(rctx, paneID, server, "Enter")
}

func (runtimeReadyTmux) SendKeys(ctx context.Context, paneID, server string, keys ...string) error {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.SendKeysToPane(rctx, paneID, server, keys...)
}

func (runtimeReadyTmux) PaneSize(ctx context.Context, paneID, server string) (int, int, error) {
	rctx, cancel := context.WithTimeout(ctx, cronSessionCmdTimeout)
	defer cancel()
	return tmux.PaneSizeCtx(rctx, paneID, server)
}
