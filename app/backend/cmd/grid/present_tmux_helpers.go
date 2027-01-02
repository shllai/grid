package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"grid/internal/daemon"
	"grid/internal/gitinfo"
	"grid/internal/present"
	"grid/internal/tmux"
	"grid/internal/validate"
)

var (
	presentWebAddShowFn     = tmux.WebAddShow
	presentCreateWindowIDFn = func(session, name, cwd, server string, ops []tmux.WindowOptionOp) (string, error) {
		return tmux.CreateWindowWithOptionsID(session, name, cwd, server, ops)
	}
	tabCreateWindowIDFn  = presentCreateWindowIDFn
	tabNewSessionFactsFn = func(ctx context.Context, server string) ([]tmux.SessionFacts, error) {
		return tmux.ListSessionFacts(ctx, server)
	}
	tabNewServerAliveFn = func(ctx context.Context, server string) error {
		return tmux.ServerAlive(ctx, server)
	}
	tabNewMainRootFn = func(ctx context.Context, dir string) string {
		return gitinfo.MainWorktreeRoot(ctx, dir)
	}
)

const (
	sessionRungExplicit     = "explicit"
	sessionRungServer       = "server"
	sessionRungCaller       = "caller"
	sessionRungSoleUser     = "sole-user"
	sessionRungCwdRoot      = "cwd-root"
	sessionRungMostAttached = "most-attached"
)

var errNowhereToSpawn = errors.New("nowhere to spawn")

func webAddShow(ctx context.Context, windowID, server string, target present.Target, show bool) (index int, url string, err error) {
	root := target.Root
	url = target.URL(server, root, presentNowFn)
	add := presentWebAddFn
	if show {
		add = presentWebAddShowFn
	}
	index, _, err = add(ctx, windowID, server, url, root)
	if errors.Is(err, tmux.ErrWebTabsFull) {
		return 0, "", fmt.Errorf("web tabs full (%d) on %s — rm one first", tmux.MaxWebTabs, windowID)
	}
	if err != nil {
		return 0, "", fmt.Errorf("attach to window %s: %w", windowID, err)
	}
	return index, url, nil
}

func pickLandingSession(candidates []tmux.SessionFacts, mainRoot string, rootOf func(path string) string) (session, rung string, err error) {
	if len(candidates) == 0 {
		return "", "", errNowhereToSpawn
	}
	if len(candidates) == 1 {
		return candidates[0].Name, sessionRungSoleUser, nil
	}
	if mainRoot != "" {
		for _, c := range candidates {
			if root := rootOf(c.Path); root != "" && root == mainRoot {
				return c.Name, sessionRungCwdRoot, nil
			}
		}
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.Attached > best.Attached {
			best = c
		}
	}
	return best.Name, sessionRungMostAttached, nil
}

func resolveTabNewSession(ctx context.Context, serverFlag, cwd string) (session, server, rung string, err error) {
	return resolveLandingSession(ctx, "", serverFlag, cwd)
}

func resolveLandingSession(ctx context.Context, explicit, serverFlag, cwd string) (session, server, rung string, err error) {
	if explicit != "" {
		if !strings.HasPrefix(explicit, "=") {
			return "", "", "", usageError(fmt.Errorf("--session takes the =S exact form (got %q)", explicit))
		}
		name := explicit[1:]
		if errMsg := validate.ValidateName(name, "Session name"); errMsg != "" {
			return "", "", "", usageError(fmt.Errorf("--session: %s", errMsg))
		}
		session = name
	}

	server = serverFlag
	if server == "" {
		if _, serverName, ok := callerContextFor(ctx); ok {
			server = serverName
		} else {
			server = "default"
		}
	}
	if server == daemon.ActiveServerSocket() {
		return "", "", "", fmt.Errorf("%s is the system workspace — create or switch to a regular workspace to add tabs", server)
	}

	if session != "" {
		return session, server, sessionRungExplicit, nil
	}
	if pane := callerTMUXPaneFor(ctx); pane != "" {
		prefix, _, ok := callerContextFor(ctx)
		if !ok {
			return "", "", "", fmt.Errorf("cannot derive this pane's tmux server socket from $TMUX (unset or malformed)")
		}
		caller, derr := ownTabDisplayValue(ctx, prefix, pane, "#{session_name}")
		if derr != nil {
			return "", "", "", fmt.Errorf("resolve target session: %w", derr)
		}
		if tmux.SessionRole(caller) == tmux.SessionRoleUser {
			return caller, server, sessionRungCaller, nil
		}
		facts, ferr := tabNewSessionFactsFn(ctx, server)
		if ferr != nil {
			return "", "", "", fmt.Errorf("resolve target session: list sessions: %w", ferr)
		}
		if len(facts) == 0 {
			if aerr := tabNewServerAliveFn(ctx, server); aerr != nil {
				return "", "", "", fmt.Errorf("resolve target session: list sessions: %w", aerr)
			}
		}
		var candidates []tmux.SessionFacts
		for _, f := range facts {
			if f.Role == tmux.SessionRoleUser {
				candidates = append(candidates, f)
			}
		}
		session, rung, err = pickLandingSession(candidates, tabNewMainRootFn(ctx, cwd),
			func(path string) string { return tabNewMainRootFn(ctx, path) })
		if err != nil {
			return "", "", "", fmt.Errorf("resolve target session: %w — the caller's session %q is Grid infrastructure and server %q has no user session; pass --session =S to name one", err, caller, server)
		}
		return session, server, rung, nil
	}
	args := []string{"display-message", "-p", "#{session_name}"}
	if server != "default" {
		args = append([]string{"-L", server}, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, ownTabTimeout)
	defer cancel()
	out, rerr := ownTabRunOutputFn(ctx, args)
	if rerr != nil {
		return "", "", "", fmt.Errorf("resolve target session: %w", rerr)
	}
	session = strings.TrimSpace(string(out))
	if session == "" {
		return "", "", "", fmt.Errorf("resolve target session: empty response from tmux")
	}
	return session, server, sessionRungServer, nil
}
