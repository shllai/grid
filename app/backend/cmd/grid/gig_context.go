package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"

	"grid/internal/gridpages"

	"github.com/spf13/cobra"
)

// gigContextDrainLimit caps how much of gig's {"role","cwd"} stdin payload is
// swallowed — it is never needed, only drained so gig's write never blocks.
const gigContextDrainLimit = 64 << 10

// gigContextNone is the stored reserved pick meaning "gig's built-in default".
const gigContextNone = "none"

// gigContextAnswer is the single JSON line gig's context hook contract expects.
type gigContextAnswer struct {
	Preset  string `json:"preset,omitempty"`
	Builtin bool   `json:"builtin,omitempty"`
	Source  string `json:"source"`
}

// newGigContextCmd returns the context hook `grid agent setup` registers with
// gig. gig runs it with the caller's environment and working directory on every
// lookup without --preset; inside a Grid terminal Tab ($GMUX_TERMINAL_ID +
// $GMUX_SOCKET), it answers with the Tab's preset, else the host Workspace's,
// so any `gig` call there follows the Tab/Workspace scope. Outside a Grid
// terminal, with nothing set, or on any error it prints nothing and exits 0.
func newGigContextCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "gig-context",
		Hidden: true,
		Short:  "gig context hook: print the agent preset for this Grid terminal Tab",
		Args:   cobra.NoArgs,
		RunE:   runGigContext,
	}
}

// Test seams for Grid gig-context resolution.
var (
	gigCtxGmuxEnvFn = func() (termID, sock string) {
		return strings.TrimSpace(os.Getenv("GMUX_TERMINAL_ID")), strings.TrimSpace(os.Getenv("GMUX_SOCKET"))
	}
	gigCtxGridStoreFn = gridpages.OpenDefaultReadOnlyStore
)

func runGigContext(cmd *cobra.Command, _ []string) error {
	go func() { _, _ = io.Copy(io.Discard, io.LimitReader(cmd.InOrStdin(), gigContextDrainLimit)) }()

	termStr, hsock := gigCtxGmuxEnvFn()
	if termStr == "" || hsock == "" {
		return nil
	}
	answer, ok := resolveGridGigContext(termStr, hsock)
	if !ok {
		return nil
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(answer)
}

func resolveGridGigContext(termStr, sock string) (gigContextAnswer, bool) {
	if strings.TrimSpace(sock) == "" {
		return gigContextAnswer{}, false
	}
	termID, err := strconv.ParseUint(termStr, 10, 64)
	if err != nil || termID == 0 {
		return gigContextAnswer{}, false
	}
	store, err := gigCtxGridStoreFn()
	if err != nil {
		return gigContextAnswer{}, false
	}
	if store.IsReadOnly() {
		defer func() { _ = store.Close() }()
	}
	wsDoc, _, tabPtr, found, err := store.ResolveTerminalOwner(context.Background(), termID)
	if err != nil || !found {
		return gigContextAnswer{}, false
	}
	tabPreset, tabTitle := "", ""
	if tabPtr != nil {
		tabPreset = tabPtr.AgentPreset
		tabTitle = tabPtr.Title
	}
	val, src := gridpages.ResolveGridPreset(tabPreset, wsDoc.AgentPreset, tabTitle, wsDoc.Name)
	if val == "" {
		return gigContextAnswer{}, false
	}
	if val == gigContextNone {
		return gigContextAnswer{Builtin: true, Source: src}, true
	}
	return gigContextAnswer{Preset: val, Source: src}, true
}
