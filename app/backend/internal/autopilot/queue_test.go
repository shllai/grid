package autopilot

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"grid/internal/operator"
	"grid/internal/settings"
)

func ptr(s string) *string { return &s }

func TestParseEntries_StrictValidation(t *testing.T) {
	if _, err := ParseEntries([]byte(`[]`)); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty array err = %v", err)
	}
	if _, err := ParseEntries([]byte(`[{"id":"a","repo":"/r","bogus":1}]`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	entries, err := ParseEntries([]byte(`[{"id":"plan:shllai:proj1:SHL-22","repo":"/r","task":"do it"}]`))
	if err != nil || len(entries) != 1 || entries[0].ID != "plan:shllai:proj1:SHL-22" {
		t.Fatalf("ParseEntries = %+v, %v", entries, err)
	}
}

func TestResolveMode(t *testing.T) {
	m, src, err := ResolveMode("stacked-prs", settings.DefaultOperatorMergeMode)
	if err != nil || m != "stacked-prs" || src != SourceFlag {
		t.Fatalf("flag = %q %q %v", m, src, err)
	}
	m, src, err = ResolveMode("", "merge-auto")
	if err != nil || m != "merge-auto" || src != SourceSetting {
		t.Fatalf("setting = %q %q %v", m, src, err)
	}
	m, src, err = ResolveMode("", settings.DefaultOperatorMergeMode)
	if err != nil || m != operator.MergeModeCherryPickLadder || src != SourceDefault {
		t.Fatalf("default = %q %q %v", m, src, err)
	}
	if _, _, err := ResolveMode("bogus", ""); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

func TestEnqueue_RejectsNonEmptyDependsOnPerD2AndDoesNotImplicitlyChain(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")

	_, err := Enqueue(context.Background(), h.env, []Entry{
		{ID: "a1", Repo: foo.Dir, Task: "first"},
		{ID: "a2", Repo: foo.Dir, Task: "second", DependsOn: &[]string{"a1"}},
	}, QueueOptions{}, "")
	var inv *operator.InvalidError
	if !errors.As(err, &inv) || !strings.Contains(err.Error(), "Linear Plan Machine") || !strings.Contains(err.Error(), "blocks") {
		t.Fatalf("err = %v, want *operator.InvalidError naming Linear Plan Machine blocks", err)
	}
	if _, statErr := os.Stat(h.env.StatePath); !os.IsNotExist(statErr) {
		t.Error("rejected Enqueue wrote state.yaml")
	}

	// Empty or omitted depends_on succeeds cleanly with NO implicit chaining.
	empty := []string{}
	rec := h.queue("",
		Entry{ID: "a1", Repo: foo.Dir, Task: "first"},
		Entry{ID: "a2", Repo: foo.Dir, Task: "second", DependsOn: &empty},
	)
	if len(rec.Items) != 2 {
		t.Fatalf("rec = %+v", rec)
	}
	if h.stateOf(h.attempt("a1")) != QueuePending || h.stateOf(h.attempt("a2")) != QueuePending {
		t.Fatalf("both entries must derive QueuePending immediately without implicit chaining")
	}
}

func TestEnqueue_CanonicalAttemptKeyAndWatchCollision(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "960a9fcf1722"}
	h.env.PlanKey = pk
	foo := newRepo(t, "foo")

	// Canonical plan:<org>:<project>:<KEY> matching env.PlanKey.
	rec := h.queue("merge-auto", Entry{
		ID:   operator.AttemptID(pk, "SHL-22"),
		Repo: foo.Dir,
		Task: "unify state",
	})
	if rec.Items[0] != "plan:shllai:960a9fcf1722:SHL-22" {
		t.Fatalf("rec.Items = %v", rec.Items)
	}
	a := h.attempt("plan:shllai:960a9fcf1722:SHL-22")
	if a.Workspace != "autopilot-test-none" || a.PlanKey != pk || a.IssueKey != "SHL-22" {
		t.Fatalf("attempt identity = %+v", a)
	}
	if wt := operator.WorktreeNameFor(a); wt != "plan-shllai_960a9fcf1722_shl-22" {
		t.Fatalf("WorktreeNameFor = %q, want plan-shllai_960a9fcf1722_shl-22", wt)
	}

	// Mismatched plan in canonical ID is rejected.
	_, err := Enqueue(context.Background(), h.env, []Entry{{
		ID: "plan:other-org:proj-2:SHL-99", Repo: foo.Dir, Task: "wrong plan",
	}}, QueueOptions{}, "")
	var inv *operator.InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("mismatched plan err = %v, want *operator.InvalidError", err)
	}

	// Colliding with an existing Watch ID in state.yaml is rejected.
	h.env.PlanKey = operator.PlanKey{}
	if err := operator.Add(context.Background(), h.env.StatePath, operator.AddSpec{
		ID: "existing-watch", Kind: operator.WatchKindNote, Text: "keep", TextSet: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = Enqueue(context.Background(), h.env, []Entry{{
		ID: "existing-watch", Repo: foo.Dir, Task: "collide",
	}}, QueueOptions{}, "")
	if !errors.As(err, &inv) || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("watch collision err = %v, want *operator.InvalidError", err)
	}
}

func TestEnqueue_NoAutopilotYAMLCreated(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	h.queue("", Entry{ID: "a", Repo: foo.Dir, Task: "work"})
	if _, err := os.Stat(strings.TrimSuffix(h.env.StatePath, ".yaml") + ".autopilot.yaml"); !os.IsNotExist(err) {
		t.Fatalf("unexpected .autopilot.yaml created: %v", err)
	}
}

func TestEnqueue_RejectsInvalidCombinations(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	runGit(t, foo.Dir, "push", "origin", "main:eng-v2")

	for _, tc := range []struct {
		name  string
		mode  string
		entry Entry
		want  string
	}{
		{"plain with change", "", Entry{ID: "a", Repo: foo.Dir, Change: "ab12", Plain: true}, "plain cannot be combined with a change"},
		{"plain with stop_stage", "", Entry{ID: "a", Repo: foo.Dir, Task: "t", Plain: true, StopStage: ptr("intake")}, "plain cannot be combined with a stop_stage"},
		{"result with change", "", Entry{ID: "a", Repo: foo.Dir, Change: "ab12", Deliverable: DeliverableResult}, "deliverable"},
		{"none with needs_code_from", "", Entry{ID: "a", Repo: foo.Dir, Task: "t", StackStrategy: StackStrategyNone, NeedsCodeFrom: []string{"b"}}, "cannot be combined with needs_code_from"},
		{"stacked with 2 needs_code_from", "", Entry{ID: "a", Repo: foo.Dir, Task: "t", StackStrategy: StackStrategyStacked, NeedsCodeFrom: []string{"b1", "b2"}}, "at most 1"},
		{"stacked base conflicts with needs_code_from", "", Entry{ID: "a", Repo: foo.Dir, Task: "t", Base: "eng-v2", StackStrategy: StackStrategyStacked, NeedsCodeFrom: []string{"b1"}}, "conflicts with needs_code_from"},
		{"invalid base on origin", "", Entry{ID: "a", Repo: foo.Dir, Task: "t", Base: "no-such-branch"}, "not a branch on origin"},
		{"invalid stop_stage", "", Entry{ID: "a", Repo: foo.Dir, Task: "t", StopStage: ptr("deploy")}, "invalid stop_stage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Enqueue(context.Background(), h.env, []Entry{tc.entry}, QueueOptions{Mode: tc.mode}, "")
			var inv *operator.InvalidError
			if !errors.As(err, &inv) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want *operator.InvalidError containing %q", err, tc.want)
			}
		})
	}
}

