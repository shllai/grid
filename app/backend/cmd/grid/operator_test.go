package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"grid/api"
	"grid/internal/apphome"
	"grid/internal/config"
	"grid/internal/gmux"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/riff"
)

func newOperatorCLITestRig(t *testing.T) (*gridpages.Store, *gridpages.Service, *httptest.Server) {
	t.Helper()
	stateRoot := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	r, srvObj := api.NewRouterAndServerWithOptions(ctx, logger, config.Config{
		Host: "127.0.0.1",
		Port: 0,
	}, false, api.RouterOptions{ServerMode: api.ServerModeHeadless})

	st := gridpages.NewIntegratedStore(filepath.Join(stateRoot, apphome.Name, "grid"), gridpages.StoreOptions{
		DefaultName:     "cli-op-host",
		CanonicalOrigin: "https://cli-op.example.org",
	})
	t.Cleanup(func() { _ = st.Close() })

	// Use real pinned gmuxd on PATH (via `just test-backend`).
	muxMgr := gridpages.NewDefaultMuxManager()
	t.Cleanup(func() {
		if sock, err := muxMgr.SocketPath(); err == nil {
			if c, cerr := gmux.Dial(context.Background(), sock, gmux.DialOptions{ClientName: "cleanup"}); cerr == nil {
				if terms, lerr := c.ListTerminals(context.Background()); lerr == nil {
					for _, tm := range terms {
						_ = c.CloseTerminal(context.Background(), tm.Ref, true)
					}
				}
				_ = c.Close()
			}
		}
	})
	sv := srvObj.InitGridService(st, muxMgr)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return st, sv, ts
}

