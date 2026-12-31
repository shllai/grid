package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridstore"
)

func newTestGridTerminalRig(t *testing.T) (http.Handler, *Server, *gridstore.Service, *gridstore.MuxManager, string) {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	muxDir, err := os.MkdirTemp("", "api-grid-term-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })

	store := gridstore.NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	stateDir := t.TempDir()
	router, srv := NewTestRouterWithRiffAndServer(slog.New(slog.NewTextHandler(io.Discard, nil)), &mockSessionFetcher{}, &mockTmuxOps{}, nil, "test-host")
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{
		AgentStateDir: stateDir,
		Viewers:       viewerLookupAdapter{reg: srv.GmuxViewers()},
	})
	srv.SetGridService(svc)
	return router, srv, svc, muxMgr, stateDir
}

func assertNoPrivateEngineIDs(t *testing.T, label, payload string) {
	t.Helper()
	for _, forbidden := range []string{"mux_id", "muxId", "terminal_id", "terminalId", "last_incarnation", "incarnation"} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("%s leaked private key %q in payload: %s", label, forbidden, payload)
		}
	}
}

func TestGridTerminals_ListOwnershipCaptureSendAwaitKillAndStaleTarget(t *testing.T) {
	router, srv, svc, muxMgr, stateDir := newTestGridTerminalRig(t)
	t.Cleanup(func() { muxMgr.StopForTest() })

	_, wsDoc, _, err := svc.CreateWorkspace(t.Context(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "termws",
		Name:        "TermWS",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wsID := wsDoc.ID

	wsDoc, tab, _, err := svc.CreateTab(t.Context(), wsID, gridstore.CreateTabReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "shell-tab",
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
		t.Fatal(err)
	}
	sfcID := gridstore.DFSSurfaces(tab.Layout)[0]
	resID := wsDoc.Surfaces[sfcID].ResourceID
	termRes := wsDoc.Resources[resID].Terminal
	termID := termRes.TerminalID

	// Register live viewer ownership in GmuxViewers() keyed by public target sfcID.
	srv.GmuxViewers().Upsert(GmuxViewer{
		ClientID:    "viewer-owner-1",
		TargetID:    sfcID,
		IsOwner:     true,
		Priority:    gmux.PriorityHigh,
		Device:      "desktop",
		ConnectedAt: time.Now(),
	})

	// 1. GET /api/grid/terminals reports ownership & public IDs with zero private ID leakage.
	rec := doGridJSON(t, router, http.MethodGet, "/api/grid/terminals?workspace=termws", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/terminals = %d: %s", rec.Code, rec.Body.String())
	}
	assertNoPrivateEngineIDs(t, "GET /api/grid/terminals", rec.Body.String())
	var listResp struct {
		Terminals []GridTerminalInfo `json:"terminals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Terminals) != 1 || listResp.Terminals[0].OwnerClientID != "viewer-owner-1" ||
		listResp.Terminals[0].ViewerCount != 1 || listResp.Terminals[0].Target != sfcID || listResp.Terminals[0].SurfaceID != sfcID {
		t.Fatalf("unexpected terminals list: %+v", listResp.Terminals)
	}

	// 2. GET /api/grid/host and GET /api/grid/workspaces/{ws} leak zero private IDs and report single host engine.
	hostRec := doGridJSON(t, router, http.MethodGet, "/api/grid/host", nil)
	if hostRec.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/host = %d: %s", hostRec.Code, hostRec.Body.String())
	}
	assertNoPrivateEngineIDs(t, "GET /api/grid/host", hostRec.Body.String())

	wsRec := doGridJSON(t, router, http.MethodGet, "/api/grid/workspaces/"+wsID, nil)
	if wsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/workspaces = %d: %s", wsRec.Code, wsRec.Body.String())
	}
	assertNoPrivateEngineIDs(t, "GET /api/grid/workspaces", wsRec.Body.String())

	// 3. GET /api/grid/resolve reports ownership without private IDs.
	resOK := doGridJSON(t, router, http.MethodGet, "/api/grid/resolve?workspace=termws&tab="+tab.ID+"&fragment=tty", nil)
	if resOK.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/resolve = %d: %s", resOK.Code, resOK.Body.String())
	}
	assertNoPrivateEngineIDs(t, "GET /api/grid/resolve", resOK.Body.String())
	if !strings.Contains(resOK.Body.String(), "viewer-owner-1") {
		t.Fatalf("expected owner_client_id in resolve response: %s", resOK.Body.String())
	}

	// 4. Raw numeric targets fail closed with 400 and removed /attach route returns 404.
	numRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/capture", map[string]any{"target": "1"})
	if numRec.Code != http.StatusBadRequest {
		t.Fatalf("numeric target status = %d, want 400: %s", numRec.Code, numRec.Body.String())
	}
	attachRec := doGridJSON(t, router, http.MethodPost, "/api/grid/workspaces/"+wsID+"/resources/"+resID+"/attach", map[string]any{
		"expected_rev": wsDoc.Rev,
		"tab_id":       tab.ID,
	})
	if attachRec.Code != http.StatusNotFound && attachRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("removed /attach status = %d, want 404 or 405: %s", attachRec.Code, attachRec.Body.String())
	}

	// 5. Agent-state gate on send (active -> 409 agent_busy; waiting -> 409 agent_waiting).
	if err := gridstore.WriteAgentState(stateDir, gridstore.AgentStateSidecar{
		TerminalID: termID,
		State:      "active",
		StateAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	busyRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/send", map[string]any{
		"target": sfcID,
		"text":   "echo blocked",
	})
	if busyRec.Code != http.StatusConflict || !strings.Contains(busyRec.Body.String(), `"agent_busy"`) {
		t.Fatalf("expected 409 agent_busy, got %d: %s", busyRec.Code, busyRec.Body.String())
	}

	if err := gridstore.WriteAgentState(stateDir, gridstore.AgentStateSidecar{
		TerminalID: termID,
		State:      "waiting",
		StateAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	waitRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/send", map[string]any{
		"target": sfcID,
		"text":   "echo waiting-blocked",
	})
	if waitRec.Code != http.StatusConflict || !strings.Contains(waitRec.Body.String(), `"agent_waiting"`) {
		t.Fatalf("expected 409 agent_waiting, got %d: %s", waitRec.Code, waitRec.Body.String())
	}

	// Reset to idle, send command, and capture output.
	if err := gridstore.WriteAgentState(stateDir, gridstore.AgentStateSidecar{
		TerminalID: termID,
		State:      "idle",
		StateAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	sendOK := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/send", map[string]any{
		"target": sfcID,
		"text":   "echo API_TERM_OK",
	})
	if sendOK.Code != http.StatusOK || !strings.Contains(sendOK.Body.String(), `"delivered"`) {
		t.Fatalf("send OK = %d: %s", sendOK.Code, sendOK.Body.String())
	}
	assertNoPrivateEngineIDs(t, "POST /api/grid/terminals/send", sendOK.Body.String())

	deadline := time.Now().Add(3 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		capRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/capture", map[string]any{
			"target":   sfcID,
			"lines":    50,
			"classify": true,
		})
		if capRec.Code == http.StatusOK && strings.Contains(capRec.Body.String(), "API_TERM_OK") {
			found = true
			assertNoPrivateEngineIDs(t, "POST /api/grid/terminals/capture", capRec.Body.String())
			if !strings.Contains(capRec.Body.String(), "viewer-owner-1") {
				t.Fatalf("expected viewer ownership on capture: %s", capRec.Body.String())
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !found {
		t.Fatal("capture never observed API_TERM_OK")
	}

	// 6. Await idle succeeds immediately without leaking private IDs.
	awaitRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/await", map[string]any{
		"target":  sfcID,
		"until":   "idle",
		"timeout": 2,
	})
	if awaitRec.Code != http.StatusOK || !strings.Contains(awaitRec.Body.String(), `"idle"`) {
		t.Fatalf("await = %d: %s", awaitRec.Code, awaitRec.Body.String())
	}
	assertNoPrivateEngineIDs(t, "POST /api/grid/terminals/await", awaitRec.Body.String())

	// 7. External respawn causes server-side LastIncarnation mismatch -> 409 stale_target without leaking IDs.
	c, derr := muxMgr.DialExisting(t.Context())
	if derr != nil {
		t.Fatal(derr)
	}
	if _, rerr := c.RespawnTerminal(t.Context(), gmux.TerminalRespawnMsg{
		Ref:  gmux.TerminalRef{TerminalID: termID, Incarnation: termRes.LastIncarnation},
		Argv: []string{"/bin/sh"},
	}); rerr != nil {
		_ = c.Close()
		t.Fatalf("external RespawnTerminal: %v", rerr)
	}
	_ = c.Close()

	staleSend := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/send", map[string]any{
		"target": sfcID,
		"text":   "echo STALE_SHOULD_FAIL",
	})
	if staleSend.Code != http.StatusConflict || !strings.Contains(staleSend.Body.String(), `"stale_target"`) {
		t.Fatalf("expected 409 stale_target after external respawn, got %d: %s", staleSend.Code, staleSend.Body.String())
	}
	assertNoPrivateEngineIDs(t, "stale_target error", staleSend.Body.String())

	// Grid RespawnResource updates state.db LastIncarnation, then Kill succeeds.
	wsDoc, _, _, err = svc.RespawnResource(t.Context(), wsID, resID, gridstore.RespawnResourceReq{ExpectedRev: wsDoc.Rev})
	if err != nil {
		t.Fatalf("RespawnResource: %v", err)
	}

	killRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/kill", map[string]any{
		"target": sfcID,
	})
	if killRec.Code != http.StatusOK || !strings.Contains(killRec.Body.String(), `"killed"`) {
		t.Fatalf("kill = %d: %s", killRec.Code, killRec.Body.String())
	}
	assertNoPrivateEngineIDs(t, "POST /api/grid/terminals/kill", killRec.Body.String())

	afterKill := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/capture", map[string]any{
		"target": sfcID,
	})
	if afterKill.Code != http.StatusConflict || !strings.Contains(afterKill.Body.String(), `"stale_target"`) {
		t.Fatalf("expected 409 stale_target after kill, got %d: %s", afterKill.Code, afterKill.Body.String())
	}
}
