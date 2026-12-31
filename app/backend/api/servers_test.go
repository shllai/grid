package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"grid/internal/tmux"
)

// serversTmuxMock extends mockTmuxOps with configurable ListServers/ListSessions
// for the /api/servers list handler tests.
type serversTmuxMock struct {
	mockTmuxOps
	servers  []string
	sessions map[string][]tmux.SessionInfo
	errs     map[string]error
	listErr  error
}

func (m *serversTmuxMock) ListServers(ctx context.Context) ([]string, error) {
	return m.servers, m.listErr
}

func (m *serversTmuxMock) ListSessions(ctx context.Context, server string) ([]tmux.SessionInfo, error) {
	if err, ok := m.errs[server]; ok && err != nil {
		return nil, err
	}
	return m.sessions[server], nil
}

func TestHandleServersList_Empty(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{servers: nil}
	router := NewTestRouter(logger, nil, mock, "test-host")

	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("len = %d, want 0. body=%s", len(got), rec.Body.String())
	}
	// Confirm it's `[]` not `null` in the wire format
	if rec.Body.String() != "[]\n" && rec.Body.String() != "[]" {
		t.Fatalf("body = %q, want [] (not null)", rec.Body.String())
	}
}

func TestHandleServersList_SingleServer(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"default"},
		sessions: map[string][]tmux.SessionInfo{
			"default": {
				{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"},
			},
		},
	}
	router := NewTestRouter(logger, nil, mock, "test-host")

	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	if got[0].Name != "default" || got[0].SessionCount != 4 {
		t.Fatalf("got %+v, want {default 4}", got[0])
	}
}

func TestHandleServersList_MultipleWithOneFailure(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"default", "work", "broken"},
		sessions: map[string][]tmux.SessionInfo{
			"default": {{Name: "s1"}, {Name: "s2"}, {Name: "s3"}},
			"work":    {{Name: "s1"}, {Name: "s2"}},
		},
		errs: map[string]error{
			"broken": errors.New("no server running"),
		},
	}
	router := NewTestRouter(logger, nil, mock, "test-host")

	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (per-server failure must not surface as 5xx). body=%s", rec.Code, rec.Body.String())
	}

	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}

	// Response is sorted by name: broken, default, work
	byName := map[string]int{}
	for _, e := range got {
		byName[e.Name] = e.SessionCount
	}
	if byName["default"] != 3 {
		t.Errorf("default count = %d, want 3", byName["default"])
	}
	if byName["work"] != 2 {
		t.Errorf("work count = %d, want 2", byName["work"])
	}
	if byName["broken"] != 0 {
		t.Errorf("broken count = %d, want 0 (error -> 0)", byName["broken"])
	}
}

func TestHandleServersList_WindowCountSummation(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// The mock returns what parseSessions would KEEP — group copies are
	// already filtered upstream, so the handler sums exactly these.
	mock := &serversTmuxMock{
		servers: []string{"default", "work", "broken"},
		sessions: map[string][]tmux.SessionInfo{
			"default": {{Name: "s1", Windows: 3}, {Name: "s2", Windows: 2}},
			"work":    {{Name: "s1", Windows: 1}},
		},
		errs: map[string]error{
			"broken": errors.New("no server running"),
		},
	}
	router := NewTestRouter(logger, nil, mock, "test-host")

	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (per-server failure must not surface as 5xx). body=%s", rec.Code, rec.Body.String())
	}

	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}

	byName := map[string]serverInfo{}
	for _, e := range got {
		byName[e.Name] = e
	}
	if byName["default"].WindowCount != 5 {
		t.Errorf("default windowCount = %d, want 5 (3+2)", byName["default"].WindowCount)
	}
	if byName["work"].WindowCount != 1 {
		t.Errorf("work windowCount = %d, want 1", byName["work"].WindowCount)
	}
	if byName["broken"].WindowCount != 0 {
		t.Errorf("broken windowCount = %d, want 0 (error -> 0)", byName["broken"].WindowCount)
	}
	// sessionCount is kept alongside windowCount (no rename).
	if byName["default"].SessionCount != 2 {
		t.Errorf("default sessionCount = %d, want 2", byName["default"].SessionCount)
	}

	// The wire format carries the windowCount key explicitly.
	if !strings.Contains(rec.Body.String(), "\"windowCount\":5") {
		t.Errorf("body missing windowCount:5. body=%s", rec.Body.String())
	}
}

