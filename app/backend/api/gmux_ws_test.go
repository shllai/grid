package api

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"grid/internal/gmux"
	"grid/internal/gridstore"
)

type gridTestRig struct {
	gridDir  string
	muxDir   string
	agentDir string
	resolver gmux.BaseDirSocketResolver
	store    *gridstore.Store
	muxMgr   *gridstore.MuxManager
	svc      *gridstore.Service
}

func newGridTestRig(t *testing.T) *gridTestRig {
	t.Helper()
	muxDir, err := os.MkdirTemp("", "hmx-ws-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	gridDir := t.TempDir()
	agentDir := t.TempDir()
	store := gridstore.NewStore(gridDir)
	t.Cleanup(func() { _ = store.Close() })
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{AgentStateDir: agentDir})
	return &gridTestRig{
		gridDir:  gridDir,
		muxDir:   muxDir,
		agentDir: agentDir,
		resolver: gmux.BaseDirSocketResolver{BaseDir: muxDir},
		store:    store,
		muxMgr:   muxMgr,
		svc:      svc,
	}
}

func (rig *gridTestRig) newServer(t *testing.T) (http.Handler, *Server) {
	t.Helper()
	router, srv := NewTestRouterAndServer(slog.New(slog.NewTextHandler(io.Discard, nil)), &mockSessionFetcher{}, &mockTmuxOps{}, "test-host")
	srv.SetGmuxResolver(rig.resolver)
	svc := gridstore.NewService(rig.store, rig.muxMgr, gridstore.ServiceOptions{
		AgentStateDir: rig.agentDir,
		Viewers:       viewerLookupAdapter{reg: srv.GmuxViewers()},
	})
	srv.SetGridService(svc)
	return router, srv
}

func (rig *gridTestRig) requireGmuxd(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
}

