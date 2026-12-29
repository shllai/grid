package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/gigfacts"
	"grid/internal/selfpath"
	"grid/internal/shellq"
	"grid/internal/testutil"
)

// eventsInstallCalls returns the fake gig's `hooks|events install` invocations,
// split by whether they were a dry run.
func eventsInstallCalls(calls []testutil.GigCall) (dry, real [][]string) {
	for _, c := range calls {
		if len(c.Argv) < 2 || (c.Argv[0] != "hooks" && c.Argv[0] != "events") || c.Argv[1] != "install" {
			continue
		}
		isDry := false
		for _, a := range c.Argv {
			if a == "--dry-run" {
				isDry = true
			}
		}
		if isDry {
			dry = append(dry, c.Argv)
		} else {
			real = append(real, c.Argv)
		}
	}
	return dry, real
}


func hooksSubscribeCalls(calls []testutil.GigCall) [][]string {
	var out [][]string
	for _, c := range calls {
		if len(c.Argv) >= 2 && c.Argv[0] == "hooks" && c.Argv[1] == "subscribe" {
			out = append(out, c.Argv)
		}
	}
	return out
}


func currentRelayStatus(hookBin string) string {
	return testutil.GigResult(map[string]any{
		"clis": []map[string]any{{
			"cli": "claude", "tool": "gig", "path": "/home/u/.claude/settings.json",
			"present": true, "current": true, "runnable": true, "detail": "",
		}},
		"subscribers": []map[string]any{{
			"tool": "grid", "argv": gigfacts.RelayHookArgv(hookBin),
			"moments": []string{}, "clis": []string{}, "runnable": true, "detail": "",
		}},
	})
}

func legacyHexokitStatus() string {
	return testutil.GigResult(map[string]any{
		"clis": []map[string]any{{
			"cli": "claude", "tool": "grid", "path": "/home/u/.claude/settings.json",
			"present": true, "current": true, "runnable": true, "detail": "",
		}},
		"subscribers": []any{},
	})
}



func TestAgentHooksStepNothingToDoNeedsNoConsent(t *testing.T) {
	stub := testutil.GigStub{
		EventsStatus: currentRelayStatus("/usr/bin/rk"),
		EventsInstall: testutil.GigResult(map[string]any{"by": "gig", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
			// A CLI that is not installed has no config to write: skipped rows
			// are no pending change either.
			{"cli": "opencode", "action": "skipped", "reason": "not installed"},
		}}),
	}
	home, calls := setupSandbox(t, &stub)

	var chatter bytes.Buffer
	// No --yes and a non-TTY stdin: a prompt here would refuse.
	if _, err := agentHooksStep(newSinkWriters(&chatter, &chatter), bufio.NewReader(strings.NewReader("")), home, "/usr/bin/rk", false, consent{}); err != nil {
		t.Fatalf("a nothing-to-do run must not need consent: %v", err)
	}
	if !strings.Contains(chatter.String(), "agent hooks already installed — nothing to do") {
		t.Errorf("missing the nothing-to-do line, got: %s", chatter.String())
	}
	allCalls := calls()
	if _, real := eventsInstallCalls(allCalls); len(real) != 0 {
		t.Errorf("a nothing-to-do run wrote through gig: %v", real)
	}
	if subs := hooksSubscribeCalls(allCalls); len(subs) != 0 {
		t.Errorf("a nothing-to-do run subscribed through gig: %v", subs)
	}
}

func TestAgentSetupNonTTYWithoutYesRefuses(t *testing.T) {
	_, calls := setupSandbox(t, &testutil.GigStub{})
	var out bytes.Buffer
	err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{})
	if err != errNonInteractiveConsent {
		t.Fatalf("error = %v, want errNonInteractiveConsent", err)
	}
	if _, real := eventsInstallCalls(calls()); len(real) != 0 {
		t.Errorf("a refused run wrote through gig: %v", real)
	}
}

