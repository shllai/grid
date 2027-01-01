package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
)

func TestMuxGridSendCapturePanesKillViaHostAPIV2(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	ts, _, svc, _, stateDir := startTestGridAPIServer(t)
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsDoc, err := svc.Store().ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Alpha",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "mux-cli",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  t.TempDir(),
					Argv: []string{"/bin/sh"},
					Cols: 80,
					Rows: 24,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}
	tab1ID := p1.Tab.ID
	canon1 := p1.Tab.CanonicalURL

	p2, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: p1.Workspace.Rev,
		Title:       "Beta",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "other-cli",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  t.TempDir(),
					Argv: []string{"/bin/sh"},
					Cols: 80,
					Rows: 24,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 2: %v", err)
	}
	tab2ID := p2.Tab.ID

	// Configure default_host -> https://grid.example.org routed to ts.URL.
	hostID, err := svc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	routeTestHTTPS(t, map[string]string{
		"https://grid.example.org": ts.URL,
	})
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)
	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: hostID,
		Hosts: []hosts.Host{
			{URL: "https://grid.example.org", HostID: hostID},
		},
		Cache: map[string]hosts.CacheEntry{
			hostID: {Name: "vm-mux"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// grid mux panes --json: returns public tab_<12> IDs and zero private engine IDs.
	panesOut, _, err := runRootArgs(t, "mux", "panes", "--json")
	if err != nil || !strings.Contains(panesOut, tab1ID) || !strings.Contains(panesOut, tab2ID) {
		t.Fatalf("mux panes = %q, err=%v", panesOut, err)
	}
	for _, forbidden := range []string{"mux_id", "terminal_id", "incarnation", "sfc_", "res_", "ws_", "stk_"} {
		if strings.Contains(panesOut, forbidden) {
			t.Fatalf("mux panes leaked %q: %s", forbidden, panesOut)
		}
	}

	// Filter strictly by Page ID via --workspace <pg_12>.
	filteredOut, _, err := runRootArgs(t, "mux", "panes", "--workspace", p1.Page.ID, "--json")
	if err != nil || !strings.Contains(filteredOut, tab1ID) || strings.Contains(filteredOut, tab2ID) {
		t.Fatalf("mux panes --workspace %s = %q, err=%v", p1.Page.ID, filteredOut, err)
	}

	// Numeric, legacy (sfc_/res_/ws_/stk_), internal (pane_), grid://, and unregistered URLs are rejected cleanly.
	for _, bad := range []string{
		"1",
		"sfc_01JTEST",
		"res_01JTEST",
		"ws_01JTEST",
		"stk_01JTEST",
		"pane_01JTEST",
		"grid://open?url=https%3A%2F%2Fgrid.example.org%2F" + tab1ID,
		"http://grid.example.org/" + tab1ID,
		"https://grid.example.org/_grid/" + tab1ID,
		"https://unregistered.example.org/" + tab1ID,
	} {
		if _, _, berr := runRootArgs(t, "mux", "send", bad, "echo SHOULD_NOT_RUN"); berr == nil {
			t.Fatalf("expected invalid target %q to be rejected", bad)
		}
	}

	// Send via bare tab_<12> and capture via canonical HTTPS URL!
	sendOut, _, err := runRootArgs(t, "mux", "send", tab1ID, "printf 'HELLO_V2_CLI\\n'", "--json")
	if err != nil {
		t.Fatalf("mux send %s: %v (%s)", tab1ID, err, sendOut)
	}
	var sendEnv struct {
		OK     bool        `json:"ok"`
		Result sendReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(sendOut), &sendEnv); err != nil || !sendEnv.OK || sendEnv.Result.Target != tab1ID {
		t.Fatalf("send envelope = %s (%v)", sendOut, err)
	}

	var capOut string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		capOut, _, err = runRootArgs(t, "mux", "capture", canon1, "--json")
		if err == nil && strings.Contains(capOut, "HELLO_V2_CLI") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || !strings.Contains(capOut, "HELLO_V2_CLI") {
		t.Fatalf("mux capture via canonical URL %s = %q (err=%v)", canon1, capOut, err)
	}

	// Await idle state via sidecar on tab1ID.
	binding, _, err := svc.Store().ReadTabTerminalBinding(ctx, tab1ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(stateDir, binding.TerminalID, binding.LastIncarnation, gridv2.AgentStateSidecar{
		State:   "idle",
		StateAt: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	awaitOut, _, err := runRootArgs(t, "mux", "await", tab1ID, "--until", "idle", "--timeout", "5", "--json")
	if err != nil || !strings.Contains(awaitOut, `"idle"`) {
		t.Fatalf("mux await = %q (err=%v)", awaitOut, err)
	}

	// Kill tab1ID terminates only tab1 while sibling tab2 survives!
	killOut, _, err := runRootArgs(t, "mux", "kill", tab1ID, "--json")
	if err != nil || !strings.Contains(killOut, tab1ID) {
		t.Fatalf("mux kill = %q (err=%v)", killOut, err)
	}
	rt2, err := svc.ReconcileTab(ctx, tab2ID)
	if err != nil || rt2.Terminal == nil || rt2.Terminal.State != gridv2.TerminalLive {
		t.Fatalf("sibling tab2 did not survive tab1 kill: %+v (err=%v)", rt2, err)
	}
}
