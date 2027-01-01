package tailnet

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestTailnetTransportElectronRig is an opt-in rig (GRID_RUN_ELECTRON_RIG=1)
// used by the Electron route-proof test to exercise a real Go tailnet.Manager
// + TransportServer + real TLS remote host fixtures from Chromium/Electron.
// Normal `go test` runs skip it immediately.
func TestTailnetTransportElectronRig(t *testing.T) {
	if os.Getenv("GRID_RUN_ELECTRON_RIG") != "1" {
		t.Skip("set GRID_RUN_ELECTRON_RIG=1 to run the Electron route-proof rig")
	}

	pki := newTestPKI(t)
	hostA := newRemoteHostFixture(t, pki, "host-a.tail1234.ts.net", "host-a.tail1234.ts.net", "token-a", "cookie-a")
	hostB := newRemoteHostFixture(t, pki, "host-b.tail1234.ts.net", "host-b.tail1234.ts.net", "token-b", "cookie-b")
	badCertHost := newRemoteHostFixture(t, pki, "badcert.tail1234.ts.net", "wrong-name.tail1234.ts.net", "", "")

	directHTTPS := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write([]byte("direct-https-ok"))
	}))
	directHTTPS.TLS = &tls.Config{
		Certificates: []tls.Certificate{pki.issueLeaf(t, nil, []net.IP{net.ParseIP("127.0.0.1")})},
	}
	directHTTPS.StartTLS()
	defer directHTTPS.Close()

	loopbackHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write([]byte("loopback-http-ok"))
	}))
	defer loopbackHTTP.Close()

	remoteDNSMap := map[string]string{
		"host-a.tail1234.ts.net:443":  hostA.dialAddr,
		"host-b.tail1234.ts.net:443":  hostB.dialAddr,
		"badcert.tail1234.ts.net:443": badCertHost.dialAddr,
	}

	mgr := NewManager(ManagerOptions{
		StateDir:   filepath.Join(t.TempDir(), "tsnet"),
		OSHostname: "mac-client",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewBackend: func(opts BackendOptions) Backend {
			fb := newFakeBackend(opts)
			fb.snap = BackendSnapshot{
				BackendState: "Running",
				FQDN:         "grid-mac.tail1234.ts.net.",
				Tailnet:      "tail1234.ts.net",
				CertDomains:  []string{"grid-mac.tail1234.ts.net"},
				SelfUserID:   42,
			}
			fb.dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
				target, ok := remoteDNSMap[addr]
				if !ok {
					return nil, fmt.Errorf("remote tailnet DNS NXDOMAIN for %s", addr)
				}
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, target)
			}
			return fb
		},
	})
	defer func() { _ = mgr.Close(context.Background()) }()
	mgr.Start(context.Background(), Config{Enabled: true})
	waitForState(t, mgr, StateReady)

	tmpDir := t.TempDir()
	caPath := filepath.Join(tmpDir, "ca.pem")
	if err := os.WriteFile(caPath, pki.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	hostsPath := filepath.Join(tmpDir, "hosts.yaml")
	if err := os.WriteFile(hostsPath, []byte(`version: 2
hosts:
  - url: https://host-a.tail1234.ts.net
    host_id: host_aaaaaaaaaaaa
  - url: https://host-b.tail1234.ts.net
    host_id: host_bbbbbbbbbbbb
  - url: https://badcert.tail1234.ts.net
    host_id: host_cccccccccccc
`), 0o644); err != nil {
		t.Fatal(err)
	}
	descPath := filepath.Join(tmpDir, "tailnet-transport.json")

	policy := NewDestinationPolicy(DestinationPolicyOptions{
		HostsPath:     hostsPath,
		TailnetSuffix: func() string { return mgr.Status().Tailnet },
	})

	var mu sync.Mutex
	var activeSrv *TransportServer
	startTransport := func() (TransportDescriptor, error) {
		mu.Lock()
		defer mu.Unlock()
		srv := NewTransportServer(TransportServerOptions{
			Dialer:         mgr,
			Policy:         policy,
			DescriptorPath: descPath,
			DaemonOrigin:   loopbackHTTP.URL,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		desc, err := srv.Start()
		if err != nil {
			return TransportDescriptor{}, err
		}
		activeSrv = srv
		return desc, nil
	}
	stopTransport := func() error {
		mu.Lock()
		srv := activeSrv
		activeSrv = nil
		mu.Unlock()
		if srv == nil {
			return nil
		}
		return srv.Close(context.Background())
	}

	desc, err := startTransport()
	if err != nil {
		t.Fatalf("startTransport: %v", err)
	}
	defer func() { _ = stopTransport() }()

	emit := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(os.Stdout, "RIG_EVENT %s\n", string(b))
		_ = os.Stdout.Sync()
	}

	emit(map[string]any{
		"event":           "ready",
		"descriptorPath":  descPath,
		"descriptor":      desc,
		"caPath":          caPath,
		"directHttpsUrl":  directHTTPS.URL,
		"loopbackHttpUrl": loopbackHTTP.URL,
		"streamSha256":    hostA.streamSHA256,
		"hostA":           "https://host-a.tail1234.ts.net",
		"hostB":           "https://host-b.tail1234.ts.net",
		"badCertHost":     "https://badcert.tail1234.ts.net",
		"approvedHosts":   []string{"host-a.tail1234.ts.net", "host-b.tail1234.ts.net", "badcert.tail1234.ts.net"},
	})

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		cmd := strings.TrimSpace(scanner.Text())
		switch cmd {
		case "stop_transport":
			_ = stopTransport()
			emit(map[string]any{
				"event":        "transport_stopped",
				"workCounterA": hostA.workCounter.Load(),
			})
		case "start_transport":
			nextDesc, serr := startTransport()
			if serr != nil {
				emit(map[string]any{"event": "error", "error": serr.Error()})
				continue
			}
			emit(map[string]any{
				"event":      "transport_started",
				"descriptor": nextDesc,
			})
		case "stats":
			emit(map[string]any{
				"event":        "stats",
				"workCounterA": hostA.workCounter.Load(),
				"sawProxyAuth": hostA.sawProxyAuth.Load() || hostB.sawProxyAuth.Load(),
				"sniA":         hostA.lastSNI.Load(),
				"sniB":         hostB.lastSNI.Load(),
			})
		case "quit":
			emit(map[string]any{"event": "bye"})
			return
		}
	}
}
