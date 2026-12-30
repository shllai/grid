package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"grid/internal/autopilot"
	"grid/internal/cron"
	"grid/internal/daemon"
	"grid/internal/operator"
	"grid/internal/serverruntime"
	"grid/internal/settings"
	"grid/internal/validate"
)

const (
	autopilotBodyLimit = 1 << 20
	autopilotOpTimeout = 120 * time.Second
)

// SetAutopilotEnvFn overrides autopilot.Env construction (for tests).
func (s *Server) SetAutopilotEnvFn(fn func(ctx context.Context, workspace string, dryRun bool) (autopilot.Env, error)) {
	s.autopilotEnvFn = fn
}

func (s *Server) autopilotEnvFor(ctx context.Context, workspace string, dryRun bool) (autopilot.Env, error) {
	if s.autopilotEnvFn != nil {
		return s.autopilotEnvFn(ctx, workspace, dryRun)
	}
	statePath, err := s.operatorStatePath(ctx, workspace)
	if err != nil {
		return autopilot.Env{}, err
	}
	sv := s.getGridService()
	if sv == nil {
		return autopilot.Env{}, errors.New("grid service unavailable")
	}
	return serverruntime.NewGridAutopilotEnv(serverruntime.GridAutopilotEnvOptions{
		Service:   sv,
		Workspace: workspace,
		StatePath: statePath,
		DryRun:    dryRun,
		Origin:    s.CanonicalOrigin(),
		Notify: func(nCtx context.Context, title, body string) {
			s.Notify(nCtx, title, body, "")
		},
		ReportPlanDone: func(_ context.Context, ev autopilot.PlanDone) error {
			dir, cerr := s.cronDir()
			if cerr != nil {
				return cerr
			}
			return cron.AppendEvent(dir, workspace, cron.Event{
				ID:    ev.ID,
				Kind:  cron.EventPlanDone,
				Group: ev.Group,
				Items: ev.Items,
				PRs:   ev.PRs,
			})
		},
	}), nil
}

func (s *Server) validateAutopilotWorkspace(w http.ResponseWriter, raw string) (string, bool) {
	ws := strings.TrimSpace(raw)
	if ws == "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "workspace is required")
		return "", false
	}
	if msg := validate.ValidateServerName(ws); msg != "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
		return "", false
	}
	if ws == daemon.ActiveServerSocket() {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("%s is the system server; select a target workspace", ws))
		return "", false
	}
	if sv := s.getGridService(); sv != nil {
		if wsID, err := sv.Store().ResolveWorkspaceID(ws); err == nil {
			if doc, rerr := sv.Store().ReadWorkspace(wsID); rerr == nil {
				if doc.Protected {
					writeErrorCode(w, http.StatusForbidden, "protected", fmt.Sprintf("workspace %q is protected", doc.Slug))
					return "", false
				}
				return doc.Slug, true
			}
		}
	}
	return ws, true
}

func writeAutopilotError(w http.ResponseWriter, err error) {
	var inv *autopilot.InvalidError
	var opInv *operator.InvalidError
	switch {
	case errors.Is(err, autopilot.ErrQueueBusy):
		writeErrorCode(w, http.StatusConflict, "busy", err.Error())
	case errors.Is(err, operator.ErrBusy):
		writeErrorCode(w, http.StatusConflict, "busy", err.Error())
	case errors.As(err, &inv), errors.As(err, &opInv):
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		writeErrorCode(w, http.StatusInternalServerError, "operational_error", err.Error())
	}
}

func decodeAutopilotBody(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, autopilotBodyLimit)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil || (optional && errors.Is(err, io.EOF)) {
		return true
	}
	writeErrorCode(w, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
	return false
}

