package tailnet

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultTransportDialTimeout      = 15 * time.Second
	defaultTransportHandshakeTimeout = 5 * time.Second
	defaultTransportMaxActiveTunnels = 256
	defaultTransportShutdownTimeout  = 5 * time.Second
	transportCopyBufferBytes         = 32 * 1024
)

// TailnetDialer is the narrow outbound dialing seam satisfied by *Manager.
type TailnetDialer interface {
	CanDial() bool
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	Status() Status
}

// TransportServerOptions configures the loopback-only authenticated private
// tailnet transport server hosted by local gridd.
type TransportServerOptions struct {
	Dialer           TailnetDialer
	Policy           *DestinationPolicy
	DescriptorPath   string
	DaemonOrigin     string
	Logger           *slog.Logger
	DialTimeout      time.Duration
	HandshakeTimeout time.Duration
	ShutdownTimeout  time.Duration
	MaxActiveTunnels int
}

// TransportServerStatus is the non-secret diagnostic snapshot returned by
// TransportServer.Status() and GET /api/tailscale/transport/status.
type TransportServerStatus struct {
	Available            bool   `json:"available"`
	Protocol             string `json:"protocol"`
	Ready                bool   `json:"ready"`
	CanReachHosts        bool   `json:"canReachHosts"`
	CanReceiveLinks      bool   `json:"canReceiveLinks"`
	ActiveTunnels        int    `json:"activeTunnels"`
	ApprovedDestinations int    `json:"approvedDestinations"`
	TailscaleState       State  `json:"tailscaleState"`
}

type activeTunnel struct {
	client   net.Conn
	upstream net.Conn
	authority string
}

// TransportServer hosts local gridd's private, loopback-only, authenticated
// HTTP CONNECT transport over Manager.DialContext. It never terminates remote
// TLS, never falls back to system net.Dial, rejects arbitrary destinations,
// browser/guest headers, and non-loopback callers.
type TransportServer struct {
	dialer           TailnetDialer
	policy           *DestinationPolicy
	descriptorPath   string
	daemonOrigin     string
	logger           *slog.Logger
	dialTimeout      time.Duration
	handshakeTimeout time.Duration
	shutdownTimeout  time.Duration
	maxActiveTunnels int

	mu          sync.Mutex
	listener    net.Listener
	httpServer  *http.Server
	descriptor  TransportDescriptor
	started     bool
	closed      bool
	tunnels     map[uint64]*activeTunnel
	nextTunnel  uint64
	tunnelWG    sync.WaitGroup
	serveDone   chan struct{}
	totalDials  atomic.Uint64
	deniedCount atomic.Uint64
}

// NewTransportServer constructs an unstarted TransportServer. Call Start to
// bind 127.0.0.1:0 and publish the 0600 descriptor file.
func NewTransportServer(opts TransportServerOptions) *TransportServer {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultTransportDialTimeout
	}
	handshakeTimeout := opts.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = defaultTransportHandshakeTimeout
	}
	shutdownTimeout := opts.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = defaultTransportShutdownTimeout
	}
	maxTunnels := opts.MaxActiveTunnels
	if maxTunnels <= 0 {
		maxTunnels = defaultTransportMaxActiveTunnels
	}
	return &TransportServer{
		dialer:           opts.Dialer,
		policy:           opts.Policy,
		descriptorPath:   opts.DescriptorPath,
		daemonOrigin:     strings.TrimSpace(opts.DaemonOrigin),
		logger:           logger,
		dialTimeout:      dialTimeout,
		handshakeTimeout: handshakeTimeout,
		shutdownTimeout:  shutdownTimeout,
		maxActiveTunnels: maxTunnels,
		tunnels:          make(map[uint64]*activeTunnel),
	}
}

