package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/hosts"
	"grid/internal/mcp"
)

var hostArgvSamples = map[string]string{
	"panes":            `{"page":"pg_3mx8k4qp9w2d"}`,
	"capture":          `{"target":"tab_7kf3m9x2qp4d","lines":100}`,
	"status":           `{}`,
	"cron_list":        `{"server":"work"}`,
	"gui_status":       `{}`,
	"send":             `{"target":"tab_7kf3m9x2qp4d","message":"hello"}`,
	"operator_request": `{"server":"work","template":"annotate-tab","window":"@3"}`,
	"answer":           `{"target":"tab_7kf3m9x2qp4d","key":"Enter"}`,
	"await":            `{"target":"tab_7kf3m9x2qp4d","until":"waiting"}`,
	"skill_topic":      `{"topic":"mux"}`,
	"notify":           `{"message":"hello","title":"Build"}`,
	"operator":         `{"server":"work","dir":"/work","workers":"workers"}`,
	"cron_add":         `{"server":"work","prompt":"report","in":"1h0m0s","pane":"%3"}`,
	"code_exec":        `{"command":"ls","args":["src","42"],"timeout":"1h0m0s"}`,
	"gui_exec":         `{"command":"xterm","args":["-title","Test"]}`,
	"kill":             `{"target":"tab_7kf3m9x2qp4d"}`,
	"cron_rm":          `{"server":"work","id":"abc123"}`,
	"cron_mute":        `{"server":"work","id":"abc123","for":"1h0m0s"}`,
	"grid_workspace":   `{}`,
	"grid_resolve":     `{"target":"tab_7kf3m9x2qp4d"}`,
	"grid_page_create": `{"title":"Release","kind":"webview","url":"https://example.org"}`,
	"grid_tab_create":  `{"page":"pg_3mx8k4qp9w2d","title":"Logs","kind":"webview","url":"https://example.org"}`,
	"grid_tab_move":    `{"target":"tab_7kf3m9x2qp4d","mode":"page_top_left","page":"pg_3mx8k4qp9w2d"}`,
	"grid_tab_close":   `{"target":"tab_7kf3m9x2qp4d","confirm_active_work":true}`,
}

func TestHostArgvRoundTrip(t *testing.T) {
	seen := make(map[string]bool)
	for _, row := range mcp.Table {
		seen[row.Tool] = true
		t.Run(row.Tool, func(t *testing.T) {
			sample, hasSample := hostArgvSamples[row.Tool]
			reason, callOnly := mcp.CallOnlyTools[row.Tool]
			if callOnly {
				if reason == "" || hasSample {
					t.Fatalf("call-only tool needs a reason and no sample, got %q and %q", reason, sample)
				}
				return
			}
			if !hasSample {
				t.Fatal("tool needs a round-trip sample or a call-only reason")
			}
			checkHostArgvRoundTrip(t, row, sample)
		})
	}
	for tool := range mcp.CallOnlyTools {
		if !seen[tool] {
			t.Errorf("call-only tool %q is absent from the policy table", tool)
		}
	}
	for tool := range hostArgvSamples {
		if !seen[tool] {
			t.Errorf("sample tool %q is absent from the policy table", tool)
		}
	}
}

func checkHostArgvRoundTrip(t *testing.T, row mcp.Row, sample string) {
	t.Helper()
	input, err := mcp.ValidateArgs(row, json.RawMessage(sample))
	if err != nil {
		t.Fatal(err)
	}
	argv := mcp.BuildArgv(row, input)
	root := newRootCmd()
	cmd, args, err := root.Find(argv)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("parse %v: %v", argv, err)
	}
	stdin, _ := input[row.Stdin].(string)
	rows, inv := mcp.InvocationRows(mcp.Table, mcp.Invocation{Cmd: cmd, Args: cmd.Flags().Args(), Stdin: strings.NewReader(stdin)})
	selected, raw, err := mcp.SelectInvocation(rows, inv)
	if err != nil || selected.Tool != row.Tool {
		t.Fatalf("select %v: tool = %q, error = %v", argv, selected.Tool, err)
	}
	inverted, err := mcp.ValidateArgs(row, raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := mcp.BuildArgv(row, inverted); !slices.Equal(argv, got) {
		t.Fatalf("round trip: got %q, want %q", got, argv)
	}
}

