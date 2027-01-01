package autopilot

import (
	"testing"

	"grid/internal/operator"
)

func TestUpstreamResultSnapshotPersistenceAndSnapshotQueue(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj1"}
	h.env.PlanKey = pk
	foo := newRepo(t, "foo")
	snaps := map[string]UpstreamResultSnapshot{
		"SHL-10": {Hash: "abc123456789", Summary: "Use chi router"},
	}
	h.queue("", Entry{
		ID:              operator.AttemptID(pk, "SHL-11"),
		Repo:            foo.Dir,
		Task:            "build route",
		Plain:           true,
		UpstreamResults: snaps,
	})
	snaps["SHL-10"] = UpstreamResultSnapshot{Hash: "mutated"}

	items, err := SnapshotPlanQueue(h.env.StatePath, pk)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].IssueKey != "SHL-11" || items[0].PlanKey != pk {
		t.Fatalf("items = %+v", items)
	}
	got := items[0].UpstreamResults["SHL-10"]
	if got != (UpstreamResultSnapshot{Hash: "abc123456789", Summary: "Use chi router"}) {
		t.Fatalf("SnapshotQueue UpstreamResults = %+v", items[0].UpstreamResults)
	}
	if _, err := ParseEntries([]byte(`[{"id":"x","repo":"/tmp","task":"t","upstream_results":{}}]`)); err == nil {
		t.Fatal("ParseEntries accepted programmatic-only upstream_results from stdin JSON")
	}
}

func TestExecutionModeAndClaimFieldsPropagateToSnapshot(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj1"}
	h.env.PlanKey = pk
	foo := newRepo(t, "foo")
	id := operator.AttemptID(pk, "SHL-15")
	h.queue("", Entry{
		ID:            id,
		Repo:          foo.Dir,
		Task:          "investigate",
		Plain:         true,
		Deliverable:   DeliverableResult,
		ExecutionMode: "agent",
		AttemptSeq:    3,
		DispatchedAt:  "2026-12-31T11:00:00Z",
	})

	// Simulate claim/report fields persisted on Attempt in state.yaml.
	if err := operator.Mutate(h.env.StatePath, func(st *operator.State) error {
		idx := operator.IndexOfAttempt(st.Attempts, id)
		st.Attempts[idx].OperatorTabID = "tab_1234567890ab"
		st.Attempts[idx].ClaimedAt = "2026-12-31T11:01:00Z"
		st.Attempts[idx].ReportStatus = operator.OperatorReportPass
		st.Attempts[idx].ReportEvidence = "verified checks"
		st.Attempts[idx].ReportMissingChecks = []string{"none"}
		st.Attempts[idx].ReportedAt = "2026-12-31T11:02:00Z"
		st.Attempts[idx].ReportAttemptSeq = 3
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	items, err := SnapshotPlanQueue(h.env.StatePath, pk)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	it := items[0]
	if it.ExecutionMode != "agent" || it.AttemptSeq != 3 || it.DispatchedAt != "2026-12-31T11:00:00Z" ||
		it.OperatorTabID != "tab_1234567890ab" || it.ClaimedAt != "2026-12-31T11:01:00Z" ||
		it.ReportStatus != operator.OperatorReportPass || it.ReportEvidence != "verified checks" ||
		len(it.ReportMissingChecks) != 1 || it.ReportAttemptSeq != 3 {
		t.Fatalf("snapshot did not propagate attempt fields: %+v", it)
	}
}

func TestDispatchedBaseAndErrorsPropagateToSnapshot(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj1"}
	h.env.PlanKey = pk
	foo := newRepo(t, "foo")
	id := operator.AttemptID(pk, "SHL-16")
	h.queue("", Entry{
		ID:             id,
		Repo:           foo.Dir,
		Task:           "build feature",
		Plain:          true,
		DispatchedBase: "main",
	})

	if err := operator.Mutate(h.env.StatePath, func(st *operator.State) error {
		idx := operator.IndexOfAttempt(st.Attempts, id)
		st.Attempts[idx].Worktree = "/tmp/wt/shl-16"
		st.Attempts[idx].FailedWorktree = "/tmp/wt/shl-16-failed"
		st.Attempts[idx].LaunchError = &operator.AttemptError{
			Code:       "worktree_init_failed",
			Phase:      operator.LaunchErrorPhaseWorktreeInit,
			Message:    "init failed",
			OccurredAt: "2026-12-31T12:00:00Z",
		}
		st.Attempts[idx].RetryError = &operator.AttemptError{
			Code:       "worktree_protected",
			Phase:      operator.LaunchErrorPhaseRetry,
			Message:    "1 modified file",
			OccurredAt: "2026-12-31T12:05:00Z",
			RetryMode:  "fresh",
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	items, err := SnapshotPlanQueue(h.env.StatePath, pk)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	it := items[0]
	if it.DispatchedBase != "main" || it.Worktree != "/tmp/wt/shl-16" || it.FailedWorktree != "/tmp/wt/shl-16-failed" {
		t.Fatalf("unexpected worktree/base fields: %+v", it)
	}
	if it.LaunchError == nil || it.LaunchError.Phase != LaunchErrorPhaseWorktreeInit || it.LaunchError.Code != "worktree_init_failed" {
		t.Fatalf("LaunchError = %+v", it.LaunchError)
	}
	if it.RetryError == nil || it.RetryError.Phase != LaunchErrorPhaseRetry || it.RetryError.RetryMode != "fresh" {
		t.Fatalf("RetryError = %+v", it.RetryError)
	}
	// Mutating returned pointer must not mutate anything stored.
	it.LaunchError.Message = "mutated"
	items2, err := SnapshotPlanQueue(h.env.StatePath, pk)
	if err != nil {
		t.Fatal(err)
	}
	if items2[0].LaunchError.Message != "init failed" {
		t.Fatalf("LaunchError mutated across snapshots: %+v", items2[0].LaunchError)
	}
}