func TestAgentSetupFailedRowRunsOtherStepsAndFails(t *testing.T) {
	stub := testutil.GigStub{
		EventsInstall: testutil.GigResult(map[string]any{"by": "grid", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "failed", "error": "settings is not JSON"},
		}}),
		EventsInstallExit: 1,
	}
	home, _ := setupSandbox(t, &stub)

	var data, chatter bytes.Buffer
	err := runAgentSetup(newSinkWriters(&data, &chatter), strings.NewReader(""), false, consent{yes: true})
	if err == nil || !strings.Contains(err.Error(), "settings is not JSON") {
		t.Fatalf("error = %v, want gig's failure reason", err)
	}
	if _, statErr := os.Stat(operatorSkillNeutralPath(home)); statErr != nil {
		t.Errorf("the other setup steps must still run: %v", statErr)
	}
}



func TestAgentSetupUsesStablePathWhenLauncherIsForeign(t *testing.T) {
	home, calls := setupSandbox(t, &testutil.GigStub{})
	launcher := selfpath.LauncherFor(home)
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
		t.Fatalf("runAgentSetup: %v", err)
	}
	allCalls := calls()
	_, real := eventsInstallCalls(allCalls)
	if len(real) != 1 {
		t.Fatalf("install calls = %d, want 1", len(real))
	}
	subs := hooksSubscribeCalls(allCalls)
	if len(subs) != 1 {
		t.Fatalf("subscribe calls = %d, want 1", len(subs))
	}
	argv := subs[0]
	i := 0
	for ; i < len(argv) && argv[i] != "--"; i++ {
	}
	if i+1 >= len(argv) {
		t.Fatalf("no argv after --: %v", argv)
	}
	if argv[i+1] == launcher {
		t.Errorf("a foreign launcher was embedded: %s", argv[i+1])
	}
	if !filepath.IsAbs(argv[i+1]) {
		t.Errorf("argv[0] is not absolute: %q", argv[i+1])
	}
}






// A consented install refreshes the seed cache (an older xk's hook lines read
// their facts from it); a dry run writes nothing.
func TestAgentSetupSeedsTheFactsCacheOnConsent(t *testing.T) {
	orig := gigFactsLoadFn
	gigFactsLoadFn = gigfacts.Load
	origReload := gigFactsReloadFn
	gigFactsReloadFn = gigfacts.Reload
	t.Cleanup(func() { gigFactsLoadFn, gigFactsReloadFn = orig, origReload })

	// Consented install: the cache lands.
	t.Run("install", func(t *testing.T) {
		state := t.TempDir()
		t.Setenv("XDG_STATE_HOME", state)
		setupSandbox(t, &testutil.GigStub{})
		var out bytes.Buffer
		if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
			t.Fatalf("runAgentSetup: %v", err)
		}
		cached, err := gigfacts.ReadCache()
		if err != nil || len(cached.CLIs) != 7 {
			t.Fatalf("cache after install = %d CLIs, %v; want the seeded v2 cache", len(cached.CLIs), err)
		}
	})

	// Dry run: nothing is written, cache included.
	t.Run("dry run", func(t *testing.T) {
		state := t.TempDir()
		t.Setenv("XDG_STATE_HOME", state)
		setupSandbox(t, &testutil.GigStub{})
		var out bytes.Buffer
		if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{dryRun: true}); err != nil {
			t.Fatalf("runAgentSetup --dry-run: %v", err)
		}
		if _, err := gigfacts.ReadCache(); err == nil {
			t.Error("a dry run wrote the facts cache")
		}
	})
}

// A failed row in the preview fails the run even under --dry-run, after the
// remaining steps; nothing is written through gig.
func TestAgentSetupDryRunReportsFailedRow(t *testing.T) {
	_, calls := setupSandbox(t, &testutil.GigStub{
		EventsInstall: testutil.GigResult(map[string]any{"by": "grid", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "failed", "error": "config path conflict"},
		}}),
		EventsInstallExit: 1,
	})
	var out bytes.Buffer
	err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{dryRun: true})
	if err == nil || !strings.Contains(err.Error(), "config path conflict") {
		t.Fatalf("error = %v, want the dry run to report the refusal", err)
	}
	if _, real := eventsInstallCalls(calls()); len(real) != 0 {
		t.Errorf("a dry run wrote through gig: %v", real)
	}
}


