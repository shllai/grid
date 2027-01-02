package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"grid/internal/testutil"
)

// TestBuildArgvOrder pins argv assembly: flags in Args order, then positionals
// by slot, then literals in Args order.
func TestBuildArgvOrder(t *testing.T) {
	row := syntheticRows()[0] // capture
	got := BuildArgv(row, map[string]any{"server": "s", "target": "%3", "lines": float64(100)})
	want := []string{"mux", "capture", "-L", "s", "-l", "100", "%3", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

// TestBuildArgvSeededNewRows pins argv assembly for promoted Grid Pages v2
// and gui_shot rows against the shipped table.
func TestBuildArgvSeededNewRows(t *testing.T) {
	byName := map[string]Row{}
	for _, row := range Table {
		byName[row.Tool] = row
	}
	got := BuildArgv(byName["grid_workspace"], map[string]any{})
	want := []string{"workspace", "show", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("grid_workspace argv = %v, want %v", got, want)
	}
	got = BuildArgv(byName["grid_resolve"], map[string]any{"target": "tab_7kf3m9x2qp4d"})
	want = []string{"tab", "resolve", "tab_7kf3m9x2qp4d", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("grid_resolve argv = %v, want %v", got, want)
	}
	got = BuildArgv(byName["panes"], map[string]any{"page": "pg_3mx8k4qp9w2d"})
	want = []string{"term", "list", "--page", "pg_3mx8k4qp9w2d", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("panes argv = %v, want %v", got, want)
	}
	got = BuildArgv(byName["gui_shot"], map[string]any{"max_width": float64(800)})
	want = []string{"gui", "shot", "--max-width", "800", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("gui_shot argv = %v, want %v", got, want)
	}
}

// Directory paths remain literal argv tokens.
func TestChangeBootstrapArgs(t *testing.T) {
	row := findRow(t, "operator")
	args, err := ValidateArgs(row, json.RawMessage(`{"dir":"/tmp/repo with spaces","workers":"codex"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"operator", "--workers", "codex", "--dir", "/tmp/repo with spaces", "--json"}
	if got := BuildArgv(row, args); !reflect.DeepEqual(got, want) {
		t.Errorf("operator argv=%v want=%v", got, want)
	}
	if _, err := ValidateArgs(row, json.RawMessage(`{"dir":"relative/repo"}`)); err == nil {
		t.Error("operator accepted relative dir")
	}
	if _, err := ValidateArgs(row, json.RawMessage(`{"server":"change-payments"}`)); err == nil {
		t.Error("operator accepted retired server arg")
	}
}

// TestBuildArgvOmissions: absent optionals and false booleans contribute
// nothing; the stdin input never becomes an argv element.
func TestBuildArgvOmissions(t *testing.T) {
	row := Row{
		Tool: "sessions", Path: "mux sessions",
		Args: []Arg{serverArg, {Name: "all", Flag: "--all", Type: ArgBoolean}, jsonLiteral},
	}
	got := BuildArgv(row, map[string]any{"all": false})
	want := []string{"mux", "sessions", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
	got = BuildArgv(row, map[string]any{"all": true})
	want = []string{"mux", "sessions", "--all", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}

	send := syntheticRows()[1]
	got = BuildArgv(send, map[string]any{"target": "%3", "message": "hi"})
	want = []string{"mux", "send", "%3", "-"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("send argv = %v, want %v (message rides stdin)", got, want)
	}
}

// TestBuildArgvDefaultEmittedWhenAbsent: an absent Flag input carrying a
// Default emits `flag Default` at its Args position; a supplied value wins
// over the Default.
func TestBuildArgvDefaultEmittedWhenAbsent(t *testing.T) {
	row := findRow(t, "await")
	got := BuildArgv(row, map[string]any{"target": "tab_7kf3m9x2qp4d"})
	want := []string{"term", "await", "--timeout", "40", "tab_7kf3m9x2qp4d", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}

	got = BuildArgv(row, map[string]any{"target": "tab_7kf3m9x2qp4d", "timeout": float64(12)})
	want = []string{"term", "await", "--timeout", "12", "tab_7kf3m9x2qp4d", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv with supplied timeout = %v, want %v", got, want)
	}
}

// TestBuildArgvWhenConditionalLiterals: a Literal whose When input is absent is
// skipped — the answer row's `--answer`/`-` pair rides the message form only.
func TestBuildArgvWhenConditionalLiterals(t *testing.T) {
	row := findRow(t, "answer")

	got := BuildArgv(row, map[string]any{"target": "tab_7kf3m9x2qp4d", "message": "yes"})
	want := []string{"term", "send", "tab_7kf3m9x2qp4d", "--answer", "-", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("message form argv = %v, want %v", got, want)
	}

	got = BuildArgv(row, map[string]any{"target": "tab_7kf3m9x2qp4d", "key": "Enter"})
	want = []string{"term", "send", "--key", "Enter", "tab_7kf3m9x2qp4d", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("key form argv = %v, want %v", got, want)
	}
}

// TestExecutorStdinRoundTrip: a stub that cats stdin proves the plumbing, and
// echoing argv proves no shell string is involved.
func TestExecutorStdinRoundTrip(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\nprintf '%s\n' \"$@\"\ncat\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	out := exe.Run(context.Background(), []string{"mux", "send", "%3", "-"}, "hello\nworld", 5*time.Second)
	if out.TimedOut || out.ExitCode != 0 {
		t.Fatalf("outcome = %+v", out)
	}
	if got := string(out.Stdout); got != "mux\nsend\n%3\n-\nhello\nworld" {
		t.Errorf("stdout = %q", got)
	}
}

// TestExecutorStdinEmpty: an empty stdin leaves the child with no piped input
// beyond EOF — the stub must see an empty read.
func TestExecutorStdinEmpty(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\nout=$(cat)\nprintf '[%s]' \"$out\"\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	out := exe.Run(context.Background(), nil, "", 5*time.Second)
	if string(out.Stdout) != "[]" {
		t.Errorf("stdout = %q, want [] (no stdin content)", out.Stdout)
	}
}

// TestExecutorTimeout: a sleeping stub under a 200 ms deadline is killed
// promptly and reported TimedOut.
func TestExecutorTimeout(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\nexec sleep 5\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	start := time.Now()
	out := exe.Run(context.Background(), nil, "", 200*time.Millisecond)
	elapsed := time.Since(start)
	if !out.TimedOut {
		t.Error("TimedOut = false, want true")
	}
	if elapsed > time.Second {
		t.Errorf("took %s, want the deadline kill well under 1s", elapsed)
	}
}

// TestExecutorTimeoutWedgeBound: when a killed child's own child keeps the
// captured pipes open (a sleeping grandchild), Run still returns within
// WaitDelay rather than wedging the tool call.
func TestExecutorTimeoutWedgeBound(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\nsleep 5\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	start := time.Now()
	out := exe.Run(context.Background(), nil, "", 200*time.Millisecond)
	elapsed := time.Since(start)
	if !out.TimedOut {
		t.Error("TimedOut = false, want true")
	}
	if elapsed > waitDelay+time.Second {
		t.Errorf("took %s, want within the %s WaitDelay bound", elapsed, waitDelay)
	}
}

// TestExecutorStripsTmuxEnv: TMUX/TMUX_PANE set in the parent never reach the
// child (the target rule); the rest of the environment does.
func TestExecutorStripsTmuxEnv(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake,1,0")
	t.Setenv("TMUX_PANE", "%42")
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\nprintf 'tmux=[%s] pane=[%s] home=[%s]\n' \"$TMUX\" \"$TMUX_PANE\" \"$HOME\"\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	out := exe.Run(context.Background(), nil, "", 5*time.Second)
	got := string(out.Stdout)
	if !strings.Contains(got, "tmux=[] pane=[]") {
		t.Errorf("stdout = %q, want TMUX/TMUX_PANE stripped", got)
	}
	if !strings.Contains(got, "home=[/") {
		t.Errorf("stdout = %q, want the rest of the environment inherited", got)
	}
}

func TestExecutorMarksToolChild(t *testing.T) {
	t.Setenv(ToolChildEnv, "parent")
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\nprintenv "+ToolChildEnv+"\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	out := exe.Run(t.Context(), nil, "", 5*time.Second)
	if out.ExitCode != 0 || string(out.Stdout) != "1\n" {
		t.Fatalf("child marker: stdout = %q, stderr = %q, exit = %d", out.Stdout, out.Stderr, out.ExitCode)
	}
}

// TestExecutorFailureExit: a stub exiting 3 with a stderr diagnostic surfaces
// both, separately.
func TestExecutorFailureExit(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteStub(t, dir, "rk-stub", "#!/bin/sh\necho out\necho err >&2\nexit 3\n")
	exe := Executor{Exe: dir + "/rk-stub"}
	out := exe.Run(context.Background(), nil, "", 5*time.Second)
	if out.ExitCode != 3 || out.TimedOut {
		t.Errorf("outcome = %+v", out)
	}
	if string(out.Stdout) != "out\n" || string(out.Stderr) != "err\n" {
		t.Errorf("stdout=%q stderr=%q", out.Stdout, out.Stderr)
	}
}

// TestBuildArgvStringArrayFlag pins the repeated-flag mapping of a
// string-array input: one `--skill <item>` pair per item, in array order.
func TestBuildArgvStringArrayFlag(t *testing.T) {
	row := Row{
		Tool: "riff", Path: "riff",
		Args: []Arg{
			{Name: "skill", Flag: "--skill", Type: ArgStringArray},
			jsonLiteral,
		},
	}
	got := BuildArgv(row, map[string]any{"skill": []any{"/a", "/b"}})
	want := []string{"riff", "--skill", "/a", "--skill", "/b", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

// TestBuildArgvOrderedWalk pins the single ordered walk: literals emit where
// they sit in Args, so the gui_exec row places `--detach --json --` before
// its positionals, and a positional string array expands one element per item.
func TestBuildArgvOrderedWalk(t *testing.T) {
	row := Row{
		Tool: "gui_exec", Path: "gui exec",
		Args: []Arg{
			{Literal: "--detach"},
			jsonLiteral,
			{Literal: "--"},
			{Name: "command", Positional: 1, Type: ArgString, Required: true},
			{Name: "args", Positional: 2, Type: ArgStringArray},
		},
	}
	got := BuildArgv(row, map[string]any{"command": "chromium", "args": []any{"--kiosk", "https://x"}})
	want := []string{"gui", "exec", "--detach", "--json", "--", "chromium", "--kiosk", "https://x"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

// TestBuildArgvFormatPositional pins Format rendering: {name} substitutes the
// named input (integers via Itoa), the […] segment drops when an input inside
// it is absent, and an absent non-optional input drops the whole token.
func TestBuildArgvFormatPositional(t *testing.T) {
	row := Row{
		Tool: "tab_web", Path: "tab web",
		Args: []Arg{
			{Name: "action", Positional: 1, Type: ArgString, Required: true, Enum: []string{"add", "rm", "select", "mv"}},
			{Name: "window", Type: ArgString, Required: true, Pattern: `^@\d+$`},
			{Name: "slot", Type: ArgInteger, Minimum: intPtr(1)},
			{Positional: 2, Format: "{window}[/web/{slot}]"},
			jsonLiteral,
		},
	}
	got := BuildArgv(row, map[string]any{"action": "rm", "window": "@3", "slot": float64(2)})
	want := []string{"tab", "web", "rm", "@3/web/2", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}

	got = BuildArgv(row, map[string]any{"action": "add", "window": "@3"})
	want = []string{"tab", "web", "add", "@3", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv without slot = %v, want %v (optional segment dropped)", got, want)
	}

	got = BuildArgv(row, map[string]any{"action": "add"})
	want = []string{"tab", "web", "add", "--json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv without window = %v, want %v (formatted positional contributes nothing)", got, want)
	}
}

// TestBuildArgvW2cRows pins the W2c rows' argv shapes end to end: the
// gui_exec literal prefix before its positionals and the riff row's flag set.
func TestBuildArgvW2cRows(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args map[string]any
		want []string
	}{
		{
			"gui_exec", "gui_exec",
			map[string]any{"command": "chromium", "args": []any{"--kiosk", "https://x"}},
			[]string{"gui", "exec", "--detach", "--json", "--", "chromium", "--kiosk", "https://x"},
		},
		{
			"riff", "riff",
			map[string]any{"page": "pg_3mx8k4qp9w2d", "repo": "/r", "riff_preset": "ship", "skill": []any{"/a", "/b"}},
			[]string{"riff", "--page", "pg_3mx8k4qp9w2d", "--repo", "/r", "ship", "--skill", "/a", "--skill", "/b", "--json"},
		},
		{
			"cron_mute lease", "cron_mute",
			map[string]any{"id": "a3f9", "for": "30m"},
			[]string{"cron", "mute", "a3f9", "--for", "30m", "--json"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildArgv(findRow(t, tc.tool), tc.args)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("argv = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRiffPresetArgRenamed: the riff row names its positional-1 argument
// riff_preset; the old `preset` spelling is not aliased, so the strict schema
// rejects it before anything execs.
func TestRiffPresetArgRenamed(t *testing.T) {
	row := findRow(t, "riff")
	base := `"page":"pg_3mx8k4qp9w2d","repo":"/r"`

	args, err := ValidateArgs(row, json.RawMessage(`{`+base+`,"riff_preset":"discuss"}`))
	if err != nil {
		t.Fatalf("riff_preset rejected: %v", err)
	}
	want := []string{"riff", "--page", "pg_3mx8k4qp9w2d", "--repo", "/r", "discuss", "--json"}
	if got := BuildArgv(row, args); !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}

	_, err = ValidateArgs(row, json.RawMessage(`{`+base+`,"preset":"discuss"}`))
	if err == nil || !strings.Contains(err.Error(), `unknown argument "preset"`) {
		t.Errorf("legacy preset argument: err = %v, want unknown argument \"preset\"", err)
	}
	_, err = ValidateArgs(row, json.RawMessage(`{"server":"s","repo":"/r"}`))
	if err == nil || !strings.Contains(err.Error(), `unknown argument "server"`) {
		t.Errorf("legacy server argument: err = %v, want unknown argument \"server\"", err)
	}
}

func TestCodeExecEditorArgRenamed(t *testing.T) {
	row := findRow(t, "code_exec")
	args, err := ValidateArgs(row, json.RawMessage(`{"command":"x","editor":"aa01"}`))
	if err != nil {
		t.Fatalf("editor rejected: %v", err)
	}
	want := []string{"code", "exec", "x", "--editor", "aa01", "--json"}
	if got := BuildArgv(row, args); !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}

	_, err = ValidateArgs(row, json.RawMessage(`{"command":"x","host":"aa01"}`))
	if err == nil || !strings.Contains(err.Error(), `unknown argument "host"`) {
		t.Errorf("legacy host argument: err = %v, want unknown argument \"host\"", err)
	}
}

func TestBuildArgvCronTargetServer(t *testing.T) {
	row := findRow(t, "cron_add")
	input := `{"server":"work","prompt":"check PRs","in":"20m","role":"conductor","target_server":"home"}`
	args, err := ValidateArgs(row, json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cron", "add", "-L", "work", "check PRs", "--in", "20m", "--role", "conductor", "--target-server", "home", "--json"}
	if got := BuildArgv(row, args); !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
	if _, err := ValidateArgs(row, json.RawMessage(strings.Replace(input, "home", "bad/name", 1))); err == nil {
		t.Error("accepted target_server with a slash")
	}
}

func TestWithToolChildContext(t *testing.T) {
	if IsToolChild(nil) { //nolint:staticcheck // explicitly testing nil context contract
		t.Error("IsToolChild(nil) = true, want false")
	}
	if IsToolChild(context.Background()) {
		t.Error("IsToolChild(Background) = true, want false")
	}
	ctx := WithToolChild(context.Background())
	if !IsToolChild(ctx) {
		t.Error("IsToolChild(WithToolChild) = false, want true")
	}
	if !IsToolChild(WithToolChild(nil)) { //nolint:staticcheck // explicitly testing nil context wrapping
		t.Error("IsToolChild(WithToolChild(nil)) = false, want true")
	}
}
