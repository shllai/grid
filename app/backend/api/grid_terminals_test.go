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

func TestGridTerminals_ListOwnershipCaptureSendAwaitKillAndStaleTarget(t *testing.T) {
	router, srv, svc, muxMgr, stateDir := newTestGridTerminalRig(t)

	wsID := gridstore.NewWorkspaceID()
	t.Cleanup(func() { muxMgr.StopForTest(wsID) })
	_, wsDoc, _, err := svc.CreateWorkspace(t.Context(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "termws",
		Name:        "TermWS",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wsID = wsDoc.ID
	t.Cleanup(func() { muxMgr.StopForTest(wsID) })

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
	inc := termRes.LastIncarnation

	// Register live viewer ownership in GmuxViewers().
	srv.GmuxViewers().Upsert(GmuxViewer{
		ClientID:    "viewer-owner-1",
		MuxID:       termRes.MuxID,
		TerminalID:  termID,
		Incarnation: inc,
		IsOwner:     true,
		Priority:    gmux.PriorityHigh,
		Device:      "desktop",
		ConnectedAt: time.Now(),
	})

	// 1. GET /api/grid/terminals reports ownership & incarnation.
	rec := doGridJSON(t, router, http.MethodGet, "/api/grid/terminals?workspace=termws", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/terminals = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Terminals []GridTerminalInfo `json:"terminals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Terminals) != 1 || listResp.Terminals[0].OwnerClientID != "viewer-owner-1" ||
		listResp.Terminals[0].ViewerCount != 1 || listResp.Terminals[0].Incarnation != inc {
		t.Fatalf("unexpected terminals list: %+v", listResp.Terminals)
	}

	// 2. GET /api/grid/resolve reports ownership/incarnation and rejects stale expected_incarnation.
	resOK := doGridJSON(t, router, http.MethodGet, "/api/grid/resolve?workspace=termws&tab="+tab.ID+"&fragment=tty", nil)
	if resOK.Code != http.StatusOK {
		t.Fatalf("GET /api/grid/resolve = %d: %s", resOK.Code, resOK.Body.String())
	}
	if !strings.Contains(resOK.Body.String(), "viewer-owner-1") {
		t.Fatalf("expected owner_client_id in resolve response: %s", resOK.Body.String())
	}
	resStale := doGridJSON(t, router, http.MethodGet, "/api/grid/resolve?workspace=termws&tab="+tab.ID+"&fragment=tty&expected_incarnation=999", nil)
	if resStale.Code != http.StatusConflict || !strings.Contains(resStale.Body.String(), `"stale_target"`) {
		t.Fatalf("expected 409 stale_target on resolve, got %d: %s", resStale.Code, resStale.Body.String())
	}

	// 3. Stale expected_incarnation rejected on send/capture/await/kill before mutation.
	for _, endpoint := range []string{"/api/grid/terminals/capture", "/api/grid/terminals/send", "/api/grid/terminals/await", "/api/grid/terminals/kill"} {
		body := map[string]any{
			"target":               sfcID,
			"expected_incarnation": inc + 7,
		}
		if endpoint == "/api/grid/terminals/send" {
			body["text"] = "echo SHOULD_NOT_RUN"
		}
		r := doGridJSON(t, router, http.MethodPost, endpoint, body)
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), `"stale_target"`) {
			t.Fatalf("%s stale_target = %d: %s", endpoint, r.Code, r.Body.String())
		}
	}

	// 4. Agent-state gate on send (active -> 409 agent_busy; waiting -> 409 agent_waiting unless answer=true).
	if err := gridstore.WriteAgentState(stateDir, gridstore.AgentStateSidecar{
		MuxID:      termRes.MuxID,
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
		MuxID:      termRes.MuxID,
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
		MuxID:      termRes.MuxID,
		TerminalID: termID,
		State:      "idle",
		StateAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	sendOK := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/send", map[string]any{
		"target":               sfcID,
		"expected_incarnation": inc,
		"text":                 "echo API_TERM_OK",
	})
	if sendOK.Code != http.StatusOK || !strings.Contains(sendOK.Body.String(), `"delivered"`) {
		t.Fatalf("send OK = %d: %s", sendOK.Code, sendOK.Body.String())
	}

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

	// 5. Await idle succeeds immediately.
	awaitRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/await", map[string]any{
		"target":  sfcID,
		"until":   "idle",
		"timeout": 2,
	})
	if awaitRec.Code != http.StatusOK || !strings.Contains(awaitRec.Body.String(), `"idle"`) {
		t.Fatalf("await = %d: %s", awaitRec.Code, awaitRec.Body.String())
	}

	// 6. Kill succeeds, and subsequent capture rejects with stale_target (409).
	killRec := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/kill", map[string]any{
		"target": sfcID,
	})
	if killRec.Code != http.StatusOK || !strings.Contains(killRec.Body.String(), `"killed"`) {
		t.Fatalf("kill = %d: %s", killRec.Code, killRec.Body.String())
	}

	afterKill := doGridJSON(t, router, http.MethodPost, "/api/grid/terminals/capture", map[string]any{
		"target": sfcID,
	})
	if afterKill.Code != http.StatusConflict || !strings.Contains(afterKill.Body.String(), `"stale_target"`) {
		t.Fatalf("expected 409 stale_target after kill, got %d: %s", afterKill.Code, afterKill.Body.String())
	}
}
