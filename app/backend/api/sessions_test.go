package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"grid/internal/sessions"
	"grid/internal/tmux"
)

// mockSessionFetcher returns canned session data.
type mockSessionFetcher struct {
	result []sessions.ProjectSession
	err    error
	calls  int
	mu     sync.Mutex
}

func (m *mockSessionFetcher) FetchSessions(ctx context.Context, server string) ([]sessions.ProjectSession, error) {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	return m.result, m.err
}

// mockTmuxOps records calls for verification.
type mockTmuxOps struct {
	killMu          sync.Mutex
	killSessionName string
	killSessionCalled bool

	killWindowCalled bool
	killWindowID     string
	killWindowErr    error

	selectWindowInSessionCalled   bool
	selectWindowInSessionSession  string
	selectWindowInSessionWindowID string
	selectWindowInSessionErr      error

	listWindowsResult    []tmux.WindowInfo
	listWindowsErr       error
	listWindowsBySession map[string][]tmux.WindowInfo
	listSessionsResult   []tmux.SessionInfo
	listServersResult    []string

	resolveWindowSessionResult string
	resolveWindowSessionErr    error
	resolveWindowSessionID     string

	isoMu                    sync.Mutex
	ensureIsoSessionCalled   bool
	ensureIsoSessionWindowID string
	ensureIsoSessionResult   string
	ensureIsoSessionErr      error
	sessionClientCountResult int
	sessionClientCountErr    error

	agentPresetCalls   []string
	agentPresetOptions map[string]string
	agentPresetErr     error

	setWindowOptionCalled   bool
	getWindowOptionValue    string
	setWindowOptionWindowID string
	setWindowOptionOption   string
	setWindowOptionValue    string

	unsetWindowOptionCalled   bool
	unsetWindowOptionWindowID string
	unsetWindowOptionOption   string

	getSessionOrderCalled bool
	getSessionOrderResult []string
	getSessionOrderErr    error

	rankMu                     sync.Mutex
	readServerMarksByServer    map[string]tmux.ServerMarks
	readServerMarksErrByServer map[string]error

	agentSendMu            sync.Mutex
	agentSendCalls         []string
	setAgentBufferText     string
	setAgentBufferTexts    []string
	pasteAgentPaneID       string
	pasteAgentPaneIDs      []string
	pasteAgentRawPaneID    string
	sendEnterPaneID        string
	sendEnterCalled        bool
	sendPaneKeys           [][]string
	setAgentBufferErr      error
	pasteAgentBufferErr    error
	pasteAgentRawBufferErr error
	sendEnterErr           error
	sendPaneKeysErr        error
	clearPaneModeErr       error
	capturePaneResult      string
	capturePaneResults     []string
	capturePaneErr         error
	capturePaneCalls       int
	capturePaneCtxAware    bool
	setAgentBufferHook     func(text string)

	err error
}

func (m *mockTmuxOps) KillSessionCtx(ctx context.Context, server, session string) error {
	m.killMu.Lock()
	m.killSessionCalled = true
	m.killSessionName = session
	m.killMu.Unlock()
	return m.err
}

// KillSessionWasCalled returns the recorded kill state under killMu.
func (m *mockTmuxOps) KillSessionWasCalled() (bool, string) {
	m.killMu.Lock()
	defer m.killMu.Unlock()
	return m.killSessionCalled, m.killSessionName
}

func (m *mockTmuxOps) KillWindow(windowID, server string) error {
	m.killWindowCalled = true
	m.killWindowID = windowID
	if m.killWindowErr != nil {
		return m.killWindowErr
	}
	return m.err
}

func (m *mockTmuxOps) SendKeysToPane(ctx context.Context, paneID, server string, keys ...string) error {
	m.agentSendMu.Lock()
	defer m.agentSendMu.Unlock()
	m.agentSendCalls = append(m.agentSendCalls, "send-pane-keys")
	m.sendPaneKeys = append(m.sendPaneKeys, keys)
	return m.sendPaneKeysErr
}

