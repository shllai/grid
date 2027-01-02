package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"grid/internal/codeserver"
	"grid/internal/config"
	"grid/internal/gui"
	"grid/internal/hop"
	"grid/internal/portpolicy"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/testutil"
	"grid/internal/tmux"
)

func isolateDoctorHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
}

func TestDoctorCommandOutput(t *testing.T) {
	isolateDoctorHome(t)
	// Execute doctorCmd and capture its output.
	// The test result depends on whether tmux is installed,
	// but we verify the command runs and produces expected output either way.
	buf := new(bytes.Buffer)
	doctorCmd := newDoctorCmd()
	doctorCmd.SetOut(buf)
	doctorCmd.SetErr(buf)

	err := doctorCmd.RunE(doctorCmd, nil)
	output := buf.String()

	if err != nil {
		// tmux not found — verify failure output
		if output == "" {
			t.Error("expected output on failure, got empty string")
		}
		if !contains(output, "[FAIL]") {
			t.Errorf("expected [FAIL] in output, got: %s", output)
		}
	} else {
		// tmux found — verify success output
		if !contains(output, "[ OK ] tmux") {
			t.Errorf("expected '[ OK ] tmux' in output, got: %s", output)
		}
		if !contains(output, "All checks passed") {
			t.Errorf("expected 'All checks passed' in output, got: %s", output)
		}
	}
}

func contains(s, substr string) bool {
	return bytes.Contains([]byte(s), []byte(substr))
}

// TestDoctorReportOKMatchesChecks pins the worst-check-wins aggregation
// (Principle 4): the overall `ok` is true only when every check passed.
func TestDoctorReportOKMatchesChecks(t *testing.T) {
	isolateDoctorHome(t)
	report := runDoctorChecks()
	allOK := true
	for _, c := range report.Checks {
		if !c.OK {
			allOK = false
		}
	}
	if report.OK != allOK {
		t.Errorf("report.OK = %v but checks aggregate to %v (worst-check-wins violated)", report.OK, allOK)
	}
	if len(report.Checks) == 0 {
		t.Error("report has no checks")
	}
}

// TestDoctorJSONToStdoutErrEmpty verifies --json emits the report inside the
// {"ok","result"} envelope to stdout with the human diagnostic absent from
// stdout (it belongs on stderr); a failing report keeps exit 1 with the
// verdict in error beside result.
func TestDoctorJSONToStdoutErrEmpty(t *testing.T) {
	isolateDoctorHome(t)
	var stdout, stderr bytes.Buffer
	doctorCmd := newDoctorCmd()
	doctorCmd.SetOut(&stdout)
	doctorCmd.SetErr(&stderr)
	if err := doctorCmd.Flags().Set("json", "true"); err != nil {
		t.Fatal(err)
	}

	// RunE returns a non-nil error when a check fails (tmux absent); either way
	// stdout must carry the envelope and stderr must stay empty on the JSON path.
	err := doctorCmd.RunE(doctorCmd, nil)

	var env struct {
		OK     bool           `json:"ok"`
		Result doctorReport   `json:"result"`
		Error  *envelopeError `json:"error"`
	}
	if uerr := json.Unmarshal(stdout.Bytes(), &env); uerr != nil {
		t.Fatalf("stdout is not the doctor envelope: %v (got %q)", uerr, stdout.String())
	}
	if len(env.Result.Checks) == 0 {
		t.Error("envelope result has no checks")
	}
	if env.OK != (err == nil) {
		t.Errorf("ok = %v, want it to mirror the exit (err = %v)", env.OK, err)
	}
	if err != nil {
		if got := exitCode(err); got != 1 {
			t.Errorf("failing report: exit code = %d, want 1", got)
		}
		if env.Error == nil || env.Error.Message != "one or more dependency checks failed" {
			t.Errorf("error = %+v, want the verdict message beside result", env.Error)
		}
	}
	if stderr.Len() != 0 {
		t.Errorf("--json path wrote to stderr: %q", stderr.String())
	}
}

// TestDoctorJSONFlagRegistered pins the --json flag surface (help-dump
// re-verification depends on it).
func TestDoctorJSONFlagRegistered(t *testing.T) {
	if newDoctorCmd().Flags().Lookup("json") == nil {
		t.Error("doctor command is missing the --json flag")
	}
}

// TestDoctorQuietDropsChatterKeepsFailAndExit pins R4: under --quiet the banner,
// [ OK ] rows, and success tail (chatter) are suppressed on stderr, while a
// [FAIL] row (actionable error detail) and the non-zero exit survive.
func TestDoctorQuietDropsChatterKeepsFailAndExit(t *testing.T) {
	isolateDoctorHome(t)
	var stdout, stderr bytes.Buffer
	root := newRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"doctor", "--quiet"})

	err := root.Execute()
	errOut := stderr.String()

	// The banner and success tail are chatter and must never appear under --quiet.
	if contains(errOut, "Checking runtime dependencies") {
		t.Errorf("--quiet must drop the banner, got stderr: %q", errOut)
	}
	if contains(errOut, "All checks passed") {
		t.Errorf("--quiet must drop the success tail, got stderr: %q", errOut)
	}
	if contains(errOut, "[ OK ]") {
		t.Errorf("--quiet must drop [ OK ] rows, got stderr: %q", errOut)
	}

	if err != nil {
		// tmux absent — the FAIL row (error detail) and non-zero exit survive.
		if !contains(errOut, "[FAIL]") {
			t.Errorf("--quiet must keep [FAIL] rows (error detail), got stderr: %q", errOut)
		}
	} else {
		// tmux present — a fully-passing --quiet run is silent on stderr.
		if errOut != "" {
			t.Errorf("--quiet passing run must be silent on stderr, got: %q", errOut)
		}
	}
}

