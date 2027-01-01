package operator

import (
	"strings"
	"testing"
)

func TestParseWatchKind(t *testing.T) {
	for _, k := range []WatchKind{WatchKindPane, WatchKindGitHubPR, WatchKindShell, WatchKindNote} {
		got, err := ParseWatchKind(string(k))
		if err != nil || got != k {
			t.Errorf("ParseWatchKind(%q) = %q, %v; want %q, nil", k, got, err, k)
		}
	}
	for _, retired := range []string{"linear", "slack", "task", "email", ""} {
		_, err := ParseWatchKind(retired)
		if err == nil || !isInvalid(err) {
			t.Errorf("ParseWatchKind(%q) = %v, want *InvalidError", retired, err)
		}
	}
}

func TestAttemptIDAndWorktreeNameFor(t *testing.T) {
	pk := PlanKey{Org: "shllai", Project: "960a9fcf1722"}
	id := AttemptID(pk, "shl-22")
	if id != "plan:shllai:960a9fcf1722:SHL-22" {
		t.Fatalf("AttemptID = %q", id)
	}
	gotPK, key, ok := ParseAttemptID(id)
	if !ok || gotPK != pk || key != "SHL-22" {
		t.Fatalf("ParseAttemptID = %+v, %q, %v", gotPK, key, ok)
	}
	for _, bad := range []string{
		"plan-shl-22",
		"plan:host-operator:SHL-22", // legacy 3-part workspace-scoped id rejected
		"plan::proj:SHL-22",
		"plan:org::SHL-22",
		"plan:org:proj:",
		"plan:bad/org:proj:SHL-22",
		"plan:org:proj:SHL:22",
		"plan:Org:proj:SHL-22",
		"plan:org:Proj:SHL-22",
	} {
		if _, _, ok := ParseAttemptID(bad); ok {
			t.Errorf("ParseAttemptID(%q) = true, want false", bad)
		}
	}

	if got := WorktreeNameFor(Attempt{ID: id, Workspace: "host-operator", PlanKey: pk, IssueKey: "SHL-22"}); got != "plan-shllai_960a9fcf1722_shl-22" {
		t.Errorf("WorktreeNameFor(plan) = %q, want plan-shllai_960a9fcf1722_shl-22", got)
	}
	if got := WorktreeNameFor(Attempt{ID: "ab12"}); got != "ab12" {
		t.Errorf("WorktreeNameFor(ab12) = %q, want ab12", got)
	}
	if got := WorktreeNameFor(Attempt{ID: "ws:ab12"}); got != "ws-ab12" {
		t.Errorf("WorktreeNameFor(ws:ab12) = %q, want ws-ab12", got)
	}
}

