package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlanPolicyCLI(t *testing.T) {
	t.Run("read mode", func(t *testing.T) {
		clearRig(t)
		out, err := runPlanCLI(t, "", "policy", "--json")
		if err != nil {
			t.Fatalf("policy read failed: %v (%s)", err, out)
		}
		var doc struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		if !doc.OK || doc.Result.ProjectSlug != clearSlug || doc.Result.Policy.Authority != "build" {
			t.Fatalf("unexpected read result: %+v", doc)
		}
	})

	t.Run("write mode goes through server and preserves external Goal", func(t *testing.T) {
		fake, cronDir := clearRig(t)
		out, err := runPlanCLI(t, "", "policy", "--authority", "deliver", "--merge-mode", "merge-auto", "--review-cap", "5", "--json")
		if err != nil {
			t.Fatalf("policy write failed: %v (%s)", err, out)
		}
		if !slices.Equal(fake.writes, []string{"map"}) {
			t.Fatalf("writes = %v, want [map]", fake.writes)
		}
		if !strings.Contains(fake.content, "## Goal\nShip it.") {
			t.Fatalf("external Goal lost:\n%s", fake.content)
		}
		if got := woken(t, cronDir); !slices.Equal(got, []string{activePlanRig.hostID}) {
			t.Fatalf("woken = %v", got)
		}
		var doc struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Result.Policy.ReviewCap != 5 {
			t.Fatalf("unexpected receipt: %s (%v)", out, err)
		}
	})

	t.Run("fails closed when server is unreachable", func(t *testing.T) {
		fake, cronDir := clearRig(t)
		useDaemon(t, nil)
		_, err := runPlanCLI(t, "", "policy", clearSlug, "--review-cap", "2", "--json")
		if err == nil || exitCode(err) != 1 {
			t.Fatalf("expected fail-closed exit 1, got %v", err)
		}
		if len(fake.writes) != 0 || len(woken(t, cronDir)) != 0 {
			t.Fatalf("unreachable server wrote Linear=%v or woken=%v", fake.writes, woken(t, cronDir))
		}
	})

	t.Run("does not fall back on daemon 4xx refusal", func(t *testing.T) {
		fake, _ := clearRig(t)
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"daemon refused"}`))
		})
		_, err := runPlanCLI(t, "", "policy", "--authority", "deliver")
		if err == nil || !strings.Contains(err.Error(), "daemon refused") {
			t.Fatalf("err = %v, want daemon refusal", err)
		}
		if len(fake.writes) != 0 {
			t.Fatalf("4xx refusal fell back to direct Linear write: %v", fake.writes)
		}
	})

	t.Run("does not fall back on daemon timeout", func(t *testing.T) {
		fake, _ := clearRig(t)
		block := make(chan struct{})
		defer close(block)
		useDaemon(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/policy") {
				return
			}
			select {
			case <-block:
			case <-r.Context().Done():
			}
		})
		origTimeout := gridClientTimeoutFn
		gridClientTimeoutFn = func() time.Duration { return 30 * time.Millisecond }
		t.Cleanup(func() { gridClientTimeoutFn = origTimeout })

		_, err := runPlanCLI(t, "", "policy", clearSlug, "--authority", "deliver")
		if err == nil || exitCode(err) != 1 {
			t.Fatalf("expected timeout exit 1, got %v", err)
		}
		if len(fake.writes) != 0 {
			t.Fatalf("daemon timeout fell back to direct Linear write: %v", fake.writes)
		}
	})

	t.Run("local validation rejects bad flags with exit 2", func(t *testing.T) {
		fake, _ := clearRig(t)
		for _, args := range [][]string{
			{"policy", "--authority", "bogus"},
			{"policy", "--merge-mode", "bogus"},
			{"policy", "--review-cap", "-1"},
			{"policy", "--owner-host", "bad host"},
			{"policy", "--base-branch", "bad..branch"},
			{"policy", "--base-branch", "-leading-dash"},
			{"policy", "--base-branch", "bad branch"},
			{"policy", "--default-mode", "bogus"},
		} {
			_, err := runPlanCLI(t, "", args...)
			var ue *exitCodeError
			if !errors.As(err, &ue) || ue.code != exitUsage {
				t.Fatalf("%v: err = %v, want usage error exit 2", args, err)
			}
		}
		if len(fake.writes) != 0 {
			t.Fatalf("invalid flags wrote to Linear: %v", fake.writes)
		}
	})

	t.Run("owner-host flag stamps and clears owner_host", func(t *testing.T) {
		clearRig(t)
		out, err := runPlanCLI(t, "", "policy", clearSlug, "--owner-host", "mac-mini", "--json")
		if err != nil {
			t.Fatalf("policy --owner-host failed: %v (%s)", err, out)
		}
		var doc struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Result.Policy.OwnerHost != "mac-mini" {
			t.Fatalf("unexpected stamp receipt: %s (%v)", out, err)
		}
		readOut, err := runPlanCLI(t, "", "policy", clearSlug)
		if err != nil || !strings.Contains(readOut, "owner_host:   mac-mini") {
			t.Fatalf("policy human read missing owner_host: %v\n%s", err, readOut)
		}
		clearOut, err := runPlanCLI(t, "", "policy", clearSlug, "--owner-host", "", "--json")
		if err != nil {
			t.Fatalf("policy --owner-host clear failed: %v (%s)", err, clearOut)
		}
		var doc2 struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(clearOut), &doc2); err != nil || doc2.Result.Policy.OwnerHost != "" {
			t.Fatalf("expected cleared owner_host: %s (%v)", clearOut, err)
		}
	})

	t.Run("base-branch flag sets, displays, and clears base_branch", func(t *testing.T) {
		clearRig(t)
		out, err := runPlanCLI(t, "", "policy", clearSlug, "--base-branch", "feat/unified-op", "--json")
		if err != nil {
			t.Fatalf("policy --base-branch failed: %v (%s)", err, out)
		}
		var doc struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Result.Policy.BaseBranch != "feat/unified-op" {
			t.Fatalf("unexpected set receipt: %s (%v)", out, err)
		}
		readOut, err := runPlanCLI(t, "", "policy", clearSlug)
		if err != nil || !strings.Contains(readOut, "base_branch:  feat/unified-op") {
			t.Fatalf("policy human read missing base_branch: %v\n%s", err, readOut)
		}
		writeOut, err := runPlanCLI(t, "", "policy", clearSlug, "--base-branch", "release/v3.27")
		if err != nil || !strings.Contains(writeOut, "base_branch=release/v3.27") {
			t.Fatalf("policy human write missing base_branch: %v\n%s", err, writeOut)
		}
		clearOut, err := runPlanCLI(t, "", "policy", clearSlug, "--base-branch", "", "--json")
		if err != nil {
			t.Fatalf("policy --base-branch clear failed: %v (%s)", err, clearOut)
		}
		var doc2 struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(clearOut), &doc2); err != nil || doc2.Result.Policy.BaseBranch != "" {
			t.Fatalf("expected cleared base_branch: %s (%v)", clearOut, err)
		}
	})

	t.Run("default-mode flag sets, displays, and clears default_mode", func(t *testing.T) {
		clearRig(t)
		out, err := runPlanCLI(t, "", "policy", clearSlug, "--default-mode", "operator", "--json")
		if err != nil {
			t.Fatalf("policy --default-mode failed: %v (%s)", err, out)
		}
		var doc struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Result.Policy.DefaultMode != "operator" {
			t.Fatalf("unexpected set receipt: %s (%v)", out, err)
		}
		readOut, err := runPlanCLI(t, "", "policy", clearSlug)
		if err != nil || !strings.Contains(readOut, "default_mode: operator") {
			t.Fatalf("policy human read missing default_mode: %v\n%s", err, readOut)
		}
		clearOut, err := runPlanCLI(t, "", "policy", clearSlug, "--default-mode", "", "--json")
		if err != nil {
			t.Fatalf("policy --default-mode clear failed: %v (%s)", err, clearOut)
		}
		var doc2 struct {
			OK     bool                 `json:"ok"`
			Result planPolicyCLIReceipt `json:"result"`
		}
		if err := json.Unmarshal([]byte(clearOut), &doc2); err != nil || doc2.Result.Policy.DefaultMode != "" {
			t.Fatalf("expected cleared default_mode: %s (%v)", clearOut, err)
		}
	})
}

func strPtr(s string) *string { return &s }