// The test-socket hide filter was DELETED: /api/servers now surfaces EVERY
// tmux server, including leaked rk-test-* orphans (and the unified
// rk-test-e2e-* Playwright servers). `rk mux reap` is the sole mechanism that
// keeps this list clean. The former hide-assertion is inverted here — all
// servers must be returned, sorted alphabetically.
func TestHandleServersList_ReturnsAllServersIncludingTestSockets(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{
			"default",
			"Some",
			"rk-test-unit-12345-67890",         // shown (was hidden)
			"rk-test-relay-12345-67890",        // shown (was hidden)
			"rk-test-tmuxctl-12345-67890",      // shown (was hidden)
			"rk-test-daemon-12345-67890",       // shown (was hidden)
			"rk-test-e2e",                      // shown (persistent harness)
			"rk-test-e2e-coupling-12345-67890", // shown (Playwright secondary)
			"rk-test-e2e-multi-12345-67890",    // shown (Playwright secondary)
		},
		sessions: map[string][]tmux.SessionInfo{},
	}
	router := NewTestRouter(logger, nil, mock, "test-host")

	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	gotNames := make([]string, len(got))
	for i, e := range got {
		gotNames[i] = e.Name
	}
	// Every server is returned, including the rk-test-* orphans, sorted by name.
	want := []string{
		"Some",
		"default",
		"rk-test-daemon-12345-67890",
		"rk-test-e2e",
		"rk-test-e2e-coupling-12345-67890",
		"rk-test-e2e-multi-12345-67890",
		"rk-test-relay-12345-67890",
		"rk-test-tmuxctl-12345-67890",
		"rk-test-unit-12345-67890",
	}
	if len(gotNames) != len(want) {
		t.Fatalf("got %v, want %v", gotNames, want)
	}
	for i, name := range want {
		if gotNames[i] != name {
			t.Errorf("got[%d] = %q, want %q (full: %v)", i, gotNames[i], name, gotNames)
		}
	}
}

func intPtr(n int) *int { return &n }

func TestHandleServersList_IncludesRankField(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"work", "default"},
		sessions: map[string][]tmux.SessionInfo{
			"work":    {{Name: "s1"}},
			"default": {{Name: "s1"}},
		},
	}
	// "default" is ranked 0; "work" has no rank (nil).
	mock.readServerMarksByServer = map[string]tmux.ServerMarks{"default": {Rank: intPtr(0)}}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Array stays alphabetical (asserted contract): default, work.
	if len(got) != 2 || got[0].Name != "default" || got[1].Name != "work" {
		t.Fatalf("got %+v, want [default, work] alphabetical", got)
	}
	if got[0].Rank == nil || *got[0].Rank != 0 {
		t.Errorf("default rank = %v, want 0", got[0].Rank)
	}
	if got[1].Rank != nil {
		t.Errorf("work rank = %v, want nil (unranked)", got[1].Rank)
	}
}

// A marks-read failure zeroes ALL mark fields for the entry (rank: null,
// flags false) while the request still answers 200 — the no-5xx stance.
func TestHandleServersList_RankReadErrorYieldsNullRank(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers:  []string{"broken"},
		sessions: map[string][]tmux.SessionInfo{"broken": {{Name: "s1"}}},
	}
	mock.readServerMarksErrByServer = map[string]error{"broken": errors.New("boom")}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (marks read failure must not surface as 5xx)", rec.Code)
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].Rank != nil {
		t.Fatalf("got %+v, want rank nil on read error", got)
	}
	if got[0].Ephemeral || got[0].Protected || got[0].Managed {
		t.Errorf("got %+v, want all flags false on marks read error", got[0])
	}
	if got[0].SessionCount != 1 {
		t.Errorf("sessionCount = %d, want 1 (ListSessions is a separate read)", got[0].SessionCount)
	}
}

