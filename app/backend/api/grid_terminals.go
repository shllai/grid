package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridstore"
	"grid/internal/promptscan"
	"grid/internal/tabaddr"
	"grid/internal/tmux"
)

const (
	gridTerminalRPCTimeout = 10 * time.Second
	gridAwaitPollInterval  = 150 * time.Millisecond
	gridAwaitMaxTimeoutSec = 300
)

// GridTerminalInfo describes a reconciled live Grid terminal plus viewer ownership.
type GridTerminalInfo struct {
	MuxID              string                      `json:"mux_id"`
	TerminalID         uint64                      `json:"terminal_id"`
	Incarnation        uint64                      `json:"incarnation"`
	State              gridstore.TerminalLiveState `json:"state"`
	Title              string                      `json:"title,omitempty"`
	Cwd                string                      `json:"cwd,omitempty"`
	Command            string                      `json:"command,omitempty"`
	Argv               []string                    `json:"argv,omitempty"`
	WorkspaceID        string                      `json:"workspace_id,omitempty"`
	WorkspaceSlug      string                      `json:"workspace_slug,omitempty"`
	TabID              string                      `json:"tab_id,omitempty"`
	SurfaceID          string                      `json:"surface_id,omitempty"`
	ResourceID         string                      `json:"resource_id,omitempty"`
	AgentState         *string                     `json:"agent_state,omitempty"`
	AgentStateDuration *string                     `json:"agent_state_duration,omitempty"`
	OwnerConnected     bool                        `json:"owner_connected"`
	OwnerClientID      string                      `json:"owner_client_id,omitempty"`
	ViewerCount        int                         `json:"viewer_count"`
	Viewers            []gridstore.ViewerSummary   `json:"viewers,omitempty"`
}

type terminalOwnerMeta struct {
	wsID              string
	wsSlug            string
	tabID             string
	sfcID             string
	resID             string
	storedIncarnation uint64
}

func (s *Server) collectTerminalOwnerIndex(sv *gridstore.Service) map[string]map[uint64]terminalOwnerMeta {
	idx := make(map[string]map[uint64]terminalOwnerMeta)
	if sv == nil || sv.Store() == nil {
		return idx
	}
	wsIDs, err := sv.Store().ListWorkspaceIDs()
	if err != nil {
		return idx
	}
	for _, wsID := range wsIDs {
		doc, rerr := sv.Store().ReadWorkspace(wsID)
		if rerr != nil {
			continue
		}
		resToSfc := make(map[string]string, len(doc.Surfaces))
		for sfcID, sfc := range doc.Surfaces {
			resToSfc[sfc.ResourceID] = sfcID
		}
		sfcToTab := make(map[string]string, len(doc.Surfaces))
		for _, tabID := range doc.TabOrder {
			tab := doc.Tabs[tabID]
			for _, sfcID := range gridstore.DFSSurfaces(tab.Layout) {
				sfcToTab[sfcID] = tabID
			}
		}
		for resID, res := range doc.Resources {
			if res.Kind != gridstore.SurfaceTerminal || res.Terminal == nil {
				continue
			}
			if idx[res.Terminal.MuxID] == nil {
				idx[res.Terminal.MuxID] = make(map[uint64]terminalOwnerMeta)
			}
			sfcID := resToSfc[resID]
			idx[res.Terminal.MuxID][res.Terminal.TerminalID] = terminalOwnerMeta{
				wsID:              doc.ID,
				wsSlug:            doc.Slug,
				tabID:             sfcToTab[sfcID],
				sfcID:             sfcID,
				resID:             resID,
				storedIncarnation: res.Terminal.LastIncarnation,
			}
		}
	}
	return idx
}

func (s *Server) ownershipForTerminal(muxID string, termID uint64, det *gmux.TerminalDetails) (ownerConnected bool, ownerClientID string, viewerCount int, viewers []gridstore.ViewerSummary) {
	viewers = viewerLookupAdapter{reg: s.GmuxViewers()}.ViewersFor(muxID, termID)
	viewerCount = len(viewers)
	for _, v := range viewers {
		if v.IsOwner {
			ownerConnected = true
			ownerClientID = v.ClientID
			break
		}
	}
	if det != nil {
		if det.OwnerConnected {
			ownerConnected = true
		}
		if int(det.SubscriberCount) > viewerCount {
			viewerCount = int(det.SubscriberCount)
		}
	}
	return ownerConnected, ownerClientID, viewerCount, viewers
}

