package gridstore

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"grid/internal/gmux"
)

func TestDaemonEngineStatus_Enum(t *testing.T) {
	for _, st := range []DaemonEngineStatus{EngineRunning, EngineNotStarted, EngineLost, EngineUnreachable} {
		parsed, err := ParseDaemonEngineStatus(st.String())
		if err != nil {
			t.Fatalf("ParseDaemonEngineStatus(%q): %v", st.String(), err)
		}
		if parsed != st {
			t.Errorf("parsed = %q, want %q", parsed, st)
		}
	}
	if _, err := ParseDaemonEngineStatus("unknown"); err == nil {
		t.Fatal("ParseDaemonEngineStatus(unknown) succeeded, want error")
	}
}

func TestProbeMux_ClassifiesAllEngineStatuses(t *testing.T) {
	t.Run("not_started when clean", func(t *testing.T) {
		muxDir := newShortMuxDir(t)
		mux := NewMuxManager(muxDir, "")
		h, terms := ProbeMux(context.Background(), mux, "ws_clean", false, "")
		if h.Reachable || h.Status != EngineNotStarted || h.SocketPresent || h.PID != 0 || len(terms) != 0 {
			t.Fatalf("unexpected health = %+v, terms=%v", h, terms)
		}
	})

	t.Run("running with meta sidecar", func(t *testing.T) {
		muxDir := newShortMuxDir(t)
		mux := NewMuxManager(muxDir, "")
		muxID := "ws_run"
		stateDir, _ := mux.StateDir(muxID)
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sockPath := filepath.Join(stateDir, "gmux.sock")
		_ = os.Remove(sockPath)
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					for {
						fr, err := gmux.ReadFrame(c, gmux.MaxFramePayloadLen)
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
								ServerName:             "mock",
								ServerInstanceID:       1,
							}
						case gmux.TerminalListMsg:
							resp = gmux.TerminalListResponseMsg{}
						default:
							return
						}
						p, _ := resp.EncodePayload()
						outFr, _ := gmux.NewUnfragmentedFrame(uint16(resp.Opcode()), fr.Header.RequestID, p)
						raw, _ := outFr.EncodeToBytes()
						_, _ = c.Write(raw)
					}
				}(conn)
			}
		}()
		writeMuxPIDAndMeta(stateDir, MuxMeta{
			PID:       os.Getpid(),
			MuxID:     muxID,
			SpawnMode: MuxSpawnSystemd,
			Unit:      "grid-mux-ws_run.service",
		})

		h, _ := ProbeMux(context.Background(), mux, muxID, true, "")
		if !h.Reachable || h.Status != EngineRunning || h.PID != os.Getpid() || h.PIDAlive == nil || !*h.PIDAlive || !h.SocketPresent || h.SpawnMode != MuxSpawnSystemd || h.Unit != "grid-mux-ws_run.service" {
			t.Fatalf("unexpected running health = %+v", h)
		}
	})

	t.Run("engine_lost when pid dead", func(t *testing.T) {
		muxDir := newShortMuxDir(t)
		mux := NewMuxManager(muxDir, "")
		muxID := "ws_deadpid"
		stateDir, _ := mux.StateDir(muxID)
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeMuxPIDAndMeta(stateDir, MuxMeta{
			PID:       99999999,
			MuxID:     muxID,
			SpawnMode: MuxSpawnDirect,
		})
		h, _ := ProbeMux(context.Background(), mux, muxID, true, "")
		if h.Reachable || h.Status != EngineLost || h.PID != 99999999 || h.PIDAlive == nil || *h.PIDAlive {
			t.Fatalf("unexpected dead-pid health = %+v", h)
		}
	})

	t.Run("engine_lost when stale refused socket", func(t *testing.T) {
		muxDir := newShortMuxDir(t)
		mux := NewMuxManager(muxDir, "")
		muxID := "ws_stale"
		stateDir, _ := mux.StateDir(muxID)
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sockPath := filepath.Join(stateDir, "gmux.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = ln.Close()
		// Create a placeholder file if Close unlinked it so ECONNREFUSED/ENOTSOCK triggers.
		if _, err := os.Stat(sockPath); os.IsNotExist(err) {
			if err := os.WriteFile(sockPath, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		h, _ := ProbeMux(context.Background(), mux, muxID, false, "")
		if h.Reachable || h.Status != EngineLost || !h.SocketPresent {
			t.Fatalf("unexpected stale-socket health = %+v", h)
		}
	})

	t.Run("engine_lost when terminal resource expects engine and socket absent", func(t *testing.T) {
		muxDir := newShortMuxDir(t)
		mux := NewMuxManager(muxDir, "")
		h, _ := ProbeMux(context.Background(), mux, "ws_expected", true, "")
		if h.Reachable || h.Status != EngineLost {
			t.Fatalf("unexpected expected-active health = %+v", h)
		}
	})

	t.Run("unreachable when pid alive and socket times out", func(t *testing.T) {
		muxDir := newShortMuxDir(t)
		mux := NewMuxManager(muxDir, "")
		muxID := "ws_hang"
		stateDir, _ := mux.StateDir(muxID)
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sockPath := filepath.Join(stateDir, "gmux.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		// Accept and hold open without answering HELLO so Dial times out.
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				t.Cleanup(func() { _ = c.Close() })
			}
		}()
		writeMuxPIDAndMeta(stateDir, MuxMeta{
			PID:       os.Getpid(),
			MuxID:     muxID,
			SpawnMode: MuxSpawnDirect,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		h, _ := ProbeMux(ctx, mux, muxID, true, "")
		if h.Reachable || h.Status != EngineUnreachable || h.PIDAlive == nil || !*h.PIDAlive {
			t.Fatalf("unexpected unreachable health = %+v", h)
		}
	})
}

func TestReconcileWorkspace_RealGmuxdSIGKILLReportsEngineLost(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	store := NewStore(t.TempDir())
	muxDir := newShortMuxDir(t)
	mux := NewMuxManager(muxDir, "")
	svc := NewService(store, mux, ServiceOptions{AgentStateDir: t.TempDir()})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "sigkill-loss",
		Name:        "SIGKILL Loss",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mux.StopForTest(ws.MuxID) })

	ws, _, _, err = svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "term",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec1, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	dh1 := rec1.Daemons[ws.MuxID]
	if !dh1.Reachable || dh1.Status != EngineRunning || dh1.PID <= 0 {
		t.Fatalf("before SIGKILL daemon health = %+v, want running", dh1)
	}

	// Kill gmuxd directly with SIGKILL to simulate real engine loss.
	if err := syscall.Kill(dh1.PID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL gmuxd %d: %v", dh1.PID, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !isMuxProcessAlive(dh1.PID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	rec2, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	dh2 := rec2.Daemons[ws.MuxID]
	if dh2.Reachable || dh2.Status != EngineLost || dh2.PID != dh1.PID || dh2.PIDAlive == nil || *dh2.PIDAlive {
		t.Fatalf("after SIGKILL daemon health = %+v (want status=engine_lost, pid=%s, pid_alive=false)", dh2, strconv.Itoa(dh1.PID))
	}
}