func TestHandleServersList_IncludesEphemeralField(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"work", "default"},
		sessions: map[string][]tmux.SessionInfo{
			"work":    {{Name: "s1"}},
			"default": {{Name: "s1"}},
		},
	}
	mock.readServerMarksByServer = map[string]tmux.ServerMarks{"work": {Ephemeral: true}}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Array stays alphabetical (asserted contract): default, work.
	if len(got) != 2 || got[0].Name != "default" || got[1].Name != "work" {
		t.Fatalf("got %+v, want [default, work] alphabetical", got)
	}
	if got[0].Ephemeral {
		t.Errorf("default ephemeral = true, want false (unmarked)")
	}
	if !got[1].Ephemeral {
		t.Errorf("work ephemeral = false, want true (marked)")
	}
	if !strings.Contains(rec.Body.String(), "\"ephemeral\":true") {
		t.Errorf("body missing ephemeral:true. body=%s", rec.Body.String())
	}
}

func TestHandleServersList_EphemeralReadErrorYieldsFalse(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers:  []string{"broken"},
		sessions: map[string][]tmux.SessionInfo{"broken": {{Name: "s1"}}},
	}
	mock.readServerMarksErrByServer = map[string]error{"broken": errors.New("boom")}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (ephemeral read failure must not surface as 5xx)", rec.Code)
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].Ephemeral {
		t.Fatalf("got %+v, want ephemeral false on read error", got)
	}
}


func TestHandleServersList_SortedAlphabetically(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"zebra", "alpha", "mike"},
		sessions: map[string][]tmux.SessionInfo{
			"zebra": {{Name: "s1"}},
			"alpha": {{Name: "s1"}},
			"mike":  {{Name: "s1"}},
		},
	}
	router := NewTestRouter(logger, nil, mock, "test-host")

	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []string{"alpha", "mike", "zebra"}
	for i, e := range got {
		if e.Name != want[i] {
			t.Errorf("got[%d].Name = %q, want %q", i, e.Name, want[i])
		}
	}
}

// TestHandleServerKill_NotifiesAuditedKill verifies the snapshotter seam: the
// kill handler invokes the wired notifier with the server name before the
// audited KillServer, and an unwired (nil) notifier leaves the path working.

func TestHandleServersList_IncludesProtectedField(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"work", "grid-daemon"},
		sessions: map[string][]tmux.SessionInfo{
			"work":      {{Name: "s1"}},
			"grid-daemon": {{Name: "s1"}},
		},
	}
	mock.readServerMarksByServer = map[string]tmux.ServerMarks{"work": {Protected: true}}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byName := map[string]serverInfo{}
	for _, e := range got {
		byName[e.Name] = e
	}
	if !byName["work"].Protected {
		t.Errorf("work protected = false, want true (marked)")
	}
	if !byName["grid-daemon"].Protected {
		t.Errorf("rk-daemon protected = false, want true (derived)")
	}
	if !strings.Contains(rec.Body.String(), "\"protected\":true") {
		t.Errorf("body missing protected:true. body=%s", rec.Body.String())
	}
}

func TestHandleServersList_ProtectedReadErrorYieldsFalse(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers:  []string{"broken"},
		sessions: map[string][]tmux.SessionInfo{"broken": {{Name: "s1"}}},
	}
	mock.readServerMarksErrByServer = map[string]error{"broken": errors.New("boom")}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (protected read failure must not surface as 5xx)", rec.Code)
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].Protected {
		t.Fatalf("got %+v, want protected false on read error", got)
	}
}


