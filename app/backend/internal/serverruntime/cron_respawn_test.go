package serverruntime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"grid/internal/cron"
	"grid/internal/gigfacts"
	"grid/internal/gigfacts/gigfactstest"
	"grid/internal/inject"
	"grid/internal/riff"
	"grid/internal/snapshot"
	"grid/internal/tmux"
)

const (
	cronSessionTestRef    = "4fe2a1b3-1234-4abc-8def-0123456789ab"
	cronSessionTestPane   = "%42"
	cronSessionTestWindow = "@42"
)

type cronSessionRespawnStub struct {
	rt          *Runtime
	records     []snapshot.ClosedWindow
	listErr     error
	listServer  string
	gitRoot     string
	spawnErr    error
	spawnOpts   riff.Options
	spawned     bool
	stampOps    []tmux.WindowOptionOp
	stampWinID  string
	stampErr    error
	deletedID   string
	deleteErr   error
	readiness   inject.Readiness
	deliverErr  error
	deliverText string
	deliverSrv  string
	deliverPane string
	delivered   bool

	notifyCalls []string
	notifyURLs  []string
	notifyErr   error
}

func cronSessionTestRecord(ref string) snapshot.ClosedWindow {
	return snapshot.ClosedWindow{
		ID:            "1700000000000000001",
		Server:        "work",
		Session:       "proj",
		Window:        snapshot.Window{ID: "@9", Name: "agent", Panes: []snapshot.Pane{{ID: "%9", Cwd: "/repo/proj"}}},
		AgentProvider: "claude",
		AgentRef:      ref,
	}
}

func stubCronSessionRespawnSeams(t *testing.T) *cronSessionRespawnStub {
	t.Helper()
	facts, err := gigfacts.Parse(gigfactstest.ClisFullT(t))
	if err != nil {
		t.Fatal(err)
	}
	s := &cronSessionRespawnStub{
		records:   []snapshot.ClosedWindow{cronSessionTestRecord(cronSessionTestRef)},
		gitRoot:   "/repo/proj",
		readiness: inject.ReadyByEcho,
	}
	rt := New(Options{
		GigFactsSnapshot: func() gigfacts.Snapshot {
			return gigfacts.Snapshot{Facts: facts}
		},
	})
	rt.respawnHooks = &cronRespawnHooks{
		listClosed: func(_ *snapshot.Store, server string) ([]snapshot.ClosedWindow, error) {
			s.listServer = server
			if s.listErr != nil {
				return nil, s.listErr
			}
			return s.records, nil
		},
		deleteClosed: func(_ *snapshot.Store, _, id string) error {
			s.deletedID = id
			return s.deleteErr
		},
		findGitRoot: func(string) string { return s.gitRoot },
		spawn: func(_ context.Context, opts riff.Options) (riff.Result, error) {
			s.spawnOpts = opts
			if s.spawnErr != nil {
				return riff.Result{}, s.spawnErr
			}
			s.spawned = true
			return riff.Result{Server: opts.Server, Session: opts.Session, WindowName: "agent", WindowID: cronSessionTestWindow, PaneID: cronSessionTestPane}, nil
		},
		setWindowOptions: func(_ context.Context, windowID, _ string, ops []tmux.WindowOptionOp) error {
			s.stampWinID = windowID
			s.stampOps = ops
			return s.stampErr
		},
		deliver: func(_ context.Context, _ *inject.Engine, _ inject.Tmux, server, paneID, text string, _ inject.ReadyOpts) (inject.Readiness, error) {
			s.delivered = true
			s.deliverSrv, s.deliverPane, s.deliverText = server, paneID, text
			return s.readiness, s.deliverErr
		},
		notify: func(_ context.Context, title, body, url string) error {
			s.notifyCalls = append(s.notifyCalls, title+" | "+body)
			s.notifyURLs = append(s.notifyURLs, url)
			return s.notifyErr
		},
	}
	s.rt = rt
	return s
}

