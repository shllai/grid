package operator

import (
	"errors"
	"testing"
	"time"
)

func TestCheck_AttemptInlinePRProbeAndMerge(t *testing.T) {
	e := newCheckEnv(t)
	pk := PlanKey{Org: "shllai", Project: checkTestServer}
	aid := AttemptID(pk, "SHL-22")
	e.seedAttempts(Attempt{
		ID:        aid,
		Workspace: checkTestServer,
		PlanKey:   pk,
		IssueKey:  "SHL-22",
		DoneAt:    strPtr(checkAdded),
		Escalated: map[string]interface{}{},
		PR: &AttemptPR{
			Number:     1540,
			RepoNWO:    "shllai/hexokit",
			CheckEvery: "5m",
			DoneWhen:   `state == "MERGED"`,
			Then:       "merge-auto: ready and merge",
			Last:       map[string]interface{}{},
		},
		AddedAt: checkAdded, UpdatedAt: checkAdded,
	})

	// First probe transitions from empty last -> First: true.
	e.probeJSON(`{"state":"OPEN","mergedAt":null,"mergeable":"MERGEABLE","isDraft":false,"mergeStateStatus":"CLEAN"}`)
	res := e.run()
	wantKinds(t, "first", res.Changes, aid+":changed")
	if !res.Changes[0].First {
		t.Error("expected First: true on empty prior PR.Last")
	}

	// Unknown mergeability retained without emitting a change.
	e.advance(5 * time.Minute)
	e.probeJSON(`{"state":"OPEN","mergedAt":null,"mergeable":"UNKNOWN","isDraft":false,"mergeStateStatus":"UNKNOWN"}`)
	res = e.run()
	wantKinds(t, "retained", res.Changes)
	if got := e.attempt(aid).PR.Last["mergeStateStatus"]; got != "CLEAN" {
		t.Errorf("mergeStateStatus = %v, want CLEAN retained", got)
	}

	// Merge transition emits changed + done and sets PR.Terminal = "merged".
	e.advance(5 * time.Minute)
	e.probeJSON(`{"state":"MERGED","mergedAt":"2026-11-11T12:10:00Z","mergeable":"MERGEABLE","isDraft":false,"mergeStateStatus":"CLEAN"}`)
	res = e.run()
	wantKinds(t, "merged", res.Changes, aid+":changed", aid+":done")
	if res.Changes[1].Then == nil || *res.Changes[1].Then != "merge-auto: ready and merge" {
		t.Errorf("done then = %v", res.Changes[1].Then)
	}
	if a := e.attempt(aid); a.PR.Terminal != "merged" {
		t.Errorf("PR.Terminal = %q, want merged", a.PR.Terminal)
	}

	// Terminal PR is no longer probed; done stays open.
	e.advance(time.Hour)
	again := e.run()
	wantKinds(t, "again open", again.Open, aid+":done")
	if e.probeCalls != 3 {
		t.Errorf("probeCalls = %d, want 3", e.probeCalls)
	}
}

func TestCheck_AttemptPRFailurePausesAfterCap(t *testing.T) {
	e := newCheckEnv(t)
	pk := PlanKey{Org: "shllai", Project: checkTestServer}
	aid := AttemptID(pk, "SHL-22")
	e.seedAttempts(Attempt{
		ID:        aid,
		Workspace: checkTestServer,
		PlanKey:   pk,
		IssueKey:  "SHL-22",
		DoneAt:    strPtr(checkAdded),
		Escalated: map[string]interface{}{},
		PR: &AttemptPR{
			Number: 1540, RepoNWO: "shllai/hexokit", CheckEvery: "5m", DoneWhen: `state == "MERGED"`,
		},
		AddedAt: checkAdded, UpdatedAt: checkAdded,
	})
	e.probeFn = func([]string) (string, error) { return "", errors.New("exit 1: HTTP 502") }

	for i := 1; i < failurePauseCap; i++ {
		res := e.run()
		if res.Changed || len(res.Notices) != 1 || res.Notices[0].Kind != NoticeProbeError {
			t.Fatalf("failure %d = %+v", i, res)
		}
		e.advance(6 * time.Minute)
	}
	res := e.run()
	wantKinds(t, "paused", res.Changes, aid+":paused")
	if !e.attempt(aid).Paused {
		t.Error("expected attempt paused after failurePauseCap")
	}
}

