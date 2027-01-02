package gridv2

import (
	"errors"
	"net/http"
	"testing"
)

func TestEnumRoundTrips(t *testing.T) {
	for _, k := range []TabKind{TabTerminal, TabWebview, TabPlan, TabSettings} {
		got, err := ParseTabKind(k.String())
		if err != nil || got != k {
			t.Fatalf("ParseTabKind(%q) = (%q, %v)", k, got, err)
		}
	}
	if _, err := ParseTabKind("vscode"); !errors.Is(err, ErrInvalidEnum) {
		t.Fatalf("expected ErrInvalidEnum for retired vscode kind, got %v", err)
	}
	if _, err := ParseTabKind("gui"); !errors.Is(err, ErrInvalidEnum) {
		t.Fatalf("expected ErrInvalidEnum for retired gui kind, got %v", err)
	}

	for _, n := range []LayoutNodeType{LayoutSplit, LayoutPane} {
		got, err := ParseLayoutNodeType(n.String())
		if err != nil || got != n {
			t.Fatalf("ParseLayoutNodeType(%q) = (%q, %v)", n, got, err)
		}
	}
	for _, d := range []SplitDir{SplitHorizontal, SplitVertical} {
		got, err := ParseSplitDir(d.String())
		if err != nil || got != d {
			t.Fatalf("ParseSplitDir(%q) = (%q, %v)", d, got, err)
		}
	}
	for _, s := range []SplitSide{SplitBefore, SplitAfter} {
		got, err := ParseSplitSide(s.String())
		if err != nil || got != s {
			t.Fatalf("ParseSplitSide(%q) = (%q, %v)", s, got, err)
		}
	}
	for _, m := range []TabPlacementMode{PlacementSolo, PlacementTopLeft, PlacementFocused, PlacementTabPane} {
		got, err := ParseTabPlacementMode(m.String())
		if err != nil || got != m {
			t.Fatalf("ParseTabPlacementMode(%q) = (%q, %v)", m, got, err)
		}
	}
	for _, m := range []TabMoveMode{MoveNewPage, MovePageTopLeft, MoveTabPane, MoveSplitTab} {
		got, err := ParseTabMoveMode(m.String())
		if err != nil || got != m {
			t.Fatalf("ParseTabMoveMode(%q) = (%q, %v)", m, got, err)
		}
	}
	for _, m := range []PlanViewportMode{PlanViewportDAG, PlanViewportList} {
		got, err := ParsePlanViewportMode(m.String())
		if err != nil || got != m {
			t.Fatalf("ParsePlanViewportMode(%q) = (%q, %v)", m, got, err)
		}
	}
	for _, s := range []TerminalLiveState{TerminalLive, TerminalExited, TerminalRestorable, TerminalMissing, TerminalDaemonUnavailable} {
		got, err := ParseTerminalLiveState(s.String())
		if err != nil || got != s {
			t.Fatalf("ParseTerminalLiveState(%q) = (%q, %v)", s, got, err)
		}
	}
	for _, s := range []TabLiveState{TabStateLoading, TabStateReady, TabStateUnreachable, TabStateBlocked} {
		got, err := ParseTabLiveState(s.String())
		if err != nil || got != s {
			t.Fatalf("ParseTabLiveState(%q) = (%q, %v)", s, got, err)
		}
	}
	for _, h := range []StoreHealth{StoreOK, StoreCorrupt} {
		got, err := ParseStoreHealth(h.String())
		if err != nil || got != h {
			t.Fatalf("ParseStoreHealth(%q) = (%q, %v)", h, got, err)
		}
	}
	for _, e := range []DaemonEngineStatus{EngineRunning, EngineNotStarted, EngineLost, EngineUnreachable} {
		got, err := ParseDaemonEngineStatus(e.String())
		if err != nil || got != e {
			t.Fatalf("ParseDaemonEngineStatus(%q) = (%q, %v)", e, got, err)
		}
	}
	for _, o := range []OpLookupStatus{OpStatusCommitted, OpStatusInFlight, OpStatusUnknown} {
		got, err := ParseOpLookupStatus(o.String())
		if err != nil || got != o {
			t.Fatalf("ParseOpLookupStatus(%q) = (%q, %v)", o, got, err)
		}
	}
	for _, r := range []OperatorRole{OperatorRolePlan, OperatorRoleHost} {
		got, err := ParseOperatorRole(r.String())
		if err != nil || got != r {
			t.Fatalf("ParseOperatorRole(%q) = (%q, %v)", r, got, err)
		}
	}
	if _, err := ParseOperatorRole("admin"); !errors.Is(err, ErrInvalidEnum) {
		t.Fatalf("expected ErrInvalidEnum for unknown operator role, got %v", err)
	}
}