const hostDispatchStub = `
case "$1" in
	skill)
		if [ "$2" = "tutorial" ]; then
			printf 'invalid skill topic\n' >&2
			exit 2
		fi
		printf 'remote topic\nsecond line\n'; exit 0 ;;
	status) printf '{"ok":true,"result":{"source":"stub"}}\n'; exit 0 ;;
esac
if [ "$1 $2" = "code exec" ] && [ "$3" = "fail" ]; then
	printf '{"ok":false,"error":{"code":"usage","message":"remote rejected target","hint":"check the editor","reason":"fixture"}}\n'
	exit 2
fi
printf '{"ok":true,"result":{"argv":['
sep=''
for arg do
	printf '%s"%s"' "$sep" "$arg"
	sep=','
done
printf '],"stdin":"%s"}}\n' "${message:-}"
`

func serveHostDispatch(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	_, handler := newMCPCommandHandler(t, hostDispatchStub)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL, &hits
}

func runHostCmd(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	return captureRootCmd(t, stdin, args...)
}

func TestHostDispatchArgv(t *testing.T) {
	host, _ := serveHostDispatch(t)
	pointConfigAt(t, closedMCPHost(t))
	for _, tt := range []struct {
		name     string
		args     []string
		want     string
		stdin    string
		wantRead string
	}{
		{name: "flag first", args: []string{"--host", host, "gui", "status", "--json"}, want: "gui status --json"},
		{name: "flag in path", args: []string{"gui", "--host", host, "status", "--json"}, want: "gui status --json"},
		{name: "flag last", args: []string{"gui", "status", "--json", "--host", host}, want: "gui status --json"},
		{name: "notify", args: []string{"notify", "hello", "--title", "Build", "--json", "--host", host}, want: "notify hello --title Build --json"},
		{name: "code exec", args: []string{"code", "exec", "ls", "src", "--json", "--host", host}, want: "code exec ls src --json"},
		{name: "passthrough", args: []string{"gui", "exec", "--detach", "--json", "--host", host, "--", "xterm", "-title", "Test"}, want: "gui exec --detach --json -- xterm -title Test"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, stderr, err := runHostCmd(t, tt.stdin, tt.args...)
			if err != nil || stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, error = %v", exitCode(err), stderr, err)
			}
			checkHostArgvReceipt(t, out, tt.want, tt.wantRead)
		})
	}
}

func checkHostArgvReceipt(t *testing.T, out, argv, stdin string) {
	t.Helper()
	var got struct {
		Argv  []string `json:"argv"`
		Stdin string   `json:"stdin"`
	}
	if err := json.Unmarshal(readMCPEnvelope(t, out, 0).Result, &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Argv, strings.Fields(argv)) || got.Stdin != stdin {
		t.Fatalf("remote ran %q with stdin %q, want %q with stdin %q", got.Argv, got.Stdin, argv, stdin)
	}
}

func TestHostDispatchRegisteredDirectHost(t *testing.T) {
	hostURL, _ := serveHostDispatch(t)
	useMCPHosts(t, testHostSeed{Name: "loom2", URL: hostURL, HostID: "host_111111111111"})
	out, stderr, err := runHostCmd(t, "", "gui", "status", "--json", "--host", "loom2")
	if err != nil || stderr != "" {
		t.Fatalf("run named host: %q, %v", stderr, err)
	}
	checkHostArgvReceipt(t, out, "gui status --json", "")
}