// GET /api/grid/terminals?mux_id=...&workspace=...
func (s *Server) handleGridTerminalsList(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	if sv.Mux() == nil {
		writeError(w, http.StatusServiceUnavailable, "gmux manager unavailable")
		return
	}

	q := r.URL.Query()
	reqMuxID := strings.TrimSpace(q.Get("mux_id"))
	reqWS := strings.TrimSpace(q.Get("workspace"))

	if reqMuxID != "" {
		if err := gmux.ValidateMuxID(reqMuxID); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}

	muxSet := make(map[string]struct{})
	if reqWS != "" {
		wsID, err := sv.Store().ResolveWorkspaceID(reqWS)
		if err != nil {
			s.writeGridError(w, err)
			return
		}
		doc, err := sv.Store().ReadWorkspace(wsID)
		if err != nil {
			s.writeGridError(w, err)
			return
		}
		if reqMuxID != "" {
			muxSet[reqMuxID] = struct{}{}
		} else {
			if doc.MuxID != "" {
				muxSet[doc.MuxID] = struct{}{}
			}
			for _, res := range doc.Resources {
				if res.Kind == gridstore.SurfaceTerminal && res.Terminal != nil && res.Terminal.MuxID != "" {
					muxSet[res.Terminal.MuxID] = struct{}{}
				}
			}
		}
	} else if reqMuxID != "" {
		muxSet[reqMuxID] = struct{}{}
	} else {
		wsIDs, err := sv.Store().ListWorkspaceIDs()
		if err != nil {
			s.writeGridError(w, err)
			return
		}
		for _, wsID := range wsIDs {
			doc, rerr := sv.Store().ReadWorkspace(wsID)
			if rerr != nil {
				continue
			}
			if doc.MuxID != "" {
				muxSet[doc.MuxID] = struct{}{}
			}
			for _, res := range doc.Resources {
				if res.Kind == gridstore.SurfaceTerminal && res.Terminal != nil && res.Terminal.MuxID != "" {
					muxSet[res.Terminal.MuxID] = struct{}{}
				}
			}
		}
	}

	muxIDs := make([]string, 0, len(muxSet))
	for id := range muxSet {
		muxIDs = append(muxIDs, id)
	}
	sort.Strings(muxIDs)

	ownerIdx := s.collectTerminalOwnerIndex(sv)
	nowUnix := s.now().Unix()
	out := make([]GridTerminalInfo, 0)

	ctx, cancel := context.WithTimeout(r.Context(), gridTerminalRPCTimeout)
	defer cancel()

	for _, muxID := range muxIDs {
		if !sv.Mux().IsSocketPresent(muxID) {
			if reqMuxID != "" {
				writeErrorCode(w, http.StatusNotFound, "not_found", fmt.Sprintf("mux %s is not running", muxID))
				return
			}
			continue
		}
		client, err := sv.Mux().DialExisting(ctx, muxID)
		if err != nil {
			if reqMuxID != "" {
				writeErrorCode(w, http.StatusBadGateway, "daemon_unavailable", fmt.Sprintf("dial mux %s: %v", muxID, err))
				return
			}
			continue
		}
		terms, err := client.ListTerminals(ctx)
		if err != nil {
			_ = client.Close()
			if reqMuxID != "" {
				writeErrorCode(w, http.StatusBadGateway, "daemon_unavailable", fmt.Sprintf("list terminals on %s: %v", muxID, err))
				return
			}
			continue
		}
		sort.Slice(terms, func(i, j int) bool { return terms[i].Ref.TerminalID < terms[j].Ref.TerminalID })
		hasMeta := client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata)
		agents := gridstore.ReadAllAgentStates(sv.AgentStateDir(), muxID)

		for _, tm := range terms {
			var detPtr *gmux.TerminalDetails
			cwd := ""
			cmdStr := ""
			var argv []string
			if hasMeta {
				if det, derr := client.DescribeTerminal(ctx, tm.Ref.TerminalID, nil); derr == nil {
					detPtr = &det
					cwd = det.Cwd
					argv = append([]string(nil), det.Argv...)
					if det.ForegroundComm != nil {
						cmdStr = *det.ForegroundComm
					} else if len(det.Argv) > 0 {
						cmdStr = filepath.Base(det.Argv[0])
					}
				}
			}

			var statePtr, durPtr *string
			if sc, ok := agents[tm.Ref.TerminalID]; ok && sc.State != "" {
				st := sc.State
				statePtr = &st
				if (st == string(tmux.AgentStateIdle) || st == string(tmux.AgentStateWaiting)) && sc.StateAt > 0 {
					d := tmux.FormatAgentDuration(nowUnix - sc.StateAt)
					durPtr = &d
				}
			}

			ownerConn, ownerCID, viewerCount, viewers := s.ownershipForTerminal(muxID, tm.Ref.TerminalID, detPtr)
			meta := ownerIdx[muxID][tm.Ref.TerminalID]

			out = append(out, GridTerminalInfo{
				MuxID:              muxID,
				TerminalID:         tm.Ref.TerminalID,
				Incarnation:        tm.Ref.Incarnation,
				State:              mapGmuxState(tm.State.Kind),
				Title:              tm.Title,
				Cwd:                cwd,
				Command:            cmdStr,
				Argv:               argv,
				WorkspaceID:        meta.wsID,
				WorkspaceSlug:      meta.wsSlug,
				TabID:              meta.tabID,
				SurfaceID:          meta.sfcID,
				ResourceID:         meta.resID,
				AgentState:         statePtr,
				AgentStateDuration: durPtr,
				OwnerConnected:     ownerConn,
				OwnerClientID:      ownerCID,
				ViewerCount:        viewerCount,
				Viewers:            viewers,
			})
		}
		_ = client.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{"terminals": out})
}

