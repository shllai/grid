package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridstore"
)

func TestMuxGridSendCapturePanesKillViaHostAPI(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	ts, _, svc, muxMgr, stateDir := startTestGridAPIServer(t)
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	t.Cleanup(func() { muxMgr.StopForTest() })

	_, wsDoc, _, err := svc.CreateWorkspace(context.Background(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "hexokit",
		Name:        "HexoKit",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wsID := wsDoc.ID

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsDoc, tab, _, err := svc.CreateTab(ctx, wsID, gridstore.CreateTabReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "mux-cli",
		Surface: &gridstore.SurfaceSpec{
			Kind: gridstore.SurfaceTerminal,
			Terminal: &gridstore.TerminalSpawnSpec{
				Cwd:  t.TempDir(),
				Argv: []string{"/bin/sh"},
				Cols: 80,
				Rows: 24,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	sfcID := gridstore.DFSSurfaces(tab.Layout)[0]
	resID := wsDoc.Surfaces[sfcID].ResourceID
	termRes := wsDoc.Resources[resID].Terminal
	termID := termRes.TerminalID

	// Configure default_host -> ts.URL so commands route through the API without --host.
	if _, _, err := runRootArgs(t, "hosts", "add", ts.URL, "--name", "vm-mux", "--no-probe"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRootArgs(t, "hosts", "default", "vm-mux"); err != nil {
		t.Fatal(err)
	}

	// grid mux panes --json: returns public entity IDs and zero mux_id/terminal_id/incarnation.
	panesOut, _, err := runRootArgs(t, "mux", "panes", "--json")
	if err != nil || !strings.Contains(panesOut, sfcID) || !strings.Contains(panesOut, `"hexokit"`) {
		t.Fatalf("mux panes = %q, err=%v", panesOut, err)
	}
	for _, forbidden := range []string{"mux_id", "terminal_id", "incarnation"} {
		if strings.Contains(panesOut, forbidden) {
			t.Fatalf("mux panes leaked %q: %s", forbidden, panesOut)
		}
	}

	// Numeric targets are rejected cleanly.
	if _, _, numErr := runRootArgs(t, "mux", "send", "1", "echo SHOULD_NOT_RUN"); numErr == nil {
		t.Fatal("expected numeric target to be rejected")
	}

	// grid mux send <sfc_id> "echo GRID_MUX_HELLO" --json
	sendOut, _, err := runRootArgs(t, "mux", "send", sfcID, "echo GRID_MUX_HELLO", "--json")
	if err != nil || !strings.Contains(sendOut, `"delivered"`) {
		t.Fatalf("mux send = %q, err=%v", sendOut, err)
	}
	for _, forbidden := range []string{"mux_id", "terminal_id", "incarnation"} {
		if strings.Contains(sendOut, forbidden) {
			t.Fatalf("mux send leaked %q: %s", forbidden, sendOut)
		}
	}

	// Capture scrollback via grid mux capture (text header + raw)
	deadline := time.Now().Add(3 * time.Second)
	captured := ""
	for time.Now().Before(deadline) {
		capOut, _, cerr := runRootArgs(t, "mux", "capture", sfcID)
		if cerr == nil && strings.Contains(capOut, "GRID_MUX_HELLO") {
			captured = capOut
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(captured, "GRID_MUX_HELLO") || !strings.Contains(captured, "--- terminal "+sfcID+" ---") {
		t.Fatalf("mux capture did not observe GRID_MUX_HELLO / public header; got %q", captured)
	}

	// grid mux await with agent-state sidecar
	if err := gridstore.WriteAgentState(stateDir, gridstore.AgentStateSidecar{
		TerminalID: termID,
		State:      "idle",
		StateAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	awaitOut, _, err := runRootArgs(t, "mux", "await", sfcID, "--until", "idle", "--timeout", "2", "--json")
	if err != nil {
		t.Fatalf("mux await err = %v (%s)", err, awaitOut)
	}
	var awaitEnv struct {
		OK     bool `json:"ok"`
		Result struct {
			Report string `json:"report"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(awaitOut), &awaitEnv); err != nil || !awaitEnv.OK || awaitEnv.Result.Report != "idle" {
		t.Fatalf("mux await = %q, err=%v", awaitOut, err)
	}

	// grid mux kill <sfc_id>
	killOut, _, err := runRootArgs(t, "mux", "kill", sfcID)
	if err != nil || !strings.HasPrefix(killOut, "killed ") {
		t.Fatalf("mux kill = %q, err=%v", killOut, err)
	}

	// Verify terminal is closed on host gmuxd.
	c, err := muxMgr.DialExisting(ctx)
	if err == nil {
		defer c.Close()
		list, _ := c.ListTerminals(ctx)
		for _, tm := range list {
			if tm.Ref.TerminalID == termID && tm.State.Kind == gmux.TerminalStateRunning {
				t.Fatalf("expected terminal %d to be closed after mux kill", termID)
			}
		}
	}
}