func TestHostDispatchOutput(t *testing.T) {
	host, _ := serveHostDispatch(t)
	t.Run("local RunE replaced", func(t *testing.T) {
		out, _, err := runHostCmd(t, "", "status", "--json", "--host", host)
		if err != nil {
			t.Fatalf("remote status = %q, %v", out, err)
		}
		var result struct{ Source string }
		if err := json.Unmarshal(readMCPEnvelope(t, out, 0).Result, &result); err != nil || result.Source != "stub" {
			t.Fatalf("remote status = %q, %v", out, err)
		}
	})
	t.Run("text", func(t *testing.T) {
		out, stderr, err := runHostCmd(t, "", "skill", "mux", "--host", host)
		if err != nil || stderr != "" || out != "remote topic\nsecond line" {
			t.Fatalf("remote skill = stdout %q, stderr %q, %v", out, stderr, err)
		}
	})
	t.Run("text usage", func(t *testing.T) {
		out, stderr, err := runHostCmd(t, "", "skill", "tutorial", "--host", host)
		if exitCode(err) != exitUsage || out != "" || !strings.Contains(stderr, "invalid skill topic") {
			t.Fatalf("remote skill = stdout %q, stderr %q, exit %d, error %v", out, stderr, exitCode(err), err)
		}
	})
	t.Run("remote usage", func(t *testing.T) {
		out, _, err := runHostCmd(t, "", "code", "exec", "fail", "--json", "--host", host)
		if exitCode(err) != exitUsage {
			t.Fatalf("remote code exec = %q, %v", out, err)
		}
		want := envelopeError{Code: "usage", Message: "remote rejected target", Hint: "check the editor", Reason: "fixture"}
		if got := readMCPEnvelope(t, out, exitUsage).Error; *got != want {
			t.Fatalf("remote error = %+v, want %+v", got, want)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		out, _, err := runHostCmd(t, "", "gui", "status", "--json", "--host", closedMCPHost(t))
		if exitCode(err) != 1 || readMCPEnvelope(t, out, 1).Error.Reason != "unreachable" {
			t.Fatalf("unreachable = %q, %v", out, err)
		}
	})
}

func TestHostDispatchRefusesBeforeRequest(t *testing.T) {
	host, hits := serveHostDispatch(t)
	pointConfigAt(t, host)
	useMCPHosts(t, testHostSeed{Name: "build-1", URL: "https://build-1.tail1234.ts.net", HostID: "host_111111111111"})
	for _, tt := range []struct {
		name, message, hint string
		args                []string
		host                string
		json                bool
	}{
		{name: "no row", args: []string{"daemon", "status"}, host: host, message: "local-only"},
		{name: "bare root", host: host, message: "GRID_HOST / GRID_PORT"},
		{name: "missing json", args: []string{"gui", "status"}, host: host, message: "add --json"},
		{name: "human diagnostic for silent verb", args: []string{"notify", "hello"}, host: host, message: "add --json"},
		{name: "missing detach", args: []string{"gui", "exec", "xterm", "--json"}, host: host, json: true, message: "add --detach"},
		{name: "unknown remote", args: []string{"gui", "status", "--json"}, host: "nope", json: true, message: "registered hosts: build-1"},
		{name: "empty host", args: []string{"gui", "status", "--json"}, json: true, message: "--host cannot be empty"},
		{name: "call-only image", args: []string{"gui", "shot", "--json"}, host: host, json: true, message: "returns an image", hint: "grid mcp call gui_shot --host " + host},
		{name: "local-only hosts", args: []string{"hosts", "list", "--json"}, host: host, json: true, message: "local-only"},
		{name: "local-only context", args: []string{"context", "list", "--json"}, host: host, json: true, message: "local-only"},
		{name: "optional flag value", args: []string{"code", "exec", "ls", "--tab=@3", "--json"}, host: host, json: true, message: "the tool cannot carry --tab"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := append(append([]string(nil), tt.args...), "--host", tt.host)
			out, stderr, err := runHostCmd(t, "", args...)
			if exitCode(err) != exitUsage || hits.Load() != 0 {
				t.Fatalf("exit = %d, requests = %d, stdout = %q, stderr = %q, err = %v", exitCode(err), hits.Load(), out, stderr, err)
			}
			checkHostUsage(t, out, stderr, tt.json, tt.message, tt.hint)
		})
	}
}

func checkHostUsage(t *testing.T, out, stderr string, jsonOutput bool, message, hint string) {
	t.Helper()
	if jsonOutput {
		doc := readMCPEnvelope(t, out, exitUsage).Error
		if !strings.Contains(doc.Message, message) || hint != "" && doc.Hint != hint {
			t.Fatalf("error = %+v, want %q and hint %q", doc, message, hint)
		}
		return
	}
	if out != "" || !strings.Contains(stderr, message) || hint != "" && !strings.Contains(stderr, "\nHint: "+hint) {
		t.Fatalf("stdout = %q, stderr = %q, want message %q and hint %q", out, stderr, message, hint)
	}
}

func TestMCPToolChildRefusesHostBeforeResolution(t *testing.T) {
	const subprocessProbe = "GRID_TEST_MCP_TOOL_CHILD"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if os.Getenv(subprocessProbe) == "" {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMCPToolChildRefusesHostBeforeResolution$")
		cmd.Env = append(os.Environ(), subprocessProbe+"=1", mcp.ToolChildEnv+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("marked test process: %v\n%s", err, out)
		}
		return
	}

	checkMCPToolChildEnvironment(ctx, t)
	host, hits := serveHostDispatch(t)
	originalHosts := hostsPathFn
	hostsPathFn = func() (string, error) {
		t.Error("an MCP tool child attempted to resolve a registered host")
		return "", fmt.Errorf("unexpected host lookup")
	}
	t.Cleanup(func() { hostsPathFn = originalHosts })
	for _, args := range [][]string{
		{"code", "exec", "ls", "--json", "--host=" + host},
		{"code", "exec", "ls", "--json", "--host", "build-1"},
		{"mcp", "tools", "--json", "--host", host},
		{"mcp", "call", "status", "--host", host},
	} {
		t.Run(strings.Join(args[:3], " "), func(t *testing.T) {
			out, stderr, err := runHostCmd(t, "", args...)
			if exitCode(err) != exitUsage || hits.Load() != 0 {
				t.Fatalf("exit = %d, requests = %d, stdout = %q, stderr = %q, err = %v", exitCode(err), hits.Load(), out, stderr, err)
			}
			checkHostUsage(t, out, stderr, true, "--host is not available inside an MCP tool call", "")
		})
	}
}

