package gridclient

import (
	"context"
	"encoding/json"
	"net/url"

	"grid/internal/autopilot"
	"grid/internal/operator"
)

// AutopilotQueueRequest configures POST /api/operator/autopilot/queue.
type AutopilotQueueRequest struct {
	Workspace string          `json:"workspace"`
	Entries   json.RawMessage `json:"entries"`
	Mode      string          `json:"mode,omitempty"`
	ModeSet   bool            `json:"mode_set,omitempty"`
	Group     string          `json:"group,omitempty"`
	GroupSet  bool            `json:"group_set,omitempty"`
	DryRun    bool            `json:"dry_run,omitempty"`
}

// AutopilotStatus calls GET /api/operator/autopilot/status.
func (c *Client) AutopilotStatus(ctx context.Context, workspace string) (autopilot.StatusResult, error) {
	path := "/api/operator/autopilot/status"
	if workspace != "" {
		path += "?workspace=" + url.QueryEscape(workspace)
	}
	var out autopilot.StatusResult
	err := c.doGet(ctx, path, DeadlineAutopilot, &out)
	return out, err
}

// AutopilotQueue calls POST /api/operator/autopilot/queue.
func (c *Client) AutopilotQueue(ctx context.Context, req AutopilotQueueRequest) (*autopilot.QueueReceipt, error) {
	var out autopilot.QueueReceipt
	err := c.doPost(ctx, "/api/operator/autopilot/queue", DeadlineAutopilot, req, &out)
	return &out, err
}

// AutopilotStep calls POST /api/operator/autopilot/step.
func (c *Client) AutopilotStep(ctx context.Context, workspace string, dryRun bool) (*autopilot.StepResult, error) {
	var out autopilot.StepResult
	err := c.doPost(ctx, "/api/operator/autopilot/step", DeadlineAutopilot, map[string]any{
		"workspace": workspace,
		"dry_run":   dryRun,
	}, &out)
	return &out, err
}

// AutopilotStop calls POST /api/operator/autopilot/stop.
func (c *Client) AutopilotStop(ctx context.Context, workspace string) (*autopilot.StepResult, error) {
	var out autopilot.StepResult
	err := c.doPost(ctx, "/api/operator/autopilot/stop", DeadlineAutopilot, map[string]any{"workspace": workspace}, &out)
	return &out, err
}

// AutopilotRemove calls POST /api/operator/autopilot/rm.
func (c *Client) AutopilotRemove(ctx context.Context, workspace, id string) (*autopilot.StepResult, error) {
	var out autopilot.StepResult
	err := c.doPost(ctx, "/api/operator/autopilot/rm", DeadlineAutopilot, map[string]any{"workspace": workspace, "id": id}, &out)
	return &out, err
}

// AutopilotResume calls POST /api/operator/autopilot/resume.
func (c *Client) AutopilotResume(ctx context.Context, workspace, id string) (*autopilot.StepResult, error) {
	var out autopilot.StepResult
	err := c.doPost(ctx, "/api/operator/autopilot/resume", DeadlineAutopilot, map[string]any{"workspace": workspace, "id": id}, &out)
	return &out, err
}

// AutopilotPause calls POST /api/operator/autopilot/pause.
func (c *Client) AutopilotPause(ctx context.Context, workspace, id string) (*autopilot.StepResult, error) {
	var out autopilot.StepResult
	err := c.doPost(ctx, "/api/operator/autopilot/pause", DeadlineAutopilot, map[string]any{"workspace": workspace, "id": id}, &out)
	return &out, err
}

// OperatorTrackReceipt is the standard receipt returned by track mutations.
type OperatorTrackReceipt struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode,omitempty"`
}

// OperatorTrackListResponse is the GET /api/operator/track list payload.
type OperatorTrackListResponse struct {
	Attempts []operator.Attempt `json:"attempts"`
	Watches  []operator.Watch   `json:"watches"`
}