func (m *mockTmuxOps) ListWindows(ctx context.Context, session, server string) ([]tmux.WindowInfo, error) {
	if m.listWindowsBySession != nil {
		return m.listWindowsBySession[session], m.listWindowsErr
	}
	return m.listWindowsResult, m.listWindowsErr
}

func (m *mockTmuxOps) ResolveWindowSession(ctx context.Context, server, windowID string) (string, error) {
	m.resolveWindowSessionID = windowID
	if m.resolveWindowSessionErr != nil {
		return "", m.resolveWindowSessionErr
	}
	return m.resolveWindowSessionResult, nil
}

func (m *mockTmuxOps) EnsureIsoSession(ctx context.Context, server, windowID string) (string, error) {
	m.isoMu.Lock()
	m.ensureIsoSessionCalled = true
	m.ensureIsoSessionWindowID = windowID
	result, err := m.ensureIsoSessionResult, m.ensureIsoSessionErr
	m.isoMu.Unlock()
	if err != nil {
		return "", err
	}
	if result != "" {
		return result, nil
	}
	name, _ := tmux.IsoSessionName(windowID)
	return name, nil
}

// EnsureIsoSessionWasCalled returns the recorded ensure state under isoMu.
func (m *mockTmuxOps) EnsureIsoSessionWasCalled() (bool, string) {
	m.isoMu.Lock()
	defer m.isoMu.Unlock()
	return m.ensureIsoSessionCalled, m.ensureIsoSessionWindowID
}

func (m *mockTmuxOps) SessionClientCount(ctx context.Context, server, session string) (int, error) {
	return m.sessionClientCountResult, m.sessionClientCountErr
}

func (m *mockTmuxOps) SelectWindowInSession(session, windowID, server string) error {
	m.selectWindowInSessionCalled = true
	m.selectWindowInSessionSession = session
	m.selectWindowInSessionWindowID = windowID
	if m.selectWindowInSessionErr != nil {
		return m.selectWindowInSessionErr
	}
	return m.err
}

func (m *mockTmuxOps) SetSessionAgentPreset(session string, name string, server string) error {
	m.agentPresetCalls = append(m.agentPresetCalls, "set-session "+session+" "+name+" "+server)
	return m.agentPresetErr
}

func (m *mockTmuxOps) UnsetSessionAgentPreset(session string, server string) error {
	m.agentPresetCalls = append(m.agentPresetCalls, "unset-session "+session+" "+server)
	return m.agentPresetErr
}

func (m *mockTmuxOps) GetSessionAgentPreset(ctx context.Context, server, session string) (string, error) {
	return m.agentPresetOptions["session:"+server+"/"+session], nil
}

func (m *mockTmuxOps) SetServerAgentPreset(ctx context.Context, server, name string) error {
	m.agentPresetCalls = append(m.agentPresetCalls, "set-server "+server+" "+name)
	return m.agentPresetErr
}

func (m *mockTmuxOps) UnsetServerAgentPreset(ctx context.Context, server string) error {
	m.agentPresetCalls = append(m.agentPresetCalls, "unset-server "+server)
	return m.agentPresetErr
}

func (m *mockTmuxOps) GetServerAgentPreset(ctx context.Context, server string) (string, error) {
	return m.agentPresetOptions["server:"+server], nil
}

func (m *mockTmuxOps) SetWindowAgentPreset(ctx context.Context, server, windowID, name string) error {
	m.agentPresetCalls = append(m.agentPresetCalls, "set-window "+windowID+" "+name+" "+server)
	return m.agentPresetErr
}

func (m *mockTmuxOps) UnsetWindowAgentPreset(ctx context.Context, server, windowID string) error {
	m.agentPresetCalls = append(m.agentPresetCalls, "unset-window "+windowID+" "+server)
	return m.agentPresetErr
}

func (m *mockTmuxOps) ListServers(ctx context.Context) ([]string, error) {
	if m.listServersResult != nil {
		return m.listServersResult, nil
	}
	return []string{"default"}, nil
}

func (m *mockTmuxOps) ListSessions(ctx context.Context, server string) ([]tmux.SessionInfo, error) {
	return m.listSessionsResult, nil
}