// Relay hooks unchanged on disk, only grid subscriber missing/unrunnable:
// setup skips `hooks install` and runs `hooks subscribe` only.
func TestAgentSetupSubscribesWithoutReinstallingCurrentRelay(t *testing.T) {
	stub := testutil.GigStub{
		EventsInstall: testutil.GigResult(map[string]any{"by": "gig", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
		}}),
		EventsStatus: testutil.GigResult(map[string]any{
			"clis": []map[string]any{{
				"cli": "claude", "tool": "gig", "path": "/home/u/.claude/settings.json",
				"present": true, "current": true, "runnable": true, "detail": "",
			}},
			"subscribers": []any{},
		}),
	}
	_, calls := setupSandbox(t, &stub)
	var out bytes.Buffer
	if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
		t.Fatalf("runAgentSetup: %v", err)
	}
	if _, real := eventsInstallCalls(calls()); len(real) != 0 {
		t.Errorf("relay install calls = %d, want 0 when relay is already current", len(real))
	}
	if subs := hooksSubscribeCalls(calls()); len(subs) != 1 {
		t.Errorf("subscribe calls = %d, want 1", len(subs))
	}
}


// scriptedGig writes a fake gig whose install answer differs between the
// dry-run preview and the real call, so a test can reproduce a real-write
// failure. argv is recorded; status answers unsubscribed legacy/relay rows.
func scriptedGig(t *testing.T, dry, real string, exit int) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "gig-calls.log")
	status := legacyHexokitStatus()

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("{ echo '--CALL--'; for a in \"$@\"; do printf 'A:%s\\n' \"$a\"; done; } >> " + shellq.Quote(log) + "\n")
	b.WriteString("case \"$1\" in\n")
	b.WriteString("  --version) echo 'gig version v0.7.0' ;;\n")
	b.WriteString("  hooks|events) case \"$2\" in\n")
	b.WriteString("    install) case \"$*\" in\n")
	b.WriteString("      *--dry-run*) printf '%s\\n' " + shellq.Quote(dry) + " ;;\n")
	b.WriteString(fmt.Sprintf("      *) printf '%%s\\n' %s; exit %d ;;\n", shellq.Quote(real), exit))
	b.WriteString("    esac ;;\n")
	b.WriteString("    rm) exit 0 ;;\n")
	b.WriteString("    status) printf '%s\\n' " + shellq.Quote(status) + " ;;\n")
	b.WriteString("    subscribe) printf '%s\\n' '{\"schema\":1,\"result\":{\"by\":\"grid\",\"path\":\"/x/sub.yaml\",\"argv\":[],\"hooks_installed\":true}}' ;;\n")
	b.WriteString("    unsubscribe) printf '%s\\n' '{\"schema\":1,\"result\":{\"by\":\"grid\",\"path\":\"/x/sub.yaml\",\"removed\":true}}' ;;\n")
	b.WriteString("  esac ;;\n")
	b.WriteString("  context|hook) exit 0 ;;\n")
	b.WriteString("esac\nexit 0\n")
	if err := os.WriteFile(filepath.Join(dir, "gig"), []byte(b.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return log
}

// A CLI failure and a registration failure both ride in the final error, which
// is what reaches stderr — neither is dropped for the other.
func TestAgentSetupJoinsCLIFailureAndRegistrationError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, v := range []string{"CODEX_HOME", "COPILOT_HOME", "KIMI_CODE_HOME", "ZDOTDIR"} {
		t.Setenv(v, "")
	}
	kimiPath := filepath.Join(home, ".kimi-code", "config.toml")
	if err := os.MkdirAll(filepath.Dir(kimiPath), 0o755); err != nil {
		t.Fatal(err)
	}
	wouldWrite := testutil.GigResult(map[string]any{"by": "grid", "clis": []map[string]any{
		{"cli": "kimi", "path": kimiPath, "action": "would-write",
			"entries": []map[string]any{{"moment": "session_start", "event": "SessionStart"}}},
	}})
	failed := testutil.GigResult(map[string]any{
		"by": "grid", "record": filepath.Join(home, ".config", "gig", "events.d", "grid.yaml"),
		"record_error": "events.d is read-only",
		"clis":         []map[string]any{{"cli": "kimi", "path": kimiPath, "action": "failed", "error": "shared config path"}},
	})
	scriptedGig(t, wouldWrite, failed, 1)

	var out bytes.Buffer
	err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true})
	if err == nil {
		t.Fatal("the run must fail")
	}
	for _, want := range []string{"kimi: shared config path", "events.d is read-only"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err.Error(), want)
		}
	}
}