// OperatorTrackShowResponse is the GET /api/operator/track?id=... payload.
type OperatorTrackShowResponse struct {
	Attempt *operator.Attempt `json:"attempt,omitempty"`
	Watch   *operator.Watch   `json:"watch,omitempty"`
}

// OperatorTrackAddRequest configures POST /api/operator/track/add.
type OperatorTrackAddRequest struct {
	ID         string                 `json:"id"`
	Workspace  string                 `json:"workspace,omitempty"`
	Kind       string                 `json:"kind"`
	Probe      string                 `json:"probe,omitempty"`
	Argv       []string               `json:"argv,omitempty"`
	Fields     []string               `json:"fields,omitempty"`
	CheckEvery string                 `json:"check_every,omitempty"`
	DoneWhen   *string                `json:"done_when,omitempty"`
	Then       *string                `json:"then,omitempty"`
	Scope      map[string]interface{} `json:"scope,omitempty"`
	Text       string                 `json:"text,omitempty"`
	TextSet    bool                   `json:"text_set,omitempty"`
	By         string                 `json:"by,omitempty"`
	PaneSugar  map[string]string      `json:"pane_sugar,omitempty"`
}

// OperatorTrackUpdateRequest configures POST /api/operator/track/update.
type OperatorTrackUpdateRequest struct {
	ID         string                 `json:"id"`
	Workspace  string                 `json:"workspace,omitempty"`
	CheckEvery *string                `json:"check_every,omitempty"`
	DoneWhen   *string                `json:"done_when,omitempty"`
	Then       *string                `json:"then,omitempty"`
	Scope      map[string]interface{} `json:"scope,omitempty"`
}

// OperatorTrackObserveRequest configures POST /api/operator/track/observe.
type OperatorTrackObserveRequest struct {
	ID     string                 `json:"id"`
	Fields map[string]interface{} `json:"fields,omitempty"`
	Failed bool                   `json:"failed,omitempty"`
	Seen   []string               `json:"seen,omitempty"`
}

// OperatorTrackList calls GET /api/operator/track.
func (c *Client) OperatorTrackList(ctx context.Context, workspace, kind string) (OperatorTrackListResponse, error) {
	q := url.Values{}
	if workspace != "" {
		q.Set("workspace", workspace)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	path := "/api/operator/track"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out OperatorTrackListResponse
	err := c.doGet(ctx, path, DeadlineRead, &out)
	return out, err
}

// OperatorTrackShow calls GET /api/operator/track?id=<id>.
func (c *Client) OperatorTrackShow(ctx context.Context, id string) (OperatorTrackShowResponse, error) {
	var out OperatorTrackShowResponse
	err := c.doGet(ctx, "/api/operator/track?id="+url.QueryEscape(id), DeadlineRead, &out)
	return out, err
}

// OperatorTrackAdd calls POST /api/operator/track/add.
func (c *Client) OperatorTrackAdd(ctx context.Context, req OperatorTrackAddRequest) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/add", DeadlineMutate, req, &out)
	return out, err
}

// OperatorTrackUpdate calls POST /api/operator/track/update.
func (c *Client) OperatorTrackUpdate(ctx context.Context, req OperatorTrackUpdateRequest) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/update", DeadlineMutate, req, &out)
	return out, err
}

// OperatorTrackObserve calls POST /api/operator/track/observe.
func (c *Client) OperatorTrackObserve(ctx context.Context, req OperatorTrackObserveRequest) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/observe", DeadlineMutate, req, &out)
	return out, err
}

// OperatorTrackRemove calls POST /api/operator/track/rm.
func (c *Client) OperatorTrackRemove(ctx context.Context, id string) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/rm", DeadlineMutate, map[string]string{"id": id}, &out)
	return out, err
}

// OperatorTrackNote calls POST /api/operator/track/note.
func (c *Client) OperatorTrackNote(ctx context.Context, id, by, text string) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/note", DeadlineMutate, map[string]string{"id": id, "by": by, "text": text}, &out)
	return out, err
}

