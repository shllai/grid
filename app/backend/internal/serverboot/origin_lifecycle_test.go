package serverboot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/tmux"
)

type controlledTailnetBackend struct {
	mu        sync.Mutex
	snap      tailnet.BackendSnapshot
	busCh     chan tailnet.BusEvent
	listeners []net.Listener
	certGate  chan struct{}
}

func newControlledTailnetBackend() *controlledTailnetBackend {
	return &controlledTailnetBackend{
		busCh: make(chan tailnet.BusEvent, 16),
	}
}

func (b *controlledTailnetBackend) setSnapshot(snap tailnet.BackendSnapshot) {
	b.mu.Lock()
	b.snap = snap
	b.mu.Unlock()
	select {
	case b.busCh <- tailnet.BusEvent{}:
	default:
	}
}

func (b *controlledTailnetBackend) Start(context.Context) error { return nil }
func (b *controlledTailnetBackend) WatchBus(context.Context) (<-chan tailnet.BusEvent, error) {
	return b.busCh, nil
}
func (b *controlledTailnetBackend) Status(context.Context) (tailnet.BackendSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snap, nil
}
func (b *controlledTailnetBackend) StartLoginInteractive(context.Context) error { return nil }
func (b *controlledTailnetBackend) SetHostname(_ context.Context, h string) error {
	b.mu.Lock()
	b.snap.FQDN = h + ".tail1234.ts.net."
	b.snap.CertDomains = []string{h + ".tail1234.ts.net"}
	b.mu.Unlock()
	select {
	case b.busCh <- tailnet.BusEvent{}:
	default:
	}
	return nil
}
func (b *controlledTailnetBackend) EnsureCert(ctx context.Context, _ string) error {
	b.mu.Lock()
	gate := b.certGate
	b.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (b *controlledTailnetBackend) ListenTLS(string, string) (net.Listener, error) {
	ln := &controlledStubListener{closed: make(chan struct{})}
	b.mu.Lock()
	b.listeners = append(b.listeners, ln)
	b.mu.Unlock()
	return ln, nil
}
func (b *controlledTailnetBackend) Dial(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("dial unused in test")
}
func (b *controlledTailnetBackend) WhoIs(context.Context, string) (*tailnet.CallerIdentity, error) {
	return &tailnet.CallerIdentity{UserID: 1, LoginName: "owner@example.com"}, nil
}
func (b *controlledTailnetBackend) Logout(context.Context) error { return nil }
func (b *controlledTailnetBackend) Close() error {
	b.mu.Lock()
	for _, ln := range b.listeners {
		_ = ln.Close()
	}
	b.mu.Unlock()
	return nil
}

type controlledStubListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *controlledStubListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}
func (l *controlledStubListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *controlledStubListener) Addr() net.Addr { return &net.TCPAddr{} }