// handleAutopilotStatus serves GET /api/operator/autopilot/status?workspace=<ws>.
func (s *Server) handleAutopilotStatus(w http.ResponseWriter, r *http.Request) {
	ws := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if ws == "" {
		ws = strings.TrimSpace(r.URL.Query().Get("server"))
	}
	if ws != "" {
		if msg := validate.ValidateServerName(ws); msg != "" {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", msg)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), autopilotOpTimeout)
	defer cancel()

	var (
		res autopilot.StatusResult
		err error
	)
	if ws != "" {
		env, envErr := s.autopilotEnvFor(ctx, ws, true)
		if envErr != nil {
			writeAutopilotError(w, envErr)
			return
		}
		res, err = autopilot.Status(ctx, env)
	} else {
		statePath, pathErr := s.operatorStatePath(ctx, "")
		if pathErr != nil {
			writeAutopilotError(w, pathErr)
			return
		}
		res, err = autopilot.StatusHost(ctx, statePath, func(workspace string) (autopilot.Env, error) {
			return s.autopilotEnvFor(ctx, workspace, true)
		})
	}
	if err != nil {
		// Status returns derived items alongside partial gh lookup errors; include items on error.
		var inv *autopilot.InvalidError
		var opInv *operator.InvalidError
		if errors.As(err, &inv) || errors.As(err, &opInv) {
			writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":  err.Error(),
			"code":   "operational_error",
			"result": res,
		})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type autopilotQueueBody struct {
	Workspace string          `json:"workspace"`
	Server    string          `json:"server"`
	Entries   json.RawMessage `json:"entries"`
	Mode      string          `json:"mode"`
	ModeSet   bool            `json:"mode_set"`
	Group     string          `json:"group"`
	GroupSet  bool            `json:"group_set"`
	DryRun    bool            `json:"dry_run"`
}

// handleAutopilotQueue serves POST /api/operator/autopilot/queue.
func (s *Server) handleAutopilotQueue(w http.ResponseWriter, r *http.Request) {
	var body autopilotQueueBody
	if !decodeAutopilotBody(w, r, &body, false) {
		return
	}
	wsRaw := body.Workspace
	if wsRaw == "" {
		wsRaw = body.Server
	}
	ws, ok := s.validateAutopilotWorkspace(w, wsRaw)
	if !ok {
		return
	}
	if len(body.Entries) == 0 {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "entries must be a JSON array")
		return
	}
	entries, err := autopilot.ParseEntries(body.Entries)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), autopilotOpTimeout)
	defer cancel()

	env, err := s.autopilotEnvFor(ctx, ws, body.DryRun)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	qOpts := autopilot.QueueOptions{
		Mode:     body.Mode,
		ModeSet:  body.ModeSet || body.Mode != "",
		Group:    body.Group,
		GroupSet: body.GroupSet || body.Group != "",
	}
	rec, err := autopilot.Enqueue(ctx, env, entries, qOpts, settings.Load().OperatorMergeMode)
	if err != nil {
		if errors.Is(err, autopilot.ErrQueueBusy) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":  err.Error(),
				"code":   "busy",
				"result": rec,
			})
			return
		}
		writeAutopilotError(w, err)
		return
	}
	if !body.DryRun {
		s.WakeSSE(ws)
	}
	writeJSON(w, http.StatusOK, rec)
}

type autopilotWorkspaceBody struct {
	Workspace string `json:"workspace"`
	Server    string `json:"server"`
	DryRun    bool   `json:"dry_run"`
	ID        string `json:"id"`
}

// handleAutopilotStep serves POST /api/operator/autopilot/step.
func (s *Server) handleAutopilotStep(w http.ResponseWriter, r *http.Request) {
	var body autopilotWorkspaceBody
	if !decodeAutopilotBody(w, r, &body, false) {
		return
	}
	wsRaw := body.Workspace
	if wsRaw == "" {
		wsRaw = body.Server
	}
	ws, ok := s.validateAutopilotWorkspace(w, wsRaw)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), autopilotOpTimeout)
	defer cancel()
	env, err := s.autopilotEnvFor(ctx, ws, body.DryRun)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	res, err := autopilot.Step(ctx, env)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	if !body.DryRun && res != nil && !res.Busy && (len(res.Actions) > 0 || len(res.Escalations) > 0) {
		s.WakeSSE(ws)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleAutopilotStop serves POST /api/operator/autopilot/stop.
func (s *Server) handleAutopilotStop(w http.ResponseWriter, r *http.Request) {
	var body autopilotWorkspaceBody
	if !decodeAutopilotBody(w, r, &body, false) {
		return
	}
	wsRaw := body.Workspace
	if wsRaw == "" {
		wsRaw = body.Server
	}
	ws, ok := s.validateAutopilotWorkspace(w, wsRaw)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), autopilotOpTimeout)
	defer cancel()
	env, err := s.autopilotEnvFor(ctx, ws, false)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	res, err := autopilot.Stop(ctx, env)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	if res != nil && !res.Busy {
		s.WakeSSE(ws)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleAutopilotRemove serves POST /api/operator/autopilot/rm.
func (s *Server) handleAutopilotRemove(w http.ResponseWriter, r *http.Request) {
	s.handleAutopilotItemOp(w, r, autopilot.Remove)
}

// handleAutopilotResume serves POST /api/operator/autopilot/resume.
func (s *Server) handleAutopilotResume(w http.ResponseWriter, r *http.Request) {
	s.handleAutopilotItemOp(w, r, autopilot.Resume)
}

// handleAutopilotPause serves POST /api/operator/autopilot/pause.
func (s *Server) handleAutopilotPause(w http.ResponseWriter, r *http.Request) {
	s.handleAutopilotItemOp(w, r, autopilot.Pause)
}

func (s *Server) handleAutopilotItemOp(
	w http.ResponseWriter,
	r *http.Request,
	op func(context.Context, autopilot.Env, string) (*autopilot.StepResult, error),
) {
	var body autopilotWorkspaceBody
	if !decodeAutopilotBody(w, r, &body, false) {
		return
	}
	wsRaw := body.Workspace
	if wsRaw == "" {
		wsRaw = body.Server
	}
	ws, ok := s.validateAutopilotWorkspace(w, wsRaw)
	if !ok {
		return
	}
	if strings.TrimSpace(body.ID) == "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "id is required")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), autopilotOpTimeout)
	defer cancel()
	env, err := s.autopilotEnvFor(ctx, ws, false)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	res, err := op(ctx, env, body.ID)
	if err != nil {
		writeAutopilotError(w, err)
		return
	}
	if res != nil && !res.Busy {
		s.WakeSSE(ws)
	}
	writeJSON(w, http.StatusOK, res)
}