func checkMCPToolChildEnvironment(ctx context.Context, t *testing.T) {
	t.Helper()
	if _, inherited := os.LookupEnv(mcp.ToolChildEnv); inherited {
		t.Error("the marked process kept the marker in its environment")
	}
	out, err := exec.CommandContext(ctx, "printenv", mcp.ToolChildEnv).Output()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || len(out) != 0 {
		t.Errorf("printenv in the next process = %q, %v, want an unset marker", out, err)
	}
}

func TestHostDispatchCobraBoundary(t *testing.T) {
	host, hits := serveHostDispatch(t)
	for _, tt := range []struct {
		args []string
		want string
		code int
	}{
		{[]string{"term", "list", "--help"}, "Global Flags:", 0},
		{[]string{"daemon"}, "Available Commands:", 0},
		{[]string{"--version"}, "version", 0},
		{[]string{"term", "list", "--json", "--bogus"}, "unknown flag", 2},
		{[]string{"notify", "too", "many"}, "accepts 1", 2},
		{[]string{"term", "send", "tab_7kf3m9x2qp4d", "--answer", "--force"}, "in the group", 2},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			localOut, localErr, localRun := runHostCmd(t, "", tt.args...)
			out, stderr, err := runHostCmd(t, "", append(slices.Clone(tt.args), "--host", host)...)
			if hits.Load() != 0 || out != localOut || stderr != localErr || fmt.Sprint(err) != fmt.Sprint(localRun) || exitCode(err) != exitCode(localRun) {
				t.Fatalf("local = %q, %q, %v; --host = %q, %q, %v; requests = %d", localOut, localErr, localRun, out, stderr, err, hits.Load())
			}
			if !strings.Contains(out+stderr+fmt.Sprint(err), tt.want) || exitCode(err) != tt.code {
				t.Fatalf("stdout = %q, stderr = %q, exit = %d, want %q and exit %d", out, stderr, exitCode(err), tt.want, tt.code)
			}
		})
	}
}

func TestHostDispatchLocalContracts(t *testing.T) {
	host, hits := serveHostDispatch(t)
	t.Setenv("TMUX_PANE", "")
	for _, args := range [][]string{
		{"agent", "hook", "idle"},
		{"agent-hook", "idle"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, stderr, err := runHostCmd(t, "", append(slices.Clone(args), "--host", host)...)
			if out != "" || stderr != "" || err != nil || hits.Load() != 0 {
				t.Fatalf("hook = stdout %q, stderr %q, error %v, requests %d", out, stderr, err, hits.Load())
			}
		})
	}
	t.Run("tmux-guard", func(t *testing.T) {
		var forwarded []string
		original := tmuxGuardExec
		tmuxGuardExec = func(_ string, argv, _ []string) error {
			forwarded = slices.Clone(argv[1:])
			return nil
		}
		t.Cleanup(func() { tmuxGuardExec = original })
		want := []string{"--host", host, "list-panes"}
		_, _, err := runHostCmd(t, "", append([]string{"tmux-guard"}, want...)...)
		if err != nil || hits.Load() != 0 || !slices.Equal(forwarded, want) {
			t.Fatalf("guard forwarded %v (want %v), error %v, requests %d", forwarded, want, err, hits.Load())
		}
	})
	t.Run("browse help", func(t *testing.T) {
		testBrowseHelpWithHost(t, host, hits)
	})
}

