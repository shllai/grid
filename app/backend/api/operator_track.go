package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"grid/internal/cron"
	"grid/internal/daemon"
	"grid/internal/operator"
	"grid/internal/tmux"
	"grid/internal/validate"
)

const (
	operatorCheckOpTimeout = 90 * time.Second
	operatorTrackBodyLimit = 256 * 1024
)

func writeOperatorTrackError(w http.ResponseWriter, err error) {
	var inv *operator.InvalidError
	switch {
	case errors.As(err, &inv):
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, operator.ErrBusy):
		writeErrorCode(w, http.StatusConflict, "busy", err.Error())
	case strings.HasPrefix(err.Error(), "no tracked item "):
		writeErrorCode(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeErrorCode(w, http.StatusInternalServerError, "operational_error", err.Error())
	}
}

func decodeOperatorTrackBody(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, operatorTrackBodyLimit)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil || (optional && strings.Contains(err.Error(), "EOF")) {
		return true
	}
	writeErrorCode(w, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
	return false
}

// handleOperatorTrackGet serves GET /api/operator/track?workspace=&id=&kind=.
func (s *Server) handleOperatorTrackGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := strings.TrimSpace(q.Get("id"))
	ws := strings.TrimSpace(q.Get("workspace"))
	if ws == "" {
		ws = strings.TrimSpace(q.Get("server"))
	}
	if ws != "" {
		if msg := validate.ValidateServerName(ws); msg != "" {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
			return
		}
	}

	statePath, err := s.operatorStatePath(r.Context(), ws)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}

	if id != "" {
		_, attempt, watch, err := operator.Show(statePath, id)
		if err != nil {
			writeOperatorTrackError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"attempt": attempt,
			"watch":   watch,
		})
		return
	}

	var wk operator.WatchKind
	if kindStr := strings.TrimSpace(q.Get("kind")); kindStr != "" {
		parsed, kerr := operator.ParseWatchKind(kindStr)
		if kerr != nil {
			writeOperatorTrackError(w, kerr)
			return
		}
		wk = parsed
	}
	_, attempts, watches, err := operator.List(statePath, ws, wk)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"attempts": attempts,
		"watches":  watches,
	})
}

type operatorTrackAddBody struct {
	ID         string                 `json:"id"`
	Workspace  string                 `json:"workspace"`
	Server     string                 `json:"server"`
	Kind       string                 `json:"kind"`
	Probe      string                 `json:"probe"`
	Argv       []string               `json:"argv"`
	Fields     []string               `json:"fields"`
	CheckEvery string                 `json:"check_every"`
	DoneWhen   *string                `json:"done_when"`
	Then       *string                `json:"then"`
	Scope      map[string]interface{} `json:"scope"`
	Text       string                 `json:"text"`
	TextSet    bool                   `json:"text_set"`
	By         string                 `json:"by"`
	PaneSugar  map[string]string      `json:"pane_sugar"`
}

// handleOperatorTrackAdd serves POST /api/operator/track/add.
func (s *Server) handleOperatorTrackAdd(w http.ResponseWriter, r *http.Request) {
	var body operatorTrackAddBody
	if !decodeOperatorTrackBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Kind) == "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("kind is required (valid: %s)", operator.WatchKindNames))
		return
	}
	wk, err := operator.ParseWatchKind(body.Kind)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	ws := strings.TrimSpace(body.Workspace)
	if ws == "" {
		ws = strings.TrimSpace(body.Server)
	}
	if ws != "" {
		if msg := validate.ValidateServerName(ws); msg != "" {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		if ws == daemon.ActiveServerSocket() {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("%s is the system server; select a target workspace", ws))
			return
		}
	}
	if wk == operator.WatchKindPane && ws == "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "workspace is required for kind pane")
		return
	}

	statePath, err := s.operatorStatePath(r.Context(), ws)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	spec := operator.AddSpec{
		ID:         body.ID,
		Workspace:  ws,
		Kind:       wk,
		Server:     ws,
		Probe:      body.Probe,
		Argv:       body.Argv,
		Fields:     body.Fields,
		CheckEvery: body.CheckEvery,
		DoneWhen:   body.DoneWhen,
		Then:       body.Then,
		Scope:      body.Scope,
		Text:       body.Text,
		TextSet:    body.TextSet || body.Text != "",
		By:         body.By,
		PaneSugar:  body.PaneSugar,
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), operatorCheckOpTimeout)
	defer cancel()
	if err := operator.Add(ctx, statePath, spec); err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	s.WakeSSE(ws)
	writeJSON(w, http.StatusOK, map[string]any{"id": body.ID, "action": "added"})
}

type operatorTrackUpdateBody struct {
	ID         string                 `json:"id"`
	Workspace  string                 `json:"workspace"`
	Server     string                 `json:"server"`
	CheckEvery *string                `json:"check_every"`
	DoneWhen   *string                `json:"done_when"`
	Then       *string                `json:"then"`
	Scope      map[string]interface{} `json:"scope"`
}