// Start binds a dedicated loopback-only TCP listener (127.0.0.1:0), generates
// a fresh per-boot authentication token, writes the 0600 descriptor file when
// DescriptorPath is configured, and begins serving CONNECT requests.
func (s *TransportServer) Start() (TransportDescriptor, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return TransportDescriptor{}, errors.New("transport server already closed")
	}
	if s.started {
		d := s.descriptor
		s.mu.Unlock()
		return d, nil
	}

	token, err := GenerateTransportToken()
	if err != nil {
		s.mu.Unlock()
		return TransportDescriptor{}, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.mu.Unlock()
		return TransportDescriptor{}, fmt.Errorf("listen private tailnet transport: %w", err)
	}

	addr := ln.Addr().String()
	desc := TransportDescriptor{
		Version:      TransportDescriptorVersion,
		Protocol:     TransportProtocolHTTPConnect,
		Address:      addr,
		ProxyURL:     "http://" + addr,
		Username:     TransportUsername,
		Token:        token,
		PID:          os.Getpid(),
		DaemonOrigin: s.daemonOrigin,
		StartedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}

	if s.descriptorPath != "" {
		if err := WriteTransportDescriptor(s.descriptorPath, desc); err != nil {
			_ = ln.Close()
			s.mu.Unlock()
			return TransportDescriptor{}, err
		}
	}

	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: s.handshakeTimeout,
		ErrorLog:          slog.NewLogLogger(s.logger.Handler(), slog.LevelDebug),
	}
	serveDone := make(chan struct{})

	s.listener = ln
	s.httpServer = srv
	s.descriptor = desc
	s.started = true
	s.serveDone = serveDone
	s.mu.Unlock()

	go func() {
		defer close(serveDone)
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && !errors.Is(serveErr, net.ErrClosed) {
			s.logger.Warn("private tailnet transport exited", "err", serveErr)
		}
	}()

	return desc, nil
}

// Descriptor returns the active TransportDescriptor (empty if not started).
func (s *TransportServer) Descriptor() TransportDescriptor {
	if s == nil {
		return TransportDescriptor{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.descriptor
}

// Policy returns the server's DestinationPolicy.
func (s *TransportServer) Policy() *DestinationPolicy {
	if s == nil {
		return nil
	}
	return s.policy
}

// ValidateControlToken checks whether supplied matches this server's per-boot
// secret token using constant-time comparison.
func (s *TransportServer) ValidateControlToken(supplied string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	token := s.descriptor.Token
	started := s.started && !s.closed
	s.mu.Unlock()
	if !started || token == "" || supplied == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) == 1
}

// Status returns non-secret diagnostics for this transport server.
func (s *TransportServer) Status() TransportServerStatus {
	if s == nil {
		return TransportServerStatus{
			Protocol:       TransportProtocolHTTPConnect,
			TailscaleState: StateOff,
		}
	}
	s.mu.Lock()
	available := s.started && !s.closed
	active := len(s.tunnels)
	s.mu.Unlock()

	var (
		canReach   bool
		canReceive bool
		tsState    = StateOff
	)
	if s.dialer != nil {
		st := s.dialer.Status()
		tsState = st.State
		canReach = s.dialer.CanDial()
		canReceive = st.CanReceiveLinks || (st.State == StateReady && st.URL != "")
	}
	approvedCount := 0
	if s.policy != nil {
		approvedCount = len(s.policy.ApprovedTailnetHosts())
	}
	return TransportServerStatus{
		Available:            available,
		Protocol:             TransportProtocolHTTPConnect,
		Ready:                available && canReach,
		CanReachHosts:        canReach,
		CanReceiveLinks:      canReceive,
		ActiveTunnels:        active,
		ApprovedDestinations: approvedCount,
		TailscaleState:       tsState,
	}
}

// CloseActiveTunnels immediately severs every in-flight tunnel (for example,
// when Tailscale is disabled, logged out, or its node key expires) while
// keeping the loopback listener running to return explicit 503 diagnostics.
func (s *TransportServer) CloseActiveTunnels() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	conns := make([]*activeTunnel, 0, len(s.tunnels))
	for _, t := range s.tunnels {
		conns = append(conns, t)
	}
	s.mu.Unlock()

	for _, t := range conns {
		_ = t.client.Close()
		_ = t.upstream.Close()
	}
	return len(conns)
}

// Close stops accepting new tunnels, severs all active tunnels cleanly, waits
// for pump goroutines within ctx/shutdownTimeout, and removes the descriptor
// file if it still belongs to this server instance.
func (s *TransportServer) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	srv := s.httpServer
	ln := s.listener
	serveDone := s.serveDone
	descPath := s.descriptorPath
	token := s.descriptor.Token
	s.mu.Unlock()

	if descPath != "" && token != "" {
		_ = RemoveTransportDescriptorIfTokenMatches(descPath, token)
	}

	s.CloseActiveTunnels()

	shCtx, cancel := context.WithTimeout(ctx, s.shutdownTimeout)
	defer cancel()

	var retErr error
	if srv != nil {
		if err := srv.Shutdown(shCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			retErr = err
		}
	} else if ln != nil {
		_ = ln.Close()
	}

	if serveDone != nil {
		select {
		case <-serveDone:
		case <-shCtx.Done():
		}
	}

	tunnelsDone := make(chan struct{})
	go func() {
		s.tunnelWG.Wait()
		close(tunnelsDone)
	}()
	select {
	case <-tunnelsDone:
	case <-shCtx.Done():
		if retErr == nil {
			retErr = shCtx.Err()
		}
	}
	return retErr
}