func mapGmuxState(kind gmux.TerminalStateKind) gridstore.TerminalLiveState {
	//exhaustive:enforce
	switch kind {
	case gmux.TerminalStateRunning:
		return gridstore.TerminalLive
	case gmux.TerminalStateExited:
		return gridstore.TerminalExited
	case gmux.TerminalStateRestorable:
		return gridstore.TerminalRestorable
	}
	return gridstore.TerminalMissing
}

type resolvedServerTerminal struct {
	muxID             string
	termID            uint64
	storedIncarnation uint64
	wsID              string
	wsSlug            string
	tabID             string
	sfcID             string
	resID             string
	label             string
	fromStore         bool
}

type terminalTargetError struct {
	status int
	code   string
	msg    string
}

func (e *terminalTargetError) Error() string { return e.msg }

func resolveServerTerminalTarget(sv *gridstore.Service, target, muxID string, termID uint64) (resolvedServerTerminal, error) {
	target = strings.TrimSpace(target)
	muxID = strings.TrimSpace(muxID)

	if muxID != "" {
		if err := gmux.ValidateMuxID(muxID); err != nil {
			return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", err.Error()}
		}
	}

	if termID > 0 {
		if muxID == "" {
			return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", "mux_id is required when terminal_id is supplied"}
		}
		res := resolvedServerTerminal{
			muxID:  muxID,
			termID: termID,
			label:  strconv.FormatUint(termID, 10),
		}
		if wsDoc, tab, sfc, ok, err := sv.Store().ResolveTerminalOwner(muxID, termID); err == nil && ok {
			res.wsID = wsDoc.ID
			res.wsSlug = wsDoc.Slug
			res.fromStore = true
			if tab != nil {
				res.tabID = tab.ID
			}
			if sfc != nil {
				res.sfcID = sfc.ID
				res.resID = sfc.ResourceID
				if r, rok := wsDoc.Resources[sfc.ResourceID]; rok && r.Terminal != nil {
					res.storedIncarnation = r.Terminal.LastIncarnation
				}
			}
		}
		return res, nil
	}

	if target == "" {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", "target or (mux_id, terminal_id) is required"}
	}

	if tid, err := strconv.ParseUint(target, 10, 64); err == nil && tid > 0 {
		if muxID == "" {
			return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", "mux_id is required for numeric terminal target"}
		}
		return resolveServerTerminalTarget(sv, "", muxID, tid)
	}

	// <ws>/<rest> or canonical Grid ref
	if strings.Contains(target, "/") && !strings.HasPrefix(target, "/") {
		wsPart, rest, _ := strings.Cut(target, "/")
		rest, frag, hasFrag := strings.Cut(rest, "#")
		wsID, err := sv.Store().ResolveWorkspaceID(wsPart)
		if err != nil {
			if errors.Is(err, gridstore.ErrNotFound) {
				return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", err.Error()}
			}
			return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", err.Error()}
		}
		doc, err := sv.Store().ReadWorkspace(wsID)
		if err != nil {
			return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", err.Error()}
		}
		if hasFrag && strings.HasPrefix(frag, gridstore.PrefixSurface) {
			return resolveSurfaceInDoc(doc, frag)
		}
		if strings.HasPrefix(rest, gridstore.PrefixSurface) {
			return resolveSurfaceInDoc(doc, rest)
		}
		if strings.HasPrefix(rest, gridstore.PrefixResource) {
			return resolveResourceInDoc(doc, rest)
		}
		resolved, rerr := sv.Store().ResolveTarget(wsPart, rest, frag)
		if rerr != nil {
			if errors.Is(rerr, gridstore.ErrNotFound) {
				return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", rerr.Error()}
			}
			return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", rerr.Error()}
		}
		if resolved.SurfaceID != "" {
			return resolveSurfaceInDoc(doc, resolved.SurfaceID)
		}
		return firstTerminalInDocTab(doc, resolved.TabID)
	}

	// Strip optional #fragment on tab_...#sfc_...
	if strings.Contains(target, "#") {
		_, frag, _ := strings.Cut(target, "#")
		if strings.HasPrefix(frag, gridstore.PrefixSurface) {
			target = frag
		}
	}

	if parsed, perr := tabaddr.ParseRef(target); perr == nil && parsed.SurfaceID != "" {
		target = parsed.SurfaceID
	}

	wsIDs, err := sv.Store().ListWorkspaceIDs()
	if err != nil {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusInternalServerError, "internal_error", err.Error()}
	}
	for _, wsID := range wsIDs {
		doc, rerr := sv.Store().ReadWorkspace(wsID)
		if rerr != nil {
			continue
		}
		switch {
		case strings.HasPrefix(target, gridstore.PrefixTab):
			if _, ok := doc.Tabs[target]; ok {
				return firstTerminalInDocTab(doc, target)
			}
		case strings.HasPrefix(target, gridstore.PrefixSurface):
			if _, ok := doc.Surfaces[target]; ok {
				return resolveSurfaceInDoc(doc, target)
			}
		case strings.HasPrefix(target, gridstore.PrefixResource):
			if _, ok := doc.Resources[target]; ok {
				return resolveResourceInDoc(doc, target)
			}
		}
	}

	if !strings.HasPrefix(target, gridstore.PrefixTab) &&
		!strings.HasPrefix(target, gridstore.PrefixSurface) &&
		!strings.HasPrefix(target, gridstore.PrefixResource) {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", fmt.Sprintf("invalid grid terminal target %q", target)}
	}
	return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", fmt.Sprintf("grid target %q not found", target)}
}

