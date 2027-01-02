package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"grid/internal/daemon/autostart"
	"grid/internal/gigfacts"
)

type fakeLegacyAutostart struct {
	st      autostart.Status
	offCnt  int
	onCnt   int
	offErr  error
	statErr error
}

func (f *fakeLegacyAutostart) On(_ context.Context, _ autostart.OnOptions) (autostart.Result, error) {
	f.onCnt++
	return autostart.Result{Name: f.st.Name, Path: f.st.Path, Changed: true}, nil
}

func (f *fakeLegacyAutostart) Off(_ context.Context) (autostart.Result, error) {
	f.offCnt++
	if f.offErr != nil {
		return autostart.Result{}, f.offErr
	}
	f.st.Registered = false
	f.st.Enabled = false
	return autostart.Result{Name: f.st.Name, Path: f.st.Path, Changed: true}, nil
}

func (f *fakeLegacyAutostart) Status(_ context.Context) (autostart.Status, error) {
	return f.st, f.statErr
}

type fakeMigrateSupervisor struct {
	st         autostart.SuperviseStatus
	installCnt int
}

func (f *fakeMigrateSupervisor) Install(_ context.Context, _ autostart.SuperviseInstallOptions) (autostart.SuperviseResult, error) {
	f.installCnt++
	f.st.Registered = true
	f.st.Enabled = true
	f.st.Stale = false
	return autostart.SuperviseResult{Name: f.st.Name, Path: f.st.Path, Changed: true}, nil
}
func (f *fakeMigrateSupervisor) Uninstall(context.Context, autostart.SuperviseUninstallOptions) (autostart.SuperviseResult, error) {
	return autostart.SuperviseResult{}, nil
}
func (f *fakeMigrateSupervisor) Start(context.Context) error   { return nil }
func (f *fakeMigrateSupervisor) Stop(context.Context) error    { return nil }
func (f *fakeMigrateSupervisor) Restart(context.Context) error { return nil }
func (f *fakeMigrateSupervisor) Status(context.Context) (autostart.SuperviseStatus, error) {
	return f.st, nil
}
func (f *fakeMigrateSupervisor) Logs(context.Context, int) (string, error) { return "", nil }