func (s *TransportServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. Strictly loopback clients only.
	if !isLoopbackRemoteAddr(r.RemoteAddr) {
		s.deniedCount.Add(1)
		writeTransportJSONError(w, http.StatusForbidden, "remote_caller_forbidden", "private tailnet transport accepts local loopback callers only")
		return
	}

	// 2. Strictly HTTP CONNECT only — rejects browser GET/POST/OPTIONS probes.
	if r.Method != http.MethodConnect {
		s.deniedCount.Add(1)
		w.Header().Set("Allow", http.MethodConnect)
		writeTransportJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only HTTP CONNECT is supported on the private tailnet transport")
		return
	}

	// 3. Reject any request carrying browser-guest or proxy-forwarded headers.
	if hasForbiddenTransportHeaders(r.Header) {
		s.deniedCount.Add(1)
		writeTransportJSONError(w, http.StatusForbidden, "browser_guest_forbidden", "browser, web-guest, and forwarded requests are rejected on the private tailnet transport")
		return
	}

	// 4. Require constant-time Basic Proxy-Authorization matching the 0600 descriptor.
	if !s.authorizeProxyRequest(r) {
		s.deniedCount.Add(1)
		w.Header().Set("Proxy-Authenticate", fmt.Sprintf(`Basic realm=%q`, TransportAuthRealm))
		writeTransportJSONError(w, http.StatusProxyAuthRequired, "transport_auth_required", "valid local Grid transport credentials required")
		return
	}

	// 5. Enforce approved Grid destination policy (reject arbitrary forwarding).
	authority, err := s.policy.Check(r.Host)
	if err != nil {
		s.deniedCount.Add(1)
		writeTransportJSONError(w, http.StatusForbidden, "destination_not_approved", err.Error())
		return
	}

	// 6. Enforce embedded tsnet readiness — NEVER fall back to system net.Dial.
	if s.dialer == nil || !s.dialer.CanDial() {
		s.deniedCount.Add(1)
		code := "tailnet_disabled"
		msg := "Grid embedded Tailscale is disabled; enable it with 'grid tailscale on'"
		if s.dialer != nil {
			st := s.dialer.Status()
			if st.Enabled {
				code = "tailnet_not_ready"
				msg = fmt.Sprintf("Grid embedded Tailscale is not ready for outbound connections (state: %s)", st.State)
			}
		}
		writeTransportJSONError(w, http.StatusServiceUnavailable, code, msg)
		return
	}

	// 7. Bound concurrent active tunnels before dialing.
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		writeTransportJSONError(w, http.StatusServiceUnavailable, "transport_shutting_down", "local Grid private transport is shutting down")
		return
	}
	if len(s.tunnels) >= s.maxActiveTunnels {
		s.mu.Unlock()
		s.deniedCount.Add(1)
		writeTransportJSONError(w, http.StatusServiceUnavailable, "tunnel_limit_reached", "maximum concurrent private transport tunnels reached")
		return
	}
	s.mu.Unlock()

	// 8. Dial upstream strictly through Manager.DialContext (remote DNS inside tsnet).
	dialCtx, dialCancel := context.WithTimeout(r.Context(), s.dialTimeout)
	upstreamConn, err := s.dialer.DialContext(dialCtx, "tcp", authority)
	dialCancel()
	if err != nil {
		code := "tailnet_dial_failed"
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, ErrDisabled):
			code = "tailnet_disabled"
			status = http.StatusServiceUnavailable
		case errors.Is(err, ErrNotReady):
			code = "tailnet_not_ready"
			status = http.StatusServiceUnavailable
		}
		writeTransportJSONError(w, status, code, fmt.Sprintf("tailnet dial %s failed: %v", authority, err))
		return
	}

	// 9. Hijack client connection and stream raw end-to-end TLS bytes.
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstreamConn.Close()
		writeTransportJSONError(w, http.StatusInternalServerError, "hijack_unsupported", "transport connection hijacking unsupported")
		return
	}
	rawClientConn, bufrw, err := hijacker.Hijack()
	if err != nil {
		_ = upstreamConn.Close()
		return
	}

	// Clear any header-read deadline before long-lived streaming begins.
	_ = rawClientConn.SetDeadline(time.Time{})

	if _, err := rawClientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = rawClientConn.Close()
		_ = upstreamConn.Close()
		return
	}

	var clientConn net.Conn = rawClientConn
	if bufrw != nil && bufrw.Reader != nil && bufrw.Reader.Buffered() > 0 {
		clientConn = &bufferedNetConn{Conn: rawClientConn, r: bufrw.Reader}
	}

	s.totalDials.Add(1)
	id, registered := s.registerTunnel(clientConn, upstreamConn, authority)
	if !registered {
		_ = clientConn.Close()
		_ = upstreamConn.Close()
		return
	}
	defer s.unregisterTunnel(id)

	pipeTunnel(clientConn, upstreamConn)
}