func (m *mockTmuxOps) setWindowOption(windowID, option, value string) error {
	m.setWindowOptionCalled = true
	m.setWindowOptionWindowID = windowID
	m.setWindowOptionOption = option
	m.setWindowOptionValue = value
	return m.err
}

func (m *mockTmuxOps) unsetWindowOption(windowID, option string) error {
	m.unsetWindowOptionCalled = true
	m.unsetWindowOptionWindowID = windowID
	m.unsetWindowOptionOption = option
	return m.err
}

func (m *mockTmuxOps) ComparePRNudgeState(ctx context.Context, windowID, server, expected, value string) (bool, error) {
	if m.getWindowOptionValue != expected {
		return false, nil
	}
	m.getWindowOptionValue = value
	if value == "" {
		return true, m.unsetWindowOption(windowID, tmux.PRNudgeStateOption)
	}
	return true, m.setWindowOption(windowID, tmux.PRNudgeStateOption, value)
}

func (m *mockTmuxOps) GetSessionOrder(ctx context.Context, server string) ([]string, error) {
	m.getSessionOrderCalled = true
	return m.getSessionOrderResult, m.getSessionOrderErr
}

func (m *mockTmuxOps) ReadServerMarks(ctx context.Context, server string) (tmux.ServerMarks, error) {
	m.rankMu.Lock()
	defer m.rankMu.Unlock()
	if m.readServerMarksErrByServer != nil {
		if err, ok := m.readServerMarksErrByServer[server]; ok && err != nil {
			return tmux.ServerMarks{}, err
		}
	}
	if m.readServerMarksByServer != nil {
		if marks, ok := m.readServerMarksByServer[server]; ok {
			return marks, nil
		}
	}
	return tmux.ServerMarks{}, nil
}

func (m *mockTmuxOps) ClearPaneMode(ctx context.Context, paneID, server string) error {
	m.agentSendMu.Lock()
	defer m.agentSendMu.Unlock()
	m.agentSendCalls = append(m.agentSendCalls, "clear-pane-mode")
	return m.clearPaneModeErr
}

func (m *mockTmuxOps) SetAgentSendBuffer(ctx context.Context, text, server string) error {
	m.agentSendMu.Lock()
	m.agentSendCalls = append(m.agentSendCalls, "set-buffer")
	m.setAgentBufferText = text
	m.setAgentBufferTexts = append(m.setAgentBufferTexts, text)
	hook := m.setAgentBufferHook
	err := m.setAgentBufferErr
	m.agentSendMu.Unlock()
	if hook != nil {
		hook(text)
	}
	return err
}

func (m *mockTmuxOps) PasteAgentSendBuffer(ctx context.Context, paneID, server string) error {
	m.agentSendMu.Lock()
	defer m.agentSendMu.Unlock()
	m.agentSendCalls = append(m.agentSendCalls, "paste-buffer")
	m.pasteAgentPaneID = paneID
	m.pasteAgentPaneIDs = append(m.pasteAgentPaneIDs, paneID)
	return m.pasteAgentBufferErr
}

func (m *mockTmuxOps) PasteAgentSendBufferRaw(ctx context.Context, paneID, server string) error {
	m.agentSendMu.Lock()
	defer m.agentSendMu.Unlock()
	m.agentSendCalls = append(m.agentSendCalls, "paste-buffer-raw")
	m.pasteAgentRawPaneID = paneID
	return m.pasteAgentRawBufferErr
}

func (m *mockTmuxOps) PaneAgentState(context.Context, string, string) (tmux.AgentState, error) {
	return tmux.AgentStateUnknown, nil
}

func (m *mockTmuxOps) SendEnterToPane(ctx context.Context, paneID, server string) error {
	m.agentSendMu.Lock()
	defer m.agentSendMu.Unlock()
	m.agentSendCalls = append(m.agentSendCalls, "send-keys")
	m.sendEnterCalled = true
	m.sendEnterPaneID = paneID
	return m.sendEnterErr
}

