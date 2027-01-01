package tailnet

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type testPKI struct {
	caCert    *x509.Certificate
	caKey     *ecdsa.PrivateKey
	caPEM     []byte
	certPool  *x509.CertPool
}

func newTestPKI(t testing.TB) *testPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Grid Test Tailnet CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	return &testPKI{caCert: caCert, caKey: caKey, caPEM: caPEM, certPool: pool}
}

func (p *testPKI) issueLeaf(t testing.TB, dnsNames []string, ipAddrs []net.IP) tls.Certificate {
	t.Helper()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "leaf"},
		DNSNames:     dnsNames,
		IPAddresses:  ipAddrs,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &leafKey.PublicKey, p.caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	return tls.Certificate{
		Certificate: [][]byte{der, p.caCert.Raw},
		PrivateKey:  leafKey,
	}
}

type remoteHostFixture struct {
	fqdn         string
	token        string
	cookieValue  string
	server       *httptest.Server
	dialAddr     string
	workCounter  atomic.Int64
	lastSNI      atomic.Value
	sawProxyAuth atomic.Bool
	streamBytes  []byte
	streamSHA256 string
}

func newRemoteHostFixture(t testing.TB, pki *testPKI, fqdn, certDNS, bearerToken, cookieVal string) *remoteHostFixture {
	t.Helper()
	// Deterministic 4 MiB payload for backpressure / streaming verification.
	payload := make([]byte, 4<<20)
	for i := range payload {
		payload[i] = byte((i*31 + 17) % 251)
	}
	sum := sha256.Sum256(payload)

	fx := &remoteHostFixture{
		fqdn:         fqdn,
		token:        bearerToken,
		cookieValue:  cookieVal,
		streamBytes:  payload,
		streamSHA256: hex.EncodeToString(sum[:]),
	}
	fx.workCounter.Store(1)

	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}

	mux := http.NewServeMux()
	recordTLS := func(r *http.Request) {
		if r.TLS != nil {
			fx.lastSNI.Store(r.TLS.ServerName)
		}
		if r.Header.Get("Proxy-Authorization") != "" {
			fx.sawProxyAuth.Store(true)
		}
	}

	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		recordTLS(r)
		sni := ""
		if r.TLS != nil {
			sni = r.TLS.ServerName
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":         "ok",
			"fqdn":           fx.fqdn,
			"sni":            sni,
			"hostHeader":     r.Host,
			"workCounter":    fx.workCounter.Load(),
			"sawProxyAuth":   r.Header.Get("Proxy-Authorization") != "",
			"canonicalUrl":   "https://" + fx.fqdn,
		})
	})

	mux.HandleFunc("/api/auth-check", func(w http.ResponseWriter, r *http.Request) {
		recordTLS(r)
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if fx.token != "" && r.Header.Get("Authorization") != "Bearer "+fx.token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized", "fqdn": fx.fqdn})
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     "grid_sid",
			Value:    fx.cookieValue,
			Path:     "/",
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteNoneMode,
		})
		var gotCookie string
		if c, err := r.Cookie("grid_sid"); err == nil {
			gotCookie = c.Value
		}
		n := fx.workCounter.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"fqdn":         fx.fqdn,
			"authHeader":   r.Header.Get("Authorization"),
			"cookie":       gotCookie,
			"workCounter":  n,
			"sawProxyAuth": r.Header.Get("Proxy-Authorization") != "",
		})
	})

	mux.HandleFunc("/api/stream", func(w http.ResponseWriter, r *http.Request) {
		recordTLS(r)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("X-Stream-SHA256", fx.streamSHA256)
		flusher, _ := w.(http.Flusher)
		const chunk = 64 << 10
		for off := 0; off < len(fx.streamBytes); off += chunk {
			end := off + chunk
			if end > len(fx.streamBytes) {
				end = len(fx.streamBytes)
			}
			if _, err := w.Write(fx.streamBytes[off:end]); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("/present/doc.html", func(w http.ResponseWriter, r *http.Request) {
		recordTLS(r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body><div id="resource-proof" data-fqdn=%q data-origin="https://%s">BOUND_RESOURCE_OK:%s</div><script>window.parent.postMessage({type:"bound-resource-loaded",fqdn:%q,origin:location.origin,text:document.getElementById("resource-proof").textContent},"*");</script></body></html>`, fx.fqdn, fx.fqdn, fx.fqdn, fx.fqdn)
	})

	mux.HandleFunc("/ws/echo", func(w http.ResponseWriter, r *http.Request) {
		recordTLS(r)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.TextMessage && string(data) == "work:tick" {
				n := fx.workCounter.Add(1)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("work:%s:%d", fx.fqdn, n)))
				continue
			}
			if err := conn.WriteMessage(mt, append([]byte("echo:"+fx.fqdn+":"), data...)); err != nil {
				return
			}
		}
	})

	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{pki.issueLeaf(t, []string{certDNS}, nil)},
		MinVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	fx.server = srv
	fx.dialAddr = srv.Listener.Addr().String()
	t.Cleanup(srv.Close)
	return fx
}

func TestTransportRouteProofGoEndToEnd(t *testing.T) {
	pki := newTestPKI(t)
	hostA := newRemoteHostFixture(t, pki, "host-a.tail1234.ts.net", "host-a.tail1234.ts.net", "token-a", "cookie-a")
	hostB := newRemoteHostFixture(t, pki, "host-b.tail1234.ts.net", "host-b.tail1234.ts.net", "token-b", "cookie-b")
	badCertHost := newRemoteHostFixture(t, pki, "badcert.tail1234.ts.net", "wrong-name.tail1234.ts.net", "", "")
	newCandidate := newRemoteHostFixture(t, pki, "new-vm.tail1234.ts.net", "new-vm.tail1234.ts.net", "", "")

	// Direct non-tailnet HTTPS + local loopback HTTP servers (must bypass private transport).
	directHTTPS := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("direct-https-ok"))
	}))
	directHTTPS.TLS = &tls.Config{
		Certificates: []tls.Certificate{pki.issueLeaf(t, nil, []net.IP{net.ParseIP("127.0.0.1")})},
	}
	directHTTPS.StartTLS()
	defer directHTTPS.Close()

	loopbackHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("loopback-http-ok"))
	}))
	defer loopbackHTTP.Close()

	remoteDNSMap := map[string]string{
		"host-a.tail1234.ts.net:443":  hostA.dialAddr,
		"host-b.tail1234.ts.net:443":  hostB.dialAddr,
		"badcert.tail1234.ts.net:443": badCertHost.dialAddr,
		"new-vm.tail1234.ts.net:443":  newCandidate.dialAddr,
	}

	var dialedMu sync.Mutex
	var dialedAddrs []string
	var fb *fakeBackend
	mgr := NewManager(ManagerOptions{
		StateDir:   filepath.Join(t.TempDir(), "tsnet"),
		OSHostname: "mac-client",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewBackend: func(opts BackendOptions) Backend {
			fb = newFakeBackend(opts)
			fb.snap = BackendSnapshot{
				BackendState: "Running",
				FQDN:         "grid-mac.tail1234.ts.net.",
				Tailnet:      "tail1234.ts.net",
				CertDomains:  []string{"grid-mac.tail1234.ts.net"},
				SelfUserID:   42,
			}
			fb.dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialedMu.Lock()
				dialedAddrs = append(dialedAddrs, addr)
				dialedMu.Unlock()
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

	hostsPath := filepath.Join(t.TempDir(), "hosts.yaml")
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

	nowMu := sync.Mutex{}
	nowVal := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	policy := NewDestinationPolicy(DestinationPolicyOptions{
		HostsPath:     hostsPath,
		TailnetSuffix: func() string { return mgr.Status().Tailnet },
		Now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return nowVal
		},
	})

	descPath := filepath.Join(t.TempDir(), "tailnet-transport.json")
	tsSrv := NewTransportServer(TransportServerOptions{
		Dialer:         mgr,
		Policy:         policy,
		DescriptorPath: descPath,
		DaemonOrigin:   "http://127.0.0.1:6133",
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	desc1, err := tsSrv.Start()
	if err != nil {
		t.Fatalf("TransportServer.Start: %v", err)
	}

	// Verify 0600 permissions on descriptor file.
	info, err := os.Stat(descPath)
	if err != nil {
		t.Fatalf("stat descriptor: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("descriptor mode = %o, want 0600", info.Mode().Perm())
	}

	client := NewTransportClient(TransportClientOptions{DescriptorPath: descPath})
	jar, _ := cookiejar.New(nil)
	httpClient := &http.Client{
		Jar: jar,
		Transport: &http.Transport{
			DialContext: client.RoutingDialContext(nil, "tail1234.ts.net"),
			TLSClientConfig: &tls.Config{
				RootCAs:    pki.certPool,
				MinVersion: tls.VersionTLS12,
			},
		},
	}

	// 1. Go HTTPS request: validates remote DNS, SNI, TLS cert, preserved origin, no Proxy-Auth leak.
	t0 := time.Now()
	resp, err := httpClient.Get("https://host-a.tail1234.ts.net/api/health")
	if err != nil {
		t.Fatalf("Go HTTPS GET host-a: %v", err)
	}
	goHealthRTT := time.Since(t0)
	var healthDoc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&healthDoc); err != nil {
		t.Fatalf("decode host-a health: %v", err)
	}
	_ = resp.Body.Close()
	if healthDoc["sni"] != "host-a.tail1234.ts.net" || healthDoc["fqdn"] != "host-a.tail1234.ts.net" {
		t.Fatalf("host-a health = %+v, want exact SNI and fqdn", healthDoc)
	}
	if healthDoc["sawProxyAuth"] != false || hostA.sawProxyAuth.Load() {
		t.Fatal("local Proxy-Authorization leaked to remote host A")
	}

	// 2. Certificate verification fails closed on SNI/SAN mismatch (zero MITM).
	if _, err := httpClient.Get("https://badcert.tail1234.ts.net/api/health"); err == nil {
		t.Fatal("mismatched TLS cert unexpectedly succeeded")
	}

	// 3. Auth & cookie isolation between host-a and host-b.
	reqA, _ := http.NewRequest(http.MethodGet, "https://host-a.tail1234.ts.net/api/auth-check", nil)
	reqA.Header.Set("Authorization", "Bearer token-a")
	respA, err := httpClient.Do(reqA)
	if err != nil || respA.StatusCode != http.StatusOK {
		t.Fatalf("host-a auth-check = (%v, %v)", respA, err)
	}
	_ = respA.Body.Close()

	reqB, _ := http.NewRequest(http.MethodGet, "https://host-b.tail1234.ts.net/api/auth-check", nil)
	reqB.Header.Set("Authorization", "Bearer token-b")
	respB, err := httpClient.Do(reqB)
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("host-b auth-check = (%v, %v)", respB, err)
	}
	_ = respB.Body.Close()

	// Second call on host-a sends ONLY host-a's cookie; wrong token is 401.
	reqA2, _ := http.NewRequest(http.MethodGet, "https://host-a.tail1234.ts.net/api/auth-check", nil)
	reqA2.Header.Set("Authorization", "Bearer token-a")
	respA2, err := httpClient.Do(reqA2)
	if err != nil || respA2.StatusCode != http.StatusOK {
		t.Fatalf("host-a second auth-check = (%v, %v)", respA2, err)
	}
	var docA2 map[string]any
	_ = json.NewDecoder(respA2.Body).Decode(&docA2)
	_ = respA2.Body.Close()
	if docA2["cookie"] != "cookie-a" {
		t.Fatalf("host-a cookie = %v, want cookie-a", docA2["cookie"])
	}

	reqACross, _ := http.NewRequest(http.MethodGet, "https://host-a.tail1234.ts.net/api/auth-check", nil)
	reqACross.Header.Set("Authorization", "Bearer token-b")
	respACross, err := httpClient.Do(reqACross)
	if err != nil || respACross.StatusCode != http.StatusUnauthorized {
		t.Fatalf("host-a with host-b token = (%v, %v), want 401", respACross, err)
	}
	_ = respACross.Body.Close()

	// 4. Upgraded WebSocket over TLS through the same private transport.
	wsDialer := &websocket.Dialer{
		NetDialContext: client.RoutingDialContext(nil, "tail1234.ts.net"),
		TLSClientConfig: &tls.Config{
			RootCAs:    pki.certPool,
			MinVersion: tls.VersionTLS12,
		},
	}
	wsStart := time.Now()
	wsConn, _, err := wsDialer.Dial("wss://host-a.tail1234.ts.net/ws/echo", nil)
	if err != nil {
		t.Fatalf("WSS dial host-a: %v", err)
	}
	if err := wsConn.WriteMessage(websocket.TextMessage, []byte("hello-ws")); err != nil {
		t.Fatalf("WS write: %v", err)
	}
	_, echoMsg, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatalf("WS read: %v", err)
	}
	wsRTT := time.Since(wsStart)
	if string(echoMsg) != "echo:host-a.tail1234.ts.net:hello-ws" {
		t.Fatalf("WS echo = %q", string(echoMsg))
	}

	// 5. Explicit initial health verification grant + expiry.
	if _, err := httpClient.Get("https://new-vm.tail1234.ts.net/api/health"); err == nil {
		t.Fatal("unapproved candidate host unexpectedly succeeded")
	}
	if _, err := policy.Approve("https://new-vm.tail1234.ts.net", ApprovalPurposeHealthVerify, 30*time.Second); err != nil {
		t.Fatalf("Approve candidate: %v", err)
	}
	respCand, err := httpClient.Get("https://new-vm.tail1234.ts.net/api/health")
	if err != nil || respCand.StatusCode != http.StatusOK {
		t.Fatalf("approved candidate health = (%v, %v)", respCand, err)
	}
	_, _ = io.Copy(io.Discard, respCand.Body)
	_ = respCand.Body.Close()

	// Expire the temporary grant and verify new connection fails closed.
	httpClient.CloseIdleConnections()
	nowMu.Lock()
	nowVal = nowVal.Add(31 * time.Second)
	nowMu.Unlock()
	if rExp, err := httpClient.Get("https://new-vm.tail1234.ts.net/api/health"); err == nil {
		_ = rExp.Body.Close()
		t.Fatalf("expired candidate grant unexpectedly succeeded (status=%d, active=%d)", rExp.StatusCode, policy.ActiveApprovalCount())
	}

	// 6. Reject arbitrary forwarding, bad ports, browser/guest headers, non-CONNECT, bad auth.
	rawCheck := func(reqText string, wantStatus int) {
		t.Helper()
		c, err := net.DialTimeout("tcp", desc1.Address, 2*time.Second)
		if err != nil {
			t.Fatalf("raw dial transport: %v", err)
		}
		defer c.Close()
		_, _ = io.WriteString(c, reqText)
		resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
		if err != nil {
			t.Fatalf("read raw transport response: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Errorf("request %q status = %d, want %d", strings.Split(reqText, "\r\n")[0], resp.StatusCode, wantStatus)
		}
	}
	authVal := base64.StdEncoding.EncodeToString([]byte(desc1.Username + ":" + desc1.Token))
	rawCheck("GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", http.StatusMethodNotAllowed)
	rawCheck("CONNECT host-a.tail1234.ts.net:443 HTTP/1.1\r\nHost: host-a.tail1234.ts.net:443\r\n\r\n", http.StatusProxyAuthRequired)
	rawCheck("CONNECT host-a.tail1234.ts.net:443 HTTP/1.1\r\nHost: host-a.tail1234.ts.net:443\r\nProxy-Authorization: Basic d3Jvbmc6d3Jvbmc=\r\n\r\n", http.StatusProxyAuthRequired)
	rawCheck("CONNECT host-a.tail1234.ts.net:443 HTTP/1.1\r\nHost: host-a.tail1234.ts.net:443\r\nOrigin: https://evil.example\r\nProxy-Authorization: Basic "+authVal+"\r\n\r\n", http.StatusForbidden)
	rawCheck("CONNECT host-a.tail1234.ts.net:443 HTTP/1.1\r\nHost: host-a.tail1234.ts.net:443\r\nSec-Fetch-Site: cross-site\r\nProxy-Authorization: Basic "+authVal+"\r\n\r\n", http.StatusForbidden)
	rawCheck("CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nProxy-Authorization: Basic "+authVal+"\r\n\r\n", http.StatusForbidden)
	rawCheck("CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: 127.0.0.1:443\r\nProxy-Authorization: Basic "+authVal+"\r\n\r\n", http.StatusForbidden)
	rawCheck("CONNECT host-a.tail1234.ts.net:22 HTTP/1.1\r\nHost: host-a.tail1234.ts.net:22\r\nProxy-Authorization: Basic "+authVal+"\r\n\r\n", http.StatusForbidden)

	// 7. Backpressure: 4 MiB throttled stream with exact SHA-256 verification.
	streamStart := time.Now()
	sResp, err := httpClient.Get("https://host-a.tail1234.ts.net/api/stream")
	if err != nil || sResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/stream = (%v, %v)", sResp, err)
	}
	h := sha256.New()
	buf := make([]byte, 16<<10)
	var totalBytes int64
	for {
		n, rerr := sResp.Body.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			totalBytes += int64(n)
			// Throttle every 256 KiB to exercise backpressure across the tunnel.
			if totalBytes%(256<<10) < int64(n) {
				time.Sleep(2 * time.Millisecond)
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("stream read error: %v", rerr)
		}
	}
	_ = sResp.Body.Close()
	streamDur := time.Since(streamStart)
	if gotSHA := hex.EncodeToString(h.Sum(nil)); gotSHA != hostA.streamSHA256 {
		t.Fatalf("stream sha256 = %s, want %s", gotSHA, hostA.streamSHA256)
	}

	// 8. Local restart behavior: stopping local transport drops WS, remote state survives, restart reconnects cleanly.
	if err := wsConn.WriteMessage(websocket.TextMessage, []byte("work:tick")); err != nil {
		t.Fatalf("WS pre-restart tick: %v", err)
	}
	_, tickBefore, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatalf("WS pre-restart tick read: %v", err)
	}
	beforeCounter := hostA.workCounter.Load()

	// Simulate local gridd restart: close old TransportServer.
	restartStart := time.Now()
	if err := tsSrv.Close(context.Background()); err != nil {
		t.Fatalf("TransportServer.Close: %v", err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := wsConn.ReadMessage(); err == nil {
		t.Fatal("active WS remained open after local transport shutdown")
	}
	_ = wsConn.Close()

	// While local gridd is down: tailnet fails closed (NO system dial fallback!),
	// while direct non-tailnet HTTPS and loopback HTTP STILL WORK!
	httpClient.CloseIdleConnections()
	_, tailnetDownErr := httpClient.Get("https://host-a.tail1234.ts.net/api/health")
	var dialErr *TransportDialError
	if !errors.As(tailnetDownErr, &dialErr) || dialErr.Code != TransportErrUnavailable {
		t.Fatalf("tailnet request while local transport down = %v, want TransportErrUnavailable", tailnetDownErr)
	}
	if respDir, err := httpClient.Get(directHTTPS.URL); err != nil {
		t.Fatalf("direct non-tailnet HTTPS failed while local transport down: %v", err)
	} else {
		_ = respDir.Body.Close()
	}
	if respLoop, err := httpClient.Get(loopbackHTTP.URL); err != nil {
		t.Fatalf("local loopback HTTP failed while local transport down: %v", err)
	} else {
		_ = respLoop.Body.Close()
	}

	// Bring local transport back up on a new ephemeral port + new token.
	tsSrv2 := NewTransportServer(TransportServerOptions{
		Dialer:         mgr,
		Policy:         policy,
		DescriptorPath: descPath,
		DaemonOrigin:   "http://127.0.0.1:6133",
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	desc2, err := tsSrv2.Start()
	if err != nil {
		t.Fatalf("second TransportServer.Start: %v", err)
	}
	defer func() { _ = tsSrv2.Close(context.Background()) }()
	if desc2.Token == desc1.Token {
		t.Fatal("restarted transport reused previous token")
	}

	// Reconnect WebSocket and verify remote work counter continued undisturbed.
	wsConn2, _, err := wsDialer.Dial("wss://host-a.tail1234.ts.net/ws/echo", nil)
	if err != nil {
		t.Fatalf("WSS reconnect after local restart: %v", err)
	}
	defer wsConn2.Close()
	if err := wsConn2.WriteMessage(websocket.TextMessage, []byte("work:tick")); err != nil {
		t.Fatalf("WS post-restart tick: %v", err)
	}
	_, tickAfter, err := wsConn2.ReadMessage()
	if err != nil {
		t.Fatalf("WS post-restart tick read: %v", err)
	}
	restartDur := time.Since(restartStart)
	if hostA.workCounter.Load() != beforeCounter+1 {
		t.Fatalf("remote workCounter after local restart = %d, want %d (before=%q after=%q)",
			hostA.workCounter.Load(), beforeCounter+1, string(tickBefore), string(tickAfter))
	}

	t.Logf("ROUTE PROOF (Go): health_rtt=%s ws_rtt=%s stream_4MiB=%s (%.1f MiB/s) restart_reconnect=%s",
		goHealthRTT, wsRTT, streamDur, float64(totalBytes)/(1024*1024)/streamDur.Seconds(), restartDur)
}