func (s *TransportServer) registerTunnel(clientConn, upstreamConn net.Conn, authority string) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.tunnels) >= s.maxActiveTunnels {
		return 0, false
	}
	s.nextTunnel++
	id := s.nextTunnel
	s.tunnels[id] = &activeTunnel{
		client:    clientConn,
		upstream:  upstreamConn,
		authority: authority,
	}
	s.tunnelWG.Add(1)
	return id, true
}

func (s *TransportServer) unregisterTunnel(id uint64) {
	s.mu.Lock()
	delete(s.tunnels, id)
	s.mu.Unlock()
	s.tunnelWG.Done()
}

func (s *TransportServer) authorizeProxyRequest(r *http.Request) bool {
	header := strings.TrimSpace(r.Header.Get("Proxy-Authorization"))
	if len(header) <= len("Basic ") || !strings.EqualFold(header[:6], "Basic ") {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[6:]))
	if err != nil {
		return false
	}
	user, pass, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return false
	}
	s.mu.Lock()
	expectedUser := s.descriptor.Username
	expectedToken := s.descriptor.Token
	s.mu.Unlock()
	if expectedUser == "" || expectedToken == "" {
		return false
	}
	userMatch := subtle.ConstantTimeCompare([]byte(user), []byte(expectedUser)) == 1
	tokenMatch := subtle.ConstantTimeCompare([]byte(pass), []byte(expectedToken)) == 1
	return userMatch && tokenMatch
}

func hasForbiddenTransportHeaders(h http.Header) bool {
	for _, name := range []string{
		"Origin",
		"Sec-Fetch-Site",
		"Sec-Fetch-Mode",
		"Sec-Fetch-Dest",
		"X-Forwarded-For",
		"Forwarded",
	} {
		if strings.TrimSpace(h.Get(name)) != "" {
			return true
		}
	}
	return false
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	raw := strings.TrimSpace(remoteAddr)
	if raw == "" {
		return false
	}
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		host = raw
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeTransportJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":  code,
		"error": msg,
	})
}

type closeWriter interface {
	CloseWrite() error
}

func closeWriteOrClose(c net.Conn) {
	if cw, ok := c.(closeWriter); ok {
		if err := cw.CloseWrite(); err == nil {
			return
		}
	}
	_ = c.Close()
}

// pipeTunnel streams bytes bidirectionally between client and upstream with
// fixed-size buffers (natural kernel TCP backpressure) and clean half-close /
// error-driven teardown.
func pipeTunnel(client, upstream net.Conn) {
	defer func() {
		_ = client.Close()
		_ = upstream.Close()
	}()

	doneCh := make(chan struct{}, 2)
	copyDir := func(dst, src net.Conn) {
		buf := make([]byte, transportCopyBufferBytes)
		_, err := io.CopyBuffer(dst, src, buf)
		if err == nil {
			closeWriteOrClose(dst)
		} else {
			_ = dst.Close()
			_ = src.Close()
		}
		doneCh <- struct{}{}
	}

	go copyDir(upstream, client)
	go copyDir(client, upstream)

	<-doneCh
	<-doneCh
}

type bufferedNetConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedNetConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

func (b *bufferedNetConn) CloseWrite() error {
	if cw, ok := b.Conn.(closeWriter); ok {
		return cw.CloseWrite()
	}
	return b.Conn.Close()
}