func resolveSurfaceInDoc(doc gridstore.WorkspaceDoc, sfcID string) (resolvedServerTerminal, error) {
	sfc, ok := doc.Surfaces[sfcID]
	if !ok {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", fmt.Sprintf("surface %s not found", sfcID)}
	}
	if sfc.Kind != gridstore.SurfaceTerminal {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", fmt.Sprintf("surface %s is %s, not terminal", sfcID, sfc.Kind)}
	}
	res, ok := doc.Resources[sfc.ResourceID]
	if !ok || res.Terminal == nil {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusConflict, "stale_target", fmt.Sprintf("surface %s has no terminal resource", sfcID)}
	}
	tabID := ""
	for _, tid := range doc.TabOrder {
		if gridstore.FindSurfaceStack(doc.Tabs[tid].Layout, sfcID) != nil {
			tabID = tid
			break
		}
	}
	return resolvedServerTerminal{
		muxID:             res.Terminal.MuxID,
		termID:            res.Terminal.TerminalID,
		storedIncarnation: res.Terminal.LastIncarnation,
		wsID:              doc.ID,
		wsSlug:            doc.Slug,
		tabID:             tabID,
		sfcID:             sfcID,
		resID:             sfc.ResourceID,
		label:             sfcID,
		fromStore:         true,
	}, nil
}

func resolveResourceInDoc(doc gridstore.WorkspaceDoc, resID string) (resolvedServerTerminal, error) {
	res, ok := doc.Resources[resID]
	if !ok {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", fmt.Sprintf("resource %s not found", resID)}
	}
	if res.Kind != gridstore.SurfaceTerminal || res.Terminal == nil {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", fmt.Sprintf("resource %s is not a terminal", resID)}
	}
	sfcID := ""
	tabID := ""
	for sid, sfc := range doc.Surfaces {
		if sfc.ResourceID == resID {
			sfcID = sid
			for _, tid := range doc.TabOrder {
				if gridstore.FindSurfaceStack(doc.Tabs[tid].Layout, sid) != nil {
					tabID = tid
					break
				}
			}
			break
		}
	}
	return resolvedServerTerminal{
		muxID:             res.Terminal.MuxID,
		termID:            res.Terminal.TerminalID,
		storedIncarnation: res.Terminal.LastIncarnation,
		wsID:              doc.ID,
		wsSlug:            doc.Slug,
		tabID:             tabID,
		sfcID:             sfcID,
		resID:             resID,
		label:             resID,
		fromStore:         true,
	}, nil
}

func firstTerminalInDocTab(doc gridstore.WorkspaceDoc, tabID string) (resolvedServerTerminal, error) {
	tab, ok := doc.Tabs[tabID]
	if !ok {
		return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", fmt.Sprintf("tab %s not found", tabID)}
	}
	for _, sfcID := range gridstore.DFSSurfaces(tab.Layout) {
		sfc, ok := doc.Surfaces[sfcID]
		if !ok || sfc.Kind != gridstore.SurfaceTerminal {
			continue
		}
		return resolveSurfaceInDoc(doc, sfcID)
	}
	return resolvedServerTerminal{}, &terminalTargetError{http.StatusNotFound, "not_found", fmt.Sprintf("tab %s contains no terminal surface", tabID)}
}