func TestMigrateInstalledIntegrations_IdempotentAndPreservesForeign(t *testing.T) {
	home := t.TempDir()
	hookBin := writeStub(t, filepath.Join(home, "bin"), "grid", "#!/bin/sh\nexit 0\n", 0o755)

	origHome := migrateUserHomeDirFn
	origGetenv := migrateGetenvFn
	origGOOS := autostartGOOS
	origLegacy := autostartBackendFn
	origSup := superviseBackendFn
	origStatus := migrateHooksStatusFn
	origSub := migrateHooksSubscribeFn
	t.Cleanup(func() {
		migrateUserHomeDirFn = origHome
		migrateGetenvFn = origGetenv
		autostartGOOS = origGOOS
		autostartBackendFn = origLegacy
		superviseBackendFn = origSup
		migrateHooksStatusFn = origStatus
		migrateHooksSubscribeFn = origSub
	})

	migrateUserHomeDirFn = func() (string, error) { return home, nil }
	migrateGetenvFn = func(string) string { return "" }
	autostartGOOS = "linux"

	// 1. Seed old Grid direct hook fixture in ~/.claude/settings.json alongside
	//    unrelated user settings and a separate HexoKit (`xk agent-hook`) entry.
	claudePath := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(claudePath), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeFixture := map[string]any{
		"theme": "dark",
		"hooks": map[string]any{
			"Stop": []any{
				map[string]any{
					"hooks": []any{
						map[string]any{"type": "command", "command": `"/old/bin/grid" agent-hook --agent claude idle`},
						map[string]any{"type": "command", "command": `"/usr/local/bin/xk" agent-hook --agent claude idle`},
						map[string]any{"type": "command", "command": `echo "user custom hook"`},
					},
				},
			},
		},
	}
	claudeBytes, _ := json.MarshalIndent(claudeFixture, "", "  ")
	if err := os.WriteFile(claudePath, claudeBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Seed gig relay subscribers: "grid" with old agent-hook argv + separate "hexokit" subscriber.
	subCalls := map[string][]string{}
	currentGridArgv := []string{"/old/grid", "agent-hook", "--gig-event"}
	migrateHooksStatusFn = func(context.Context) (gigfacts.HooksStatusResult, error) {
		return gigfacts.HooksStatusResult{
			Subscribers: []gigfacts.SubscriberStatusRow{
				{Tool: "grid", Argv: currentGridArgv, Runnable: true},
				{Tool: "hexokit", Argv: []string{"/usr/local/bin/xk", "agent-hook", "--gig-event"}, Runnable: true},
			},
		}, nil
	}
	migrateHooksSubscribeFn = func(_ context.Context, tool string, argv []string) (gigfacts.HooksSubscribeResult, error) {
		subCalls[tool] = append([]string(nil), argv...)
		if tool == "grid" {
			currentGridArgv = append([]string(nil), argv...)
		}
		return gigfacts.HooksSubscribeResult{By: tool, Argv: argv}, nil
	}

	// 3. Seed legacy Grid-managed autostart unit + separate HexoKit unit.
	systemdDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(systemdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyUnitPath := filepath.Join(systemdDir, "grid-daemon.service")
	if err := os.WriteFile(legacyUnitPath, []byte("# "+autostart.ManagedMarker+"\n[Unit]\nDescription=Grid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hexokitUnitPath := filepath.Join(systemdDir, "rk-daemon.service")
	hexokitUnitContent := "# " + autostart.ManagedMarker + "\n[Unit]\nDescription=HexoKit\n"
	if err := os.WriteFile(hexokitUnitPath, []byte(hexokitUnitContent), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyFake := &fakeLegacyAutostart{
		st: autostart.Status{
			Platform: "linux", Manager: "systemd", Name: "grid-daemon.service", Path: legacyUnitPath,
			Registered: true, Enabled: true, StartsAt: autostart.StartsAtBoot,
		},
	}
	supFake := &fakeMigrateSupervisor{
		st: autostart.SuperviseStatus{
			Platform: "linux", Manager: "systemd", Name: "gridd.service", Registered: false,
		},
	}
	autostartBackendFn = func() (autostart.Backend, error) { return legacyFake, nil }
	superviseBackendFn = func() (autostart.SupervisorBackend, error) { return supFake, nil }

	// 4. Seed old Grid browser shims (invoking `browse`), retired Grid tmux shim,
	//    user-owned symlink, and separate HexoKit shims.
	oldBrowserShim := strings.Replace(browserShimScript("/old/grid", browserMarker, false), `" present open "$@"`, `" browse "$@"`, 1)
	oldXdgShim := strings.Replace(browserShimScript("/old/grid", xdgOpenMarker, false), `" present open "$@"`, `" browse "$@"`, 1)
	writeStub(t, rkShimsDir(home), browserShimName, oldBrowserShim, 0o755)
	writeStub(t, rkShimsDir(home), xdgOpenName, oldXdgShim, 0o755)
	writeStub(t, rkShimsDir(home), "tmux", "#!/bin/sh\n# "+tmuxShimMarker+"\nexec \"/old/grid\" tmux-guard \"$@\"\n", 0o755)
	hexokitShim := writeStub(t, filepath.Join(home, ".local", "share", "rk", "shims"), "rk-browser", "#!/bin/sh\nexec /usr/local/bin/xk browse \"$@\"\n", 0o755)

	// 5. Seed old Grid shell blocks with $TMUX_PANE + unrelated user lines + HexoKit env.d drop-in.
	zshenvPath := filepath.Join(home, ".zshenv")
	zshenvBefore := "# user header\n" +
		guiDisplayBlockBegin + "\n" +
		`[ -n "$TMUX_PANE" ] && [ -z "${DISPLAY-}" ] && [ -x ` + guiPointerShellPath + ` ] && eval "$(` + guiPointerShellPath + ` gui env 2>/dev/null)"` + "\n" +
		guiDisplayBlockEnd + "\n" +
		"# >>> hexokit gui display >>>\n[ -n \"$TMUX_PANE\" ] && eval hexokit\n# <<< hexokit gui display <<<\n"
	if err := os.WriteFile(zshenvPath, []byte(zshenvBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	shllEnvDir := filepath.Join(home, ".local", "share", "shll", "env.d")
	if err := os.MkdirAll(shllEnvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gridDropIn := filepath.Join(shllEnvDir, "grid.sh")
	if err := os.WriteFile(gridDropIn, []byte("# Managed by grid (`grid agent setup`) — do not edit.\nexport BROWSER=grid-browser\n[ -n \"${TMUX_PANE-}\" ] && [ -z \"${DISPLAY-}\" ] && eval gui env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hexokitDropIn := filepath.Join(shllEnvDir, "hexokit.sh")
	hexokitDropInBefore := "# Managed by hexokit\nexport BROWSER=rk-browser\n"
	if err := os.WriteFile(hexokitDropIn, []byte(hexokitDropInBefore), 0o644); err != nil {
		t.Fatal(err)
	}

	// --- First migration pass ---
	var outBuf, errBuf bytes.Buffer
	rep := migrateInstalledIntegrations(t.Context(), newSinkWriters(&outBuf, &errBuf), hookBin)

	if !rep.HookSubscriberMigrated || len(rep.HookFilesMigrated) != 1 || !rep.AutostartMigrated ||
		len(rep.BrowserShimsMigrated) != 2 || !rep.TmuxShimRemoved || len(rep.ShellFilesMigrated) != 2 {
		t.Fatalf("unexpected first migration report: %+v\nstderr=%s", rep, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "restart running sessions") {
		t.Errorf("expected running-session refresh note in stderr, got: %q", errBuf.String())
	}

	// Verify ~/.claude/settings.json rewritten cleanly while preserving theme, xk, and user hook.
	claudeAfterBytes, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	var claudeDecoded struct {
		Theme string `json:"theme"`
		Hooks struct {
			Stop []struct {
				Hooks []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"Stop"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(claudeAfterBytes, &claudeDecoded); err != nil {
		t.Fatalf("unmarshal migrated claude settings: %v", err)
	}
	if claudeDecoded.Theme != "dark" || len(claudeDecoded.Hooks.Stop) != 1 || len(claudeDecoded.Hooks.Stop[0].Hooks) != 3 {
		t.Fatalf("unexpected claude settings shape: %+v", claudeDecoded)
	}
	cmds := []string{
		claudeDecoded.Hooks.Stop[0].Hooks[0].Command,
		claudeDecoded.Hooks.Stop[0].Hooks[1].Command,
		claudeDecoded.Hooks.Stop[0].Hooks[2].Command,
	}
	if cmds[0] != `"/old/bin/grid" agent hook --agent claude idle` {
		t.Errorf("grid hook = %q, want migrated agent hook", cmds[0])
	}
	if cmds[1] != `"/usr/local/bin/xk" agent-hook --agent claude idle` {
		t.Errorf("hexokit hook modified: %q", cmds[1])
	}
	if cmds[2] != `echo "user custom hook"` {
		t.Errorf("user hook modified: %q", cmds[2])
	}

	// Verify gig subscriber migrated for "grid" ONLY, never "hexokit".
	if !slices.Equal(subCalls["grid"], gigfacts.RelayHookArgv(hookBin)) {
		t.Errorf("grid subscriber = %v, want %v", subCalls["grid"], gigfacts.RelayHookArgv(hookBin))
	}
	if _, touchedHexokit := subCalls["hexokit"]; touchedHexokit {
		t.Errorf("migration touched separate hexokit subscriber")
	}

	// Verify autostart migrated to supervise, HexoKit systemd unit untouched.
	if legacyFake.offCnt != 1 || supFake.installCnt != 1 {
		t.Errorf("autostart migration counts: off=%d install=%d, want 1/1", legacyFake.offCnt, supFake.installCnt)
	}
	if got, _ := os.ReadFile(hexokitUnitPath); string(got) != hexokitUnitContent {
		t.Errorf("HexoKit systemd unit modified: %q", string(got))
	}

	// Verify browser shims migrated to `present open`, Grid tmux shim removed, HexoKit shim untouched.
	for _, name := range []string{browserShimName, xdgOpenName} {
		data, err := os.ReadFile(filepath.Join(rkShimsDir(home), name))
		if err != nil {
			t.Fatalf("read migrated shim %s: %v", name, err)
		}
		if !strings.Contains(string(data), `exec "`+hookBin+`" present open "$@"`) {
			t.Errorf("shim %s not migrated to present open:\n%s", name, string(data))
		}
	}
	if _, err := os.Stat(tmuxShimPath(home)); !os.IsNotExist(err) {
		t.Errorf("retired Grid tmux shim still exists: err=%v", err)
	}
	if got, _ := os.ReadFile(hexokitShim); !strings.Contains(string(got), "xk browse") {
		t.Errorf("HexoKit browser shim modified: %q", string(got))
	}

	// Verify shell blocks migrated to GMUX_TERMINAL_ID while preserving HexoKit & user lines.
	zshenvAfter, _ := os.ReadFile(zshenvPath)
	if !strings.Contains(string(zshenvAfter), "${GMUX_TERMINAL_ID-}") ||
		!strings.Contains(string(zshenvAfter), "# user header") ||
		!strings.Contains(string(zshenvAfter), "# >>> hexokit gui display >>>\n[ -n \"$TMUX_PANE\" ] && eval hexokit") {
		t.Errorf("unexpected migrated .zshenv:\n%s", string(zshenvAfter))
	}
	dropInAfter, _ := os.ReadFile(gridDropIn)
	if !strings.Contains(string(dropInAfter), "${GMUX_TERMINAL_ID-}") {
		t.Errorf("grid.sh not migrated:\n%s", string(dropInAfter))
	}
	if got, _ := os.ReadFile(hexokitDropIn); string(got) != hexokitDropInBefore {
		t.Errorf("hexokit.sh modified: %q", string(got))
	}

	// --- Second migration pass MUST be an idempotent no-op! ---
	outBuf.Reset()
	errBuf.Reset()
	rep2 := migrateInstalledIntegrations(t.Context(), newSinkWriters(&outBuf, &errBuf), hookBin)
	if rep2.HookSubscriberMigrated || len(rep2.HookFilesMigrated) != 0 || rep2.AutostartMigrated ||
		len(rep2.BrowserShimsMigrated) != 0 || rep2.TmuxShimRemoved || len(rep2.ShellFilesMigrated) != 0 {
		t.Fatalf("second migration pass was not idempotent: %+v\nstderr=%s", rep2, errBuf.String())
	}
	if legacyFake.offCnt != 1 || supFake.installCnt != 1 {
		t.Errorf("second pass mutated autostart/supervise: off=%d install=%d", legacyFake.offCnt, supFake.installCnt)
	}
}

func TestMigratePreservesUserOwnedFilesAndSymlinks(t *testing.T) {
	home := t.TempDir()
	hookBin := writeStub(t, filepath.Join(home, "bin"), "grid", "#!/bin/sh\nexit 0\n", 0o755)

	origHome := migrateUserHomeDirFn
	origLegacy := autostartBackendFn
	origStatus := migrateHooksStatusFn
	t.Cleanup(func() {
		migrateUserHomeDirFn = origHome
		autostartBackendFn = origLegacy
		migrateHooksStatusFn = origStatus
	})
	migrateUserHomeDirFn = func() (string, error) { return home, nil }
	migrateHooksStatusFn = func(context.Context) (gigfacts.HooksStatusResult, error) {
		return gigfacts.HooksStatusResult{}, nil
	}

	// User-owned systemd unit (lacks ManagedMarker) must never be disabled/removed.
	userUnit := filepath.Join(home, "grid-daemon.service")
	userUnitBody := "[Unit]\nDescription=Hand-written custom service\n"
	if err := os.WriteFile(userUnit, []byte(userUnitBody), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyFake := &fakeLegacyAutostart{
		st: autostart.Status{
			Platform: "linux", Manager: "systemd", Name: "grid-daemon.service", Path: userUnit,
			Registered: true, Enabled: true, StartsAt: autostart.StartsAtBoot,
		},
	}
	autostartBackendFn = func() (autostart.Backend, error) { return legacyFake, nil }

	// User-owned non-marked browser shim & symlink tmux shim must stay untouched.
	userBrowser := writeStub(t, rkShimsDir(home), browserShimName, "#!/bin/sh\n# my own browser wrapper\n", 0o755)
	symlinkTarget := writeStub(t, home, "my-tmux", "#!/bin/sh\n# "+tmuxShimMarker+"\n", 0o755)
	if err := os.Symlink(symlinkTarget, tmuxShimPath(home)); err != nil {
		t.Fatal(err)
	}

	var outBuf, errBuf bytes.Buffer
	rep := migrateInstalledIntegrations(t.Context(), newSinkWriters(&outBuf, &errBuf), hookBin)
	if rep.AutostartMigrated || len(rep.BrowserShimsMigrated) != 0 || rep.TmuxShimRemoved {
		t.Fatalf("migration modified user-owned files: %+v", rep)
	}
	if legacyFake.offCnt != 0 {
		t.Fatalf("user-owned unit had Off() called %d times", legacyFake.offCnt)
	}
	if got, _ := os.ReadFile(userBrowser); !strings.Contains(string(got), "my own browser wrapper") {
		t.Errorf("user-owned browser script modified: %q", string(got))
	}
	if fi, err := os.Lstat(tmuxShimPath(home)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("user-owned tmux symlink removed or replaced: fi=%v err=%v", fi, err)
	}
}