// TestDoctorQuietJSONEmitsExactlyJSON pins R4's --json clause: --quiet --json
// emits exactly the envelope (report under result) to stdout with empty stderr
// (the flag never gates the machine-data path).
func TestDoctorQuietJSONEmitsExactlyJSON(t *testing.T) {
	isolateDoctorHome(t)
	var stdout, stderr bytes.Buffer
	root := newRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"doctor", "--quiet", "--json"})

	_ = root.Execute()

	var env struct {
		OK     bool         `json:"ok"`
		Result doctorReport `json:"result"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("--quiet --json stdout is not the doctor envelope: %v (got %q)", err, stdout.String())
	}
	if len(env.Result.Checks) == 0 {
		t.Error("envelope result has no checks")
	}
	if stderr.Len() != 0 {
		t.Errorf("--quiet --json wrote to stderr: %q", stderr.String())
	}
}

// TestDoctorQuietFlagWiredThroughRoot proves the production seam: invoking via
// Execute() with --quiet resolves the persistent flag on the command itself,
// so newSink discards chatter.
func TestDoctorQuietFlagWiredThroughRoot(t *testing.T) {
	isolateDoctorHome(t)
	var stdout, stderr bytes.Buffer
	root := newRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"doctor", "--quiet"})

	// Execute may return an error (tmux absent) — either way the banner/tail
	// chatter must be suppressed on stderr.
	_ = root.Execute()
	if contains(stderr.String(), "Checking runtime dependencies") || contains(stderr.String(), "[ OK ]") {
		t.Errorf("--quiet via Execute() must suppress chatter, got stderr: %q", stderr.String())
	}
}

// --- tmux guard shim check ------------------------------------------------------

// NOTE (tmux safety): these tests use temp homes, stub executables, and
// injected (pathEnv, lookPath) pairs only — no host PATH dependence, no tmux
// execution.
// TestTmuxVersionCheckNoteShapes pins the three version-note shapes: the
// plain version at/above the floor, the shared below-floor message (WARN —
// the row stays OK, mirroring the code-server precedent), and no note for an
// unknown version (never block on a parse).
func TestTmuxVersionCheckNoteShapes(t *testing.T) {
	stub := func(v tmux.Version, known bool) {
		orig := tmuxVersionProbe
		tmuxVersionProbe = func(context.Context) (tmux.Version, bool) { return v, known }
		t.Cleanup(func() { tmuxVersionProbe = orig })
	}

	t.Run("at or above floor carries the plain version", func(t *testing.T) {
		stub(tmux.Version{Major: 3, Minor: 8, Raw: "3.8a"}, true)
		c := tmuxVersionCheck()
		if !c.OK {
			t.Errorf("at-floor row must stay OK, got %+v", c)
		}
		if c.Note != "3.8a" {
			t.Errorf("note = %q, want the plain version %q", c.Note, "3.8a")
		}
	})

	t.Run("exactly the floor is not below", func(t *testing.T) {
		stub(tmux.Version{Major: 3, Minor: 8, Raw: "3.8"}, true)
		c := tmuxVersionCheck()
		if c.Note != "3.8" {
			t.Errorf("note = %q, want %q (>= comparison is load-bearing)", c.Note, "3.8")
		}
	})

	t.Run("below floor is OK with the upgrade message", func(t *testing.T) {
		stub(tmux.Version{Major: 3, Minor: 7, Raw: "3.7"}, true)
		c := tmuxVersionCheck()
		if !c.OK {
			t.Errorf("below-floor row must stay OK (doctor is the detail view, not the gate), got %+v", c)
		}
		want := tmux.UpgradeHint(runtime.GOOS, exec.LookPath, "3.7")
		if c.Note != want {
			t.Errorf("note = %q, want the shared upgrade message %q", c.Note, want)
		}
	})

	t.Run("unknown carries no note", func(t *testing.T) {
		stub(tmux.Version{}, false)
		c := tmuxVersionCheck()
		if !c.OK || c.Note != "" {
			t.Errorf("unknown version must be OK with an empty note, got %+v", c)
		}
	})
}

func TestDoctorWarnTierRenderingAndJSON(t *testing.T) {
	origColor := doctorWarnColorFn
	t.Cleanup(func() { doctorWarnColorFn = origColor })

	warnReport := doctorReport{
		OK: true,
		Checks: []doctorCheck{
			{Name: "tmux", OK: true, Warn: true, Note: "3.8a-hk3; 1 running server(s) on older tmux (work: 3.8a) — upgrade at a quiet moment with: xk mux upgrade-tmux --all"},
			{Name: "daemon autostart", OK: true, Warn: true, Note: "on (boot); registration stale — re-run 'xk daemon autostart on'"},
			{Name: "hop", OK: true, Note: "ready (3 repos)"},
		},
	}

	t.Run("non-TTY prints plain [WARN], warning count summary, and exits 0", func(t *testing.T) {
		doctorWarnColorFn = func(io.Writer) bool { return false }
		cmd := newDoctorCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		if err := renderDoctorReport(cmd, warnReport, false); err != nil {
			t.Fatalf("WARN rows must exit 0 (nil error), got %v", err)
		}
		got := errBuf.String()
		if !strings.Contains(got, "  [WARN] tmux — ") {
			t.Errorf("missing plain [WARN] tmux row:\n%s", got)
		}
		if !strings.Contains(got, "  [WARN] daemon autostart — ") {
			t.Errorf("missing plain [WARN] autostart row:\n%s", got)
		}
		if !strings.Contains(got, "  [ OK ] hop — ready (3 repos)") {
			t.Errorf("missing [ OK ] hop row:\n%s", got)
		}
		if !strings.Contains(got, "All checks passed (2 warning(s)).") {
			t.Errorf("missing warning count summary:\n%s", got)
		}
		if strings.Contains(got, "\x1b[33m") {
			t.Errorf("non-TTY output must not include ANSI escapes:\n%s", got)
		}
	})

	t.Run("TTY wraps [WARN] in amber ANSI", func(t *testing.T) {
		doctorWarnColorFn = func(io.Writer) bool { return true }
		cmd := newDoctorCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		if err := renderDoctorReport(cmd, warnReport, false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(errBuf.String(), "  \x1b[33m[WARN]\x1b[0m tmux — ") {
			t.Errorf("expected amber ANSI [WARN] on TTY:\n%q", errBuf.String())
		}
	})

	t.Run("NO_COLOR disables amber ANSI in default doctorWarnColorFn", func(t *testing.T) {
		doctorWarnColorFn = origColor
		t.Setenv("NO_COLOR", "1")
		if doctorWarnColorFn(os.Stderr) {
			t.Error("expected default doctorWarnColorFn to return false when NO_COLOR is set")
		}
	})

	t.Run("zero warnings keeps plain All checks passed.", func(t *testing.T) {
		doctorWarnColorFn = func(io.Writer) bool { return false }
		cmd := newDoctorCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		clean := doctorReport{OK: true, Checks: []doctorCheck{{Name: "hop", OK: true, Note: "ready"}}}
		if err := renderDoctorReport(cmd, clean, false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(errBuf.String(), "\nAll checks passed.\n") {
			t.Errorf("expected plain All checks passed., got:\n%q", errBuf.String())
		}
	})

	t.Run("--json emits warn:true on warning rows, omits warn on clean rows, and stays ok:true", func(t *testing.T) {
		cmd := newDoctorCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		if err := renderDoctorReport(cmd, warnReport, true); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var env struct {
			OK     bool `json:"ok"`
			Result struct {
				OK     bool             `json:"ok"`
				Checks []map[string]any `json:"checks"`
			} `json:"result"`
		}
		if err := json.Unmarshal(outBuf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal json: %v (stdout=%q)", err, outBuf.String())
		}
		if !env.OK || !env.Result.OK {
			t.Fatalf("expected ok:true, got %+v", env)
		}
		if env.Result.Checks[0]["warn"] != true || env.Result.Checks[1]["warn"] != true {
			t.Errorf("expected warn:true on checks 0 and 1, got %+v", env.Result.Checks)
		}
		if _, exists := env.Result.Checks[2]["warn"]; exists {
			t.Errorf("expected warn omitted on clean check, got %+v", env.Result.Checks[2])
		}
	})
}

// TestTmuxVersionCheckNoteSurvivesJSON proves the --json report carries the
// version via the check's existing `note` field.
func TestTmuxVersionCheckNoteSurvivesJSON(t *testing.T) {
	orig := tmuxVersionProbe
	tmuxVersionProbe = func(context.Context) (tmux.Version, bool) {
		return tmux.Version{Major: 3, Minor: 8, Raw: "3.8a"}, true
	}
	t.Cleanup(func() { tmuxVersionProbe = orig })

	data, err := json.Marshal(doctorReport{OK: true, Checks: []doctorCheck{tmuxVersionCheck()}})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Checks []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
			Note string `json:"note"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Checks) != 1 || decoded.Checks[0].Note != "3.8a" || !decoded.Checks[0].OK {
		t.Errorf("--json check = %+v, want ok:true with note %q", decoded.Checks, "3.8a")
	}
}

