package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"grid/internal/linear"
	"grid/internal/planmachine"
)

func TestPlanTickCLI_DryRunJSONHumanAndFailClosed(t *testing.T) {
	clearRig(t)

	var gotPath, gotBody string
	useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotPath, gotBody = r.URL.Path, string(raw)
		_ = json.NewEncoder(w).Encode(planmachine.TickResult{
			ProjectSlug:   clearSlug,
			ProjectName:   "Plan to Plan",
			Workspace:     "work-ws",
			DryRun:        true,
			Changed:       true,
			HITLQuiescent: true,
			Actions: []planmachine.Action{
				{Kind: planmachine.ActionPromoteHITL, IssueKey: "SHL-5", Detail: "unblocked decision (unlocks 2)"},
			},
			WaitingCapacity: []string{"SHL-9 (review_cap 3 reached)"},
			Frontier: linear.FrontierSummary{
				HumanFrontier: []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-5"}}},
			},
		})
	})

	out, err := runPlanCLI(t, "", "tick", "--dry-run", "--max-workers", "2", "--json")
	if err != nil {
		t.Fatalf("plan tick --dry-run --json failed: %v (%s)", err, out)
	}
	if gotPath != "/api/plans/"+clearSlug+"/tick" || !strings.Contains(gotBody, `"dry_run":true`) || !strings.Contains(gotBody, `"max_workers":2`) {
		t.Fatalf("unexpected tick HTTP request: path=%q body=%s", gotPath, gotBody)
	}
	var env struct {
		OK     bool                   `json:"ok"`
		Result planmachine.TickResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal tick json: %v\n%s", err, out)
	}
	if !env.OK || !env.Result.DryRun || !env.Result.HITLQuiescent || len(env.Result.Actions) != 1 {
		t.Fatalf("unexpected tick result envelope: %+v", env)
	}

	human, err := runPlanCLI(t, "", "tick", clearSlug)
	if err != nil {
		t.Fatalf("plan tick human failed: %v (%s)", err, human)
	}
	if strings.Contains(gotBody, `"max_workers"`) {
		t.Fatalf("omitting --max-workers must not send max_workers override, got body=%s", gotBody)
	}
	if !strings.Contains(human, "promote_hitl") || !strings.Contains(human, "HITL QUIESCENT") || !strings.Contains(human, "review_cap 3 reached") {
		t.Fatalf("unexpected human output:\n%s", human)
	}

	// Skipped foreign owner rendering.
	useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(planmachine.TickResult{
			ProjectSlug: clearSlug,
			ProjectName: "Plan to Plan",
			Workspace:   "work-ws",
			OwnerHost:   "aws-01",
			Skipped:     true,
			SkipReason:  `owned by host "aws-01" (this host: "mac-mini"); run --takeover`,
			Actions:     []planmachine.Action{},
		})
	})
	skippedOut, err := runPlanCLI(t, "", "tick", clearSlug)
	if err != nil || !strings.Contains(skippedOut, "skipped:") || !strings.Contains(skippedOut, "aws-01") {
		t.Fatalf("unexpected skipped tick output (%v):\n%s", err, skippedOut)
	}

	// Unreachable server fails closed with exit 1.
	useDaemon(t, nil)
	if _, err := runPlanCLI(t, "", "tick", clearSlug); err == nil || exitCode(err) != 1 {
		t.Fatalf("expected fail-closed exit 1 when server unreachable, got %v", err)
	}
}
