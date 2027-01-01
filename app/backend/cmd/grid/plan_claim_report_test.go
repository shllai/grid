package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"grid/internal/gridclient"
	"grid/internal/linear"
)

func TestPlanClaimReportAndModeCLI(t *testing.T) {
	t.Run("validation errors exit 2 without calling daemon", func(t *testing.T) {
		called := false
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusInternalServerError)
		})

		cases := [][]string{
			{"claim", "bad-key"},
			{"claim", "SHL-1", "--tab", "not_a_tab"},
			{"report", "SHL-1"},                                // neither --pass nor --hold
			{"report", "SHL-1", "--pass", "--hold", "evidence"}, // both
			{"report", "SHL-1", "--pass"},                       // empty --pass
			{"report", "SHL-1", "--hold"},                       // empty --hold
			{"report", "SHL-1", "--pass", "ok", "--tab", "bad"},
			{"issue", "mode", "SHL-1", "bogus"},
			{"propose", clearSlug, "--title", "x", "--mode", "bogus"},
			{"issue", "create", clearSlug, "--title", "x", "--mode", "bogus"},
		}
		for _, args := range cases {
			_, err := runPlanCLI(t, "", args...)
			var ue *exitCodeError
			if !errors.As(err, &ue) || ue.code != exitUsage {
				t.Errorf("%v: err = %v, want usage error exit 2", args, err)
			}
		}
		if called {
			t.Fatal("usage error should not hit daemon")
		}
	})

	t.Run("claim, report --pass/--hold, and issue mode route through daemon", func(t *testing.T) {
		var paths []string
		var bodies []map[string]any
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			paths = append(paths, r.Method+" "+r.URL.Path)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodies = append(bodies, body)
			switch {
			case strings.HasSuffix(r.URL.Path, "/claim"):
				_ = json.NewEncoder(w).Encode(gridclient.PlanClaimResponse{
					OpID: "op_123456789012345678901234",
				})
			case strings.HasSuffix(r.URL.Path, "/report"):
				status, _ := body["status"].(string)
				resp := map[string]any{
					"issue":           "SHL-10",
					"plan_key":        "shllai:" + clearSlug,
					"operator_tab_id": "tab_aaaaaaaaaaaa",
					"attempt_seq":     1,
					"status":          status,
					"state":           "Done",
					"verified":        status == "pass",
					"missing_checks":  body["missing_checks"],
					"reported_at":     "2026-12-31T15:00:00Z",
				}
				if status == "hold" {
					resp["state"] = "In Progress"
				}
				_ = json.NewEncoder(w).Encode(resp)
			case strings.HasSuffix(r.URL.Path, "/mode"):
				_ = json.NewEncoder(w).Encode(gridclient.PlanIssueModeResponse{
					Issue:         "SHL-10",
					ExecutionMode: linear.ExecutionModeOperator,
					Labels:        []string{"exec:operator"},
				})
			default:
				http.NotFound(w, r)
			}
		})

		t.Setenv("GRID_TAB_ID", "tab_aaaaaaaaaaaa")

		outClaim, err := runPlanCLI(t, "", "claim", "shl-10", "--project", clearSlug, "--json")
		if err != nil {
			t.Fatalf("claim failed: %v (%s)", err, outClaim)
		}
		if paths[0] != "POST /api/plans/"+clearSlug+"/issues/SHL-10/claim" || bodies[0]["tab_id"] != "tab_aaaaaaaaaaaa" {
			t.Fatalf("claim request = %s %+v", paths[0], bodies[0])
		}

		outHold, err := runPlanCLI(t, "", "report", "SHL-10", "--hold", "waiting deploy", "--missing", "smoke,dns", "--json")
		if err != nil {
			t.Fatalf("report --hold failed: %v (%s)", err, outHold)
		}
		if paths[1] != "POST /api/plans/_/issues/SHL-10/report" || bodies[1]["status"] != "hold" || bodies[1]["evidence"] != "waiting deploy" {
			t.Fatalf("hold request = %s %+v", paths[1], bodies[1])
		}

		outPass, err := runPlanCLI(t, "all checks green\n", "report", "SHL-10", "--pass", "-")
		if err != nil {
			t.Fatalf("report --pass failed: %v (%s)", err, outPass)
		}
		if !strings.Contains(outPass, "reported --pass on SHL-10") || bodies[2]["status"] != "pass" || bodies[2]["evidence"] != "all checks green" {
			t.Fatalf("pass output/request = %q / %+v", outPass, bodies[2])
		}

		outMode, err := runPlanCLI(t, "", "issue", "mode", "shl-10", "OPERATOR", "--json")
		if err != nil {
			t.Fatalf("issue mode failed: %v (%s)", err, outMode)
		}
		if paths[3] != "POST /api/plans/_/issues/SHL-10/mode" || bodies[3]["mode"] != "operator" {
			t.Fatalf("mode request = %s %+v", paths[3], bodies[3])
		}
	})

	t.Run("plan show and issue show display execution mode and Choose execution mode", func(t *testing.T) {
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/grid/workspace":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"store_state": "ok",
					"workspace":   map[string]any{"host_id": "host_1", "name": "host_1"},
				})
			case "/api/plans":
				_ = json.NewEncoder(w).Encode(gridclient.PlanListResponse{
					Configured: true,
					Plans:      []gridclient.PlanRow{{SlugID: clearSlug, Workspaces: []string{"host_1"}, Name: "Demo"}},
				})
			case "/api/plans/" + clearSlug:
				_ = json.NewEncoder(w).Encode(gridclient.PlanDetailResponse{
					Project: gridclient.PlanProjectView{
						SlugID: clearSlug,
						Name:   "Demo",
						URL:    "https://linear.app/shllai/project/" + clearSlug,
						Policy: linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto, ReviewCap: 3, DefaultMode: linear.ExecutionModeCode},
					},
					Issues: []gridclient.PlanIssueView{
						{
							Identifier:          "SHL-1",
							Title:               "Unlabeled",
							CanonicalState:      linear.StateReady,
							Bucket:              linear.BucketHITLActionable,
							ExecutionMode:       "",
							ExecutionModeSource: linear.ExecutionModeSourceUnset,
							Reason:              "Choose execution mode",
							Explanation:         linear.Explanation{Why: "Choose execution mode", NextToRun: "choose an execution mode"},
						},
						{
							Identifier:          "SHL-2",
							Title:               "Op task",
							CanonicalState:      linear.StateInProgress,
							Bucket:              linear.BucketAIRunning,
							ExecutionMode:       linear.ExecutionModeOperator,
							ExecutionModeSource: linear.ExecutionModeSourceIssue,
							OperatorClaim:       &gridclient.PlanOperatorClaimView{OperatorTabID: "tab_aaaaaaaaaaaa", AttemptSeq: 2},
							Explanation:         linear.Explanation{Why: "In Progress — claimed by Plan Operator", NextToRun: "grid plan report SHL-2 --pass|--hold"},
						},
					},
				})
			case "/api/plans/issues/SHL-1":
				_ = json.NewEncoder(w).Encode(linear.Issue{
					Identifier: "SHL-1",
					Title:      "Unlabeled",
					StateName:  "Todo",
					URL:        "https://linear.app/shllai/issue/SHL-1",
				})
			default:
				http.NotFound(w, r)
			}
		})

		showOut, err := runPlanCLI(t, "", "show")
		if err != nil {
			t.Fatalf("plan show failed: %v (%s)", err, showOut)
		}
		for _, want := range []string{"default_mode=code", "Choose execution mode", "operator", "[operator: tab_aaaaaaaaaaaa #2]"} {
			if !strings.Contains(showOut, want) {
				t.Errorf("plan show missing %q:\n%s", want, showOut)
			}
		}

		issOut, err := runPlanCLI(t, "", "issue", "show", "SHL-1")
		if err != nil {
			t.Fatalf("issue show failed: %v (%s)", err, issOut)
		}
		if !strings.Contains(issOut, "Mode: Choose execution mode (unset)") {
			t.Fatalf("issue show missing unset Mode line:\n%s", issOut)
		}
	})
}