func dialVerifiedGridTerminal(
	ctx context.Context,
	sv *gridstore.Service,
	gt resolvedServerTerminal,
	expectedIncarnation uint64,
	opts gmux.DialOptions,
) (*gmux.Client, gmux.TerminalInfo, error) {
	if sv.Mux() == nil {
		return nil, gmux.TerminalInfo{}, &terminalTargetError{http.StatusServiceUnavailable, "daemon_unavailable", "gmux manager unavailable"}
	}
	if !sv.Mux().IsSocketPresent(gt.muxID) {
		if gt.fromStore || expectedIncarnation > 0 {
			return nil, gmux.TerminalInfo{}, &terminalTargetError{http.StatusConflict, "stale_target", fmt.Sprintf("mux %s is not running for target %s", gt.muxID, gt.label)}
		}
		return nil, gmux.TerminalInfo{}, &terminalTargetError{http.StatusNotFound, "not_found", fmt.Sprintf("mux %s not found", gt.muxID)}
	}
	if opts.Capabilities == 0 && !opts.AllowEmptyCapabilities {
		opts.Capabilities = gmux.CapAllV1
	}
	if opts.ClientName == "" {
		opts.ClientName = "grid-api-terminal"
	}
	sockPath, err := sv.Mux().SocketPath(gt.muxID)
	if err != nil {
		return nil, gmux.TerminalInfo{}, &terminalTargetError{http.StatusBadRequest, "invalid_request", err.Error()}
	}
	client, err := gmux.Dial(ctx, sockPath, opts)
	if err != nil {
		return nil, gmux.TerminalInfo{}, &terminalTargetError{http.StatusConflict, "stale_target", fmt.Sprintf("dial mux %s: %v", gt.muxID, err)}
	}
	list, err := client.ListTerminals(ctx)
	if err != nil {
		_ = client.Close()
		return nil, gmux.TerminalInfo{}, &terminalTargetError{http.StatusBadGateway, "daemon_unavailable", fmt.Sprintf("list terminals on %s: %v", gt.muxID, err)}
	}
	for _, info := range list {
		if info.Ref.TerminalID != gt.termID {
			continue
		}
		if info.State.Kind != gmux.TerminalStateRunning {
			_ = client.Close()
			return nil, gmux.TerminalInfo{}, &terminalTargetError{
				http.StatusConflict,
				"stale_target",
				fmt.Sprintf("terminal %d in mux %s is %s (not running)", gt.termID, gt.muxID, info.State.Kind),
			}
		}
		if expectedIncarnation > 0 && info.Ref.Incarnation != expectedIncarnation {
			_ = client.Close()
			return nil, gmux.TerminalInfo{}, &terminalTargetError{
				http.StatusConflict,
				"stale_target",
				fmt.Sprintf("terminal %d incarnation %d does not match expected_incarnation %d", gt.termID, info.Ref.Incarnation, expectedIncarnation),
			}
		}
		if gt.fromStore && gt.storedIncarnation > 0 && info.Ref.Incarnation != gt.storedIncarnation {
			_ = client.Close()
			return nil, gmux.TerminalInfo{}, &terminalTargetError{
				http.StatusConflict,
				"stale_target",
				fmt.Sprintf("terminal %d incarnation %d does not match stored incarnation %d", gt.termID, info.Ref.Incarnation, gt.storedIncarnation),
			}
		}
		return client, info, nil
	}
	_ = client.Close()
	if gt.fromStore || expectedIncarnation > 0 {
		return nil, gmux.TerminalInfo{}, &terminalTargetError{
			http.StatusConflict,
			"stale_target",
			fmt.Sprintf("terminal %d not found in mux %s (target is stale)", gt.termID, gt.muxID),
		}
	}
	return nil, gmux.TerminalInfo{}, &terminalTargetError{
		http.StatusNotFound,
		"not_found",
		fmt.Sprintf("terminal %d not found in mux %s", gt.termID, gt.muxID),
	}
}