func respawnSessionTestFire(server string) cron.Fire {
	return cron.Fire{
		Server: server,
		Entry: cron.Entry{
			ID:       "b7k2",
			Name:     "sweep",
			Target:   cron.Target{Kind: cron.TargetSession, Session: cronSessionTestRef},
			Payload:  "sweep the queue",
			IfAbsent: cron.IfAbsentRespawn,
		},
	}
}

func TestCronRespawnSessionResumesAndDeliversPayload(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	rec := cronSessionTestRecord(cronSessionTestRef)
	rec.Window.Color = "blue"
	rec.Window.Marker = "pin"
	s.records = []snapshot.ClosedWindow{rec}

	outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), respawnSessionTestFire("work"))
	if outcome.Status != "respawned" {
		t.Fatalf("outcome = %+v, want respawned", outcome)
	}

	if !s.spawned {
		t.Fatal("no spawn")
	}
	wantOpts := riff.Options{
		Server:         "work",
		Session:        "proj",
		Where:          "checkout",
		RepoRoot:       "/repo/proj",
		Chat:           "claude:" + cronSessionTestRef,
		ChatMode:       riff.ChatResume,
		WindowNameBase: "agent",
	}
	if s.spawnOpts != wantOpts {
		t.Errorf("spawn opts = %+v, want %+v", s.spawnOpts, wantOpts)
	}

	if s.stampWinID != cronSessionTestWindow {
		t.Errorf("restamp window = %q, want %s", s.stampWinID, cronSessionTestWindow)
	}
	if len(s.stampOps) != len(snapshot.WindowOptionOps(rec.Window)) || len(s.stampOps) == 0 {
		t.Errorf("stamp ops = %v, want @rk_win_* set", s.stampOps)
	}
	if s.deletedID != rec.ID {
		t.Errorf("dropped record = %q, want %q", s.deletedID, rec.ID)
	}

	if !s.delivered {
		t.Fatal("no payload delivery")
	}
	if s.deliverSrv != "work" || s.deliverPane != cronSessionTestPane {
		t.Errorf("delivery target = %s/%s, want work/%s", s.deliverSrv, s.deliverPane, cronSessionTestPane)
	}
	if s.deliverText != "sweep the queue" {
		t.Errorf("delivered text = %q, want %q", s.deliverText, "sweep the queue")
	}
	if len(s.notifyCalls) != 0 {
		t.Errorf("notify calls = %v, want none on success", s.notifyCalls)
	}
}

func TestCronRespawnSessionUsesForeignTargetServer(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	s.deliverErr = errors.New("paste failed")
	fire := respawnSessionTestFire("work")
	fire.Entry.Target.Server = "home"
	got := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), fire)
	if got.Status != "respawn-failed" || s.listServer != "home" || s.spawnOpts.Server != "home" || s.deliverSrv != "home" {
		t.Fatalf("outcome = %+v, listing = %q, spawn = %+v, delivery = %q", got, s.listServer, s.spawnOpts, s.deliverSrv)
	}
	if len(s.notifyCalls) != 1 || !strings.Contains(s.notifyCalls[0], "session respawn failed on home:") || s.notifyURLs[0] != "/home/42?tab=cron" {
		t.Fatalf("notifications = %v, URLs = %v", s.notifyCalls, s.notifyURLs)
	}
}

func TestCronRespawnSessionNewestRecordWins(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	older := cronSessionTestRecord(cronSessionTestRef)
	older.ID = "1700000000000000000"
	older.Window.Panes[0].Cwd = "/repo/old"
	newer := cronSessionTestRecord(cronSessionTestRef)
	s.records = []snapshot.ClosedWindow{newer, older}

	outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), respawnSessionTestFire("work"))
	if outcome.Status != "respawned" {
		t.Fatalf("outcome = %+v, want respawned", outcome)
	}
	if s.spawnOpts.RepoRoot != "/repo/proj" {
		t.Errorf("spawn RepoRoot = %q, want %q", s.spawnOpts.RepoRoot, "/repo/proj")
	}
	if s.deletedID != newer.ID {
		t.Errorf("dropped record = %q, want %q", s.deletedID, newer.ID)
	}
}

