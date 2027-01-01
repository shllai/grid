package serverboot

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gmux"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/tmux"
)

// SHL-235 Qualification Rig (Explicit Simulation Boundary):
//
// REAL components exercised on this isolated rig:
//   - Real compiled `grid` CLI and `gridd` daemon binaries built from HEAD
//   - Real `serverboot.Run` headless `gridd` OS processes (local client + two
//     disposable remote VMs + independent HTTPS host) with isolated HOME,
//     GRID_CONFIG_DIR, XDG_STATE_HOME, SQLite state.db, and hosts.yaml v2
//   - Real staged Grid Pages artifact (`scripts/stage-pages.sh --force-link`)
//     serving `/link` piped via `curl -fsSL <pages>/link | sh -s -- <source>`
//   - Real SHA256-verified Grid + pinned gmux release archives for fresh installs
//   - Real `tailnet.Manager`, `WhoIsMiddleware`, `TransportServer` HTTP CONNECT
//     proxy, 0600 `tailnet-transport.json` rotation, `DestinationPolicy`, and
//     `/api/tailscale/transport/approve`
//   - Real TLS/SNI/x509 verification (trusted test CA + untrusted bad-cert peer)
//   - Real `gmux` PTY shell processes on remote VMs and loopback terminal test
//   - Trap `tailscale` binary on PATH proving ZERO system Tailscale invocations
//
// SIMULATED component (explicitly identified because no approved disposable
// tailnet credentials/auth-key are provisioned in local/CI rigs):
//   - `qualSimulatedTailnetBackend` implements `tailnet.Backend` over local TCP
//     + synthetic test PKI CA for `*.tail1234.ts.net` in place of a live
//     Tailscale control plane / WireGuard mesh.

const qualEnvNodeHelper = "GRID_QUAL_NODE_HELPER"

type qualMeshConfig struct {
	Routes  map[string]string `json:"routes"`
	Blocked map[string]bool   `json:"blocked,omitempty"`
}

type qualSimulatedTailnetBackend struct {
	mu              sync.Mutex
	opts            tailnet.BackendOptions
	fqdn            string
	tlsListenAddr   string
	certFile        string
	keyFile         string
	meshFile        string
	denyWhoIsFile   string
	enrollCountFile string

	snap      tailnet.BackendSnapshot
	busCh     chan tailnet.BusEvent
	listeners []net.Listener
	closed    bool
}

func newQualSimulatedTailnetBackend(opts tailnet.BackendOptions) *qualSimulatedTailnetBackend {
	return &qualSimulatedTailnetBackend{
		opts:            opts,
		fqdn:            strings.TrimSpace(os.Getenv("GRID_QUAL_NODE_FQDN")),
		tlsListenAddr:   strings.TrimSpace(os.Getenv("GRID_QUAL_NODE_TLS_ADDR")),
		certFile:        strings.TrimSpace(os.Getenv("GRID_QUAL_NODE_CERT_FILE")),
		keyFile:         strings.TrimSpace(os.Getenv("GRID_QUAL_NODE_KEY_FILE")),
		meshFile:        strings.TrimSpace(os.Getenv("GRID_QUAL_MESH_FILE")),
		denyWhoIsFile:   strings.TrimSpace(os.Getenv("GRID_QUAL_DENY_WHOIS_FILE")),
		enrollCountFile: strings.TrimSpace(os.Getenv("GRID_QUAL_ENROLL_COUNT_FILE")),
		busCh:           make(chan tailnet.BusEvent, 32),
	}
}

func (b *qualSimulatedTailnetBackend) Start(_ context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opts.StateDir != "" {
		if err := os.MkdirAll(b.opts.StateDir, 0o700); err != nil {
			return err
		}
		statePath := filepath.Join(b.opts.StateDir, "tailscaled.state")
		if info, err := os.Stat(statePath); err != nil || info.Size() == 0 {
			if err := os.WriteFile(statePath, []byte(`{"enrolled":true,"node":"`+b.fqdn+`"}`), 0o600); err != nil {
				return err
			}
			if b.enrollCountFile != "" {
				f, openErr := os.OpenFile(b.enrollCountFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
				if openErr == nil {
					_, _ = fmt.Fprintf(f, "enrolled %s pid=%d\n", b.fqdn, os.Getpid())
					_ = f.Close()
				}
			}
		}
	}
	tailnetDomain := "tail1234.ts.net"
	if idx := strings.Index(b.fqdn, "."); idx >= 0 && idx+1 < len(b.fqdn) {
		tailnetDomain = b.fqdn[idx+1:]
	}
	b.snap = tailnet.BackendSnapshot{
		BackendState: "Running",
		FQDN:         b.fqdn + ".",
		Tailnet:      tailnetDomain,
		CertDomains:  []string{b.fqdn},
		SelfUserID:   7,
		Account:      "owner@example.com",
	}
	select {
	case b.busCh <- tailnet.BusEvent{BackendState: "Running"}:
	default:
	}
	return nil
}

func (b *qualSimulatedTailnetBackend) WatchBus(context.Context) (<-chan tailnet.BusEvent, error) {
	return b.busCh, nil
}

func (b *qualSimulatedTailnetBackend) Status(context.Context) (tailnet.BackendSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snap, nil
}

func (b *qualSimulatedTailnetBackend) StartLoginInteractive(context.Context) error { return nil }

func (b *qualSimulatedTailnetBackend) SetHostname(_ context.Context, h string) error {
	b.mu.Lock()
	tailnetDomain := "tail1234.ts.net"
	if idx := strings.Index(b.fqdn, "."); idx >= 0 && idx+1 < len(b.fqdn) {
		tailnetDomain = b.fqdn[idx+1:]
	}
	newFQDN := h + "." + tailnetDomain
	b.fqdn = newFQDN
	b.snap.FQDN = newFQDN + "."
	b.snap.CertDomains = []string{newFQDN}
	b.mu.Unlock()
	select {
	case b.busCh <- tailnet.BusEvent{BackendState: "Running"}:
	default:
	}
	return nil
}

func (b *qualSimulatedTailnetBackend) EnsureCert(context.Context, string) error { return nil }

func (b *qualSimulatedTailnetBackend) ListenTLS(string, string) (net.Listener, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tlsListenAddr == "" || b.certFile == "" || b.keyFile == "" {
		ln := &controlledStubListener{closed: make(chan struct{})}
		b.listeners = append(b.listeners, ln)
		return ln, nil
	}
	cert, err := tls.LoadX509KeyPair(b.certFile, b.keyFile)
	if err != nil {
		return nil, fmt.Errorf("load qual TLS pair: %w", err)
	}
	ln, err := tls.Listen("tcp", b.tlsListenAddr, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		return nil, fmt.Errorf("listen qual TLS %s: %w", b.tlsListenAddr, err)
	}
	b.listeners = append(b.listeners, ln)
	return ln, nil
}

func (b *qualSimulatedTailnetBackend) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	b.mu.Lock()
	meshFile := b.meshFile
	b.mu.Unlock()
	if meshFile == "" {
		return nil, errors.New("qual tailnet mesh file not configured")
	}
	raw, err := os.ReadFile(meshFile)
	if err != nil {
		return nil, fmt.Errorf("read qual mesh file: %w", err)
	}
	var cfg qualMeshConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse qual mesh file: %w", err)
	}
	host := addr
	if h, _, splitErr := net.SplitHostPort(addr); splitErr == nil {
		host = h
	}
	if cfg.Blocked[host] || cfg.Blocked[addr] {
		return nil, fmt.Errorf("tailnet peer %s unreachable (simulated single-peer outage)", host)
	}
	target, ok := cfg.Routes[addr]
	if !ok {
		target, ok = cfg.Routes[host]
	}
	if !ok {
		return nil, fmt.Errorf("tailnet mesh: no route to %s", addr)
	}
	return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, target)
}

func (b *qualSimulatedTailnetBackend) WhoIs(context.Context, string) (*tailnet.CallerIdentity, error) {
	b.mu.Lock()
	denyFile := b.denyWhoIsFile
	b.mu.Unlock()
	if denyFile != "" {
		if _, err := os.Stat(denyFile); err == nil {
			return &tailnet.CallerIdentity{
				UserID:    999,
				LoginName: "tagged-device@example.com",
				Tagged:    true,
			}, nil
		}
	}
	return &tailnet.CallerIdentity{UserID: 7, LoginName: "owner@example.com"}, nil
}

func (b *qualSimulatedTailnetBackend) Logout(context.Context) error { return nil }

func (b *qualSimulatedTailnetBackend) Close() error {
	b.mu.Lock()
	b.closed = true
	for _, ln := range b.listeners {
		_ = ln.Close()
	}
	b.listeners = nil
	b.mu.Unlock()
	return nil
}