func TestPathBuilders(t *testing.T) {
	if got := OpLookupPath("op_01"); got != "/api/grid/ops/op_01" {
		t.Fatalf("OpLookupPath = %q", got)
	}
	if got := PageUpdatePath("pg_3mx8k4qp9w2d"); got != "/api/grid/pages/pg_3mx8k4qp9w2d/update" {
		t.Fatalf("PageUpdatePath = %q", got)
	}
	if got := PageLayoutWeightsPath("pg_3mx8k4qp9w2d"); got != "/api/grid/pages/pg_3mx8k4qp9w2d/layout/weights" {
		t.Fatalf("PageLayoutWeightsPath = %q", got)
	}
	if got := PageClosePath("pg_3mx8k4qp9w2d"); got != "/api/grid/pages/pg_3mx8k4qp9w2d/close" {
		t.Fatalf("PageClosePath = %q", got)
	}
	if got := TabGetPath("tab_7kf3m9x2qp4d"); got != "/api/grid/tabs/tab_7kf3m9x2qp4d" {
		t.Fatalf("TabGetPath = %q", got)
	}
	if got := TabUpdatePath("tab_7kf3m9x2qp4d"); got != "/api/grid/tabs/tab_7kf3m9x2qp4d/update" {
		t.Fatalf("TabUpdatePath = %q", got)
	}
	if got := TabSplitPath("tab_7kf3m9x2qp4d"); got != "/api/grid/tabs/tab_7kf3m9x2qp4d/split" {
		t.Fatalf("TabSplitPath = %q", got)
	}
	if got := TabMovePath("tab_7kf3m9x2qp4d"); got != "/api/grid/tabs/tab_7kf3m9x2qp4d/move" {
		t.Fatalf("TabMovePath = %q", got)
	}
	if got := TabClosePath("tab_7kf3m9x2qp4d"); got != "/api/grid/tabs/tab_7kf3m9x2qp4d/close" {
		t.Fatalf("TabClosePath = %q", got)
	}
	if got := TabRespawnPath("tab_7kf3m9x2qp4d"); got != "/api/grid/tabs/tab_7kf3m9x2qp4d/respawn" {
		t.Fatalf("TabRespawnPath = %q", got)
	}
}

func TestValidationRejectsMismatchedPayloads(t *testing.T) {
	if err := ValidateNewTabSpec(NewTabSpec{
		Kind:    TabTerminal,
		Webview: &WebviewTabSpec{URL: "https://example.org"},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("mismatched terminal+webview err = %v, want ErrValidation", err)
	}

	if err := ValidateNewTabSpec(NewTabSpec{
		Kind:    TabWebview,
		Webview: &WebviewTabSpec{URL: "javascript:alert(1)"},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("javascript webview url err = %v, want ErrValidation", err)
	}
	if err := ValidateNewTabSpec(NewTabSpec{
		Kind:    TabWebview,
		Webview: &WebviewTabSpec{URL: "data:text/html,<h1>hi</h1>"},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("data webview url err = %v, want ErrValidation", err)
	}
	if err := ValidateNewTabSpec(NewTabSpec{
		Kind:    TabWebview,
		Webview: &WebviewTabSpec{URL: "//evil.example/foo"},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("protocol-relative webview url err = %v, want ErrValidation", err)
	}
	for _, okURL := range []string{
		"/present/host_y8m4k2qx7n3p/3f9a2c8e1b77/mock.html?v=1",
		"/proxy/5173/",
		"/files/doc.md",
		"https://example.org/path",
	} {
		if err := ValidateNewTabSpec(NewTabSpec{
			Kind:    TabWebview,
			Webview: &WebviewTabSpec{URL: okURL},
		}); err != nil {
			t.Fatalf("valid webview url %q rejected: %v", okURL, err)
		}
	}

	if err := ValidateNewTabSpec(NewTabSpec{
		Kind: TabPlan,
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("plan without project_ref err = %v, want ErrValidation", err)
	}

	if err := ValidatePlacement(TabPlacement{
		Mode:   PlacementSolo,
		PageID: "pg_3mx8k4qp9w2d",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("solo with page_id err = %v, want ErrValidation", err)
	}

	if err := ValidateMoveTarget(TabMoveTarget{
		Mode:        MoveSplitTab,
		TargetTabID: "tab_7kf3m9x2qp4d",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("split_tab without dir err = %v, want ErrValidation", err)
	}

	// Non-API paths pass version negotiation regardless of headers.
	if status, apiErr := NegotiateAPIVersionRequest(http.MethodGet, "/tab_7kf3m9x2qp4d", http.Header{}); status != 0 || apiErr != nil {
		t.Fatalf("non-api path blocked: (%d, %+v)", status, apiErr)
	}
}

func TestIsRestorableTerminalStateAndBatchRespawnStatus(t *testing.T) {
	if IsRestorableTerminalState(TerminalLive) {
		t.Fatal("TerminalLive must not be restorable")
	}
	for _, st := range []TerminalLiveState{
		TerminalExited,
		TerminalRestorable,
		TerminalMissing,
		TerminalDaemonUnavailable,
	} {
		if !IsRestorableTerminalState(st) {
			t.Errorf("IsRestorableTerminalState(%q) = false, want true", st)
		}
	}

	for _, status := range []BatchRespawnStatus{
		BatchRespawnRespawned,
		BatchRespawnSkipped,
		BatchRespawnError,
	} {
		parsed, err := ParseBatchRespawnStatus(status.String())
		if err != nil || parsed != status {
			t.Errorf("ParseBatchRespawnStatus(%q) = (%q, %v), want (%q, nil)", status, parsed, err, status)
		}
	}
	if _, err := ParseBatchRespawnStatus("bogus"); !errors.Is(err, ErrInvalidEnum) {
		t.Errorf("ParseBatchRespawnStatus(bogus) err = %v, want ErrInvalidEnum", err)
	}
}
