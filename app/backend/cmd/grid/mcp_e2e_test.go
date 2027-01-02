package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"grid/internal/gridv2"
	"grid/internal/testutil"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMCPEndToEnd drives the whole proxy shape with a real built `grid` binary:
// policy table -> Cobra-derived schema -> argv exec -> JSON/text -> MCP content,
// exercising promoted Grid Pages v2 tools (grid_workspace, grid_page_create,
// grid_tab_create, grid_resolve, grid_tab_move, grid_tab_close), terminal tools
// (panes, capture, answer, kill), cron tools, skill_topic, and offline notify.
func TestMCPEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not available — skipping MCP e2e test")
	}
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH — skipping MCP e2e test")
	}

	bin := sharedTestBinary(t)

	ts, apiSrv, _, _, _ := startTestGridAPIServer(t)
	xdgState := t.TempDir()
	xdgConfig := t.TempDir()
	cronDir := filepath.Join(xdgState, "grid", "cron")
	apiSrv.SetCronDirFn(func() (string, error) { return cronDir, nil })
	apiURL, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("parse api server URL: %v", err)
	}

	serverCmd := exec.Command(bin, "mcp")
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE=") ||
			strings.HasPrefix(kv, "GMUX_SOCKET=") || strings.HasPrefix(kv, "GMUX_TERMINAL_ID=") ||
			strings.HasPrefix(kv, "XDG_STATE_HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") ||
			strings.HasPrefix(kv, "GRID_CONFIG_DIR=") || strings.HasPrefix(kv, "GRID_HOST=") || strings.HasPrefix(kv, "GRID_PORT=") {
			continue
		}
		env = append(env, kv)
	}
	serverCmd.Env = withFixtureGigPath(append(env,
		"XDG_STATE_HOME="+xdgState,
		"XDG_CONFIG_HOME="+xdgConfig,
		"GRID_CONFIG_DIR="+xdgConfig,
		"GRID_HOST="+apiURL.Hostname(),
		"GRID_PORT="+apiURL.Port(),
	))

	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "grid-e2e"}, nil)
	connectCtx, connectCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer connectCancel()
	session, err := client.Connect(connectCtx, &mcpsdk.CommandTransport{Command: serverCmd}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	defer session.Close()

	// Instructions are the core skill bundle, verbatim.
	if got := session.InitializeResult().Instructions; got != string(skillBundle) {
		t.Errorf("instructions mismatch: got %d bytes, want the %d-byte skill bundle", len(got), len(skillBundle))
	}

	// ListTools: exact promoted allowlisted tools, with annotations and schemas.
	tools, err := session.ListTools(connectCtx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	byName := map[string]*mcpsdk.Tool{}
	var names []string
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	want := []string{"answer", "await", "capture", "code_exec", "cron_add", "cron_list", "cron_mute", "cron_rm", "grid_page_create", "grid_resolve", "grid_tab_close", "grid_tab_create", "grid_tab_move", "grid_workspace", "gui_exec", "gui_shot", "gui_status", "kill", "notify", "operator", "operator_request", "panes", "riff", "send", "skill_topic", "status"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, banned := range []string{"serve", "mcp", "op", "sessions", "inventory", "new_server", "new_window", "snapshot_list", "tab_web"} {
		if _, ok := byName[banned]; ok {
			t.Errorf("retired/never-tool %q must not be listed", banned)
		}
	}
	for _, name := range []string{"grid_workspace", "grid_resolve", "panes", "capture", "await"} {
		ann := byName[name].Annotations
		if ann == nil || !ann.ReadOnlyHint {
			t.Errorf("%s must carry readOnlyHint:true", name)
		}
	}
	if ann := byName["send"].Annotations; ann != nil && ann.ReadOnlyHint {
		t.Error("send must not be read-only")
	}
	for name, tool := range byName {
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok || schema["type"] != "object" {
			t.Errorf("%s inputSchema is not an object schema: %v", name, tool.InputSchema)
		}
	}
	captureSchema := byName["capture"].InputSchema.(map[string]any)
	captureProps := captureSchema["properties"].(map[string]any)
	if req, _ := captureSchema["required"].([]any); len(req) != 1 || req[0] != "target" {
		t.Errorf("capture required = %v, want [target]", captureSchema["required"])
	}
	lines := captureProps["lines"].(map[string]any)
	if lines["minimum"] != float64(1) || lines["maximum"] != float64(2000) {
		t.Errorf("capture lines bounds = %v", lines)
	}
	if !strings.Contains(byName["send"].Description, "covers submission to the pane only") {
		t.Errorf("send description missing the receipt caveat: %q", byName["send"].Description)
	}

	call := func(name string, args map[string]any) *mcpsdk.CallToolResult {
		t.Helper()
		callCtx, callCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer callCancel()
		res, err := session.CallTool(callCtx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("CallTool %s: %v", name, err)
		}
		return res
	}
	textOf := func(res *mcpsdk.CallToolResult) string {
		t.Helper()
		if len(res.Content) != 1 {
			t.Fatalf("content blocks = %d, want 1", len(res.Content))
		}
		tc, ok := res.Content[0].(*mcpsdk.TextContent)
		if !ok {
			t.Fatalf("content[0] is %T, want *TextContent", res.Content[0])
		}
		return tc.Text
	}
	rejection := func(res *mcpsdk.CallToolResult) string {
		t.Helper()
		text := textOf(res)
		var doc map[string]string
		if err := json.Unmarshal([]byte(text), &doc); err != nil || !res.IsError || doc["code"] != "usage" {
			t.Fatalf("want an IsError usage document, got IsError %v, text %q", res.IsError, text)
		}
		return doc["message"]
	}

	// 1. grid_workspace + grid_page_create + grid_resolve + panes + capture + answer + kill + grid_tab_close.
	res := call("grid_workspace", map[string]any{})
	if res.IsError {
		t.Fatalf("grid_workspace IsError: %s", textOf(res))
	}
	res = call("grid_page_create", map[string]any{
		"title": "MCPWork",
		"kind":  "terminal",
		"cwd":   t.TempDir(),
	})
	if res.IsError {
		t.Fatalf("grid_page_create IsError: %s", textOf(res))
	}
	var createdPage gridv2.CreatePageResp
	if err := json.Unmarshal([]byte(textOf(res)), &createdPage); err != nil {
		t.Fatalf("grid_page_create decode: %v\n%s", err, textOf(res))
	}
	tabID := createdPage.Tab.ID
	pageID := createdPage.Page.ID

	res = call("grid_resolve", map[string]any{"target": tabID})
	if res.IsError {
		t.Fatalf("grid_resolve IsError: %s", textOf(res))
	}
	var resolvedTab gridv2.ResolvedTab
	if err := json.Unmarshal([]byte(textOf(res)), &resolvedTab); err != nil || resolvedTab.TabID != tabID {
		t.Fatalf("grid_resolve = %q (%v)", textOf(res), err)
	}

	res = call("panes", map[string]any{"page": pageID})
	if res.IsError {
		t.Fatalf("panes IsError: %s", textOf(res))
	}
	var termRows []termListRow
	if err := json.Unmarshal([]byte(textOf(res)), &termRows); err != nil || len(termRows) != 1 || termRows[0].TabID != tabID {
		t.Fatalf("panes = %q (%v)", textOf(res), err)
	}

	res = call("capture", map[string]any{"target": tabID, "lines": 20})
	if res.IsError {
		t.Fatalf("capture IsError: %s", textOf(res))
	}

	res = call("answer", map[string]any{"target": tabID, "key": "Enter"})
	if res.IsError {
		t.Fatalf("answer IsError: %s", textOf(res))
	}

	// Negative 1: schema rejects bogus and legacy tmux targets before exec.
	for _, bad := range []string{"bogus", "%5", "@3", "=boot:shell"} {
		res = call("capture", map[string]any{"target": bad})
		if msg := rejection(res); !strings.HasPrefix(msg, `argument "target" must match `) || !strings.Contains(msg, "tab_") {
			t.Errorf("bad target %q message = %q, want tab_ pattern rejection", bad, msg)
		}
	}

	// Negative 2: answer key enum & one-of checks.
	res = call("answer", map[string]any{"target": tabID, "key": "C-c"})
	if msg := rejection(res); !strings.HasPrefix(msg, `argument "key" must be one of `) {
		t.Errorf("key C-c message = %q, want enum rejection", msg)
	}
	for name, tc := range map[string]struct {
		args map[string]any
		got  int
	}{
		"both":    {map[string]any{"target": tabID, "message": "yes", "key": "Enter"}, 2},
		"neither": {map[string]any{"target": tabID}, 0},
	} {
		wantMsg := fmt.Sprintf(`exactly one of "message", "key" is required, got %d`, tc.got)
		if msg := rejection(call("answer", tc.args)); msg != wantMsg {
			t.Errorf("answer with %s payload message = %q, want %q", name, msg, wantMsg)
		}
	}

	// Kill terminal PTY + close Tab cleanly.
	res = call("kill", map[string]any{"target": tabID})
	if res.IsError {
		t.Fatalf("kill IsError: %s", textOf(res))
	}
	res = call("grid_tab_close", map[string]any{"target": tabID})
	if res.IsError {
		t.Fatalf("grid_tab_close IsError: %s", textOf(res))
	}

	// 2. Cron loop: add -> mute --for -> rm.
	res = call("cron_add", map[string]any{"server": "default", "prompt": "check PRs", "every": "1h", "role": "operator"})
	if res.IsError {
		t.Fatalf("cron_add IsError: %s", textOf(res))
	}
	var addRcpt struct {
		ID       string `json:"id"`
		Schedule string `json:"schedule"`
		Target   string `json:"target"`
	}
	if err := json.Unmarshal([]byte(textOf(res)), &addRcpt); err != nil {
		t.Fatalf("cron_add decode: %v\n%s", err, textOf(res))
	}
	res = call("cron_mute", map[string]any{"server": "default", "id": addRcpt.ID, "for": "30m"})
	if res.IsError {
		t.Fatalf("cron_mute IsError: %s", textOf(res))
	}
	res = call("cron_rm", map[string]any{"server": "default", "id": addRcpt.ID})
	if res.IsError {
		t.Fatalf("cron_rm IsError: %s", textOf(res))
	}

	// 3. Offline notify: fail-silent delivered:false.
	ts.Close()
	res = call("notify", map[string]any{"message": "hi"})
	if res.IsError {
		t.Fatalf("notify IsError: %s", textOf(res))
	}
	if got := textOf(res); got != `{"delivered":false}` {
		t.Errorf("notify receipt = %q, want %q", got, `{"delivered":false}`)
	}

	// Close ends the server process cleanly.
	if err := session.Close(); err != nil {
		t.Errorf("session Close: %v", err)
	}
	if serverCmd.Process != nil {
		testutil.MustWaitUntil(t, 10*time.Second, func() bool {
			return serverCmd.Process.Signal(syscall.Signal(0)) != nil
		}, "mcp server process %d still alive after Close", serverCmd.Process.Pid)
	}
}