func isolateBootEnv(t *testing.T) (tmpDir, stateDir, configDir string) {
	t.Helper()
	tmpDir = t.TempDir()
	stateDir = filepath.Join(tmpDir, "state")
	configDir = filepath.Join(tmpDir, "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv(settings.ConfigDirEnv, configDir)
	t.Setenv("TMUX_TMPDIR", filepath.Join(tmpDir, "tmux"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GRID_PORT", "")
	t.Setenv("GRID_HOST", "127.0.0.1")
	return tmpDir, stateDir, configDir
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func getWorkspaceJSON(t *testing.T, addr string) gridv2.ReconciledWorkspace {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/grid/workspace", nil)
	req.Header.Set(api.HeaderAPIVersion, "2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/grid/workspace: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/grid/workspace = %d (%s)", resp.StatusCode, string(raw))
	}
	var out gridv2.ReconciledWorkspace
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode workspace: %v", err)
	}
	return out
}

func getHealthJSON(t *testing.T, addr string) map[string]any {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	return out
}

func resolveStatus(t *testing.T, addr, target string) (int, gridv2.ResolvedTab) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/grid/resolve?target="+url.QueryEscape(target), nil)
	req.Header.Set(api.HeaderAPIVersion, "2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/grid/resolve: %v", err)
	}
	defer resp.Body.Close()
	var out gridv2.ResolvedTab
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRunFailsVisiblyOnInvalidExplicitCanonicalOrigin(t *testing.T) {
	_, _, configDir := isolateBootEnv(t)
	if err := os.WriteFile(
		filepath.Join(configDir, "config.yaml"),
		[]byte("canonical_origin: \"http://insecure.example.org\"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	err := Run(context.Background(), Options{
		Version:    "dev",
		ServerMode: api.ServerModeHeadless,
		BindAddr:   "127.0.0.1:0",
		Hooks: Hooks{
			TmuxVersionProbe: func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
		},
	})
	if err == nil {
		t.Fatal("Run() succeeded with invalid canonical_origin, want visible startup error")
	}
	if !strings.Contains(err.Error(), "canonical_origin") || !strings.Contains(err.Error(), "https") {
		t.Fatalf("Run() error = %q, want clear canonical_origin HTTPS validation message", err.Error())
	}
}

func TestRunDelayedTailscaleReadinessRenameFallbackOverrideAndRestart(t *testing.T) {
	_, stateDir, configDir := isolateBootEnv(t)

	// Pre-seed state.db with a stale persisted canonical_origin from a prior run.
	gridDir := filepath.Join(stateDir, "grid", "grid")
	preStore := gridpages.NewIntegratedStore(gridDir, gridpages.StoreOptions{
		DefaultName:     "boot-origin-host",
		CanonicalOrigin: "https://stale-from-previous-run.example.org",
	})
	if _, err := preStore.HostID(context.Background()); err != nil {
		t.Fatalf("seed preStore: %v", err)
	}
	if err := preStore.Close(); err != nil {
		t.Fatalf("close preStore: %v", err)
	}

	// Enable Tailscale in config.yaml, with controlled backend starting NOT ready yet.
	if err := os.WriteFile(
		filepath.Join(configDir, "config.yaml"),
		[]byte("tailscale.enabled: true\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	backend := newControlledTailnetBackend()
	backend.snap = tailnet.BackendSnapshot{BackendState: "Starting"}
	certGate := make(chan struct{})
	backend.certGate = certGate

	startServer := func(t *testing.T) (string, context.CancelFunc, <-chan error) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		readyCh := make(chan string, 1)
		errCh := make(chan error, 1)
		go func() {
			errCh <- Run(ctx, Options{
				Version:    "dev",
				ServerMode: api.ServerModeHeadless,
				BindAddr:   "127.0.0.1:0",
				Hooks: Hooks{
					TmuxVersionProbe:       func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
					TailscaleWatchInterval: 40 * time.Millisecond,
					TailscaleOptions: func(o *tailnet.ManagerOptions) {
						o.NewBackend = func(tailnet.BackendOptions) tailnet.Backend { return backend }
						o.ShutdownTimeout = time.Second
					},
					OnServerReady: func(_ context.Context, addr string, _ *api.Server) {
						readyCh <- addr
					},
				},
			})
		}()
		select {
		case addr := <-readyCh:
			return addr, cancel, errCh
		case err := <-errCh:
			cancel()
			t.Fatalf("Run exited early: %v", err)
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatal("timed out waiting for server ready")
		}
		return "", nil, nil
	}

	addr, cancel1, errCh1 := startServer(t)

	// 1. At startup before Tailscale is ready: stale persisted origin MUST be cleared!
	ws0 := getWorkspaceJSON(t, addr)
	if ws0.Workspace.CanonicalOrigin != "" {
		t.Fatalf("startup canonical_origin = %q, want empty (stale cleared)", ws0.Workspace.CanonicalOrigin)
	}
	// Create a Page + Tab while host has no origin -> ID-only.
	createBody, _ := json.Marshal(gridv2.CreatePageReq{
		ExpectedRev: ws0.Workspace.Rev,
		Title:       "PageOne",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Prefs"},
	})
	cReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/grid/pages", bytes.NewReader(createBody))
	cReq.Header.Set("Content-Type", "application/json")
	cReq.Header.Set(api.HeaderAPIVersion, "2")
	cResp, err := http.DefaultClient.Do(cReq)
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("create page failed: err=%v status=%v", err, cResp)
	}
	var created gridv2.CreatePageResp
	_ = json.NewDecoder(cResp.Body).Decode(&created)
	cResp.Body.Close()
	tabID := created.Tab.ID
	if created.Tab.CanonicalURL != "" {
		t.Fatalf("fresh host Tab.CanonicalURL = %q, want empty", created.Tab.CanonicalURL)
	}
	if code, _ := resolveStatus(t, addr, "https://stale-from-previous-run.example.org/"+tabID); code != http.StatusNotFound {
		t.Fatalf("stale origin resolved with %d, want 404", code)
	}

	// 2. Delayed Tailscale readiness arrives after startup -> state.db, health, handoff, resolve all sync without restart!
	backend.setSnapshot(tailnet.BackendSnapshot{
		BackendState: "Running",
		FQDN:         "hk-alpha.tail1234.ts.net.",
		CertDomains:  []string{"hk-alpha.tail1234.ts.net"},
		SelfUserID:   1,
	})
	close(certGate)

	wantAlpha := "https://hk-alpha.tail1234.ts.net"
	waitForCondition(t, 5*time.Second, "delayed Tailscale readiness sync", func() bool {
		ws := getWorkspaceJSON(t, addr)
		return ws.Workspace.CanonicalOrigin == wantAlpha && ws.Workspace.Tabs[tabID].CanonicalURL == wantAlpha+"/"+tabID
	})
	if h := getHealthJSON(t, addr); h["canonicalUrl"] != wantAlpha || h["canonicalOriginSource"] != "tsnet" {
		t.Fatalf("health after delayed readiness = %+v", h)
	}
	if code, resolved := resolveStatus(t, addr, wantAlpha+"/"+tabID); code != http.StatusOK || resolved.TabID != tabID {
		t.Fatalf("resolve(alpha) = (%d, %+v)", code, resolved)
	}
	hoResp, err := http.Get("http://" + addr + "/" + tabID)
	if err != nil || hoResp.StatusCode != http.StatusOK {
		t.Fatalf("handoff after delayed readiness = (%v, %v)", hoResp, err)
	}
	hoBody, _ := io.ReadAll(hoResp.Body)
	hoResp.Body.Close()
	if !strings.Contains(string(hoBody), url.QueryEscape(wantAlpha+"/"+tabID)) {
		t.Fatalf("handoff HTML missing alpha URL:\n%s", string(hoBody))
	}

	// 3. Explicit canonical_origin via live config.yaml edit overrides ready Tailscale (with nondefault port).
	wantExplicit := "https://custom-host.example.org:8443"
	if err := os.WriteFile(
		filepath.Join(configDir, "config.yaml"),
		[]byte("tailscale.enabled: true\ncanonical_origin: \""+wantExplicit+"\"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, "live config.yaml canonical_origin override", func() bool {
		ws := getWorkspaceJSON(t, addr)
		return ws.Workspace.CanonicalOrigin == wantExplicit && ws.Workspace.Tabs[tabID].CanonicalURL == wantExplicit+"/"+tabID
	})
	if code, _ := resolveStatus(t, addr, wantAlpha+"/"+tabID); code != http.StatusNotFound {
		t.Fatalf("old tsnet origin resolved while explicit override active: %d, want 404", code)
	}
	if code, _ := resolveStatus(t, addr, wantExplicit+"/"+tabID); code != http.StatusOK {
		t.Fatalf("explicit origin resolve = %d, want 200", code)
	}

	// 4. Move the Tab to a new Page, then restart gridd -> exact HTTPS URL still resolves on new Page!
	wsBeforeMove := getWorkspaceJSON(t, addr)
	moveBody, _ := json.Marshal(gridv2.MoveTabReq{
		ExpectedRev: wsBeforeMove.Workspace.Rev,
		Target: gridv2.TabMoveTarget{
			Mode:      gridv2.MoveNewPage,
			PageTitle: "MovedPage",
		},
	})
	mReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/grid/tabs/"+tabID+"/move", bytes.NewReader(moveBody))
	mReq.Header.Set("Content-Type", "application/json")
	mReq.Header.Set(api.HeaderAPIVersion, "2")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("move tab failed: err=%v status=%v", err, mResp)
	}
	var moved gridv2.MoveTabResp
	_ = json.NewDecoder(mResp.Body).Decode(&moved)
	mResp.Body.Close()
	if moved.Tab.CanonicalURL != wantExplicit+"/"+tabID {
		t.Fatalf("moved Tab.CanonicalURL = %q, want %q", moved.Tab.CanonicalURL, wantExplicit+"/"+tabID)
	}

	// Verify Run 1 published tailnet-transport.json and removed it cleanly on shutdown.
	descPath := filepath.Join(stateDir, "grid", "tailnet-transport.json")
	desc1, err := tailnet.LoadTransportDescriptor(descPath)
	if err != nil {
		t.Fatalf("LoadTransportDescriptor during Run 1: %v", err)
	}

	// Restart gridd cleanly.
	cancel1()
	if err := <-errCh1; err != nil {
		t.Fatalf("first Run shutdown error: %v", err)
	}
	if _, err := os.Stat(descPath); !os.IsNotExist(err) {
		t.Fatalf("tailnet-transport.json persisted after clean shutdown: err=%v", err)
	}

	backend = newControlledTailnetBackend()
	backend.snap = tailnet.BackendSnapshot{
		BackendState: "Running",
		FQDN:         "hk-alpha.tail1234.ts.net.",
		CertDomains:  []string{"hk-alpha.tail1234.ts.net"},
		SelfUserID:   1,
	}

	addr2, cancel2, errCh2 := startServer(t)
	defer func() {
		cancel2()
		if err := <-errCh2; err != nil {
			t.Errorf("second Run shutdown error: %v", err)
		}
	}()

	desc2, err := tailnet.LoadTransportDescriptor(descPath)
	if err != nil {
		t.Fatalf("LoadTransportDescriptor during Run 2: %v", err)
	}
	if desc2.Token == desc1.Token {
		t.Fatal("restarted gridd reused previous tailnet-transport.json token")
	}

	// After restart: exact HTTPS URL still resolves onto MovedPage!
	code, resolvedAfterRestart := resolveStatus(t, addr2, wantExplicit+"/"+tabID)
	if code != http.StatusOK || resolvedAfterRestart.PageID != moved.TargetPageID || resolvedAfterRestart.TabID != tabID {
		t.Fatalf("resolve after move+restart = (%d, %+v), want page %q tab %q", code, resolvedAfterRestart, moved.TargetPageID, tabID)
	}

	// 5. Remove explicit canonical_origin via POST /api/settings -> returns to ready Tailscale discovery!
	patchReq, _ := http.NewRequest(http.MethodPost, "http://"+addr2+"/api/settings", bytes.NewBufferString(`{"canonical_origin":null}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.Header.Set(api.HeaderAPIVersion, "2")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("clear canonical_origin failed: err=%v resp=%v", err, patchResp)
	}
	patchResp.Body.Close()

	waitForCondition(t, 5*time.Second, "return to Tailscale discovery", func() bool {
		ws := getWorkspaceJSON(t, addr2)
		return ws.Workspace.CanonicalOrigin == wantAlpha
	})
	if code, _ := resolveStatus(t, addr2, wantExplicit+"/"+tabID); code != http.StatusNotFound {
		t.Fatalf("removed explicit origin still resolved: %d", code)
	}

	// 6. Disable embedded tsnet -> drops cleanly to ID-only (never falls back to system Tailscale Serve).
	offReq, _ := http.NewRequest(http.MethodPost, "http://"+addr2+"/api/settings", bytes.NewBufferString(`{"tailscale.enabled":false}`))
	offReq.Header.Set("Content-Type", "application/json")
	offReq.Header.Set(api.HeaderAPIVersion, "2")
	offResp, err := http.DefaultClient.Do(offReq)
	if err != nil || offResp.StatusCode != http.StatusOK {
		t.Fatalf("disable tailscale failed: err=%v resp=%v", err, offResp)
	}
	offResp.Body.Close()

	waitForCondition(t, 5*time.Second, "drop cleanly to ID-only after disabling tsnet", func() bool {
		ws := getWorkspaceJSON(t, addr2)
		return ws.Workspace.CanonicalOrigin == "" && ws.Workspace.Tabs[tabID].CanonicalURL == ""
	})
	if code, _ := resolveStatus(t, addr2, wantAlpha+"/"+tabID); code != http.StatusNotFound {
		t.Fatalf("disabled tsnet origin still resolved: %d", code)
	}
	if code, resolved := resolveStatus(t, addr2, tabID); code != http.StatusOK || resolved.TabID != tabID {
		t.Fatalf("bare tab_id resolve after disabling tsnet = (%d, %+v)", code, resolved)
	}
}
