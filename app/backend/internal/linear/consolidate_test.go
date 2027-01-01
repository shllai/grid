package linear

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExtractURLs(t *testing.T) {
	got := ExtractURLs(
		"See [spec](https://example.com/spec), also (http://foo.dev/a?x=1&y=2).",
		"Duplicate ref https://example.com/spec; wiki https://en.wikipedia.org/wiki/Plan_(flow) and [w](https://en.wikipedia.org/wiki/Plan_(flow)).",
		"Quoted 'https://bar.io/x' and \"https://baz.io/y\".",
		"Bad http:// and ftp://ignored.invalid",
	)
	want := []string{
		"https://example.com/spec",
		"http://foo.dev/a?x=1&y=2",
		"https://en.wikipedia.org/wiki/Plan_(flow)",
		"https://bar.io/x",
		"https://baz.io/y",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ExtractURLs = %v, want %v", got, want)
	}
}

func TestPreservedConsolidationURLs(t *testing.T) {
	src := Issue{
		Identifier:  "SHL-2",
		URL:         "https://linear.app/shllai/issue/SHL-2",
		Description: "Spec https://example.com/spec and already https://example.com/existing",
		Comments: []Comment{
			{Body: "Mock at https://example.com/mock."},
		},
	}
	dst := Issue{
		Identifier:  "SHL-1",
		URL:         "https://linear.app/shllai/issue/SHL-1",
		Description: "Already has https://example.com/existing",
		Comments: []Comment{
			{Body: "Self https://linear.app/shllai/issue/SHL-1"},
		},
	}
	got := PreservedConsolidationURLs(src, dst)
	want := []string{"https://example.com/spec", "https://example.com/mock"}
	if !slices.Equal(got, want) {
		t.Fatalf("PreservedConsolidationURLs = %v, want %v", got, want)
	}
}

