package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/daemon/autostart"
	"grid/internal/gigfacts"
	"grid/internal/hop"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/tmux"
)

func stubDoctorInfraForGmuxTest(t *testing.T) {
	t.Helper()
	origGigHook := gigHooksFn
	origGigVer := gigVersionFn
	origEvents := eventsStatusFn
	origAutostart := autostartStatusFn
	origSupervise := superviseStatusFn
	origHTTP := doctorHTTPGet
	origHop := hopListFn
	origTS := tailscaleDoctorStatusFn
	origTSSettings := tailscaleDoctorSettingsFn

	gigHooksFn = func(context.Context) ([]riff.GigHook, error) { return nil, riff.ErrGigMissing }
	gigVersionFn = func(context.Context) (string, error) { return "v0.7.0", nil }
	eventsStatusFn = func(context.Context) (gigfacts.HooksStatusResult, error) {
		return gigfacts.HooksStatusResult{}, nil
	}
	autostartStatusFn = func(context.Context) (autostart.Status, error) {
		return autostart.Status{}, nil
	}
	superviseStatusFn = func(context.Context) (autostart.SuperviseStatus, error) {
		return autostart.SuperviseStatus{}, nil
	}
	doctorHTTPGet = func(string) (int, string, error) { return 0, "", errors.New("refused") }
	hopListFn = func(context.Context) (hop.ListResult, error) {
		return hop.ListResult{Status: hop.StatusMissing}, nil
	}
	tailscaleDoctorStatusFn = func(context.Context) (*tailnet.Status, error) { return nil, errors.New("off") }
	tailscaleDoctorSettingsFn = func() settings.Settings { return settings.Settings{} }

	t.Cleanup(func() {
		gigHooksFn = origGigHook
		gigVersionFn = origGigVer
		eventsStatusFn = origEvents
		autostartStatusFn = origAutostart
		superviseStatusFn = origSupervise
		doctorHTTPGet = origHTTP
		hopListFn = origHop
		tailscaleDoctorStatusFn = origTS
		tailscaleDoctorSettingsFn = origTSSettings
	})
}