func writeTerminalTargetError(w http.ResponseWriter, err error) {
	var te *terminalTargetError
	if errors.As(err, &te) {
		writeErrorCode(w, te.status, te.code, te.msg)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

type gridTerminalCaptureReq struct {
	Target              string `json:"target,omitempty"`
	MuxID               string `json:"mux_id,omitempty"`
	TerminalID          uint64 `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64 `json:"expected_incarnation,omitempty"`
	Lines               int    `json:"lines,omitempty"`
	Classify            bool   `json:"classify,omitempty"`
}

type gridTerminalCaptureResp struct {
	MuxID              string                    `json:"mux_id"`
	TerminalID         uint64                    `json:"terminal_id"`
	Incarnation        uint64                    `json:"incarnation"`
	Pane               string                    `json:"pane"`
	Lines              int                       `json:"lines"`
	Content            string                    `json:"content"`
	CWD                string                    `json:"cwd,omitempty"`
	AgentState         *string                   `json:"agent_state,omitempty"`
	AgentStateDuration *string                   `json:"agent_state_duration,omitempty"`
	Questions          *gridCaptureQuestions     `json:"questions,omitempty"`
	OwnerConnected     bool                      `json:"owner_connected"`
	OwnerClientID      string                    `json:"owner_client_id,omitempty"`
	ViewerCount        int                       `json:"viewer_count"`
	Viewers            []gridstore.ViewerSummary `json:"viewers,omitempty"`
}

type gridCaptureQuestions struct {
	Indicator   string  `json:"indicator"`
	Reason      *string `json:"reason"`
	Snippet     string  `json:"snippet,omitempty"`
	Input       string  `json:"input,omitempty"`
	Highlighted int     `json:"highlighted,omitempty"`
}

// POST /api/grid/terminals/capture
func (s *Server) handleGridTerminalCapture(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridTerminalCaptureReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	if req.Lines == 0 {
		req.Lines = 100
	}
	if req.Lines < 1 {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "lines must be >= 1")
		return
	}

	gt, err := resolveServerTerminalTarget(sv, req.Target, req.MuxID, req.TerminalID)
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), gridTerminalRPCTimeout)
	defer cancel()

	snapCh := make(chan gmux.GridSnapshotMsg, 4)
	client, info, err := dialVerifiedGridTerminal(ctx, sv, gt, req.ExpectedIncarnation, gmux.DialOptions{
		OnGridSnapshot: func(msg gmux.GridSnapshotMsg, _ []byte) {
			select {
			case snapCh <- msg:
			default:
			}
		},
	})
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}
	defer client.Close()

	if _, err := client.Subscribe(ctx, gmux.SubscribeMsg{
		TerminalID: info.Ref.TerminalID,
		Priority:   gmux.PriorityLow,
		Flags:      gmux.SubscribeRequestInitialSnapshot,
	}); err != nil {
		writeErrorCode(w, http.StatusBadGateway, "capture_failed", fmt.Sprintf("subscribe terminal: %v", err))
		return
	}

	var snap gmux.GridSnapshotMsg
	select {
	case snap = <-snapCh:
	case <-ctx.Done():
		writeErrorCode(w, http.StatusGatewayTimeout, "timeout", fmt.Sprintf("timed out waiting for grid snapshot: %v", ctx.Err()))
		return
	}

	var lines []string
	if req.Lines > int(snap.Rows) && client.NegotiatedCapabilities().Contains(gmux.CapScrollback) {
		need := req.Lines - int(snap.Rows)
		if page, _, perr := client.GetScrollback(ctx, info.Ref, gmux.ScrollbackAnchor{
			Kind:   gmux.ScrollbackAnchorOffsetFromBottom,
			Offset: 0,
		}, uint16(min(need, int(gmux.MaxScrollbackPageRows)))); perr == nil {
			for _, row := range page.Rows {
				lines = append(lines, strings.TrimRight(gridCellsToText(row.Cells), " "))
			}
		}
	}
	for _, row := range snap.RowsData {
		lines = append(lines, strings.TrimRight(gridCellsToText(row.Cells), " "))
	}
	if len(lines) > req.Lines {
		lines = lines[len(lines)-req.Lines:]
	}
	content := strings.Join(lines, "\n")

	var detPtr *gmux.TerminalDetails
	cwd := ""
	if client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata) {
		if det, derr := client.DescribeTerminal(ctx, gt.termID, nil); derr == nil {
			detPtr = &det
			cwd = det.Cwd
		}
	}

	var statePtr, durPtr *string
	if sc, _ := gridstore.ReadAgentState(sv.AgentStateDir(), gt.muxID, gt.termID); sc != nil && sc.State != "" {
		st := sc.State
		statePtr = &st
		if (st == string(tmux.AgentStateIdle) || st == string(tmux.AgentStateWaiting)) && sc.StateAt > 0 {
			d := tmux.FormatAgentDuration(s.now().Unix() - sc.StateAt)
			durPtr = &d
		}
	}

	var questions *gridCaptureQuestions
	if req.Classify {
		qRes := promptscan.Scan(content)
		var reason *string
		if qRes.Reason != "" {
			rStr := qRes.Reason
			reason = &rStr
		}
		questions = &gridCaptureQuestions{
			Indicator:   qRes.Indicator,
			Reason:      reason,
			Snippet:     qRes.Snippet,
			Input:       qRes.Input,
			Highlighted: qRes.Highlighted,
		}
	}

	ownerConn, ownerCID, viewerCount, viewers := s.ownershipForTerminal(gt.muxID, gt.termID, detPtr)
	writeJSON(w, http.StatusOK, gridTerminalCaptureResp{
		MuxID:              gt.muxID,
		TerminalID:         gt.termID,
		Incarnation:        info.Ref.Incarnation,
		Pane:               strconv.FormatUint(gt.termID, 10),
		Lines:              req.Lines,
		Content:            content,
		CWD:                cwd,
		AgentState:         statePtr,
		AgentStateDuration: durPtr,
		Questions:          questions,
		OwnerConnected:     ownerConn,
		OwnerClientID:      ownerCID,
		ViewerCount:        viewerCount,
		Viewers:            viewers,
	})
}

func gridCellsToText(cells []gmux.Cell) string {
	var sb strings.Builder
	for _, c := range cells {
		//exhaustive:enforce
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

type gridTerminalSendReq struct {
	Target              string   `json:"target,omitempty"`
	MuxID               string   `json:"mux_id,omitempty"`
	TerminalID          uint64   `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64   `json:"expected_incarnation,omitempty"`
	Text                string   `json:"text,omitempty"`
	Keys                []string `json:"keys,omitempty"`
	Raw                 bool     `json:"raw,omitempty"`
	NoEnter             bool     `json:"no_enter,omitempty"`
	Answer              bool     `json:"answer,omitempty"`
	Force               bool     `json:"force,omitempty"`
}

type gridTerminalSendResp struct {
	Report      string `json:"report"`
	Target      string `json:"target"`
	MuxID       string `json:"mux_id"`
	TerminalID  uint64 `json:"terminal_id"`
	Incarnation uint64 `json:"incarnation"`
	Enter       bool   `json:"enter"`
}

// POST /api/grid/terminals/send
func (s *Server) handleGridTerminalSend(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridTerminalSendReq
	if !decodeGridBody(w, r, &req) {
		return
	}

	hasKeys := len(req.Keys) > 0
	hasText := req.Text != ""
	if req.Raw && hasKeys {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "raw cannot be combined with keys")
		return
	}
	if req.NoEnter && hasKeys {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "no_enter cannot be combined with keys")
		return
	}
	if hasKeys == hasText {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "provide exactly one of non-empty text or keys")
		return
	}

	parsedKeys := make([]struct {
		kc   gmux.KeyCode
		mods gmux.Modifiers
	}, 0, len(req.Keys))
	for _, k := range req.Keys {
		kc, mods, err := parseServerGridKeyToken(k)
		if err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		parsedKeys = append(parsedKeys, struct {
			kc   gmux.KeyCode
			mods gmux.Modifiers
		}{kc: kc, mods: mods})
	}

	gt, err := resolveServerTerminalTarget(sv, req.Target, req.MuxID, req.TerminalID)
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), gridTerminalRPCTimeout)
	defer cancel()

	client, info, err := dialVerifiedGridTerminal(ctx, sv, gt, req.ExpectedIncarnation, gmux.DialOptions{})
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}
	defer client.Close()

	if !req.Force {
		if sc, _ := gridstore.ReadAgentState(sv.AgentStateDir(), gt.muxID, gt.termID); sc != nil {
			switch sc.State {
			case string(tmux.AgentStateActive):
				writeErrorCode(w, http.StatusConflict, "agent_busy", fmt.Sprintf("refusing to send to %s: agent is active (use --force to override)", gt.label))
				return
			case string(tmux.AgentStateWaiting):
				if !req.Answer {
					writeErrorCode(w, http.StatusConflict, "agent_waiting", fmt.Sprintf("refusing to send to %s: agent is waiting (use --answer or --force)", gt.label))
					return
				}
			}
		}
	}

	var report string
	var enter bool
	switch {
	case hasKeys:
		for _, pk := range parsedKeys {
			if err := client.InputKey(ctx, info.Ref, pk.kc, pk.mods, gmux.KeyPress); err != nil {
				writeErrorCode(w, http.StatusBadGateway, "send_failed", err.Error())
				return
			}
		}
		report = "sent"
	case req.Raw:
		if err := client.InputPaste(ctx, info.Ref, []byte(req.Text)); err != nil {
			writeErrorCode(w, http.StatusBadGateway, "send_failed", err.Error())
			return
		}
		report = "pasted"
	default:
		if err := client.InputText(ctx, info.Ref, req.Text); err != nil {
			writeErrorCode(w, http.StatusBadGateway, "send_failed", err.Error())
			return
		}
		if req.NoEnter {
			report = "staged"
		} else {
			if err := client.InputKey(ctx, info.Ref, gmux.KeyCode{Kind: gmux.KeyEnter}, gmux.ModifierNone, gmux.KeyPress); err != nil {
				writeErrorCode(w, http.StatusBadGateway, "send_failed", err.Error())
				return
			}
			report = "delivered"
			enter = true
		}
	}

	writeJSON(w, http.StatusOK, gridTerminalSendResp{
		Report:      report,
		Target:      strconv.FormatUint(gt.termID, 10),
		MuxID:       gt.muxID,
		TerminalID:  gt.termID,
		Incarnation: info.Ref.Incarnation,
		Enter:       enter,
	})
}