// TestDoctorFailRowWording pins should-fix #3: the shared human [FAIL] row
// keeps its historical "<name> not found — <hint>" wording for absence-style
// checks, while the shim check (whose failures are mis-wirings, not absences)
// renders its own natural lead-in.
func TestDoctorFailRowWording(t *testing.T) {
	absence := doctorCheck{Name: "tmux", OK: false, Hint: "install tmux"}
	if got := doctorFailLabel(absence); got != "tmux not found" {
		t.Errorf("absence-style [FAIL] label = %q, want %q", got, "tmux not found")
	}
	home := t.TempDir()
	writeStub(t, rkShimsDir(home), browserShimName, browserShimScript(filepath.Join(home, "missing"), browserMarker, false), 0o755)
	c := browserShimCheck(home, "", func(string) (string, error) { return "", os.ErrNotExist }, func(string) string { return browserShimName })
	if c.OK {
		t.Fatalf("expected a failing shim check, got %+v", c)
	}
	if got := doctorFailLabel(c); got != "browser opener shims" {
		t.Errorf("shim [FAIL] label = %q, want %q", got, "browser opener shims")
	}
}
// TestCodeServerCheckAbsentBinaryIsWarnNotFail proves the daemon-managed
// editor's doctor row never fails the report (260811-a2bo): an absent binary
// is the WARN case — OK with a remediation note — matching daemon start's
// warn-and-continue discipline. The remediation is rk-managed install
// guidance, never brew.
func TestCodeServerCheckAbsentBinaryIsWarnNotFail(t *testing.T) {
	t.Setenv("GRID_CODE_SERVER_PORT", "3939")
	home := t.TempDir() // no managed install under this home
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "") // codeserver paths resolve from the environment (apphome)
	c := codeServerCheck(
		home,
		func(string) (string, error) { return "", fmt.Errorf("not found") },
		func(string) bool { return false },
	)
	if c.Name != "code-server" {
		t.Errorf("name = %q, want code-server", c.Name)
	}
	if !c.OK {
		t.Error("absent binary must not fail the check (WARN case)")
	}
	if !strings.Contains(c.Note, "not installed") || !strings.Contains(c.Note, ":3939") {
		t.Errorf("note = %q, want remediation + resolved port", c.Note)
	}
	if !strings.Contains(c.Note, "grid code-server install") {
		t.Errorf("note = %q, want the rk-managed install hint", c.Note)
	}
	if strings.Contains(c.Note, "brew") {
		t.Errorf("note = %q, must not suggest brew", c.Note)
	}
}