func TestOperatorCLI_StartIdempotentAssignTakeoverClearAndStatus(t *testing.T) {
	origResolve := operatorResolveAgentFn
	operatorResolveAgentFn = func(context.Context, string, string, string, string) (riff.ResolvedAgent, error) {
		return riff.ResolvedAgent{}, errors.New("no gig in unit test")
	}
	t.Cleanup(func() { operatorResolveAgentFn = origResolve })

	st, _, ts := newOperatorCLITestRig(t)
	ctx := context.Background()

	// 1. Seed a non-terminal webview Tab and an extra terminal Tab.
	ws0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	webPage, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}
	term2, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: webPage.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: webPage.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Terminal Two"},
	}, gridpages.TerminalBinding{TerminalID: 401, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}

	// 2. `grid operator --json` spawns a visible Grid terminal Tab and binds host_operator_tab_id.
	workDir := t.TempDir()
	out, _, err := runCLIWithHost(t, ts.URL, "operator", "--dir", workDir, "--json")
	if err != nil {
		t.Fatalf("grid operator: %v (out=%s)", err, out)
	}
	var startEnv struct {
		OK     bool            `json:"ok"`
		Result operatorReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &startEnv); err != nil {
		t.Fatalf("decode start env: %v (raw=%s)", err, out)
	}
	if !startEnv.OK || !startEnv.Result.Created || gridv2.ValidateTabID(startEnv.Result.TabID) != nil {
		t.Fatalf("unexpected start receipt: %+v", startEnv)
	}
	firstOpTabID := startEnv.Result.TabID

	// 3. Running `grid operator --json` again returns Created=false idempotently with same TabID.
	out, _, err = runCLIWithHost(t, ts.URL, "operator", "--json")
	if err != nil {
		t.Fatalf("second grid operator: %v (out=%s)", err, out)
	}
	var secondEnv struct {
		OK     bool            `json:"ok"`
		Result operatorReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &secondEnv); err != nil {
		t.Fatalf("decode second env: %v", err)
	}
	if !secondEnv.OK || secondEnv.Result.Created || secondEnv.Result.TabID != firstOpTabID {
		t.Fatalf("expected idempotent hit on %s, got %+v", firstOpTabID, secondEnv)
	}

	// 4. `grid operator assign --tab <webview>` is rejected (non-terminal).
	if _, _, err := runCLIWithHost(t, ts.URL, "operator", "assign", "--tab", webPage.Tab.ID, "--json"); err == nil {
		t.Fatal("expected non-terminal tab assignment to fail")
	}

	// 5. `grid operator assign --tab <term2> --expect-operator <firstOp> --handoff-note "..."` performs takeover.
	out, _, err = runCLIWithHost(t, ts.URL,
		"operator", "assign",
		"--tab", term2.Tab.ID,
		"--expect-operator", firstOpTabID,
		"--handoff-note", "CLI handoff",
		"--json",
	)
	if err != nil {
		t.Fatalf("operator assign takeover: %v (out=%s)", err, out)
	}
	var assignEnv struct {
		OK     bool                       `json:"ok"`
		Result gridv2.SetHostOperatorResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &assignEnv); err != nil {
		t.Fatalf("decode assign env: %v", err)
	}
	if !assignEnv.OK ||
		assignEnv.Result.Workspace.HostOperatorTabID != term2.Tab.ID ||
		assignEnv.Result.PreviousOperatorTabID != firstOpTabID ||
		assignEnv.Result.HandoffSummary == nil ||
		!strings.Contains(assignEnv.Result.HandoffSummary.Text, "CLI handoff") {
		t.Fatalf("unexpected takeover receipt: %+v", assignEnv)
	}
	// Prior Tab remains alive in workspace.tabs (demoted, not killed).
	if _, alive := assignEnv.Result.Workspace.Tabs[firstOpTabID]; !alive {
		t.Fatalf("prior operator tab %s was unexpectedly closed on takeover", firstOpTabID)
	}

	// 6. `grid operator status --json` reflects the bound Host Operator.
	out, _, err = runCLIWithHost(t, ts.URL, "operator", "status", "--json")
	if err != nil {
		t.Fatalf("operator status: %v", err)
	}
	var statusEnv struct {
		OK     bool                  `json:"ok"`
		Result operatorStatusReceipt `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &statusEnv); err != nil {
		t.Fatalf("decode status env: %v", err)
	}
	if !statusEnv.OK || statusEnv.Result.HostOperatorTabID != term2.Tab.ID {
		t.Fatalf("unexpected status receipt: %+v", statusEnv)
	}

	// 7. `grid operator assign --clear` unsets host_operator_tab_id while keeping Tabs alive.
	out, _, err = runCLIWithHost(t, ts.URL, "operator", "assign", "--clear", "--json")
	if err != nil {
		t.Fatalf("operator assign --clear: %v", err)
	}
	var clearEnv struct {
		OK     bool                       `json:"ok"`
		Result gridv2.SetHostOperatorResp `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &clearEnv); err != nil {
		t.Fatalf("decode clear env: %v", err)
	}
	if !clearEnv.OK || clearEnv.Result.Workspace.HostOperatorTabID != "" || clearEnv.Result.PreviousOperatorTabID != term2.Tab.ID {
		t.Fatalf("unexpected clear receipt: %+v", clearEnv)
	}

	// 8. Usage validation checks.
	if _, _, err := runCLIWithHost(t, ts.URL, "operator", "--workers", "bad;sh"); err == nil {
		t.Fatal("expected invalid --workers to fail")
	}
	if _, _, err := runCLIWithHost(t, ts.URL, "operator", "--dir", "relative/path"); err == nil {
		t.Fatal("expected relative --dir to fail")
	}
	if _, _, err := runCLIWithHost(t, ts.URL, "operator", "assign"); err == nil {
		t.Fatal("expected assign without --tab or --clear to fail")
	}
	if _, _, err := runCLIWithHost(t, ts.URL, "operator", "assign", "--tab", term2.Tab.ID, "--clear"); err == nil {
		t.Fatal("expected assign with both --tab and --clear to fail")
	}
}

// Keep unused http import guard clean when test rig uses httptest.
var _ = http.StatusOK
