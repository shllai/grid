package tailnet

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"grid/internal/apphome"
	"grid/internal/gridv2"
)

const (
	defaultClientConnectTimeout = 10 * time.Second
	defaultClientApproveTimeout = 5 * time.Second
	transportErrorBodyLimit     = 16 * 1024
)

// TransportErrorCode classifies failures returned by local gridd's private
// tailnet transport so CLI and desktop clients can distinguish local daemon
// setup/restart failures from remote peer outages or destination policy denials.
type TransportErrorCode string

const (
	TransportErrUnavailable           TransportErrorCode = "transport_unavailable"
	TransportErrAuthRequired          TransportErrorCode = "transport_auth_required"
	TransportErrDestinationNotAllowed TransportErrorCode = "destination_not_approved"
	TransportErrTailnetDisabled       TransportErrorCode = "tailnet_disabled"
	TransportErrTailnetNotReady       TransportErrorCode = "tailnet_not_ready"
	TransportErrDialFailed            TransportErrorCode = "tailnet_dial_failed"
)

// TransportDialError is returned by TransportClient.DialContext when dialing a
// tailnet destination through local gridd fails.
type TransportDialError struct {
	Code       TransportErrorCode
	StatusCode int
	Authority  string
	Message    string
	Cause      error
}

func (e *TransportDialError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return fmt.Sprintf("private tailnet transport (%s) for %s: %v", e.Code, e.Authority, e.Cause)
	}
	return fmt.Sprintf("private tailnet transport (%s) for %s", e.Code, e.Authority)
}

func (e *TransportDialError) Unwrap() error { return e.Cause }

// TransportClientOptions configures a Go client for local gridd's private
// tailnet transport.
type TransportClientOptions struct {
	// DescriptorPath overrides apphome.TailnetTransportPath() when non-empty.
	DescriptorPath string
	// ConnectTimeout bounds the TCP connect + HTTP CONNECT handshake to local gridd.
	ConnectTimeout time.Duration
	// HTTPClient optionally overrides the HTTP client used for ApproveDestination.
	HTTPClient *http.Client
}

// TransportClient dials approved tailnet destinations through local gridd's
// loopback-only authenticated HTTP CONNECT transport. It never resolves
// tailnet DNS locally and never falls back to the system network.
type TransportClient struct {
	descriptorPath string
	connectTimeout time.Duration
	httpClient     *http.Client
}

// NewTransportClient constructs a TransportClient.
func NewTransportClient(opts TransportClientOptions) *TransportClient {
	connectTimeout := opts.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = defaultClientConnectTimeout
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: defaultClientApproveTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &TransportClient{
		descriptorPath: strings.TrimSpace(opts.DescriptorPath),
		connectTimeout: connectTimeout,
		httpClient:     hc,
	}
}

func (c *TransportClient) resolveDescriptorPath() (string, error) {
	if c != nil && c.descriptorPath != "" {
		return c.descriptorPath, nil
	}
	return apphome.TailnetTransportPath()
}

// LoadDescriptor loads and validates local gridd's current transport descriptor.
func (c *TransportClient) LoadDescriptor() (TransportDescriptor, error) {
	path, err := c.resolveDescriptorPath()
	if err != nil {
		return TransportDescriptor{}, &TransportDialError{
			Code:    TransportErrUnavailable,
			Message: fmt.Sprintf("cannot resolve local Grid private transport path: %v", err),
			Cause:   err,
		}
	}
	desc, err := LoadTransportDescriptor(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TransportDescriptor{}, &TransportDialError{
				Code:    TransportErrUnavailable,
				Message: "local gridd private tailnet transport is unavailable (start local gridd with 'grid daemon start')",
				Cause:   err,
			}
		}
		return TransportDescriptor{}, &TransportDialError{
			Code:    TransportErrUnavailable,
			Message: fmt.Sprintf("invalid local Grid private transport descriptor: %v", err),
			Cause:   err,
		}
	}
	return desc, nil
}

// DialContext opens a raw TCP tunnel to addr (host:port) through local gridd's
// embedded tsnet node via authenticated HTTP CONNECT. Remote DNS is resolved
// solely by local gridd's Manager.DialContext; end-to-end TLS is performed by
// the caller over the returned net.Conn.
func (c *TransportClient) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if network != "" && network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, &TransportDialError{
			Code:      TransportErrDialFailed,
			Authority: addr,
			Message:   fmt.Sprintf("unsupported network %q on private tailnet transport (tcp only)", network),
		}
	}
	_, _, authority, err := NormalizeConnectAuthority(addr)
	if err != nil {
		return nil, &TransportDialError{
			Code:      TransportErrDestinationNotAllowed,
			Authority: addr,
			Message:   err.Error(),
			Cause:     err,
		}
	}

	desc, err := c.LoadDescriptor()
	if err != nil {
		var tErr *TransportDialError
		if errors.As(err, &tErr) {
			tErr.Authority = authority
		}
		return nil, err
	}

	return c.dialWithDescriptor(ctx, desc, authority)
}

