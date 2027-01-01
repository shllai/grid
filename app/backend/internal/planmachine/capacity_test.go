package planmachine

import (
	"context"
	"maps"
	"strings"
	"testing"

	"grid/internal/linear"
)

func aiIssue(key, kind, state string) linear.Issue {
	return linear.Issue{ID: "id-" + key, Identifier: key, Kind: kind, Actor: linear.ActorAI, Repo: "hexokit", CanonicalState: state}
}

func TestWaitingCapacityMatchesTick(t *testing.T) {
	tests := []struct {
		name       string
		reviewCap  int
		maxWorkers int
		issues     []linear.Issue
		want       map[string]string
	}{
		{
			name:      "review cap holds builds only",
			reviewCap: 1,
			issues: []linear.Issue{
				aiIssue("SHL-1", linear.KindBuild, linear.StateInReview),
				aiIssue("SHL-2", linear.KindBuild, linear.StateReady),
				aiIssue("SHL-3", linear.KindResearch, linear.StateReady),
			},
			want: map[string]string{"SHL-2": "review_cap 1 reached"},
		},
		{
			name:       "worker cap fills in rank order",
			reviewCap:  3,
			maxWorkers: 2,
			issues: []linear.Issue{
				aiIssue("SHL-1", linear.KindBuild, linear.StateInProgress),
				aiIssue("SHL-2", linear.KindBuild, linear.StateReady),
				aiIssue("SHL-3", linear.KindBuild, linear.StateReady),
			},
			want: map[string]string{"SHL-3": "worker cap 2"},
		},
		{
			name:      "nothing held",
			reviewCap: 0,
			issues: []linear.Issue{
				aiIssue("SHL-1", linear.KindBuild, linear.StateInReview),
				aiIssue("SHL-2", linear.KindBuild, linear.StateReady),
			},
			want: map[string]string{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fl := newFakeLinear(linear.ProjectPolicy{Authority: linear.AuthorityBuild, ReviewCap: tc.reviewCap}, tc.issues...)
			g, err := fl.GetProjectGraph(context.Background(), "abc123def456")
			if err != nil {
				t.Fatal(err)
			}
			got := WaitingCapacity(linear.ComputeFrontier(g), tc.maxWorkers)
			if !maps.Equal(got, tc.want) {
				t.Fatalf("WaitingCapacity = %v, want %v", got, tc.want)
			}

			res, err := Tick(context.Background(), Env{Linear: fl}, "abc123def456", TickOptions{DryRun: true, MaxWorkers: tc.maxWorkers})
			if err != nil {
				t.Fatalf("Tick: %v", err)
			}
			fromTick := map[string]string{}
			for _, line := range res.WaitingCapacity {
				key, reason, _ := strings.Cut(line, " (")
				fromTick[key] = strings.TrimSuffix(reason, ")")
			}
			if !maps.Equal(fromTick, tc.want) {
				t.Fatalf("Tick.WaitingCapacity = %v, want %v", fromTick, tc.want)
			}
		})
	}
}

func TestWaitingCapacity_FiveModesOperatorExemptFromWorkerAndReviewCaps(t *testing.T) {
	f := linear.ComputeFrontier(&linear.PlanGraph{
		Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityDeliver, ReviewCap: 1}},
		Issues: []linear.Issue{
			{Identifier: "SHL-1", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateInReview},
			{Identifier: "SHL-2", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateInProgress},
			{Identifier: "SHL-3", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateReady},
			{Identifier: "SHL-4", ExecutionMode: linear.ExecutionModeFab, CanonicalState: linear.StateReady},
			{Identifier: "SHL-5", ExecutionMode: linear.ExecutionModeAgent, CanonicalState: linear.StateReady},
		},
	})
	held := WaitingCapacity(f, 1)
	want := map[string]string{"SHL-4": "review_cap 1 reached"}
	if !maps.Equal(held, want) {
		t.Fatalf("WaitingCapacity = %v, want %v", held, want)
	}
}

func TestDefaultMaxWorkersIsThree(t *testing.T) {
	if DefaultMaxWorkers != 3 {
		t.Fatalf("DefaultMaxWorkers = %d, want 3", DefaultMaxWorkers)
	}
	issues := []linear.Issue{
		aiIssue("SHL-1", linear.KindResearch, linear.StateReady),
		aiIssue("SHL-2", linear.KindResearch, linear.StateReady),
		aiIssue("SHL-3", linear.KindResearch, linear.StateReady),
		aiIssue("SHL-4", linear.KindResearch, linear.StateReady),
	}
	fl := newFakeLinear(linear.ProjectPolicy{Authority: linear.AuthorityBuild, ReviewCap: 10}, issues...)
	g, err := fl.GetProjectGraph(context.Background(), "abc123def456")
	if err != nil {
		t.Fatal(err)
	}
	// maxWorkers == 0 falls back to DefaultMaxWorkers (3): 3 slots taken, 4th held.
	held := WaitingCapacity(linear.ComputeFrontier(g), 0)
	want := map[string]string{"SHL-4": "worker cap 3"}
	if !maps.Equal(held, want) {
		t.Fatalf("WaitingCapacity(..., 0) = %v, want %v", held, want)
	}

	// Dry-run Tick with unset MaxWorkers matches default cap 3.
	res, err := Tick(context.Background(), Env{Linear: fl}, "abc123def456", TickOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Tick default: %v", err)
	}
	if len(res.WaitingCapacity) != 1 || res.WaitingCapacity[0] != "SHL-4 (worker cap 3)" {
		t.Fatalf("Tick default WaitingCapacity = %v, want [SHL-4 (worker cap 3)]", res.WaitingCapacity)
	}

	// Explicit MaxWorkers overrides the default for that tick.
	resOverride, err := Tick(context.Background(), Env{Linear: fl}, "abc123def456", TickOptions{DryRun: true, MaxWorkers: 4})
	if err != nil {
		t.Fatalf("Tick override: %v", err)
	}
	if len(resOverride.WaitingCapacity) != 0 {
		t.Fatalf("Tick override WaitingCapacity = %v, want empty", resOverride.WaitingCapacity)
	}
}