func TestCheck_WatchShellProbeSuccessUnchangedAndChanged(t *testing.T) {
	e := newCheckEnv(t)
	e.seedWatches(shellWatch("s", "state", "n"))
	e.probeJSON(`{"state":"OPEN","n":1,"ignored":true}`)

	res := e.run()
	wantKinds(t, "first", res.Changes, "s:changed")
	if !res.Changes[0].First {
		t.Error("expected First: true")
	}

	e.advance(time.Minute)
	wantKinds(t, "not due", e.run().Changes)

	e.advance(5 * time.Minute)
	wantKinds(t, "unchanged", e.run().Changes)
	if got := e.watch("s").Unchanged; got != 1 {
		t.Errorf("unchanged = %d, want 1", got)
	}

	e.advance(5 * time.Minute)
	e.probeJSON(`{"state":"CLOSED","n":1}`)
	res = e.run()
	wantKinds(t, "changed", res.Changes, "s:changed")
	if res.Changes[0].First {
		t.Error("must not be marked first")
	}
}

func TestCheck_AttemptPRMergeFiresFreshDoneEvenIfAgentDoneAlreadyReported(t *testing.T) {
	e := newCheckEnv(t)
	pk := PlanKey{Org: "shllai", Project: checkTestServer}
	aid := AttemptID(pk, "SHL-99")
	e.seedAttempts(Attempt{
		ID:        aid,
		Workspace: checkTestServer,
		PlanKey:   pk,
		IssueKey:  "SHL-99",
		DoneAt:    strPtr(checkAdded),
		Reported:  []string{condDone},
		Escalated: map[string]interface{}{},
		PR: &AttemptPR{
			Number:     99,
			RepoNWO:    "shllai/hexokit",
			CheckEvery: "5m",
			DoneWhen:   `state == "MERGED"`,
			Then:       "merge-auto: ready and merge",
			Last:       map[string]interface{}{"state": "OPEN"},
		},
		AddedAt: checkAdded, UpdatedAt: checkAdded,
	})
	e.probeJSON(`{"state":"MERGED","mergedAt":"2026-11-11T12:00:00Z","mergeable":"MERGEABLE","isDraft":false,"mergeStateStatus":"CLEAN"}`)

	res := e.run()
	wantKinds(t, "merged without intermediate open check", res.Changes, aid+":changed", aid+":done")
	a := e.attempt(aid)
	if a.PR.Terminal != "merged" || len(a.Reported) != 1 || a.Reported[0] != condPRDone {
		t.Fatalf("attempt = %+v", a)
	}
}

func TestCheck_DeferredDoneAutoMergeProbesInlinePRAndStampsDoneAtOnMerge(t *testing.T) {
	e := newCheckEnv(t)
	trueVal := true
	pk := PlanKey{Org: "shllai", Project: checkTestServer}
	aid := AttemptID(pk, "SHL-98")
	// Pane "%1" is absent (tab closed after ship: done), DoneAt is nil (deferred),
	// and inline PR #1553 is attached.
	e.seedAttempts(Attempt{
		ID:          aid,
		Workspace:   checkTestServer,
		PlanKey:     pk,
		IssueKey:    "SHL-98",
		Pane:        "%1",
		Stage:       terminusStage,
		Deliverable: DeliverablePR,
		AutoMerge:   &trueVal,
		MergeMode:   MergeModeMergeAuto,
		Escalated:   map[string]interface{}{},
		PR: &AttemptPR{
			Number:     1553,
			RepoNWO:    "shllai/hexokit",
			CheckEvery: "5m",
			DoneWhen:   `state == "MERGED"`,
			Then:       "merge-auto: ready and merge",
			Last:       map[string]interface{}{},
		},
		AddedAt: checkAdded, UpdatedAt: checkAdded,
	})

	// First probe runs even with DoneAt == nil and emits changed (never pane_death).
	e.probeJSON(`{"state":"OPEN","mergedAt":null,"mergeable":"MERGEABLE","isDraft":true,"mergeStateStatus":"CLEAN"}`)
	res := e.run()
	wantKinds(t, "open draft", res.Changes, aid+":changed")
	if a := e.attempt(aid); a.IsDone() {
		t.Fatalf("DoneAt should stay nil while PR is open draft: %+v", a)
	}

	// Merge transition stamps DoneAt, marks PR.Terminal="merged", and fires condPRDone.
	e.advance(5 * time.Minute)
	e.probeJSON(`{"state":"MERGED","mergedAt":"2026-11-11T12:10:00Z","mergeable":"MERGEABLE","isDraft":false,"mergeStateStatus":"CLEAN"}`)
	res = e.run()
	wantKinds(t, "merged", res.Changes, aid+":changed", aid+":done")
	a := e.attempt(aid)
	if !a.IsDone() || a.PR.Terminal != "merged" || len(a.Reported) != 1 || a.Reported[0] != condPRDone {
		t.Fatalf("merged deferred attempt = %+v", a)
	}
}
