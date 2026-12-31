package gridstore

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestMuxManager_AutoModeWithOverriddenXDGStateHomeSelectsDirect(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			realHome := "/home/realuser"
			xdgOverride := t.TempDir()
			muxDir := filepath.Join(xdgOverride, "grid", "mux")

			m := NewMuxManager(muxDir, "/usr/bin/gmuxd")
			m.SetSpawnMode(MuxSpawnAuto)
			m.sys = muxOSSys{
				goos: goos,
				uid:  func() int { return 1000 },
				getenv: func(k string) string {
					switch k {
					case "HOME":
						return realHome
					case "XDG_STATE_HOME":
						return xdgOverride
					}
					return ""
				},
				accountHome: func() (string, error) { return realHome, nil },
				// Simulate defaultMux returning the same overridden muxDir as apphome.MuxDir()
				// does when XDG_STATE_HOME is set in-process.
				defaultMux: func() (string, error) { return muxDir, nil },
				stateDir:   func() (string, error) { return filepath.Join(xdgOverride, "grid"), nil },
				isDir:      func(string) bool { return true },
				lookPath:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
				run: func(_ context.Context, _ time.Duration, name string, args ...string) ([]byte, int, error) {
					t.Fatalf("overridden XDG_STATE_HOME must select MuxSpawnDirect without calling %s %v", name, args)
					return nil, 1, nil
				},
				startDirect: func(_ string, _ []string, _ string) (int, error) {
					startMockHMXPServer(t, filepath.Join(muxDir, "gmux.sock"))
					return 424242, nil
				},
				now: time.Now,
			}

			mode, err := m.resolveEffectiveMode(context.Background())
			if err != nil {
				t.Fatalf("resolveEffectiveMode: %v", err)
			}
			if mode != MuxSpawnDirect {
				t.Fatalf("resolveEffectiveMode = %q, want %q", mode, MuxSpawnDirect)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := m.EnsureRunning(ctx)
			if err != nil {
				t.Fatalf("EnsureRunning: %v", err)
			}
			_ = c.Close()

			meta, err := ReadMuxMeta(muxDir)
			if err != nil {
				t.Fatalf("ReadMuxMeta: %v", err)
			}
			if meta.SpawnMode != MuxSpawnDirect || meta.PID != 424242 {
				t.Fatalf("meta = %+v, want direct PID 424242", meta)
			}
		})
	}
}