// handleOperatorTrackUpdate serves POST /api/operator/track/update.
func (s *Server) handleOperatorTrackUpdate(w http.ResponseWriter, r *http.Request) {
	var body operatorTrackUpdateBody
	if !decodeOperatorTrackBody(w, r, &body, false) {
		return
	}
	if body.CheckEvery == nil && body.DoneWhen == nil && body.Then == nil && body.Scope == nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "nothing to update: pass at least one of check_every, done_when, then, scope")
		return
	}
	ws := strings.TrimSpace(body.Workspace)
	if ws == "" {
		ws = strings.TrimSpace(body.Server)
	}
	if ws != "" {
		if msg := validate.ValidateServerName(ws); msg != "" {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
			return
		}
	}
	statePath, err := s.operatorStatePath(r.Context(), ws)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), operatorCheckOpTimeout)
	defer cancel()
	err = operator.Update(ctx, statePath, operator.UpdateSpec{
		ID:         body.ID,
		Server:     ws,
		CheckEvery: body.CheckEvery,
		DoneWhen:   body.DoneWhen,
		Then:       body.Then,
		Scope:      body.Scope,
	})
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	s.WakeSSE(ws)
	writeJSON(w, http.StatusOK, map[string]any{"id": body.ID, "action": "updated"})
}

type operatorTrackObserveBody struct {
	ID     string                 `json:"id"`
	Fields map[string]interface{} `json:"fields"`
	Failed bool                   `json:"failed"`
	Seen   []string               `json:"seen"`
}

// handleOperatorTrackObserve serves POST /api/operator/track/observe.
func (s *Server) handleOperatorTrackObserve(w http.ResponseWriter, r *http.Request) {
	var body operatorTrackObserveBody
	if !decodeOperatorTrackBody(w, r, &body, false) {
		return
	}
	if !body.Failed && body.Fields == nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "observe requires either fields or failed=true")
		return
	}
	if body.Failed && body.Fields != nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "observe accepts either fields or failed=true, not both")
		return
	}
	statePath, err := s.operatorStatePath(r.Context(), "")
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	if err := operator.Observe(statePath, operator.ObserveSpec{
		ID:     body.ID,
		Fields: body.Fields,
		Failed: body.Failed,
		Seen:   body.Seen,
	}); err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	s.WakeSSE("")
	writeJSON(w, http.StatusOK, map[string]any{"id": body.ID, "action": "observed"})
}

type operatorTrackIDBody struct {
	ID string `json:"id"`
}

// handleOperatorTrackRm serves POST /api/operator/track/rm.
func (s *Server) handleOperatorTrackRm(w http.ResponseWriter, r *http.Request) {
	var body operatorTrackIDBody
	if !decodeOperatorTrackBody(w, r, &body, false) {
		return
	}
	statePath, err := s.operatorStatePath(r.Context(), "")
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	if err := operator.Remove(statePath, body.ID); err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	s.WakeSSE("")
	writeJSON(w, http.StatusOK, map[string]any{"id": body.ID, "action": "removed"})
}

type operatorTrackNoteBody struct {
	ID   string `json:"id"`
	By   string `json:"by"`
	Text string `json:"text"`
}

// handleOperatorTrackNote serves POST /api/operator/track/note.
func (s *Server) handleOperatorTrackNote(w http.ResponseWriter, r *http.Request) {
	var body operatorTrackNoteBody
	if !decodeOperatorTrackBody(w, r, &body, false) {
		return
	}
	by := strings.TrimSpace(body.By)
	if by == "" {
		by = operator.ByUser
	}
	statePath, err := s.operatorStatePath(r.Context(), "")
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	if err := operator.AddNote(statePath, body.ID, by, body.Text); err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	s.WakeSSE("")
	writeJSON(w, http.StatusOK, map[string]any{"id": body.ID, "action": "noted"})
}

// handleOperatorTrackPause serves POST /api/operator/track/pause.
func (s *Server) handleOperatorTrackPause(w http.ResponseWriter, r *http.Request) {
	s.handleOperatorTrackPauseFlag(w, r, true)
}

// handleOperatorTrackResume serves POST /api/operator/track/resume.
func (s *Server) handleOperatorTrackResume(w http.ResponseWriter, r *http.Request) {
	s.handleOperatorTrackPauseFlag(w, r, false)
}

func (s *Server) handleOperatorTrackPauseFlag(w http.ResponseWriter, r *http.Request, pause bool) {
	var body operatorTrackIDBody
	if !decodeOperatorTrackBody(w, r, &body, false) {
		return
	}
	statePath, err := s.operatorStatePath(r.Context(), "")
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	action := "resumed"
	op := operator.Resume
	if pause {
		action, op = "paused", operator.Pause
	}
	if err := op(statePath, body.ID); err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	s.WakeSSE("")
	writeJSON(w, http.StatusOK, map[string]any{"id": body.ID, "action": action})
}

