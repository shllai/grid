package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"grid/internal/planmachine"
)

func TestPlanPolicyPreviewWorktreePreflightAndRetryModeCLI(t *testing.T) {
	t.Run("policy --preview calls /policy/preview without mutating Linear", func(t *testing.T) {
		fake, _ := clearRig(t)
		var gotPath string
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(planmachine.PolicyPreviewResult{
				ProjectSlug: clearSlug,
				AuthorityPreview: planmachine.AuthorityPreview{
					EnablingDeliver: true,
					EligibleImmediateMerges: []planmachine.MergePreviewItem{
						{IssueKey: "SHL-101", PRNumber: 12, PRURL: "https://github.com/o/r/pull/12", BaseRefName: "main", Checks: "pass", MergeMode: "merge-auto"},
					},
					ReleaseAuthorizationNote: planmachine.ReleaseAuthorizationNote,
				},
			})
		})

		out, err := runPlanCLI(t, "", "policy", "--authority", "deliver", "--preview", "--json")
		if err != nil {
			t.Fatalf("policy --preview failed: %v (%s)", err, out)
		}
		if !strings.HasSuffix(gotPath, "/policy/preview") {
			t.Fatalf("path = %q, want .../policy/preview", gotPath)
		}
		if len(fake.writes) != 0 {
			t.Fatalf("policy --preview mutated Linear: %v", fake.writes)
		}
		if !strings.Contains(out, "SHL-101") {
			t.Fatalf("expected SHL-101 in preview output: %s", out)
		}

		// --preview with no policy flags fails with usage exit 2.
		if _, err := runPlanCLI(t, "", "policy", "--preview"); err == nil || exitCode(err) != 2 {
			t.Fatalf("expected exit 2 for empty --preview, got %v", err)
		}
	})

	t.Run("retry --worktree-mode passes worktree_mode and validates invalid values", func(t *testing.T) {
		clearRig(t)
		var gotBody map[string]any
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issue":         "SHL-13",
				"state":         "Ready",
				"worktree_mode": gotBody["worktree_mode"],
				"woke":          []any{},
			})
		})

		out, err := runPlanCLI(t, "", "retry", "SHL-13", "--worktree-mode", "fresh", "--json")
		if err != nil {
			t.Fatalf("retry --worktree-mode fresh failed: %v (%s)", err, out)
		}
		if gotBody["worktree_mode"] != "fresh" {
			t.Fatalf("worktree_mode = %v, want fresh", gotBody["worktree_mode"])
		}

		if _, err := runPlanCLI(t, "", "retry", "SHL-13", "--worktree-mode", "bogus"); err == nil || exitCode(err) != 2 {
			t.Fatalf("expected exit 2 for invalid --worktree-mode, got %v", err)
		}
	})

	t.Run("worktree cleanup routes to /issues/{key}/worktree/cleanup", func(t *testing.T) {
		clearRig(t)
		var gotPath string
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issue":   "SHL-13",
				"removed": true,
				"path":    "/tmp/wt/shl-13",
				"branch":  "plan-shl-13",
				"worktree": map[string]any{
					"path":   "/tmp/wt/shl-13",
					"exists": false,
				},
			})
		})

		out, err := runPlanCLI(t, "", "worktree", "cleanup", "SHL-13", "--json")
		if err != nil {
			t.Fatalf("worktree cleanup failed: %v (%s)", err, out)
		}
		if !strings.HasSuffix(gotPath, "/issues/SHL-13/worktree/cleanup") || !strings.Contains(out, `"removed": true`) {
			t.Fatalf("unexpected cleanup output path=%q out=%s", gotPath, out)
		}
	})

	t.Run("preflight routes to /issues/{key}/preflight", func(t *testing.T) {
		clearRig(t)
		var gotPath string
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issue": "SHL-13",
				"preflight": planmachine.PlanLaunchPreflightView{
					Status:             planmachine.PreflightError,
					Code:               "worktree_init_fab_mismatch",
					Message:            "non-fab mismatch",
					WorktreeInitSource: planmachine.WorktreeInitRepoEnvrc,
					WorktreeInitScript: "fab sync",
				},
			})
		})

		out, err := runPlanCLI(t, "", "preflight", "SHL-13", "--json")
		if err != nil {
			t.Fatalf("preflight failed: %v (%s)", err, out)
		}
		if !strings.HasSuffix(gotPath, "/issues/SHL-13/preflight") || !strings.Contains(out, "worktree_init_fab_mismatch") {
			t.Fatalf("unexpected preflight output path=%q out=%s", gotPath, out)
		}
	})

	t.Run("plan show renders quiet_summary in JSON and human output", func(t *testing.T) {
		clearRig(t)
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": map[string]any{
					"slug_id": clearSlug,
					"name":    "Clear Plan",
					"url":     "https://linear.app/x/project/p-" + clearSlug,
					"policy":  map[string]any{"authority": "build", "merge_mode": "merge-auto", "review_cap": 3},
				},
				"issues":      []any{},
				"human_queue": []any{},
				"clear_queue": []any{},
				"quiet_summary": map[string]any{
					"state":            "quiet",
					"why":              "1 green PR ready to merge under authority: build.",
					"next_action":      "Promote authority to deliver.",
					"next_action_kind": "promote_authority",
				},
			})
		})

		humanOut, err := runPlanCLI(t, "", "show")
		if err != nil {
			t.Fatalf("show failed: %v (%s)", err, humanOut)
		}
		if !strings.Contains(humanOut, "Why: 1 green PR ready to merge under authority: build.") || !strings.Contains(humanOut, "Next: Promote authority to deliver.") {
			t.Fatalf("missing quiet_summary in human output:\n%s", humanOut)
		}

		jsonOut, err := runPlanCLI(t, "", "show", "--json")
		if err != nil {
			t.Fatalf("show --json failed: %v (%s)", err, jsonOut)
		}
		if !strings.Contains(jsonOut, `"quiet_summary"`) {
			t.Fatalf("missing quiet_summary in JSON output:\n%s", jsonOut)
		}
	})
}
