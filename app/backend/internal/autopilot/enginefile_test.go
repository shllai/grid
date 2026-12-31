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
