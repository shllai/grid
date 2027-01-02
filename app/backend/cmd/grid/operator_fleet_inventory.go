package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"grid/internal/proctree"
	"grid/internal/tmux"
)

const fleetInventoryCmdTimeout = 5 * time.Second

type muxInventoryOpts struct {
	agentsOnly bool
	limit      int
}

type muxPanesRow struct {
	Session            string                `json:"session"`
	SessionID          string                `json:"session_id"`
	WindowIndex        int                   `json:"window_index"`
	WindowID           string                `json:"window_id"`
	WindowName         string                `json:"window_name"`
	WindowActive       bool                  `json:"window_active"`
	Pane               string                `json:"pane"`
	PaneIndex          int                   `json:"pane_index"`
	PaneActive         bool                  `json:"pane_active"`
	Command            string                `json:"command"`
	CWD                string                `json:"cwd"`
	AgentState         *string               `json:"agent_state"`
	AgentStateDuration *string               `json:"agent_state_duration"`
	HasAgent           *bool                 `json:"has_agent"`
	ContextUsage       *tmux.CLIContextUsage `json:"context_usage,omitempty"`
	URL                string                `json:"url,omitempty"`
}

type muxInventoryServer struct {
	Server    string              `json:"server"`
	Sessions  []tmux.SessionFacts `json:"sessions"`
	Panes     []muxPanesRow       `json:"panes"`
	PaneCount int                 `json:"pane_count"`
	Truncated bool                `json:"truncated"`
	Error     *string             `json:"error"`
}

type muxInventoryResult struct {
	ObservedAt string               `json:"observed_at"`
	Partial    bool                 `json:"partial"`
	Servers    []muxInventoryServer `json:"servers"`
}

var (
	muxInventoryServersFn = tmux.ListServersStrict
	muxInventoryWindowsFn = tmux.ListWindowsStrict
	muxPanesSessionsFn    = func(ctx context.Context, server string) ([]tmux.SessionInfo, error) {
		return tmux.ListSessions(ctx, server)
	}
	muxPanesAliveFn = func(ctx context.Context, server string) error {
		return tmux.ServerAlive(ctx, server)
	}
	muxSessionsFactsFn = func(ctx context.Context, server string) ([]tmux.SessionFacts, error) {
		return tmux.ListSessionFacts(ctx, server)
	}
	muxSessionsAliveFn = func(ctx context.Context, server string) error {
		return tmux.ServerAlive(ctx, server)
	}
	muxProcessDiscoverFn proctree.DiscoverFunc = proctree.Discover
)

func inventoryAgentPane(p muxPanesRow) bool {
	if p.HasAgent != nil {
		return *p.HasAgent
	}
	return p.AgentState != nil || proctree.Classify(p.Command, "") == proctree.ClassAgent
}

func collectMuxPanesWith(ctx context.Context, server string, nowUnix int64, origin string, windowsFn func(context.Context, string, string) ([]tmux.WindowInfo, error)) ([]muxPanesRow, error) {
	rows := []muxPanesRow{}
	sessionInfos, err := muxPanesSessionsFn(ctx, server)
	if err != nil {
		return rows, fmt.Errorf("list sessions: %w", err)
	}
	if len(sessionInfos) == 0 {
		if err := muxPanesAliveFn(ctx, server); err != nil {
			return rows, fmt.Errorf("list sessions: %w", err)
		}
	}

	for _, si := range sessionInfos {
		windows, err := windowsFn(ctx, si.Name, server)
		if err != nil {
			return rows, fmt.Errorf("list windows (%s): %w", si.Name, err)
		}
		for _, w := range windows {
			for _, p := range w.Panes {
				row := muxPanesRow{
					Session:      si.Name,
					SessionID:    si.ID,
					WindowIndex:  w.Index,
					WindowID:     w.WindowID,
					WindowName:   w.Name,
					WindowActive: w.IsActiveWindow,
					Pane:         p.PaneID,
					PaneIndex:    p.PaneIndex,
					PaneActive:   p.IsActive,
					Command:      p.Command,
					CWD:          p.Cwd,
					URL:          formatLocalTabURL(origin, server, w.WindowID),
				}
				if p.AgentState != tmux.AgentStateUnknown {
					state := p.AgentState.String()
					row.AgentState = &state
					if p.AgentStateEpoch > 0 {
						if d := tmux.FormatAgentDuration(nowUnix - p.AgentStateEpoch); d != "" {
							row.AgentStateDuration = &d
						}
					}
				}
				if tmux.IsShellCommand(p.Command) && p.PanePID > 0 {
					if _, has, err := proctree.PaneHasAgentVia(ctx, muxProcessDiscoverFn, p.PanePID, p.AgentPID); err == nil {
						row.HasAgent = &has
					}
				}
				if p.ContextUsage != nil {
					row.ContextUsage = p.ContextUsage.ToCLI()
				}
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

func readInventoryServer(ctx context.Context, server string, now int64, origin string, opts muxInventoryOpts) muxInventoryServer {
	r := muxInventoryServer{Server: server, Sessions: []tmux.SessionFacts{}, Panes: []muxPanesRow{}}
	fail := func(err error) muxInventoryServer {
		msg := err.Error()
		r.Error = &msg
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, fleetInventoryCmdTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	facts, err := muxSessionsFactsFn(ctx, server)
	if err != nil {
		return fail(fmt.Errorf("list sessions: %w", err))
	}
	if len(facts) == 0 {
		if err := muxSessionsAliveFn(ctx, server); err != nil {
			return fail(fmt.Errorf("list sessions: %w", err))
		}
	}
	if facts != nil {
		r.Sessions = facts
	}
	rows, err := collectMuxPanesWith(ctx, server, now, origin, muxInventoryWindowsFn)
	r.PaneCount = len(rows)
	for _, p := range rows {
		if opts.agentsOnly && !inventoryAgentPane(p) {
			continue
		}
		if len(r.Panes) == opts.limit {
			r.Truncated = true
			continue
		}
		r.Panes = append(r.Panes, p)
	}
	if err != nil {
		return fail(err)
	}
	return r
}

func collectMuxInventoryServers(ctx context.Context, names []string, now time.Time, origin string, opts muxInventoryOpts) muxInventoryResult {
	result := muxInventoryResult{
		ObservedAt: now.UTC().Format(time.RFC3339Nano),
		Servers:    make([]muxInventoryServer, len(names)),
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
			}
			result.Servers[i] = readInventoryServer(ctx, name, now.Unix(), origin, opts)
		}(i, name)
	}
	wg.Wait()
	for _, s := range result.Servers {
		result.Partial = result.Partial || s.Error != nil
	}
	return result
}