func TestHandleServerWake(t *testing.T) {
	t.Run("valid name wakes the hub", func(t *testing.T) {
		server, tracker := newWakeSeamServer(t, &mockTmuxOps{})
		before := tracker.count.Load()
		router := server.buildRouter()
		req := httptest.NewRequest("POST", "/api/servers/wake", strings.NewReader(`{"name":"default"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
		}
		expectWake(t, tracker, before, "server wake")
	})

	t.Run("invalid name rejected without wake", func(t *testing.T) {
		server, tracker := newWakeSeamServer(t, &mockTmuxOps{})
		before := tracker.count.Load()
		router := server.buildRouter()
		req := httptest.NewRequest("POST", "/api/servers/wake", strings.NewReader(`{"name":"bad/name"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("status = %d, want 400 for invalid name. body=%s", rec.Code, rec.Body.String())
		}
		expectNoWake(t, tracker, before, "invalid name")
	})

	t.Run("malformed body rejected without wake", func(t *testing.T) {
		server, tracker := newWakeSeamServer(t, &mockTmuxOps{})
		before := tracker.count.Load()
		router := server.buildRouter()
		req := httptest.NewRequest("POST", "/api/servers/wake", strings.NewReader(`{`))
		req.Header.Set(HeaderAPIVersion, "2")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("status = %d, want 400 for malformed body. body=%s", rec.Code, rec.Body.String())
		}
		expectNoWake(t, tracker, before, "malformed body")
	})

	// A previously polled server keeps accepting wakes while momentarily
	// client-less (its h.wakes entry exists — wakeChannel created it): the
	// wake must stay PENDING so it fires on resubscribe rather than being
	// lost to a brief socket reconnect.
	t.Run("ever-polled server pends the wake while client-less", func(t *testing.T) {
		server, _ := newWakeSeamServer(t, &mockTmuxOps{})
		// Simulate "polled before, no clients now": seed the entry the poll
		// loop's wakeChannel would have created, with no client subscribed.
		server.sseHub.wakeMu.Lock()
		server.sseHub.wakes["idle-server"] = make(chan struct{})
		server.sseHub.wakeMu.Unlock()

		router := server.buildRouter()
		req := httptest.NewRequest("POST", "/api/servers/wake", strings.NewReader(`{"name":"idle-server"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
		}

		server.sseHub.wakeMu.Lock()
		ch, ok := server.sseHub.wakes["idle-server"]
		server.sseHub.wakeMu.Unlock()
		if !ok {
			t.Fatal("the ever-polled server's wake entry disappeared")
		}
		select {
		case <-ch:
			// closed — the wake is pending for the next poll pass
		default:
			t.Error("wake channel not closed — the wake was dropped instead of pended")
		}
	})

	// The endpoint accepts any syntactically valid name from out-of-process
	// callers, so a name with no subscribers must be dropped BEFORE it
	// allocates a h.wakes entry — nothing ever reaps entries for servers
	// outside the poll set, and retained unknown names would grow unbounded.
	t.Run("unsubscribed name allocates no wake entry", func(t *testing.T) {
		server, tracker := newWakeSeamServer(t, &mockTmuxOps{})
		before := tracker.count.Load()
		router := server.buildRouter()
		req := httptest.NewRequest("POST", "/api/servers/wake", strings.NewReader(`{"name":"ghost-server"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200 (the drop is silent). body=%s", rec.Code, rec.Body.String())
		}
		server.sseHub.wakeMu.Lock()
		_, retained := server.sseHub.wakes["ghost-server"]
		server.sseHub.wakeMu.Unlock()
		if retained {
			t.Error("h.wakes retained an entry for an unsubscribed server name")
		}
		expectNoWake(t, tracker, before, "unsubscribed name")
	})
}


func TestHandleServersList_IncludesManagedField(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"work", "grid-daemon", "ext"},
		sessions: map[string][]tmux.SessionInfo{
			"work":      {{Name: "s1"}},
			"grid-daemon": {{Name: "s1"}},
			"ext":       {{Name: "s1"}},
		},
	}
	mock.readServerMarksByServer = map[string]tmux.ServerMarks{"work": {Managed: true}}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byName := map[string]serverInfo{}
	for _, e := range got {
		byName[e.Name] = e
	}
	if !byName["work"].Managed {
		t.Errorf("work managed = false, want true (marked)")
	}
	if !byName["grid-daemon"].Managed {
		t.Errorf("rk-daemon managed = false, want true (derived)")
	}
	if byName["ext"].Managed {
		t.Errorf("ext managed = true, want false (unmarked)")
	}
	if !strings.Contains(rec.Body.String(), "\"managed\":true") {
		t.Errorf("body missing managed:true. body=%s", rec.Body.String())
	}
}

func TestHandleServersList_ManagedReadErrorYieldsFalse(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers:  []string{"broken"},
		sessions: map[string][]tmux.SessionInfo{"broken": {{Name: "s1"}}},
	}
	mock.readServerMarksErrByServer = map[string]error{"broken": errors.New("boom")}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (managed read failure must not surface as 5xx)", rec.Code)
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].Managed {
		t.Fatalf("got %+v, want managed false on read error", got)
	}
}