// A repair whose write cannot land must not report success when the old seed
// survives: a valid-format seed written for another gig executable in a
// read-only state directory still fails the identity test that triggered the
// repair, so the consented run fails instead of exiting 0.
func TestAgentSetupRepairFailsWhenTheOldIdentitySurvives(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	origLoad, origCurrent, origReload := gigFactsLoadFn, gigFactsCurrentCacheFn, gigFactsReloadFn
	gigFactsLoadFn = gigfacts.Load
	gigFactsCurrentCacheFn = gigfacts.LoadCache
	gigFactsReloadFn = gigfacts.Reload
	t.Cleanup(func() { gigFactsLoadFn, gigFactsCurrentCacheFn, gigFactsReloadFn = origLoad, origCurrent, origReload })

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	setupSandbox(t, &testutil.GigStub{
		EventsInstall: testutil.GigResult(map[string]any{"by": "grid", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
		}}),
	})
	path, err := gigfacts.CachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := gigfacts.WriteCache(gigfacts.Facts{}, gigfacts.Identity{Path: "/old/gig", Size: 1}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	var out bytes.Buffer
	err = runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true})
	if err == nil || !strings.Contains(err.Error(), "gig facts cache") {
		t.Fatalf("error = %v, want the cache that still names the old gig surfaced", err)
	}
}

// A rerun that finds the hooks already current still repairs a KA-era v1 seed
// cache; a dry run leaves it alone.
func TestAgentSetupRepairsStaleFactsCacheOnCurrentHooks(t *testing.T) {
	orig := gigFactsLoadFn
	gigFactsLoadFn = gigfacts.Load
	origReload, origCurrent := gigFactsReloadFn, gigFactsCurrentCacheFn
	gigFactsReloadFn = gigfacts.Reload
	gigFactsCurrentCacheFn = gigfacts.LoadCache
	t.Cleanup(func() { gigFactsLoadFn, gigFactsReloadFn, gigFactsCurrentCacheFn = orig, origReload, origCurrent })

	seedV1 := func(t *testing.T) {
		t.Helper()
		id, err := gigfacts.CurrentIdentity()
		if err != nil {
			t.Fatal(err)
		}
		path, err := gigfacts.CachePath()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		empty := []gigfacts.CLI{}
		old, _ := json.Marshal(struct {
			Cache int               `json:"cache"`
			Gig   gigfacts.Identity `json:"gig"`
			CLIs  *[]gigfacts.CLI   `json:"clis"`
		}{Cache: 1, Gig: id, CLIs: &empty})
		if err := os.WriteFile(path, old, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("consented rerun repairs the cache", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		home, _ := setupSandbox(t, &testutil.GigStub{})
		// Point status at the launcher path this home's setup will resolve.
		setupSandbox(t, &testutil.GigStub{
			EventsStatus: currentRelayStatus(selfpath.LauncherFor(home)),
			EventsInstall: testutil.GigResult(map[string]any{"by": "gig", "clis": []map[string]any{
				{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
			}}),
		})
		t.Setenv("HOME", home)
		seedV1(t)
		var out bytes.Buffer
		if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
			t.Fatalf("runAgentSetup: %v", err)
		}
		if !strings.Contains(out.String(), "nothing to do") {
			t.Errorf("expected the nothing-to-do line, got: %s", out.String())
		}
		cached, err := gigfacts.ReadCache()
		if err != nil || len(cached.CLIs) != 7 {
			t.Fatalf("cache after the rerun = %d CLIs, %v; want the refreshed v2 cache", len(cached.CLIs), err)
		}
		if _, ok := cached.LookupComm("claude"); !ok {
			t.Fatal("claude missing from the refreshed cache")
		}
	})

	t.Run("dry run leaves the v1 cache", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		home, _ := setupSandbox(t, &testutil.GigStub{})
		setupSandbox(t, &testutil.GigStub{
			EventsStatus: currentRelayStatus(selfpath.LauncherFor(home)),
			EventsInstall: testutil.GigResult(map[string]any{"by": "gig", "clis": []map[string]any{
				{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
			}}),
		})
		t.Setenv("HOME", home)
		seedV1(t)
		var out bytes.Buffer
		if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{dryRun: true}); err != nil {
			t.Fatalf("runAgentSetup --dry-run: %v", err)
		}
		if _, err := gigfacts.ReadCache(); err == nil {
			t.Error("a dry run rewrote the facts cache")
		}
	})
}

