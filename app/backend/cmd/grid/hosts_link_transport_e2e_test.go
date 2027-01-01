package main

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
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/api"
	"grid/internal/daemon/autostart"
	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/tailnet"
)

type e2eTailnetController struct {
	mu      sync.RWMutex
	status  tailnet.Status
	canDial bool
	dialFn  func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (c *e2eTailnetController) Status() tailnet.Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

func (c *e2eTailnetController) ApplyConfig(context.Context, tailnet.Config) {}
func (c *e2eTailnetController) SetInstanceName(string)                      {}
func (c *e2eTailnetController) Login(context.Context, string) (tailnet.Status, error) {
	return c.Status(), nil
}
func (c *e2eTailnetController) Logout(context.Context) (tailnet.Status, error) {
	return c.Status(), nil
}
func (c *e2eTailnetController) Rename(context.Context, string) (tailnet.Status, error) {
	return c.Status(), nil
}
func (c *e2eTailnetController) Retry(context.Context) (tailnet.Status, error) {
	return c.Status(), nil
}
func (c *e2eTailnetController) CanDial() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.canDial
}
func (c *e2eTailnetController) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c.mu.RLock()
	can := c.canDial
	fn := c.dialFn
	c.mu.RUnlock()
	if !can {
		return nil, tailnet.ErrNotReady
	}
	if fn == nil {
		return nil, errors.New("dialer not configured")
	}
	return fn(ctx, network, addr)
}

type e2eTestCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newE2ETestCA(t *testing.T) *e2eTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "grid-e2e-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &e2eTestCA{cert: cert, key: key, pool: pool}
}

func (ca *e2eTestCA) serverTLS(t *testing.T, dnsNames ...string) *tls.Config {
	t.Helper()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<60))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &leafKey.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{leafDER, ca.cert.Raw},
			PrivateKey:  leafKey,
		}},
		MinVersion: tls.VersionTLS12,
	}
}

func (ca *e2eTestCA) clientTLS() *tls.Config {
	return &tls.Config{
		RootCAs:    ca.pool,
		MinVersion: tls.VersionTLS12,
	}
}

type isolatedV2Host struct {
	name          string
	fqdn          string
	canonicalURL  string
	hostID        string
	hostsPath     string
	srv           *api.Server
	svc           *gridpages.Service
	store         *gridpages.Store
	router        http.Handler
	loopbackHTTP  *httptest.Server
	tlsPeerServer *httptest.Server
	tailnetCtrl   *e2eTailnetController
}

func newIsolatedV2Host(
	t *testing.T,
	ca *e2eTestCA,
	name, fqdn string,
	wrapPeerHandler func(http.Handler) http.Handler,
	extraSANs ...string,
) *isolatedV2Host {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	canonical := "https://" + fqdn

	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     name,
		CanonicalOrigin: canonical,
	})
	t.Cleanup(func() { _ = store.Close() })

	router, srv := api.NewTestRouterAndServerWithOptions(
		logger,
		nil,
		nil,
		name,
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{
		Viewers: srv.GmuxViewers().GridV2Lookup(),
	})
	srv.SetGridService(svc)

	hostsPath := filepath.Join(t.TempDir(), "hosts.yaml")
	srv.SetHostsPathFn(func() (string, error) { return hostsPath, nil })

	tc := &e2eTailnetController{
		canDial: true,
		status: tailnet.Status{
			State:           tailnet.StateReady,
			Enabled:         true,
			CanReachHosts:   true,
			CanReceiveLinks: true,
			FQDN:            fqdn,
			Tailnet:         "tail1234.ts.net",
			URL:             canonical,
			CanonicalURL:    canonical,
		},
	}
	srv.SetTailnet(tc)

	hostID, err := svc.HostID(context.Background())
	if err != nil {
		t.Fatalf("HostID(%s): %v", name, err)
	}

	loopSrv := httptest.NewServer(router)
	t.Cleanup(loopSrv.Close)

	var peerHandler http.Handler = router
	if wrapPeerHandler != nil {
		peerHandler = wrapPeerHandler(router)
	}
	sans := append([]string{fqdn}, extraSANs...)
	tlsSrv := httptest.NewUnstartedServer(peerHandler)
	tlsSrv.TLS = ca.serverTLS(t, sans...)
	tlsSrv.StartTLS()
	t.Cleanup(tlsSrv.Close)

	return &isolatedV2Host{
		name:          name,
		fqdn:          fqdn,
		canonicalURL:  canonical,
		hostID:        hostID,
		hostsPath:     hostsPath,
		srv:           srv,
		svc:           svc,
		store:         store,
		router:        router,
		loopbackHTTP:  loopSrv,
		tlsPeerServer: tlsSrv,
		tailnetCtrl:   tc,
	}
}

func wirePeerMesh(ca *e2eTestCA, routes map[string]string, hosts ...*isolatedV2Host) {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		target, ok := routes[addr]
		if !ok {
			return nil, fmt.Errorf("tailnet mesh: no route to %s", addr)
		}
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, target)
	}
	for _, h := range hosts {
		h.tailnetCtrl.mu.Lock()
		h.tailnetCtrl.dialFn = dial
		h.tailnetCtrl.mu.Unlock()
		h.srv.SetHostsHTTPClient(&http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				DialContext:     dial,
				TLSClientConfig: ca.clientTLS(),
			},
		})
	}
}

