package gridstore

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/gmux"
)

func startMockHMXPServer(t *testing.T, sockPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen mock HMXP %s: %v", sockPath, err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveMockHMXPConn(conn)
		}
	}()
}

func serveMockHMXPConn(conn net.Conn) {
	defer conn.Close()
	for {
		fr, err := gmux.ReadFrame(conn, gmux.MaxFramePayloadLen)
		if err != nil {
			return
		}
		op, err := gmux.DecodeOpcode(fr.Header.Opcode)
		if err != nil {
			return
		}
		msg, err := gmux.DecodeMessage(op, fr.Payload)
		if err != nil {
			return
		}
		var resp gmux.Message
		switch m := msg.(type) {
		case gmux.HelloMsg:
			resp = gmux.WelcomeMsg{
				NegotiatedVersion:      gmux.ProtocolVersionV1,
				ServerCapabilities:     gmux.CapAllV1,
				NegotiatedCapabilities: m.Capabilities & gmux.CapAllV1,
				MaxFramePayloadLen:     gmux.DefaultMaxFramePayloadLen,
				MaxPasteLen:            gmux.MaxPasteLen,
				ServerName:             "mock-gmuxd",
				ServerInstanceID:       1,
			}
		case gmux.PingMsg:
			resp = gmux.PongMsg{Nonce: m.Nonce, TimestampUs: m.TimestampUs}
		default:
			return
		}
		payload, err := resp.EncodePayload()
		if err != nil {
			return
		}
		outFr, err := gmux.NewUnfragmentedFrame(uint16(resp.Opcode()), fr.Header.RequestID, payload)
		if err != nil {
			return
		}
		raw, err := outFr.EncodeToBytes()
		if err != nil {
			return
		}
		if _, err := conn.Write(raw); err != nil {
			return
		}
	}
}

func TestMuxSpawnMode_Enum(t *testing.T) {
	for _, m := range []MuxSpawnMode{MuxSpawnAuto, MuxSpawnSystemd, MuxSpawnLaunchd, MuxSpawnDirect} {
		parsed, err := ParseMuxSpawnMode(m.String())
		if err != nil {
			t.Fatalf("ParseMuxSpawnMode(%q): %v", m.String(), err)
		}
		if parsed != m {
			t.Errorf("ParseMuxSpawnMode(%q) = %q, want %q", m.String(), parsed, m)
		}
	}
	if _, err := ParseMuxSpawnMode("invalid"); err == nil {
		t.Fatal("ParseMuxSpawnMode(invalid) succeeded, want error")
	}
}