func (rig *gridTestRig) createWorkspace(t *testing.T, slug string) gridstore.WorkspaceDoc {
	t.Helper()
	host, err := rig.store.ReadHost()
	if err != nil {
		t.Fatalf("ReadHost: %v", err)
	}
	_, ws, _, err := rig.svc.CreateWorkspace(t.Context(), gridstore.CreateWorkspaceReq{
		ExpectedRev: host.Rev,
		Slug:        slug,
		Name:        slug,
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatalf("CreateWorkspace %s: %v", slug, err)
	}
	return ws
}

type spawnedWSTerm struct {
	wsID        string
	tabID       string
	sfcID       string
	resID       string
	terminalID  uint64
	incarnation uint64
}

func (rig *gridTestRig) createTerminal(t *testing.T, wsID string, cols, rows uint16, argv ...string) spawnedWSTerm {
	t.Helper()
	rig.requireGmuxd(t)
	ws, err := rig.store.ReadWorkspace(wsID)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	if len(argv) == 0 {
		argv = []string{"/bin/sh"}
	}
	ws, tab, _, err := rig.svc.CreateTab(t.Context(), wsID, gridstore.CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "term",
		Surface: &gridstore.SurfaceSpec{
			Kind: gridstore.SurfaceTerminal,
			Terminal: &gridstore.TerminalSpawnSpec{
				Cwd:  t.TempDir(),
				Argv: argv,
				Cols: cols,
				Rows: rows,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	sfcID := gridstore.DFSSurfaces(tab.Layout)[0]
	resID := ws.Surfaces[sfcID].ResourceID
	tr := ws.Resources[resID].Terminal
	return spawnedWSTerm{
		wsID:        ws.ID,
		tabID:       tab.ID,
		sfcID:       sfcID,
		resID:       resID,
		terminalID:  tr.TerminalID,
		incarnation: tr.LastIncarnation,
	}
}

func (rig *gridTestRig) dialExisting(t *testing.T) *gmux.Client {
	t.Helper()
	c, err := rig.muxMgr.DialExisting(t.Context())
	if err != nil {
		t.Fatalf("DialExisting: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

type wsMsg struct {
	text       string
	binStream  uint32
	binKind    byte
	binReqID   uint32
	binPayload []byte
	isBinary   bool
}

type gridWSClient struct {
	conn   *websocket.Conn
	mu     sync.Mutex
	msgs   []wsMsg
	closed chan struct{}
	err    error
}

func dialGridWS(t *testing.T, baseURL string, extraHeaders http.Header) (*gridWSClient, *http.Response, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/ws/grid/terminals"
	hdr := http.Header{}
	hdr.Set("Origin", baseURL)
	for k, v := range extraHeaders {
		hdr[k] = v
	}
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		return nil, resp, err
	}
	gc := &gridWSClient{
		conn:   conn,
		closed: make(chan struct{}),
	}
	t.Cleanup(func() { gc.close() })
	go gc.readLoop()
	return gc, resp, nil
}

func (gc *gridWSClient) readLoop() {
	defer close(gc.closed)
	for {
		mt, raw, err := gc.conn.ReadMessage()
		if err != nil {
			gc.mu.Lock()
			gc.err = err
			gc.mu.Unlock()
			return
		}
		var m wsMsg
		if mt == websocket.TextMessage {
			m.text = string(raw)
		} else {
			m.isBinary = true
			if len(raw) >= 5 {
				m.binStream = binary.BigEndian.Uint32(raw[0:4])
				m.binKind = raw[4]
				if m.binKind == gridBinKindScrollback && len(raw) >= 9 {
					m.binReqID = binary.BigEndian.Uint32(raw[5:9])
					m.binPayload = raw[9:]
				} else {
					m.binPayload = raw[5:]
				}
			}
		}
		gc.mu.Lock()
		gc.msgs = append(gc.msgs, m)
		gc.mu.Unlock()
	}
}

func (gc *gridWSClient) sendJSON(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if err := gc.conn.WriteMessage(websocket.TextMessage, b); err != nil {
		t.Fatalf("ws WriteMessage: %v", err)
	}
}

func (gc *gridWSClient) close() {
	_ = gc.conn.Close()
	<-gc.closed
}

func (gc *gridWSClient) waitFor(t *testing.T, timeout time.Duration, desc string, pred func([]wsMsg) bool) []wsMsg {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		gc.mu.Lock()
		snap := append([]wsMsg(nil), gc.msgs...)
		gc.mu.Unlock()
		if pred(snap) {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	gc.mu.Lock()
	snap := append([]wsMsg(nil), gc.msgs...)
	gc.mu.Unlock()
	t.Fatalf("timed out waiting for %s (received %d msgs)", desc, len(snap))
	return nil
}

func decodeGridText(t *testing.T, payload []byte, kind byte) (uint16, uint16, []string) {
	t.Helper()
	op := gmux.OpcodeGridSnapshot
	if kind == gridBinKindUpdate {
		op = gmux.OpcodeGridUpdate
	}
	msg, err := gmux.DecodeMessage(op, payload)
	if err != nil {
		t.Fatalf("DecodeMessage(%s): %v", op, err)
	}
	switch m := msg.(type) {
	case gmux.GridSnapshotMsg:
		if m.Ref.TerminalID != 0 || m.Ref.Incarnation == 0 {
			t.Fatalf("expected scrubbed TerminalRef (terminal_id=0, stream-local gen>0), got %+v", m.Ref)
		}
		lines := make([]string, len(m.RowsData))
		for i, r := range m.RowsData {
			lines[i] = testRowString(r)
		}
		return m.Cols, m.Rows, lines
	case gmux.GridUpdateMsg:
		if m.Ref.TerminalID != 0 || m.Ref.Incarnation == 0 {
			t.Fatalf("expected scrubbed TerminalRef (terminal_id=0, stream-local gen>0), got %+v", m.Ref)
		}
		lines := make([]string, len(m.DirtyRows))
		for i, dr := range m.DirtyRows {
			lines[i] = testRowString(dr.Row)
		}
		return m.Cols, m.Rows, lines
	default:
		t.Fatalf("unexpected msg type %T", msg)
		return 0, 0, nil
	}
}

func testRowString(row gmux.GridRow) string {
	var sb strings.Builder
	for _, c := range row.Cells {
		switch c.Content.Kind {
		case gmux.CellContentEmpty:
			sb.WriteByte(' ')
		case gmux.CellContentASCII, gmux.CellContentRune:
			sb.WriteRune(c.Content.Char)
		case gmux.CellContentGrapheme:
			sb.WriteString(c.Content.Grapheme)
		}
	}
	return sb.String()
}

func gridMessagesContain(msgs []wsMsg, streamID uint32, needle string, t *testing.T) bool {
	for _, m := range msgs {
		if !m.isBinary || m.binStream != streamID || (m.binKind != gridBinKindSnapshot && m.binKind != gridBinKindUpdate) {
			continue
		}
		_, _, lines := decodeGridText(t, m.binPayload, m.binKind)
		for _, line := range lines {
			if strings.Contains(line, needle) {
				return true
			}
		}
	}
	return false
}

func hasJSONField(m wsMsg, key, want string) bool {
	if m.isBinary {
		return false
	}
	var obj map[string]any
	if json.Unmarshal([]byte(m.text), &obj) != nil {
		return false
	}
	got, _ := obj[key].(string)
	return got == want
}

func assertNoWSLeakage(t *testing.T, msgs []wsMsg) {
	t.Helper()
	for _, m := range msgs {
		if m.isBinary {
			if len(m.binPayload) >= 16 {
				tid := binary.LittleEndian.Uint64(m.binPayload[0:8])
				if tid != 0 {
					t.Fatalf("binary frame leaked non-zero terminal_id=%d", tid)
				}
			}
			continue
		}
		for _, forbidden := range []string{"mux_id", "muxId", "terminal_id", "terminalId", "last_incarnation", "incarnation"} {
			if strings.Contains(m.text, forbidden) {
				t.Fatalf("WS text frame leaked %q: %s", forbidden, m.text)
			}
		}
	}
}

func TestGridWS_OriginPolicy(t *testing.T) {
	rig := newGridTestRig(t)
	router, _ := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	// Cross-site Sec-Fetch-Site must fail before upgrade.
	hdr := http.Header{}
	hdr.Set("Origin", "https://evil.example")
	hdr.Set("Sec-Fetch-Site", "cross-site")
	_, resp, err := dialGridWS(t, ts.URL, hdr)
	if err == nil {
		t.Fatalf("expected cross-site WS upgrade to be rejected")
	}
	if resp != nil && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden, got %d", resp.StatusCode)
	}

	// Same-origin upgrade succeeds.
	gc, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("expected same-origin WS upgrade to succeed: %v", err)
	}
	gc.sendJSON(t, map[string]any{"op": "ping", "ts": 123})
	gc.waitFor(t, 2*time.Second, "pong", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "pong") {
				return true
			}
		}
		return false
	})
}

func TestGridWS_CrossStreamIsolationAndInvalidTarget(t *testing.T) {
	rig := newGridTestRig(t)
	wsA := rig.createWorkspace(t, "ws-a")
	wsB := rig.createWorkspace(t, "ws-b")

	t1 := rig.createTerminal(t, wsA.ID, 80, 24)
	t2 := rig.createTerminal(t, wsA.ID, 80, 24)
	t3 := rig.createTerminal(t, wsB.ID, 80, 24)

	router, _ := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	gc, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS: %v", err)
	}

	// Invalid / legacy / numeric targets emit stream-level error and leave socket alive.
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 98, "muxId": "ws_legacy", "terminalId": 1})
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 99, "target": "1"})
	gc.waitFor(t, 2*time.Second, "errors on legacy/numeric target", func(msgs []wsMsg) bool {
		cnt := 0
		for _, m := range msgs {
			if hasJSONField(m, "op", "error") && hasJSONField(m, "code", "InvalidArgument") {
				cnt++
			}
		}
		return cnt >= 2
	})

	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": t1.sfcID})
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 2, "target": t2.sfcID})
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 3, "target": t3.tabID})
	gc.sendJSON(t, map[string]any{"op": "focus", "id": 1})

	gc.waitFor(t, 3*time.Second, "all 3 initial snapshots", func(msgs []wsMsg) bool {
		seen := map[uint32]bool{}
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindSnapshot {
				seen[m.binStream] = true
			}
		}
		return seen[1] && seen[2] && seen[3]
	})

	gc.sendJSON(t, map[string]any{"op": "inputText", "id": 1, "text": "echo STREAM_ONE_TOKEN\n"})
	gc.sendJSON(t, map[string]any{"op": "inputText", "id": 3, "text": "echo STREAM_THREE_TOKEN\n"})

	msgs := gc.waitFor(t, 3*time.Second, "isolated stream outputs", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 1, "STREAM_ONE_TOKEN", t) &&
			gridMessagesContain(msgs, 3, "STREAM_THREE_TOKEN", t)
	})
	assertNoWSLeakage(t, msgs)

	if gridMessagesContain(msgs, 1, "STREAM_THREE_TOKEN", t) {
		t.Fatalf("cross-stream bleed: stream 1 received STREAM_THREE_TOKEN")
	}
	if gridMessagesContain(msgs, 2, "STREAM_ONE_TOKEN", t) {
		t.Fatalf("cross-stream bleed: stream 2 received STREAM_ONE_TOKEN")
	}
}