func parseServerGridKeyToken(raw string) (gmux.KeyCode, gmux.Modifiers, error) {
	mods := gmux.ModifierNone
	cur := raw
	for {
		switch {
		case strings.HasPrefix(cur, "C-"):
			mods |= gmux.ModifierCtrl
			cur = strings.TrimPrefix(cur, "C-")
		case strings.HasPrefix(cur, "M-"):
			mods |= gmux.ModifierAlt
			cur = strings.TrimPrefix(cur, "M-")
		case strings.HasPrefix(cur, "S-"):
			mods |= gmux.ModifierShift
			cur = strings.TrimPrefix(cur, "S-")
		default:
			kc, err := gmux.ParseKeyCode(cur)
			return kc, mods, err
		}
	}
}

type gridTerminalAwaitReq struct {
	Target              string `json:"target,omitempty"`
	MuxID               string `json:"mux_id,omitempty"`
	TerminalID          uint64 `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64 `json:"expected_incarnation,omitempty"`
	Until               string `json:"until,omitempty"`
	AfterActive         bool   `json:"after_active,omitempty"`
	File                string `json:"file,omitempty"`
	Timeout             int    `json:"timeout,omitempty"`
}

type gridTerminalAwaitResp struct {
	Report      string `json:"report"`
	Target      string `json:"target"`
	MuxID       string `json:"mux_id"`
	TerminalID  uint64 `json:"terminal_id"`
	Incarnation uint64 `json:"incarnation"`
	ElapsedMs   int64  `json:"elapsed_ms"`
}

func parseServerUntilStates(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{string(tmux.AgentStateIdle), string(tmux.AgentStateWaiting)}, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		switch s {
		case string(tmux.AgentStateIdle), string(tmux.AgentStateWaiting), string(tmux.AgentStateActive):
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		default:
			return nil, fmt.Errorf("invalid --until state %q (want idle, waiting, or active)", s)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("--until must name at least one state")
	}
	return out, nil
}

// POST /api/grid/terminals/await
func (s *Server) handleGridTerminalAwait(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridTerminalAwaitReq
	if !decodeGridBody(w, r, &req) {
		return
	}
	until, err := parseServerUntilStates(req.Until)
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Timeout < 0 {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "timeout must be >= 0")
		return
	}
	if req.Timeout > gridAwaitMaxTimeoutSec {
		req.Timeout = gridAwaitMaxTimeoutSec
	}

	gt, err := resolveServerTerminalTarget(sv, req.Target, req.MuxID, req.TerminalID)
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}

	start := s.now()
	var deadline time.Time
	if req.Timeout > 0 {
		deadline = start.Add(time.Duration(req.Timeout) * time.Second)
	}
	sawActive := !req.AfterActive
	var lastIncarnation uint64

	for {
		if req.File != "" {
			if _, ferr := os.Stat(req.File); ferr == nil {
				writeJSON(w, http.StatusOK, gridTerminalAwaitResp{
					Report:      "file",
					Target:      strconv.FormatUint(gt.termID, 10),
					MuxID:       gt.muxID,
					TerminalID:  gt.termID,
					Incarnation: lastIncarnation,
					ElapsedMs:   time.Since(start).Milliseconds(),
				})
				return
			}
		}

		pctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		c, info, derr := dialVerifiedGridTerminal(pctx, sv, gt, req.ExpectedIncarnation, gmux.DialOptions{})
		cancel()
		if derr != nil {
			var te *terminalTargetError
			if errors.As(derr, &te) && te.code == "stale_target" {
				if req.ExpectedIncarnation > 0 {
					writeTerminalTargetError(w, derr)
					return
				}
				writeErrorCode(w, http.StatusConflict, "gone", "gone")
				return
			}
			writeTerminalTargetError(w, derr)
			return
		}
		lastIncarnation = info.Ref.Incarnation
		_ = c.Close()

		sc, _ := gridstore.ReadAgentState(sv.AgentStateDir(), gt.muxID, gt.termID)
		state := ""
		if sc != nil {
			state = sc.State
		}
		if state == string(tmux.AgentStateActive) {
			sawActive = true
		}
		if sawActive && state != "" && slices.Contains(until, state) {
			writeJSON(w, http.StatusOK, gridTerminalAwaitResp{
				Report:      state,
				Target:      strconv.FormatUint(gt.termID, 10),
				MuxID:       gt.muxID,
				TerminalID:  gt.termID,
				Incarnation: lastIncarnation,
				ElapsedMs:   time.Since(start).Milliseconds(),
			})
			return
		}
		if state == "" && req.File == "" {
			writeErrorCode(w, http.StatusConflict, "no_agent_state", fmt.Sprintf("terminal %d in mux %s has no agent state sidecar and no --file", gt.termID, gt.muxID))
			return
		}
		if !deadline.IsZero() && !s.now().Before(deadline) {
			writeJSON(w, http.StatusOK, gridTerminalAwaitResp{
				Report:      "running",
				Target:      strconv.FormatUint(gt.termID, 10),
				MuxID:       gt.muxID,
				TerminalID:  gt.termID,
				Incarnation: lastIncarnation,
				ElapsedMs:   time.Since(start).Milliseconds(),
			})
			return
		}

		select {
		case <-r.Context().Done():
			return
		case <-time.After(gridAwaitPollInterval):
		}
	}
}

type gridTerminalKillReq struct {
	Target              string `json:"target,omitempty"`
	MuxID               string `json:"mux_id,omitempty"`
	TerminalID          uint64 `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64 `json:"expected_incarnation,omitempty"`
	Force               bool   `json:"force,omitempty"`
}