func testBrowseHelpWithHost(t *testing.T, host string, hits *atomic.Int32) {
	t.Helper()
	dir := t.TempDir()
	writeStub(t, dir, xdgOpenName, "#!/bin/sh\n", 0o755)
	t.Setenv("PATH", dir)
	var forwarded []string
	var activeOut *strings.Builder
	original := browseExec
	browseExec = func(_ string, argv, _ []string) error {
		forwarded = slices.Clone(argv[1:])
		fmt.Fprintln(activeOut, "opener help")
		return nil
	}
	t.Cleanup(func() { browseExec = original })
	runOnFreshRoot := func(args ...string) (string, string, error) {
		var stdout, stderr strings.Builder
		activeOut = &stdout
		root := newRootCmd()
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs(args)
		err := root.Execute()
		return stdout.String(), stderr.String(), err
	}
	local, _, localErr := runOnFreshRoot("browse", "--help")
	want := []string{"--help", "--host", host}
	out, stderr, err := runOnFreshRoot(append([]string{"browse"}, want...)...)
	if err != nil || localErr != nil || out != local || out != "opener help\n" || stderr != "" {
		t.Fatalf("browse help = %q, %q, %v (local = %q, %v)", out, stderr, err, local, localErr)
	}
	if hits.Load() != 0 || !slices.Equal(forwarded, want) {
		t.Fatalf("browse forwarded %v (want %v), requests %d", forwarded, want, hits.Load())
	}
}

func TestHostDispatch_LocalOnlyIgnoresDefaultHostAndHeadlessDeniesMCP(t *testing.T) {
	// Set default_host to an unreachable dead URL: local-only commands must stay local.
	dead := closedMCPHost(t)
	useMCPHosts(t, testHostSeed{Name: "dead-default", URL: dead, HostID: "host_111111111111"})
	hPath, err := hostsPathFn()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hosts.SetDefaultHost(hPath, "host_111111111111"); err != nil {
		t.Fatal(err)
	}

	// hosts list & hosts default work strictly locally even when default_host is unreachable.
	out, _, err := runHostCmd(t, "", "hosts", "default", "--json")
	if err != nil || !strings.Contains(out, `"dead-default"`) {
		t.Fatalf("hosts default with unreachable default = (%q, %v)", out, err)
	}
	outList, _, err := runHostCmd(t, "", "hosts", "list", "--json")
	if err != nil || !strings.Contains(outList, `"dead-default"`) {
		t.Fatalf("hosts list with unreachable default = (%q, %v)", outList, err)
	}

	// Local-only commands reject --host exit 2 naming local-only.
	for _, args := range [][]string{
		{"daemon", "status", "--host", "dead-default"},
		{"agent", "setup", "--host", "dead-default"},
		{"agent", "teardown", "--host", "dead-default"},
		{"tailscale", "status", "--host", "dead-default"},
		{"context", "list", "--host", "dead-default"},
		{"mcp", "--host", "dead-default"},
	} {
		_, stderr, err := runHostCmd(t, "", args...)
		if exitCode(err) != exitUsage || !strings.Contains(stderr, "local-only") {
			t.Fatalf("%v: exit=%d stderr=%q err=%v", args, exitCode(err), stderr, err)
		}
	}

	// Headless gridd (capabilities.mcp: false) fails closed on MCP-backed --host commands,
	// while promoted Grid API v2 commands (workspace, page, tab, term) succeed directly over Grid API!
	headlessSrv, _, headlessSvc, _, _ := startTestGridAPIServer(t)
	headlessID, err := headlessSvc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	useMCPHosts(t, testHostSeed{Name: "headless-vm", URL: headlessSrv.URL, HostID: headlessID})
	outMCP, stderrMCP, errMCP := runHostCmd(t, "", "gui", "status", "--json", "--host", "headless-vm")
	if exitCode(errMCP) != 1 || !strings.Contains(outMCP+stderrMCP, "capabilities.mcp: false") || !strings.Contains(outMCP+stderrMCP, "headless-vm") {
		t.Fatalf("expected headless mcp_disabled naming host, got exit=%d out=%q stderr=%q err=%v", exitCode(errMCP), outMCP, stderrMCP, errMCP)
	}
	if !strings.Contains(outMCP, "grid workspace") || !strings.Contains(outMCP, "grid term") {
		t.Fatalf("headless mcp_disabled hint missing promoted verbs: %q", outMCP)
	}

	for _, argv := range [][]string{
		{"workspace", "show", "--json", "--host", "headless-vm"},
		{"page", "list", "--json", "--host", "headless-vm"},
		{"tab", "list", "--json", "--host", "headless-vm"},
		{"term", "list", "--json", "--host", "headless-vm"},
	} {
		gotOut, gotErr, runErr := runHostCmd(t, "", argv...)
		if runErr != nil {
			t.Fatalf("promoted command %v failed on headless host with MCP disabled: %v (out=%q err=%q)", argv, runErr, gotOut, gotErr)
		}
	}
}