func TestGridWS_FocusedStreamResponsiveUnderSiblingFlood(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-flood")
	focusTerm := rig.createTerminal(t, ws.ID, 80, 24)
	floodTerm := rig.createTerminal(t, ws.ID, 80, 24)

	router, _ := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	gc, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS: %v", err)
	}

	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": focusTerm.sfcID, "priority": "high"})
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 2, "target": floodTerm.sfcID, "priority": "high"})
	gc.sendJSON(t, map[string]any{"op": "focus", "id": 1})

	gc.waitFor(t, 3*time.Second, "both snapshots", func(msgs []wsMsg) bool {
		var s1, s2 bool
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindSnapshot {
				if m.binStream == 1 {
					s1 = true
				}
				if m.binStream == 2 {
					s2 = true
				}
			}
		}
		return s1 && s2
	})

	// Start a continuous high-rate sibling flood on stream 2.
	gc.sendJSON(t, map[string]any{
		"op":   "inputText",
		"id":   2,
		"text": "i=1; while [ $i -le 1500 ]; do printf 'SIBLING_FLOOD_%04d_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX\\n' \"$i\"; i=$((i+1)); done; echo FLOOD_END\n",
	})

	gc.waitFor(t, 3*time.Second, "active sibling flood updates", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 2, "SIBLING_FLOOD_", t)
	})

	start := time.Now()
	gc.sendJSON(t, map[string]any{
		"op":   "inputText",
		"id":   1,
		"text": "echo FOCUSED_UNDER_FLOOD_OK\n",
	})
	gc.waitFor(t, 1500*time.Millisecond, "focused stream echo during sibling flood", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 1, "FOCUSED_UNDER_FLOOD_OK", t)
	})
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("focused stream echo took too long under flood: %v", elapsed)
	}

	gc.waitFor(t, 5*time.Second, "sibling flood completion", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 2, "FLOOD_END", t)
	})
}

