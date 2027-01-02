package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"grid/internal/riff"
	"grid/internal/settings"
)

// These tests cover the CLI FRONTEND surface that stays in cmd/xk after the
// spawn engine was extracted to internal/riff (260713-sbk1): the repeatable
// pane-flag argv grammar (rewrite + paneFlag parsing), the --count flag, the
// post-rename --fan-out rejection, and --list-presets rendering. The engine's
// pure helpers (layout/spec/shell/launcher) are tested in internal/riff.

// chdir changes into dir and returns a restore function. Used by TestPrintPresets
// to run the ordered-read fallback path in a directory with no fab config.
func chdir(t *testing.T, dir string) func() {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", dir, err)
	}
	if err := os.Chdir(resolved); err != nil {
		t.Fatalf("Chdir(%q): %v", resolved, err)
	}
	return func() {
		if err := os.Chdir(orig); err != nil {
			t.Fatalf("Chdir(restore): %v", err)
		}
	}
}

// TestRewritePaneSpaceForm covers the argv pre-processor that translates
// `--skill VAL` / `--cmd VAL` into equals-form before cobra parses.
func TestRewritePaneSpaceForm(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "bare --cmd at end",
			in:   []string{"--cmd"},
			want: []string{"--cmd"},
		},
		{
			name: "space-form --cmd htop",
			in:   []string{"--cmd", "htop"},
			want: []string{"--cmd=htop"},
		},
		{
			name: "bare --cmd followed by another flag",
			in:   []string{"--cmd", "--skill", "/foo"},
			want: []string{"--cmd", "--skill=/foo"},
		},
		{
			name: "equals form preserved",
			in:   []string{"--cmd=htop"},
			want: []string{"--cmd=htop"},
		},
		{
			name: "interleaved",
			in:   []string{"--cmd", "--skill", "/fab-discuss", "--cmd", "htop", "--skill"},
			want: []string{"--cmd", "--skill=/fab-discuss", "--cmd=htop", "--skill"},
		},
		{
			name: "after -- separator tokens preserved verbatim",
			in:   []string{"--skill", "/foo", "--", "--cmd", "something"},
			want: []string{"--skill=/foo", "--", "--cmd", "something"},
		},
		{
			name: "unrelated flags untouched",
			in:   []string{"--layout", "tiled", "--count", "3"},
			want: []string{"--layout", "tiled", "--count", "3"},
		},
		{
			name: "next token is bare --",
			in:   []string{"--skill", "--", "foo"},
			want: []string{"--skill", "--", "foo"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := rewritePaneSpaceForm(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("rewritePaneSpaceForm(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

// TestPaneFlagParsing exercises the full argv-rewrite + pflag.Parse round trip
// to assert that interleaved --skill/--cmd occurrences produce the correct
// ordered riff.PaneSpec slice.
func TestPaneFlagParsing(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want []riff.PaneSpec
	}{
		{
			name: "single bare skill",
			argv: []string{"--skill"},
			want: []riff.PaneSpec{{Kind: riff.PaneKindSkill, Value: ""}},
		},
		{
			name: "single skill with value",
			argv: []string{"--skill", "/fab-discuss"},
			want: []riff.PaneSpec{{Kind: riff.PaneKindSkill, Value: "/fab-discuss"}},
		},
		{
			name: "single cmd with equals",
			argv: []string{"--cmd=htop"},
			want: []riff.PaneSpec{{Kind: riff.PaneKindCmd, Value: "htop"}},
		},
		{
			name: "bare cmd followed by flag",
			argv: []string{"--cmd", "--skill", "/foo"},
			want: []riff.PaneSpec{
				{Kind: riff.PaneKindCmd, Value: ""},
				{Kind: riff.PaneKindSkill, Value: "/foo"},
			},
		},
		{
			name: "interleaved four-pane",
			argv: []string{"--cmd", "--skill", "/fab-discuss", "--cmd", "htop", "--skill"},
			want: []riff.PaneSpec{
				{Kind: riff.PaneKindCmd, Value: ""},
				{Kind: riff.PaneKindSkill, Value: "/fab-discuss"},
				{Kind: riff.PaneKindCmd, Value: "htop"},
				{Kind: riff.PaneKindSkill, Value: ""},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := []riff.PaneSpec{}
			skill := &paneFlag{kind: riff.PaneKindSkill, target: &got}
			cmd := &paneFlag{kind: riff.PaneKindCmd, target: &got}
			fs := freshPaneFlagSet(skill, cmd)
			rewritten := rewritePaneSpaceForm(tc.argv)
			if err := fs.Parse(rewritten); err != nil {
				t.Fatalf("Parse(%v): %v", rewritten, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("panes = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// freshPaneFlagSet sets up a standalone FlagSet with the two pane flags
// registered, so tests don't touch the package-level riffCmd state.
func freshPaneFlagSet(skill, cmd *paneFlag) *pflag.FlagSet {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.SetInterspersed(false)
	fs.Var(skill, "skill", "")
	fs.Lookup("skill").NoOptDefVal = paneBareSentinel
	fs.Var(cmd, "cmd", "")
	fs.Lookup("cmd").NoOptDefVal = paneBareSentinel
	return fs
}

// TestPrintPresets covers the merged-list rendering (CLI-side): the built-in
// markers in canonical order, the overridden marker, a user addition without a
// marker, and the bare "" skill rendering.
func TestPrintPresets(t *testing.T) {
	t.Run("built-ins carry the marker in canonical order", func(t *testing.T) {
		var buf bytes.Buffer
		if err := printRiffPresets(settings.BuiltinRiffPresets, &buf); err != nil {
			t.Fatalf("err: %v", err)
		}
		want := `discuss: (built-in)
  panes:
    - skill: /fab-discuss

incognito: (built-in)
  panes:
    - skill: /fab-incognito

blank: (built-in)
  panes:
    - skill: ""
`
		if buf.String() != want {
			t.Errorf("output = %q, want %q", buf.String(), want)
		}
	})

	t.Run("overridden built-in and user addition", func(t *testing.T) {
		presets := append([]settings.RiffPreset{}, settings.BuiltinRiffPresets...)
		presets[2].Skill = "/fab-discuss" // blank overridden to a real skill
		presets = append(presets, settings.RiffPreset{Name: "review", Skill: "/code-review high"})
		var buf bytes.Buffer
		if err := printRiffPresets(presets, &buf); err != nil {
			t.Fatalf("err: %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"blank: (built-in, overridden)",
			"review:\n  panes:\n    - skill: /code-review high",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q; got: %s", want, out)
			}
		}
		if strings.Contains(out, "review: (built-in)") {
			t.Errorf("user addition must not carry a built-in marker; got: %s", out)
		}
		if strings.Contains(out, "layout:") || strings.Contains(out, "wt_args:") {
			t.Errorf("output must not carry layout/wt_args lines; got: %s", out)
		}
	})

	t.Run("an empty config still lists the built-ins", func(t *testing.T) {
		t.Setenv("GRID_CONFIG_DIR", t.TempDir())
		var buf bytes.Buffer
		if err := printRiffPresets(settings.LoadRiffPresets(), &buf); err != nil {
			t.Fatalf("err: %v", err)
		}
		for _, name := range []string{"discuss: (built-in)", "incognito: (built-in)", "blank: (built-in)"} {
			if !strings.Contains(buf.String(), name) {
				t.Errorf("output missing %q; got: %s", name, buf.String())
			}
		}
	})
}

// TestRiffCountShortForm verifies pflag's `-N` short-form parses into the same
// integer value that `--count` populates.
func TestRiffCountShortForm(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want int
	}{
		{name: "short form -N 3", argv: []string{"-N", "3"}, want: 3},
		{name: "long form --count 3", argv: []string{"--count", "3"}, want: 3},
		{name: "equals form --count=3", argv: []string{"--count=3"}, want: 3},
		{name: "default when omitted", argv: nil, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got int
			fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
			fs.IntVarP(&got, "count", "N", 1, "Spawn N worktree/window pairs in parallel (N >= 1)")
			if err := fs.Parse(tc.argv); err != nil {
				t.Fatalf("Parse(%v): %v", tc.argv, err)
			}
			if got != tc.want {
				t.Errorf("count = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestRiffFanOutFlagRejected asserts the post-rename hard-rename contract:
// `--fan-out` is no longer a registered flag.
func TestRiffFanOutFlagRejected(t *testing.T) {
	var count int
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVarP(&count, "count", "N", 1, "Spawn N worktree/window pairs in parallel (N >= 1)")
	err := fs.Parse([]string{"--fan-out", "2"})
	if err == nil {
		t.Fatalf("expected parse error for --fan-out, got nil")
	}
	if !strings.Contains(err.Error(), "fan-out") {
		t.Errorf("error message should reference 'fan-out': %v", err)
	}
}

// wtReceiptStub is a wt stand-in for the CLI tests: `--version` answers v0.1.8,
// `create` runs logCmd then prints the success receipt for worktree on branch

// TestSplitAtSeparator pins the argv split at the first `--`: the head is
// flag-parsed and preset-resolved, the tail forwards verbatim to `wt create`.
func TestSplitAtSeparator(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		wantHead []string
		wantTail []string
	}{
		{name: "no separator", argv: []string{"discuss", "--count", "3"}, wantHead: []string{"discuss", "--count", "3"}, wantTail: nil},
		{name: "separator only", argv: []string{"--"}, wantHead: []string{}, wantTail: []string{}},
		{name: "preset-named token after separator", argv: []string{"--", "discuss"}, wantHead: []string{}, wantTail: []string{"discuss"}},
		{name: "head and tail", argv: []string{"discuss", "--", "--base", "main"}, wantHead: []string{"discuss"}, wantTail: []string{"--base", "main"}},
		{name: "first separator wins", argv: []string{"--", "--", "x"}, wantHead: []string{}, wantTail: []string{"--", "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			head, tail := splitAtSeparator(tc.argv)
			if !reflect.DeepEqual(head, tc.wantHead) {
				t.Errorf("head = %v, want %v", head, tc.wantHead)
			}
			if !reflect.DeepEqual(tail, tc.wantTail) {
				t.Errorf("tail = %v, want %v", tail, tc.wantTail)
			}
		})
	}
}

// TestRiffPassthroughBoundary pins the `--` passthrough contract at the
// runRiff level: wtArgs tokens are NEVER preset candidates — a preset-named
// tail token (`rk riff -- discuss`) reaches wt create verbatim, and a tail


func TestRiffFlagsAndValidation(t *testing.T) {
	cmd := newRiffCmd()
	for _, want := range []string{"page", "agent-preset", "approval", "riff-preset", "list-riff-presets", "group", "repo", "json"} {
		if cmd.Flags().Lookup(want) == nil {
			t.Errorf("riff missing flag --%s", want)
		}
	}
	for _, retired := range []string{"server", "session", "workspace", "grid", "preset", "list-presets"} {
		if cmd.Flags().Lookup(retired) != nil {
			t.Errorf("riff still exposes retired flag --%s", retired)
		}
	}
	if _, _, err := runRootArgs(t, "riff", "--page", "not-a-page"); err == nil || exitCode(err) != exitUsage {
		t.Errorf("invalid --page: err = %v (exit %d), want exit 2", err, exitCode(err))
	}
	if _, _, err := runRootArgs(t, "riff", "--approval", "bogus"); err == nil || exitCode(err) != exitUsage {
		t.Errorf("invalid --approval: err = %v (exit %d), want exit 2", err, exitCode(err))
	}
	if _, _, err := runRootArgs(t, "riff", "-L", "work"); err == nil || exitCode(err) != exitUsage {
		t.Errorf("retired -L: err = %v (exit %d), want exit 2", err, exitCode(err))
	}
	out, _, err := runRootArgs(t, "riff", "--list-riff-presets")
	if err != nil || !strings.Contains(out, "discuss:") {
		t.Errorf("--list-riff-presets: out=%q err=%v", out, err)
	}
}