func TestGridDoctorGmuxdPrimaryAndTmuxOptional(t *testing.T) {
	isolateDoctorHome(t)
	stubDoctorInfraForGmuxTest(t)

	origLookPath := gmuxdLookPathFn
	origVersion := gmuxdVersionFn
	origMuxDir := gmuxdMuxDirFn
	origGridDir := gridStoreDirFn
	origFindTmux := tmuxRealFindFn
	origTmuxVer := tmuxVersionProbe
	origDriftList := tmuxServerList
	origEphemeral := ephemeralServersList
	origLegacy := legacyOptionsScan
	origConf := tmuxConfigClassify
	origUserOwned := tmuxUserOwnedPath
	origDaemonEnv := daemonGlobalEnv
	t.Cleanup(func() {
		gmuxdLookPathFn = origLookPath
		gmuxdVersionFn = origVersion
		gmuxdMuxDirFn = origMuxDir
		gridStoreDirFn = origGridDir
		tmuxRealFindFn = origFindTmux
		tmuxVersionProbe = origTmuxVer
		tmuxServerList = origDriftList
		ephemeralServersList = origEphemeral
		legacyOptionsScan = origLegacy
		tmuxConfigClassify = origConf
		tmuxUserOwnedPath = origUserOwned
		daemonGlobalEnv = origDaemonEnv
	})

	t.Run("passes when gmuxd present and tmux absent", func(t *testing.T) {
		muxDir := filepath.Join(t.TempDir(), "mux")
		wsDir := filepath.Join(muxDir, "ws_1")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "gmux.sock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		gridDir := filepath.Join(t.TempDir(), "grid")
		if err := os.MkdirAll(gridDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gridDir, "state.db"), []byte("sqlite"), 0o600); err != nil {
			t.Fatal(err)
		}

		gmuxdLookPathFn = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
		gmuxdVersionFn = func(context.Context, string) (string, error) { return "gmuxd version v0.1.3", nil }
		gmuxdMuxDirFn = func() (string, error) { return muxDir, nil }
		gridStoreDirFn = func() (string, error) { return gridDir, nil }
		tmuxRealFindFn = func(string, string) (string, error) { return "", errors.New("not found") }

		report := runDoctorChecks()
		if !report.OK {
			t.Fatalf("expected report.OK=true when gmuxd is present and tmux absent, checks=%+v", report.Checks)
		}
		if len(report.Checks) < 2 || report.Checks[0].Name != "gmuxd" {
			t.Fatalf("expected gmuxd as first check, got %+v", report.Checks)
		}
		gm := report.Checks[0]
		if !gm.OK || !strings.Contains(gm.Note, "primary") || !strings.Contains(gm.Note, "1 active workspace daemon(s)") || !strings.Contains(gm.Note, "store ok") {
			t.Errorf("gmuxd check = %+v", gm)
		}

		byName := map[string]doctorCheck{}
		for _, c := range report.Checks {
			byName[c.Name] = c
		}
		tmuxRow := byName["tmux"]
		if !tmuxRow.OK || !strings.Contains(tmuxRow.Note, "optional") {
			t.Errorf("tmux row = %+v, want OK=true with optional note", tmuxRow)
		}
		for _, secondary := range []string{"tmux guard", "ephemeral servers", "legacy tmux options", "tmux config", "locale"} {
			if row, ok := byName[secondary]; !ok || !row.OK {
				t.Errorf("secondary row %q = %+v (present=%v), want OK=true", secondary, row, ok)
			}
		}
	})

	t.Run("passes with optional note when both gmuxd and tmux are present", func(t *testing.T) {
		gmuxdLookPathFn = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
		gmuxdVersionFn = func(context.Context, string) (string, error) { return "gmuxd version v0.1.3", nil }
		gmuxdMuxDirFn = func() (string, error) { return filepath.Join(t.TempDir(), "nonexistent-mux"), nil }
		gridStoreDirFn = func() (string, error) { return filepath.Join(t.TempDir(), "nonexistent-grid"), nil }
		tmuxRealFindFn = func(string, string) (string, error) { return "/usr/bin/tmux", nil }
		tmuxVersionProbe = func(context.Context) (tmux.Version, bool) {
			return tmux.Version{Major: 3, Minor: 8, Raw: "3.8a-hk4"}, true
		}
		tmuxServerList = func(context.Context) ([]string, error) { return nil, nil }
		ephemeralServersList = func(context.Context) ([]string, error) { return nil, nil }
		legacyOptionsScan = func(context.Context) ([]legacyOptionsScanResult, error) { return nil, nil }
		tmuxUserOwnedPath = func() bool { return false }
		tmuxConfigClassify = func(string) (tmux.ConfState, error) { return tmux.ConfManagedCurrent, nil }
		daemonGlobalEnv = func(context.Context) (map[string]string, error) { return nil, nil }

		report := runDoctorChecks()
		if !report.OK {
			t.Fatalf("expected report.OK=true, checks=%+v", report.Checks)
		}
		if report.Checks[0].Name != "gmuxd" {
			t.Fatalf("expected gmuxd first, got %q", report.Checks[0].Name)
		}
		if report.Checks[1].Name != "tmux" || !report.Checks[1].OK || !strings.Contains(report.Checks[1].Note, "optional") {
			t.Errorf("tmux row = %+v, want OK=true with optional note", report.Checks[1])
		}
	})

	t.Run("missing MuxDir reports zero active daemons cleanly", func(t *testing.T) {
		gmuxdLookPathFn = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
		gmuxdVersionFn = func(context.Context, string) (string, error) { return "gmuxd version v0.1.3", nil }
		gmuxdMuxDirFn = func() (string, error) { return filepath.Join(t.TempDir(), "nonexistent-mux"), nil }
		gridStoreDirFn = func() (string, error) { return filepath.Join(t.TempDir(), "nonexistent-grid"), nil }
		tmuxRealFindFn = func(string, string) (string, error) { return "", errors.New("not found") }

		c := gmuxdCheck()
		if !c.OK || !strings.Contains(c.Note, "0 active workspace daemon(s)") || !strings.Contains(c.Note, "store uninitialized") {
			t.Errorf("gmuxd check = %+v", c)
		}
	})

	t.Run("fails when gmuxd missing", func(t *testing.T) {
		gmuxdLookPathFn = func(string) (string, error) { return "", exec.ErrNotFound }
		tmuxRealFindFn = func(string, string) (string, error) { return "", errors.New("not found") }

		report := runDoctorChecks()
		if report.OK {
			t.Fatalf("expected report.OK=false when gmuxd missing")
		}
		gm := report.Checks[0]
		if gm.Name != "gmuxd" || gm.OK || !strings.Contains(gm.Hint, "shllai/gmux") {
			t.Errorf("gmuxd fail row = %+v, want OK=false with shllai/gmux hint", gm)
		}
	})

	t.Run("fails when gmuxd version probe fails", func(t *testing.T) {
		gmuxdLookPathFn = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
		gmuxdVersionFn = func(context.Context, string) (string, error) { return "", errors.New("exit status 1") }
		tmuxRealFindFn = func(string, string) (string, error) { return "", errors.New("not found") }

		report := runDoctorChecks()
		if report.OK {
			t.Fatalf("expected report.OK=false when gmuxd --version fails")
		}
		gm := report.Checks[0]
		if gm.Name != "gmuxd" || gm.OK || !strings.Contains(gm.Hint, "shllai/gmux") {
			t.Errorf("gmuxd fail row = %+v, want OK=false with shllai/gmux hint", gm)
		}
	})

	t.Run("warns on dead gmuxd.pid as engine_lost", func(t *testing.T) {
		muxDir := filepath.Join(t.TempDir(), "mux")
		wsDir := filepath.Join(muxDir, "ws_lost")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "gmuxd.pid"), []byte("99999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gmuxdLookPathFn = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
		gmuxdVersionFn = func(context.Context, string) (string, error) { return "gmuxd version v0.1.3", nil }
		gmuxdMuxDirFn = func() (string, error) { return muxDir, nil }
		gridStoreDirFn = func() (string, error) { return filepath.Join(t.TempDir(), "grid"), nil }

		c := gmuxdCheck()
		if !c.OK || !c.Warn || !strings.Contains(c.Note, "1 engine_lost") {
			t.Errorf("gmuxd check with dead pid = %+v, want OK=true Warn=true with engine_lost", c)
		}
	})

	t.Run("warns on stale unix gmux.sock without gmuxd.pid as engine_lost", func(t *testing.T) {
		muxBase, err := os.MkdirTemp("", "doc-stale-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(muxBase) })
		wsDir := filepath.Join(muxBase, "ws_stale")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sockPath := filepath.Join(wsDir, "gmux.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		ln.(*net.UnixListener).SetUnlinkOnClose(false)
		_ = ln.Close()

		gmuxdLookPathFn = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
		gmuxdVersionFn = func(context.Context, string) (string, error) { return "gmuxd version v0.1.3", nil }
		gmuxdMuxDirFn = func() (string, error) { return muxBase, nil }
		gridStoreDirFn = func() (string, error) { return filepath.Join(t.TempDir(), "grid"), nil }

		c := gmuxdCheck()
		if !c.OK || !c.Warn || !strings.Contains(c.Note, "1 engine_lost") {
			t.Errorf("gmuxd check with stale unix socket = %+v, want OK=true Warn=true with engine_lost", c)
		}
	})
}

func TestDoctorGriddSupervisionRow(t *testing.T) {
	yes, no := true, false

	off := superviseCheck(func(context.Context) (autostart.SuperviseStatus, error) {
		return autostart.SuperviseStatus{}, nil
	}, nil)
	if !off.OK || off.Warn || strings.Contains(strings.ToLower(off.Note), "opt-in") || !strings.Contains(off.Note, "grid daemon supervise on --now") {
		t.Errorf("off row = %+v", off)
	}

	healthy := superviseCheck(func(context.Context) (autostart.SuperviseStatus, error) {
		return autostart.SuperviseStatus{
			Platform: "linux", Registered: true, Enabled: true, Active: autostart.SuperviseActiveRunning, StartsAt: autostart.StartsAtBoot, Linger: &yes,
		}, nil
	}, nil)
	if !healthy.OK || healthy.Warn || healthy.Note != "running (boot)" {
		t.Errorf("healthy row = %+v", healthy)
	}

	warnMuxDir := filepath.Join(t.TempDir(), "mux")
	if err := os.MkdirAll(filepath.Join(warnMuxDir, "ws_1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(warnMuxDir, "ws_1", "gmux.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	code := 1
	warned := superviseCheck(func(context.Context) (autostart.SuperviseStatus, error) {
		return autostart.SuperviseStatus{
			Platform: "linux", Registered: true, Enabled: true, Active: autostart.SuperviseActiveFailed,
			StartsAt: autostart.StartsAtLogin, Linger: &no, Stale: true, RestartCount: 3, LastExitCode: &code, LastResult: "exit-code",
		}, nil
	}, func() (string, error) { return warnMuxDir, nil })
	if !warned.OK || !warned.Warn {
		t.Fatalf("warned row = %+v, want OK=true Warn=true", warned)
	}
	for _, want := range []string{"registration stale", "lingering off", "3 restart(s)", "last exit 1", "1 gmuxd engine(s) live"} {
		if !strings.Contains(warned.Note, want) {
			t.Errorf("warned note missing %q: %q", want, warned.Note)
		}
	}
}

func TestDoctorGriddSupervisionRow_UnusableStoreReadsAsFailed(t *testing.T) {
	gridDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(gridDir, "state.db"), []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	muxDir := filepath.Join(t.TempDir(), "mux")
	if err := os.MkdirAll(filepath.Join(muxDir, "ws_1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(muxDir, "ws_1", "gmux.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	origGridDir := gridStoreDirFn
	gridStoreDirFn = func() (string, error) { return gridDir, nil }
	t.Cleanup(func() { gridStoreDirFn = origGridDir })
	exit0 := 0
	withFakeSupervisor(t, &fakeSupervisor{status: autostart.SuperviseStatus{
		Platform: "darwin", Registered: true, Enabled: true, Active: autostart.SuperviseActiveStopped, StartsAt: autostart.StartsAtLogin, LastExitCode: &exit0,
	}})

	row := superviseCheck(defaultSuperviseStatus, func() (string, error) { return muxDir, nil })
	if !row.OK || !row.Warn || !strings.HasPrefix(row.Note, "failed (login only)") {
		t.Errorf("row = %+v, want a failed warning", row)
	}
	if !strings.Contains(row.Note, "grid daemon supervise diagnose") || strings.Contains(row.Note, "supervise start") {
		t.Errorf("row must not suggest a start that cannot work: %q", row.Note)
	}
}