func TestCronRespawnSessionGateFailuresEscalate(t *testing.T) {
	cases := []struct {
		name       string
		mutate     func(s *cronSessionRespawnStub)
		wantDetail string
	}{
		{"no record", func(s *cronSessionRespawnStub) { s.records = nil }, "no closed-window record"},
		{"ring fault", func(s *cronSessionRespawnStub) { s.listErr = errors.New("store read failed") }, "list closed: "},
		{"non-resumable provider", func(s *cronSessionRespawnStub) {
			recs := append([]snapshot.ClosedWindow(nil), s.records...)
			recs[0].AgentProvider = "gemini"
			s.records = recs
		}, "cannot resume a \"gemini\" chat"},
		{"malformed ref", func(s *cronSessionRespawnStub) {
			recs := append([]snapshot.ClosedWindow(nil), s.records...)
			recs[0].AgentRef = "not-a-uuid; rm -rf /"
			s.records = recs
		}, "malformed agent session ref"},
		{"non-repo cwd", func(s *cronSessionRespawnStub) { s.gitRoot = "" }, "not inside a git repository"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := stubCronSessionRespawnSeams(t)
			tc.mutate(s)
			fire := respawnSessionTestFire("work")
			if tc.name == "malformed ref" {
				fire.Entry.Target.Session = "not-a-uuid; rm -rf /"
			}

			outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), fire)
			if outcome.Status != "respawn-failed" {
				t.Fatalf("outcome = %+v, want respawn-failed", outcome)
			}
			if !strings.Contains(outcome.Detail, tc.wantDetail) {
				t.Errorf("detail = %q, want it containing %q", outcome.Detail, tc.wantDetail)
			}
			if len(s.notifyCalls) != 1 {
				t.Fatalf("notify calls = %v, want exactly one escalation", s.notifyCalls)
			}
			if !strings.Contains(s.notifyCalls[0], "sweep") || !strings.Contains(s.notifyCalls[0], "work") {
				t.Errorf("notify = %q, want it naming the entry and server", s.notifyCalls[0])
			}
			if s.notifyURLs[0] != "" {
				t.Errorf("notify url = %q, want empty", s.notifyURLs[0])
			}
			if s.spawned || s.delivered || s.stampWinID != "" || s.deletedID != "" {
				t.Errorf("gate failure leaked work: spawned=%v delivered=%v stamped=%q dropped=%q",
					s.spawned, s.delivered, s.stampWinID, s.deletedID)
			}
		})
	}
}

func TestCronRespawnSessionNilStoreEscalates(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	outcome := s.rt.CronSessionRespawner(nil)(context.Background(), respawnSessionTestFire("work"))
	if outcome.Status != "respawn-failed" {
		t.Fatalf("outcome = %+v, want respawn-failed", outcome)
	}
	if len(s.notifyCalls) != 1 || s.spawned {
		t.Errorf("notify calls = %v, spawned = %v; want one escalation and no spawn", s.notifyCalls, s.spawned)
	}
}

func TestCronRespawnSessionSpawnFailureEscalates(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	s.spawnErr = errors.New("tmux new-window failed: exit status 1")

	outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), respawnSessionTestFire("work"))
	if outcome.Status != "respawn-failed" {
		t.Fatalf("outcome = %+v, want respawn-failed", outcome)
	}
	if !strings.HasPrefix(outcome.Detail, "spawn: ") {
		t.Errorf("detail = %q, want a spawn:-prefixed detail", outcome.Detail)
	}
	if len(s.notifyCalls) != 1 {
		t.Fatalf("notify calls = %v, want exactly one escalation", s.notifyCalls)
	}
	if s.stampWinID != "" || s.deletedID != "" || s.delivered {
		t.Errorf("spawn failure ran the postlude/delivery: stamped=%q dropped=%q delivered=%v", s.stampWinID, s.deletedID, s.delivered)
	}
}