// OperatorTrackPause calls POST /api/operator/track/pause.
func (c *Client) OperatorTrackPause(ctx context.Context, id string) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/pause", DeadlineMutate, map[string]string{"id": id}, &out)
	return out, err
}

// OperatorTrackResume calls POST /api/operator/track/resume.
func (c *Client) OperatorTrackResume(ctx context.Context, id string) (OperatorTrackReceipt, error) {
	var out OperatorTrackReceipt
	err := c.doPost(ctx, "/api/operator/track/resume", DeadlineMutate, map[string]string{"id": id}, &out)
	return out, err
}

// OperatorCheckResponse is the POST /api/operator/check response.
type OperatorCheckResponse struct {
	HostWide   bool                      `json:"host_wide"`
	Result     *operator.CheckResult     `json:"result,omitempty"`
	HostResult *operator.HostCheckResult `json:"host_result,omitempty"`
}

// OperatorCheck calls POST /api/operator/check.
func (c *Client) OperatorCheck(ctx context.Context, workspace string) (OperatorCheckResponse, error) {
	var out OperatorCheckResponse
	err := c.doPost(ctx, "/api/operator/check", DeadlineAutopilot, map[string]string{"workspace": workspace}, &out)
	return out, err
}

// OperatorBriefResponse is the POST /api/operator/brief response.
type OperatorBriefResponse struct {
	Server string `json:"server"`
	Brief  string `json:"brief"`
}

// OperatorBrief calls POST /api/operator/brief.
func (c *Client) OperatorBrief(ctx context.Context, workspace string, changed []operator.ChangedItem) (OperatorBriefResponse, error) {
	var out OperatorBriefResponse
	err := c.doPost(ctx, "/api/operator/brief", DeadlineRead, map[string]any{
		"workspace": workspace,
		"changed":   changed,
	}, &out)
	return out, err
}

// OperatorAdoptResponse is the POST /api/operator/adopt response.
type OperatorAdoptResponse struct {
	NoSource bool                 `json:"no_source"`
	Source   string               `json:"source"`
	Result   operator.AdoptResult `json:"result"`
}

// OperatorAdopt calls POST /api/operator/adopt.
func (c *Client) OperatorAdopt(ctx context.Context, workspace, source string, dryRun bool) (OperatorAdoptResponse, error) {
	var out OperatorAdoptResponse
	err := c.doPost(ctx, "/api/operator/adopt", DeadlineMutate, map[string]any{
		"workspace": workspace,
		"source":    source,
		"dry_run":   dryRun,
	}, &out)
	return out, err
}

// OperatorWakeResponse is the POST /api/operator/wake response.
type OperatorWakeResponse struct {
	Server string `json:"server"`
	Reason string `json:"reason"`
	Loop   bool   `json:"loop"`
}

// OperatorWake calls POST /api/operator/wake.
func (c *Client) OperatorWake(ctx context.Context, server, reason string) (OperatorWakeResponse, error) {
	var out OperatorWakeResponse
	err := c.doPost(ctx, "/api/operator/wake", DeadlineMutate, map[string]string{
		"server": server,
		"reason": reason,
	}, &out)
	return out, err
}

// OperatorRequest calls POST /api/windows/{windowId}/operator-request or POST /api/operator-request.
func (c *Client) OperatorRequest(ctx context.Context, windowID, server, template, text, session string) (map[string]any, error) {
	path := "/api/operator-request"
	if windowID != "" {
		path = "/api/windows/" + url.PathEscape(windowID) + "/operator-request"
	}
	if server != "" {
		path += "?server=" + url.QueryEscape(server)
	}
	body := map[string]string{"template": template}
	if text != "" {
		body["text"] = text
	}
	if session != "" {
		body["session"] = session
	}
	var out map[string]any
	err := c.doPost(ctx, path, DeadlineMutate, body, &out)
	return out, err
}
