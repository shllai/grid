package serverboot

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gmux"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/tmux"
)

type lifecycleFakeBackend struct {
	mu           sync.Mutex
	opts         tailnet.BackendOptions
	snap         tailnet.BackendSnapshot
	busCh        chan tailnet.BusEvent
	certGate     chan struct{}
	listeners    []net.Listener
	dialFn       func(ctx context.Context, network, addr string) (net.Conn, error)
	loggedOut    bool
	closed       bool
	enrolledData bool
}

func newLifecycleFakeBackend(opts tailnet.BackendOptions) *lifecycleFakeBackend {
	return &lifecycleFakeBackend{
		opts:  opts,
		busCh: make(chan tailnet.BusEvent, 32),
	}
}

func (b *lifecycleFakeBackend) Start(_ context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opts.StateDir != "" {
		stateFile := filepath.Join(b.opts.StateDir, "tailscaled.state")
		if info, err := os.Stat(stateFile); err == nil && info.Size() > 0 {
			b.enrolledData = true
		}
	}
	return nil
}

func (b *lifecycleFakeBackend) markEnrolledOnDisk() {
	b.mu.Lock()
	dir := b.opts.StateDir
	b.enrolledData = true
	b.mu.Unlock()
	if dir != "" {
		_ = os.WriteFile(filepath.Join(dir, "tailscaled.state"), []byte(`{"enrolled":true}`), 0o600)
	}
}

func (b *lifecycleFakeBackend) setSnap(snap tailnet.BackendSnapshot) {
	b.mu.Lock()
	b.snap = snap
	b.mu.Unlock()
	select {
	case b.busCh <- tailnet.BusEvent{BackendState: snap.BackendState}:
	default:
	}
}

func (b *lifecycleFakeBackend) WatchBus(context.Context) (<-chan tailnet.BusEvent, error) {
	return b.busCh, nil
}

func (b *lifecycleFakeBackend) Status(context.Context) (tailnet.BackendSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snap, nil
}

func (b *lifecycleFakeBackend) StartLoginInteractive(context.Context) error { return nil }

func (b *lifecycleFakeBackend) SetHostname(_ context.Context, h string) error {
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

func (b *lifecycleFakeBackend) EnsureCert(ctx context.Context, _ string) error {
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

func (b *lifecycleFakeBackend) ListenTLS(string, string) (net.Listener, error) {
	ln := &controlledStubListener{closed: make(chan struct{})}
	b.mu.Lock()
	b.listeners = append(b.listeners, ln)
	b.mu.Unlock()
	return ln, nil
}

func (b *lifecycleFakeBackend) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	b.mu.Lock()
	fn := b.dialFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, network, addr)
	}
	return nil, errors.New("dial unconfigured")
}

func (b *lifecycleFakeBackend) WhoIs(context.Context, string) (*tailnet.CallerIdentity, error) {
	return &tailnet.CallerIdentity{UserID: 7, LoginName: "owner@example.com"}, nil
}

func (b *lifecycleFakeBackend) Logout(context.Context) error {
	b.mu.Lock()
	b.loggedOut = true
	b.mu.Unlock()
	return nil
}

func (b *lifecycleFakeBackend) Close() error {
	b.mu.Lock()
	b.closed = true
	for _, ln := range b.listeners {
		_ = ln.Close()
	}
	b.mu.Unlock()
	return nil
}

func generateTestTLSForHost(t *testing.T, dnsName string) (*x509.CertPool, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Grid Lifecycle Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pool, tls.Certificate{
		Certificate: [][]byte{leafDER, caDER},
		PrivateKey:  leafKey,
	}
}