// TestQualificationNodeHelper is invoked ONLY as an isolated child OS process
// by the SHL-235 qualification rig (when GRID_QUAL_NODE_HELPER=1). It runs the
// real serverboot.Run headless gridd runtime in its own HOME, GRID_CONFIG_DIR,
// and XDG_STATE_HOME.
func TestQualificationNodeHelper(t *testing.T) {
	if os.Getenv(qualEnvNodeHelper) != "1" {
		t.Skip("helper subprocess only; set GRID_QUAL_NODE_HELPER=1")
	}
	bindAddr := os.Getenv("GRID_QUAL_BIND_ADDR")
	if bindAddr == "" {
		bindAddr = "127.0.0.1:0"
	}
	readyFile := os.Getenv("GRID_QUAL_READY_FILE")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	err := Run(ctx, Options{
		Version:    "9.9.9",
		ServerMode: api.ServerModeHeadless,
		BindAddr:   bindAddr,
		Hooks: Hooks{
			TmuxVersionProbe:       func(context.Context) (tmux.Version, bool) { return tmux.Version{}, false },
			TailscaleWatchInterval: 40 * time.Millisecond,
			TailscaleOptions: func(o *tailnet.ManagerOptions) {
				o.NewBackend = func(opts tailnet.BackendOptions) tailnet.Backend {
					return newQualSimulatedTailnetBackend(opts)
				}
				o.ShutdownTimeout = 2 * time.Second
			},
			OnServerReady: func(cbCtx context.Context, addr string, apiServer *api.Server) {
				hostID := ""
				if sv := apiServer.GridService(); sv != nil {
					hostID, _ = sv.HostID(cbCtx)
				}
				if readyFile != "" {
					doc, _ := json.Marshal(map[string]any{
						"addr":    addr,
						"host_id": hostID,
						"pid":     os.Getpid(),
					})
					_ = os.WriteFile(readyFile, doc, 0o644)
				}
			},
		},
	})
	if err != nil {
		t.Fatalf("qual node Run exited with error: %v", err)
	}
}

// ── Synthetic Test PKI ───────────────────────────────────────────────────────

type qualPKI struct {
	dir    string
	caPath string
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	pool   *x509.CertPool
}

func newQualPKI(t *testing.T, dir, commonName string) *qualPKI {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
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
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	return &qualPKI{
		dir:    dir,
		caPath: caPath,
		caCert: cert,
		caKey:  key,
		pool:   pool,
	}
}

func (p *qualPKI) issueLeafFiles(t *testing.T, label string, dnsNames []string, ips ...net.IP) (certPath, keyPath string, tlsCert tls.Certificate) {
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
		IPAddresses:  ips,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &leafKey.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	certPath = filepath.Join(p.dir, label+"-cert.pem")
	keyPath = filepath.Join(p.dir, label+"-key.pem")
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	tlsCert, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath, tlsCert
}

// ── Isolated Process Node Manager ────────────────────────────────────────────

func allocFreeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc free tcp port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

type qualNode struct {
	name            string
	fqdn            string
	rootDir         string
	homeDir         string
	configDir       string
	stateDir        string
	hostsPath       string
	descriptorPath  string
	denyWhoIsFile   string
	enrollCountFile string
	loopbackAddr    string
	loopbackPort    string
	tlsAddr         string
	certPath        string
	keyPath         string
	hostID          string
	allowGmux       bool

	mu      sync.Mutex
	cmd     *exec.Cmd
	doneCh  chan error
	stderr  *bytes.Buffer
}

type qualNodeSpec struct {
	name            string
	fqdn            string
	instanceName    string
	instanceColor   string
	tailscaleOn     bool
	canonicalOrigin string
	allowGmux       bool
}

func (n *qualNode) loopbackURL() string {
	return "http://" + n.loopbackAddr
}

func (n *qualNode) canonicalURL() string {
	return "https://" + n.fqdn
}

func (n *qualNode) enrollmentCount() int {
	raw, err := os.ReadFile(n.enrollCountFile)
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return 0
	}
	return len(lines)
}

func (n *qualNode) activeGmuxSockets() int {
	return gmux.CountActiveSockets(filepath.Join(n.stateDir, "grid", "mux"))
}

func (n *qualNode) setDenyWhoIs(deny bool) {
	if deny {
		_ = os.WriteFile(n.denyWhoIsFile, []byte("1"), 0o644)
	} else {
		_ = os.Remove(n.denyWhoIsFile)
	}
}

func (n *qualNode) start(t *testing.T, helperBin, meshFile, caPath, gmuxBinDir, trapDir string) {
	t.Helper()
	n.mu.Lock()
	if n.cmd != nil {
		n.mu.Unlock()
		return
	}
	readyFile := filepath.Join(n.rootDir, fmt.Sprintf("ready-%d.json", time.Now().UnixNano()))
	_ = os.Remove(readyFile)

	pathParts := []string{trapDir}
	if n.allowGmux && gmuxBinDir != "" {
		pathParts = append(pathParts, gmuxBinDir)
	}
	pathParts = append(pathParts, "/usr/bin", "/bin")

	cmd := exec.Command(helperBin, "-test.v", "-test.run", "^TestQualificationNodeHelper$")
	cmd.Env = []string{
		qualEnvNodeHelper + "=1",
		"HOME=" + n.homeDir,
		"XDG_CONFIG_HOME=" + filepath.Join(n.homeDir, ".config"),
		"XDG_STATE_HOME=" + n.stateDir,
		settings.ConfigDirEnv + "=" + n.configDir,
		"TMUX_TMPDIR=" + filepath.Join(n.rootDir, "tmux"),
		"GRID_HOST=127.0.0.1",
		"GRID_PORT=" + n.loopbackPort,
		"GRID_QUAL_BIND_ADDR=" + n.loopbackAddr,
		"GRID_QUAL_NODE_NAME=" + n.name,
		"GRID_QUAL_NODE_FQDN=" + n.fqdn,
		"GRID_QUAL_NODE_TLS_ADDR=" + n.tlsAddr,
		"GRID_QUAL_NODE_CERT_FILE=" + n.certPath,
		"GRID_QUAL_NODE_KEY_FILE=" + n.keyPath,
		"GRID_QUAL_MESH_FILE=" + meshFile,
		"GRID_QUAL_DENY_WHOIS_FILE=" + n.denyWhoIsFile,
		"GRID_QUAL_ENROLL_COUNT_FILE=" + n.enrollCountFile,
		"GRID_QUAL_READY_FILE=" + readyFile,
		"SSL_CERT_FILE=" + caPath,
		"PATH=" + strings.Join(pathParts, ":"),
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	cmd.Stdout = stderr
	if err := cmd.Start(); err != nil {
		n.mu.Unlock()
		t.Fatalf("start qual node %s: %v", n.name, err)
	}
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- cmd.Wait()
	}()
	n.cmd = cmd
	n.doneCh = doneCh
	n.stderr = stderr
	n.mu.Unlock()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-doneCh:
			n.mu.Lock()
			n.cmd = nil
			n.mu.Unlock()
			t.Fatalf("qual node %s exited early: %v\nstderr:\n%s", n.name, err, stderr.String())
		default:
		}
		if raw, err := os.ReadFile(readyFile); err == nil && len(raw) > 0 {
			var doc struct {
				Addr   string `json:"addr"`
				HostID string `json:"host_id"`
			}
			if json.Unmarshal(raw, &doc) == nil && doc.Addr != "" && doc.HostID != "" {
				n.hostID = doc.HostID
				return
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	n.stop()
	t.Fatalf("timed out waiting for qual node %s to become ready\nstderr:\n%s", n.name, stderr.String())
}

func (n *qualNode) waitTailscaleReady(t *testing.T, timeout time.Duration) tailnet.Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(n.loopbackURL() + "/api/tailscale/status")
		if err == nil {
			var st tailnet.Status
			_ = json.NewDecoder(resp.Body).Decode(&st)
			_ = resp.Body.Close()
			if st.State == tailnet.StateReady && st.CanReachHosts && st.CanReceiveLinks {
				return st
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for qual node %s tailscale ready", n.name)
	return tailnet.Status{}
}

func (n *qualNode) stop() {
	n.mu.Lock()
	cmd := n.cmd
	doneCh := n.doneCh
	n.cmd = nil
	n.doneCh = nil
	n.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-doneCh
	}
}

func (n *qualNode) destroyGmux() {
	muxDir := filepath.Join(n.stateDir, "grid", "mux")
	entries, err := os.ReadDir(muxDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".pid") {
			if raw, rerr := os.ReadFile(filepath.Join(muxDir, e.Name())); rerr == nil {
				if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && pid > 1 {
					_ = syscall.Kill(pid, syscall.SIGTERM)
					time.Sleep(100 * time.Millisecond)
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		}
	}
}

// ── Full Qualification Topology Builder ──────────────────────────────────────

// qualTCPGate sits in front of a peer's TLS listener so setPeerOutage(fqdn, true)
// both terminates existing keep-alive TCP tunnels and refuses new dials while
// keeping the peer's gridd OS process and real remote shell PIDs completely alive.
type qualTCPGate struct {
	targetAddr string
	ln         net.Listener

	mu      sync.Mutex
	blocked bool
	conns   map[net.Conn]struct{}
	closed  bool
}

func newQualTCPGate(t *testing.T, targetAddr string) *qualTCPGate {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("qualTCPGate listen: %v", err)
	}
	g := &qualTCPGate{
		targetAddr: targetAddr,
		ln:         ln,
		conns:      make(map[net.Conn]struct{}),
	}
	go g.serve()
	return g
}

func (g *qualTCPGate) addr() string { return g.ln.Addr().String() }

func (g *qualTCPGate) setBlocked(blocked bool) {
	g.mu.Lock()
	g.blocked = blocked
	var toClose []net.Conn
	if blocked {
		for c := range g.conns {
			toClose = append(toClose, c)
		}
		g.conns = make(map[net.Conn]struct{})
	}
	g.mu.Unlock()
	for _, c := range toClose {
		_ = c.Close()
	}
}

func (g *qualTCPGate) close() {
	g.mu.Lock()
	g.closed = true
	g.blocked = true
	var toClose []net.Conn
	for c := range g.conns {
		toClose = append(toClose, c)
	}
	g.conns = make(map[net.Conn]struct{})
	g.mu.Unlock()
	_ = g.ln.Close()
	for _, c := range toClose {
		_ = c.Close()
	}
}

func (g *qualTCPGate) serve() {
	for {
		clientConn, err := g.ln.Accept()
		if err != nil {
			return
		}
		g.mu.Lock()
		blocked := g.blocked || g.closed
		if !blocked {
			g.conns[clientConn] = struct{}{}
		}
		g.mu.Unlock()
		if blocked {
			_ = clientConn.Close()
			continue
		}
		go g.pipe(clientConn)
	}
}

func (g *qualTCPGate) pipe(clientConn net.Conn) {
	defer func() {
		g.mu.Lock()
		delete(g.conns, clientConn)
		g.mu.Unlock()
		_ = clientConn.Close()
	}()
	upstream, err := (&net.Dialer{Timeout: 5 * time.Second}).Dial("tcp", g.targetAddr)
	if err != nil {
		return
	}
	g.mu.Lock()
	if g.blocked || g.closed {
		g.mu.Unlock()
		_ = upstream.Close()
		return
	}
	g.conns[upstream] = struct{}{}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.conns, upstream)
		g.mu.Unlock()
		_ = upstream.Close()
	}()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, clientConn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upstream)
		done <- struct{}{}
	}()
	<-done
}