func TestFormatTargetLine(t *testing.T) {
	cases := []struct {
		name string
		in   TargetContext
		want string
	}{
		{
			name: "full",
			in: TargetContext{
				Account:     "shllai",
				OrgName:     "Shll AI",
				TeamKey:     "SHL",
				TeamName:    "Shll",
				ProjectSlug: "960a9fcf1722",
				ProjectName: "Grid Pages",
			},
			want: "target: account=shllai (Shll AI) · team=SHL (Shll) · project=Grid Pages (960a9fcf1722)",
		},
		{
			name: "new project",
			in: TargetContext{
				Account:     "shllai",
				OrgName:     "shllai",
				TeamKey:     "SHL",
				ProjectSlug: "new",
				ProjectName: "New Plan",
			},
			want: "target: account=shllai · team=SHL · project=New Plan (new)",
		},
		{
			name: "unassigned project",
			in: TargetContext{
				Account: "legacy-key",
				TeamKey: "SHL",
			},
			want: "target: account=legacy-key · team=SHL · project=(none)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatTargetLine(tc.in); got != tc.want {
				t.Errorf("FormatTargetLine = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestConsolidationCommentFormattingAndIdempotency(t *testing.T) {
	if m, err := ParseConsolidationMode(" Duplicate "); err != nil || m != ConsolidationModeDuplicate {
		t.Fatalf("ParseConsolidationMode(Duplicate) = (%q, %v)", m, err)
	}
	if m, err := ParseConsolidationMode("SUPERSEDE"); err != nil || m != ConsolidationModeSupersede {
		t.Fatalf("ParseConsolidationMode(SUPERSEDE) = (%q, %v)", m, err)
	}
	if _, err := ParseConsolidationMode("bogus"); err == nil {
		t.Fatal("expected error for invalid consolidation mode")
	}

	dupTarget := FormatConsolidationTargetComment(
		ConsolidationModeDuplicate,
		"SHL-2",
		"https://linear.app/shllai/issue/SHL-2",
		"Duplicate work",
		"Merged into canonical",
		[]string{"https://example.com/spec"},
		[]string{"SHL-5"},
		[]string{"SHL-0"},
		[]string{"SHL-9"},
	)
	for _, want := range []string{
		"Consolidated duplicate [SHL-2](https://linear.app/shllai/issue/SHL-2): Duplicate work",
		"- Reason: Merged into canonical",
		"- Preserved links:\n  - https://example.com/spec",
		"- Source relations:",
		"  - blocks: SHL-5",
		"  - blocked_by: SHL-0",
		"  - related: SHL-9",
	} {
		if !strings.Contains(dupTarget, want) {
			t.Errorf("dupTarget missing %q in:\n%s", want, dupTarget)
		}
	}

	supTarget := FormatConsolidationTargetComment(ConsolidationModeSupersede, "SHL-3", "", "Old design", "", nil, nil, nil, nil)
	if supTarget != "Superseded SHL-3: Old design" {
		t.Errorf("supTarget = %q", supTarget)
	}

	dupSource := FormatConsolidationSourceComment(ConsolidationModeDuplicate, "SHL-1", "https://linear.app/shllai/issue/SHL-1", "Canonical", "Merged")
	if !strings.Contains(dupSource, "Duplicate of [SHL-1](https://linear.app/shllai/issue/SHL-1): Canonical\n- Reason: Merged") {
		t.Errorf("dupSource = %q", dupSource)
	}

	supSource := FormatConsolidationSourceComment(ConsolidationModeSupersede, "SHL-4", "https://linear.app/shllai/issue/SHL-4", "Replacement", "")
	if supSource != "Superseded by [SHL-4](https://linear.app/shllai/issue/SHL-4): Replacement" {
		t.Errorf("supSource = %q", supSource)
	}

	comments := []Comment{{ID: "c1", Body: "  " + dupTarget}}
	prefix := ConsolidationTargetHeadingPrefix(ConsolidationModeDuplicate, "SHL-2", "https://linear.app/shllai/issue/SHL-2")
	if cm, ok := HasCommentPrefix(comments, prefix); !ok || cm.ID != "c1" {
		t.Fatalf("HasCommentPrefix(%q) = (%+v, %v), want c1/true", prefix, cm, ok)
	}
	if _, ok := HasCommentPrefix(comments, "Superseded [SHL-2]"); ok {
		t.Fatal("expected false for non-matching prefix")
	}
}

func TestExtractSupersededBy(t *testing.T) {
	t0 := time.Date(2027, 1, 1, 1, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	cases := []struct {
		name string
		iss  Issue
		want string
	}{
		{
			name: "plain supersession comment on canceled issue",
			iss: Issue{
				CanonicalState: StateCanceled,
				Comments: []Comment{
					{ID: "c1", Body: "Superseded by SHL-250: replaced deliverable", CreatedAt: t0, UpdatedAt: t0},
				},
			},
			want: "SHL-250",
		},
		{
			name: "markdown link supersession comment from FormatConsolidationSourceComment",
			iss: Issue{
				CanonicalState: StateCanceled,
				Comments: []Comment{
					{
						ID:        "c1",
						Body:      FormatConsolidationSourceComment(ConsolidationModeSupersede, "SHL-4", "https://linear.app/shllai/issue/SHL-4", "Replacement", "Re-scoped"),
						CreatedAt: t0,
						UpdatedAt: t0,
					},
				},
			},
			want: "SHL-4",
		},
		{
			name: "latest supersession comment wins",
			iss: Issue{
				CanonicalState: StateCanceled,
				Comments: []Comment{
					{ID: "c1", Body: "Superseded by shl-10", CreatedAt: t0, UpdatedAt: t0},
					{ID: "c2", Body: "Superseded by shl-20", CreatedAt: t1, UpdatedAt: t1},
				},
			},
			want: "SHL-20",
		},
		{
			name: "ordinary canceled issue without supersession comment",
			iss: Issue{
				CanonicalState: StateCanceled,
				Comments: []Comment{
					{ID: "c1", Body: "Canceled due to scope cut"},
				},
			},
			want: "",
		},
		{
			name: "non-canceled issue ignores supersession comment",
			iss: Issue{
				CanonicalState: StateReady,
				Comments: []Comment{
					{ID: "c1", Body: "Superseded by SHL-250: reopened later"},
				},
			},
			want: "",
		},
		{
			name: "done issue ignores supersession comment",
			iss: Issue{
				CanonicalState: StateDone,
				Comments: []Comment{
					{ID: "c1", Body: "Superseded by SHL-250"},
				},
			},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractSupersededBy(tc.iss); got != tc.want {
				t.Errorf("ExtractSupersededBy = %q, want %q", got, tc.want)
			}
		})
	}
}