// TestCodeServerCheckManagedVersion proves the rk-managed install is reported
// with its version (from the current symlink) and wins over a PATH install —
// the same precedence as the daemon's resolution ladder.
func TestCodeServerCheckManagedVersion(t *testing.T) {
	t.Setenv("GRID_PORT", "3000")
	t.Setenv("GRID_CODE_SERVER_PORT", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "") // codeserver paths resolve from the environment (apphome)
	bin := filepath.Join(codeserver.VersionDir(home, "4.132.0"), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "code-server"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("4.132.0", codeserver.CurrentPath(home)); err != nil {
		t.Fatal(err)
	}

	c := codeServerCheck(
		home,
		func(string) (string, error) { return "/usr/bin/code-server", nil }, // PATH also resolves
		func(string) bool { return true },
	)
	if !c.OK || !strings.Contains(c.Note, "managed v4.132.0") {
		t.Errorf("note = %q, want the managed version (rung 1 wins over PATH)", c.Note)
	}
	if !strings.Contains(c.Note, codeserver.BinDir(home)) {
		t.Errorf("note = %q, want the managed install root %q (<state>/code-server/bin)", c.Note, codeserver.BinDir(home))
	}
	if strings.Contains(c.Note, ".rk/code-server-bin") {
		t.Errorf("note = %q, must not name the retired ~/.rk/code-server-bin path", c.Note)
	}
	if !strings.Contains(c.Note, "reachable on 127.0.0.1:3002") {
		t.Errorf("note = %q, want reachability alongside the version", c.Note)
	}
}

// TestCodeServerCheckReachabilityNotes covers the two installed states:
// reachable reports the loopback address; unreachable reports the
// daemon-starts-it hint. Both stay OK.
func TestCodeServerCheckReachabilityNotes(t *testing.T) {
	t.Setenv("GRID_PORT", "3000")
	t.Setenv("GRID_CODE_SERVER_PORT", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "") // codeserver paths resolve from the environment (apphome)
	lookPath := func(string) (string, error) { return "/usr/bin/code-server", nil }

	up := codeServerCheck(t.TempDir(), lookPath, func(string) bool { return true })
	if !up.OK || !strings.Contains(up.Note, "reachable on 127.0.0.1:3002") {
		t.Errorf("reachable: %+v, want OK + convention port :3002 note", up)
	}

	down := codeServerCheck(t.TempDir(), lookPath, func(string) bool { return false })
	if !down.OK || !strings.Contains(down.Note, "not currently reachable on 127.0.0.1:3002") {
		t.Errorf("unreachable: %+v, want OK + not-reachable note with :3002", down)
	}
}

// TestCodeServerCheckUnresolvablePort proves a degenerate config (GRID_PORT whose
// +2 leaves 1-65535, no override) reports an explicit not-resolvable state
// instead of probing 127.0.0.1:0 and reporting a confusing ":0" note.
func TestCodeServerCheckUnresolvablePort(t *testing.T) {
	t.Setenv("GRID_PORT", "65535")
	t.Setenv("GRID_CODE_SERVER_PORT", "")
	dialed := false
	c := codeServerCheck(
		t.TempDir(),
		func(string) (string, error) { return "/usr/bin/code-server", nil },
		func(string) bool { dialed = true; return false },
	)
	if !c.OK {
		t.Error("an unresolvable port must not fail the check (WARN case)")
	}
	if dialed {
		t.Error("reachability was probed on an unresolvable port")
	}
	if !strings.Contains(c.Note, "not resolvable") {
		t.Errorf("note = %q, want an explicit not-resolvable state", c.Note)
	}
	if strings.Contains(c.Note, ":0") {
		t.Errorf("note = %q, must not surface the degenerate :0 port", c.Note)
	}
}

// TestRemovedEnvCheckRKSSHHost pins the set-but-ignored GRID_SSH_HOST row: the
// check exists ONLY while the var is set (a failing row naming the ssh_host
// replacement key); unset, no row appears at all.
func TestRemovedEnvCheckRKSSHHost(t *testing.T) {
	t.Run("set env yields a failing row", func(t *testing.T) {
		t.Setenv("GRID_SSH_HOST", "devbox")
		c, present := removedEnvCheck()
		if !present {
			t.Fatal("GRID_SSH_HOST set: no check returned, want a row")
		}
		if c.OK {
			t.Error("check OK = true, want false (set-but-ignored is a failure)")
		}
		want := "GRID_SSH_HOST is no longer read — set the ssh_host key in ~/.config/hexokit/config.yaml"
		if c.Hint != want {
			t.Errorf("hint = %q, want %q", c.Hint, want)
		}
	})

	t.Run("unset env yields no row", func(t *testing.T) {
		t.Setenv("GRID_SSH_HOST", "")
		if _, present := removedEnvCheck(); present {
			t.Error("GRID_SSH_HOST unset: a check row was returned, want none")
		}
	})
}

// --- code bridge row ----------------------------------------------------------

// writeBridgeFixture plants an installed rk-code-bridge extension of the given
// version under a temp extensions dir (code-server's <publisher>.<name>-<v>
// layout) and returns the dir.
func writeBridgeFixture(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "shll.grid-code-bridge-"+version)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"name":"grid-code-bridge","publisher":"shll","version":%q}`, version)
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestCodeBridgeCheckNotInstalled pins the absent-extension row: the
// remediation note, no host enumeration, and the always-OK shape.
func TestCodeBridgeCheckNotInstalled(t *testing.T) {
	c := codeBridgeCheck(t.TempDir(), "1.2.3", func() (int, error) {
		t.Error("listHosts must not run when the extension is absent")
		return 0, nil
	})
	if c.Name != "code bridge" {
		t.Errorf("name = %q, want %q", c.Name, "code bridge")
	}
	if !c.OK {
		t.Errorf("not-installed row must stay OK, got %+v", c)
	}
	if c.Note != "not installed — run grid code-server install" {
		t.Errorf("note = %q, want the install remediation", c.Note)
	}
}

// TestCodeBridgeCheckInstalledWithLiveHosts pins the installed row: version
// plus live editor count, and no bundled-is-newer clause when the embedded
// version matches.
func TestCodeBridgeCheckInstalledWithLiveHosts(t *testing.T) {
	dir := writeBridgeFixture(t, "1.2.3")
	c := codeBridgeCheck(dir, "1.2.3", func() (int, error) { return 2, nil })
	if !c.OK {
		t.Errorf("installed row must stay OK, got %+v", c)
	}
	if want := "installed v1.2.3; 2 live editor(s)"; c.Note != want {
		t.Errorf("note = %q, want %q", c.Note, want)
	}
}

// TestCodeBridgeCheckBundledNewer pins the skew clause: appended when the
// embedded version is newer, absent on a dev build (no bundled VSIX → "").
func TestCodeBridgeCheckBundledNewer(t *testing.T) {
	dir := writeBridgeFixture(t, "1.2.3")

	newer := codeBridgeCheck(dir, "1.3.0", func() (int, error) { return 0, nil })
	want := "installed v1.2.3; 0 live editor(s); bundled v1.3.0 is newer — run grid code-server update"
	if newer.Note != want {
		t.Errorf("note = %q, want %q", newer.Note, want)
	}

	devBuild := codeBridgeCheck(dir, "", func() (int, error) { return 1, nil })
	if strings.Contains(devBuild.Note, "bundled") {
		t.Errorf("dev-build note = %q, want no bundled-is-newer clause", devBuild.Note)
	}
	if want := "installed v1.2.3; 1 live editor(s)"; devBuild.Note != want {
		t.Errorf("dev-build note = %q, want %q", devBuild.Note, want)
	}
}

// TestCodeBridgeCheckEnumerationError pins the degradation: a host-enumeration
// failure is an OK row naming the failure, with the installed version intact.
func TestCodeBridgeCheckEnumerationError(t *testing.T) {
	dir := writeBridgeFixture(t, "1.2.3")
	c := codeBridgeCheck(dir, "", func() (int, error) { return 0, fmt.Errorf("socket dir unreadable") })
	if !c.OK {
		t.Errorf("enumeration error must never fail the row, got %+v", c)
	}
	if want := "installed v1.2.3; live editor count unavailable — enumeration failed: socket dir unreadable"; c.Note != want {
		t.Errorf("note = %q, want %q", c.Note, want)
	}
}

// TestCodeBridgeCheckNeverFlipsVerdict proves the appended row cannot change
// the overall report verdict and appears in --json like every other check.
// The production seams are stubbed so the sweep stays off the real state dir.
func TestCodeBridgeCheckNeverFlipsVerdict(t *testing.T) {
	origVersion, origHosts := codeBridgeEmbeddedVersion, codeBridgeLiveHostCount
	codeBridgeEmbeddedVersion = func() string { return "" }
	codeBridgeLiveHostCount = func() (int, error) { return 0, nil }
	t.Cleanup(func() { codeBridgeEmbeddedVersion, codeBridgeLiveHostCount = origVersion, origHosts })

	report := runDoctorChecks()
	found := false
	for _, c := range report.Checks {
		if c.Name == "code bridge" {
			found = true
			if !c.OK {
				t.Errorf("code bridge row must always be OK-shaped, got %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("runDoctorChecks must append the code bridge row")
	}

	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Checks []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	jsonFound := false
	for _, c := range decoded.Checks {
		if c.Name == "code bridge" {
			jsonFound = true
			if !c.OK {
				t.Error("--json code bridge row must be ok:true")
			}
		}
	}
	if !jsonFound {
		t.Error("--json report is missing the code bridge row")
	}
}

// --- agent hooks check -----------------------------------------------------

// fakeFileInfo is the minimal os.FileInfo for the stat seam.
type fakeFileInfo struct{ mode os.FileMode }

func (f fakeFileInfo) Name() string       { return "rk" }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

// TestCronTickerCheck pins the cron ticker row: always OK-shaped, reporting
// the cron_ticker setting state and the cron state dir's path.
func TestCronTickerCheck(t *testing.T) {
	t.Run("default on with the resolved state dir", func(t *testing.T) {
		t.Setenv(settings.ConfigDirEnv, t.TempDir())
		stateHome := t.TempDir()
		t.Setenv("XDG_STATE_HOME", stateHome)
		c := cronTickerCheck()
		if !c.OK {
			t.Errorf("row must always be OK-shaped, got %+v", c)
		}
		wantDir := filepath.Join(stateHome, "grid", "cron")
		if !strings.Contains(c.Note, "cron_ticker on") || !strings.Contains(c.Note, wantDir) {
			t.Errorf("note = %q, want the setting state and the state dir %s", c.Note, wantDir)
		}
	})

	t.Run("off when the setting disables it", func(t *testing.T) {
		cfgDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("cron_ticker: false\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv(settings.ConfigDirEnv, cfgDir)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		c := cronTickerCheck()
		if !c.OK {
			t.Errorf("row must always be OK-shaped, got %+v", c)
		}
		if !strings.Contains(c.Note, "cron_ticker off") {
			t.Errorf("note = %q, want the off setting state", c.Note)
		}
	})
}

// TestCronTickerCheckNeverFlipsVerdict: the row is registered unconditionally
// and informational — it can never fail the report.
func TestCronTickerCheckNeverFlipsVerdict(t *testing.T) {
	t.Setenv(settings.ConfigDirEnv, t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	found := false
	for _, c := range runDoctorChecks().Checks {
		if c.Name == "cron ticker" {
			found = true
			if !c.OK {
				t.Errorf("cron ticker row must always be OK-shaped, got %+v", c)
			}
		}
	}
	if !found {
		t.Error("runDoctorChecks must append the cron ticker row unconditionally")
	}
}

// --- agent hooks aggregation across providers --------------------------------

// TestGuiCheckStates pins the gui row's states: the exact Note strings and
// the always-OK shape (the row reports state, never a verdict). The
// reachable+bare note appends the WM install hint (doctor-only; the status
// line keeps the bare "no window manager").
func TestGuiCheckStates(t *testing.T) {
	resolveAll := func(name string) (string, error) { return "/usr/bin/" + name, nil }
	resolveNone := func(name string) (string, error) { return "", fmt.Errorf("not found: %s", name) }
	reachable := gui.Info{Reachable: true, Width: 1920, Height: 1080}
	down := gui.Info{Reason: "not running"}

	cases := []struct {
		name             string
		enabled, session bool
		display, backend string
		wm               string
		geometry         string
		probe            gui.Info
		viewers          int
		locked           bool
		lookPath         func(string) (string, error)
		want             string
	}{
		{"off", false, false, "", "", "", "", gui.Info{}, 0, false, resolveAll,
			"off"},
		{"on reachable with wm", true, true, ":10", "Xtigervnc", "icewm-session", "1920x1080", reachable, 1, false, resolveAll,
			"on (Xtigervnc, :10, 1920x1080 fixed, 1 viewer, icewm-session)"},
		{"on reachable locked", true, true, ":10", "Xtigervnc", "icewm-session", "1920x1080", reachable, 1, true, resolveAll,
			"on (Xtigervnc, :10, 1920x1080 fixed, 1 viewer, icewm-session, locked)"},
		{"on reachable bare", true, true, ":10", "Xtigervnc", "", "1920x1080", reachable, 0, false, resolveAll,
			"on (Xtigervnc, :10, 1920x1080 fixed, 0 viewers, no window manager — sudo apt install --no-install-recommends icewm)"},
		{"on reachable fixed", true, true, ":10", "Xtigervnc", "icewm-session", "1600x900",
			gui.Info{Reachable: true, Width: 1600, Height: 900}, 1, false, resolveAll,
			"on (Xtigervnc, :10, 1600x900 fixed, 1 viewer, icewm-session)"},
		{"on reachable auto", true, true, ":10", "Xtigervnc", "icewm-session", "auto", reachable, 1, false, resolveAll,
			"on (Xtigervnc, :10, 1920x1080 auto, 1 viewer, icewm-session)"},
		{"on reachable empty geometry stays bare", true, true, ":10", "Xtigervnc", "icewm-session", "", reachable, 1, false, resolveAll,
			"on (Xtigervnc, :10, 1920x1080, 1 viewer, icewm-session)"},
		{"on session absent", true, false, "", "", "", "", down, 0, false, resolveAll,
			"on — not running (rk-gui session absent; the daemon starts it on 'xk daemon start')"},
		{"on no backend", true, true, "", "", "", "", down, 0, false, resolveNone,
			"on — not running (no VNC backend: install a VNC X server (TigerVNC) and icewm with your package manager)"},
		{"on backend exited", true, true, ":10", "Xtigervnc", "", "", down, 0, false, resolveAll,
			"on — not running (Xtigervnc exited — see the rk-gui pane; 'xk gui restart')"},
		{"on screen sharing off", true, true, "", "screen-sharing", "", "", down, 0, false, resolveAll,
			"on — not running (Screen Sharing is off: System Settings › General › Sharing › Screen Sharing)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			check := guiCheck(c.enabled, c.session, c.display, c.backend, c.wm, c.geometry, c.probe, c.viewers, c.locked, c.lookPath)
			if !check.OK {
				t.Errorf("OK = false, want true — the gui row is never a verdict flipper")
			}
			if check.Name != "gui" {
				t.Errorf("Name = %q, want gui", check.Name)
			}
			if check.Note != c.want {
				t.Errorf("Note = %q, want exactly %q", check.Note, c.want)
			}
		})
	}
}

// TestMCPCheckBranches drives both branches of the pure mcp row builder:
// resolution success is an OK row with the tool-count note; a resolution
// failure is a verdict-flipping FAIL row carrying the Resolve error as hint.
func TestMCPCheckBranches(t *testing.T) {
	ok := mcpCheck(27, nil)
	if !ok.OK || ok.Note != "27 tools; all policy rows resolve" || ok.Hint != "" {
		t.Errorf("passing mcpCheck = %+v", ok)
	}
	fail := mcpCheck(0, fmt.Errorf("mcp policy row %q: path %q does not resolve", "capture", "mux capture"))
	if fail.OK || fail.Hint == "" || fail.failLabel != "mcp" {
		t.Errorf("failing mcpCheck = %+v", fail)
	}
}

// TestMCPDoctorRowPresent proves the shipped table resolves in-process and the
// row appears in runDoctorChecks (and therefore in doctor --json) as OK.
func TestMCPDoctorRowPresent(t *testing.T) {
	found := false
	for _, c := range runDoctorChecks().Checks {
		if c.Name == "mcp" {
			found = true
			if !c.OK {
				t.Errorf("mcp row must be OK against the shipped tree, got %+v", c)
			}
			if !strings.Contains(c.Note, "tools; all policy rows resolve") {
				t.Errorf("mcp note = %q", c.Note)
			}
		}
	}
	if !found {
		t.Error("runDoctorChecks must append the mcp row")
	}
}

// TestMCPRouteCheckBranches drives the pure route-row classifier over every
// probe outcome: the row is always OK (a state row, never a verdict flipper)
// and the note matches the probe's classification.
func TestMCPRouteCheckBranches(t *testing.T) {
	origin := "http://127.0.0.1:3000"
	cases := []struct {
		name     string
		status   int
		err      error
		tools    int
		wantNote string
	}{
		{"dial error", 0, fmt.Errorf("dial tcp: connection refused"), 10,
			"not reachable at http://127.0.0.1:3000/mcp — is the daemon running? (grid daemon start)"},
		{"404 predates the route", 404, nil, 10,
			"daemon at http://127.0.0.1:3000 answers 404 for /mcp — it predates the route; restart it (grid daemon restart)"},
		{"503 transport unconfigured", 503, nil, 10,
			"route present but the transport is not configured — the daemon logged why at start (see the mcp row above)"},
		{"400 mounted with tools", 400, nil, 10,
			"mounted at http://127.0.0.1:3000/mcp (10 tools)"},
		{"400 mounted, drift guard failed (no count)", 400, nil, 0,
			"mounted at http://127.0.0.1:3000/mcp"},
		{"405 mounted", 405, nil, 3,
			"mounted at http://127.0.0.1:3000/mcp (3 tools)"},
		{"200 mounted", 200, nil, 10,
			"mounted at http://127.0.0.1:3000/mcp (10 tools)"},
		{"unexpected 500", 500, nil, 10,
			"unexpected 500 from http://127.0.0.1:3000/mcp"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotURL := ""
			check := mcpRouteCheck(origin, c.tools, func(url string) (int, string, error) {
				gotURL = url
				return c.status, "", c.err
			})
			if !check.OK {
				t.Errorf("OK = false, want true — the mcp route row is never a verdict flipper")
			}
			if check.Name != "mcp route" {
				t.Errorf("Name = %q, want %q", check.Name, "mcp route")
			}
			if check.Note != c.wantNote {
				t.Errorf("Note = %q, want exactly %q", check.Note, c.wantNote)
			}
			if want := origin + "/mcp"; gotURL != want {
				t.Errorf("probe URL = %q, want %q", gotURL, want)
			}
		})
	}
}

// TestMCPRouteDoctorRowPresent: under a stubbed probe the row appears in
// runDoctorChecks (and therefore in doctor --json) immediately after the mcp
// row, always OK, and the report verdict is unaffected by a dial error.
func TestMCPRouteDoctorRowPresent(t *testing.T) {
	orig := doctorHTTPGet
	doctorHTTPGet = func(string) (int, string, error) {
		return 0, "", fmt.Errorf("dial tcp: connection refused")
	}
	t.Cleanup(func() { doctorHTTPGet = orig })

	report := runDoctorChecks()
	mcpIdx, routeIdx := -1, -1
	for i, c := range report.Checks {
		switch c.Name {
		case "mcp":
			mcpIdx = i
		case "mcp route":
			routeIdx = i
			if !c.OK {
				t.Errorf("mcp route row must be OK under a dial error, got %+v", c)
			}
			if !strings.Contains(c.Note, "not reachable at ") {
				t.Errorf("mcp route note = %q", c.Note)
			}
		}
	}
	if routeIdx < 0 {
		t.Fatal("runDoctorChecks must append the mcp route row")
	}
	if mcpIdx < 0 || routeIdx != mcpIdx+1 {
		t.Errorf("mcp route row must immediately follow the mcp row (mcp at %d, route at %d)", mcpIdx, routeIdx)
	}
}

// stubLocaleSeams substitutes the locale row's two seams for a test: the
// forced-locale record and the rk-daemon global-env probe (env nil + err nil
// models "server not running").
func stubLocaleSeams(t *testing.T, forcedName, forcedValue string, forcedOK bool, env map[string]string, err error) {
	t.Helper()
	origForced, origProbe := localeForced, daemonGlobalEnv
	localeForced = func() (string, string, bool) { return forcedName, forcedValue, forcedOK }
	daemonGlobalEnv = func(context.Context) (map[string]string, error) { return env, err }
	t.Cleanup(func() { localeForced, daemonGlobalEnv = origForced, origProbe })
}

// TestLocaleCheckNoteShapes pins the four row shapes: a forced process
// locale names the repaired variable beside a healthy daemon env; a healthy
// process beside a locale-less daemon env carries the pane consequence and
// the --full remediation; a gone server omits the daemon fragment; any other
// probe error degrades to a skip note. Every shape is OK.
func TestLocaleCheckNoteShapes(t *testing.T) {
	lookup := func(env map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok
		}
	}
	probe := func(env map[string]string, err error) func(context.Context) (map[string]string, error) {
		return func(context.Context) (map[string]string, error) { return env, err }
	}
	forced := func(name, value string, ok bool) func() (string, string, bool) {
		return func() (string, string, bool) { return name, value, ok }
	}

	t.Run("forced process locale beside a UTF-8 daemon env", func(t *testing.T) {
		c := localeCheck(forced("LC_CTYPE", "C.UTF-8", true), lookup(map[string]string{"LC_CTYPE": "C.UTF-8"}),
			probe(map[string]string{"LANG": "en_IN.UTF-8", "PATH": "/usr/bin"}, nil))
		want := "process: no UTF-8 locale in environment; forced LC_CTYPE=C.UTF-8; grid-daemon server: LANG=en_IN.UTF-8"
		if !c.OK || c.Note != want {
			t.Errorf("got %+v, want OK with note %q", c, want)
		}
	})

	t.Run("UTF-8 process beside a locale-less daemon env", func(t *testing.T) {
		c := localeCheck(forced("", "", false), lookup(map[string]string{"LANG": "en_IN.UTF-8"}),
			probe(map[string]string{"PATH": "/usr/bin"}, nil))
		if !c.OK {
			t.Errorf("locale-less daemon env must stay OK, got %+v", c)
		}
		if !strings.HasPrefix(c.Note, "process: LANG=en_IN.UTF-8; ") {
			t.Errorf("note = %q, want the process fragment first", c.Note)
		}
		if !strings.Contains(c.Note, "grid-daemon server env: no UTF-8 locale") || !strings.Contains(c.Note, "grid daemon restart --full") {
			t.Errorf("note = %q, want the pane consequence and the --full remediation", c.Note)
		}
	})

	t.Run("LC_ALL=C in the daemon env defeats its UTF-8 LANG", func(t *testing.T) {
		c := localeCheck(forced("", "", false), lookup(map[string]string{"LANG": "en_IN.UTF-8"}),
			probe(map[string]string{"LC_ALL": "C", "LANG": "en_IN.UTF-8"}, nil))
		if !c.OK || !strings.Contains(c.Note, "grid-daemon server env: no UTF-8 locale") {
			t.Errorf("got %+v, want the locale-less daemon note", c)
		}
	})

	t.Run("unrepaired locale-less process reports plainly", func(t *testing.T) {
		// Reachable only when EnsureUTF8Locale's Setenv failed: nothing was
		// forced, yet the environment still has no UTF-8 locale.
		c := localeCheck(forced("", "", false), lookup(map[string]string{"LANG": "C"}), probe(nil, nil))
		if !c.OK || c.Note != "process: no UTF-8 locale in environment" {
			t.Errorf("got %+v, want OK with the plain no-locale note", c)
		}
	})

	t.Run("server not running omits the daemon fragment", func(t *testing.T) {
		c := localeCheck(forced("", "", false), lookup(map[string]string{"LANG": "en_IN.UTF-8"}), probe(nil, nil))
		if !c.OK || c.Note != "process: LANG=en_IN.UTF-8" {
			t.Errorf("got %+v, want OK with only the process fragment", c)
		}
	})

	t.Run("probe error degrades to a skip note", func(t *testing.T) {
		c := localeCheck(forced("", "", false), lookup(map[string]string{"LANG": "en_IN.UTF-8"}),
			probe(nil, fmt.Errorf("socket dir unreadable")))
		if !c.OK {
			t.Errorf("probe error must never fail the row, got %+v", c)
		}
		if !strings.Contains(c.Note, "probe skipped") || !strings.Contains(c.Note, "socket dir unreadable") {
			t.Errorf("note = %q, want a skip note naming the failure", c.Note)
		}
	})
}

// TestLocaleCheckNeverFlipsVerdict proves the appended row cannot change the
// overall report verdict even in its worst shape (locale-less daemon env),
// and that runDoctorChecks appends it unconditionally.
func TestLocaleCheckNeverFlipsVerdict(t *testing.T) {
	stubLocaleSeams(t, "LC_CTYPE", "C.UTF-8", true, map[string]string{"PATH": "/usr/bin"}, nil)
	found := false
	for _, c := range runDoctorChecks().Checks {
		if c.Name == "locale" {
			found = true
			if !c.OK {
				t.Errorf("locale row must always be OK-shaped, got %+v", c)
			}
		}
	}
	if !found {
		t.Error("runDoctorChecks must append the locale row unconditionally")
	}
}

// --- riff presets (stale project riff: block) row ----------------------------

// TestRiffPresetsBlockCheck pins the WARN-shaped advisory: no row when the
// repo's fab config carries no top-level riff: key; an OK row with the
// migration note when it does.
func TestRiffPresetsBlockCheck(t *testing.T) {
	t.Run("key absent yields no row", func(t *testing.T) {
		if _, present := riffPresetsBlockCheck("/repo", func(string, string) bool { return false }); present {
			t.Error("no riff: key: a check row was returned, want none")
		}
	})

	t.Run("key present yields an OK row with the note", func(t *testing.T) {
		c, present := riffPresetsBlockCheck("/repo", func(_ string, key string) bool { return key == "riff" })
		if !present {
			t.Fatal("riff: key present: no check returned, want a row")
		}
		if !c.OK {
			t.Error("check OK = false, want true (WARN-shaped — never a failure)")
		}
		if c.Name != "riff presets" {
			t.Errorf("name = %q, want %q", c.Name, "riff presets")
		}
		want := "fab/project/config.yaml has a riff: block that HexoKit no longer reads — define riff presets under riff_presets in ~/.config/hexokit/config.yaml"
		if c.Note != want {
			t.Errorf("note = %q, want %q", c.Note, want)
		}
	})
}

// gitRepoWithFabConfig stages a temp git repo (a .git marker dir); when body is
// non-empty it also writes fab/project/config.yaml. Returns the repo root.
func gitRepoWithFabConfig(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if body != "" {
		dir := filepath.Join(root, "fab", "project")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir fab/project: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o644); err != nil {
			t.Fatalf("write config.yaml: %v", err)
		}
	}
	return root
}

func doctorHasRiffPresetsRow(report doctorReport) (doctorCheck, bool) {
	for _, c := range report.Checks {
		if c.Name == "riff presets" {
			return c, true
		}
	}
	return doctorCheck{}, false
}

// TestRiffPresetsBlockRowGating covers the row's presence gates end-to-end
// through runDoctorChecks: no row outside a git repo, in a non-fab repo, or in
// a fab project without a top-level riff: key; the row appears when the key is
// present.
func TestRiffPresetsBlockRowGating(t *testing.T) {
	t.Run("not a git repo → no row", func(t *testing.T) {
		restore := chdir(t, t.TempDir())
		defer restore()
		if _, found := doctorHasRiffPresetsRow(runDoctorChecks()); found {
			t.Error("non-git cwd: riff presets row present, want absent")
		}
	})

	t.Run("git repo without fab config → no row", func(t *testing.T) {
		restore := chdir(t, gitRepoWithFabConfig(t, ""))
		defer restore()
		if _, found := doctorHasRiffPresetsRow(runDoctorChecks()); found {
			t.Error("non-fab repo: riff presets row present, want absent")
		}
	})

	t.Run("fab config without riff key → no row", func(t *testing.T) {
		restore := chdir(t, gitRepoWithFabConfig(t, "project:\n    name: x\n"))
		defer restore()
		if _, found := doctorHasRiffPresetsRow(runDoctorChecks()); found {
			t.Error("fab config without riff:: riff presets row present, want absent")
		}
	})

	t.Run("fab config with riff key → OK row", func(t *testing.T) {
		restore := chdir(t, gitRepoWithFabConfig(t, "riff:\n  presets: {}\n"))
		defer restore()
		c, found := doctorHasRiffPresetsRow(runDoctorChecks())
		if !found {
			t.Fatal("riff: key present: row absent, want present")
		}
		if !c.OK || !strings.Contains(c.Note, "riff: block that HexoKit no longer reads") {
			t.Errorf("row = %+v, want OK with the advisory note", c)
		}
	})
}

// TestPortsDoctorCheck table-tests the pure ports row builder: every shape
// stays OK (advisory only), with the default listing note and the collision
// note leading with the warning.
func TestPortsDoctorCheck(t *testing.T) {
	cases := []struct {
		name     string
		version  string
		cfg      config.Config
		wantNote string
	}{
		{
			name:     "default port",
			cfg:      config.Config{Port: portpolicy.DaemonDefault},
			wantNote: fmt.Sprintf("daemon :%d (default); reserved: rig 21000–21299, sentinel 21999, gh-hooks 21901", portpolicy.DaemonDefault),
		},
		{
			name: "gh-hooks collision",
			cfg:  config.Config{Port: 21901},
			wantNote: "WARNING: port inside reserved block(s) gh-hooks 21901: daemon :21901 — set GRID_PORT outside; " +
				"daemon :21901; code-server :21903; reserved: rig 21000–21299, sentinel 21999, gh-hooks 21901",
		},
		{
			name:    "rig collision via code-server straddle, released build",
			version: "1.2.3",
			cfg:     config.Config{Port: 21297},
			wantNote: "WARNING: port inside reserved block(s) rig 21000–21299: daemon :21297, code-server :21299 — set GRID_PORT outside; " +
				"daemon :21297; code-server :21299; reserved: rig 21000–21299, sentinel 21999, gh-hooks 21901",
		},
		{
			name: "code-server-only collision via explicit override",
			cfg:  config.Config{Port: portpolicy.DaemonDefault, CodeServerPort: 21901},
			wantNote: fmt.Sprintf("WARNING: port inside reserved block(s) gh-hooks 21901: code-server :21901 — set GRID_CODE_SERVER_PORT outside; "+
				"daemon :%d (default); code-server :21901; reserved: rig 21000–21299, sentinel 21999, gh-hooks 21901", portpolicy.DaemonDefault),
		},
		{
			name:     "rig port, dev build — rig block exempt",
			cfg:      config.Config{Port: 21297},
			wantNote: "daemon :21297; reserved: rig 21000–21299, sentinel 21999, gh-hooks 21901",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.version != "" {
				orig := version
				version = tc.version
				t.Cleanup(func() { version = orig })
			}
			check := portsDoctorCheck(tc.cfg)
			if check.Name != "ports" {
				t.Errorf("name = %q, want ports", check.Name)
			}
			if !check.OK {
				t.Errorf("OK = false; the ports row must never fail (note %q)", check.Note)
			}
			if check.Note != tc.wantNote {
				t.Errorf("note = %q, want %q", check.Note, tc.wantNote)
			}
			// Worst-check-wins: appending the row can never flip the verdict.
			report := doctorReport{OK: true}
			report.Checks = append(report.Checks, check)
			if !report.OK {
				t.Error("ports row flipped report.OK")
			}
		})
	}
}

// TestPortsRowNeverFlipsVerdict proves the advisory ports row cannot change
// the overall report verdict (the riff-presets never-flips pattern): the same
// machine with and without a colliding GRID_PORT yields the same report.OK.
func TestPortsRowNeverFlipsVerdict(t *testing.T) {
	t.Setenv("GRID_PORT", "")
	without := runDoctorChecks().OK

	t.Setenv("GRID_PORT", "21901")
	with := runDoctorChecks()
	if with.OK != without {
		t.Errorf("report.OK flipped with a colliding GRID_PORT: %v → %v", without, with.OK)
	}
	for _, c := range with.Checks {
		if c.Name != "ports" {
			continue
		}
		if !c.OK {
			t.Errorf("ports row not OK on collision: %+v", c)
		}
		if !strings.HasPrefix(c.Note, "WARNING:") || !strings.Contains(c.Note, "gh-hooks") {
			t.Errorf("collision note must lead with the warning naming the block, got %q", c.Note)
		}
		return
	}
	t.Error("ports row absent from the report")
}




func TestGigVersionCheck(t *testing.T) {
	original := gigVersionFn
	t.Cleanup(func() { gigVersionFn = original })
	for _, tc := range []struct {
		name    string
		version string
		err     error
		ok      bool
		note    string
		hint    string
	}{
		{name: "missing", err: riff.ErrGigMissing, hint: "install gig with shll install gig (https://shll.ai/install)"},
		{name: "older", version: "v0.6.9", hint: "v0.7.0"},
		{name: "minimum", version: "v0.7.0", ok: true},
		{name: "build metadata", version: "v0.7.0+local-build", ok: true},
		{name: "prerelease", version: "v0.7.0-rc.1", hint: "v0.7.0"},
		{name: "newer", version: "v0.7.1", ok: true},
		{name: "development", version: "dev", ok: true},
		{name: "older short version", version: "v0.6", hint: "v0.7.0"},
		{name: "read failure", err: fmt.Errorf("broken gig"), hint: "broken gig"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gigVersionFn = func(ctx context.Context) (string, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("gig version read has no deadline")
				}
				return tc.version, tc.err
			}
			check, _, _ := gigVersionCheck()
			if check.Name != "gig version" || check.OK != tc.ok || check.Note != tc.note || !strings.Contains(check.Hint, tc.hint) {
				t.Errorf("check = %+v, want OK=%v, note=%q, hint containing %q", check, tc.ok, tc.note, tc.hint)
			}
		})
	}
}

func TestReadGigVersionUsesVersionFlag(t *testing.T) {
	_, log := testutil.GigScriptOnPath(t, []testutil.GigRule{{Match: "--version", Stdout: "gig version v0.5.0"}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	version, err := readGigVersion(ctx)
	if err != nil || version != "v0.5.0" {
		t.Fatalf("version = %q, err = %v", version, err)
	}
	calls := testutil.ReadGigCalls(t, log)
	if len(calls) != 1 || !slices.Equal(calls[0].Argv, []string{"--version"}) {
		t.Errorf("gig calls = %v", calls)
	}
}

func TestBrowserShimDoctorStates(t *testing.T) {
	home := t.TempDir()
	dir := rkShimsDir(home)
	browser := filepath.Join(dir, browserShimName)
	look := func(name string) (string, error) { return filepath.Join(dir, name), nil }
	env := func(string) string { return browserShimName }
	check := func(path string, lookPath func(string) (string, error), getenv func(string) string, ok bool, detail string) {
		t.Helper()
		got := browserShimCheck(home, path, lookPath, getenv)
		if got.OK != ok || !strings.Contains(got.Note+got.Hint, detail) {
			t.Errorf("check = %+v, want ok=%v and %q", got, ok, detail)
		}
	}
	check(dir, look, env, true, "not installed")
	writeStub(t, dir, browserShimName, "", 0o755)
	check(dir, look, env, true, "non-Grid file")
	if err := os.Remove(browser); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(browser, 0o755); err != nil {
		t.Fatal(err)
	}
	check(dir, look, env, true, "non-Grid file")
	if err := os.Remove(browser); err != nil {
		t.Fatal(err)
	}
	writeStub(t, dir, browserShimName, browserShimScript(filepath.Join(home, "missing"), browserMarker, false), 0o755)
	check(dir, look, env, false, "reinstall")
	rk := writeStub(t, t.TempDir(), "rk", "#!/bin/sh\n", 0o755)
	writeStub(t, dir, browserShimName, browserShimScript(rk, browserMarker, false), 0o755)
	check(dir, look, func(string) string { return "" }, false, "open a new shell")
	if runtime.GOOS == "linux" {
		writeStub(t, dir, xdgOpenName, browserShimScript(rk, xdgOpenMarker, false), 0o755)
		wrongOrder := func(name string) (string, error) {
			if name == xdgOpenName {
				return "/usr/bin/xdg-open", nil
			}
			return look(name)
		}
		check(dir, wrongOrder, env, false, "shims directory first")
		check(dir, look, env, true, "no real xdg-open")
		real := writeStub(t, t.TempDir(), xdgOpenName, "#!/bin/sh\n", 0o755)
		check(dir+string(os.PathListSeparator)+filepath.Dir(real), look, env, true, "xdg-open resolves to its shim")
	}
}

func TestTailscaleDoctorCheckFromStates(t *testing.T) {
	cases := []struct {
		name     string
		enabled  bool
		st       *tailnet.Status
		err      error
		wantNote string
	}{
		{
			name:     "daemon down disabled",
			enabled:  false,
			err:      errors.New("dial refused"),
			wantNote: "off",
		},
		{
			name:     "daemon down enabled",
			enabled:  true,
			err:      errors.New("dial refused"),
			wantNote: "enabled — daemon not running (grid daemon start)",
		},
		{
			name:     "off plain",
			st:       &tailnet.Status{State: tailnet.StateOff},
			wantNote: "off",
		},
		{
			name:     "starting",
			st:       &tailnet.Status{State: tailnet.StateStarting, Enabled: true},
			wantNote: "starting",
		},
		{
			name:     "needs login",
			st:       &tailnet.Status{State: tailnet.StateNeedsLogin, Enabled: true},
			wantNote: "needs login (run 'grid tailscale on' to sign in)",
		},
		{
			name: "needs approval",
			st: &tailnet.Status{
				State:   tailnet.StateNeedsApproval,
				Enabled: true,
				DocsURL: "https://login.tailscale.com/admin/machines",
			},
			wantNote: "needs admin approval (https://login.tailscale.com/admin/machines)",
		},
		{
			name: "tailnet lock",
			st: &tailnet.Status{
				State:       tailnet.StateTailnetLock,
				Enabled:     true,
				LockCommand: "tailscale lock sign nodekey:abc",
			},
			wantNote: "tailnet lock — sign node with: tailscale lock sign nodekey:abc",
		},
		{
			name:     "waiting cert",
			st:       &tailnet.Status{State: tailnet.StateWaitingCert, Enabled: true, CanReachHosts: true},
			wantNote: "waiting for HTTPS certificate (can reach other hosts)",
		},
		{
			name: "ready",
			st: &tailnet.Status{
				State:           tailnet.StateReady,
				Enabled:         true,
				CanReachHosts:   true,
				CanReceiveLinks: true,
				URL:             "https://hk-loom2.tail1234.ts.net",
			},
			wantNote: "ready (https://hk-loom2.tail1234.ts.net)",
		},
		{
			name: "error",
			st: &tailnet.Status{
				State:   tailnet.StateError,
				Enabled: true,
				Error:   "cert failed",
				Hint:    "enable HTTPS",
			},
			wantNote: "error: cert failed; enable HTTPS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tailscaleDoctorCheckFrom(tc.enabled, tc.st, tc.err)
			if got.Name != "tailscale" || !got.OK {
				t.Errorf("got Name=%q OK=%v, want name=tailscale OK=true", got.Name, got.OK)
			}
			if got.Note != tc.wantNote {
				t.Errorf("Note = %q, want %q", got.Note, tc.wantNote)
			}
		})
	}
}

func TestTailscaleDoctorRowPlacementAfterMCPRoute(t *testing.T) {
	origHTTP := doctorHTTPGet
	origTS := tailscaleDoctorStatusFn
	origSettings := tailscaleDoctorSettingsFn
	doctorHTTPGet = func(string) (int, string, error) { return 0, "", errors.New("refused") }
	tailscaleDoctorStatusFn = func(context.Context) (*tailnet.Status, error) {
		return &tailnet.Status{State: tailnet.StateReady, Enabled: true, URL: "https://hk-box.tail1234.ts.net"}, nil
	}
	tailscaleDoctorSettingsFn = func() settings.Settings { return settings.Settings{TailscaleEnabled: true} }
	t.Cleanup(func() {
		doctorHTTPGet = origHTTP
		tailscaleDoctorStatusFn = origTS
		tailscaleDoctorSettingsFn = origSettings
	})

	report := runDoctorChecks()
	routeIdx, tsIdx := -1, -1
	for i, c := range report.Checks {
		switch c.Name {
		case "mcp route":
			routeIdx = i
		case "tailscale":
			tsIdx = i
			if !c.OK || c.Note != "ready (https://hk-box.tail1234.ts.net)" {
				t.Errorf("tailscale row = %+v", c)
			}
		}
	}
	if tsIdx < 0 {
		t.Fatal("runDoctorChecks must append the tailscale row")
	}
	if routeIdx < 0 || tsIdx != routeIdx+1 {
		t.Errorf("tailscale row must immediately follow mcp route (route=%d, tailscale=%d)", routeIdx, tsIdx)
	}
}

func TestHopDoctorCheck(t *testing.T) {
	cases := []struct {
		name     string
		res      hop.ListResult
		err      error
		wantNote string
	}{
		{
			name:     "missing",
			res:      hop.ListResult{Status: hop.StatusMissing},
			wantNote: "not installed (optional — repo launcher)",
		},
		{
			name:     "unconfigured",
			res:      hop.ListResult{Status: hop.StatusUnconfigured},
			wantNote: "not configured — run 'hop add -r ~/code' to register repos",
		},
		{
			name: "ready with configPath",
			res: hop.ListResult{
				Status:     hop.StatusReady,
				ConfigPath: "/home/u/.config/hop/hop.yaml",
				Repos:      []hop.Repo{{Name: "a"}, {Name: "b"}},
			},
			wantNote: "ready (2 repos in /home/u/.config/hop/hop.yaml)",
		},
		{
			name:     "probe error stays OK",
			err:      errors.New("timeout"),
			wantNote: "probe failed (timeout)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hopDoctorCheckFrom(tc.res, tc.err)
			if got.Name != "hop" || !got.OK {
				t.Fatalf("got Name=%q OK=%v, want name=hop OK=true", got.Name, got.OK)
			}
			if got.Note != tc.wantNote {
				t.Errorf("Note = %q, want %q", got.Note, tc.wantNote)
			}
		})
	}

	orig := hopListFn
	hopListFn = func(context.Context) (hop.ListResult, error) {
		return hop.ListResult{Status: hop.StatusReady, Repos: []hop.Repo{{Name: "hexokit"}}}, nil
	}
	t.Cleanup(func() { hopListFn = orig })

	report := runDoctorChecks()
	var found bool
	for _, c := range report.Checks {
		if c.Name == "hop" {
			found = true
			if !c.OK || c.Note != "ready (1 repos)" {
				t.Errorf("doctor hop row = %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("runDoctorChecks must include the hop row")
	}
}
