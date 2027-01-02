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

func TestTermSendCaptureListAwaitKillRespawnViaHostAPIV2(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	ts, _, svc, _, stateDir := startTestGridAPIServer(t)
	cfgDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", cfgDir)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
			Title: "term-cli",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  t.TempDir(),
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	tabID := p1.Tab.ID
	pageID := p1.Page.ID
	wantCanonURL := "https://grid.example.org/" + tabID

	hostID, err := svc.HostID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	routeTestHTTPS(t, map[string]string{"https://grid.example.org": ts.URL})
	if err := hosts.Save(filepath.Join(cfgDir, hosts.FileName), hosts.File{
		DefaultHost: hostID,
		Hosts:       []hosts.Host{{URL: "https://grid.example.org", HostID: hostID}},
		Cache:       map[string]hosts.CacheEntry{hostID: {Name: "vm-term"}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. `grid term list --json` and alias `grid term panes --page <pg_id> --json`.
	for _, argv := range [][]string{
		{"term", "list", "--json"},
		{"term", "panes", "--page", pageID, "--json"},
	} {
		out, _, err := runRootArgs(t, argv...)
		if err != nil {
			t.Fatalf("%v failed: %v", argv, err)
		}
		if !strings.Contains(out, tabID) || !strings.Contains(out, wantCanonURL) {
			t.Fatalf("%v output missing tab/canonical URL:\n%s", argv, out)
		}
		for _, forbidden := range []string{"terminal_id", "mux_id", "incarnation"} {
			if strings.Contains(out, forbidden) {
				t.Fatalf("%v leaked private field %q:\n%s", argv, forbidden, out)
			}
		}
	}

	// 2. `grid term send` using canonical HTTPS URL + `grid term capture --raw` using bare tab_<12>.
	if _, _, err := runRootArgs(t, "term", "send", wantCanonURL, "echo TERM_V2_OK"); err != nil {
		t.Fatalf("term send: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		capOut, _, cerr := runRootArgs(t, "term", "capture", tabID, "--raw")
		if cerr == nil && strings.Contains(capOut, "TERM_V2_OK") {
			seen = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !seen {
		t.Fatal("term capture never observed TERM_V2_OK")
	}

	// 3. `grid term await` returns idle when sidecar marks terminal idle.
	binding, _, err := svc.Store().ReadTabTerminalBinding(ctx, tabID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(stateDir, binding.TerminalID, binding.LastIncarnation, gridv2.AgentStateSidecar{
		State:   "idle",
		StateAt: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	awaitOut, _, err := runRootArgs(t, "term", "await", tabID, "--until", "idle", "--timeout", "2", "--json")
	if err != nil {
		t.Fatalf("term await: %v (%s)", err, awaitOut)
	}
	var awaitEnv struct {
		OK     bool         `json:"ok"`
		Result awaitReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(awaitOut), &awaitEnv); err != nil || !awaitEnv.OK || awaitEnv.Result.Report != "idle" {
		t.Fatalf("unexpected term await envelope: %s (%v)", awaitOut, err)
	}

	// 4. `grid term kill` terminates PTY, then `grid term respawn` recreates it preserving tab_<12>!
	killOut, _, err := runRootArgs(t, "term", "kill", tabID, "--force", "--json")
	if err != nil || !strings.Contains(killOut, `"killed"`) {
		t.Fatalf("term kill = (%q, %v)", killOut, err)
	}

	respawnOut, _, err := runRootArgs(t, "term", "respawn", tabID, "--json")
	if err != nil || !strings.Contains(respawnOut, tabID) {
		t.Fatalf("term respawn = (%q, %v)", respawnOut, err)
	}

	// 5. Reject numeric, tmux, and legacy targets with exit 2.
	for _, bad := range []string{"1", "%5", "@3", "=work:main", "ws_legacy123456"} {
		if _, _, err := runRootArgs(t, "term", "capture", bad); err == nil || exitCode(err) != exitUsage {
			t.Fatalf("term capture %q: err=%v exit=%d, want exit 2", bad, err, exitCode(err))
		}
	}
}