func TestGridWS_SchedulerFocusPriorityAndCoalesce(t *testing.T) {
	hc := &gridWSConn{
		clientID: "test-sched",
		schedCfg: GmuxSchedConfig{
			ControlQueueDepth: 16,
			VisualQueueDepth:  4,
			ConnByteCap:       2048,
			WriteWait:         time.Second,
		},
		wake:            make(chan struct{}, 1),
		done:            make(chan struct{}),
		streams:         make(map[uint32]*gridStream),
		focusedStreamID: 1,
	}
	dummyEntry := &muxClientEntry{}
	st1 := &gridStream{id: 1, targetID: "sfc_1", muxEntry: dummyEntry, terminalID: 1, incarnation: 1, clientGen: 1}
	st2 := &gridStream{id: 2, targetID: "sfc_2", muxEntry: dummyEntry, terminalID: 2, incarnation: 1, clientGen: 1}
	hc.streams[1] = st1
	hc.streams[2] = st2
	hc.streamOrder = []uint32{2, 1}

	hc.enqueueVisual(st2, true, 0, 1, encodeGridBinaryFrame(2, gridBinKindSnapshot, 1, make([]byte, 95)))
	hc.enqueueVisual(st2, false, 1, 2, encodeGridBinaryFrame(2, gridBinKindUpdate, 1, make([]byte, 95)))
	hc.enqueueVisual(st1, true, 0, 1, encodeGridBinaryFrame(1, gridBinKindSnapshot, 1, make([]byte, 95)))
	hc.enqueueControl(gridOutFrame{isText: true, payload: []byte(`{"op":"pong"}`)})

	f1, ok := hc.nextOutFrame()
	if !ok || !f1.isText {
		t.Fatalf("expected control frame first, got (%+v, %v)", f1, ok)
	}
	f2, ok := hc.nextOutFrame()
	if !ok || f2.isText || binary.BigEndian.Uint32(f2.payload[:4]) != 1 {
		t.Fatalf("expected focused stream 1 second, got (%+v, %v)", f2, ok)
	}
	f3, ok := hc.nextOutFrame()
	if !ok || f3.isText || binary.BigEndian.Uint32(f3.payload[:4]) != 2 {
		t.Fatalf("expected background stream 2 third, got (%+v, %v)", f3, ok)
	}
	f4, ok := hc.nextOutFrame()
	if !ok || f4.isText || binary.BigEndian.Uint32(f4.payload[:4]) != 2 {
		t.Fatalf("expected remaining stream 2 update fourth, got (%+v, %v)", f4, ok)
	}

	hc.enqueueVisual(st1, true, 0, 10, encodeGridBinaryFrame(1, gridBinKindSnapshot, 1, make([]byte, 100)))
	for seq := uint64(11); seq <= 15; seq++ {
		hc.enqueueVisual(st1, false, seq-1, seq, encodeGridBinaryFrame(1, gridBinKindUpdate, 1, make([]byte, 100)))
	}
	hc.schedMu.Lock()
	if len(st1.visualQueue) > hc.schedCfg.VisualQueueDepth {
		hc.schedMu.Unlock()
		t.Fatalf("visualQueue exceeded depth %d: %d", hc.schedCfg.VisualQueueDepth, len(st1.visualQueue))
	}
	if !st1.needsResync {
		hc.schedMu.Unlock()
		t.Fatalf("expected needsResync after visual queue overflow")
	}
	if hc.queuedVisualBytes > hc.schedCfg.ConnByteCap {
		hc.schedMu.Unlock()
		t.Fatalf("queuedVisualBytes %d exceeded cap %d", hc.queuedVisualBytes, hc.schedCfg.ConnByteCap)
	}
	hc.schedMu.Unlock()

	hc.enqueueVisual(st1, true, 0, 20, encodeGridBinaryFrame(1, gridBinKindSnapshot, 1, make([]byte, 100)))
	hc.schedMu.Lock()
	if st1.needsResync || len(st1.visualQueue) != 1 {
		hc.schedMu.Unlock()
		t.Fatalf("expected snapshot to clear needsResync and supersede queue (needsResync=%v, len=%d)", st1.needsResync, len(st1.visualQueue))
	}
	hc.schedMu.Unlock()
}

func TestGridWS_ReconnectAndResync(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-reconnect")
	term := rig.createTerminal(t, ws.ID, 80, 24)

	router, _ := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	gc1, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS 1: %v", err)
	}
	gc1.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID})
	gc1.waitFor(t, 2*time.Second, "initial snapshot", func(msgs []wsMsg) bool {
		return len(msgs) >= 2
	})

	gc1.sendJSON(t, map[string]any{
		"op":   "inputText",
		"id":   1,
		"text": "printf 'RECONNECT_PERSIST\\007\\n'\n",
	})
	gc1.waitFor(t, 3*time.Second, "bell event and grid text", func(msgs []wsMsg) bool {
		var gotBell bool
		for _, m := range msgs {
			if hasJSONField(m, "op", "terminalEvent") && strings.Contains(m.text, `"bell"`) {
				gotBell = true
			}
		}
		return gotBell && gridMessagesContain(msgs, 1, "RECONNECT_PERSIST", t)
	})
	gc1.close()

	gc2, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS 2: %v", err)
	}
	gc2.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID})
	msgs2 := gc2.waitFor(t, 3*time.Second, "reconnect snapshot", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 1, "RECONNECT_PERSIST", t)
	})
	assertNoWSLeakage(t, msgs2)
	for _, m := range msgs2 {
		if hasJSONField(m, "op", "terminalEvent") && strings.Contains(m.text, `"bell"`) {
			t.Fatalf("reconnect replayed prior one-shot bell event: %s", m.text)
		}
	}

	snapCountBefore := 0
	for _, m := range msgs2 {
		if m.isBinary && m.binKind == gridBinKindSnapshot {
			snapCountBefore++
		}
	}
	gc2.sendJSON(t, map[string]any{"op": "resync", "id": 1, "lastSeenSeq": 1})
	msgsAfterResync := gc2.waitFor(t, 2*time.Second, "resync snapshot", func(msgs []wsMsg) bool {
		snaps := 0
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindSnapshot {
				snaps++
			}
		}
		return snaps > snapCountBefore
	})
	for _, m := range msgsAfterResync {
		if hasJSONField(m, "op", "terminalEvent") && strings.Contains(m.text, `"bell"`) {
			t.Fatalf("resync replayed prior one-shot bell event: %s", m.text)
		}
	}
}