// POST /api/grid/terminals/kill
func (s *Server) handleGridTerminalKill(w http.ResponseWriter, r *http.Request) {
	sv := s.requireGridService(w)
	if sv == nil {
		return
	}
	var req gridTerminalKillReq
	if !decodeGridBody(w, r, &req) {
		return
	}

	gt, err := resolveServerTerminalTarget(sv, req.Target, req.MuxID, req.TerminalID)
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), gridTerminalRPCTimeout)
	defer cancel()

	client, info, err := dialVerifiedGridTerminal(ctx, sv, gt, req.ExpectedIncarnation, gmux.DialOptions{})
	if err != nil {
		writeTerminalTargetError(w, err)
		return
	}
	defer client.Close()

	if !req.Force {
		if sc, _ := gridstore.ReadAgentState(sv.AgentStateDir(), gt.muxID, gt.termID); sc != nil {
			if sc.State == string(tmux.AgentStateActive) {
				writeErrorCode(w, http.StatusConflict, "agent_busy", fmt.Sprintf("refusing to kill terminal %d: agent is %s (use --force to kill anyway)", gt.termID, sc.State))
				return
			}
			if sc.State == string(tmux.AgentStateWaiting) {
				writeErrorCode(w, http.StatusConflict, "agent_waiting", fmt.Sprintf("refusing to kill terminal %d: agent is %s (use --force to kill anyway)", gt.termID, sc.State))
				return
			}
		}
	}

	if err := client.CloseTerminal(ctx, info.Ref, true); err != nil {
		writeErrorCode(w, http.StatusBadGateway, "kill_failed", fmt.Sprintf("close terminal: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"report":      "killed",
		"target":      strconv.FormatUint(gt.termID, 10),
		"mux_id":      gt.muxID,
		"terminal_id": gt.termID,
		"incarnation": info.Ref.Incarnation,
	})
}
