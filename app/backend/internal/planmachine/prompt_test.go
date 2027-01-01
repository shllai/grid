package planmachine

import (
	"strings"
	"testing"

	"grid/internal/linear"
)

func packetGraph() *linear.PlanGraph {
	return &linear.PlanGraph{
		Project: linear.Project{
			Name:    "Test Plan",
			SlugID:  "abc123def456",
			URL:     "https://linear.app/p/abc123def456",
			Content: "## Goal\nShip it.\n\n## Decisions So Far\n* SHL-0: yes",
			Policy:  linear.ProjectPolicy{Authority: linear.AuthorityBuild, MergeMode: linear.MergeModeMergeAuto},
		},
		Issues: []linear.Issue{
			{Identifier: "SHL-1", Title: "Bench", URL: "https://linear.app/i/SHL-1", Result: &linear.ResultRecord{Body: "## Result\n\nWebGL wins."}},
			{Identifier: "SHL-2", Title: "Probe", URL: "https://linear.app/i/SHL-2"},
			{Identifier: "SHL-3", Title: "Pick renderer", URL: "https://linear.app/i/SHL-3", Kind: linear.KindDecision, Repo: "hexokit", Description: "Which one?", BlockedBy: []string{"SHL-1", "SHL-2"}},
		},
	}
}

func TestBuildContextPacketOutput(t *testing.T) {
	g := packetGraph()
	want := "# Plan: Test Plan (abc123def456)\n" +
		"\n## Plan Goal\nShip it.\n" +
		"\n## Policy\n- Authority: `build`\n- Merge mode: `merge-auto`\n- Plan URL: https://linear.app/p/abc123def456\n" +
		"\n## Issue Brief: SHL-3 — Pick renderer\n- Kind: `decision`\n- Repo: `hexokit`\n- Issue URL: https://linear.app/i/SHL-3\n" +
		"\nWhich one?\n" +
		"\n## Direct Upstream Results\n" +
		"\n### SHL-1 — Bench\n## Result\n\nWebGL wins.\n" +
		"\n### SHL-2 — Probe\n_(No ## Result recorded; see https://linear.app/i/SHL-2)_\n" +
		"\n## Completion & Handoff Rule\n" +
		"- Human resolution required (never auto-dispatched as an AI worker).\n" +
		"- Resolve via Clear Queue or `grid plan answer SHL-3 \"<decision>\"` (or `grid plan reject SHL-3 \"<reason>\"`)."
	if got := BuildContextPacket(g, g.Issues[2]); got != want {
		t.Fatalf("BuildContextPacket =\n%q\nwant\n%q", got, want)
	}
}

func TestBuildContextPacket_FiveModesAndUnset(t *testing.T) {
	g := packetGraph()
	g.Project.Policy.BaseBranch = "main"

	cases := []struct {
		name string
		iss  linear.Issue
		want []string
		deny []string
	}{
		{
			name: "fab",
			iss:  linear.Issue{Identifier: "SHL-10", Title: "Fab", ExecutionMode: linear.ExecutionModeFab},
			want: []string{"1 scoped PR", "gh pr create --base main", "fab status set-base-branch"},
			deny: []string{"without `/fab-new`"},
		},
		{
			name: "code",
			iss:  linear.Issue{Identifier: "SHL-11", Title: "Code", ExecutionMode: linear.ExecutionModeCode},
			want: []string{"1 scoped PR", "without `/fab-new`"},
		},
		{
			name: "agent",
			iss:  linear.Issue{Identifier: "SHL-12", Title: "Agent", ExecutionMode: linear.ExecutionModeAgent},
			want: []string{"Do NOT open a code PR", "xk plan result SHL-12 -"},
		},
		{
			name: "operator",
			iss:  linear.Issue{Identifier: "SHL-13", Title: "Op", ExecutionMode: linear.ExecutionModeOperator},
			want: []string{"grid plan claim SHL-13", "grid plan report SHL-13 --pass", "--hold"},
			deny: []string{"Do NOT open a code PR", "xk plan result SHL-13 -"},
		},
		{
			name: "human",
			iss:  linear.Issue{Identifier: "SHL-14", Title: "Human", ExecutionMode: linear.ExecutionModeHuman},
			want: []string{"Human resolution required", "grid plan answer SHL-14"},
			deny: []string{"Do NOT open a code PR", "xk plan result"},
		},
		{
			name: "unset",
			iss:  linear.Issue{Identifier: "SHL-15", Title: "Unset"},
			want: []string{"Choose execution mode", "grid plan issue mode SHL-15 <mode>"},
			deny: []string{"Do NOT open a code PR", "xk plan result"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkt := BuildContextPacket(g, tc.iss)
			for _, w := range tc.want {
				if !strings.Contains(pkt, w) {
					t.Errorf("packet missing %q:\n%s", w, pkt)
				}
			}
			for _, d := range tc.deny {
				if strings.Contains(pkt, d) {
					t.Errorf("packet unexpectedly contained %q:\n%s", d, pkt)
				}
			}
		})
	}
}