func TestGridWS_OwnerObserverTakeoverResizeAndStaleIncarnation(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-owner")
	term := rig.createTerminal(t, ws.ID, 80, 24, "/bin/sh", "-c", "cat")
	c := rig.dialExisting(t)

	router, srv := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	gcA, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS A: %v", err)
	}
	gcB, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS B: %v", err)
	}

	gcA.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID, "priority": "high"})
	gcA.waitFor(t, 2*time.Second, "A subscribed as owner", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "subscribed") && strings.Contains(m.text, `"isOwner":true`) {
				return true
			}
		}
		return false
	})

	gcB.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID, "priority": "high"})
	gcB.waitFor(t, 2*time.Second, "B subscribed as observer", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "subscribed") && strings.Contains(m.text, `"isOwner":false`) {
				return true
			}
		}
		return false
	})

	// Verify viewer accounting reflects 1 owner + 1 observer keyed by public sfcID.
	viewers := srv.GmuxViewers().ViewersFor(term.sfcID)
	if len(viewers) != 2 {
		t.Fatalf("expected 2 viewers, got %d", len(viewers))
	}

	// Observer B input & resize rejected with ReadOnly, socket stays open.
	gcB.sendJSON(t, map[string]any{"op": "inputText", "id": 1, "text": "BLOCKED_OBSERVER\n"})
	gcB.sendJSON(t, map[string]any{"op": "resize", "id": 1, "cols": 90, "rows": 25})
	gcB.waitFor(t, 2*time.Second, "ReadOnly errors for observer B", func(msgs []wsMsg) bool {
		roCount := 0
		for _, m := range msgs {
			if hasJSONField(m, "op", "error") && hasJSONField(m, "code", "ReadOnly") {
				roCount++
			}
		}
		return roCount >= 2
	})

	// Owner A resizes -> both A and B receive atomic 105x32 snapshot.
	gcA.sendJSON(t, map[string]any{"op": "resize", "id": 1, "cols": 105, "rows": 32})
	checkResize := func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindSnapshot {
				cols, rows, _ := decodeGridText(t, m.binPayload, gridBinKindSnapshot)
				if cols == 105 && rows == 32 {
					return true
				}
			}
		}
		return false
	}
	gcA.waitFor(t, 2*time.Second, "A resized snapshot", checkResize)
	gcB.waitFor(t, 2*time.Second, "B resized snapshot", checkResize)

	// B unsubscribes and re-subscribes with takeOwnership: true.
	gcB.sendJSON(t, map[string]any{"op": "unsubscribe", "id": 1})
	gcB.waitFor(t, 2*time.Second, "B unsubscribed", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "unsubscribed") {
				return true
			}
		}
		return false
	})
	gcB.sendJSON(t, map[string]any{"op": "subscribe", "id": 2, "target": term.sfcID, "priority": "high", "takeOwnership": true})
	gcB.waitFor(t, 2*time.Second, "B took ownership", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "subscribed") && strings.Contains(m.text, `"id":2`) && strings.Contains(m.text, `"isOwner":true`) {
				return true
			}
		}
		return false
	})
	gcA.waitFor(t, 2*time.Second, "A demoted ownershipChanged event", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "terminalEvent") && strings.Contains(m.text, `"ownershipChanged"`) && strings.Contains(m.text, `"isOwner":false`) {
				return true
			}
		}
		return false
	})

	// Respawn terminal externally -> server-side pinned incarnation triggers IncarnationMismatch without leaking numeric IDs.
	if _, err := c.RespawnTerminal(t.Context(), gmux.TerminalRespawnMsg{
		Ref:  gmux.TerminalRef{TerminalID: term.terminalID, Incarnation: term.incarnation},
		Argv: []string{"/bin/sh", "-c", "cat"},
	}); err != nil {
		t.Fatalf("RespawnTerminal: %v", err)
	}
	gcB.sendJSON(t, map[string]any{"op": "inputText", "id": 2, "text": "STALE_AFTER_RESPAWN\n"})
	gcB.sendJSON(t, map[string]any{"op": "resize", "id": 2, "cols": 80, "rows": 24})
	msgsB := gcB.waitFor(t, 2*time.Second, "IncarnationMismatch errors", func(msgs []wsMsg) bool {
		cnt := 0
		for _, m := range msgs {
			if hasJSONField(m, "op", "error") && hasJSONField(m, "code", "IncarnationMismatch") {
				cnt++
			}
		}
		return cnt >= 2
	})
	assertNoWSLeakage(t, msgsB)

	if gridMessagesContain(msgsB, 2, "STALE_AFTER_RESPAWN", t) {
		t.Fatalf("stale input leaked into respawned incarnation")
	}
}