func TestNormalizeCheckEvery(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		given   string
		want    *string
		wantErr string
	}{
		{"pane forces null", probePane, "2m", nil, ""},
		{"none forces null", probeNone, "2m", nil, ""},
		{"shell default 5m", probeShell, "", strPtr("5m"), ""},
		{"explicit value kept verbatim", probeShell, "2m", strPtr("2m"), ""},
		{"floor value accepted", probeShell, "1m", strPtr("1m"), ""},
		{"below floor rejected", probeShell, "30s", nil, "below the 1m0s floor"},
		{"invalid duration rejected", probeShell, "often", nil, "invalid --check-every"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeCheckEvery(tc.mode, tc.given)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("normalizeCheckEvery(%q, %q) err = %v, want %q", tc.mode, tc.given, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeCheckEvery(%q, %q): %v", tc.mode, tc.given, err)
			}
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("normalizeCheckEvery(%q, %q) = %v, want %v", tc.mode, tc.given, got, tc.want)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func TestValidateWatch(t *testing.T) {
	shellWatch := Watch{
		ID: "x", Kind: WatchKindShell,
		Probe: ProbeSpec{Mode: probeShell, Argv: []string{"true"}, Fields: []string{"a"}},
	}
	tests := []struct {
		name    string
		mutate  func(*Watch)
		wantErr string
	}{
		{"valid shell watch", nil, ""},
		{"unknown kind", func(w *Watch) { w.Kind = "linear" }, "unknown kind"},
		{"kind-forbidden probe mode", func(w *Watch) { w.Kind = WatchKindNote }, "does not allow probe mode"},
		{"shell probe without argv", func(w *Watch) { w.Probe.Argv = nil }, "requires --argv"},
		{"shell probe without fields", func(w *Watch) { w.Probe.Fields = nil }, "requires --fields"},
		{"malformed done_when names the clause", func(w *Watch) { w.DoneWhen = strPtr(`state == MERGED`) }, "invalid --done-when"},
		{"valid done_when", func(w *Watch) { w.DoneWhen = strPtr(`state == "MERGED"`) }, ""},
		{"pane requires workspace", func(w *Watch) { w.Kind = WatchKindPane; w.Probe = ProbeSpec{Mode: probePane}; w.Workspace = "" }, "requires a workspace"},
		{"pane with workspace", func(w *Watch) { w.Kind = WatchKindPane; w.Probe = ProbeSpec{Mode: probePane}; w.Workspace = "ws" }, ""},
		{"invalid workspace", func(w *Watch) { w.Workspace = "bad/ws" }, "invalid workspace"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := shellWatch
			if tc.mutate != nil {
				tc.mutate(&w)
			}
			err := validateWatch(w)
			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("validateWatch = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("validateWatch = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestWatchDone(t *testing.T) {
	tests := []struct {
		name string
		w    Watch
		want bool
	}{
		{"null done_when is never done", Watch{Kind: WatchKindPane}, false},
		{"done_when fires on last", Watch{
			DoneWhen: strPtr(`state == "MERGED"`),
			Last:     map[string]interface{}{"state": "MERGED"},
		}, true},
		{"done_when false on last", Watch{
			DoneWhen: strPtr(`state == "MERGED"`),
			Last:     map[string]interface{}{"state": "OPEN"},
		}, false},
		{"unparseable stored done_when is not done (fail-safe)", Watch{
			DoneWhen: strPtr(`state == MERGED`),
			Last:     map[string]interface{}{"state": "MERGED"},
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := watchDone(tc.w); got != tc.want {
				t.Errorf("watchDone = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseOperatorReportStatusAndAttemptValidation(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want OperatorReportStatus
	}{
		{"pass", OperatorReportPass},
		{" PASS ", OperatorReportPass},
		{"Hold", OperatorReportHold},
	} {
		got, err := ParseOperatorReportStatus(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseOperatorReportStatus(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "fail", "done"} {
		if _, err := ParseOperatorReportStatus(bad); !isInvalid(err) {
			t.Errorf("ParseOperatorReportStatus(%q) expected *InvalidError, got %v", bad, err)
		}
	}

	pk := PlanKey{Org: "shllai", Project: "960a9fcf1722"}
	valid := Attempt{
		ID:                  AttemptID(pk, "SHL-1"),
		Workspace:           "host_1",
		PlanKey:             pk,
		IssueKey:            "SHL-1",
		ExecutionMode:       "operator",
		AttemptSeq:          2,
		DispatchedAt:        "2026-12-31T10:00:00Z",
		OperatorTabID:       "tab_7kf3m9x2qp4d",
		ClaimedAt:           "2026-12-31T10:00:00Z",
		ReportStatus:        OperatorReportHold,
		ReportEvidence:      "missing smoke check",
		ReportMissingChecks: []string{"smoke"},
		ReportedAt:          "2026-12-31T10:05:00Z",
		ReportAttemptSeq:    2,
	}
	if err := ValidateAttempt(valid); err != nil {
		t.Fatalf("ValidateAttempt(valid) = %v", err)
	}
	badStatus := valid
	badStatus.ReportStatus = "bogus"
	if err := ValidateAttempt(badStatus); !isInvalid(err) {
		t.Errorf("expected *InvalidError for bad report_status, got %v", err)
	}
	badSeq := valid
	badSeq.AttemptSeq = -1
	if err := ValidateAttempt(badSeq); !isInvalid(err) {
		t.Errorf("expected *InvalidError for negative attempt_seq, got %v", err)
	}

	for _, ph := range []LaunchErrorPhase{
		LaunchErrorPhasePreflight,
		LaunchErrorPhaseWorktreeCreate,
		LaunchErrorPhaseWorktreeInit,
		LaunchErrorPhaseSpawn,
		LaunchErrorPhaseRetry,
	} {
		got, err := ParseLaunchErrorPhase(string(ph))
		if err != nil || got != ph {
			t.Errorf("ParseLaunchErrorPhase(%q) = (%q, %v), want (%q, nil)", ph, got, err, ph)
		}
	}
	if _, err := ParseLaunchErrorPhase("unknown_phase"); !isInvalid(err) {
		t.Errorf("ParseLaunchErrorPhase(unknown_phase) expected *InvalidError, got %v", err)
	}

	withErrors := valid
	withErrors.DispatchedBase = "main"
	withErrors.LaunchError = &AttemptError{
		Code:       "worktree_init_failed",
		Phase:      LaunchErrorPhaseWorktreeInit,
		Message:    "wt init exited 7",
		OccurredAt: "2026-12-31T10:01:00Z",
	}
	withErrors.RetryError = &AttemptError{
		Code:       "worktree_protected",
		Phase:      LaunchErrorPhaseRetry,
		Message:    "dirty worktree",
		OccurredAt: "2026-12-31T10:02:00Z",
		RetryMode:  "fresh",
	}
	if err := ValidateAttempt(withErrors); err != nil {
		t.Fatalf("ValidateAttempt(withErrors) = %v", err)
	}
	badLaunchPhase := withErrors
	badLaunchPhase.LaunchError = &AttemptError{Phase: "bad", Message: "x"}
	if err := ValidateAttempt(badLaunchPhase); !isInvalid(err) {
		t.Errorf("expected *InvalidError for bad LaunchError.Phase, got %v", err)
	}
}