// --- cycle 3: install first, then remove only what gig accepted --------------











// seedV1FactsCache writes a KA-era version-1 seed cache for the installed fake
// gig, so the next read must refetch.
func seedV1FactsCache(t *testing.T) {
	t.Helper()
	id, err := gigfacts.CurrentIdentity()
	if err != nil {
		t.Fatal(err)
	}
	path, err := gigfacts.CachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := []gigfacts.CLI{}
	old, _ := json.Marshal(struct {
		Cache int               `json:"cache"`
		Gig   gigfacts.Identity `json:"gig"`
		CLIs  *[]gigfacts.CLI   `json:"clis"`
	}{Cache: 1, Gig: id, CLIs: &empty})
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
}

// On the already-current path the seed cache is repaired only with affirmative
// consent: --dry-run always wins and writes nothing, and a prompt that is not
// answered yes writes nothing.
func TestAgentSetupRepairsCurrentHooksCacheOnlyOnAffirmativeConsent(t *testing.T) {
	orig := gigFactsLoadFn
	gigFactsLoadFn = gigfacts.Load
	origReload, origCurrent := gigFactsReloadFn, gigFactsCurrentCacheFn
	gigFactsReloadFn = gigfacts.Reload
	gigFactsCurrentCacheFn = gigfacts.LoadCache
	t.Cleanup(func() { gigFactsLoadFn, gigFactsReloadFn, gigFactsCurrentCacheFn = orig, origReload, origCurrent })

	unchanged := &testutil.GigStub{
		EventsStatus: currentRelayStatus("/usr/bin/rk"),
		EventsInstall: testutil.GigResult(map[string]any{"by": "gig", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
		}}),
	}
	run := func(t *testing.T, cons consent, answer string) (string, error) {
		t.Helper()
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		home, _ := setupSandbox(t, unchanged)
		seedV1FactsCache(t)
		var out bytes.Buffer
		err := func() error {
			_, err := agentHooksStep(newSinkWriters(&out, &out), bufio.NewReader(strings.NewReader(answer)), home, "/usr/bin/rk", false, cons)
			return err
		}()
		return out.String(), err
	}
	assertNoCache := func(t *testing.T) {
		t.Helper()
		if _, err := gigfacts.ReadCache(); err == nil {
			t.Error("the cache was rewritten without affirmative consent")
		}
	}

	t.Run("interactive dry run writes nothing", func(t *testing.T) {
		out, err := run(t, consent{dryRun: true, stdinIsTTY: true}, "y\n")
		if err != nil {
			t.Fatalf("agentHooksStep: %v", err)
		}
		if !strings.Contains(out, "dry run") {
			t.Errorf("a dry run must say nothing was written, got: %s", out)
		}
		assertNoCache(t)
	})

	t.Run("yes and dry run writes nothing", func(t *testing.T) {
		if _, err := run(t, consent{yes: true, dryRun: true}, ""); err != nil {
			t.Fatalf("agentHooksStep: %v", err)
		}
		assertNoCache(t)
	})

	t.Run("prompt answered no writes nothing", func(t *testing.T) {
		if _, err := run(t, consent{stdinIsTTY: true}, "n\n"); err != nil {
			t.Fatalf("agentHooksStep: %v", err)
		}
		assertNoCache(t)
	})

	t.Run("non-TTY without yes writes nothing", func(t *testing.T) {
		if _, err := run(t, consent{}, ""); err != nil {
			t.Fatalf("agentHooksStep: %v", err)
		}
		assertNoCache(t)
	})

	t.Run("prompt answered yes repairs", func(t *testing.T) {
		if _, err := run(t, consent{stdinIsTTY: true}, "y\n"); err != nil {
			t.Fatalf("agentHooksStep: %v", err)
		}
		cached, err := gigfacts.ReadCache()
		if err != nil || len(cached.CLIs) != 7 {
			t.Fatalf("cache after consenting = %d CLIs, %v; want the refreshed cache", len(cached.CLIs), err)
		}
	})
}