func TestGridWS_ScrollbackAndOrderedEvents(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-sb")
	term := rig.createTerminal(t, ws.ID, 80, 10)

	router, _ := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	gc, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dialGridWS: %v", err)
	}
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 5, "target": term.sfcID})
	gc.waitFor(t, 2*time.Second, "subscribed + snapshot", func(msgs []wsMsg) bool {
		var sub, snap bool
		for _, m := range msgs {
			if hasJSONField(m, "op", "subscribed") {
				sub = true
			}
			if m.isBinary && m.binKind == gridBinKindSnapshot {
				snap = true
			}
		}
		return sub && snap
	})

	script := `i=1; while [ "$i" -le 35 ]; do printf "WS_SB_%02d\r\n" "$i"; i=$((i+1)); done; ` +
		`printf '\007\033]9;4;1;80\007\033]52;c;dGVzdA==\007'` + "\n"
	gc.sendJSON(t, map[string]any{"op": "inputText", "id": 5, "text": script})

	msgs := gc.waitFor(t, 4*time.Second, "ordered events and scrollback output", func(msgs []wsMsg) bool {
		var bell, prog, clip bool
		for _, m := range msgs {
			if hasJSONField(m, "op", "terminalEvent") {
				if strings.Contains(m.text, `"bell"`) {
					bell = true
				}
				if strings.Contains(m.text, `"progress"`) {
					prog = true
				}
				if strings.Contains(m.text, `"clipboardSet"`) {
					clip = true
				}
			}
		}
		return bell && prog && clip && gridMessagesContain(msgs, 5, "WS_SB_35", t)
	})
	assertNoWSLeakage(t, msgs)

	// Verify strictly monotonic eventSeq.
	var prevSeq uint64
	for _, m := range msgs {
		if hasJSONField(m, "op", "terminalEvent") {
			var ev terminalEventOut
			if err := json.Unmarshal([]byte(m.text), &ev); err != nil {
				t.Fatalf("unmarshal terminalEvent: %v", err)
			}
			if ev.EventSeq <= prevSeq {
				t.Fatalf("non-monotonic eventSeq: %d after %d", ev.EventSeq, prevSeq)
			}
			prevSeq = ev.EventSeq
		}
	}

	// ScrollbackGet with reqId correlation across offsetFromBottom, beforeLineId, and fromLineId.
	gc.sendJSON(t, map[string]any{
		"op":     "scrollbackGet",
		"id":     5,
		"reqId":  77,
		"anchor": map[string]any{"kind": "offsetFromBottom", "offset": 0},
		"limit":  10,
	})
	sbMsgs := gc.waitFor(t, 2*time.Second, "SCROLLBACK_PAGE reqId 77", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindScrollback && m.binStream == 5 && m.binReqID == 77 {
				return true
			}
		}
		return false
	})
	assertNoWSLeakage(t, sbMsgs)

	var page1 gmux.ScrollbackPageMsg
	for _, m := range sbMsgs {
		if m.isBinary && m.binKind == gridBinKindScrollback && m.binReqID == 77 {
			decoded, err := gmux.DecodeMessage(gmux.OpcodeScrollbackPage, m.binPayload)
			if err != nil {
				t.Fatalf("DecodeMessage(ScrollbackPage): %v", err)
			}
			page1 = decoded.(gmux.ScrollbackPageMsg)
			if page1.Ref.TerminalID != 0 {
				t.Fatalf("scrollback TerminalRef leaked terminal_id=%d", page1.Ref.TerminalID)
			}
			if len(page1.Rows) == 0 {
				t.Fatalf("expected non-empty scrollback rows")
			}
		}
	}

	gc.sendJSON(t, map[string]any{
		"op":     "scrollbackGet",
		"id":     5,
		"reqId":  78,
		"anchor": map[string]any{"kind": "beforeLineId", "lineId": page1.FirstLineID},
		"limit":  10,
	})
	sbOlderMsgs := gc.waitFor(t, 2*time.Second, "SCROLLBACK_PAGE reqId 78 (beforeLineId)", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindScrollback && m.binStream == 5 && m.binReqID == 78 {
				return true
			}
		}
		return false
	})
	var pageOlder gmux.ScrollbackPageMsg
	for _, m := range sbOlderMsgs {
		if m.isBinary && m.binKind == gridBinKindScrollback && m.binReqID == 78 {
			decoded, err := gmux.DecodeMessage(gmux.OpcodeScrollbackPage, m.binPayload)
			if err != nil {
				t.Fatalf("DecodeMessage(beforeLineId): %v", err)
			}
			pageOlder = decoded.(gmux.ScrollbackPageMsg)
			if len(pageOlder.Rows) == 0 || pageOlder.FirstLineID >= page1.FirstLineID {
				t.Fatalf("invalid beforeLineId page: first=%d vs page1=%d", pageOlder.FirstLineID, page1.FirstLineID)
			}
		}
	}

	gc.sendJSON(t, map[string]any{
		"op":     "scrollbackGet",
		"id":     5,
		"reqId":  79,
		"anchor": map[string]any{"kind": "fromLineId", "lineId": pageOlder.FirstLineID},
		"limit":  5,
	})
	sbFromMsgs := gc.waitFor(t, 2*time.Second, "SCROLLBACK_PAGE reqId 79 (fromLineId)", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindScrollback && m.binStream == 5 && m.binReqID == 79 {
				return true
			}
		}
		return false
	})
	for _, m := range sbFromMsgs {
		if m.isBinary && m.binKind == gridBinKindScrollback && m.binReqID == 79 {
			decoded, err := gmux.DecodeMessage(gmux.OpcodeScrollbackPage, m.binPayload)
			if err != nil {
				t.Fatalf("DecodeMessage(fromLineId): %v", err)
			}
			pageFrom := decoded.(gmux.ScrollbackPageMsg)
			if len(pageFrom.Rows) == 0 || pageFrom.FirstLineID != pageOlder.FirstLineID {
				t.Fatalf("fromLineId first=%d, want %d", pageFrom.FirstLineID, pageOlder.FirstLineID)
			}
		}
	}

	// ScrollbackGet validation failure preserves caller reqId in JSON error frame.
	gc.sendJSON(t, map[string]any{
		"op":    "scrollbackGet",
		"id":    5,
		"reqId": 80,
		"limit": 10,
	})
	gc.waitFor(t, 2*time.Second, "scrollbackGet validation error preserves reqId 80", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "error") && hasJSONField(m, "code", "InvalidArgument") && strings.Contains(m.text, `"reqId":80`) {
				return true
			}
		}
		return false
	})

	// Verify inputRaw & inputPaste base64 paths work without error.
	gc.sendJSON(t, map[string]any{
		"op":       "inputPaste",
		"id":       5,
		"data":     base64.StdEncoding.EncodeToString([]byte("PASTED")),
		"encoding": "base64",
	})
	gc.sendJSON(t, map[string]any{
		"op":         "inputRaw",
		"id":         5,
		"dataBase64": base64.StdEncoding.EncodeToString([]byte("echo RAW_OK\n")),
	})
	gc.waitFor(t, 2*time.Second, "RAW_OK output", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 5, "RAW_OK", t)
	})
}

