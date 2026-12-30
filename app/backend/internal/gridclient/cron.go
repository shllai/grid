package gridclient

import (
	"context"
	"net/url"
)

// CronScheduleWire is the JSON schedule shape for /api/cron/*.
type CronScheduleWire struct {
	Kind     string `json:"kind"`
	Interval string `json:"interval,omitempty"`
	Min      string `json:"min,omitempty"`
	Max      string `json:"max,omitempty"`
	Expr     string `json:"expr,omitempty"`
	CatchUp  string `json:"catchUp,omitempty"`
	At       int64  `json:"at,omitempty"`
	In       string `json:"in,omitempty"`
}

// CronWakeOnWire is the JSON wakeOn shape for /api/cron/*.
type CronWakeOnWire struct {
	Event    string `json:"event"`
	Scope    string `json:"scope,omitempty"`
	Group    string `json:"group,omitempty"`
	Debounce string `json:"debounce,omitempty"`
}

// CronTargetWire is the JSON target shape for /api/cron/*.
type CronTargetWire struct {
	Kind    string `json:"kind"`
	Role    string `json:"role,omitempty"`
	Session string `json:"session,omitempty"`
	Pane    string `json:"pane,omitempty"`
	Server  string `json:"server,omitempty"`
}

// CronCreatedByWire is the JSON createdBy shape for /api/cron/*.
type CronCreatedByWire struct {
	Session string `json:"session,omitempty"`
	Pane    string `json:"pane,omitempty"`
	At      int64  `json:"at,omitempty"`
}

// CronEntryWire is the GET /api/cron and POST /api/cron/{create,edit} entry shape.
type CronEntryWire struct {
	Server        string             `json:"server,omitempty"`
	ID            string             `json:"id"`
	Name          string             `json:"name,omitempty"`
	Run           string             `json:"run,omitempty"`
	Schedule      CronScheduleWire   `json:"schedule"`
	WakeOn        *CronWakeOnWire    `json:"wakeOn,omitempty"`
	Target        CronTargetWire     `json:"target"`
	Payload       string             `json:"payload"`
	Deliver       string             `json:"deliver,omitempty"`
	IfAbsent      string             `json:"ifAbsent,omitempty"`
	Respawn       []string           `json:"respawn,omitempty"`
	FreshAfter    string             `json:"freshAfter,omitempty"`
	Pinned        bool               `json:"pinned,omitempty"`
	Muted         bool               `json:"muted,omitempty"`
	MutedUntil    int64              `json:"mutedUntil,omitempty"`
	CreatedBy     *CronCreatedByWire `json:"createdBy,omitempty"`
	LastFired     int64              `json:"lastFired"`
	NextFire      int64              `json:"nextFire,omitempty"`
	Rung          int                `json:"rung,omitempty"`
	Orphaned      bool               `json:"orphaned,omitempty"`
	OrphanedSince int64              `json:"orphanedSince,omitempty"`
	ExpiresAt     int64              `json:"expiresAt,omitempty"`
}

// CronDeliveryWire is one recent delivery row returned by GET /api/cron.
type CronDeliveryWire struct {
	Server       string `json:"server,omitempty"`
	TS           int64  `json:"ts"`
	Entry        string `json:"entry"`
	Name         string `json:"name,omitempty"`
	Target       string `json:"target"`
	TargetServer string `json:"targetServer,omitempty"`
	Reason       string `json:"reason"`
	Outcome      string `json:"outcome"`
	Late         int64  `json:"late,omitempty"`
	Event        string `json:"event,omitempty"`
	Run          string `json:"run,omitempty"`
	RunLog       string `json:"runLog,omitempty"`
	Transcript   string `json:"transcript,omitempty"`
}

// CronDiagWire is a tolerant-load diagnostic returned on GET /api/cron.
type CronDiagWire struct {
	Server  string `json:"server,omitempty"`
	EntryID string `json:"entryId,omitempty"`
	Reason  string `json:"reason"`
	Detail  string `json:"detail,omitempty"`
}

// CronListResponse is the GET /api/cron payload.
type CronListResponse struct {
	Entries    []CronEntryWire    `json:"entries"`
	Deliveries []CronDeliveryWire `json:"deliveries"`
	Diags      []CronDiagWire     `json:"diags,omitempty"`
}