func TestEnqueue_RejectsMixedPlanAndNonPlanBatch(t *testing.T) {
	h := newHarness(t)
	h.env.Server = ""
	foo := newRepo(t, "foo")

	_, err := Enqueue(context.Background(), h.env, []Entry{
		{ID: "plan:shllai:proj1:SHL-22", Repo: foo.Dir, Task: "first"},
		{ID: "adhoc-1", Repo: foo.Dir, Task: "second"},
	}, QueueOptions{}, "")
	var inv *operator.InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("mixed plan/non-plan err = %v, want *operator.InvalidError", err)
	}

	// Enqueueing them separately keeps PlanKey scoped cleanly to the plan entry.
	recPlan := h.queue("", Entry{ID: "plan:shllai:proj1:SHL-22", Repo: foo.Dir, Task: "first"})
	recAdhoc := h.queue("", Entry{ID: "adhoc-1", Repo: foo.Dir, Task: "second"})
	if len(recPlan.Items) != 1 || len(recAdhoc.Items) != 1 {
		t.Fatalf("recs = %+v / %+v", recPlan, recAdhoc)
	}
	if a := h.attempt("plan:shllai:proj1:SHL-22"); a.Workspace != operator.DefaultServer || a.PlanKey != (operator.PlanKey{Org: "shllai", Project: "proj1"}) {
		t.Errorf("plan attempt = %+v", a)
	}
	if a := h.attempt("adhoc-1"); a.Workspace != operator.DefaultServer || !a.PlanKey.IsZero() {
		t.Errorf("non-plan attempt = %+v", a)
	}
}

func TestEnqueue_IntegrationBranchModeWithBase(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj-int"}
	h.env.PlanKey = pk
	foo := newRepo(t, "foo")
	runGit(t, foo.Dir, "push", "origin", "main:feat/integration")

	m, src, err := ResolveMode(operator.MergeModeIntegrationBranch, settings.DefaultOperatorMergeMode)
	if err != nil || m != operator.MergeModeIntegrationBranch || src != SourceFlag {
		t.Fatalf("ResolveMode(integration-branch) = %q, %q, %v", m, src, err)
	}

	autoMerge := true
	id := operator.AttemptID(pk, "SHL-42")
	rec := h.queue(operator.MergeModeIntegrationBranch, Entry{
		ID:            id,
		Repo:          foo.Dir,
		Base:          "feat/integration",
		Task:          "build against integration branch",
		Runner:        RunnerPlain,
		Deliverable:   DeliverablePR,
		StackStrategy: StackStrategyNone,
		AutoMerge:     &autoMerge,
	})
	if len(rec.Items) != 1 || rec.Mode != operator.MergeModeIntegrationBranch {
		t.Fatalf("rec = %+v", rec)
	}
	a := h.attempt(id)
	if a.MergeMode != operator.MergeModeIntegrationBranch {
		t.Errorf("MergeMode = %q, want integration-branch", a.MergeMode)
	}
	if a.Base != "feat/integration" {
		t.Errorf("Base = %q, want feat/integration", a.Base)
	}
	if a.EffectiveStackStrategy() != StackStrategyNone {
		t.Errorf("EffectiveStackStrategy = %q, want none", a.EffectiveStackStrategy())
	}
	if !a.EffectiveAutoMerge() {
		t.Errorf("EffectiveAutoMerge = false, want true")
	}
}