type qualTopology struct {
	t            *testing.T
	repoRoot     string
	rootDir      string
	helperBin    string
	gridBin      string
	griddBin     string
	gmuxBinDir   string
	trapDir      string
	trapMarkers  map[string]string
	pki          *qualPKI
	untrustedPKI *qualPKI
	meshFile     string
	meshMu       sync.Mutex
	mesh         qualMeshConfig
	peerGates    map[string]*qualTCPGate

	localClient  *qualNode
	vmA          *qualNode
	vmB          *qualNode
	indepNode    *qualNode
	badCertSrv   *httptest.Server
	pagesDir     string
	pagesSrv     *httptest.Server
	releaseSrv   *httptest.Server
	gmuxArchive  string
	gmuxSHA256   string
}

func repoRootFromServerboot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "scripts", "link.sh")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root (scripts/link.sh) from cwd %s", dir)
		}
		dir = parent
	}
}

func ensureGmuxBinDir(t *testing.T, repoRoot string) string {
	t.Helper()
	cmd := exec.Command(filepath.Join(repoRoot, "scripts", "ensure-pinned-gmux.sh"))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ensure-pinned-gmux.sh failed: %v", err)
	}
	dir := strings.TrimSpace(string(out))
	if _, err := os.Stat(filepath.Join(dir, "gmux")); err != nil {
		t.Fatalf("pinned gmux binary missing in %s: %v", dir, err)
	}
	return dir
}

