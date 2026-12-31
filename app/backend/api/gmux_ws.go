package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"grid/internal/gmux"
	"grid/internal/gridpages"
)

var nextGridClientSeq atomic.Uint64

// gridControlIn is the union of all JSON text frames accepted on /ws/grid/terminals.
type gridControlIn struct {
	Op string `json:"op"`
	ID uint32 `json:"id"`

	// subscribe fields
	Target        string `json:"target"`
	Priority      string `json:"priority"`
	MaxFPS        uint16 `json:"maxFps"`
	ReadOnly      bool   `json:"readOnly"`
	TakeOwnership bool   `json:"takeOwnership"`
	IncludeEvents *bool  `json:"includeEvents"`

	// resync
	LastSeenSeq uint64 `json:"lastSeenSeq"`

	// inputText
	Text string `json:"text"`

	// inputKey
	Key       string `json:"key"`
	Modifiers uint8  `json:"modifiers"`
	Kind      string `json:"kind"`

	// inputPaste
	Data     string `json:"data"`
	Encoding string `json:"encoding"`

	// inputRaw
	DataBase64 string `json:"dataBase64"`

	// inputMouse
	Button string `json:"button"`
	Col    uint16 `json:"col"`
	Row    uint16 `json:"row"`

	// inputFocus
	Focused bool `json:"focused"`

	// resize
	Cols         uint16 `json:"cols"`
	Rows         uint16 `json:"rows"`
	CellWidthPx  uint16 `json:"cellWidthPx"`
	CellHeightPx uint16 `json:"cellHeightPx"`

	// scrollbackGet
	ReqID  uint32              `json:"reqId"`
	Anchor *scrollbackAnchorIn `json:"anchor"`
	Limit  uint16              `json:"limit"`

	// ping
	Ts int64 `json:"ts"`
}

type scrollbackAnchorIn struct {
	Kind   string `json:"kind"`
	Offset uint32 `json:"offset"`
	LineID uint64 `json:"lineId"`
}

type subscribedOut struct {
	Op              string `json:"op"`
	ID              uint32 `json:"id"`
	Target          string `json:"target"`
	Priority        string `json:"priority"`
	EffectiveMaxFPS uint16 `json:"effectiveMaxFps"`
	IsOwner         bool   `json:"isOwner"`
}

type unsubscribedOut struct {
	Op     string `json:"op"`
	ID     uint32 `json:"id"`
	Code   int    `json:"code"`
	Reason string `json:"reason"`
}