// TestHandleServersList_DaemonMarksReadErrorKeepsDerivedFlags: the rk-daemon
// production server's protected/managed flags come from derivation, not the
// marks read, so they hold even when ReadServerMarks fails (rank and ephemeral
// still zero out — those have no derivation).
func TestHandleServersList_DaemonMarksReadErrorKeepsDerivedFlags(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers:  []string{"grid-daemon"},
		sessions: map[string][]tmux.SessionInfo{"grid-daemon": {{Name: "s1"}}},
	}
	mock.readServerMarksErrByServer = map[string]error{"grid-daemon": errors.New("boom")}

	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (marks read failure must not surface as 5xx)", rec.Code)
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %+v, want one entry", got)
	}
	if !got[0].Protected {
		t.Errorf("rk-daemon protected = false, want true (derived, survives marks failure)")
	}
	if !got[0].Managed {
		t.Errorf("rk-daemon managed = false, want true (derived, survives marks failure)")
	}
	if got[0].Rank != nil || got[0].Ephemeral {
		t.Errorf("got %+v, want rank nil + ephemeral false on marks failure", got[0])
	}
}

// TestHandleServerAdopt_Success: an unmarked server is stamped, then its conf
// is sourced — mark before reload — the legacy sweep runs, and the response
// reports status ok.

func TestHandleServersList_DefaultWindowIDAndPath(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"work", "broken"},
		sessions: map[string][]tmux.SessionInfo{
			"work": {
				{Name: "api", Windows: 2, ActiveWindowID: "@3", Path: "/home/u/code/api"},
				{Name: "web", Windows: 1, ActiveWindowID: "@5", Path: "/home/u/code/web"},
			},
		},
		errs: map[string]error{
			"broken": errors.New("socket dead"),
		},
	}
	router := NewTestRouter(logger, nil, mock, "test-host")
	req := httptest.NewRequest("GET", "/api/servers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200. body=%s", rec.Code, rec.Body.String())
	}
	var got []serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].Name != "broken" || got[0].DefaultWindowID != "" || got[0].Path != "" {
		t.Errorf("broken = %+v, want empty DefaultWindowID and Path", got[0])
	}
	if got[1].Name != "work" || got[1].DefaultWindowID != "@3" || got[1].Path != "/home/u/code/api" || got[1].WindowCount != 3 {
		t.Errorf("work = %+v, want DefaultWindowID @3, Path /home/u/code/api, WindowCount 3", got[1])
	}
}


func TestHandleServersList_IncludesAgentPreset(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mock := &serversTmuxMock{
		servers: []string{"work", "default"},
		sessions: map[string][]tmux.SessionInfo{
			"work":    {{Name: "s1"}},
			"default": {{Name: "s1"}},
		},
	}
	mock.readServerMarksByServer = map[string]tmux.ServerMarks{"work": {AgentPreset: "claude"}}

	router := NewTestRouter(logger, nil, mock, "test-host")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/servers", nil))

	var raw []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := raw[0]["agent_preset"]; ok {
		t.Errorf("default carries agent_preset, want the key omitted: %v", raw[0])
	}
	if raw[1]["agent_preset"] != "claude" {
		t.Errorf("work agent_preset = %v, want claude", raw[1]["agent_preset"])
	}
}