func (m *mockTmuxOps) CapturePane(ctx context.Context, paneID string, lines int, server string) (tmux.PaneCapture, error) {
	m.agentSendMu.Lock()
	m.agentSendCalls = append(m.agentSendCalls, "capture-pane")
	idx := m.capturePaneCalls
	m.capturePaneCalls++
	ctxAware := m.capturePaneCtxAware
	capErr := m.capturePaneErr
	var result string
	if idx < len(m.capturePaneResults) {
		result = m.capturePaneResults[idx]
	} else {
		result = m.capturePaneResult
	}
	m.agentSendMu.Unlock()

	if ctxAware {
		<-ctx.Done()
		return tmux.PaneCapture{}, ctx.Err()
	}
	if capErr != nil {
		return tmux.PaneCapture{}, capErr
	}
	return tmux.PaneCapture{Text: result, CursorRow: -1}, nil
}

func newTestRouter(sf SessionFetcher, ops TmuxOps) http.Handler {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	return NewTestRouter(logger, sf, ops, "test-host")
}

func TestSessionsList(t *testing.T) {
	sf := &mockSessionFetcher{
		result: []sessions.ProjectSession{
			{
				Name: "run-kit",
				Windows: []tmux.WindowInfo{
					{Index: 0, Name: "main", WorktreePath: "/home/user/code", Activity: "active", IsActiveWindow: true, FabChange: "260312-abc", FabStage: "apply"},
					{Index: 1, Name: "build", WorktreePath: "/tmp/build", Activity: "idle", IsActiveWindow: false, FabChange: "260312-abc", FabStage: "apply"},
				},
			},
		},
	}

	router := newTestRouter(sf, &mockTmuxOps{})
	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	ct := rec.Header().Get("Content-Type")
	if ct != "application/json" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/json")
	}

	var result []sessions.ProjectSession
	if err := json.NewDecoder(rec.Body).Decode(&result); err != nil {
		t.Fatalf("decode error: %v", err)
	}

	if len(result) != 1 {
		t.Fatalf("len(result) = %d, want 1", len(result))
	}
	if result[0].Name != "run-kit" {
		t.Errorf("result[0].Name = %q, want %q", result[0].Name, "run-kit")
	}
	if len(result[0].Windows) != 2 {
		t.Fatalf("len(windows) = %d, want 2", len(result[0].Windows))
	}
	if result[0].Windows[0].FabChange != "260312-abc" {
		t.Errorf("FabChange = %q, want %q", result[0].Windows[0].FabChange, "260312-abc")
	}
	if result[0].Windows[0].FabStage != "apply" {
		t.Errorf("FabStage = %q, want %q", result[0].Windows[0].FabStage, "apply")
	}
}

// newWakeSeamServer builds a test Server with an SSE hub and one connected
// client on "default", drains the bootstrap snapshot, and returns the server +
// its fetch tracker.
func newWakeSeamServer(t *testing.T, ops TmuxOps) (*Server, *fetchTracker) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	tracker := &fetchTracker{result: map[string][]sessions.ProjectSession{
		"default": {{Name: "s1"}},
	}}
	server := &Server{logger: logger, sessions: tracker, tmux: ops, hostname: "test-host"}
	server.initSSEHub()
	server.sseHub.safetyInterval = 5 * time.Second
	startTestPoll(t, server.sseHub)
	client := &sseClient{ch: make(chan hubEvent, 16), server: "default"}
	server.sseHub.addClient(client)
	t.Cleanup(func() {
		server.sseHub.removeClient(client)
	})
	deadline := time.Now().Add(2 * time.Second)
	for tracker.count.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if tracker.count.Load() == 0 {
		t.Fatal("bootstrap poll pass did not run")
	}
	time.Sleep(50 * time.Millisecond)
	return server, tracker
}

func expectWake(t *testing.T, tracker *fetchTracker, before int64, label string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if tracker.count.Load() > before {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("%s: FetchSessions did not run after a successful mutation (want a wake-driven poll pass; count stayed %d)", label, before)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func expectNoWake(t *testing.T, tracker *fetchTracker, before int64, label string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if got := tracker.count.Load(); got > before {
		t.Fatalf("%s: FetchSessions ran (%d→%d) after a REJECTED mutation (must not wake)", label, before, got)
	}
}
