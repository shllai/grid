package autostart

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridstore"
	"grid/internal/ports"
)

type stubDiagSupervisor struct {
	status SuperviseStatus
	logs   string
}

func (s *stubDiagSupervisor) Install(context.Context, SuperviseInstallOptions) (SuperviseResult, error) {
	return SuperviseResult{}, nil
}
func (s *stubDiagSupervisor) Uninstall(context.Context, SuperviseUninstallOptions) (SuperviseResult, error) {
	return SuperviseResult{}, nil
}
func (s *stubDiagSupervisor) Start(context.Context) error   { return nil }
func (s *stubDiagSupervisor) Stop(context.Context) error    { return nil }
func (s *stubDiagSupervisor) Restart(context.Context) error { return nil }
func (s *stubDiagSupervisor) Status(context.Context) (SuperviseStatus, error) {
	return s.status, nil
}
func (s *stubDiagSupervisor) Logs(context.Context, int) (string, error) { return s.logs, nil }

func startDiagMockHMXP(t *testing.T, sockPath string, terms []gmux.TerminalInfo, details map[uint64]gmux.TerminalDetails) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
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
							ServerName:             "diag-mock",
							ServerInstanceID:       1,
						}
					case gmux.TerminalListMsg:
						resp = gmux.TerminalListResponseMsg{Terminals: terms}
					case gmux.TerminalDescribeMsg:
						if d, ok := details[m.TerminalID]; ok {
							resp = gmux.TerminalDescribeResponseMsg{Details: d}
						} else {
							resp = gmux.ErrorMsg{Code: gmux.ErrorTerminalNotFound, Message: "not found"}
						}
					default:
						return
					}
					p, err := resp.EncodePayload()
					if err != nil {
						return
					}
					outFr, err := gmux.NewUnfragmentedFrame(uint16(resp.Opcode()), fr.Header.RequestID, p)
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
			}(c)
		}
	}()
}

func TestDiagnosticClassification_Enum(t *testing.T) {
	for _, c := range []DiagnosticClassification{
		DiagHealthy,
		DiagServerDownEnginesAlive,
		DiagServerUpEngineLost,
		DiagBothDown,
		DiagIdle,
	} {
		parsed, err := ParseDiagnosticClassification(c.String())
		if err != nil || parsed != c {
			t.Fatalf("ParseDiagnosticClassification(%q) = (%q, %v)", c.String(), parsed, err)
		}
	}
	if _, err := ParseDiagnosticClassification("bogus"); err == nil {
		t.Fatal("expected error on invalid classification")
	}
}

