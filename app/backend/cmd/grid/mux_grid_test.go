package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	t.Cleanup(func() { muxMgr.StopForTest(wsID) })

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

	// grid mux panes --mux <wsID>
	panesOut, _, err := runRootArgs(t, "mux", "panes", "--mux", wsID, "--json")
	if err != nil || !strings.Contains(panesOut, fmt.Sprintf(`"%d"`, termID)) {
		t.Fatalf("mux panes = %q, err=%v", panesOut, err)
	}

	// Stale expected-incarnation fails closed cleanly before mutation.
	_, _, staleErr := runRootArgs(t, "mux", "send", sfcID, "echo SHOULD_NOT_RUN", "--expected-incarnation", "999")
	if staleErr == nil || !strings.Contains(staleErr.Error(), "incarnation") {
		t.Fatalf("expected stale incarnation error, got %v", staleErr)
	}

	// grid mux send <sfc_id> "echo GRID_MUX_HELLO"
	sendOut, _, err := runRootArgs(t, "mux", "send", sfcID, "echo GRID_MUX_HELLO")
	if err != nil || !strings.HasPrefix(sendOut, "delivered ") {
		t.Fatalf("mux send = %q, err=%v", sendOut, err)
	}

	// Capture scrollback via grid mux capture
	deadline := time.Now().Add(3 * time.Second)
	captured := ""
	for time.Now().Before(deadline) {
		capOut, _, cerr := runRootArgs(t, "mux", "capture", sfcID, "--raw")
		if cerr == nil && strings.Contains(capOut, "GRID_MUX_HELLO") {
			captured = capOut
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(captured, "GRID_MUX_HELLO") {
		t.Fatalf("mux capture did not observe GRID_MUX_HELLO; got %q", captured)
	}

	// grid mux await with agent-state sidecar
	if err := gridstore.WriteAgentState(stateDir, gridstore.AgentStateSidecar{
		MuxID:      wsID,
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

	// Verify terminal is closed on gmuxd.
	c, err := muxMgr.DialExisting(ctx, wsID)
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
