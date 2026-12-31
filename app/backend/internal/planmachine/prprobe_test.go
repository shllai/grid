package planmachine

import (
	"testing"

	"grid/internal/operator"
)

func TestMatchesIssueKey_WholeTokenOnly(t *testing.T) {
	cases := []struct {
		title   string
		headRef string
		key     string
		want    bool
	}{
		{"feat(plan): orthogonal contract (SHL-15)", "feat-x", "SHL-15", true},
		{"feat: implement contract", "plan-shllai_abc123def456_shl-15", "SHL-15", true},
		{"feat: implement contract", "261226-abcd-shl-15-contract", "SHL-15", true},
		// Must NOT match prefix/substring of another key!
		{"feat(plan): orthogonal contract (SHL-15)", "plan-shllai_abc123def456_shl-15", "SHL-1", false},
		// Must NOT match unrelated PR title (e.g. SHL-5 PR whose body mentioned SHL-7/SHL-15).
		{"docs(plan): refresh /plan/$id DAG UI design mock (SHL-5)", "plan-shllai_abc123def456_shl-5", "SHL-7", false},
		{"docs(plan): refresh /plan/$id DAG UI design mock (SHL-5)", "plan-shllai_abc123def456_shl-5", "SHL-15", false},
	}
	for _, tc := range cases {
		if got := matchesIssueKey(tc.title, tc.headRef, tc.key); got != tc.want {
			t.Errorf("matchesIssueKey(%q, %q, %q) = %v, want %v", tc.title, tc.headRef, tc.key, got, tc.want)
		}
	}
}

func TestSelectMatchingPR_IgnoresUnrelatedAndRanksMatches(t *testing.T) {
	planA := operator.PlanKey{Org: "shllai", Project: "abc123def456"}
	prs := []ghPRPayload{
		{Number: 1523, Title: "docs(plan): refresh /plan/$id DAG UI design mock (SHL-5)", HeadRefName: "plan-shllai_abc123def456_shl-5", BaseRefName: "main", State: "MERGED"},
		{Number: 1526, Title: "feat: SHL-15 orthogonal contract", HeadRefName: "plan-shllai_abc123def456_shl-15", BaseRefName: "feat/unified-op", State: "OPEN"},
		{Number: 1520, Title: "feat: SHL-15 old attempt", HeadRefName: "old-shl-15", Body: "Plan: shllai:abc123def456", BaseRefName: "main", State: "CLOSED"},
	}

	// SHL-7 must match none -> PRNone (never falsely matched to merged PR #1523).
	if got := selectMatchingPR(prs, planA, "SHL-7"); got.State != PRNone {
		t.Fatalf("expected PRNone for SHL-7, got %+v", got)
	}
	// SHL-15 must pick OPEN #1526 over CLOSED #1520 (and ignore MERGED #1523), preserving BaseRefName.
	got := selectMatchingPR(prs, planA, "SHL-15")
	if got.Number != 1526 || got.State != PROpen || got.BaseRefName != "feat/unified-op" {
		t.Fatalf("expected OPEN #1526 with baseRefName=feat/unified-op for SHL-15, got %+v", got)
	}
}

func TestSelectMatchingPR_IsolatesIdenticalIssueKeysAcrossOrgs(t *testing.T) {
	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}

	prs := []ghPRPayload{
		// Plan A's canonical branch PR for SHL-1 (MERGED).
		{
			Number:      101,
			Title:       "feat: org-a change (SHL-1)",
			HeadRefName: operator.PlanWorktreeName(planA, "SHL-1"),
			BaseRefName: "main",
			State:       "MERGED",
		},
		// Plan B's Fab branch PR for SHL-1 qualified by Plan marker (OPEN).
		{
			Number:      202,
			Title:       "feat: org-b change (SHL-1)",
			Body:        "Closes SHL-1\nPlan: org-b:bbbb2222bbbb\n",
			HeadRefName: "261231-ab12-org-b-shl-1",
			BaseRefName: "main",
			State:       "OPEN",
		},
		// An unqualified PR with SHL-1 in title and no plan/org proof.
		{
			Number:      303,
			Title:       "chore: unqualified PR (SHL-1)",
			Body:        "Closes SHL-1",
			HeadRefName: "feat/unqualified-shl-1",
			BaseRefName: "main",
			State:       "MERGED",
		},
	}

	gotA := selectMatchingPR(prs, planA, "SHL-1")
	if gotA.Number != 101 || gotA.State != PRMerged {
		t.Fatalf("planA got %+v, want #101 MERGED", gotA)
	}

	gotB := selectMatchingPR(prs, planB, "SHL-1")
	if gotB.Number != 202 || gotB.State != PROpen {
		t.Fatalf("planB got %+v, want #202 OPEN", gotB)
	}

	// A third plan org-c with identical SHL-1 must match NONE of them!
	planC := operator.PlanKey{Org: "org-c", Project: "cccc3333cccc"}
	if gotC := selectMatchingPR(prs, planC, "SHL-1"); gotC.State != PRNone {
		t.Fatalf("planC falsely matched PR %+v, want PRNone", gotC)
	}

	// Linear issue URL in body also qualifies a custom branch strictly to its org.
	urlOnly := []ghPRPayload{{
		Number:      404,
		Title:       "feat: org-c change (SHL-1)",
		Body:        "Tracks https://linear.app/org-c/issue/SHL-1/some-slug",
		HeadRefName: "261231-zz99-custom",
		BaseRefName: "main",
		State:       "OPEN",
	}}
	if gotC := selectMatchingPR(urlOnly, planC, "SHL-1"); gotC.Number != 404 {
		t.Fatalf("planC URL-qualified match = %+v, want #404", gotC)
	}
	if gotA2 := selectMatchingPR(urlOnly, planA, "SHL-1"); gotA2.State != PRNone {
		t.Fatalf("planA stole org-c URL-qualified PR: %+v", gotA2)
	}
}