// --- review 2: ownership, launcher lifetime, bounded reads, cache repair ----


// The launcher pointer outlives an uninstall that cannot prove gig's entries
// are gone: the installed line may still exec it.
func TestAgentSetupUninstallKeepsLauncherWhenHooksDeclined(t *testing.T) {
	home, _ := setupSandbox(t, &testutil.GigStub{})
	var out bytes.Buffer
	if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
		t.Fatalf("install: %v", err)
	}
	launcher := selfpath.LauncherFor(home)
	if _, err := os.Lstat(launcher); err != nil {
		t.Fatalf("the install must leave the launcher: %v", err)
	}

	// Switch stub status to reflect the subscribed state, then decline the
	// hooks unsubscribe prompt and accept every later removal.
	setupSandbox(t, &testutil.GigStub{EventsStatus: currentRelayStatus(launcher)})
	t.Setenv("HOME", home)
	out.Reset()
	err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader("n\ny\ny\ny\ny\ny\ny\ny\n"), true, consent{stdinIsTTY: true})
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, statErr := os.Lstat(launcher); statErr != nil {
		t.Errorf("the launcher was removed while grid is still subscribed: %v", statErr)
	}
	if !strings.Contains(out.String(), "keeping the pointer") {
		t.Errorf("missing the keep note, got: %s", out.String())
	}
}



// A clean uninstall (gig removed every entry, no record left) still takes the
// launcher pointer off.
func TestAgentSetupUninstallRemovesLauncherWhenEntriesAreGone(t *testing.T) {
	home, _ := setupSandbox(t, &testutil.GigStub{})
	var out bytes.Buffer
	if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
		t.Fatalf("install: %v", err)
	}
	launcher := selfpath.LauncherFor(home)
	if _, err := os.Lstat(launcher); err != nil {
		t.Fatalf("the install must leave the launcher: %v", err)
	}

	out.Reset()
	if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), true, consent{yes: true}); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Lstat(launcher); !os.IsNotExist(err) {
		t.Errorf("the launcher survived a clean uninstall: %v", err)
	}
	if strings.Contains(out.String(), "keeping the pointer") {
		t.Errorf("a clean uninstall must not keep the pointer, got: %s", out.String())
	}
}

