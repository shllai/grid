package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"grid/internal/inject"
	"grid/internal/tmux"
)

const kickoffCmdTimeout = 5 * time.Second

var (
	muxBufferSeq    atomic.Uint64
	muxBufferNameFn = func() string { return fmt.Sprintf("rk-send-%d-%d", os.Getpid(), muxBufferSeq.Add(1)) }
)

type cliInjectTmux struct{}

func (cliInjectTmux) ClearPaneMode(ctx context.Context, paneID, server string) error {
	return tmux.ClearPaneModeCtx(ctx, paneID, server)
}
func (cliInjectTmux) CapturePane(ctx context.Context, paneID string, lines int, server string) (tmux.PaneCapture, error) {
	return tmux.CapturePaneInputCtx(ctx, paneID, lines, server)
}
func (cliInjectTmux) PaneAgentState(ctx context.Context, paneID, server string) (tmux.AgentState, error) {
	return tmux.PaneAgentState(ctx, paneID, server)
}
func (cliInjectTmux) SetBuffer(ctx context.Context, name, text, server string) error {
	return tmux.SetBufferCtx(ctx, name, text, server)
}
func (cliInjectTmux) PasteBuffer(ctx context.Context, name, paneID, server string) error {
	return tmux.PasteBufferCtx(ctx, name, paneID, server)
}
func (cliInjectTmux) PasteBufferRaw(ctx context.Context, name, paneID, server string) error {
	return tmux.PasteBufferRawCtx(ctx, name, paneID, server)
}
func (cliInjectTmux) SendEnter(ctx context.Context, paneID, server string) error {
	return tmux.SendKeysToPane(ctx, paneID, server, "Enter")
}
func (cliInjectTmux) PaneSize(ctx context.Context, paneID, server string) (int, int, error) {
	return tmux.PaneSizeCtx(ctx, paneID, server)
}
func (cliInjectTmux) SendKeys(ctx context.Context, paneID, server string, keys ...string) error {
	return tmux.SendKeysToPane(ctx, paneID, server, keys...)
}

type awaitReadyTmux struct{ cliInjectTmux }

func (awaitReadyTmux) CapturePane(ctx context.Context, paneID string, lines int, server string) (tmux.PaneCapture, error) {
	rctx, cancel := context.WithTimeout(ctx, kickoffCmdTimeout)
	defer cancel()
	return tmux.CapturePaneInputCtx(rctx, paneID, lines, server)
}

func (a awaitReadyTmux) SetBuffer(ctx context.Context, name, text, server string) error {
	rctx, cancel := context.WithTimeout(ctx, kickoffCmdTimeout)
	defer cancel()
	return a.cliInjectTmux.SetBuffer(rctx, name, text, server)
}

func (a awaitReadyTmux) PasteBuffer(ctx context.Context, name, paneID, server string) error {
	rctx, cancel := context.WithTimeout(ctx, kickoffCmdTimeout)
	defer cancel()
	return a.cliInjectTmux.PasteBuffer(rctx, name, paneID, server)
}

func (a awaitReadyTmux) SendKeys(ctx context.Context, paneID, server string, keys ...string) error {
	rctx, cancel := context.WithTimeout(ctx, kickoffCmdTimeout)
	defer cancel()
	return a.cliInjectTmux.SendKeys(rctx, paneID, server, keys...)
}

func (awaitReadyTmux) PaneSize(ctx context.Context, paneID, server string) (int, int, error) {
	rctx, cancel := context.WithTimeout(ctx, kickoffCmdTimeout)
	defer cancel()
	return tmux.PaneSizeCtx(rctx, paneID, server)
}

func boundedPaneAgentState(ctx context.Context, paneID, server string) (string, error) {
	rctx, cancel := context.WithTimeout(ctx, kickoffCmdTimeout)
	defer cancel()
	state, err := tmux.PaneAgentState(rctx, paneID, server)
	return state.String(), err
}

// Shared plumbing for the agent-launching commands (`rk tutorial`,
// `rk operator`): both spawn a window with the restored caller $TMUX and hand
// a kickoff prompt to the inject composite through a per-command delivery
// seam. The helpers are parameterized on the captured $TMUX value so each
// command keeps its own OriginalTMUX test seam.

// kickoffDeliverFn is the per-command delivery seam shape (tutorialDeliverFn /
// operatorDeliverFn): production drives inject.DeliverWhenReady; tests
// substitute a recorder so the command path runs tmux-free. opts carries the
// readiness wait's deadline and posture (e.g. WaitThroughWalls); the seam's
// production body merges its own invariants (the reconciled State reader) in.
type kickoffDeliverFn = func(ctx context.Context, engine *inject.Engine, t inject.Tmux, server, paneID, text string, opts inject.ReadyOpts) (inject.Readiness, error)

// deliverAgentKickoff hands a kickoff prompt to the shared inject composite:
// inject.DeliverWhenReady waits for agent state or a verified sentinel echo
// from an identified empty composer before running the verified unattended
// send. A parked verdict or composer hold leaves the kickoff undelivered
// and returns through the caller's manual-delivery path. serverLabel identifies
// the target tmux server (derived from captured $TMUX or the -L flag
// value). The CLI's per-invocation buffer (rk-send-<pid>, the `rk mux send`
// pattern) keeps a kickoff delivery from ever clobbering a concurrent
// daemon/mux-send buffer. The returned error is informational — callers
// degrade, it never fails the command. The context budget is opts.Deadline +
// cmdTimeout, so opts.Deadline must be set by the caller (zero would bound the
// whole delivery by cmdTimeout alone while AwaitReady's own default ran longer).
func deliverAgentKickoff(parent context.Context, deliver kickoffDeliverFn, serverLabel, paneID, prompt string, opts inject.ReadyOpts, cmdTimeout time.Duration) error {
	// The context outlives the readiness wait by one command timeout so the
	// engine's own bounded subprocesses still fit after a slow boot.
	ctx, cancel := context.WithTimeout(parent, opts.Deadline+cmdTimeout)
	defer cancel()
	engine := inject.NewEngine(muxBufferNameFn())
	_, err := deliver(ctx, engine, awaitReadyTmux{}, serverLabel, paneID, prompt, opts)
	return err
}

// cliServerLabel derives the tmux server label the delivery calls target from
// a captured $TMUX value (the muxServer derivation): the socket basename is
// the -L label, and an empty/default socket means the default server.
func cliServerLabel(originalTMUX string) string {
	socket := originalTMUX
	if i := strings.IndexByte(socket, ','); i >= 0 {
		socket = socket[:i]
	}
	if socket == "" {
		return "default"
	}
	return filepath.Base(socket)
}