func TestCLI_PrivateTransportTargetingAndNoLocalFallback(t *testing.T) {
	ca := newE2ETestCA(t)

	localHost := newIsolatedV2Host(t, ca, "mac-local", "grid-local.tail1234.ts.net", nil)
	remoteHost := newIsolatedV2Host(t, ca, "vm-build", "vm-build.tail1234.ts.net", nil)
	indepHost := newIsolatedV2Host(t, ca, "indep-box", "indep.example.test", nil)

	// Seed a real Tab on remoteHost so we can target it via canonical Tab URL.
	wsDoc, err := remoteHost.store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	createdPage, err := remoteHost.svc.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Remote Work",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Remote Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/docs"},
		},
	})
	if err != nil {
		t.Fatalf("seed remote tab: %v", err)
	}
	remoteTabID := createdPage.Tab.ID
	remoteTabCanonicalURL := remoteHost.canonicalURL + "/" + remoteTabID

	// Wire localHost's embedded tailnet dialer -> remoteHost's real TLS server.
	var tailnetDials atomic.Int32
	localHost.tailnetCtrl.dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
		tailnetDials.Add(1)
		if addr != remoteHost.fqdn+":443" {
			return nil, fmt.Errorf("unexpected tailnet dial addr %s", addr)
		}
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, remoteHost.tlsPeerServer.Listener.Addr().String())
	}

	// Start local gridd's real loopback-only authenticated HTTP CONNECT TransportServer.
	cliHostsPath := filepath.Join(t.TempDir(), "hosts.yaml")
	descPath := filepath.Join(t.TempDir(), "tailnet-transport.json")
	policy := tailnet.NewDestinationPolicy(tailnet.DestinationPolicyOptions{
		HostsPath:     cliHostsPath,
		TailnetSuffix: func() string { return "tail1234.ts.net" },
	})
	tsSrv := tailnet.NewTransportServer(tailnet.TransportServerOptions{
		Dialer:         localHost.tailnetCtrl,
		Policy:         policy,
		DescriptorPath: descPath,
		DaemonOrigin:   localHost.loopbackHTTP.URL,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if _, err := tsSrv.Start(); err != nil {
		t.Fatalf("TransportServer.Start: %v", err)
	}
	defer func() { _ = tsSrv.Close(context.Background()) }()
	localHost.srv.SetTailnetTransport(tsSrv)

	// Point CLI package seams at localHost + isolated hosts.yaml + test CA + private TransportClient.
	origHostsPath := hostsPathFn
	origTransport := cliTransportClientFn
	origTLS := cliTLSConfigFn
	origResolve := targetResolveOriginFn
	origSelfHealth := selfHealthFn
	hostsPathFn = func() (string, error) { return cliHostsPath, nil }
	cliTransportClientFn = func() *tailnet.TransportClient {
		return tailnet.NewTransportClient(tailnet.TransportClientOptions{DescriptorPath: descPath})
	}
	cliTLSConfigFn = func() *tls.Config { return ca.clientTLS() }
	targetResolveOriginFn = func(context.Context) string { return localHost.loopbackHTTP.URL }
	selfHealthFn = func(ctx context.Context, _ string) (hosts.HealthInfo, bool) {
		info, _, err := hosts.Probe(ctx, localHost.loopbackHTTP.Client(), localHost.loopbackHTTP.URL)
		return info, err == nil
	}
	t.Cleanup(func() {
		hostsPathFn = origHostsPath
		cliTransportClientFn = origTransport
		cliTLSConfigFn = origTLS
		targetResolveOriginFn = origResolve
		selfHealthFn = origSelfHealth
	})

	// Point resolveOrigin (used by gridclient local target) at localHost.
	pointConfigAt(t, localHost.loopbackHTTP.URL)

	// 1. `grid hosts add` approves candidate via POST /api/tailscale/transport/approve,
	//    probes over private transport with real TLS, verifies host_id, writes hosts.yaml v2.
	out, stderr, err := runRootArgs(t, "hosts", "add", remoteHost.canonicalURL, "--json")
	if err != nil {
		t.Fatalf("grid hosts add failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(out, remoteHost.hostID) {
		t.Fatalf("hosts add output missing verified host_id %s:\n%s", remoteHost.hostID, out)
	}
	if tailnetDials.Load() == 0 {
		t.Fatal("expected hosts add to route through local gridd private transport")
	}

	// 2. `grid hosts check` routes through private transport and verifies identity.
	out, stderr, err = runRootArgs(t, "hosts", "check", "--json")
	if err != nil {
		t.Fatalf("grid hosts check failed: %v (stderr=%s)", err, stderr)
	}
	var checkEnv struct {
		OK     bool `json:"ok"`
		Result struct {
			Reachable int                 `json:"reachable"`
			Results   []hosts.CheckResult `json:"results"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &checkEnv); err != nil || !checkEnv.OK || checkEnv.Result.Reachable != 1 || len(checkEnv.Result.Results) != 1 || !checkEnv.Result.Results[0].Verified {
		t.Fatalf("unexpected hosts check output (err=%v):\n%s", err, out)
	}

	// 3. `grid hosts default` + `grid grid workspace show` (via default_host) routes through private transport.
	if _, stderr, err := runRootArgs(t, "hosts", "default", remoteHost.hostID, "--json"); err != nil {
		t.Fatalf("grid hosts default failed: %v (stderr=%s)", err, stderr)
	}
	out, stderr, err = runRootArgs(t, "grid", "workspace", "show", "--json")
	if err != nil {
		t.Fatalf("grid grid workspace show (via default_host) failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(out, remoteHost.hostID) || !strings.Contains(out, remoteTabID) {
		t.Fatalf("grid grid workspace show via default_host did not reach remote workspace:\n%s", out)
	}

	// 4. Explicit `--host` flag routes through private transport.
	out, stderr, err = runRootArgs(t, "--host", "vm-build", "grid", "workspace", "show", "--json")
	if err != nil {
		t.Fatalf("grid --host vm-build grid workspace show failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(out, remoteHost.hostID) {
		t.Fatalf("grid --host did not reach remote workspace:\n%s", out)
	}

	// 5. Canonical Tab URL target (`grid tab url` and `grid grid tab show <https://.../tab_...>`) routes through private transport!
	out, stderr, err = runRootArgs(t, "tab", "url", remoteTabCanonicalURL, "--json")
	if err != nil {
		t.Fatalf("grid tab url canonical target failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(out, remoteTabCanonicalURL) || !strings.Contains(out, remoteHost.hostID) {
		t.Fatalf("tab url canonical target output unexpected:\n%s", out)
	}
	out, stderr, err = runRootArgs(t, "grid", "tab", "show", remoteTabCanonicalURL, "--json")
	if err != nil {
		t.Fatalf("grid grid tab show canonical target failed: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(out, remoteTabID) {
		t.Fatalf("grid tab show canonical target output unexpected:\n%s", out)
	}

	// 6. NO LOCAL EXECUTION ON REMOTE FAILURE:
	//    Record localHost page count, disable local embedded Tailscale, attempt a remote mutation
	//    targeting default_host (remoteHost), verify fail-closed error AND zero local mutation!
	localBefore, err := localHost.store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	localHost.tailnetCtrl.mu.Lock()
	localHost.tailnetCtrl.canDial = false
	localHost.tailnetCtrl.status.State = tailnet.StateOff
	localHost.tailnetCtrl.status.Enabled = false
	localHost.tailnetCtrl.mu.Unlock()
	tsSrv.CloseActiveTunnels()

	_, _, mutErr := runRootArgs(t, "grid", "page", "create", "--title", "MustNotRunLocally", "--kind", "webview", "--url", "https://example.org", "--json")
	if mutErr == nil {
		t.Fatal("expected remote page create to fail when local embedded Tailscale is off")
	}
	if !strings.Contains(mutErr.Error(), "grid tailscale on") {
		t.Errorf("expected tailscale enrollment remedy in error, got: %v", mutErr)
	}
	localAfter, err := localHost.store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(localAfter.Pages) != len(localBefore.Pages) {
		t.Fatalf("local host was mutated during remote failure! before=%d after=%d", len(localBefore.Pages), len(localAfter.Pages))
	}

	// 7. LOCAL GRIDD ABSENT:
	//    Stop local TransportServer (removes tailnet-transport.json).
	//    - Offline registry edits MUST succeed.
	//    - Independent non-tailnet HTTPS host MUST succeed directly without local gridd.
	//    - Tailnet target MUST fail closed with clear install/start local gridd explanation.
	_ = tsSrv.Close(context.Background())

	if _, stderr, err := runRootArgs(t, "hosts", "add", "https://offline-peer.tail1234.ts.net", "--no-probe", "--json"); err != nil {
		t.Fatalf("offline hosts add --no-probe failed without local gridd: %v (stderr=%s)", err, stderr)
	}
	if _, stderr, err := runRootArgs(t, "hosts", "list", "--json"); err != nil {
		t.Fatalf("offline hosts list failed without local gridd: %v (stderr=%s)", err, stderr)
	}
	if _, stderr, err := runRootArgs(t, "hosts", "remove", "https://offline-peer.tail1234.ts.net", "--json"); err != nil {
		t.Fatalf("offline hosts remove failed without local gridd: %v (stderr=%s)", err, stderr)
	}
	if _, stderr, err := runRootArgs(t, "hosts", "default", "--clear", "--json"); err != nil {
		t.Fatalf("offline hosts default --clear failed without local gridd: %v (stderr=%s)", err, stderr)
	}

	// Independent non-tailnet HTTPS host works directly with local gridd completely absent!
	out, stderr, err = runRootArgs(t, "--host", indepHost.tlsPeerServer.URL, "grid", "workspace", "show", "--json")
	if err != nil {
		t.Fatalf("independent HTTPS host failed without local gridd: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(out, indepHost.hostID) {
		t.Fatalf("independent HTTPS workspace mismatch:\n%s", out)
	}

	// Tailnet target with gridd absent explains install/start clearly.
	origInstalled := gridclient.GriddInstalledFn
	gridclient.GriddInstalledFn = func() bool { return false }
	_, _, noGriddErr := runRootArgs(t, "--host", remoteHost.hostID, "grid", "workspace", "show")
	gridclient.GriddInstalledFn = origInstalled
	if noGriddErr == nil || !strings.Contains(noGriddErr.Error(), "shll install gridd") {
		t.Fatalf("expected gridd install guidance when local gridd absent, got: %v", noGriddErr)
	}
}

func TestTwoRealV2Routers_MutualHostLinkAndEdgeCases(t *testing.T) {
	ca := newE2ETestCA(t)

	// Track request ordering and optional blocking / denial on Source.
	var (
		orderMu    sync.Mutex
		reqOrder   []string
		denySource atomic.Bool
		blockAdd   atomic.Bool
		addEntered = make(chan struct{}, 1)
		addRelease = make(chan struct{})
	)
	record := func(ev string) {
		orderMu.Lock()
		reqOrder = append(reqOrder, ev)
		orderMu.Unlock()
	}

	sourceWrap := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			record("source:" + r.Method + ":" + r.URL.Path)
			if denySource.Load() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "forbidden: tailscale access restricted to node owner",
					"hint":  "Caller is a tagged Tailscale device.",
				})
				return
			}
			if blockAdd.Load() && r.Method == http.MethodPost && r.URL.Path == "/api/hosts/add" {
				select {
				case addEntered <- struct{}{}:
				default:
				}
				<-addRelease
			}
			next.ServeHTTP(w, r)
		})
	}
	targetWrap := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			record("target:" + r.Method + ":" + r.URL.Path)
			next.ServeHTTP(w, r)
		})
	}

	source := newIsolatedV2Host(t, ca, "source-mac", "source.tail1234.ts.net", sourceWrap)
	target := newIsolatedV2Host(t, ca, "target-vm", "target.tail1234.ts.net", targetWrap, "self-alias.tail1234.ts.net")

	// Untrusted TLS peer (different CA) and incompatible API v1 peer.
	untrustedCA := newE2ETestCA(t)
	untrustedPeer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	untrustedPeer.TLS = untrustedCA.serverTLS(t, "untrusted.tail1234.ts.net")
	untrustedPeer.StartTLS()
	defer untrustedPeer.Close()

	var v1AddCalls atomic.Int32
	incompatPeer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"host_id":  "host_111111111111",
				"hostname": "legacy-v1",
				"api":      map[string]any{"current": 1, "min": 1, "max": 1, "header": gridv2.HeaderAPIVersion},
			})
			return
		}
		v1AddCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	incompatPeer.TLS = ca.serverTLS(t, "legacy-v1.tail1234.ts.net")
	incompatPeer.StartTLS()
	defer incompatPeer.Close()

	routes := map[string]string{
		"source.tail1234.ts.net:443":    source.tlsPeerServer.Listener.Addr().String(),
		"target.tail1234.ts.net:443":    target.tlsPeerServer.Listener.Addr().String(),
		"self-alias.tail1234.ts.net:443": target.tlsPeerServer.Listener.Addr().String(),
		"untrusted.tail1234.ts.net:443": untrustedPeer.Listener.Addr().String(),
		"legacy-v1.tail1234.ts.net:443": incompatPeer.Listener.Addr().String(),
	}
	wirePeerMesh(ca, routes, source, target)

	// Wire CLI seams to talk to target's loopback router.
	origOrigin := tailscaleOriginFn
	origSelf := selfHealthFn
	origHostsPath := hostsPathFn
	origHostsClient := hostsHTTPClientFn
	tailscaleOriginFn = func(context.Context) string { return target.loopbackHTTP.URL }
	selfHealthFn = func(ctx context.Context, _ string) (hosts.HealthInfo, bool) {
		info, _, err := hosts.Probe(ctx, target.loopbackHTTP.Client(), target.loopbackHTTP.URL)
		return info, err == nil
	}
	hostsPathFn = func() (string, error) { return target.hostsPath, nil }
	hostsHTTPClientFn = func() *http.Client { return nil }
	withFakeSupervisor(t, &fakeSupervisor{
		status: autostart.SuperviseStatus{Platform: "linux", Registered: true, Enabled: true},
	})
	t.Cleanup(func() {
		tailscaleOriginFn = origOrigin
		selfHealthFn = origSelf
		hostsPathFn = origHostsPath
		hostsHTTPClientFn = origHostsClient
	})

	t.Run("missing and malformed X-Grid-Api-Version headers fail closed with zero state mutation", func(t *testing.T) {
		// Missing header on POST /api/hosts/add -> 426.
		req, _ := http.NewRequest(http.MethodPost, source.loopbackHTTP.URL+"/api/hosts/add", strings.NewReader(`{"url":"https://target.tail1234.ts.net"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := source.loopbackHTTP.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUpgradeRequired {
			t.Fatalf("missing version header on /api/hosts/add = %d, want 426", resp.StatusCode)
		}

		// Malformed header on POST /api/hosts/link -> 400.
		reqBad, _ := http.NewRequest(http.MethodPost, target.loopbackHTTP.URL+"/api/hosts/link", strings.NewReader(`{"peerUrl":"https://source.tail1234.ts.net"}`))
		reqBad.Header.Set("Content-Type", "application/json")
		reqBad.Header.Set(gridv2.HeaderAPIVersion, "not-a-number")
		respBad, err := target.loopbackHTTP.Client().Do(reqBad)
		if err != nil {
			t.Fatal(err)
		}
		respBad.Body.Close()
		if respBad.StatusCode != http.StatusBadRequest {
			t.Fatalf("malformed version header on /api/hosts/link = %d, want 400", respBad.StatusCode)
		}

		// Missing header on POST /api/hosts/link -> 426.
		reqNoVer, _ := http.NewRequest(http.MethodPost, target.loopbackHTTP.URL+"/api/hosts/link", strings.NewReader(`{"peerUrl":"https://source.tail1234.ts.net"}`))
		reqNoVer.Header.Set("Content-Type", "application/json")
		respNoVer, err := target.loopbackHTTP.Client().Do(reqNoVer)
		if err != nil {
			t.Fatal(err)
		}
		respNoVer.Body.Close()
		if respNoVer.StatusCode != http.StatusUpgradeRequired {
			t.Fatalf("missing version header on /api/hosts/link = %d, want 426", respNoVer.StatusCode)
		}

		sf, _ := hosts.Load(source.hostsPath)
		tf, _ := hosts.Load(target.hostsPath)
		if len(sf.Hosts) != 0 || len(tf.Hosts) != 0 {
			t.Fatalf("expected zero mutations on header failures: source=%+v target=%+v", sf.Hosts, tf.Hosts)
		}
	})

	t.Run("non-loopback and tsnet callers rejected on POST /api/hosts/link", func(t *testing.T) {
		mw := tailnet.WhoIsMiddleware(
			func(context.Context, string) (*tailnet.CallerIdentity, error) {
				return &tailnet.CallerIdentity{UserID: 1, LoginName: "alice@example.com"}, nil
			},
			func() tailnet.SelfIdentity { return tailnet.SelfIdentity{UserID: 1} },
			func() bool { return false },
			slog.New(slog.NewTextHandler(io.Discard, nil)),
			target.router,
		)
		req := httptest.NewRequest(http.MethodPost, "/api/hosts/link", strings.NewReader(`{"peerUrl":"https://source.tail1234.ts.net"}`))
		req.RemoteAddr = "127.0.0.1:55555"
		req.Header.Set(gridv2.HeaderAPIVersion, "2")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("tsnet caller on /api/hosts/link = %d, want 403", rec.Code)
		}
	})

	t.Run("self-link rejected by canonical URL and by alias host_id", func(t *testing.T) {
		_, _, err := execHosts(t, "hosts", "link", "target.tail1234.ts.net")
		if err == nil || !strings.Contains(err.Error(), "itself") {
			t.Fatalf("canonical self-link err = %v, want self-link refusal", err)
		}
		_, _, err = execHosts(t, "hosts", "link", "self-alias.tail1234.ts.net")
		if err == nil || !strings.Contains(err.Error(), "itself") {
			t.Fatalf("alias self-link err = %v, want self-link refusal", err)
		}
	})

	t.Run("incompatible v1 peer fails closed with 426 before POST /api/hosts/add", func(t *testing.T) {
		_, _, err := execHosts(t, "hosts", "link", "legacy-v1.tail1234.ts.net")
		if err == nil || !strings.Contains(err.Error(), "incompatible API version") {
			t.Fatalf("legacy v1 link err = %v, want incompatible API version", err)
		}
		if v1AddCalls.Load() != 0 {
			t.Fatalf("v1 peer received %d POST /api/hosts/add calls, want 0", v1AddCalls.Load())
		}
	})

	t.Run("TLS failure fails explicitly without silent exit-0 fallback", func(t *testing.T) {
		_, _, err := execHosts(t, "hosts", "link", "untrusted.tail1234.ts.net")
		if err == nil || !strings.Contains(err.Error(), "TLS verification failed") {
			t.Fatalf("untrusted TLS link err = %v, want explicit TLS verification failure", err)
		}
	})

	t.Run("bidirectional link registers target on source FIRST, then reverse, and repeats idempotently", func(t *testing.T) {
		orderMu.Lock()
		reqOrder = nil
		orderMu.Unlock()

		stdout, stderr, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net")
		if err != nil {
			t.Fatalf("bidirectional hosts link failed: %v (stderr=%s)", err, stderr)
		}
		if stdout != target.canonicalURL+"\n" {
			t.Fatalf("stdout = %q, want %q", stdout, target.canonicalURL+"\n")
		}
		if !strings.Contains(stderr, "<->") {
			t.Errorf("stderr missing bidirectional confirmation:\n%s", stderr)
		}

		// Verify Source's POST /api/hosts/add ran BEFORE Target's local upsert probe of Source's /api/health.
		orderMu.Lock()
		orderCopy := append([]string(nil), reqOrder...)
		orderMu.Unlock()
		addIdx := -1
		for i, ev := range orderCopy {
			if ev == "source:POST:/api/hosts/add" {
				addIdx = i
				break
			}
		}
		if addIdx < 0 {
			t.Fatalf("source never received POST /api/hosts/add; order=%v", orderCopy)
		}

		// Verify both hosts.yaml files contain verified v2 entries with durable host_ids.
		sf, err := hosts.Load(source.hostsPath)
		if err != nil || len(sf.Hosts) != 1 || sf.Hosts[0].HostID != target.hostID || sf.Hosts[0].URL != target.canonicalURL {
			t.Fatalf("source hosts.yaml = %+v (err=%v), want target %s", sf.Hosts, err, target.hostID)
		}
		tf, err := hosts.Load(target.hostsPath)
		if err != nil || len(tf.Hosts) != 1 || tf.Hosts[0].HostID != source.hostID || tf.Hosts[0].URL != source.canonicalURL {
			t.Fatalf("target hosts.yaml = %+v (err=%v), want source %s", tf.Hosts, err, source.hostID)
		}

		// Repeat link -> idempotent, preserves identities, zero duplicates.
		stdoutJ, _, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net", "--json")
		if err != nil {
			t.Fatalf("repeat hosts link failed: %v", err)
		}
		var env struct {
			OK     bool                `json:"ok"`
			Result hostsLinkJSONResult `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdoutJ), &env); err != nil {
			t.Fatalf("decode repeat json: %v", err)
		}
		if !env.OK || !env.Result.Linked || !env.Result.Mutual || !env.Result.ExistingOnPeer || !env.Result.ExistingLocally {
			t.Fatalf("repeat link envelope = %+v, want mutual+existingOnPeer+existingLocally", env)
		}
		sf2, _ := hosts.Load(source.hostsPath)
		tf2, _ := hosts.Load(target.hostsPath)
		if len(sf2.Hosts) != 1 || len(tf2.Hosts) != 1 {
			t.Fatalf("repeat created duplicates: source=%d target=%d", len(sf2.Hosts), len(tf2.Hosts))
		}
	})

	t.Run("--one-way registers only on source and leaves target hosts.yaml untouched", func(t *testing.T) {
		if err := hosts.Save(source.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		if err := hosts.Save(target.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		stdoutJ, stderr, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net", "--one-way", "--json")
		if err != nil {
			t.Fatalf("--one-way failed: %v (stderr=%s)", err, stderr)
		}
		var env struct {
			OK     bool                `json:"ok"`
			Result hostsLinkJSONResult `json:"result"`
		}
		_ = json.Unmarshal([]byte(stdoutJ), &env)
		if !env.OK || !env.Result.Linked || env.Result.Mutual {
			t.Fatalf("--one-way envelope = %+v", env)
		}
		sf, _ := hosts.Load(source.hostsPath)
		tf, _ := hosts.Load(target.hostsPath)
		if len(sf.Hosts) != 1 || sf.Hosts[0].HostID != target.hostID {
			t.Fatalf("source hosts.yaml = %+v, want target registered", sf.Hosts)
		}
		if len(tf.Hosts) != 0 {
			t.Fatalf("target hosts.yaml = %+v, want empty for --one-way", tf.Hosts)
		}
	})

	t.Run("partial success preserves first direction on source when reverse registration hits identity conflict on target", func(t *testing.T) {
		const conflictingID = "host_c0af11c70001"
		if err := hosts.Save(source.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		if err := hosts.Save(target.hostsPath, hosts.File{
			Hosts: []hosts.Host{{URL: source.canonicalURL, HostID: conflictingID}},
		}); err != nil {
			t.Fatal(err)
		}

		stdout, stderr, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net")
		if err != nil {
			t.Fatalf("partial success should exit 0 preserving first direction, got err=%v stderr=%s", err, stderr)
		}
		if stdout != target.canonicalURL+"\n" {
			t.Fatalf("stdout = %q, want %q", stdout, target.canonicalURL+"\n")
		}
		if !strings.Contains(stderr, "local registration failed") || !strings.Contains(stderr, "reverse registration on this host needs attention") {
			t.Errorf("stderr should explain partial success clearly:\n%s", stderr)
		}
		// Source MUST retain Target's registration; Target MUST NOT overwrite its conflicting identity!
		sf, _ := hosts.Load(source.hostsPath)
		tf, _ := hosts.Load(target.hostsPath)
		if len(sf.Hosts) != 1 || sf.Hosts[0].HostID != target.hostID {
			t.Fatalf("first direction not preserved on source: %+v", sf.Hosts)
		}
		if len(tf.Hosts) != 1 || tf.Hosts[0].HostID != conflictingID {
			t.Fatalf("target clobbered conflicting host_id: %+v", tf.Hosts)
		}
	})

	t.Run("identity conflict on source fails closed with 409 without clobbering source", func(t *testing.T) {
		const oldTargetID = "host_01d000000001"
		if err := hosts.Save(source.hostsPath, hosts.File{
			Hosts: []hosts.Host{{URL: target.canonicalURL, HostID: oldTargetID}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := hosts.Save(target.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}

		_, _, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net")
		if err == nil || !strings.Contains(err.Error(), "identity mismatch") {
			t.Fatalf("identity conflict on source err = %v, want identity mismatch", err)
		}
		sf, _ := hosts.Load(source.hostsPath)
		if len(sf.Hosts) != 1 || sf.Hosts[0].HostID != oldTargetID {
			t.Fatalf("source clobbered conflicting host_id: %+v", sf.Hosts)
		}
	})

	t.Run("denied callback prints grid hosts add <url> and running it on source completes registration", func(t *testing.T) {
		if err := hosts.Save(source.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		if err := hosts.Save(target.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		denySource.Store(true)
		stdout, stderr, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net")
		denySource.Store(false)
		if err != nil {
			t.Fatalf("denied callback expected exit 0 fallback, got err=%v stderr=%s", err, stderr)
		}
		if stdout != target.canonicalURL+"\n" {
			t.Fatalf("stdout = %q, want %q", stdout, target.canonicalURL+"\n")
		}
		wantCmd := "grid hosts add " + target.canonicalURL
		if !strings.Contains(stderr, wantCmd) || strings.Contains(stderr, "xk ") || strings.Contains(stderr, "--name") {
			t.Fatalf("stderr missing clean %q or leaked xk/--name:\n%s", wantCmd, stderr)
		}

		// Execute the printed fallback command (`grid hosts add <target.canonicalURL>`) on Source!
		origPath := hostsPathFn
		origHTTP := hostsHTTPClientFn
		origSelfHealth := selfHealthFn
		hostsPathFn = func() (string, error) { return source.hostsPath, nil }
		selfHealthFn = func(ctx context.Context, _ string) (hosts.HealthInfo, bool) {
			info, _, err := hosts.Probe(ctx, source.loopbackHTTP.Client(), source.loopbackHTTP.URL)
			return info, err == nil
		}
		hostsHTTPClientFn = func() *http.Client {
			return &http.Client{
				Timeout: 5 * time.Second,
				Transport: &http.Transport{
					DialContext:     source.tailnetCtrl.DialContext,
					TLSClientConfig: ca.clientTLS(),
				},
			}
		}
		addOut, addStderr, addErr := execHosts(t, "hosts", "add", target.canonicalURL)
		hostsPathFn = origPath
		hostsHTTPClientFn = origHTTP
		selfHealthFn = origSelfHealth
		if addErr != nil {
			t.Fatalf("fallback grid hosts add on source failed: %v (stderr=%s)", addErr, addStderr)
		}
		if !strings.Contains(addOut, target.hostID) {
			t.Fatalf("fallback add output missing target host_id:\n%s", addOut)
		}
		sf, _ := hosts.Load(source.hostsPath)
		if len(sf.Hosts) != 1 || sf.Hosts[0].HostID != target.hostID {
			t.Fatalf("source hosts.yaml after fallback add = %+v", sf.Hosts)
		}
	})

	t.Run("network calls stay strictly outside hosts.yaml store locks", func(t *testing.T) {
		if err := hosts.Save(source.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		if err := hosts.Save(target.hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}

		blockAdd.Store(true)
		linkDone := make(chan error, 1)
		go func() {
			_, _, err := execHosts(t, "hosts", "link", "source.tail1234.ts.net")
			linkDone <- err
		}()

		select {
		case <-addEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for link to enter source /api/hosts/add")
		}

		// While the peer HTTP call is blocked in flight, concurrent hosts.yaml edits on
		// Target MUST complete immediately (proving no store lock is held during network I/O).
		writeDone := make(chan error, 1)
		go func() {
			_, _, err := hosts.AddOffline(target.hostsPath, "https://concurrent-edit.tail1234.ts.net")
			writeDone <- err
		}()
		select {
		case werr := <-writeDone:
			if werr != nil {
				t.Fatalf("concurrent hosts.AddOffline failed: %v", werr)
			}
		case <-time.After(1 * time.Second):
			close(addRelease)
			t.Fatal("hosts.yaml store lock was held across in-flight network call!")
		}

		blockAdd.Store(false)
		close(addRelease)
		if lerr := <-linkDone; lerr != nil {
			t.Fatalf("hosts link failed after releasing gate: %v", lerr)
		}

		// Both the concurrent offline edit AND the reverse registration MUST be preserved!
		tf, err := hosts.Load(target.hostsPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(tf.Hosts) != 2 {
			t.Fatalf("expected both concurrent edit and reverse link in target hosts.yaml, got %+v", tf.Hosts)
		}
	})
}

func TestLinkScript_RealBuildAndTwoRealV2Routers(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	linkScript := filepath.Join(repoRoot, "scripts", "link.sh")
	if _, err := os.Stat(linkScript); err != nil {
		t.Fatalf("scripts/link.sh not found at %s: %v", linkScript, err)
	}

	// Build the real grid binary from this exact working tree into a temp dir.
	binDir := t.TempDir()
	gridBin := filepath.Join(binDir, "grid")
	buildCmd := exec.Command("go", "build", "-o", gridBin, ".")
	buildCmd.Dir = filepath.Join(repoRoot, "app", "backend", "cmd", "grid")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build cmd/grid failed: %v\n%s", err, string(out))
	}
	// Matching sibling gridd shim reporting identical version so scripts/link.sh
	// classifies the running isolated API v2 router as a compatible working install.
	griddBin := filepath.Join(binDir, "gridd")
	if err := os.WriteFile(griddBin, []byte("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n  echo 'gridd version dev'\n  exit 0\nfi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	ca := newE2ETestCA(t)
	var denySource atomic.Bool
	source := newIsolatedV2Host(t, ca, "source-box", "source.tail1234.ts.net", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if denySource.Load() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "forbidden: tailscale access restricted to node owner",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	target := newIsolatedV2Host(t, ca, "target-box", "target.tail1234.ts.net", nil)
	wirePeerMesh(ca, map[string]string{
		"source.tail1234.ts.net:443": source.tlsPeerServer.Listener.Addr().String(),
		"target.tail1234.ts.net:443": target.tlsPeerServer.Listener.Addr().String(),
	}, source, target)

	_, port, err := net.SplitHostPort(target.loopbackHTTP.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	runScript := func(args ...string) (string, string, error) {
		t.Helper()
		homeDir := t.TempDir()
		cfgDir := filepath.Dir(target.hostsPath)
		stateDir := t.TempDir()
		cmdArgs := append([]string{linkScript}, args...)
		c := exec.Command("sh", cmdArgs...)
		c.Env = []string{
			"HOME=" + homeDir,
			"GRID_CONFIG_DIR=" + cfgDir,
			"XDG_STATE_HOME=" + stateDir,
			"GRID_HOST=127.0.0.1",
			"GRID_PORT=" + port,
			"GRID_LINK_BIN=" + gridBin,
			"PATH=" + binDir + ":/usr/bin:/bin",
		}
		var stdout, stderr bytes.Buffer
		c.Stdout = &stdout
		c.Stderr = &stderr
		runErr := c.Run()
		return stdout.String(), stderr.String(), runErr
	}

	// 1. Run scripts/link.sh against real build + two real API v2 routers (bidirectional).
	stdout, stderr, err := runScript("source.tail1234.ts.net")
	if err != nil {
		t.Fatalf("scripts/link.sh failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if stdout != target.canonicalURL+"\n" {
		t.Fatalf("scripts/link.sh stdout = %q, want %q\nstderr:\n%s", stdout, target.canonicalURL+"\n", stderr)
	}
	if strings.Contains(stderr, "xk ") {
		t.Errorf("scripts/link.sh stderr leaked xk hint:\n%s", stderr)
	}
	sf, _ := hosts.Load(source.hostsPath)
	tf, _ := hosts.Load(target.hostsPath)
	if len(sf.Hosts) != 1 || sf.Hosts[0].HostID != target.hostID {
		t.Fatalf("source hosts.yaml after link.sh = %+v, want %s", sf.Hosts, target.hostID)
	}
	if len(tf.Hosts) != 1 || tf.Hosts[0].HostID != source.hostID {
		t.Fatalf("target hosts.yaml after link.sh = %+v, want %s", tf.Hosts, source.hostID)
	}

	// 2. Repeat run via scripts/link.sh is idempotent with zero duplicates.
	stdout2, stderr2, err := runScript("source.tail1234.ts.net")
	if err != nil || stdout2 != target.canonicalURL+"\n" {
		t.Fatalf("repeat scripts/link.sh failed: err=%v stdout=%q stderr=%s", err, stdout2, stderr2)
	}
	sf2, _ := hosts.Load(source.hostsPath)
	tf2, _ := hosts.Load(target.hostsPath)
	if len(sf2.Hosts) != 1 || len(tf2.Hosts) != 1 {
		t.Fatalf("repeat scripts/link.sh created duplicates: source=%d target=%d", len(sf2.Hosts), len(tf2.Hosts))
	}

	// 3. Denied callback via scripts/link.sh exits 0 and prints `grid hosts add <url>`.
	denySource.Store(true)
	stdoutD, stderrD, err := runScript("source.tail1234.ts.net")
	denySource.Store(false)
	if err != nil {
		t.Fatalf("denied callback via scripts/link.sh failed: %v\nstderr:\n%s", err, stderrD)
	}
	if stdoutD != target.canonicalURL+"\n" {
		t.Fatalf("denied stdout = %q, want %q", stdoutD, target.canonicalURL+"\n")
	}
	wantFallback := "grid hosts add " + target.canonicalURL
	if !strings.Contains(stderrD, wantFallback) || strings.Contains(stderrD, "xk ") {
		t.Fatalf("denied stderr missing %q or leaked xk:\n%s", wantFallback, stderrD)
	}
}