type gridErrorOut struct {
	Op      string `json:"op"`
	ID      uint32 `json:"id"`
	ReqID   uint32 `json:"reqId,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type stateChangedOut struct {
	Op       string  `json:"op"`
	ID       uint32  `json:"id"`
	State    string  `json:"state"`
	ExitCode *int32  `json:"exitCode"`
	Signal   *uint32 `json:"signal"`
}

type terminalEventOut struct {
	Op       string            `json:"op"`
	ID       uint32            `json:"id"`
	EventSeq uint64            `json:"eventSeq"`
	Event    terminalEventBody `json:"event"`
}

type terminalEventBody struct {
	Type           string  `json:"type"`
	Target         string  `json:"target,omitempty"`
	DataBase64     string  `json:"dataBase64,omitempty"`
	State          string  `json:"state,omitempty"`
	Percent        *uint8  `json:"percent,omitempty"`
	HyperlinkID    uint32  `json:"hyperlinkId,omitempty"`
	URI            string  `json:"uri,omitempty"`
	IDParam        *string `json:"idParam,omitempty"`
	Focused        *bool   `json:"focused,omitempty"`
	Tracking       string  `json:"tracking,omitempty"`
	SGREncoding    *bool   `json:"sgrEncoding,omitempty"`
	OwnerConnected *bool   `json:"ownerConnected,omitempty"`
	IsOwner        *bool   `json:"isOwner,omitempty"`
}

type gridPongOut struct {
	Op string `json:"op"`
	Ts int64  `json:"ts"`
}

type deferredVisualMsg struct {
	isSnapshot bool
	baseSeq    uint64
	frameSeq   uint64
	binFrame   []byte
}

type muxClientEntry struct {
	client *gmux.Client
	byTerm map[uint64]*gridStream
}

type gridStream struct {
	id          uint32
	targetID    string // canonical public Tab ID (tab_<12>)
	muxEntry    *muxClientEntry
	terminalID  uint64 // private server-side gmuxd terminal ID
	incarnation uint64 // private server-side gmuxd incarnation pinned on Subscribe
	clientGen   uint64 // monotonic generation written into scrubbed binary TerminalRef
	readOnly    bool

	// Protected by hc.schedMu:
	pendingSub      bool
	deferredControl [][]byte
	deferredVisual  []deferredVisualMsg
	visualQueue     []visualQueueItem
	lastVisualSeq   uint64
	needsResync     bool
	resyncPending   bool
	resyncInFlight  bool
	closed          bool
}

type gridWSConn struct {
	s        *Server
	conn     *websocket.Conn
	clientID string
	peer     string
	device   string

	schedCfg GmuxSchedConfig
	wake     chan struct{}
	done     chan struct{}

	writeFrame func(f gridOutFrame) error
	writerDead atomic.Bool
	slowClose  atomic.Bool

	// Lock ordering: clientsMu -> schedMu (never acquire clientsMu while holding schedMu).
	clientsMu sync.Mutex
	muxClient *muxClientEntry

	schedMu           sync.Mutex
	closed            bool
	controlQueue      []gridOutFrame
	streams           map[uint32]*gridStream
	streamOrder       []uint32
	focusedStreamID   uint32
	rrCursor          int
	queuedVisualBytes int
}

// handleGridTerminalsWS upgrades an authenticated same-origin WebSocket to
// /ws/grid/terminals and multiplexes live host gmuxd terminal subscriptions.
func (s *Server) handleGridTerminalsWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("gmux ws upgrade failed", "err", err)
		return
	}
	defer conn.Close()

	clientID := fmt.Sprintf("gws-%d", nextGridClientSeq.Add(1))
	hc := &gridWSConn{
		s:        s,
		conn:     conn,
		clientID: clientID,
		peer:     s.resolvePeerName(r),
		device:   deviceClass(r.UserAgent()),
		schedCfg: s.gmuxSchedCfg.resolved(),
		wake:     make(chan struct{}, 1),
		done:     make(chan struct{}),
		streams:  make(map[uint32]*gridStream),
	}
	hc.writeFrame = hc.defaultWriteFrame

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		hc.runWriter()
	}()

	conn.SetReadLimit(gmuxReadLimit)
	conn.SetReadDeadline(time.Now().Add(gmuxLivenessTimeout))
	for {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() && !hc.writerDead.Load() {
				slog.Info("gmux ws: liveness deadline expired; tearing down",
					"clientId", hc.clientID, "peer", hc.peer, "device", hc.device)
			}
			break
		}
		conn.SetReadDeadline(time.Now().Add(gmuxLivenessTimeout))
		s.GmuxViewers().Touch(hc.clientID, time.Now())
		if hc.writerDead.Load() {
			conn.SetReadDeadline(time.Now().Add(gmuxCleanupWait))
		}
		if msgType != websocket.TextMessage {
			continue
		}
		var ctl gridControlIn
		if err := json.Unmarshal(raw, &ctl); err != nil {
			hc.emitError(0, 0, gmux.ErrorInvalidArgument.String(), "malformed JSON control frame")
			continue
		}
		hc.dispatchControl(ctl)
	}

	hc.teardown()
	<-writerDone
}

func (hc *gridWSConn) dispatchControl(ctl gridControlIn) {
	switch ctl.Op {
	case "subscribe":
		hc.handleSubscribe(ctl)
	case "unsubscribe":
		hc.handleUnsubscribe(ctl.ID)
	case "resync":
		hc.handleResync(ctl)
	case "setPriority":
		hc.handleSetPriority(ctl)
	case "focus":
		hc.handleFocus(ctl.ID)
	case "inputText":
		hc.handleInputText(ctl)
	case "inputKey":
		hc.handleInputKey(ctl)
	case "inputPaste":
		hc.handleInputPaste(ctl)
	case "inputRaw":
		hc.handleInputRaw(ctl)
	case "inputMouse":
		hc.handleInputMouse(ctl)
	case "inputFocus":
		hc.handleInputFocus(ctl)
	case "resize":
		hc.handleResize(ctl)
	case "scrollbackGet":
		hc.handleScrollbackGet(ctl)
	case "ping":
		b, _ := json.Marshal(gridPongOut{Op: "pong", Ts: ctl.Ts})
		hc.enqueueControl(gridOutFrame{isText: true, payload: b})
	default:
		hc.emitError(ctl.ID, ctl.ReqID, gmux.ErrorInvalidOpcode.String(), fmt.Sprintf("unknown op %q", ctl.Op))
	}
}

func (hc *gridWSConn) handleSubscribe(ctl gridControlIn) {
	if ctl.ID == 0 {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), "stream id must be non-zero")
		return
	}
	if ctl.Target == "" {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), "target is required")
		return
	}

	sv := hc.s.getGridService()
	if sv == nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInternal.String(), "grid store unavailable")
		return
	}
	resolveCtx, resolveCancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	binding, err := sv.ResolveTerminalTarget(resolveCtx, ctl.Target)
	resolveCancel()
	if err != nil {
		code := gmux.ErrorInvalidArgument.String()
		var nf *gridpages.NotFoundError
		if errors.As(err, &nf) || errors.Is(err, gridpages.ErrNotFound) || errors.Is(err, gridpages.ErrEngineUnavailable) {
			code = gmux.ErrorTerminalNotFound.String()
		}
		hc.emitError(ctl.ID, 0, code, err.Error())
		return
	}
	targetID := binding.TabID

	var prio gmux.Priority
	if ctl.Priority == "" {
		if ctl.ReadOnly {
			prio = gmux.PriorityNormal
		} else {
			prio = gmux.PriorityHigh
		}
	} else {
		parsed, err := gmux.ParsePriority(ctl.Priority)
		if err != nil {
			hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
			return
		}
		prio = parsed
	}

	includeEvents := true
	if ctl.IncludeEvents != nil {
		includeEvents = *ctl.IncludeEvents
	}

	flags := gmux.SubscribeRequestInitialSnapshot
	if includeEvents {
		flags |= gmux.SubscribeIncludeEvents
	}
	if ctl.ReadOnly {
		flags |= gmux.SubscribeReadOnly
	}
	if ctl.TakeOwnership {
		flags |= gmux.SubscribeTakeOwnership
	}

	// Ensure stream ID is unused.
	hc.schedMu.Lock()
	if hc.closed {
		hc.schedMu.Unlock()
		return
	}
	if _, exists := hc.streams[ctl.ID]; exists {
		hc.schedMu.Unlock()
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), fmt.Sprintf("stream id %d already subscribed", ctl.ID))
		return
	}
	hc.schedMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()

	entry, err := hc.getOrDialMuxClient(ctx)
	if err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
		return
	}

	st := &gridStream{
		id:          ctl.ID,
		targetID:    targetID,
		muxEntry:    entry,
		terminalID:  binding.TerminalID,
		incarnation: binding.LastIncarnation,
		clientGen:   1,
		readOnly:    ctl.ReadOnly,
		pendingSub:  true,
	}

	// Register placeholder under clientsMu -> schedMu before sending SUBSCRIBE
	// so any initial GRID_SNAPSHOT or event is buffered until `subscribed` is queued.
	hc.clientsMu.Lock()
	if hc.muxClient != entry {
		hc.clientsMu.Unlock()
		hc.emitError(ctl.ID, 0, gmux.ErrorInternal.String(), "mux connection closed during subscribe")
		return
	}
	if _, dup := entry.byTerm[binding.TerminalID]; dup {
		hc.clientsMu.Unlock()
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), fmt.Sprintf("already subscribed to target %s", targetID))
		return
	}
	entry.byTerm[binding.TerminalID] = st
	hc.schedMu.Lock()
	if hc.closed {
		delete(entry.byTerm, binding.TerminalID)
		hc.schedMu.Unlock()
		hc.clientsMu.Unlock()
		return
	}
	hc.streams[ctl.ID] = st
	hc.streamOrder = append(hc.streamOrder, ctl.ID)
	hc.schedMu.Unlock()
	hc.clientsMu.Unlock()

	var expInc *uint64
	if binding.LastIncarnation > 0 {
		incVal := binding.LastIncarnation
		expInc = &incVal
	}
	resp, err := entry.client.Subscribe(ctx, gmux.SubscribeMsg{
		TerminalID:  binding.TerminalID,
		Incarnation: expInc,
		Priority:    prio,
		MaxFPS:      ctl.MaxFPS,
		Flags:       flags,
	})
	if err != nil {
		hc.removeStreamOnFailedSubscribe(entry, st)
		hc.emitWireOrInternalError(ctl.ID, 0, err)
		return
	}

	isOwner := !ctl.ReadOnly && prio == gmux.PriorityHigh && resp.Priority == gmux.PriorityHigh
	subPayload, _ := json.Marshal(subscribedOut{
		Op:              "subscribed",
		ID:              ctl.ID,
		Target:          targetID,
		Priority:        resp.Priority.String(),
		EffectiveMaxFPS: resp.EffectiveMaxFPS,
		IsOwner:         isOwner,
	})

	hc.schedMu.Lock()
	if hc.closed || st.closed {
		hc.schedMu.Unlock()
		return
	}
	st.incarnation = resp.Ref.Incarnation
	st.pendingSub = false

	// Queue `subscribed` FIRST, then flush any buffered push frames in order.
	if len(hc.controlQueue) >= hc.schedCfg.ControlQueueDepth {
		hc.schedMu.Unlock()
		hc.triggerSlowClose("control queue saturated on subscribe")
		return
	}
	hc.controlQueue = append(hc.controlQueue, gridOutFrame{isText: true, payload: subPayload})

	for _, cPayload := range st.deferredControl {
		if len(hc.controlQueue) >= hc.schedCfg.ControlQueueDepth {
			hc.schedMu.Unlock()
			hc.triggerSlowClose("control queue saturated on subscribe flush")
			return
		}
		hc.controlQueue = append(hc.controlQueue, gridOutFrame{isText: true, payload: cPayload})
	}
	st.deferredControl = nil

	for _, dv := range st.deferredVisual {
		hc.enqueueVisualLocked(st, dv.isSnapshot, dv.baseSeq, dv.frameSeq, dv.binFrame)
	}
	st.deferredVisual = nil
	hc.schedMu.Unlock()
	hc.signalWake()

	now := time.Now()
	hc.s.GmuxViewers().Upsert(GmuxViewer{
		ClientID:     hc.clientID,
		TargetID:     targetID,
		IsOwner:      isOwner,
		Priority:     resp.Priority,
		Device:       hc.device,
		Peer:         hc.peer,
		ConnectedAt:  now,
		LastActiveAt: now,
	})
}

func (hc *gridWSConn) removeStreamOnFailedSubscribe(entry *muxClientEntry, st *gridStream) {
	var closeClient *gmux.Client
	hc.clientsMu.Lock()
	if hc.muxClient == entry {
		delete(entry.byTerm, st.terminalID)
		if len(entry.byTerm) == 0 {
			hc.muxClient = nil
			closeClient = entry.client
		}
	}
	hc.schedMu.Lock()
	st.closed = true
	st.deferredControl = nil
	st.deferredVisual = nil
	delete(hc.streams, st.id)
	hc.removeStreamOrderLocked(st.id)
	hc.schedMu.Unlock()
	hc.clientsMu.Unlock()

	if closeClient != nil {
		_ = closeClient.Close()
	}
}

func (hc *gridWSConn) getOrDialMuxClient(ctx context.Context) (*muxClientEntry, error) {
	hc.clientsMu.Lock()
	if hc.muxClient != nil {
		entry := hc.muxClient
		hc.clientsMu.Unlock()
		return entry, nil
	}
	hc.clientsMu.Unlock()

	sockPath, err := hc.s.getGmuxResolver().SocketPath()
	if err != nil {
		return nil, err
	}

	var entry *muxClientEntry
	entry = &muxClientEntry{
		byTerm: make(map[uint64]*gridStream),
	}

	client, err := gmux.Dial(ctx, sockPath, gmux.DialOptions{
		Capabilities: gmux.CapAllV1,
		ClientName:   fmt.Sprintf("hexokit-%s", hc.clientID),
		OnGridSnapshot: func(msg gmux.GridSnapshotMsg, rawPayload []byte) {
			hc.onMuxGridSnapshot(entry, msg, rawPayload)
		},
		OnGridUpdate: func(msg gmux.GridUpdateMsg, rawPayload []byte) {
			hc.onMuxGridUpdate(entry, msg, rawPayload)
		},
		OnTerminalEvent: func(msg gmux.TerminalEventMsg) {
			hc.onMuxTerminalEvent(entry, msg)
		},
		OnTerminalStateChanged: func(msg gmux.TerminalStateChangedMsg) {
			hc.onMuxStateChanged(entry, msg)
		},
		OnDisconnect: func(err error) {
			hc.onMuxDisconnect(entry, err)
		},
	})
	if err != nil {
		return nil, err
	}
	entry.client = client

	hc.clientsMu.Lock()
	hc.schedMu.Lock()
	wsClosed := hc.closed
	hc.schedMu.Unlock()
	if wsClosed {
		hc.clientsMu.Unlock()
		_ = client.Close()
		return nil, gmux.ErrClientClosed
	}
	if hc.muxClient != nil {
		existing := hc.muxClient
		hc.clientsMu.Unlock()
		_ = client.Close()
		return existing, nil
	}
	hc.muxClient = entry
	hc.clientsMu.Unlock()
	return entry, nil
}

func (hc *gridWSConn) lookupMuxStream(entry *muxClientEntry, terminalID uint64) *gridStream {
	hc.clientsMu.Lock()
	st := entry.byTerm[terminalID]
	hc.clientsMu.Unlock()
	return st
}

func (hc *gridWSConn) onMuxGridSnapshot(entry *muxClientEntry, msg gmux.GridSnapshotMsg, rawPayload []byte) {
	st := hc.lookupMuxStream(entry, msg.Ref.TerminalID)
	if st == nil {
		return
	}
	hc.schedMu.Lock()
	gen := st.clientGen
	hc.schedMu.Unlock()

	bin := encodeGridBinaryFrame(st.id, gridBinKindSnapshot, gen, rawPayload)
	hc.enqueueVisual(st, true, 0, msg.FrameSeq, bin)
}

func (hc *gridWSConn) onMuxGridUpdate(entry *muxClientEntry, msg gmux.GridUpdateMsg, rawPayload []byte) {
	st := hc.lookupMuxStream(entry, msg.Ref.TerminalID)
	if st == nil {
		return
	}
	hc.schedMu.Lock()
	gen := st.clientGen
	hc.schedMu.Unlock()

	bin := encodeGridBinaryFrame(st.id, gridBinKindUpdate, gen, rawPayload)
	hc.enqueueVisual(st, false, msg.BaseSeq, msg.FrameSeq, bin)
}

func (hc *gridWSConn) onMuxTerminalEvent(entry *muxClientEntry, msg gmux.TerminalEventMsg) {
	st := hc.lookupMuxStream(entry, msg.Ref.TerminalID)
	if st == nil {
		return
	}
	if msg.Event.Kind == gmux.TerminalEventOwnershipChanged {
		hc.s.GmuxViewers().UpdateOwner(hc.clientID, st.targetID, msg.Event.IsOwner)
	}

	payload, _ := json.Marshal(terminalEventOut{
		Op:       "terminalEvent",
		ID:       st.id,
		EventSeq: msg.EventSeq,
		Event:    buildTerminalEventBody(msg.Event),
	})

	hc.schedMu.Lock()
	if hc.closed || hc.slowClose.Load() || st.closed {
		hc.schedMu.Unlock()
		return
	}
	if st.pendingSub {
		st.deferredControl = append(st.deferredControl, payload)
		hc.schedMu.Unlock()
		return
	}
	hc.schedMu.Unlock()
	hc.enqueueControl(gridOutFrame{isText: true, payload: payload})
}

func (hc *gridWSConn) onMuxStateChanged(entry *muxClientEntry, msg gmux.TerminalStateChangedMsg) {
	st := hc.lookupMuxStream(entry, msg.Ref.TerminalID)
	if st == nil {
		return
	}
	payload, _ := json.Marshal(stateChangedOut{
		Op:       "stateChanged",
		ID:       st.id,
		State:    msg.State.Kind.String(),
		ExitCode: msg.State.ExitCode,
		Signal:   msg.State.Signal,
	})

	hc.schedMu.Lock()
	if hc.closed || hc.slowClose.Load() || st.closed {
		hc.schedMu.Unlock()
		return
	}
	if st.pendingSub {
		st.deferredControl = append(st.deferredControl, payload)
		hc.schedMu.Unlock()
		return
	}
	hc.schedMu.Unlock()
	hc.enqueueControl(gridOutFrame{isText: true, payload: payload})
}

func (hc *gridWSConn) onMuxDisconnect(entry *muxClientEntry, _ error) {
	hc.clientsMu.Lock()
	if hc.muxClient != entry {
		hc.clientsMu.Unlock()
		return
	}
	hc.muxClient = nil
	removed := make([]*gridStream, 0, len(entry.byTerm))
	for _, st := range entry.byTerm {
		removed = append(removed, st)
	}
	clear(entry.byTerm)

	hc.schedMu.Lock()
	for _, st := range removed {
		st.closed = true
		hc.clearStreamVisualQueueLocked(st)
		delete(hc.streams, st.id)
		hc.removeStreamOrderLocked(st.id)
		if hc.focusedStreamID == st.id {
			hc.focusedStreamID = 0
		}
	}
	hc.schedMu.Unlock()
	hc.clientsMu.Unlock()

	for _, st := range removed {
		hc.s.GmuxViewers().Remove(hc.clientID, st.targetID)
		hc.emitUnsubscribed(st.id, closeAttachFailed, "mux disconnected")
	}
}

func (hc *gridWSConn) handleUnsubscribe(id uint32) {
	hc.schedMu.Lock()
	st := hc.streams[id]
	if st == nil {
		hc.schedMu.Unlock()
		return
	}
	st.closed = true
	hc.clearStreamVisualQueueLocked(st)
	delete(hc.streams, id)
	hc.removeStreamOrderLocked(id)
	if hc.focusedStreamID == id {
		hc.focusedStreamID = 0
	}
	hc.schedMu.Unlock()

	var closeClient *gmux.Client
	hc.clientsMu.Lock()
	if hc.muxClient == st.muxEntry {
		delete(st.muxEntry.byTerm, st.terminalID)
		if len(st.muxEntry.byTerm) == 0 {
			hc.muxClient = nil
			closeClient = st.muxEntry.client
		}
	}
	hc.clientsMu.Unlock()

	hc.s.GmuxViewers().Remove(hc.clientID, st.targetID)

	if closeClient != nil {
		_ = closeClient.Close()
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
		_ = st.muxEntry.client.Unsubscribe(ctx, st.terminalID)
		cancel()
	}

	hc.emitUnsubscribed(id, closeNormal, "closed")
}

func (hc *gridWSConn) handleResync(ctl gridControlIn) {
	_, termID, inc, client, ok := hc.snapshotActiveStream(ctl.ID)
	if !ok {
		hc.emitError(ctl.ID, 0, gmux.ErrorTerminalNotFound.String(), "stream not subscribed")
		return
	}
	ref := gmux.TerminalRef{TerminalID: termID, Incarnation: inc}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.Resync(ctx, ref, ctl.LastSeenSeq); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleSetPriority(ctl gridControlIn) {
	prio, err := gmux.ParsePriority(ctl.Priority)
	if err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	targetID, termID, _, client, ok := hc.snapshotActiveStream(ctl.ID)
	if !ok {
		hc.emitError(ctl.ID, 0, gmux.ErrorTerminalNotFound.String(), "stream not subscribed")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.SetPriority(ctx, termID, prio, ctl.MaxFPS); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
		return
	}
	hc.s.GmuxViewers().UpdatePriority(hc.clientID, targetID, prio)
}

func (hc *gridWSConn) handleFocus(id uint32) {
	hc.schedMu.Lock()
	if id == 0 {
		hc.focusedStreamID = 0
	} else if _, ok := hc.streams[id]; ok {
		hc.focusedStreamID = id
	}
	hc.schedMu.Unlock()
	hc.signalWake()
}

func (hc *gridWSConn) validateStreamOp(id uint32, reqID uint32, requireWrite bool) (*gmux.Client, gmux.TerminalRef, uint64, bool) {
	hc.schedMu.Lock()
	st := hc.streams[id]
	if st == nil || st.closed || st.pendingSub || st.muxEntry == nil || st.muxEntry.client == nil {
		hc.schedMu.Unlock()
		hc.emitError(id, reqID, gmux.ErrorTerminalNotFound.String(), "stream not subscribed")
		return nil, gmux.TerminalRef{}, 0, false
	}
	knownInc := st.incarnation
	gen := st.clientGen
	readOnly := st.readOnly
	termID := st.terminalID
	client := st.muxEntry.client
	hc.schedMu.Unlock()

	if requireWrite && readOnly {
		hc.emitError(id, reqID, gmux.ErrorReadOnly.String(), "subscription is read-only")
		return nil, gmux.TerminalRef{}, 0, false
	}
	return client, gmux.TerminalRef{TerminalID: termID, Incarnation: knownInc}, gen, true
}

func (hc *gridWSConn) handleInputText(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.InputText(ctx, ref, ctl.Text); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleInputKey(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	key, err := gmux.ParseKeyCode(ctl.Key)
	if err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	kind := gmux.KeyPress
	if ctl.Kind != "" {
		parsed, err := gmux.ParseKeyEventKind(ctl.Kind)
		if err != nil {
			hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
			return
		}
		kind = parsed
	}
	mods := gmux.Modifiers(ctl.Modifiers)
	if err := mods.Validate(); err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.InputKey(ctx, ref, key, mods, kind); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleInputPaste(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	var data []byte
	switch ctl.Encoding {
	case "", "utf8":
		data = []byte(ctl.Data)
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(ctl.Data)
		if err != nil {
			hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), "invalid base64 paste data")
			return
		}
		data = decoded
	default:
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), fmt.Sprintf("unsupported paste encoding %q", ctl.Encoding))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.InputPaste(ctx, ref, data); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleInputRaw(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(ctl.DataBase64)
	if err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), "invalid base64 dataBase64")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.InputRaw(ctx, ref, raw); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleInputMouse(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	kind, err := gmux.ParseMouseEventKind(ctl.Kind)
	if err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	btn, err := gmux.ParseMouseButton(ctl.Button)
	if err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	mods := gmux.Modifiers(ctl.Modifiers)
	if err := mods.Validate(); err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.InputMouse(ctx, ref, kind, btn, ctl.Col, ctl.Row, mods); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleInputFocus(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.InputFocus(ctx, ref, ctl.Focused); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleResize(ctl gridControlIn) {
	client, ref, _, ok := hc.validateStreamOp(ctl.ID, 0, true)
	if !ok {
		return
	}
	if err := gmux.ValidateGridDims(ctl.Cols, ctl.Rows); err != nil {
		hc.emitError(ctl.ID, 0, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
	defer cancel()
	if err := client.Resize(ctx, ref, ctl.Cols, ctl.Rows, ctl.CellWidthPx, ctl.CellHeightPx); err != nil {
		hc.emitWireOrInternalError(ctl.ID, 0, err)
	}
}

func (hc *gridWSConn) handleScrollbackGet(ctl gridControlIn) {
	client, ref, gen, ok := hc.validateStreamOp(ctl.ID, ctl.ReqID, false)
	if !ok {
		return
	}
	if ctl.Anchor == nil {
		hc.emitError(ctl.ID, ctl.ReqID, gmux.ErrorInvalidArgument.String(), "scrollback anchor is required")
		return
	}
	anchorKind, err := gmux.ParseScrollbackAnchorKind(ctl.Anchor.Kind)
	if err != nil {
		hc.emitError(ctl.ID, ctl.ReqID, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	anchor := gmux.ScrollbackAnchor{
		Kind:   anchorKind,
		Offset: ctl.Anchor.Offset,
		LineID: ctl.Anchor.LineID,
	}
	if ctl.Limit == 0 || ctl.Limit > gmux.MaxScrollbackPageRows {
		hc.emitError(ctl.ID, ctl.ReqID, gmux.ErrorInvalidArgument.String(), fmt.Sprintf("scrollback limit %d outside 1..=%d", ctl.Limit, gmux.MaxScrollbackPageRows))
		return
	}

	reqID := ctl.ReqID
	limit := ctl.Limit
	streamID := ctl.ID

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gmuxRPCTimeout)
		defer cancel()
		_, rawPayload, err := client.GetScrollback(ctx, ref, anchor, limit)
		if err != nil {
			hc.emitWireOrInternalError(streamID, reqID, err)
			return
		}
		bin := encodeScrollbackBinaryFrame(streamID, reqID, gen, rawPayload)
		hc.enqueueControl(gridOutFrame{isText: false, payload: bin})
	}()
}

func (hc *gridWSConn) snapshotActiveStream(id uint32) (targetID string, termID uint64, inc uint64, client *gmux.Client, ok bool) {
	hc.schedMu.Lock()
	st := hc.streams[id]
	if st != nil && !st.closed && !st.pendingSub && st.muxEntry != nil && st.muxEntry.client != nil {
		targetID = st.targetID
		termID = st.terminalID
		inc = st.incarnation
		client = st.muxEntry.client
		ok = true
	}
	hc.schedMu.Unlock()
	return targetID, termID, inc, client, ok
}

func (hc *gridWSConn) removeStreamOrderLocked(id uint32) {
	for i, existing := range hc.streamOrder {
		if existing == id {
			hc.streamOrder = append(hc.streamOrder[:i], hc.streamOrder[i+1:]...)
			break
		}
	}
}

func (hc *gridWSConn) teardown() {
	hc.schedMu.Lock()
	if hc.closed {
		hc.schedMu.Unlock()
		return
	}
	hc.closed = true
	close(hc.done)
	hc.controlQueue = nil
	for _, st := range hc.streams {
		st.closed = true
		hc.clearStreamVisualQueueLocked(st)
	}
	clear(hc.streams)
	hc.streamOrder = nil
	hc.schedMu.Unlock()

	hc.clientsMu.Lock()
	entry := hc.muxClient
	hc.muxClient = nil
	hc.clientsMu.Unlock()

	if entry != nil && entry.client != nil {
		_ = entry.client.Close()
	}
	hc.s.GmuxViewers().RemoveClient(hc.clientID)
	hc.signalWake()
}

func (hc *gridWSConn) emitUnsubscribed(id uint32, code int, reason string) {
	b, _ := json.Marshal(unsubscribedOut{
		Op:     "unsubscribed",
		ID:     id,
		Code:   code,
		Reason: reason,
	})
	hc.enqueueControl(gridOutFrame{isText: true, payload: b})
}

func (hc *gridWSConn) emitError(id uint32, reqID uint32, code, message string) {
	b, _ := json.Marshal(gridErrorOut{
		Op:      "error",
		ID:      id,
		ReqID:   reqID,
		Code:    code,
		Message: message,
	})
	hc.enqueueControl(gridOutFrame{isText: true, payload: b})
}

func (hc *gridWSConn) emitWireOrInternalError(id uint32, reqID uint32, err error) {
	var we *gmux.WireError
	if errors.As(err, &we) {
		msg := we.Message
		switch we.Code {
		case gmux.ErrorIncarnationMismatch:
			msg = "terminal session restarted; resubscribe required"
		case gmux.ErrorTerminalNotFound:
			msg = "terminal not found"
		case gmux.ErrorTerminalExited:
			msg = "terminal has exited"
		default:
			// Preserve wire error message for protocol/argument errors.
		}
		hc.emitError(id, reqID, we.Code.String(), msg)
		return
	}
	if errors.Is(err, gmux.ErrInvalidValue) || errors.Is(err, gmux.ErrLimitExceeded) {
		hc.emitError(id, reqID, gmux.ErrorInvalidArgument.String(), err.Error())
		return
	}
	hc.emitError(id, reqID, gmux.ErrorInternal.String(), err.Error())
}

func buildTerminalEventBody(ev gmux.TerminalEvent) terminalEventBody {
	body := terminalEventBody{Type: ev.Kind.String()}
	//exhaustive:enforce
	switch ev.Kind {
	case gmux.TerminalEventBell:
		// No additional fields for bell.
	case gmux.TerminalEventClipboardSet:
		body.Target = ev.Target.String()
		body.DataBase64 = base64.StdEncoding.EncodeToString(ev.Data)
	case gmux.TerminalEventProgress:
		body.State = ev.ProgressState.String()
		pct := ev.Percent
		body.Percent = &pct
	case gmux.TerminalEventHyperlinkDefine:
		body.HyperlinkID = ev.HyperlinkID
		body.URI = ev.URI
		body.IDParam = ev.IDParam
	case gmux.TerminalEventFocusChanged:
		focused := ev.Focused
		body.Focused = &focused
	case gmux.TerminalEventMouseModeChanged:
		body.Tracking = ev.Tracking.String()
		sgr := ev.SGREncoding
		body.SGREncoding = &sgr
	case gmux.TerminalEventOwnershipChanged:
		oc := ev.OwnerConnected
		io := ev.IsOwner
		body.OwnerConnected = &oc
		body.IsOwner = &io
	}
	return body
}