func TestSystemdAndLaunchdMuxNames_Validation(t *testing.T) {
	u, err := SystemdMuxUnitName("ws_01JXYZ")
	if err != nil || u != "grid-mux-ws_01JXYZ.service" {
		t.Fatalf("SystemdMuxUnitName = (%q, %v)", u, err)
	}
	l, err := LaunchdMuxLabel("ws_01JXYZ")
	if err != nil || l != "ai.shll.grid.mux.ws_01JXYZ" {
		t.Fatalf("LaunchdMuxLabel = (%q, %v)", l, err)
	}
	for _, bad := range []string{"", "../evil", "a/b", "bad\nid", "bad space"} {
		if _, err := SystemdMuxUnitName(bad); err == nil {
			t.Errorf("SystemdMuxUnitName(%q) unexpectedly succeeded", bad)
		}
		if _, err := LaunchdMuxLabel(bad); err == nil {
			t.Errorf("LaunchdMuxLabel(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestMuxManager_SystemdMode_SpawnAndStop(t *testing.T) {
	stateRoot, err := os.MkdirTemp("", "gs-sysd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateRoot) })
	muxDir := filepath.Join(stateRoot, "mux")
	binPath := filepath.Join(stateRoot, "gmuxd")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	muxID := "ws_01JTESTSYSD"
	m := NewMuxManager(muxDir, binPath)
	m.SetSpawnMode(MuxSpawnSystemd)
	m.sys = muxOSSys{
		goos:     "linux",
		uid:      func() int { return 1000 },
		getenv:   func(string) string { return "" },
		environ:  func() []string { return []string{"PATH=/usr/bin", "HOME=/home/u", "INVOCATION_ID=leak", "TMUX=/tmp/x,1,0"} },
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		isDir:    func(p string) bool { return p == "/run/systemd/system" },
		accountHome: func() (string, error) {
			return "/home/u", nil
		},
		defaultMux: func() (string, error) { return muxDir, nil },
		stateDir:   func() (string, error) { return stateRoot, nil },
		now:        func() time.Time { return time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC) },
		run: func(_ context.Context, _ time.Duration, name string, args ...string) ([]byte, int, error) {
			calls = append(calls, append([]string{name}, args...))
			if name == "systemd-run" {
				startMockHMXPServer(t, filepath.Join(muxDir, muxID, "gmux.sock"))
			}
			if name == "systemctl" && len(args) >= 3 && args[1] == "show" {
				return []byte("987654\n"), 0, nil
			}
			return nil, 0, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := m.EnsureRunning(ctx, muxID, true)
	if err != nil {
		t.Fatalf("EnsureRunning(systemd): %v", err)
	}
	_ = c.Close()

	// Verify systemd-run args, stripped env, and sidecar files.
	var runCall []string
	for _, call := range calls {
		if call[0] == "systemd-run" {
			runCall = call
			break
		}
	}
	if len(runCall) == 0 {
		t.Fatalf("systemd-run was not invoked; calls=%v", calls)
	}
	joined := strings.Join(runCall, " ")
	for _, want := range []string{
		"--user", "--no-block",
		"--unit=grid-mux-" + muxID + ".service",
		"--property=KillMode=process",
		"--property=CollectMode=inactive-or-failed",
		"--property=StandardOutput=append:" + filepath.Join(muxDir, muxID, "gmuxd.log"),
		"--setenv=HOME=/home/u",
		"--setenv=PATH=/usr/bin",
		"-- " + binPath + " --state-dir " + filepath.Join(muxDir, muxID) + " --shards 2 --no-manifest",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("systemd-run missing %q in:\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{"INVOCATION_ID", "TMUX="} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("systemd-run leaked stripped env %q in:\n%s", forbidden, joined)
		}
	}

	pid, err := ReadMuxPID(filepath.Join(muxDir, muxID))
	if err != nil || pid != 987654 {
		t.Errorf("ReadMuxPID = (%d, %v), want (987654, nil)", pid, err)
	}
	meta, err := ReadMuxMeta(filepath.Join(muxDir, muxID))
	if err != nil {
		t.Fatalf("ReadMuxMeta: %v", err)
	}
	if meta.SpawnMode != MuxSpawnSystemd || meta.Unit != "grid-mux-"+muxID+".service" || meta.PID != 987654 || meta.MuxID != muxID {
		t.Errorf("meta = %+v", meta)
	}

	calls = nil
	if err := m.Stop(muxID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	var stopped bool
	for _, call := range calls {
		if call[0] == "systemctl" && strings.Contains(strings.Join(call, " "), "stop grid-mux-"+muxID+".service") {
			stopped = true
		}
	}
	if !stopped {
		t.Errorf("Stop did not invoke systemctl --user stop; calls=%v", calls)
	}
	if _, err := os.Stat(filepath.Join(muxDir, muxID, muxMetaFilename)); !os.IsNotExist(err) {
		t.Errorf("gmuxd.meta.json still present after Stop: %v", err)
	}
}

func TestMuxManager_LaunchdMode_SpawnAndStop(t *testing.T) {
	stateRoot, err := os.MkdirTemp("", "gs-lchd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateRoot) })
	muxDir := filepath.Join(stateRoot, "mux")
	binPath := filepath.Join(stateRoot, "gmuxd")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeHome := t.TempDir()

	var calls [][]string
	muxID := "ws_01JTESTLCHD"
	label := "ai.shll.grid.mux." + muxID
	m := NewMuxManager(muxDir, binPath)
	m.SetSpawnMode(MuxSpawnLaunchd)
	m.sys = muxOSSys{
		goos: "darwin",
		uid:  func() int { return 501 },
		getenv: func(k string) string {
			switch k {
			case "HOME":
				return fakeHome
			case "PATH":
				return "/opt/homebrew/bin:/usr/bin"
			case "XDG_STATE_HOME":
				return stateRoot
			case "XPC_SERVICE_NAME":
				return "should-be-stripped"
			}
			return ""
		},
		environ:     func() []string { return nil },
		lookPath:    func(name string) (string, error) { return "/bin/" + name, nil },
		isDir:       func(string) bool { return false },
		accountHome: func() (string, error) { return fakeHome, nil },
		defaultMux:  func() (string, error) { return muxDir, nil },
		stateDir:    func() (string, error) { return stateRoot, nil },
		now:         func() time.Time { return time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC) },
		run: func(_ context.Context, _ time.Duration, name string, args ...string) ([]byte, int, error) {
			calls = append(calls, append([]string{name}, args...))
			if name == "launchctl" && len(args) >= 1 && args[0] == "bootstrap" {
				startMockHMXPServer(t, filepath.Join(muxDir, muxID, "gmux.sock"))
				return nil, 0, nil
			}
			if name == "launchctl" && len(args) >= 1 && args[0] == "bootout" {
				return nil, 0, nil
			}
			if name == "launchctl" && len(args) >= 2 && args[0] == "print" && args[1] == "gui/501/"+label {
				return []byte("gui/501/" + label + " = {\n\tstate = running\n\tpid = 445566\n}\n"), 0, nil
			}
			if name == "launchctl" && len(args) >= 2 && args[0] == "print" && args[1] == "gui/501" {
				return []byte("gui/501 = {\n}\n"), 0, nil
			}
			return nil, 1, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := m.EnsureRunning(ctx, muxID, false)
	if err != nil {
		t.Fatalf("EnsureRunning(launchd): %v", err)
	}
	_ = c.Close()

	// Plist must live under <state>/launchd/mux/, NEVER ~/Library/LaunchAgents.
	plistPath := filepath.Join(stateRoot, "launchd", "mux", label+".plist")
	plistBytes, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("expected plist at %s: %v", plistPath, err)
	}
	if _, err := os.Stat(filepath.Join(fakeHome, "Library", "LaunchAgents")); !os.IsNotExist(err) {
		t.Fatalf("LaunchAgents must never be touched for mux engines")
	}
	plistStr := string(plistBytes)
	for _, want := range []string{
		muxManagedMarker,
		"<string>" + label + "</string>",
		"<key>RunAtLoad</key>\n  <true/>",
		"<key>KeepAlive</key>\n  <false/>",
		"<key>AbandonProcessGroup</key>\n  <true/>",
		"<key>PATH</key>\n    <string>/opt/homebrew/bin:/usr/bin</string>",
	} {
		if !strings.Contains(plistStr, want) {
			t.Errorf("launchd mux plist missing %q:\n%s", want, plistStr)
		}
	}
	if strings.Contains(plistStr, "XPC_SERVICE_NAME") {
		t.Errorf("launchd mux plist leaked XPC_SERVICE_NAME:\n%s", plistStr)
	}

	meta, err := ReadMuxMeta(filepath.Join(muxDir, muxID))
	if err != nil {
		t.Fatalf("ReadMuxMeta: %v", err)
	}
	if meta.SpawnMode != MuxSpawnLaunchd || meta.Unit != label || meta.PID != 445566 {
		t.Errorf("meta = %+v", meta)
	}

	calls = nil
	if err := m.Stop(muxID); err != nil {
		t.Fatalf("Stop(launchd): %v", err)
	}
	var bootedOut bool
	for _, call := range calls {
		if call[0] == "launchctl" && len(call) >= 2 && call[1] == "bootout" && call[2] == "gui/501/"+label {
			bootedOut = true
		}
	}
	if !bootedOut {
		t.Errorf("Stop did not bootout launchd mux job; calls=%v", calls)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Errorf("transient plist %s was not removed on Stop", plistPath)
	}
}

func TestMuxManager_AutoModeFallbacksAndDirectSidecar(t *testing.T) {
	t.Run("auto mode falls back to direct in isolated test rig", func(t *testing.T) {
		stateRoot := t.TempDir()
		muxDir := filepath.Join(stateRoot, "mux")
		m := NewMuxManager(muxDir, "/usr/bin/gmuxd")
		m.SetSpawnMode(MuxSpawnAuto)
		m.sys = muxOSSys{
			goos:        "linux",
			getenv:      func(k string) string { if k == "HOME" { return stateRoot }; return "" },
			accountHome: func() (string, error) { return "/home/realuser", nil },
			defaultMux:  func() (string, error) { return "/home/realuser/.local/state/grid/mux", nil },
			isDir:       func(string) bool { return true },
			lookPath:    func(string) (string, error) { return "/usr/bin/systemctl", nil },
			run: func(_ context.Context, _ time.Duration, name string, args ...string) ([]byte, int, error) {
				t.Fatalf("isolated test rig must not call OS service manager: %s %v", name, args)
				return nil, 1, nil
			},
			startDirect: func(bin string, argv []string, logPath string) (int, error) {
				startMockHMXPServer(t, filepath.Join(muxDir, "ws_iso", "gmux.sock"))
				return 112233, nil
			},
			now: time.Now,
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := m.EnsureRunning(ctx, "ws_iso", false)
		if err != nil {
			t.Fatalf("EnsureRunning: %v", err)
		}
		_ = c.Close()

		meta, err := ReadMuxMeta(filepath.Join(muxDir, "ws_iso"))
		if err != nil {
			t.Fatalf("ReadMuxMeta: %v", err)
		}
		if meta.SpawnMode != MuxSpawnDirect || meta.PID != 112233 {
			t.Errorf("meta = %+v, want direct PID 112233", meta)
		}
	})

	t.Run("auto mode falls back to direct when systemd manager unreachable", func(t *testing.T) {
		stateRoot := t.TempDir()
		muxDir := filepath.Join(stateRoot, "mux")
		m := NewMuxManager(muxDir, "/usr/bin/gmuxd")
		m.SetSpawnMode(MuxSpawnAuto)
		m.sys = muxOSSys{
			goos:        "linux",
			getenv:      func(k string) string { if k == "HOME" { return "/home/u" }; return "" },
			accountHome: func() (string, error) { return "/home/u", nil },
			defaultMux:  func() (string, error) { return muxDir, nil },
			isDir:       func(string) bool { return false }, // no /run/systemd/system (container)
			lookPath:    func(string) (string, error) { return "", exec.ErrNotFound },
			startDirect: func(bin string, argv []string, logPath string) (int, error) {
				startMockHMXPServer(t, filepath.Join(muxDir, "ws_nod", "gmux.sock"))
				return 334455, nil
			},
			now: time.Now,
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := m.EnsureRunning(ctx, "ws_nod", false)
		if err != nil {
			t.Fatalf("EnsureRunning: %v", err)
		}
		_ = c.Close()

		meta, err := ReadMuxMeta(filepath.Join(muxDir, "ws_nod"))
		if err != nil {
			t.Fatalf("ReadMuxMeta: %v", err)
		}
		if meta.SpawnMode != MuxSpawnDirect || meta.PID != 334455 {
			t.Errorf("meta = %+v, want direct PID 334455", meta)
		}
	})

	t.Run("GRID_MUX_SPAWN_MODE invalid value errors", func(t *testing.T) {
		m := NewMuxManager(t.TempDir(), "/usr/bin/gmuxd")
		m.sys.getenv = func(k string) string {
			if k == MuxSpawnModeEnv {
				return "bogus"
			}
			return ""
		}
		if _, err := m.resolveEffectiveMode(context.Background()); err == nil {
			t.Fatal("expected invalid GRID_MUX_SPAWN_MODE to error")
		}
	})
}

func TestMuxManager_Stop_RejectsTamperedMetaUnit(t *testing.T) {
	muxID := "ws_01JTAMPER"
	for _, tc := range []struct {
		name string
		mode MuxSpawnMode
		unit string
	}{
		{name: "systemd flag injection", mode: MuxSpawnSystemd, unit: "--all"},
		{name: "systemd foreign unit", mode: MuxSpawnSystemd, unit: "gridd.service"},
		{name: "launchd path traversal", mode: MuxSpawnLaunchd, unit: "../../escape"},
		{name: "launchd foreign label", mode: MuxSpawnLaunchd, unit: "ai.shll.grid.gridd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateRoot := t.TempDir()
			muxDir := filepath.Join(stateRoot, "mux")
			stateDir := filepath.Join(muxDir, muxID)
			if err := os.MkdirAll(stateDir, 0o755); err != nil {
				t.Fatal(err)
			}
			// Create a sentinel file that a path-traversal plist removal would hit if unvalidated.
			escapeTarget := filepath.Join(stateRoot, "escape.plist")
			if err := os.WriteFile(escapeTarget, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			writeMuxPIDAndMeta(stateDir, MuxMeta{
				MuxID:     muxID,
				SpawnMode: tc.mode,
				Unit:      tc.unit,
			})

			m := NewMuxManager(muxDir, "")
			m.sys.uid = func() int { return 501 }
			m.sys.run = func(_ context.Context, _ time.Duration, name string, args ...string) ([]byte, int, error) {
				t.Fatalf("tampered meta.Unit %q must not invoke %s %v", tc.unit, name, args)
				return nil, 1, nil
			}
			if err := m.Stop(muxID); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if _, err := os.Stat(escapeTarget); err != nil {
				t.Fatalf("sentinel file %s must remain untouched: %v", escapeTarget, err)
			}
		})
	}
}