// CronCreateRequest configures POST /api/cron/create.
type CronCreateRequest struct {
	Name       string             `json:"name,omitempty"`
	Schedule   CronScheduleWire   `json:"schedule"`
	WakeOn     *CronWakeOnWire    `json:"wakeOn,omitempty"`
	Target     CronTargetWire     `json:"target"`
	Payload    string             `json:"payload"`
	Deliver    string             `json:"deliver,omitempty"`
	IfAbsent   string             `json:"ifAbsent,omitempty"`
	Respawn    []string           `json:"respawn,omitempty"`
	FreshAfter string             `json:"freshAfter,omitempty"`
	Pinned     bool               `json:"pinned,omitempty"`
	CreatedBy  *CronCreatedByWire `json:"createdBy,omitempty"`
}

// CronMuteResponse is the POST /api/cron/mute response.
type CronMuteResponse struct {
	OK        bool   `json:"ok"`
	ID        string `json:"id"`
	Muted     bool   `json:"muted"`
	Until     string `json:"until,omitempty"`
	UntilUnix int64  `json:"untilUnix,omitempty"`
}

// CronTickResponse is the POST /api/cron/tick response.
type CronTickResponse struct {
	Servers int `json:"servers"`
	Fires   int `json:"fires"`
	Held    bool `json:"held"`
	Diags   []struct {
		Server  string `json:"server,omitempty"`
		EntryID string `json:"entryId,omitempty"`
		Reason  string `json:"reason"`
		Detail  string `json:"detail,omitempty"`
	} `json:"diags"`
}

func cronServerQuery(server string) string {
	if server == "" {
		return ""
	}
	return "?server=" + url.QueryEscape(server)
}

// CronList calls GET /api/cron?server=<server>.
func (c *Client) CronList(ctx context.Context, server string) (CronListResponse, error) {
	var out CronListResponse
	err := c.doGet(ctx, "/api/cron"+cronServerQuery(server), DeadlineRead, &out)
	return out, err
}

// CronCreate calls POST /api/cron/create?server=<server>.
func (c *Client) CronCreate(ctx context.Context, server string, req CronCreateRequest) (CronEntryWire, error) {
	var out CronEntryWire
	err := c.doPost(ctx, "/api/cron/create"+cronServerQuery(server), DeadlineMutate, req, &out)
	return out, err
}

// CronDelete calls POST /api/cron/delete?server=<server>.
func (c *Client) CronDelete(ctx context.Context, server, id string) error {
	return c.doPost(ctx, "/api/cron/delete"+cronServerQuery(server), DeadlineMutate, map[string]string{"id": id}, nil)
}

// CronMute calls POST /api/cron/mute?server=<server>.
func (c *Client) CronMute(ctx context.Context, server, id string, muted bool, forDur string) (CronMuteResponse, error) {
	var out CronMuteResponse
	err := c.doPost(ctx, "/api/cron/mute"+cronServerQuery(server), DeadlineMutate, map[string]any{
		"id":    id,
		"muted": muted,
		"for":   forDur,
	}, &out)
	return out, err
}

// CronPin calls POST /api/cron/pin?server=<server>.
func (c *Client) CronPin(ctx context.Context, server, id string, pinned bool) error {
	return c.doPost(ctx, "/api/cron/pin"+cronServerQuery(server), DeadlineMutate, map[string]any{
		"id":     id,
		"pinned": pinned,
	}, nil)
}

// CronEdit calls POST /api/cron/edit?server=<server> with a partial-merge body.
func (c *Client) CronEdit(ctx context.Context, server string, body map[string]any) (CronEntryWire, error) {
	var out CronEntryWire
	err := c.doPost(ctx, "/api/cron/edit"+cronServerQuery(server), DeadlineMutate, body, &out)
	return out, err
}

// CronTick calls POST /api/cron/tick.
func (c *Client) CronTick(ctx context.Context) (CronTickResponse, error) {
	var out CronTickResponse
	err := c.doPost(ctx, "/api/cron/tick", DeadlineCronTick, nil, &out)
	return out, err
}
