package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"grid/api"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func runCLIWithHost(t *testing.T, origin string, args ...string) (string, string, error) {
	t.Helper()
	origHostsPath := hostsPathFn
	hostsPathFn = func() (string, error) { return filepath.Join(t.TempDir(), "hosts.yaml"), nil }
	t.Cleanup(func() { hostsPathFn = origHostsPath })

	root := newRootCmd()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	fullArgs := append([]string{"--host", origin}, args...)
	root.SetArgs(fullArgs)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

func TestPlanBindingsCLI_EndToEnd(t *testing.T) {
	ctx := context.Background()
	hostID := "host_y8m4k2qx7n3p"
	host, err := planbindings.OpenSQLiteHost(filepath.Join(t.TempDir(), "state.db"), planbindings.WithHostID(hostID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	pbSvc := planbindings.NewService(host)

	pageA := "pg_3mx8k4qp9w2d"
	pane1 := "pane_01JXYZ00000000000000000001"
	tab1 := "tab_7kf3m9x2qp4d"
	tab2 := "tab_4vn8p2w6ry9z"
	foreignTab := "tab_9fx2r6m3vw7b"
	if err := host.AddTab(ctx, tab1, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, tab2, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.RegisterForeignTab(ctx, foreignTab, "host_9p3n7xq2k4m8"); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(api.NewPlanBindingsHandler(pbSvc))
	t.Cleanup(ts.Close)

	// 1. Bind Plan A with Operator Tab (--json).
	out, _, err := runCLIWithHost(t, ts.URL,
		"plan", "bind", "shllai:960a9fcf1722",
		"--operator", tab1,
		"--operator-root", "/repo/grid",
		"--json",
	)
	if err != nil {
		t.Fatalf("bind plan A: %v (out=%s)", err, out)
	}
	var bindEnv struct {
		OK     bool                           `json:"ok"`
		Result gridv2.PlanBindingMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &bindEnv); err != nil {
		t.Fatalf("decode bind JSON: %v (raw=%s)", err, out)
	}
	if !bindEnv.OK || bindEnv.Result.Binding.PlanKey != "shllai:960a9fcf1722" || bindEnv.Result.Binding.OperatorTabID != tab1 {
		t.Fatalf("unexpected bind receipt: %+v", bindEnv)
	}

	// 2. Bind Plan B without Operator Tab (human text output).
	out, _, err = runCLIWithHost(t, ts.URL,
		"plan", "bind", "acme-eng:plan-alpha-2026",
		"--operator-root", "/repo/alpha",
	)
	if err != nil {
		t.Fatalf("bind plan B: %v (out=%s)", err, out)
	}
	if !strings.Contains(out, "acme-eng:plan-alpha-2026") || !strings.Contains(out, "no operator tab") {
		t.Fatalf("unexpected bind text output: %q", out)
	}

	// 3. Bare `grid plan bindings` lists both plans (--json and text).
	out, _, err = runCLIWithHost(t, ts.URL, "plan", "bindings", "--json")
	if err != nil {
		t.Fatalf("list --json: %v", err)
	}
	var listEnv struct {
		OK     bool                        `json:"ok"`
		Result gridv2.ListPlanBindingsResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &listEnv); err != nil {
		t.Fatalf("decode list JSON: %v", err)
	}
	if !listEnv.OK || listEnv.Result.HostID != hostID || len(listEnv.Result.Bindings) != 2 {
		t.Fatalf("unexpected list result: %+v", listEnv)
	}

	// 4. Operator assignment rejects foreign Tab.
	_, _, err = runCLIWithHost(t, ts.URL,
		"plan", "bindings", "operator", "acme-eng:plan-alpha-2026",
		"--tab", foreignTab,
		"--json",
	)
	if err == nil {
		t.Fatal("expected foreign Tab operator assignment to fail")
	}

	// 5. Assign owned Tab 2 as operator, then take over back to Tab 1 with --expect-operator and --handoff-note, then clear it.
	out, _, err = runCLIWithHost(t, ts.URL,
		"plan", "bindings", "operator", "acme-eng:plan-alpha-2026",
		"--tab", tab2,
		"--json",
	)
	if err != nil {
		t.Fatalf("operator assign: %v (out=%s)", err, out)
	}
	var opEnv struct {
		OK     bool                           `json:"ok"`
		Result gridv2.PlanBindingMutationResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &opEnv); err != nil || !opEnv.OK || opEnv.Result.Binding.OperatorTabID != tab2 {
		t.Fatalf("unexpected operator assign env: %+v err=%v", opEnv, err)
	}

	out, _, err = runCLIWithHost(t, ts.URL,
		"plan", "bindings", "operator", "acme-eng:plan-alpha-2026",
		"--tab", tab1,
		"--expect-operator", tab2,
		"--handoff-note", "Plan handoff via CLI",
		"--deliver-handoff",
		"--json",
	)
	if err != nil {
		t.Fatalf("operator takeover: %v (out=%s)", err, out)
	}
	opEnv = struct {
		OK     bool                           `json:"ok"`
		Result gridv2.PlanBindingMutationResp `json:"result"`
	}{}
	if err := json.Unmarshal([]byte(out), &opEnv); err != nil || !opEnv.OK ||
		opEnv.Result.Binding.OperatorTabID != tab1 ||
		opEnv.Result.PreviousOperatorTabID != tab2 ||
		opEnv.Result.HandoffSummary == nil ||
		!strings.Contains(opEnv.Result.HandoffSummary.Text, "Plan handoff via CLI") {
		t.Fatalf("unexpected operator takeover env: %+v err=%v", opEnv, err)
	}

	out, _, err = runCLIWithHost(t, ts.URL,
		"plan", "bindings", "operator", "acme-eng:plan-alpha-2026",
		"--clear",
		"--json",
	)
	if err != nil {
		t.Fatalf("operator clear: %v (out=%s)", err, out)
	}
	opEnv = struct {
		OK     bool                           `json:"ok"`
		Result gridv2.PlanBindingMutationResp `json:"result"`
	}{}
	if err := json.Unmarshal([]byte(out), &opEnv); err != nil || !opEnv.OK || opEnv.Result.Binding.OperatorTabID != "" {
		t.Fatalf("unexpected operator clear env: %+v err=%v", opEnv, err)
	}

	// 6. Scoped unbind of Plan B leaves Plan A intact.
	out, _, err = runCLIWithHost(t, ts.URL,
		"plan", "unbind", "acme-eng:plan-alpha-2026",
		"--json",
	)
	if err != nil {
		t.Fatalf("unbind: %v (out=%s)", err, out)
	}
	var ubEnv struct {
		OK     bool                  `json:"ok"`
		Result gridv2.UnbindPlanResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &ubEnv); err != nil || !ubEnv.OK || ubEnv.Result.UnboundPlanKey != "acme-eng:plan-alpha-2026" || len(ubEnv.Result.Bindings) != 1 || ubEnv.Result.Bindings[0].PlanKey != "shllai:960a9fcf1722" {
		t.Fatalf("unexpected unbind env: %+v err=%v", ubEnv, err)
	}

	// 7. Validation rejects bare unqualified plan key, missing --tab/--clear,
	//    and removed duplicate nested bindings subcommands.
	if _, _, err := runCLIWithHost(t, ts.URL, "plan", "bind", "960a9fcf1722"); err == nil {
		t.Fatal("expected bare plan slug to be rejected")
	}
	if _, _, err := runCLIWithHost(t, ts.URL, "plan", "bindings", "operator", "shllai:960a9fcf1722"); err == nil {
		t.Fatal("expected operator without --tab or --clear to be rejected")
	}
	for _, dup := range [][]string{
		{"plan", "bindings", "bind", "shllai:960a9fcf1722"},
		{"plan", "bindings", "unbind", "shllai:960a9fcf1722"},
		{"plan", "bindings", "list"},
	} {
		if _, _, err := runCLIWithHost(t, ts.URL, dup...); err == nil {
			t.Errorf("removed duplicate nested path %v unexpectedly succeeded", dup)
		}
	}
}