func TestGridWS_SlowClientBoundsAndHealthySibling(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-slow")
	pad := strings.Repeat("A", 180)
	floodTerm := rig.createTerminal(t, ws.ID, 200, 80, "/bin/sh", "-c", `i=0; while :; do printf "FLOOD_%06d_`+pad+`\nFLOOD_%06d_`+pad+`\nFLOOD_%06d_`+pad+`\nFLOOD_%06d_`+pad+`\n" $i $((i+1)) $((i+2)) $((i+3)); i=$((i+4)); done`)
	healthyTerm := rig.createTerminal(t, ws.ID, 80, 24)

	router, srv := rig.newServer(t)
	srv.SetGmuxSchedConfig(GmuxSchedConfig{
		ControlQueueDepth: 32,
		VisualQueueDepth:  4,
		ConnByteCap:       8 * 1024,
		WriteWait:         100 * time.Millisecond,
	})
	ts := httptest.NewServer(router)
	defer ts.Close()

	healthy, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dial healthy: %v", err)
	}
	healthy.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": floodTerm.sfcID})
	healthy.sendJSON(t, map[string]any{"op": "subscribe", "id": 2, "target": healthyTerm.sfcID})
	healthy.sendJSON(t, map[string]any{"op": "focus", "id": 2})
	healthy.waitFor(t, 2*time.Second, "healthy subscribed to both streams", func(msgs []wsMsg) bool {
		var s1, s2 bool
		for _, m := range msgs {
			if m.isBinary && m.binKind == gridBinKindSnapshot {
				if m.binStream == 1 {
					s1 = true
				}
				if m.binStream == 2 {
					s2 = true
				}
			}
		}
		return s1 && s2
	})

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/grid/terminals"
	hdr := http.Header{"Origin": []string{ts.URL}}
	stalledDialer := websocket.Dialer{
		NetDialContext: (&net.Dialer{
			Control: func(network, address string, rc syscall.RawConn) error {
				return rc.Control(func(fd uintptr) {
					_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4096)
				})
			},
		}).DialContext,
	}
	stalledConn, _, err := stalledDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial stalled: %v", err)
	}
	defer stalledConn.Close()
	subReq, _ := json.Marshal(map[string]any{"op": "subscribe", "id": 1, "target": floodTerm.sfcID, "priority": "high", "readOnly": true})
	if err := stalledConn.WriteMessage(websocket.TextMessage, subReq); err != nil {
		t.Fatalf("stalled write: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.GmuxViewers().ViewersFor(floodTerm.sfcID)) == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := len(srv.GmuxViewers().ViewersFor(floodTerm.sfcID)); got != 2 {
		t.Fatalf("expected 2 viewers, got %d", got)
	}

	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.GmuxViewers().ViewersFor(floodTerm.sfcID)) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got := len(srv.GmuxViewers().ViewersFor(floodTerm.sfcID)); got != 1 {
		t.Fatalf("expected server to drop stalled viewer leaving 1 healthy viewer, got %d", got)
	}

	healthy.sendJSON(t, map[string]any{
		"op":   "inputText",
		"id":   2,
		"text": "echo HEALTHY_DONE\n",
	})
	healthy.waitFor(t, 5*time.Second, "healthy sibling receives HEALTHY_DONE", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 2, "HEALTHY_DONE", t)
	})
	_ = stalledConn.Close()
}

func TestGridWS_GoDaemonRestartSurvival(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-survive")
	term := rig.createTerminal(t, ws.ID, 80, 24)
	daemonClient := rig.dialExisting(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	detailsBefore, err := daemonClient.DescribeTerminal(ctx, term.terminalID, nil)
	if err != nil || detailsBefore.ShellPID == nil {
		t.Fatalf("DescribeTerminal before: (%+v, %v)", detailsBefore, err)
	}
	shellPID := *detailsBefore.ShellPID

	// Go Server #1.
	router1, _ := rig.newServer(t)
	ts1 := httptest.NewServer(router1)

	gc1, _, err := dialGridWS(t, ts1.URL, nil)
	if err != nil {
		t.Fatalf("dial Server 1: %v", err)
	}
	gc1.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID})
	gc1.waitFor(t, 2*time.Second, "Server 1 snapshot", func(msgs []wsMsg) bool {
		return len(msgs) >= 2
	})
	gc1.sendJSON(t, map[string]any{"op": "inputText", "id": 1, "text": "echo BEFORE_GO_RESTART\n"})
	gc1.waitFor(t, 2*time.Second, "BEFORE_GO_RESTART output", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 1, "BEFORE_GO_RESTART", t)
	})

	// Simulate Go daemon restart: close WS + shut down Server #1 completely.
	gc1.close()
	ts1.Close()

	// Verify gmuxd terminal stayed alive with exact same TerminalRef and shell PID.
	detailsMid, err := daemonClient.DescribeTerminal(ctx, term.terminalID, nil)
	if err != nil || detailsMid.Info.Ref.TerminalID != term.terminalID || detailsMid.Info.Ref.Incarnation != term.incarnation ||
		detailsMid.ShellPID == nil || *detailsMid.ShellPID != shellPID {
		t.Fatalf("terminal did not survive Go Server #1 shutdown: %+v (err=%v, want pid=%d)", detailsMid, err, shellPID)
	}

	// Start brand-new Go Server #2 pointing at the same state.db + host gmuxd.
	router2, srv2 := rig.newServer(t)
	ts2 := httptest.NewServer(router2)
	defer ts2.Close()

	gc2, _, err := dialGridWS(t, ts2.URL, nil)
	if err != nil {
		t.Fatalf("dial Server 2: %v", err)
	}
	gc2.sendJSON(t, map[string]any{
		"op":     "subscribe",
		"id":     10,
		"target": term.sfcID,
	})
	gc2.waitFor(t, 3*time.Second, "Server 2 snapshot with BEFORE_GO_RESTART", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 10, "BEFORE_GO_RESTART", t)
	})
	gc2.sendJSON(t, map[string]any{"op": "inputText", "id": 10, "text": "echo AFTER_GO_RESTART\n"})
	msgs2 := gc2.waitFor(t, 3*time.Second, "AFTER_GO_RESTART output", func(msgs []wsMsg) bool {
		return gridMessagesContain(msgs, 10, "AFTER_GO_RESTART", t)
	})
	assertNoWSLeakage(t, msgs2)

	viewers2 := srv2.GmuxViewers().ViewersFor(term.sfcID)
	if len(viewers2) != 1 || !viewers2[0].IsOwner || viewers2[0].TargetID != term.sfcID {
		t.Fatalf("Server 2 viewer accounting mismatch: %+v", viewers2)
	}
}