func TestCronRespawnSessionWallsEscalate(t *testing.T) {
	cases := []struct {
		name       string
		readiness  inject.Readiness
		deliverErr error
		wantDetail string
	}{
		{"parked (trust wall)", 0, &inject.ParkedError{Snippet: "Do you trust?"}, "readiness: "},
		{"narrow", 0, inject.ErrNarrow, "readiness: "},
		{"gone", 0, inject.ErrGone, "readiness: "},
		{"readiness timeout", 0, inject.ErrNotReady, "readiness: "},
		{"send error after ready", inject.ReadyByEcho, errors.New("paste failed"), "send: paste failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := stubCronSessionRespawnSeams(t)
			s.readiness, s.deliverErr = tc.readiness, tc.deliverErr

			outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), respawnSessionTestFire("work"))
			if outcome.Status != "respawn-failed" {
				t.Fatalf("outcome = %+v, want respawn-failed", outcome)
			}
			if !strings.HasPrefix(outcome.Detail, tc.wantDetail) {
				t.Errorf("detail = %q, want prefix %q", outcome.Detail, tc.wantDetail)
			}
			if len(s.notifyCalls) != 1 {
				t.Fatalf("notify calls = %v, want exactly one escalation", s.notifyCalls)
			}
			if want := "/work/42?tab=cron"; s.notifyURLs[0] != want {
				t.Errorf("notify url = %q, want %q", s.notifyURLs[0], want)
			}
		})
	}
}

func TestCronRespawnSessionPostludeFailuresTolerated(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	s.stampErr = errors.New("set-option failed")
	s.deleteErr = errors.New("remove failed")

	outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), respawnSessionTestFire("work"))
	if outcome.Status != "respawned" {
		t.Fatalf("outcome = %+v, want respawned", outcome)
	}
	if !s.delivered {
		t.Error("payload not delivered despite only postlude failures")
	}
	if len(s.notifyCalls) != 0 {
		t.Errorf("notify calls = %v, want none", s.notifyCalls)
	}
}

func TestCronRespawnSessionNotifyFailSilent(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	s.records = nil
	s.notifyErr = errors.New("push service unreachable")

	outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), respawnSessionTestFire("work"))
	if outcome.Status != "respawn-failed" {
		t.Errorf("outcome = %+v, want respawn-failed", outcome)
	}
}

func TestCronRespawnSessionReportsRestorationDespiteComposerHold(t *testing.T) {
	for _, tc := range []struct {
		policy, status string
		age            time.Duration
		held           bool
	}{
		{cron.DeliverWhenIdle, "held-busy", time.Minute, true},
		{cron.DeliverWhenIdle, "held-expired", cron.DefaultHoldWindow + time.Minute, false},
		{cron.DeliverSkipIfBusy, "skipped-busy", time.Minute, false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			s := stubCronSessionRespawnSeams(t)
			s.readiness, s.deliverErr = 0, inject.DraftPresent{}
			fire := respawnSessionTestFire("work")
			fire.Entry.Deliver = tc.policy
			fire.DueAt = time.Now().Add(-tc.age)
			result := s.rt.CronSessionRespawner(&snapshot.Store{})(t.Context(), fire)
			if !s.spawned || !result.Restored || result.Status != tc.status || result.Held != tc.held {
				t.Fatalf("spawned = %v, outcome = %+v, want restored with %s", s.spawned, result, tc.status)
			}
		})
	}
}

func TestCronRespawnSessionKimiRecordRespawns(t *testing.T) {
	s := stubCronSessionRespawnSeams(t)
	kimiRef := "session_" + cronSessionTestRef
	rec := cronSessionTestRecord(kimiRef)
	rec.AgentProvider = "kimi"
	fire := respawnSessionTestFire("work")
	fire.Entry.Target.Session = kimiRef
	s.records = []snapshot.ClosedWindow{rec}

	outcome := s.rt.CronSessionRespawner(&snapshot.Store{})(context.Background(), fire)
	if outcome.Status != "respawned" {
		t.Fatalf("outcome = %+v, want respawned", outcome)
	}
	if !s.spawned || s.spawnOpts.Chat != "kimi:"+kimiRef || s.spawnOpts.ChatMode != riff.ChatResume {
		t.Errorf("spawn = called %v opts %+v, want plain kimi resume", s.spawned, s.spawnOpts)
	}
}