func TestBuildContextPacketAsksForOptionsWhenADecisionWaits(t *testing.T) {
	const ask = "Recommendation: <Label>"
	tests := []struct {
		kind, dependent string
		want            bool
	}{
		{linear.KindResearch, linear.KindDecision, true},
		{linear.KindPrototype, linear.KindDecision, true},
		{linear.KindBuild, linear.KindDecision, false},
		{linear.KindResearch, linear.KindGate, false},
		{linear.KindResearch, linear.KindBuild, false},
	}
	for _, tc := range tests {
		g := packetGraph()
		g.Issues = []linear.Issue{
			{Identifier: "SHL-1", Kind: tc.kind, Blocks: []string{"SHL-2"}},
			{Identifier: "SHL-2", Kind: tc.dependent, BlockedBy: []string{"SHL-1"}},
		}
		if got := strings.Contains(BuildContextPacket(g, g.Issues[0]), ask); got != tc.want {
			t.Errorf("%s blocking %s: asks = %v, want %v", tc.kind, tc.dependent, got, tc.want)
		}
	}
}

func TestBuildContextPacketBuildUsesPlanPropose(t *testing.T) {
	g := packetGraph()
	build := linear.Issue{
		Identifier: "SHL-4",
		Title:      "Implement parser",
		Kind:       linear.KindBuild,
		Repo:       "hexokit",
		URL:        "https://linear.app/i/SHL-4",
	}
	pkt := BuildContextPacket(g, build)
	if !strings.Contains(pkt, "xk plan propose abc123def456 --parent SHL-4") {
		t.Fatalf("expected xk plan propose guidance in build packet:\n%s", pkt)
	}
	if strings.Contains(pkt, "xk plan issue create") {
		t.Fatalf("stale xk plan issue create reference in build packet:\n%s", pkt)
	}
	if strings.Contains(pkt, "Base branch:") {
		t.Fatalf("unexpected Base branch line when unset:\n%s", pkt)
	}

	g.Project.Policy.BaseBranch = "feat/unified-op"
	pktWithBase := BuildContextPacket(g, build)
	for _, want := range []string{
		"- Base branch: `feat/unified-op`",
		"gh pr create --base feat/unified-op",
		"fab status set-base-branch <change> feat/unified-op",
	} {
		if !strings.Contains(pktWithBase, want) {
			t.Fatalf("build packet missing %q:\n%s", want, pktWithBase)
		}
	}

	// Non-build issue includes Policy line but does not emit build PR base instructions.
	research := linear.Issue{Identifier: "SHL-5", Title: "Research", Kind: linear.KindResearch}
	resPkt := BuildContextPacket(g, research)
	if !strings.Contains(resPkt, "- Base branch: `feat/unified-op`") {
		t.Fatalf("research packet missing policy Base branch:\n%s", resPkt)
	}
	if strings.Contains(resPkt, "gh pr create --base") {
		t.Fatalf("research packet should not include PR base instructions:\n%s", resPkt)
	}
}