func (c *TransportClient) dialWithDescriptor(ctx context.Context, desc TransportDescriptor, authority string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, c.connectTimeout)
	defer cancel()

	rawConn, err := (&net.Dialer{Timeout: c.connectTimeout}).DialContext(dialCtx, "tcp", desc.Address)
	if err != nil {
		return nil, &TransportDialError{
			Code:      TransportErrUnavailable,
			Authority: authority,
			Message:   fmt.Sprintf("cannot reach local gridd private transport at %s (start or restart local gridd with 'grid daemon start'): %v", desc.Address, err),
			Cause:     err,
		}
	}

	// Bound the CONNECT handshake to dialCtx's deadline, then clear the deadline
	// once established so long-lived WebSockets and streams never expire.
	if deadline, ok := dialCtx.Deadline(); ok {
		_ = rawConn.SetDeadline(deadline)
	}
	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-dialCtx.Done():
			_ = rawConn.SetDeadline(time.Now())
		case <-doneWatch:
		}
	}()

	creds := base64.StdEncoding.EncodeToString([]byte(desc.Username + ":" + desc.Token))
	reqStr := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\nUser-Agent: grid-transport-client/1\r\n\r\n",
		authority, authority, creds)
	if _, err := io.WriteString(rawConn, reqStr); err != nil {
		close(doneWatch)
		_ = rawConn.Close()
		return nil, &TransportDialError{
			Code:      TransportErrUnavailable,
			Authority: authority,
			Message:   fmt.Sprintf("write CONNECT handshake to local gridd failed: %v", err),
			Cause:     err,
		}
	}

	br := bufio.NewReader(rawConn)
	fakeReq := &http.Request{Method: http.MethodConnect}
	resp, err := http.ReadResponse(br, fakeReq)
	close(doneWatch)
	if err != nil {
		_ = rawConn.Close()
		return nil, &TransportDialError{
			Code:      TransportErrUnavailable,
			Authority: authority,
			Message:   fmt.Sprintf("read CONNECT response from local gridd failed: %v", err),
			Cause:     err,
		}
	}

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, transportErrorBodyLimit))
		_ = resp.Body.Close()
		_ = rawConn.Close()
		return nil, parseTransportHTTPError(resp.StatusCode, authority, bodyBytes)
	}

	// Clear handshake deadline before returning the live tunnel connection.
	_ = rawConn.SetDeadline(time.Time{})

	if br.Buffered() > 0 {
		return &bufferedNetConn{Conn: rawConn, r: br}, nil
	}
	return rawConn, nil
}

func parseTransportHTTPError(status int, authority string, body []byte) *TransportDialError {
	var doc struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &doc)
	code := TransportErrorCode(strings.TrimSpace(doc.Code))
	if code == "" {
		switch status {
		case http.StatusProxyAuthRequired:
			code = TransportErrAuthRequired
		case http.StatusForbidden:
			code = TransportErrDestinationNotAllowed
		case http.StatusServiceUnavailable:
			code = TransportErrTailnetNotReady
		default:
			code = TransportErrDialFailed
		}
	}
	msg := strings.TrimSpace(doc.Error)
	if msg == "" {
		msg = fmt.Sprintf("local gridd private transport rejected CONNECT %s with HTTP %d", authority, status)
	}
	var cause error
	switch code {
	case TransportErrTailnetDisabled:
		cause = ErrDisabled
	case TransportErrTailnetNotReady:
		cause = ErrNotReady
	case TransportErrUnavailable, TransportErrAuthRequired, TransportErrDestinationNotAllowed, TransportErrDialFailed:
		// No sentinel cause; callers match TransportDialError.Code.
	}
	return &TransportDialError{
		Code:       code,
		StatusCode: status,
		Authority:  authority,
		Message:    msg,
		Cause:      cause,
	}
}

// ApproveDestination requests an explicit, bounded temporary approval from
// local gridd for verifying a candidate tailnet HTTPS origin (for example
// before saving a newly added host in hosts.yaml).
func (c *TransportClient) ApproveDestination(ctx context.Context, origin string, purpose ApprovalPurpose) (ApprovalGrant, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	desc, err := c.LoadDescriptor()
	if err != nil {
		return ApprovalGrant{}, err
	}
	if desc.DaemonOrigin == "" {
		return ApprovalGrant{}, &TransportDialError{
			Code:    TransportErrUnavailable,
			Message: "local gridd transport descriptor does not advertise daemon_origin",
		}
	}

	payload, err := json.Marshal(map[string]any{
		"origin":  origin,
		"purpose": purpose,
	})
	if err != nil {
		return ApprovalGrant{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, desc.DaemonOrigin+"/api/tailscale/transport/approve", bytes.NewReader(payload))
	if err != nil {
		return ApprovalGrant{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(gridv2.HeaderAPIVersion, strconv.Itoa(gridv2.APIVersionCurrent))
	req.Header.Set(TransportTokenHeader, desc.Token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return ApprovalGrant{}, &TransportDialError{
			Code:    TransportErrUnavailable,
			Message: fmt.Sprintf("local gridd transport approval failed: %v", err),
			Cause:   err,
		}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, transportErrorBodyLimit))
	if err != nil {
		return ApprovalGrant{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return ApprovalGrant{}, parseTransportHTTPError(resp.StatusCode, origin, raw)
	}
	var grant ApprovalGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return ApprovalGrant{}, fmt.Errorf("decode transport approval response: %w", err)
	}
	return grant, nil
}

// RoutingDialContext returns a DialContext function suitable for http.Transport
// and websocket.Dialer that routes tailnet hosts strictly through local gridd's
// private transport (with ZERO system dial fallback) while preserving direct
// non-tailnet HTTPS and local loopback connections.
func (c *TransportClient) RoutingDialContext(directDialer *net.Dialer, extraTailnetSuffix string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if directDialer == nil {
		directDialer = &net.Dialer{Timeout: defaultClientConnectTimeout}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if IsTailnetHost(addr, extraTailnetSuffix) {
			return c.DialContext(ctx, network, addr)
		}
		return directDialer.DialContext(ctx, network, addr)
	}
}