func TestGridWS_ReadOnlySetPriorityInputsAndControlSaturation(t *testing.T) {
	rig := newGridTestRig(t)
	ws := rig.createWorkspace(t, "ws-extra")
	term := rig.createTerminal(t, ws.ID, 80, 24)

	router, srv := rig.newServer(t)
	ts := httptest.NewServer(router)
	defer ts.Close()

	gcRO, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dial gcRO: %v", err)
	}
	gcRO.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID, "readOnly": true})
	gcRO.waitFor(t, 2*time.Second, "ro subscribed", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "subscribed") && strings.Contains(m.text, `"isOwner":false`) {
				return true
			}
		}
		return false
	})
	gcRO.sendJSON(t, map[string]any{"op": "inputText", "id": 1, "text": "nope\n"})
	gcRO.sendJSON(t, map[string]any{"op": "resize", "id": 1, "cols": 90, "rows": 30})
	gcRO.waitFor(t, 2*time.Second, "ReadOnly errors on explicit readOnly sub", func(msgs []wsMsg) bool {
		cnt := 0
		for _, m := range msgs {
			if hasJSONField(m, "op", "error") && hasJSONField(m, "code", "ReadOnly") {
				cnt++
			}
		}
		return cnt >= 2
	})
	gcRO.close()

	gc, _, err := dialGridWS(t, ts.URL, nil)
	if err != nil {
		t.Fatalf("dial gc: %v", err)
	}
	gc.sendJSON(t, map[string]any{"op": "subscribe", "id": 1, "target": term.sfcID, "priority": "high"})
	gc.waitFor(t, 2*time.Second, "owner subscribed", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "subscribed") && strings.Contains(m.text, `"isOwner":true`) {
				return true
			}
		}
		return false
	})

	gc.sendJSON(t, map[string]any{"op": "setPriority", "id": 1, "priority": "normal", "maxFps": 30})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		vs := srv.GmuxViewers().ViewersFor(term.sfcID)
		if len(vs) == 1 && vs[0].Priority == gmux.PriorityNormal {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if vs := srv.GmuxViewers().ViewersFor(term.sfcID); len(vs) != 1 || vs[0].Priority != gmux.PriorityNormal {
		t.Fatalf("expected viewer priority updated to normal, got %+v", vs)
	}

	gc.sendJSON(t, map[string]any{"op": "setPriority", "id": 1, "priority": "high", "maxFps": 60})
	gc.waitFor(t, 2*time.Second, "ownership restored via setPriority high", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "terminalEvent") && strings.Contains(m.text, `"ownershipChanged"`) && strings.Contains(m.text, `"isOwner":true`) {
				return true
			}
		}
		return false
	})

	gc.sendJSON(t, map[string]any{"op": "inputMouse", "id": 1, "kind": "press", "button": "left", "col": 1, "row": 1, "modifiers": 0})
	gc.sendJSON(t, map[string]any{"op": "inputFocus", "id": 1, "focused": true})
	gc.sendJSON(t, map[string]any{"op": "inputKey", "id": 1, "key": "e", "modifiers": 0, "kind": "press"})
	gc.sendJSON(t, map[string]any{"op": "inputKey", "id": 1, "key": "x", "modifiers": 0, "kind": "press"})
	gc.sendJSON(t, map[string]any{"op": "inputKey", "id": 1, "key": "i", "modifiers": 0, "kind": "press"})
	gc.sendJSON(t, map[string]any{"op": "inputKey", "id": 1, "key": "t", "modifiers": 0, "kind": "press"})
	gc.sendJSON(t, map[string]any{"op": "inputKey", "id": 1, "key": "Enter", "modifiers": 0, "kind": "press"})

	msgs := gc.waitFor(t, 3*time.Second, "stateChanged exited after shell exit", func(msgs []wsMsg) bool {
		for _, m := range msgs {
			if hasJSONField(m, "op", "stateChanged") && hasJSONField(m, "state", "exited") {
				return true
			}
		}
		return false
	})
	assertNoWSLeakage(t, msgs)

	hc := &gridWSConn{
		clientID: "sat-test",
		schedCfg: GmuxSchedConfig{ControlQueueDepth: 2, VisualQueueDepth: 4, ConnByteCap: 1024, WriteWait: time.Second},
		wake:     make(chan struct{}, 1),
		done:     make(chan struct{}),
		streams:  make(map[uint32]*gridStream),
	}
	hc.enqueueControl(gridOutFrame{isText: true, payload: []byte("1")})
	hc.enqueueControl(gridOutFrame{isText: true, payload: []byte("2")})
	if hc.slowClose.Load() {
		t.Fatalf("slowClose should not trigger within depth")
	}
	hc.enqueueControl(gridOutFrame{isText: true, payload: []byte("3")})
	if !hc.slowClose.Load() {
		t.Fatalf("expected slowClose when control queue saturates")
	}
}