// A refresh whose seed write cannot land (a directory occupies gig-facts.json)
// is a failure of the run, not a silent unusable cache.
func TestAgentSetupReportsUnwritableFactsCache(t *testing.T) {
	origLoad, origCache, origCurrent, origReload := gigFactsLoadFn, gigFactsCacheFn, gigFactsCurrentCacheFn, gigFactsReloadFn
	gigFactsLoadFn = gigfacts.Load
	gigFactsCacheFn = gigfacts.ReadCache
	gigFactsCurrentCacheFn = gigfacts.LoadCache
	gigFactsReloadFn = gigfacts.Reload
	t.Cleanup(func() {
		gigFactsLoadFn, gigFactsCacheFn, gigFactsCurrentCacheFn, gigFactsReloadFn = origLoad, origCache, origCurrent, origReload
	})

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	setupSandbox(t, &testutil.GigStub{})
	cachePath, err := gigfacts.CachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cachePath, 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true})
	if err == nil || !strings.Contains(err.Error(), "gig facts cache") {
		t.Fatalf("error = %v, want the unwritable cache surfaced", err)
	}
	if !strings.Contains(err.Error(), cachePath) {
		t.Errorf("error %q must name the cache path %q", err.Error(), cachePath)
	}
}


// A non-TTY refusal guarantees no file is written — the seed cache included.
func TestAgentSetupNonTTYRefusalWritesNoCache(t *testing.T) {
	orig := gigFactsLoadFn
	gigFactsLoadFn = gigfacts.Load
	origReload := gigFactsReloadFn
	gigFactsReloadFn = gigfacts.Reload
	t.Cleanup(func() { gigFactsLoadFn, gigFactsReloadFn = orig, origReload })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	setupSandbox(t, &testutil.GigStub{})

	var out bytes.Buffer
	err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{})
	if err != errNonInteractiveConsent {
		t.Fatalf("error = %v, want errNonInteractiveConsent", err)
	}
	if _, cacheErr := gigfacts.ReadCache(); cacheErr == nil {
		t.Error("a refused run wrote the facts cache")
	}
}







// A seed that names the current gig but holds facts gig no longer reports (a
// hand-edited CLI definition) is refreshed by a consented rerun on current
// hooks.
func TestAgentSetupRefreshesASeedWithChangedFacts(t *testing.T) {
	origLoad, origReload, origCurrent := gigFactsLoadFn, gigFactsReloadFn, gigFactsCurrentCacheFn
	gigFactsLoadFn, gigFactsReloadFn, gigFactsCurrentCacheFn = gigfacts.Load, gigfacts.Reload, gigfacts.LoadCache
	t.Cleanup(func() { gigFactsLoadFn, gigFactsReloadFn, gigFactsCurrentCacheFn = origLoad, origReload, origCurrent })

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	home, _ := setupSandbox(t, &testutil.GigStub{})
	setupSandbox(t, &testutil.GigStub{
		EventsStatus: currentRelayStatus(selfpath.LauncherFor(home)),
		EventsInstall: testutil.GigResult(map[string]any{"by": "gig", "clis": []map[string]any{
			{"cli": "claude", "path": "/home/u/.claude/settings.json", "action": "unchanged"},
		}}),
	})
	t.Setenv("HOME", home)
	id, err := gigfacts.CurrentIdentity()
	if err != nil {
		t.Fatal(err)
	}
	stale := gigfacts.Facts{CLIs: []gigfacts.CLI{{Name: "claude", Events: gigfacts.Events{Payload: gigfacts.EventPayload{ChatField: "chat_id"}}}}}
	if err := gigfacts.WriteCache(stale, id); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runAgentSetup(newSinkWriters(&out, &out), strings.NewReader(""), false, consent{yes: true}); err != nil {
		t.Fatalf("runAgentSetup: %v", err)
	}
	cached, err := gigfacts.ReadCache()
	if err != nil || len(cached.CLIs) != 7 {
		t.Fatalf("seed after the rerun = %d CLIs, %v; want gig's current facts", len(cached.CLIs), err)
	}
}







// A failed live read of gig's facts counts as a stale seed, so a consented run
// refreshes and reports the outcome instead of silently passing.
func TestFactsCacheStaleWhenGigCannotBeRead(t *testing.T) {
	origRead := gigFactsReadFn
	gigFactsReadFn = func(context.Context) (gigfacts.Facts, error) { return gigfacts.Facts{}, errors.New("gig clis failed") }
	t.Cleanup(func() { gigFactsReadFn = origRead })
	if !factsCacheStale() {
		t.Error("an unreadable gig must count as a stale seed")
	}
}