func TestTailnetFullLifecycleIsolatedRealRoutersNoSystemCLINoEngineLaunch(t *testing.T) {
	tmpDir, stateDir, configDir := isolateBootEnv(t)

	// Put trap binaries on PATH to prove ZERO system `tailscale`, `gmuxd`, or `tmux` invocations!
	trapDir := filepath.Join(tmpDir, "trap-bin")
	if err := os.MkdirAll(trapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	trapMarkers := map[string]string{}
	for _, bin := range []string{"tailscale", "gmuxd", "tmux"} {
		marker := filepath.Join(tmpDir, "invoked-"+bin)
		trapMarkers[bin] = marker
		script := fmt.Sprintf("#!/bin/sh\necho invoked > %s\nexit 99\n", marker)
		if err := os.WriteFile(filepath.Join(trapDir, bin), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", trapDir)

	// Remote Router: an isolated real Grid API v2 router behind TLS for `remote-vm.tail1234.ts.net`.
	const remoteFQDN = "remote-vm.tail1234.ts.net"
	certPool, leafCert := generateTestTLSForHost(t, remoteFQDN)

	remoteStoreDir := filepath.Join(tmpDir, "remote-grid-store")
	remoteStore := gridpages.NewIntegratedStore(remoteStoreDir, gridpages.StoreOptions{
		DefaultName:     "Remote VM",
		CanonicalOrigin: "https://" + remoteFQDN,
	})
	defer func() { _ = remoteStore.Close() }()

	remoteRouter, remoteApiSrv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"remote-vm",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	remoteApiSrv.InitGridService(remoteStore, gridpages.NewDefaultMuxManager())

	remoteTLS := httptest.NewUnstartedServer(remoteRouter)
	remoteTLS.TLS = &tls.Config{
		Certificates: []tls.Certificate{leafCert},
		MinVersion:   tls.VersionTLS12,
	}
	remoteTLS.StartTLS()
	defer remoteTLS.Close()
	remoteAddr := remoteTLS.Listener.Addr().String()

	// Write hosts.yaml on local client machine registering the remote VM.
	hostsPath := filepath.Join(configDir, "hosts.yaml")
	if err := os.WriteFile(hostsPath, []byte("version: 2\nhosts:\n  - url: https://"+remoteFQDN+"\n    host_id: host_123456789abc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		backendMu   sync.Mutex
		backends    []*lifecycleFakeBackend
		certGate    = make(chan struct{})
		dialBlocked = make(chan struct{})
		blockDial   atomic.Bool
	)
	newBackendFn := func(opts tailnet.BackendOptions) tailnet.Backend {
		b := newLifecycleFakeBackend(opts)
		backendMu.Lock()
		backends = append(backends, b)
		gen := len(backends)
		b.certGate = certGate
		backendMu.Unlock()

		// Reuse existing enrollment if tailscaled.state already exists on disk!
		if _, err := os.Stat(filepath.Join(opts.StateDir, "tailscaled.state")); err == nil {
			b.snap = tailnet.BackendSnapshot{
				BackendState: "Running",
				FQDN:         opts.Hostname + ".tail1234.ts.net.",
				Tailnet:      "tail1234.ts.net",
				CertDomains:  []string{opts.Hostname + ".tail1234.ts.net"},
				SelfUserID:   7,
				Account:      "owner@example.com",
			}
		} else if gen == 1 {
			b.snap = tailnet.BackendSnapshot{
				BackendState: "NeedsLogin",
				AuthURL:      "https://login.tailscale.com/a/first-enroll",
			}
		}
		b.dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if blockDial.Load() {
				select {
				case <-dialBlocked:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			if addr != remoteFQDN+":443" {
				return nil, fmt.Errorf("unexpected tailnet dial %s", addr)
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, remoteAddr)
		}
		return b
	}

	startLocalGridd := func(t *testing.T) (string, context.CancelFunc, <-chan error) {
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
						o.NewBackend = newBackendFn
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
			t.Fatalf("local gridd exited early: %v", err)
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatal("timed out waiting for local gridd")
		}
		return "", nil, nil
	}

	postLocal := func(t *testing.T, addr, path, body string, withV2 bool) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if withV2 {
			req.Header.Set(api.HeaderAPIVersion, "2")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}
	getTSStatus := func(t *testing.T, addr string) tailnet.Status {
		t.Helper()
		resp, err := http.Get("http://" + addr + "/api/tailscale/status")
		if err != nil {
			t.Fatalf("GET /api/tailscale/status: %v", err)
		}
		defer resp.Body.Close()
		var st tailnet.Status
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatalf("decode tailscale status: %v", err)
		}
		return st
	}

	addr1, cancel1, errCh1 := startLocalGridd(t)
	descPath := filepath.Join(stateDir, "grid", "tailnet-transport.json")

	// 1. V2 write guard: POST /api/settings without X-Grid-Api-Version returns 426.
	r426 := postLocal(t, addr1, "/api/settings", `{"tailscale.enabled":true}`, false)
	_ = r426.Body.Close()
	if r426.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("POST /api/settings without v2 header = %d, want 426", r426.StatusCode)
	}

	// 2. Enable Tailscale with v2 header -> NeedsLogin -> NeedsApproval -> WaitingCert -> Ready.
	rOn := postLocal(t, addr1, "/api/settings", `{"tailscale.enabled":true,"tailscale.hostname":"grid-mac"}`, true)
	_ = rOn.Body.Close()
	if rOn.StatusCode != http.StatusOK {
		t.Fatalf("enable tailscale = %d, want 200", rOn.StatusCode)
	}
	waitForCondition(t, 5*time.Second, "NeedsLogin", func() bool {
		return getTSStatus(t, addr1).State == tailnet.StateNeedsLogin
	})

	backendMu.Lock()
	fb1 := backends[0]
	backendMu.Unlock()

	// Approval wait: NeedsMachineAuth -> CanReachHosts=false, CanReceiveLinks=false.
	fb1.setSnap(tailnet.BackendSnapshot{BackendState: "NeedsMachineAuth"})
	waitForCondition(t, 5*time.Second, "NeedsApproval", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateNeedsApproval && !st.CanReachHosts && !st.CanReceiveLinks
	})

	// Approved -> WaitingCert: CanReachHosts=true (outbound transport ready!), CanReceiveLinks=false!
	fb1.markEnrolledOnDisk()
	fb1.setSnap(tailnet.BackendSnapshot{
		BackendState: "Running",
		FQDN:         "grid-mac.tail1234.ts.net.",
		Tailnet:      "tail1234.ts.net",
		CertDomains:  []string{"grid-mac.tail1234.ts.net"},
		SelfUserID:   7,
		Account:      "owner@example.com",
	})
	waitForCondition(t, 5*time.Second, "WaitingCert with CanReachHosts=true", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateWaitingCert && st.CanReachHosts && !st.CanReceiveLinks
	})

	// Unblock cert -> Ready: both CanReachHosts=true and CanReceiveLinks=true.
	close(certGate)
	waitForCondition(t, 5*time.Second, "Ready", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateReady && st.CanReachHosts && st.CanReceiveLinks && st.CanonicalURL == "https://grid-mac.tail1234.ts.net"
	})

	// 3. Issue a real API v2 write to the REMOTE Grid router through local gridd's private transport!
	tClient := tailnet.NewTransportClient(tailnet.TransportClientOptions{DescriptorPath: descPath})
	remoteHTTP := &http.Client{
		Transport: &http.Transport{
			DialContext: tClient.RoutingDialContext(nil, "tail1234.ts.net"),
			TLSClientConfig: &tls.Config{
				RootCAs:    certPool,
				MinVersion: tls.VersionTLS12,
			},
		},
	}
	getRemoteWS := func() gridv2.ReconciledWorkspace {
		req, _ := http.NewRequest(http.MethodGet, "https://"+remoteFQDN+"/api/grid/workspace", nil)
		req.Header.Set(api.HeaderAPIVersion, "2")
		resp, err := remoteHTTP.Do(req)
		if err != nil {
			t.Fatalf("GET remote workspace through private transport: %v", err)
		}
		defer resp.Body.Close()
		var ws gridv2.ReconciledWorkspace
		if err := json.NewDecoder(resp.Body).Decode(&ws); err != nil {
			t.Fatalf("decode remote workspace: %v", err)
		}
		return ws
	}
	wsRemote0 := getRemoteWS()
	createPageBytes, _ := json.Marshal(gridv2.CreatePageReq{
		ExpectedRev: wsRemote0.Workspace.Rev,
		Title:       "RemotePageOverTransport",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "RemoteSettings"},
	})
	cpReq, _ := http.NewRequest(http.MethodPost, "https://"+remoteFQDN+"/api/grid/pages", bytes.NewReader(createPageBytes))
	cpReq.Header.Set("Content-Type", "application/json")
	cpReq.Header.Set(api.HeaderAPIVersion, "2")
	cpResp, err := remoteHTTP.Do(cpReq)
	if err != nil || cpResp.StatusCode != http.StatusOK {
		t.Fatalf("remote v2 POST /api/grid/pages = (%v, %v)", cpResp, err)
	}
	var createdPage gridv2.CreatePageResp
	_ = json.NewDecoder(cpResp.Body).Decode(&createdPage)
	_ = cpResp.Body.Close()
	if createdPage.Tab.CanonicalURL != "https://"+remoteFQDN+"/"+createdPage.Tab.ID {
		t.Fatalf("remote Tab.CanonicalURL = %q", createdPage.Tab.CanonicalURL)
	}

	// 4. Cancellation: canceled context aborts an in-flight private transport dial promptly.
	blockDial.Store(true)
	cancelCtx, cancelDial := context.WithTimeout(context.Background(), 60*time.Millisecond)
	_, cancelErr := tClient.DialContext(cancelCtx, "tcp", remoteFQDN+":443")
	cancelDial()
	blockDial.Store(false)
	close(dialBlocked)
	if cancelErr == nil {
		t.Fatal("expected error on canceled DialContext")
	}

	// 5. Key expiry: Running -> NeedsLogin clears capabilities, stale AuthURL, and blocks new dials.
	fb1.setSnap(tailnet.BackendSnapshot{BackendState: "NeedsLogin"})
	waitForCondition(t, 5*time.Second, "key expiry drops to NeedsLogin", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateNeedsLogin && !st.CanReachHosts && !st.CanReceiveLinks && st.AuthURL == ""
	})
	remoteHTTP.CloseIdleConnections()
	if _, err := tClient.DialContext(context.Background(), "tcp", remoteFQDN+":443"); err == nil {
		t.Fatal("private transport dialed after key expiry; want fail-closed")
	}

	// Restore Running -> Ready.
	fb1.setSnap(tailnet.BackendSnapshot{
		BackendState: "Running",
		FQDN:         "grid-mac.tail1234.ts.net.",
		Tailnet:      "tail1234.ts.net",
		CertDomains:  []string{"grid-mac.tail1234.ts.net"},
		SelfUserID:   7,
		Account:      "owner@example.com",
	})
	waitForCondition(t, 5*time.Second, "restored Ready after re-login", func() bool {
		return getTSStatus(t, addr1).State == tailnet.StateReady
	})

	// 6. Live rename via v2 API.
	rRen := postLocal(t, addr1, "/api/tailscale/rename", `{"hostname":"grid-mac-renamed"}`, true)
	_ = rRen.Body.Close()
	if rRen.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d, want 200", rRen.StatusCode)
	}
	waitForCondition(t, 5*time.Second, "renamed canonical origin", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateReady && st.CanonicalURL == "https://grid-mac-renamed.tail1234.ts.net"
	})

	// 7. Disable preserves enrolled tailscaled.state, blocks transport (no system fallback), and re-enabling reuses enrollment!
	rOff := postLocal(t, addr1, "/api/settings", `{"tailscale.enabled":false}`, true)
	_ = rOff.Body.Close()
	if rOff.StatusCode != http.StatusOK {
		t.Fatalf("disable = %d, want 200", rOff.StatusCode)
	}
	waitForCondition(t, 5*time.Second, "disabled off", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateOff && !st.CanReachHosts && !st.CanReceiveLinks
	})
	if _, err := os.Stat(filepath.Join(stateDir, "grid", "tsnet", "tailscaled.state")); err != nil {
		t.Fatalf("disable must preserve tailscaled.state: %v", err)
	}
	if _, err := tClient.DialContext(context.Background(), "tcp", remoteFQDN+":443"); err == nil {
		t.Fatal("private transport dialed while disabled; want fail-closed")
	}

	// Re-enable -> reuses existing enrollment directly to StateReady without NeedsLogin!
	rReOn := postLocal(t, addr1, "/api/settings", `{"tailscale.enabled":true}`, true)
	_ = rReOn.Body.Close()
	waitForCondition(t, 5*time.Second, "re-enable reuses enrollment", func() bool {
		st := getTSStatus(t, addr1)
		return st.State == tailnet.StateReady && st.CanonicalURL == "https://grid-mac-renamed.tail1234.ts.net"
	})

	// 8. Local gridd restart: rotates transport descriptor, reuses enrollment, remote Page survives untouched!
	descBeforeRestart, err := tailnet.LoadTransportDescriptor(descPath)
	if err != nil {
		t.Fatalf("load descriptor before restart: %v", err)
	}
	cancel1()
	if err := <-errCh1; err != nil {
		t.Fatalf("local gridd shutdown error: %v", err)
	}

	addr2, cancel2, errCh2 := startLocalGridd(t)
	defer func() {
		cancel2()
		if err := <-errCh2; err != nil {
			t.Errorf("second local gridd shutdown error: %v", err)
		}
	}()

	waitForCondition(t, 5*time.Second, "restarted gridd reuses enrollment to Ready", func() bool {
		return getTSStatus(t, addr2).State == tailnet.StateReady
	})
	descAfterRestart, err := tailnet.LoadTransportDescriptor(descPath)
	if err != nil {
		t.Fatalf("load descriptor after restart: %v", err)
	}
	if descAfterRestart.Token == descBeforeRestart.Token {
		t.Fatal("restarted local gridd reused previous transport token")
	}

	// Remote Page created BEFORE local restart is still intact on the remote server!
	remoteHTTP.CloseIdleConnections()
	wsRemoteAfter := getRemoteWS()
	if _, ok := wsRemoteAfter.Workspace.Tabs[createdPage.Tab.ID]; !ok {
		t.Fatalf("remote tab %s missing after local gridd restart", createdPage.Tab.ID)
	}

	// 9. Logout clears enrolled state in <state>/tsnet and persists tailscale.enabled=false.
	rOut := postLocal(t, addr2, "/api/tailscale/logout", `{}`, true)
	_ = rOut.Body.Close()
	if rOut.StatusCode != http.StatusOK {
		t.Fatalf("logout = %d, want 200", rOut.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "grid", "tsnet", "tailscaled.state")); !os.IsNotExist(err) {
		t.Fatalf("logout must remove tailscaled.state, stat err = %v", err)
	}
	if settings.Load().TailscaleEnabled {
		t.Error("logout must persist tailscale.enabled=false")
	}

	// 10. Verify ZERO system Tailscale CLI invocations and ZERO local engine (gmuxd/tmux) launches!
	for bin, marker := range trapMarkers {
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("forbidden external binary %q was invoked during tailnet lifecycle!", bin)
		}
	}
	if running := gmux.CountActiveSockets(filepath.Join(stateDir, "grid", "mux")); running != 0 {
		t.Errorf("local gmuxd sockets = %d, want 0 (no local engine launch)", running)
	}
}