type operatorCheckBody struct {
	Workspace string `json:"workspace"`
	Server    string `json:"server"`
}

// handleOperatorCheck serves POST /api/operator/check.
func (s *Server) handleOperatorCheck(w http.ResponseWriter, r *http.Request) {
	var body operatorCheckBody
	if !decodeOperatorTrackBody(w, r, &body, true) {
		return
	}
	ws := strings.TrimSpace(body.Workspace)
	if ws == "" {
		ws = strings.TrimSpace(body.Server)
	}
	statePath, err := s.operatorStatePath(r.Context(), ws)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), operatorCheckOpTimeout)
	defer cancel()

	if ws != "" {
		if msg := validate.ValidateServerName(ws); msg != "" {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		target := ws
		if target == operator.HostScope {
			target = ""
		}
		res, cerr := operator.CheckAt(ctx, statePath, target, operator.CheckOptions{})
		if cerr != nil {
			writeOperatorTrackError(w, cerr)
			return
		}
		if res.Changed {
			s.WakeSSE(ws)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"host_wide": false,
			"result":    res,
		})
		return
	}

	var servers []string
	seen := map[string]bool{}
	daemonSock := daemon.ActiveServerSocket()
	if listed, lerr := s.planListServers(ctx); lerr == nil {
		for _, srv := range listed {
			if srv == "" || srv == daemonSock || seen[srv] {
				continue
			}
			seen[srv] = true
			servers = append(servers, srv)
		}
	}
	sort.Strings(servers)

	res, cerr := operator.CheckHost(ctx, statePath, servers, operator.CheckOptions{})
	if cerr != nil {
		writeOperatorTrackError(w, cerr)
		return
	}
	if res.Changed {
		s.WakeSSE("")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host_wide":   true,
		"host_result": res,
	})
}

type operatorBriefBody struct {
	Workspace string                 `json:"workspace"`
	Server    string                 `json:"server"`
	Changed   []operator.ChangedItem `json:"changed"`
}

// handleOperatorBrief serves POST /api/operator/brief.
func (s *Server) handleOperatorBrief(w http.ResponseWriter, r *http.Request) {
	var body operatorBriefBody
	if !decodeOperatorTrackBody(w, r, &body, true) {
		return
	}
	ws := strings.TrimSpace(body.Workspace)
	if ws == "" {
		ws = strings.TrimSpace(body.Server)
	}
	if ws == "" {
		ws = operator.HostScope
	} else if msg := validate.ValidateServerName(ws); msg != "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
		return
	}

	statePath, err := s.operatorStatePath(r.Context(), ws)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	st, err := operator.Load(statePath)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	var paneWindows map[string]string
	if ws != operator.HostScope {
		if listed, lerr := tmux.ListPaneWindows(r.Context(), ws); lerr == nil {
			paneWindows = listed
		}
	}
	brief := operator.RenderBrief(operator.BriefInput{
		State:           st,
		Server:          ws,
		Now:             s.now(),
		Changed:         body.Changed,
		CanonicalOrigin: s.CanonicalOrigin(),
		PaneWindows:     paneWindows,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"server": ws,
		"brief":  brief,
	})
}

type operatorAdoptBody struct {
	Workspace string `json:"workspace"`
	Server    string `json:"server"`
	Source    string `json:"source"`
	DryRun    bool   `json:"dry_run"`
}

// handleOperatorAdopt serves POST /api/operator/adopt.
func (s *Server) handleOperatorAdopt(w http.ResponseWriter, r *http.Request) {
	var body operatorAdoptBody
	if !decodeOperatorTrackBody(w, r, &body, true) {
		return
	}
	ws := strings.TrimSpace(body.Workspace)
	if ws == "" {
		ws = strings.TrimSpace(body.Server)
	}
	if ws == "" {
		ws = operator.DefaultServer
	} else if msg := validate.ValidateServerName(ws); msg != "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if ws == daemon.ActiveServerSocket() {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("%s is the system server; select a target workspace", ws))
		return
	}

	target, err := s.operatorStatePath(r.Context(), ws)
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	source := strings.TrimSpace(body.Source)
	if source == "" {
		sock, _ := tmux.SocketPath(r.Context(), ws)
		source, err = cron.FabOperatorStatePath(cron.FabOperatorSlug(sock))
		if err != nil {
			writeOperatorTrackError(w, err)
			return
		}
	}

	res, err := operator.Adopt(source, target, ws, body.DryRun)
	if errors.Is(err, operator.ErrNoSource) {
		writeJSON(w, http.StatusOK, map[string]any{
			"no_source": true,
			"source":    source,
			"result":    res,
		})
		return
	}
	if err != nil {
		writeOperatorTrackError(w, err)
		return
	}
	if !body.DryRun && len(res.Adopted) > 0 {
		s.WakeSSE(ws)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"no_source": false,
		"source":    source,
		"result":    res,
	})
}
