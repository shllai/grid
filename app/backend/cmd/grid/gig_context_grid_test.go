package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func execGigContext(t *testing.T) string {
	t.Helper()
	stdout, _, err := runRootArgs(t, "gig-context")
	if err != nil {
		t.Fatalf("grid gig-context = %v, want exit 0", err)
	}
	return stdout
}

func answer(t *testing.T, stdout string) (preset, source string) {
	t.Helper()
	if strings.Count(strings.TrimRight(stdout, "\n"), "\n") != 0 {
		t.Fatalf("stdout = %q, want exactly one JSON line", stdout)
	}
	var doc struct {
		Preset string `json:"preset"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout %q is not the hook answer: %v", stdout, err)
	}
	return doc.Preset, doc.Source
}

func TestGigContextGridPrecedenceAndBuiltin(t *testing.T) {
	ctx := context.Background()
	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "hexokit"})
	t.Cleanup(func() { _ = store.Close() })

	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wsPreset := "ws-preset"
	upd, err := store.UpdateWorkspace(ctx, gridv2.UpdateWorkspaceReq{
		ExpectedRev: wsDoc.Rev,
		AgentPreset: &wsPreset,
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: upd.Workspace.Rev,
		Title:       "Main",
		Tab: gridv2.NewTabSpec{
			Kind:        gridv2.TabTerminal,
			Title:       "tab-one",
			AgentPreset: "tab-preset",
			Terminal:    &gridv2.TerminalTabSpec{},
		},
	}, gridpages.TerminalBinding{TerminalID: 1001, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	tabID := created.Tab.ID

	origEnv := gigCtxGmuxEnvFn
	origStore := gigCtxGridStoreFn
	gigCtxGmuxEnvFn = func() (string, string) {
		return "1001", "/tmp/state/mux/gmux.sock"
	}
	gigCtxGridStoreFn = func() (*gridpages.Store, error) { return store, nil }
	t.Cleanup(func() {
		gigCtxGmuxEnvFn = origEnv
		gigCtxGridStoreFn = origStore
	})
	t.Setenv("TMUX_PANE", "")

	// Tab > Workspace
	if p, src := answer(t, execGigContext(t)); p != "tab-preset" || src != "tab tab-one" {
		t.Fatalf("got (%q, %q), want (tab-preset, tab tab-one)", p, src)
	}

	// Clear tab -> falls back to workspace
	if err := store.UpdatePresetBinding(ctx, tabID, ""); err != nil {
		t.Fatal(err)
	}
	if p, src := answer(t, execGigContext(t)); p != "ws-preset" || src != "workspace hexokit" {
		t.Fatalf("got (%q, %q), want (ws-preset, workspace hexokit)", p, src)
	}

	// "none" -> builtin: true
	if err := store.UpdatePresetBinding(ctx, "", "none"); err != nil {
		t.Fatal(err)
	}
	if out := execGigContext(t); out != "{\"builtin\":true,\"source\":\"workspace hexokit\"}\n" {
		t.Fatalf("got %q, want builtin=true", out)
	}
}
