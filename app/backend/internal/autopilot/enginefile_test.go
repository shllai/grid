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
