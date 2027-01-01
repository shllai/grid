package api

import (
	"net/http"
	"testing"
	"time"

	"grid/internal/operator"
)

func TestPlanGet_PropagatesIssueTimestampsAndDispatchedAt(t *testing.T) {
	rig := newPlanRig(t)

	tCreated := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	tStarted := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	tCompleted := time.Date(2026, 12, 30, 9, 23, 0, 0, time.UTC)
	tInstantDone := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	rig.linear.issues = []*fakeIssue{
		{
			key:       "SHL-10",
			title:     "Running with attempt",
			kind:      "build",
			state:     "In Progress",
			repo:      "grid",
			createdAt: tCreated,
			startedAt: &tStarted,
		},
		{
			key:       "SHL-11",
			title:     "Running legacy AddedAt only",
			kind:      "build",
			state:     "In Progress",
			repo:      "grid",
			createdAt: tCreated,
		},
		{
			key:         "SHL-12",
			title:       "Completed normally",
			kind:        "build",
			state:       "Done",
			repo:        "grid",
			createdAt:   tCreated,
			startedAt:   &tStarted,
			completedAt: &tCompleted,
		},
		{
			key:         "SHL-13",
			title:       "Instant done without startedAt",
			kind:        "decision",
			state:       "Done",
			createdAt:   tCreated,
			startedAt:   nil,
			completedAt: &tInstantDone,
		},
	}

	rig.srv.plans.operatorAttempts = func() ([]operator.Attempt, error) {
		return []operator.Attempt{
			{
				ID:           "att-10",
				PlanKey:      operator.PlanKey{Org: "x", Project: planSlug},
				IssueKey:     "SHL-10",
				Repo:         "/repos/grid",
				DispatchedAt: "2026-12-30T09:15:00Z",
				AddedAt:      "2026-12-30T09:05:00Z",
			},
			{
				ID:       "att-11",
				PlanKey:  operator.PlanKey{Org: "x", Project: planSlug},
				IssueKey: "SHL-11",
				Repo:     "/repos/grid",
				AddedAt:  "2026-12-30T09:30:00Z",
			},
		}, nil
	}

	status, body := rig.do(t, http.MethodGet, "/api/plans/"+planSlug, "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/plans/%s = %d, want 200 (body=%v)", planSlug, status, body)
	}

	rawIssues, ok := body["issues"].([]any)
	if !ok || len(rawIssues) != 4 {
		t.Fatalf("expected 4 issues, got %#v", body["issues"])
	}
	byKey := map[string]map[string]any{}
	for _, raw := range rawIssues {
		m := raw.(map[string]any)
		byKey[m["identifier"].(string)] = m
	}

	// SHL-10: active with created_at, started_at, dispatched_at (prefers DispatchedAt over AddedAt), no completed_at.
	i10 := byKey["SHL-10"]
	if got := i10["created_at"]; got != "2026-12-30T08:00:00Z" {
		t.Errorf("SHL-10 created_at = %v, want 2026-12-30T08:00:00Z", got)
	}
	if got := i10["started_at"]; got != "2026-12-30T09:00:00Z" {
		t.Errorf("SHL-10 started_at = %v, want 2026-12-30T09:00:00Z", got)
	}
	if got := i10["dispatched_at"]; got != "2026-12-30T09:15:00Z" {
		t.Errorf("SHL-10 dispatched_at = %v, want 2026-12-30T09:15:00Z", got)
	}
	if _, exists := i10["completed_at"]; exists {
		t.Errorf("SHL-10 completed_at should be omitted, got %v", i10["completed_at"])
	}

	// SHL-11: absent started_at, dispatched_at falls back to AddedAt.
	i11 := byKey["SHL-11"]
	if _, exists := i11["started_at"]; exists {
		t.Errorf("SHL-11 started_at should be omitted, got %v", i11["started_at"])
	}
	if got := i11["dispatched_at"]; got != "2026-12-30T09:30:00Z" {
		t.Errorf("SHL-11 dispatched_at = %v, want 2026-12-30T09:30:00Z", got)
	}

	// SHL-12: Done with both started_at and completed_at, no attempt -> dispatched_at omitted.
	i12 := byKey["SHL-12"]
	if got := i12["started_at"]; got != "2026-12-30T09:00:00Z" {
		t.Errorf("SHL-12 started_at = %v, want 2026-12-30T09:00:00Z", got)
	}
	if got := i12["completed_at"]; got != "2026-12-30T09:23:00Z" {
		t.Errorf("SHL-12 completed_at = %v, want 2026-12-30T09:23:00Z", got)
	}
	if _, exists := i12["dispatched_at"]; exists {
		t.Errorf("SHL-12 dispatched_at should be omitted, got %v", i12["dispatched_at"])
	}

	// SHL-13: instant-Done -> started_at omitted (must NOT fall back to created_at), completed_at present.
	i13 := byKey["SHL-13"]
	if got := i13["created_at"]; got != "2026-12-30T08:00:00Z" {
		t.Errorf("SHL-13 created_at = %v, want 2026-12-30T08:00:00Z", got)
	}
	if _, exists := i13["started_at"]; exists {
		t.Errorf("SHL-13 started_at should be omitted for instant-Done, got %v", i13["started_at"])
	}
	if got := i13["completed_at"]; got != "2026-12-30T10:00:00Z" {
		t.Errorf("SHL-13 completed_at = %v, want 2026-12-30T10:00:00Z", got)
	}
}