func TestDiagnoseHost_OfflineClassifications(t *testing.T) {
	t.Run("idle on uninitialized zero-workspace host", func(t *testing.T) {
		tmp := t.TempDir()
		rep, err := DiagnoseHost(context.Background(), DiagnoseOptions{
			GOOS:              "linux",
			Supervisor:        &stubDiagSupervisor{status: SuperviseStatus{Platform: "linux", Manager: "systemd", Name: "gridd.service", Active: SuperviseActiveStopped}},
			GridDir:           filepath.Join(tmp, "grid"),
			MuxDir:            filepath.Join(tmp, "mux"),
			AgentStateDir:     filepath.Join(tmp, "agent-state"),
			LogsDir:           filepath.Join(tmp, "logs"),
			Host:              "127.0.0.1",
			Port:              21999,
			ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "", false, nil },
			FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []SiblingStatus { return nil },
		})
		if err != nil {
			t.Fatalf("DiagnoseHost: %v", err)
		}
		if rep.Classification != DiagIdle || rep.StoreState != "uninitialized" || rep.Engine.Status != gridstore.EngineNotStarted {
			t.Fatalf("unexpected idle report: %+v", rep)
		}
		if _, err := os.Stat(filepath.Join(tmp, "grid", "state.db")); !os.IsNotExist(err) {
			t.Fatal("offline diagnose must not create state.db on uninitialized host")
		}
	})

	t.Run("server_down_engines_alive reports live engine and public terminal entity IDs", func(t *testing.T) {
		tmp, err := os.MkdirTemp("", "diag-alive-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(tmp) })
		gridDir := filepath.Join(tmp, "grid")
		muxDir := filepath.Join(tmp, "mux")

		st := gridstore.NewStore(gridDir)
		tabID := gridstore.NewTabID()
		stkID := gridstore.NewStackID()
		sfcID := gridstore.NewSurfaceID()
		resID := gridstore.NewResourceID()
		_, _, _, err = st.CreateWorkspace(gridstore.WorkspaceDoc{
			SchemaVersion: gridstore.SchemaVersion1,
			Slug:          "alpha",
			Name:          "Alpha",
			TabOrder:      []string{tabID},
			Tabs: map[string]gridstore.Tab{
				tabID: {
					ID:             tabID,
					Title:          "t",
					FocusedStackID: stkID,
					Layout: &gridstore.LayoutNode{
						Type:            gridstore.LayoutStack,
						ID:              stkID,
						ActiveSurfaceID: sfcID,
						SurfaceIDs:      []string{sfcID},
					},
				},
			},
			Surfaces: map[string]gridstore.Surface{
				sfcID: {ID: sfcID, Kind: gridstore.SurfaceTerminal, ResourceID: resID},
			},
			Resources: map[string]gridstore.Resource{
				resID: {
					ID:       resID,
					Kind:     gridstore.SurfaceTerminal,
					Terminal: &gridstore.TerminalResource{TerminalID: 7, LastIncarnation: 3},
				},
			},
		}, 0, gridstore.OpSpec{OpID: "op1"})
		if err != nil {
			t.Fatal(err)
		}
		_ = st.Close()

		if err := os.MkdirAll(muxDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Write pid + meta sidecar directly under <state>/mux/ for our own PID (alive).
		if err := os.WriteFile(filepath.Join(muxDir, "gmuxd.pid"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(muxDir, "gmuxd.meta.json"), []byte(`{"pid":1,"spawn_mode":"systemd","unit":"grid-mux.service"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		shPID := uint32(1001)
		fgPID := uint32(2002)
		fgComm := "sleep"
		info := gmux.TerminalInfo{
			Ref:   gmux.TerminalRef{TerminalID: 7, Incarnation: 3},
			Cols:  80,
			Rows:  24,
			State: gmux.TerminalState{Kind: gmux.TerminalStateRunning},
		}
		startDiagMockHMXP(t, filepath.Join(muxDir, "gmux.sock"),
			[]gmux.TerminalInfo{info},
			map[uint64]gmux.TerminalDetails{
				7: {
					Info:           info,
					Cwd:            "/tmp/work",
					ShellPID:       &shPID,
					ForegroundPID:  &fgPID,
					ForegroundComm: &fgComm,
				},
			},
		)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rep, err := DiagnoseHost(ctx, DiagnoseOptions{
			GOOS:              "linux",
			Supervisor:        &stubDiagSupervisor{status: SuperviseStatus{Platform: "linux", Manager: "systemd", Name: "gridd.service", Registered: true, Enabled: true, Active: SuperviseActiveStopped}, logs: "server stopped cleanly\n"},
			GridDir:           gridDir,
			MuxDir:            muxDir,
			AgentStateDir:     filepath.Join(tmp, "agent-state"),
			Host:              "127.0.0.1",
			Port:              21999,
			ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "", false, nil },
			FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []SiblingStatus { return []SiblingStatus{{Name: "grid-jobs", Present: true}} },
		})
		if err != nil {
			t.Fatalf("DiagnoseHost: %v", err)
		}
		if rep.Classification != DiagServerDownEnginesAlive {
			t.Fatalf("classification = %s, want server_down_engines_alive (summary=%q)", rep.Classification, rep.Summary)
		}
		if rep.Server.LogTail != "server stopped cleanly\n" {
			t.Errorf("log tail = %q", rep.Server.LogTail)
		}
		if rep.Engine.Status != gridstore.EngineRunning || len(rep.Engine.Terminals) != 1 {
			t.Fatalf("engine = %+v", rep.Engine)
		}
		term := rep.Engine.Terminals[0]
		if term.WorkspaceSlug != "alpha" || term.TabID != tabID || term.SurfaceID != sfcID ||
			term.ShellPID == nil || *term.ShellPID != 1001 || term.ForegroundPID == nil || *term.ForegroundPID != 2002 {
			t.Fatalf("terminal = %+v", term)
		}
		rawRep, _ := json.Marshal(rep)
		for _, forbidden := range []string{"mux_id", "terminal_id", "incarnation"} {
			if strings.Contains(string(rawRep), forbidden) {
				t.Fatalf("DiagnoseReport JSON leaked %q: %s", forbidden, string(rawRep))
			}
		}
		if !strings.Contains(rep.RecoveryHint, "grid daemon supervise start") {
			t.Errorf("recovery hint = %q", rep.RecoveryHint)
		}
	})

	t.Run("server_up_engine_lost detects dead engine while server is healthy", func(t *testing.T) {
		tmp := t.TempDir()
		muxDir := filepath.Join(tmp, "mux")
		if err := os.MkdirAll(muxDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(muxDir, "gmuxd.pid"), []byte("99999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(muxDir, "gmuxd.meta.json"), []byte("{corrupt-json"), 0o600); err != nil {
			t.Fatal(err)
		}

		rep, err := DiagnoseHost(context.Background(), DiagnoseOptions{
			GOOS:              "linux",
			Supervisor:        &stubDiagSupervisor{status: SuperviseStatus{Platform: "linux", Manager: "systemd", Name: "gridd.service", Registered: true, Enabled: true, Active: SuperviseActiveRunning}},
			GridDir:           filepath.Join(tmp, "grid"),
			MuxDir:            muxDir,
			AgentStateDir:     filepath.Join(tmp, "agent-state"),
			LogsDir:           filepath.Join(tmp, "logs"),
			Host:              "127.0.0.1",
			Port:              21999,
			ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "headless", true, nil },
			FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []SiblingStatus { return nil },
		})
		if err != nil {
			t.Fatalf("DiagnoseHost: %v", err)
		}
		if rep.Classification != DiagServerUpEngineLost {
			t.Fatalf("classification = %s, want server_up_engine_lost", rep.Classification)
		}
		if rep.Engine.Status != gridstore.EngineLost {
			t.Fatalf("engine = %+v, want engine_lost", rep.Engine)
		}
	})

	t.Run("both_down when server stopped and engine lost", func(t *testing.T) {
		tmp := t.TempDir()
		muxDir := filepath.Join(tmp, "mux")
		if err := os.MkdirAll(muxDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(muxDir, "gmuxd.pid"), []byte("99999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		rep, err := DiagnoseHost(context.Background(), DiagnoseOptions{
			GOOS:              "linux",
			Supervisor:        &stubDiagSupervisor{status: SuperviseStatus{Platform: "linux", Manager: "systemd", Name: "gridd.service", Registered: true, Enabled: true, Active: SuperviseActiveStopped}},
			GridDir:           filepath.Join(tmp, "grid"),
			MuxDir:            muxDir,
			AgentStateDir:     filepath.Join(tmp, "agent-state"),
			LogsDir:           filepath.Join(tmp, "logs"),
			Host:              "127.0.0.1",
			Port:              21999,
			ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "", false, nil },
			FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []SiblingStatus { return nil },
		})
		if err != nil {
			t.Fatalf("DiagnoseHost: %v", err)
		}
		if rep.Classification != DiagBothDown {
			t.Fatalf("classification = %s, want both_down", rep.Classification)
		}
	})

	t.Run("healthy when server running and no lost engines", func(t *testing.T) {
		tmp := t.TempDir()
		rep, err := DiagnoseHost(context.Background(), DiagnoseOptions{
			GOOS:              "linux",
			Supervisor:        &stubDiagSupervisor{status: SuperviseStatus{Platform: "linux", Manager: "systemd", Name: "gridd.service", Registered: true, Enabled: true, Active: SuperviseActiveRunning}},
			GridDir:           filepath.Join(tmp, "grid"),
			MuxDir:            filepath.Join(tmp, "mux"),
			AgentStateDir:     filepath.Join(tmp, "agent-state"),
			LogsDir:           filepath.Join(tmp, "logs"),
			Host:              "127.0.0.1",
			Port:              21999,
			ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "headless", true, nil },
			FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []SiblingStatus { return nil },
		})
		if err != nil {
			t.Fatalf("DiagnoseHost: %v", err)
		}
		if rep.Classification != DiagHealthy {
			t.Fatalf("classification = %s, want healthy", rep.Classification)
		}
	})

	t.Run("explicit LogsDir overrides supervisor LogPath and Logs hook", func(t *testing.T) {
		tmp := t.TempDir()
		logsDir := filepath.Join(tmp, "custom-logs")
		if err := os.MkdirAll(logsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		customLog := filepath.Join(logsDir, "gridd.log")
		if err := os.WriteFile(customLog, []byte("from-custom-dir\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		rep, err := DiagnoseHost(context.Background(), DiagnoseOptions{
			GOOS: "linux",
			Supervisor: &stubDiagSupervisor{
				status: SuperviseStatus{
					Platform: "linux", Manager: "systemd", Name: "gridd.service",
					Registered: true, Enabled: true, Active: SuperviseActiveStopped,
					LogPath: "/host/other/gridd.log",
				},
				logs: "from-journalctl\n",
			},
			GridDir:           filepath.Join(tmp, "grid"),
			MuxDir:            filepath.Join(tmp, "mux"),
			AgentStateDir:     filepath.Join(tmp, "agent-state"),
			LogsDir:           logsDir,
			Host:              "127.0.0.1",
			Port:              21999,
			ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "", false, nil },
			FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
			ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
			ProbeSiblings:     func(context.Context) []SiblingStatus { return nil },
		})
		if err != nil {
			t.Fatalf("DiagnoseHost: %v", err)
		}
		if rep.Server.LogPath != customLog {
			t.Errorf("LogPath = %q, want %q", rep.Server.LogPath, customLog)
		}
		if rep.Server.LogTail != "from-custom-dir\n" {
			t.Errorf("LogTail = %q, want %q", rep.Server.LogTail, "from-custom-dir\n")
		}
	})
}
