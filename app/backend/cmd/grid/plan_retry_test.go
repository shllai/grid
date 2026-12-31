package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPlanRetry_ServerRoutedWithHintAndFailClosedAndRefusals(t *testing.T) {
	t.Run("server-routed with --hint", func(t *testing.T) {
		fake, cronDir := clearRig(t)
		fake.issues = append(fake.issues, &clearIssue{key: "SHL-13", kind: "build", state: "Needs Input"})

		out, err := runPlanCLI(t, "", "retry", "shl-13", "--hint", "Rebase onto origin/main first", "--json")
		if err != nil {
			t.Fatalf("retry failed: %v (%s)", err, out)
		}
		comments := fake.find("SHL-13").comments
		if len(comments) != 1 || comments[0] != "Retry hint: Rebase onto origin/main first" {
			t.Fatalf("comments = %v", comments)
		}
		if fake.find("SHL-13").state != "Ready" {
			t.Fatalf("state = %q, want Ready", fake.find("SHL-13").state)
		}
		if got := woken(t, cronDir); !slices.Equal(got, []string{activePlanRig.hostID}) {
			t.Fatalf("woken = %v", got)
		}

		var doc struct {
			OK     bool             `json:"ok"`
			Result planRetryReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		if !doc.OK || doc.Result.Issue != "SHL-13" || doc.Result.State != "Ready" || doc.Result.HintCommentID != "cm" {
			t.Fatalf("unexpected receipt: %+v", doc)
		}
	})

	t.Run("fails closed when server is unreachable", func(t *testing.T) {
		fake, cronDir := clearRig(t)
		fake.issues = append(fake.issues, &clearIssue{key: "SHL-14", kind: "research", state: "Needs Input"})
		useDaemon(t, nil)

		if _, err := runPlanCLI(t, "Check edge case\n", "retry", "SHL-14", "--hint", "-", "--json"); err == nil || exitCode(err) != 1 {
			t.Fatalf("expected fail-closed exit 1, got %v", err)
		}
		if fake.find("SHL-14").state != "Needs Input" || len(fake.writes) != 0 || len(woken(t, cronDir)) != 0 {
			t.Fatalf("unreachable retry mutated state: %+v writes=%v woken=%v", fake.find("SHL-14"), fake.writes, woken(t, cronDir))
		}
	})

	t.Run("refuses human-owned and terminal issues without writing", func(t *testing.T) {
		fake, _ := clearRig(t)
		fake.issues = append(fake.issues,
			&clearIssue{key: "SHL-20", kind: "build", state: "Done"},
			&clearIssue{key: "SHL-21", kind: "build", state: "Canceled"},
		)
		for _, tc := range []struct {
			name string
			key  string
		}{
			{"decision", "SHL-105"},
			{"gate", "SHL-106"},
			{"done build", "SHL-20"},
			{"canceled build", "SHL-21"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := len(fake.writes)
				if _, err := runPlanCLI(t, "", "retry", tc.key); err == nil {
					t.Fatalf("expected error retrying %s", tc.key)
				}
				if len(fake.writes) != before {
					t.Fatalf("refused retry wrote to Linear: %v", fake.writes[before:])
				}
			})
		}
	})

	t.Run("routes --clone, --clone-url, --group, and --op-id through clone-and-retry", func(t *testing.T) {
		clearRig(t)
		var (
			gotPath string
			gotBody map[string]any
		)
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issue":       "SHL-13",
				"state":       "Ready",
				"cloned_repo": "payments",
				"cloned_path": "/code/payments",
				"op_id":       gotBody["op_id"],
				"woke":        []any{},
			})
		})

		out, err := runPlanCLI(t, "", "retry", "SHL-13", "--clone-url", "https://github.com/org/payments.git", "--group", "work", "--op-id", "op_testclone123", "--json")
		if err != nil {
			t.Fatalf("retry --clone-url failed: %v (%s)", err, out)
		}
		if !strings.HasSuffix(gotPath, "/issues/SHL-13/clone-and-retry") {
			t.Fatalf("path = %q, want .../clone-and-retry", gotPath)
		}
		if gotBody["url"] != "https://github.com/org/payments.git" || gotBody["group"] != "work" || gotBody["op_id"] != "op_testclone123" {
			t.Fatalf("unexpected request body: %+v", gotBody)
		}

		// --clone alone hits clone-and-retry with empty url.
		gotBody = nil
		out2, err := runPlanCLI(t, "", "retry", "SHL-13", "--clone", "--op-id", "op_testclone456", "--json")
		if err != nil {
			t.Fatalf("retry --clone failed: %v (%s)", err, out2)
		}
		if !strings.HasSuffix(gotPath, "/issues/SHL-13/clone-and-retry") || gotBody["op_id"] != "op_testclone456" {
			t.Fatalf("unexpected --clone request: path=%q body=%+v", gotPath, gotBody)
		}

		// --group without --clone-url fails fast as usage error (exit 2).
		if _, err := runPlanCLI(t, "", "retry", "SHL-13", "--group", "work"); err == nil || exitCode(err) != 2 {
			t.Fatalf("expected usage error exit 2 for --group without --clone-url, got %v", err)
		}
	})
}
