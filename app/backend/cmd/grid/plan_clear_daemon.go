package main

import (
	"context"
	"errors"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/planmachine"
	"grid/internal/tabaddr"
	"grid/internal/validate"
)

type planWoke struct {
	Workspace string `json:"workspace"`
	Loop      *bool  `json:"loop,omitempty"`
}

// planReceipt is the outcome of an answer, reject, retry, or state move.
type planReceipt struct {
	Issue      string     `json:"issue"`
	State      string     `json:"state"`
	Woke       []planWoke `json:"woke"`
	Unreadable []string   `json:"unreadable,omitempty"`
}

type planTabReceipt struct {
	Server    string `json:"server"`
	Session   string `json:"session"`
	WindowID  string `json:"window_id"`
	Workspace string `json:"workspace,omitempty"`
	TabID     string `json:"tab_id,omitempty"`
	SurfaceID string `json:"surface_id,omitempty"`
	Created   bool   `json:"created"`
	URL       string `json:"url"`
}

func planIssueKey(raw string) (string, error) {
	key := strings.ToUpper(strings.TrimSpace(raw))
	if msg := validate.ValidateIssueKey(key); msg != "" {
		return "", usageError(errors.New(msg))
	}
	return key, nil
}

func toPlanWokes(in []gridclient.PlanWake) []planWoke {
	out := make([]planWoke, 0, len(in))
	for _, w := range in {
		loop := w.Loop
		out = append(out, planWoke{Workspace: w.Workspace, Loop: &loop})
	}
	return out
}

func answerPlanIssueWithClient(ctx context.Context, client *gridclient.Client, accountFlag, slug, key string, answer planmachine.Answer) (planReceipt, error) {
	resp, err := client.AnswerPlanIssue(ctx, slug, key, answer.Result, answer.Gist, accountFlag)
	if err != nil {
		return planReceipt{}, err
	}
	return planReceipt{
		Issue:      resp.Issue,
		State:      resp.State,
		Woke:       toPlanWokes(resp.Woke),
		Unreadable: resp.Unreadable,
	}, nil
}

func rejectPlanIssueWithClient(ctx context.Context, client *gridclient.Client, accountFlag, slug, key, reason string) (planReceipt, error) {
	resp, err := client.RejectPlanIssue(ctx, slug, key, reason, accountFlag)
	if err != nil {
		return planReceipt{}, err
	}
	return planReceipt{
		Issue:      resp.Issue,
		State:      resp.State,
		Woke:       toPlanWokes(resp.Woke),
		Unreadable: resp.Unreadable,
	}, nil
}

func movePlanIssueStateWithClient(ctx context.Context, client *gridclient.Client, accountFlag, slug, key, state string) (planReceipt, error) {
	resp, err := client.SetPlanIssueState(ctx, slug, key, state, accountFlag)
	if err != nil {
		return planReceipt{}, err
	}
	return planReceipt{
		Issue:      resp.Issue,
		State:      resp.State,
		Woke:       toPlanWokes(resp.Woke),
		Unreadable: resp.Unreadable,
	}, nil
}

func chartPlanTabWithClient(ctx context.Context, client *gridclient.Client, accountFlag, slug, key, workspace string) (planTabReceipt, error) {
	req := gridclient.PlanChartRequest{
		Server:    workspace,
		Workspace: workspace,
	}
	resp, err := client.ChartPlanIssue(ctx, slug, key, req, accountFlag)
	if err != nil {
		return planTabReceipt{}, err
	}
	u := resp.URL
	origin := strings.TrimRight(client.Target().Origin, "/")
	if resp.TabID != "" {
		ws := resp.Workspace
		if ws == "" {
			ws = resp.Server
		}
		if full, ferr := tabaddr.FormatCanonicalGridURL(origin, ws, resp.TabID, resp.SurfaceID); ferr == nil {
			u = full
		} else if u == "" {
			u = "/workspace/" + ws + "/" + resp.TabID
			if resp.SurfaceID != "" {
				u += "#" + resp.SurfaceID
			}
		}
	} else if resp.URL == "" && resp.WindowID != "" {
		u = formatLocalTabURL(origin, resp.Server, resp.WindowID)
	} else if strings.HasPrefix(u, "/") && origin != "" {
		u = origin + u
	}
	return planTabReceipt{
		Server:    resp.Server,
		Session:   resp.Session,
		WindowID:  resp.WindowID,
		Workspace: resp.Workspace,
		TabID:     resp.TabID,
		SurfaceID: resp.SurfaceID,
		Created:   resp.Created,
		URL:       u,
	}, nil
}

func printReceipt(sink outputSink, r planReceipt) {
	noun := "workspaces"
	if len(r.Woke) == 1 {
		noun = "workspace"
	}
	sink.Dataf("✓ %s %s · %d %s woken\n", r.Issue, r.State, len(r.Woke), noun)
	for _, w := range r.Woke {
		if w.Loop != nil && !*w.Loop {
			sink.Notef("%s has no running loop: later waves will not start by themselves\n", w.Workspace)
		}
	}
	if len(r.Unreadable) > 0 {
		sink.Notef("not woken, their binding is unreadable: %s\n", strings.Join(r.Unreadable, ", "))
	}
}