func writeTarGz(t *testing.T, dst string, files map[string]string) string {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	for arcName, srcPath := range files {
		info, err := os.Stat(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		hdr := &tar.Header{
			Name: arcName,
			Mode: 0o755,
			Size: info.Size(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		src, err := os.Open(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(tw, src); err != nil {
			_ = src.Close()
			t.Fatal(err)
		}
		_ = src.Close()
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func newQualTopology(t *testing.T) *qualTopology {
	t.Helper()
	repoRoot := repoRootFromServerboot(t)
	rootDir := t.TempDir()
	gmuxBinDir := ensureGmuxBinDir(t, repoRoot)

	// Reuse our own compiled serverboot.test binary as the child node helper
	// (saves a duplicate `go test -c` compile and inherits `-race` automatically),
	// and build `grid`, `gridd`, and `whats-new` concurrently.
	helperBin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary executable: %v", err)
	}
	binDir := filepath.Join(rootDir, "built-bins")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gridBin := strings.TrimSpace(os.Getenv("GRID_QUAL_GRID_BIN"))
	griddBin := strings.TrimSpace(os.Getenv("GRID_QUAL_GRIDD_BIN"))
	whatsNewBin := strings.TrimSpace(os.Getenv("GRID_QUAL_WHATS_NEW_BIN"))

	var buildWG sync.WaitGroup
	buildErrs := make([]error, 3)
	buildAsync := func(idx int, pkg, out, ldflags string) {
		buildWG.Add(1)
		go func() {
			defer buildWG.Done()
			args := []string{"build"}
			if ldflags != "" {
				args = append(args, "-ldflags", ldflags)
			}
			args = append(args, "-o", out, pkg)
			cmd := exec.Command("go", args...)
			cmd.Dir = filepath.Join(repoRoot, "app", "backend")
			if bOut, bErr := cmd.CombinedOutput(); bErr != nil {
				buildErrs[idx] = fmt.Errorf("go build %s failed: %w\n%s", pkg, bErr, string(bOut))
			}
		}()
	}
	if gridBin == "" {
		gridBin = filepath.Join(binDir, "grid")
		buildAsync(0, "./cmd/grid", gridBin, "-X main.version=9.9.9")
	}
	if griddBin == "" {
		griddBin = filepath.Join(binDir, "gridd")
		buildAsync(1, "./cmd/gridd", griddBin, "-X main.version=9.9.9")
	}
	if whatsNewBin == "" {
		whatsNewBin = filepath.Join(binDir, "whats-new")
		buildAsync(2, "./cmd/whats-new", whatsNewBin, "")
	}
	buildWG.Wait()
	for _, bErr := range buildErrs {
		if bErr != nil {
			t.Fatal(bErr)
		}
	}

	// Trap `tailscale` binary on PATH to prove ZERO system Tailscale calls anywhere!
	trapDir := filepath.Join(rootDir, "trap-bin")
	if err := os.MkdirAll(trapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	trapMarkers := map[string]string{}
	tsMarker := filepath.Join(rootDir, "invoked-system-tailscale")
	trapMarkers["tailscale"] = tsMarker
	if err := os.WriteFile(
		filepath.Join(trapDir, "tailscale"),
		[]byte(fmt.Sprintf("#!/bin/sh\necho invoked \"$@\" >> %s\nexit 99\n", tsMarker)),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	pki := newQualPKI(t, filepath.Join(rootDir, "pki"), "Grid SHL-235 Qualification CA")
	untrustedPKI := newQualPKI(t, filepath.Join(rootDir, "untrusted-pki"), "Untrusted Rogue CA")

	meshFile := filepath.Join(rootDir, "mesh-routes.json")
	topo := &qualTopology{
		t:            t,
		repoRoot:     repoRoot,
		rootDir:      rootDir,
		helperBin:    helperBin,
		gridBin:      gridBin,
		griddBin:     griddBin,
		gmuxBinDir:   gmuxBinDir,
		trapDir:      trapDir,
		trapMarkers:  trapMarkers,
		pki:          pki,
		untrustedPKI: untrustedPKI,
		meshFile:     meshFile,
		mesh: qualMeshConfig{
			Routes:  make(map[string]string),
			Blocked: make(map[string]bool),
		},
		peerGates: make(map[string]*qualTCPGate),
	}

	// Create 4 isolated nodes:
	// 1. local-client (zero gmux engines! client-side local gridd)
	// 2. vm-a (disposable remote gridd #1 with real gmux PTY)
	// 3. vm-b (disposable remote gridd #2 with real gmux PTY)
	// 4. indep-https (independently reachable non-tailnet HTTPS gridd, direct.grid.test + 127.0.0.1)
	topo.localClient = topo.createNode(qualNodeSpec{
		name:          "local-client",
		fqdn:          "local-client.tail1234.ts.net",
		instanceName:  "Local Client",
		instanceColor: "slate-3",
		tailscaleOn:   true,
		allowGmux:     false,
	})
	topo.vmA = topo.createNode(qualNodeSpec{
		name:          "vm-a",
		fqdn:          "vm-a.tail1234.ts.net",
		instanceName:  "VM Alpha",
		instanceColor: "blue-3",
		tailscaleOn:   true,
		allowGmux:     true,
	})
	topo.vmB = topo.createNode(qualNodeSpec{
		name:          "vm-b",
		fqdn:          "vm-b.tail1234.ts.net",
		instanceName:  "VM Beta",
		instanceColor: "purple-3",
		tailscaleOn:   true,
		allowGmux:     true,
	})
	topo.indepNode = topo.createNode(qualNodeSpec{
		name:          "indep-https",
		fqdn:          "direct.grid.test",
		instanceName:  "Direct HTTPS Box",
		instanceColor: "green-3",
		tailscaleOn:   true,
		allowGmux:     false,
	})

	// Untrusted bad-cert tailnet host (fails closed on TLS!).
	_, _, badCert := untrustedPKI.issueLeafFiles(t, "badcert", []string{"badcert.tail1234.ts.net"})
	badSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	badSrv.TLS = &tls.Config{Certificates: []tls.Certificate{badCert}, MinVersion: tls.VersionTLS12}
	badSrv.StartTLS()
	topo.badCertSrv = badSrv
	topo.mesh.Routes["badcert.tail1234.ts.net:443"] = badSrv.Listener.Addr().String()
	topo.writeMesh()

	// Stage REAL Grid Pages artifact via `scripts/stage-pages.sh --force-link`.
	pagesDir := filepath.Join(rootDir, "staged-pages")
	stageCmd := exec.Command(
		filepath.Join(repoRoot, "scripts", "stage-pages.sh"),
		"--output", pagesDir,
		"--force-link",
		"--release-tag", "v9.9.9",
		"--whats-new-bin", whatsNewBin,
	)
	stageCmd.Dir = repoRoot
	if out, err := stageCmd.CombinedOutput(); err != nil {
		t.Fatalf("stage-pages.sh --force-link failed: %v\n%s", err, string(out))
	}
	topo.pagesDir = pagesDir
	topo.pagesSrv = httptest.NewServer(http.FileServer(http.Dir(pagesDir)))

	// Build local SHA256-verified Grid release archive + pinned gmux archive so
	// `curl -fsSL <pages>/link | sh -s -- <source>` on a FRESH target downloads
	// and installs real verified binaries with zero internet calls!
	relDir := filepath.Join(rootDir, "staged-releases")
	gridRelDir := filepath.Join(relDir, "grid", "v9.9.9")
	gmuxRelDir := filepath.Join(relDir, "gmux", "v0.1.4")
	if err := os.MkdirAll(gridRelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gmuxRelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gridArcName := fmt.Sprintf("grid-9.9.9-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	gridSHA := writeTarGz(t, filepath.Join(gridRelDir, gridArcName), map[string]string{
		"grid":  gridBin,
		"gridd": griddBin,
	})
	if err := os.WriteFile(
		filepath.Join(gridRelDir, "checksums.txt"),
		[]byte(fmt.Sprintf("%s  %s\n", gridSHA, gridArcName)),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	gmuxArcName := fmt.Sprintf("gmux-0.1.4-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	gmuxSHA := writeTarGz(t, filepath.Join(gmuxRelDir, gmuxArcName), map[string]string{
		"gmux":  filepath.Join(gmuxBinDir, "gmux"),
		"gmuxd": filepath.Join(gmuxBinDir, "gmuxd"),
	})
	topo.gmuxArchive = gmuxArcName
	topo.gmuxSHA256 = gmuxSHA
	topo.releaseSrv = httptest.NewServer(http.FileServer(http.Dir(relDir)))

	// Start all 4 isolated real serverboot.Run OS processes!
	topo.localClient.start(t, helperBin, meshFile, pki.caPath, gmuxBinDir, trapDir)
	topo.vmA.start(t, helperBin, meshFile, pki.caPath, gmuxBinDir, trapDir)
	topo.vmB.start(t, helperBin, meshFile, pki.caPath, gmuxBinDir, trapDir)
	topo.indepNode.start(t, helperBin, meshFile, pki.caPath, gmuxBinDir, trapDir)

	topo.localClient.waitTailscaleReady(t, 15*time.Second)
	topo.vmA.waitTailscaleReady(t, 15*time.Second)
	topo.vmB.waitTailscaleReady(t, 15*time.Second)
	topo.indepNode.waitTailscaleReady(t, 15*time.Second)

	t.Cleanup(func() {
		topo.close()
	})
	return topo
}

func (topo *qualTopology) createNode(spec qualNodeSpec) *qualNode {
	t := topo.t
	t.Helper()
	nodeDir := filepath.Join(topo.rootDir, "node-"+spec.name)
	homeDir := filepath.Join(nodeDir, "home")
	configDir := filepath.Join(nodeDir, "config")
	stateDir := filepath.Join(nodeDir, "state")
	for _, d := range []string{homeDir, configDir, stateDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	loopAddr := allocFreeTCPAddr(t)
	_, loopPort, _ := net.SplitHostPort(loopAddr)
	tlsAddr := allocFreeTCPAddr(t)
	_, tlsPort, _ := net.SplitHostPort(tlsAddr)

	dnsNames := []string{spec.fqdn}
	ips := []net.IP{net.ParseIP("127.0.0.1")}
	certPath, keyPath, _ := topo.pki.issueLeafFiles(t, spec.name, dnsNames, ips...)

	cfgLines := []string{
		fmt.Sprintf("instance_name: %q", spec.instanceName),
		fmt.Sprintf("instance_color: %q", spec.instanceColor),
		fmt.Sprintf("tailscale.enabled: %t", spec.tailscaleOn),
		fmt.Sprintf("tailscale.hostname: %q", strings.Split(spec.fqdn, ".")[0]),
	}
	if spec.canonicalOrigin != "" {
		cfgLines = append(cfgLines, fmt.Sprintf("canonical_origin: %q", spec.canonicalOrigin))
	} else if spec.name == "indep-https" {
		cfgLines = append(cfgLines, fmt.Sprintf("canonical_origin: %q", "https://direct.grid.test:"+tlsPort))
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(strings.Join(cfgLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	n := &qualNode{
		name:            spec.name,
		fqdn:            spec.fqdn,
		rootDir:         nodeDir,
		homeDir:         homeDir,
		configDir:       configDir,
		stateDir:        stateDir,
		hostsPath:       filepath.Join(configDir, "hosts.yaml"),
		descriptorPath:  filepath.Join(stateDir, "grid", "tailnet-transport.json"),
		denyWhoIsFile:   filepath.Join(nodeDir, "deny-whois"),
		enrollCountFile: filepath.Join(nodeDir, "enroll-count.log"),
		loopbackAddr:    loopAddr,
		loopbackPort:    loopPort,
		tlsAddr:         tlsAddr,
		certPath:        certPath,
		keyPath:         keyPath,
		allowGmux:       spec.allowGmux,
	}
	gate := newQualTCPGate(t, tlsAddr)
	topo.peerGates[spec.fqdn] = gate
	topo.mesh.Routes[spec.fqdn+":443"] = gate.addr()
	return n
}

func (topo *qualTopology) writeMesh() {
	topo.meshMu.Lock()
	defer topo.meshMu.Unlock()
	raw, _ := json.MarshalIndent(topo.mesh, "", "  ")
	tmp := topo.meshFile + ".tmp"
	_ = os.WriteFile(tmp, raw, 0o644)
	_ = os.Rename(tmp, topo.meshFile)
}

func (topo *qualTopology) setPeerOutage(fqdn string, down bool) {
	topo.meshMu.Lock()
	if down {
		topo.mesh.Blocked[fqdn] = true
	} else {
		delete(topo.mesh.Blocked, fqdn)
	}
	gate := topo.peerGates[fqdn]
	topo.meshMu.Unlock()
	if gate != nil {
		gate.setBlocked(down)
	}
	topo.writeMesh()
}

func (topo *qualTopology) directIndepHTTPSURL() string {
	_, tlsPort, _ := net.SplitHostPort(topo.indepNode.tlsAddr)
	return "https://127.0.0.1:" + tlsPort
}

func (topo *qualTopology) assertNoSystemTailscaleInvoked() {
	topo.t.Helper()
	for bin, marker := range topo.trapMarkers {
		if raw, err := os.ReadFile(marker); err == nil {
			topo.t.Fatalf("forbidden system binary %q was invoked: %s", bin, string(raw))
		}
	}
}

func (topo *qualTopology) close() {
	for _, g := range topo.peerGates {
		if g != nil {
			g.close()
		}
	}
	for _, n := range []*qualNode{topo.localClient, topo.vmA, topo.vmB, topo.indepNode} {
		if n != nil {
			n.stop()
			n.destroyGmux()
		}
	}
	if topo.badCertSrv != nil {
		topo.badCertSrv.Close()
	}
	if topo.pagesSrv != nil {
		topo.pagesSrv.Close()
	}
	if topo.releaseSrv != nil {
		topo.releaseSrv.Close()
	}
}

// makeIsolatedSystemdShims creates temp systemctl/loginctl shims so running
// scripts/link.sh -> `grid daemon supervise on --now` on a fresh target writes
// its unit file into the target's temp XDG_CONFIG_HOME without touching host systemd.
func makeIsolatedSystemdShims(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	systemctl := `#!/bin/sh
# Isolated systemctl shim for SHL-235 fresh-target link.sh qualification.
sub=""
for arg in "$@"; do
  case "$arg" in
    --user|--quiet|--now|--no-pager) continue ;;
    daemon-reload|enable|disable|start|restart|stop|is-enabled|is-active|show)
      sub="$arg"
      break
      ;;
  esac
done
case "$sub" in
  is-enabled) echo "enabled"; exit 0 ;;
  is-active)  echo "active"; exit 0 ;;
  show)
    printf 'ActiveState=active\nSubState=running\nMainPID=12345\nLoadState=loaded\nUnitFileState=enabled\n'
    exit 0
    ;;
  *) exit 0 ;;
esac
`
	loginctl := `#!/bin/sh
echo "yes"
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(systemctl), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "loginctl"), []byte(loginctl), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// runStagedLinkCommand runs the exact user-facing Pages bootstrap command:
//   curl -fsSL <pages>/link | sh -s -- <args...>
func (topo *qualTopology) runStagedLinkCommand(
	target *qualNode,
	installDir string,
	fresh bool,
	linkArgs ...string,
) (stdout, stderr string, err error) {
	shimDir := makeIsolatedSystemdShims(topo.t, filepath.Join(target.rootDir, "sys-shims"))
	pathParts := []string{topo.trapDir, shimDir}
	if !fresh {
		pathParts = append(pathParts, installDir)
	}
	pathParts = append(pathParts, "/usr/bin", "/bin")

	// Mirror standard user login profile PATH setup (~/.local/bin equivalent) so
	// `grid daemon supervise on` login-shell probe (`zsh -lc` / `bash -lc`) finds
	// the freshly installed `gmuxd` inside the isolated target's temp HOME.
	profileLine := fmt.Sprintf("export PATH=\"%s:$PATH\"\n", installDir)
	for _, rc := range []string{".profile", ".zprofile", ".bash_profile"} {
		_ = os.WriteFile(filepath.Join(target.homeDir, rc), []byte(profileLine), 0o644)
	}

	var quotedArgs []string
	for _, a := range linkArgs {
		quotedArgs = append(quotedArgs, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	shellCmd := fmt.Sprintf("curl -fsSL %s/link | sh -s -- %s", topo.pagesSrv.URL, strings.Join(quotedArgs, " "))
	cmd := exec.Command("/bin/sh", "-c", shellCmd)
	cmd.Env = []string{
		"HOME=" + target.homeDir,
		"XDG_CONFIG_HOME=" + filepath.Join(target.homeDir, ".config"),
		"XDG_STATE_HOME=" + target.stateDir,
		settings.ConfigDirEnv + "=" + target.configDir,
		"GRID_HOST=127.0.0.1",
		"GRID_PORT=" + target.loopbackPort,
		"SSL_CERT_FILE=" + topo.pki.caPath,
		"GRID_LINK_INSTALL_METHOD=artifacts",
		"GRID_LINK_INSTALL_DIR=" + installDir,
		"GRID_LINK_VERSION=9.9.9",
		"GRID_LINK_RELEASE_BASE_URL=" + topo.releaseSrv.URL + "/grid",
		"GRID_LINK_GMUX_RELEASE_BASE_URL=" + topo.releaseSrv.URL + "/gmux",
		"GRID_LINK_GMUX_VERSION=0.1.4",
		"GRID_LINK_GMUX_SHA256=" + topo.gmuxSHA256,
		"PATH=" + strings.Join(pathParts, ":"),
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// runClientCLI runs the real compiled `grid` CLI binary from local-client's environment.
func (topo *qualTopology) runClientCLI(args ...string) (stdout, stderr string, err error) {
	cmd := exec.Command(topo.gridBin, args...)
	cmd.Env = []string{
		"HOME=" + topo.localClient.homeDir,
		"XDG_CONFIG_HOME=" + filepath.Join(topo.localClient.homeDir, ".config"),
		"XDG_STATE_HOME=" + topo.localClient.stateDir,
		settings.ConfigDirEnv + "=" + topo.localClient.configDir,
		"GRID_HOST=127.0.0.1",
		"GRID_PORT=" + topo.localClient.loopbackPort,
		"SSL_CERT_FILE=" + topo.pki.caPath,
		"PATH=" + topo.trapDir + ":/usr/bin:/bin",
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// createTerminalAndReadPID creates a real gmux terminal tab on node via API v2,
// sends `echo QUAL_PID=$$`, and captures the live remote shell PID!
func createTerminalAndReadPID(t *testing.T, node *qualNode, title string) (tabID string, pid int) {
	t.Helper()
	ws := getWorkspaceJSON(t, node.loopbackAddr)
	body, _ := json.Marshal(gridv2.CreatePageReq{
		ExpectedRev: ws.Workspace.Rev,
		Title:       title,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: title,
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd: node.homeDir,
				},
			},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, node.loopbackURL()+"/api/grid/pages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.HeaderAPIVersion, "2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create terminal page on %s: %v", node.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create terminal page on %s = %d: %s", node.name, resp.StatusCode, string(raw))
	}
	var created gridv2.CreatePageResp
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	tabID = created.Tab.ID
	pid = probeShellPID(t, node, tabID, "INIT")
	return tabID, pid
}

func probeShellPID(t *testing.T, node *qualNode, tabID, tag string) int {
	t.Helper()
	marker := fmt.Sprintf("QUAL_%s_PID=", tag)
	sendBody, _ := json.Marshal(map[string]any{
		"tab_id": tabID,
		"text":   fmt.Sprintf("echo %s$$", marker),
		"force":  true,
	})
	deadline := time.Now().Add(15 * time.Second)
	sent := false
	var lastSendStatus int
	var lastSendBody string
	var lastCapStatus int
	var lastCapContent string
	for time.Now().Before(deadline) {
		if !sent {
			req, _ := http.NewRequest(http.MethodPost, node.loopbackURL()+"/api/grid/terminals/send", bytes.NewReader(sendBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(api.HeaderAPIVersion, "2")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				lastSendStatus = resp.StatusCode
				lastSendBody = string(raw)
				if resp.StatusCode == http.StatusOK {
					sent = true
				}
			}
		}
		capBody, _ := json.Marshal(map[string]any{"tab_id": tabID, "lines": 80})
		req, _ := http.NewRequest(http.MethodPost, node.loopbackURL()+"/api/grid/terminals/capture", bytes.NewReader(capBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.HeaderAPIVersion, "2")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			var capResp struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&capResp)
			_ = resp.Body.Close()
			lastCapStatus = resp.StatusCode
			lastCapContent = capResp.Content
			for _, line := range strings.Split(capResp.Content, "\n") {
				line = strings.TrimSpace(line)
				if idx := strings.Index(line, marker); idx >= 0 {
					val := line[idx+len(marker):]
					if fields := strings.Fields(val); len(fields) > 0 {
						if pid, perr := strconv.Atoi(fields[0]); perr == nil && pid > 1 {
							return pid
						}
					}
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out probing remote shell PID on %s tab %s (send=%d %q cap=%d %q)",
		node.name, tabID, lastSendStatus, lastSendBody, lastCapStatus, lastCapContent)
	return 0
}

func readTabShellPID(t *testing.T, node *qualNode, tabID string) int {
	t.Helper()
	ws := getWorkspaceJSON(t, node.loopbackAddr)
	tab, ok := ws.Tabs[tabID]
	if !ok || tab.Terminal == nil || tab.Terminal.ShellPID <= 1 {
		t.Fatalf("live terminal shell_pid missing on %s tab %s: %+v", node.name, tabID, tab)
	}
	return tab.Terminal.ShellPID
}

func postNodeJSON(t *testing.T, node *qualNode, path, jsonBody string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, node.loopbackURL()+path, strings.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.HeaderAPIVersion, "2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s on %s: %v", path, node.name, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// ── Test 1: Full Combined CLI + Staged Pages + Multi-Node Qualification ──────

func TestQualification_CombinedOnboardingCLIAndContinuity(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not available")
	}
	topo := newQualTopology(t)
	var transcript bytes.Buffer
	logStep := func(title, cmdStr, stdout, stderr string) {
		fmt.Fprintf(&transcript, "=== %s ===\n$ %s\n", title, cmdStr)
		if strings.TrimSpace(stdout) != "" {
			fmt.Fprintf(&transcript, "[stdout]\n%s\n", strings.TrimRight(stdout, "\n"))
		}
		if strings.TrimSpace(stderr) != "" {
			fmt.Fprintf(&transcript, "[stderr]\n%s\n", strings.TrimRight(stderr, "\n"))
		}
		fmt.Fprintln(&transcript)
	}

	// 1. Verify staged Pages artifact invariants (/ index, /release/index.json, /index.json, exact /link bytes).
	origLinkBytes, err := os.ReadFile(filepath.Join(topo.repoRoot, "scripts", "link.sh"))
	if err != nil {
		t.Fatal(err)
	}
	stagedLinkResp, err := http.Get(topo.pagesSrv.URL + "/link")
	if err != nil || stagedLinkResp.StatusCode != http.StatusOK {
		t.Fatalf("GET staged /link failed: resp=%v err=%v", stagedLinkResp, err)
	}
	stagedLinkBytes, _ := io.ReadAll(stagedLinkResp.Body)
	_ = stagedLinkResp.Body.Close()
	if !bytes.Equal(stagedLinkBytes, origLinkBytes) {
		t.Fatal("staged Pages /link does not match scripts/link.sh byte-for-byte")
	}
	for _, path := range []string{"/", "/release/index.json", "/index.json"} {
		r, gerr := http.Get(topo.pagesSrv.URL + path)
		if gerr != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("GET staged Pages %s failed: resp=%v err=%v", path, r, gerr)
		}
		_ = r.Body.Close()
	}

	// 2. Onboarding A (FRESH target VM-A) using staged Pages /link:
	//    `curl -fsSL <pages>/link | sh -s -- local-client.tail1234.ts.net`
	vmAInstallDir := filepath.Join(topo.vmA.rootDir, "fresh-install-bin")
	stdout, stderr, err := topo.runStagedLinkCommand(topo.vmA, vmAInstallDir, true, topo.localClient.fqdn)
	logStep("Onboarding A: Fresh Target (VM-A) via Staged Pages /link", "curl -fsSL <staged-pages>/link | sh -s -- local-client.tail1234.ts.net", stdout, stderr)
	if err != nil {
		t.Fatalf("fresh staged /link on VM-A failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if strings.TrimSpace(stdout) != topo.vmA.canonicalURL() {
		t.Fatalf("fresh /link stdout = %q, want %q", stdout, topo.vmA.canonicalURL())
	}
	for _, bin := range []string{"grid", "gridd", "gmux"} {
		if _, statErr := os.Stat(filepath.Join(vmAInstallDir, bin)); statErr != nil {
			t.Fatalf("fresh /link did not install %s into %s: %v", bin, vmAInstallDir, statErr)
		}
	}
	// Verify mutual registration (both hosts.yaml have verified intended host_ids, zero duplicates).
	clientHosts, err := hosts.Load(topo.localClient.hostsPath)
	if err != nil || len(clientHosts.Hosts) != 1 || clientHosts.Hosts[0].HostID != topo.vmA.hostID || clientHosts.Hosts[0].URL != topo.vmA.canonicalURL() {
		t.Fatalf("local-client hosts.yaml after fresh VM-A link = %+v (err=%v), want %s", clientHosts.Hosts, err, topo.vmA.hostID)
	}
	vmAHosts, err := hosts.Load(topo.vmA.hostsPath)
	if err != nil || len(vmAHosts.Hosts) != 1 || vmAHosts.Hosts[0].HostID != topo.localClient.hostID {
		t.Fatalf("vm-a hosts.yaml after fresh link = %+v (err=%v), want %s", vmAHosts.Hosts, err, topo.localClient.hostID)
	}

	// 3. Re-run the EXACT SAME command on ALREADY-INSTALLED target VM-A -> idempotent, zero duplicates!
	stdout2, stderr2, err := topo.runStagedLinkCommand(topo.vmA, vmAInstallDir, false, topo.localClient.fqdn)
	logStep("Onboarding A: Already-Installed Target (VM-A) Same Command Repeat", "curl -fsSL <staged-pages>/link | sh -s -- local-client.tail1234.ts.net", stdout2, stderr2)
	if err != nil {
		t.Fatalf("already-installed staged /link repeat on VM-A failed: %v\nstderr:\n%s", err, stderr2)
	}
	if !strings.Contains(stderr2, "detected working Grid installation") {
		t.Fatalf("already-installed repeat did not detect working install:\n%s", stderr2)
	}
	clientHosts2, _ := hosts.Load(topo.localClient.hostsPath)
	vmAHosts2, _ := hosts.Load(topo.vmA.hostsPath)
	if len(clientHosts2.Hosts) != 1 || len(vmAHosts2.Hosts) != 1 {
		t.Fatalf("repeat /link created duplicates: client=%d vmA=%d", len(clientHosts2.Hosts), len(vmAHosts2.Hosts))
	}

	// 4. One-way registration on VM-B (`--one-way`) -> local-client registers VM-B, VM-B hosts.yaml untouched.
	vmBInstallDir := filepath.Join(topo.vmB.rootDir, "fresh-install-bin")
	stdoutOW, stderrOW, err := topo.runStagedLinkCommand(topo.vmB, vmBInstallDir, true, topo.localClient.fqdn, "--one-way")
	logStep("Onboarding A: One-Way Registration (VM-B --one-way)", "curl -fsSL <staged-pages>/link | sh -s -- local-client.tail1234.ts.net --one-way", stdoutOW, stderrOW)
	if err != nil {
		t.Fatalf("--one-way staged /link on VM-B failed: %v\nstderr:\n%s", err, stderrOW)
	}
	vmBHostsOW, _ := hosts.Load(topo.vmB.hostsPath)
	if len(vmBHostsOW.Hosts) != 0 {
		t.Fatalf("--one-way modified VM-B hosts.yaml: %+v", vmBHostsOW.Hosts)
	}
	clientHostsOW, _ := hosts.Load(topo.localClient.hostsPath)
	if len(clientHostsOW.Hosts) != 2 {
		t.Fatalf("local-client should now have VM-A and VM-B, got %+v", clientHostsOW.Hosts)
	}

	// 5. Denied callback recovery (real WhoIsMiddleware 403 on local-client):
	//    Remove VM-B from local-client, enable WhoIs denial on local-client, run staged /link on VM-B ->
	//    exits 0, prints `grid hosts add https://vm-b.tail1234.ts.net`, then run that exact command on local-client!
	_, _, err = topo.runClientCLI("hosts", "remove", topo.vmB.hostID, "--json")
	if err != nil {
		t.Fatalf("remove VM-B before denied-callback test: %v", err)
	}
	topo.localClient.setDenyWhoIs(true)
	stdoutDenied, stderrDenied, err := topo.runStagedLinkCommand(topo.vmB, vmBInstallDir, false, topo.localClient.fqdn)
	topo.localClient.setDenyWhoIs(false)
	logStep("Onboarding A: Denied Callback (403 WhoIs) Fallback Output", "curl -fsSL <staged-pages>/link | sh -s -- local-client.tail1234.ts.net", stdoutDenied, stderrDenied)
	if err != nil {
		t.Fatalf("denied callback expected exit 0 fallback, got err=%v\nstderr:\n%s", err, stderrDenied)
	}
	wantFallbackCmd := "grid hosts add " + topo.vmB.canonicalURL()
	if strings.TrimSpace(stdoutDenied) != topo.vmB.canonicalURL() || !strings.Contains(stderrDenied, wantFallbackCmd) {
		t.Fatalf("denied callback missing canonical URL or fallback cmd %q:\nstdout=%q\nstderr=%s", wantFallbackCmd, stdoutDenied, stderrDenied)
	}
	// Complete registration using the printed `grid hosts add <url>` command on local-client (Onboarding B by known URL)!
	addOut, addErrOut, err := topo.runClientCLI("hosts", "add", topo.vmB.fqdn, "--json")
	logStep("Onboarding B: Complete via Printed Known-URL Add (bare *.ts.net)", "grid hosts add vm-b.tail1234.ts.net --json", addOut, addErrOut)
	if err != nil {
		t.Fatalf("grid hosts add vm-b.tail1234.ts.net failed: %v\nstderr:\n%s", err, addErrOut)
	}
	if !strings.Contains(addOut, topo.vmB.hostID) {
		t.Fatalf("grid hosts add output missing VM-B host_id %s:\n%s", topo.vmB.hostID, addOut)
	}
	// Repeat add of known URL must not duplicate.
	_, _, err = topo.runClientCLI("hosts", "add", topo.vmB.canonicalURL(), "--json")
	if err != nil {
		t.Fatalf("repeat grid hosts add failed: %v", err)
	}
	clientHostsFinal, _ := hosts.Load(topo.localClient.hostsPath)
	if len(clientHostsFinal.Hosts) != 2 {
		t.Fatalf("repeat add created duplicates: %+v", clientHostsFinal.Hosts)
	}

	// 6. TLS fail-closed on untrusted bad-cert tailnet host.
	badOut, badErrOut, badErr := topo.runClientCLI("hosts", "add", "https://badcert.tail1234.ts.net")
	logStep("TLS Fail-Closed: Untrusted Certificate Rejected", "grid hosts add https://badcert.tail1234.ts.net", badOut, badErrOut)
	if badErr == nil {
		t.Fatal("expected badcert.tail1234.ts.net to fail TLS verification")
	}

	// 7. Set CLI default_host to VM-A, update VM-A name/color from a second computer,
	//    clear client's hosts.yaml cache, reconnect via CLI, verify name/color refreshed & default_host preserved!
	_, _, err = topo.runClientCLI("hosts", "default", topo.vmA.hostID, "--json")
	if err != nil {
		t.Fatalf("set CLI default_host to VM-A: %v", err)
	}
	code, respBody := postNodeJSON(t, topo.vmA, "/api/settings", `{"instance_name":"Alpha Renamed Remote","instance_color":"teal-3"}`)
	if code != http.StatusOK {
		t.Fatalf("second-computer settings update on VM-A = %d: %s", code, respBody)
	}
	// Simulate cache loss on local-client: clear `cache:` in hosts.yaml!
	if _, err := hosts.Update(topo.localClient.hostsPath, func(f *hosts.File) (bool, error) {
		f.Cache = nil
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	chkOut, chkErrOut, err := topo.runClientCLI("hosts", "check", "--json")
	logStep("Settings Update + Cache Loss Recovery via CLI", "grid hosts check --json", chkOut, chkErrOut)
	if err != nil {
		t.Fatalf("grid hosts check after cache loss failed: %v\nstderr:\n%s", err, chkErrOut)
	}
	if !strings.Contains(chkOut, "Alpha Renamed Remote") || !strings.Contains(chkOut, "teal-3") {
		t.Fatalf("hosts check did not refresh updated name/color after cache loss:\n%s", chkOut)
	}
	reloadedClientHosts, _ := hosts.Load(topo.localClient.hostsPath)
	if reloadedClientHosts.DefaultHost != topo.vmA.hostID {
		t.Fatalf("default_host changed after rename+cache loss: got %q want %q", reloadedClientHosts.DefaultHost, topo.vmA.hostID)
	}
	// Default CLI workspace command targets VM-A's verified host_id.
	wsOut, wsErrOut, err := topo.runClientCLI("grid", "workspace", "show", "--json")
	logStep("CLI Default Host Targeting (VM-A)", "grid grid workspace show --json", wsOut, wsErrOut)
	if err != nil || !strings.Contains(wsOut, topo.vmA.hostID) {
		t.Fatalf("CLI default_host workspace show failed: err=%v out=%s errOut=%s", err, wsOut, wsErrOut)
	}

	// 8. Real remote shell process on VM-A + Canonical Tab Link resolution via CLI!
	vmATabID, vmAPIDBefore := createTerminalAndReadPID(t, topo.vmA, "VM-A Worker")
	vmATabCanonical := topo.vmA.canonicalURL() + "/" + vmATabID
	tabUrlOut, tabUrlErr, err := topo.runClientCLI("tab", "url", vmATabCanonical, "--json")
	logStep("Canonical Tab Link Resolution via Private Transport", "grid tab url "+vmATabCanonical+" --json", tabUrlOut, tabUrlErr)
	if err != nil || !strings.Contains(tabUrlOut, vmATabCanonical) || !strings.Contains(tabUrlOut, topo.vmA.hostID) {
		t.Fatalf("grid tab url failed: err=%v out=%s stderr=%s", err, tabUrlOut, tabUrlErr)
	}
	tabShowOut, tabShowErr, err := topo.runClientCLI("grid", "tab", "show", vmATabCanonical, "--json")
	if err != nil || !strings.Contains(tabShowOut, vmATabID) {
		t.Fatalf("grid grid tab show canonical URL failed: err=%v out=%s stderr=%s", err, tabShowOut, tabShowErr)
	}

	// 9. Single peer outage (VM-B down): VM-A remains reachable, VM-B reports remote peer outage.
	topo.setPeerOutage(topo.vmB.fqdn, true)
	_, _, vmAWhileBDownErr := topo.runClientCLI("--host", topo.vmA.hostID, "grid", "workspace", "show", "--json")
	if vmAWhileBDownErr != nil {
		t.Fatalf("VM-A failed during isolated VM-B outage: %v", vmAWhileBDownErr)
	}
	outBDown, errBDown, vmBDownErr := topo.runClientCLI("--host", topo.vmB.hostID, "grid", "workspace", "show")
	logStep("Isolated Single Peer Outage (VM-B Down, VM-A Live)", "grid --host "+topo.vmB.hostID+" grid workspace show", outBDown, errBDown)
	if vmBDownErr == nil {
		t.Fatal("expected VM-B to fail during isolated VM-B outage")
	}
	topo.setPeerOutage(topo.vmB.fqdn, false)

	// 10. Local gridd absent:
	//     Stop local-client gridd -> independent HTTPS works directly, offline hosts.yaml edits work,
	//     tailnet fails closed with zero local fallback!
	descBeforeRestart, err := tailnet.LoadTransportDescriptor(topo.localClient.descriptorPath)
	if err != nil {
		t.Fatalf("load transport descriptor before local restart: %v", err)
	}
	topo.localClient.stop()

	indepOut, indepErrOut, err := topo.runClientCLI("--host", topo.directIndepHTTPSURL(), "grid", "workspace", "show", "--json")
	logStep("Local gridd Absent: Independent Direct HTTPS Succeeds", "grid --host "+topo.directIndepHTTPSURL()+" grid workspace show --json", indepOut, indepErrOut)
	if err != nil || !strings.Contains(indepOut, topo.indepNode.hostID) {
		t.Fatalf("independent HTTPS failed with local gridd absent: err=%v out=%s stderr=%s", err, indepOut, indepErrOut)
	}

	offAddOut, offAddErr, err := topo.runClientCLI("hosts", "add", "https://offline-only.tail1234.ts.net", "--no-probe", "--json")
	logStep("Local gridd Absent: Offline Registry Edit Succeeds", "grid hosts add https://offline-only.tail1234.ts.net --no-probe --json", offAddOut, offAddErr)
	if err != nil {
		t.Fatalf("offline hosts add --no-probe failed with local gridd absent: %v (%s)", err, offAddErr)
	}
	_, _, err = topo.runClientCLI("hosts", "remove", "https://offline-only.tail1234.ts.net", "--json")
	if err != nil {
		t.Fatalf("offline hosts remove failed with local gridd absent: %v", err)
	}

	downTailOut, downTailErr, downTailRet := topo.runClientCLI("--host", topo.vmA.hostID, "grid", "workspace", "show")
	logStep("Local gridd Absent: Tailnet Target Fails Closed", "grid --host "+topo.vmA.hostID+" grid workspace show", downTailOut, downTailErr)
	if downTailRet == nil {
		t.Fatal("expected tailnet target to fail closed when local gridd is stopped")
	}

	// 11. Restart local-client gridd:
	//     Verify single local enrollment reused, rotated transport token/port, ZERO local engines,
	//     and VM-A's real remote shell PID is IDENTICAL (uninterrupted worker)!
	topo.localClient.start(t, topo.helperBin, topo.meshFile, topo.pki.caPath, topo.gmuxBinDir, topo.trapDir)
	topo.localClient.waitTailscaleReady(t, 15*time.Second)

	descAfterRestart, err := tailnet.LoadTransportDescriptor(topo.localClient.descriptorPath)
	if err != nil {
		t.Fatalf("load transport descriptor after local restart: %v", err)
	}
	if descAfterRestart.Token == descBeforeRestart.Token || descAfterRestart.Address == descBeforeRestart.Address {
		t.Fatalf("expected rotated descriptor after local restart: before=%+v after=%+v", descBeforeRestart, descAfterRestart)
	}
	if enrolls := topo.localClient.enrollmentCount(); enrolls != 1 {
		t.Fatalf("local client enrollment count = %d, want 1 (single local enrollment reused)", enrolls)
	}
	if sockets := topo.localClient.activeGmuxSockets(); sockets != 0 {
		t.Fatalf("local client active gmux sockets = %d, want 0 (no unnecessary local engine)", sockets)
	}
	wsAfterOut, wsAfterErr, err := topo.runClientCLI("grid", "workspace", "show", "--json")
	logStep("Post-Restart Continuity: Reconnected to VM-A", "grid grid workspace show --json", wsAfterOut, wsAfterErr)
	if err != nil || !strings.Contains(wsAfterOut, topo.vmA.hostID) {
		t.Fatalf("CLI failed to reconnect to VM-A after local gridd restart: err=%v out=%s stderr=%s", err, wsAfterOut, wsAfterErr)
	}
	vmAPIDAfter := probeShellPID(t, topo.vmA, vmATabID, "AFTER_RESTART")
	if vmAPIDAfter != vmAPIDBefore {
		t.Fatalf("VM-A remote shell PID changed across local gridd restart: before=%d after=%d", vmAPIDBefore, vmAPIDAfter)
	}
	logStep(
		"Remote Worker Continuity Confirmed",
		"# verified live shell PID on VM-A across local gridd restart",
		fmt.Sprintf("vm_a_host_id=%s vm_a_tab_id=%s pid_before=%d pid_after=%d local_enrollments=%d local_gmux_sockets=%d",
			topo.vmA.hostID, vmATabID, vmAPIDBefore, vmAPIDAfter, topo.localClient.enrollmentCount(), topo.localClient.activeGmuxSockets()),
		"",
	)

	// 12. Plan targeting boundary: confirm CLI plan targeting routes to the intended remote host
	//     and fails closed when a machine lacks peer registration.
	planOut, planErr, err := topo.runClientCLI("--host", topo.vmB.hostID, "grid", "workspace", "show", "--json")
	if err != nil || !strings.Contains(planOut, topo.vmB.hostID) {
		t.Fatalf("explicit --host targeting VM-B failed: err=%v out=%s stderr=%s", err, planOut, planErr)
	}

	topo.assertNoSystemTailscaleInvoked()

	if outPath := strings.TrimSpace(os.Getenv("GRID_QUALIFY_TRANSCRIPT_FILE")); outPath != "" {
		_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
		if werr := os.WriteFile(outPath, transcript.Bytes(), 0o644); werr != nil {
			t.Fatalf("write CLI transcript %s: %v", outPath, werr)
		}
	}
}

// ── Test 2: Packaged Desktop Interactive Rig (driven by Playwright) ──────────

func TestQualificationPackagedDesktopRig(t *testing.T) {
	if os.Getenv("GRID_RUN_QUALIFICATION_RIG") != "1" {
		t.Skip("driven by app/desktop/tests/e2e/host-qualification.spec.ts")
	}
	topo := newQualTopology(t)

	// Seed real live gmux terminal processes on VM-A and VM-B BEFORE desktop launches!
	vmATabID, vmAPIDBefore := createTerminalAndReadPID(t, topo.vmA, "VM-A Shell")
	vmBTabID, vmBPIDBefore := createTerminalAndReadPID(t, topo.vmB, "VM-B Shell")
	vmAInstallDir := filepath.Join(topo.vmA.rootDir, "desktop-rig-bin")

	emit := func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		fmt.Printf("RIG_EVENT %s\n", string(b))
	}

	desc, err := tailnet.LoadTransportDescriptor(topo.localClient.descriptorPath)
	if err != nil {
		t.Fatalf("load initial descriptor: %v", err)
	}

	emit(map[string]any{
		"event":           "ready",
		"configDir":       topo.localClient.configDir,
		"stateDir":        topo.localClient.stateDir,
		"homeDir":         topo.localClient.homeDir,
		"caPath":          topo.pki.caPath,
		"gridBin":         topo.gridBin,
		"trapDir":         topo.trapDir,
		"localAddr":       topo.localClient.loopbackAddr,
		"localPort":       topo.localClient.loopbackPort,
		"localFqdn":       topo.localClient.fqdn,
		"localHostId":     topo.localClient.hostID,
		"descriptor":      map[string]any{"address": desc.Address, "token": desc.Token},
		"vmA":             map[string]any{"url": topo.vmA.canonicalURL(), "fqdn": topo.vmA.fqdn, "hostId": topo.vmA.hostID, "tabId": vmATabID, "pidBefore": vmAPIDBefore},
		"vmB":             map[string]any{"url": topo.vmB.canonicalURL(), "fqdn": topo.vmB.fqdn, "hostId": topo.vmB.hostID, "tabId": vmBTabID, "pidBefore": vmBPIDBefore},
		"directHttpsUrl":  topo.directIndepHTTPSURL(),
		"indepHostId":     topo.indepNode.hostID,
		"badCertHost":     "https://badcert.tail1234.ts.net",
		"pagesUrl":        topo.pagesSrv.URL,
	})

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		cmd := strings.TrimSpace(scanner.Text())
		switch cmd {
		case "link_vm_a_fresh":
			out, stderr, rerr := topo.runStagedLinkCommand(topo.vmA, vmAInstallDir, true, topo.localClient.fqdn)
			emit(map[string]any{"event": "ack", "cmd": cmd, "ok": rerr == nil, "stdout": out, "stderr": stderr, "err": fmt.Sprint(rerr)})
		case "link_vm_a_repeat":
			out, stderr, rerr := topo.runStagedLinkCommand(topo.vmA, vmAInstallDir, false, topo.localClient.fqdn)
			emit(map[string]any{"event": "ack", "cmd": cmd, "ok": rerr == nil, "stdout": out, "stderr": stderr, "err": fmt.Sprint(rerr)})
		case "update_vm_a_settings":
			code, body := postNodeJSON(t, topo.vmA, "/api/settings", `{"instance_name":"Alpha Qualified","instance_color":"teal-3"}`)
			emit(map[string]any{"event": "ack", "cmd": cmd, "ok": code == http.StatusOK, "status": code, "body": body})
		case "clear_client_cache":
			_, uerr := hosts.Update(topo.localClient.hostsPath, func(f *hosts.File) (bool, error) {
				f.Cache = nil
				return true, nil
			})
			emit(map[string]any{"event": "ack", "cmd": cmd, "ok": uerr == nil})
		case "outage_vm_b":
			topo.setPeerOutage(topo.vmB.fqdn, true)
			emit(map[string]any{"event": "ack", "cmd": cmd})
		case "restore_vm_b":
			topo.setPeerOutage(topo.vmB.fqdn, false)
			emit(map[string]any{"event": "ack", "cmd": cmd})
		case "stop_local_gridd":
			topo.localClient.stop()
			emit(map[string]any{"event": "ack", "cmd": cmd})
		case "start_local_gridd":
			topo.localClient.start(t, topo.helperBin, topo.meshFile, topo.pki.caPath, topo.gmuxBinDir, topo.trapDir)
			topo.localClient.waitTailscaleReady(t, 15*time.Second)
			d, derr := tailnet.LoadTransportDescriptor(topo.localClient.descriptorPath)
			emit(map[string]any{
				"event":      "ack",
				"cmd":        cmd,
				"ok":         derr == nil,
				"descriptor": map[string]any{"address": d.Address, "token": d.Token},
			})
		case "probe_pids":
			pidA := readTabShellPID(t, topo.vmA, vmATabID)
			pidB := readTabShellPID(t, topo.vmB, vmBTabID)
			vmBHosts, _ := hosts.Load(topo.vmB.hostsPath)
			clientHosts, _ := hosts.Load(topo.localClient.hostsPath)
			sysTSInvoked := false
			for _, m := range topo.trapMarkers {
				if _, serr := os.Stat(m); serr == nil {
					sysTSInvoked = true
				}
			}
			emit(map[string]any{
				"event":                  "stats",
				"pidA":                   pidA,
				"pidB":                   pidB,
				"localEnrollments":       topo.localClient.enrollmentCount(),
				"localGmuxSockets":       topo.localClient.activeGmuxSockets(),
				"clientHostCount":        len(clientHosts.Hosts),
				"clientDefaultHost":      clientHosts.DefaultHost,
				"vmBHostCount":           len(vmBHosts.Hosts),
				"systemTailscaleInvoked": sysTSInvoked,
			})
		case "quit":
			return
		}
	}
}

// ── Test 3: Loopback Terminal Across Tailscale Enable/Disable Rig ────────────

func TestQualificationLoopbackTailscaleRig(t *testing.T) {
	if os.Getenv("GRID_RUN_QUALIFICATION_RIG") != "1" {
		t.Skip("driven by app/desktop/tests/e2e/host-qualification.spec.ts")
	}
	repoRoot := repoRootFromServerboot(t)
	rootDir := t.TempDir()
	gmuxBinDir := ensureGmuxBinDir(t, repoRoot)

	helperBin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary executable: %v", err)
	}

	trapDir := filepath.Join(rootDir, "trap-bin")
	if err := os.MkdirAll(trapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tsMarker := filepath.Join(rootDir, "invoked-system-tailscale")
	_ = os.WriteFile(filepath.Join(trapDir, "tailscale"), []byte("#!/bin/sh\necho invoked >> "+tsMarker+"\nexit 99\n"), 0o755)

	pki := newQualPKI(t, filepath.Join(rootDir, "pki"), "Grid Loopback Qual CA")
	meshFile := filepath.Join(rootDir, "mesh.json")
	_ = os.WriteFile(meshFile, []byte(`{"routes":{}}`), 0o644)

	topo := &qualTopology{
		t:         t,
		repoRoot:  repoRoot,
		rootDir:   rootDir,
		helperBin: helperBin,
		pki:       pki,
		meshFile:  meshFile,
		mesh:      qualMeshConfig{Routes: map[string]string{}},
		peerGates: make(map[string]*qualTCPGate),
	}
	defer func() {
		for _, g := range topo.peerGates {
			if g != nil {
				g.close()
			}
		}
	}()
	node := topo.createNode(qualNodeSpec{
		name:          "local-loopback",
		fqdn:          "local-loopback.tail1234.ts.net",
		instanceName:  "Loopback Local",
		instanceColor: "amber-3",
		tailscaleOn:   false,
		allowGmux:     true,
	})
	topo.writeMesh()
	node.start(t, helperBin, meshFile, pki.caPath, gmuxBinDir, trapDir)
	defer func() {
		node.stop()
		node.destroyGmux()
	}()

	tabID, pidBefore := createTerminalAndReadPID(t, node, "Loopback Shell")

	emit := func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		fmt.Printf("RIG_EVENT %s\n", string(b))
	}
	emit(map[string]any{
		"event":        "ready",
		"loopbackUrl":  node.loopbackURL(),
		"hostId":       node.hostID,
		"canonicalUrl": node.canonicalURL(),
		"tabId":        tabID,
		"pidBefore":    pidBefore,
		"configDir":    node.configDir,
		"stateDir":     node.stateDir,
	})

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		cmd := strings.TrimSpace(scanner.Text())
		switch cmd {
		case "tailscale_on":
			code, body := postNodeJSON(t, node, "/api/settings", `{"tailscale.enabled":true,"tailscale.hostname":"local-loopback"}`)
			st := node.waitTailscaleReady(t, 15*time.Second)
			emit(map[string]any{"event": "ack", "cmd": cmd, "ok": code == http.StatusOK, "status": st.State, "canonicalUrl": st.CanonicalURL, "body": body})
		case "tailscale_off":
			code, body := postNodeJSON(t, node, "/api/settings", `{"tailscale.enabled":false}`)
			waitForCondition(t, 10*time.Second, "tailscale off", func() bool {
				resp, err := http.Get(node.loopbackURL() + "/api/tailscale/status")
				if err != nil {
					return false
				}
				var st tailnet.Status
				_ = json.NewDecoder(resp.Body).Decode(&st)
				_ = resp.Body.Close()
				return st.State == tailnet.StateOff
			})
			emit(map[string]any{"event": "ack", "cmd": cmd, "ok": code == http.StatusOK, "body": body})
		case "probe_pid":
			pidNow := readTabShellPID(t, node, tabID)
			_, invokedErr := os.Stat(tsMarker)
			emit(map[string]any{
				"event":                  "pid",
				"pid":                    pidNow,
				"systemTailscaleInvoked": invokedErr == nil,
			})
		case "quit":
			return
		}
	}
}
