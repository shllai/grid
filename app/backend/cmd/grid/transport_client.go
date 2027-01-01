package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"grid/internal/gridclient"
	"grid/internal/hosts"
	"grid/internal/tailnet"
)

// Package seams for local gridd's private tailnet transport so tests can point
// the CLI at isolated transport descriptors and test TLS CAs without touching
// the user's real state home or system trust store.
var (
	cliTransportClientFn = func() *tailnet.TransportClient {
		return tailnet.NewTransportClient(tailnet.TransportClientOptions{})
	}
	cliDirectDialerFn = func() *net.Dialer {
		return &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	cliTLSConfigFn = func() *tls.Config {
		return nil
	}
)

// effectiveHostsHTTPClient returns the test-overridden hostsHTTPClientFn() when
// non-nil, or a private-transport-aware HTTP client that routes *.ts.net
// strictly through local gridd's authenticated HTTP CONNECT transport while
// keeping independent HTTPS and loopback connections direct.
func effectiveHostsHTTPClient() *http.Client {
	if custom := hostsHTTPClientFn(); custom != nil {
		return custom
	}
	return gridclient.NewTransportHTTPClient(cliTransportClientFn(), cliDirectDialerFn(), cliTLSConfigFn(), "")
}

func isTailnetOrigin(rawOrigin, extraSuffix string) bool {
	trimmed := strings.TrimSpace(rawOrigin)
	if u, err := url.Parse(trimmed); err == nil && u.Hostname() != "" {
		return tailnet.IsTailnetHost(u.Hostname(), extraSuffix)
	}
	return tailnet.IsTailnetHost(trimmed, extraSuffix)
}

// cliTailnetApproveHook returns a pre-probe hook that requests a bounded
// explicit verification grant from local gridd (POST /api/tailscale/transport/approve)
// before probing a candidate tailnet HTTPS origin that is not yet saved in
// hosts.yaml. Returns nil when a test has overridden hostsHTTPClientFn.
func cliTailnetApproveHook(purpose tailnet.ApprovalPurpose) func(context.Context, string) error {
	if hostsHTTPClientFn() != nil {
		return nil
	}
	tc := cliTransportClientFn()
	return func(ctx context.Context, origin string) error {
		if !isTailnetOrigin(origin, "") {
			return nil
		}
		_, err := tc.ApproveDestination(ctx, origin, purpose)
		return err
	}
}

// formatHostProbeError formats probe/transport failures from hosts add/check/
// update-url/replace-identity so local gridd install/start/enroll failures are
// clearly distinguished from denied, unreachable, TLS-invalid, or incompatible
// remote peers.
func formatHostProbeError(origin string, err error) error {
	if err == nil {
		return nil
	}
	if _, _, msg, remedy, ok := gridclient.FormatTransportError(err, origin, origin); ok {
		if remedy != "" {
			return fmt.Errorf("%s — %s", msg, remedy)
		}
		return errors.New(msg)
	}
	if errors.Is(err, hosts.ErrIncompatiblePeer) {
		return fmt.Errorf("incompatible peer %s: %v — upgrade the CLI or peer gridd so their API v2 versions match", origin, err)
	}
	var httpErr *hosts.ProbeHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusForbidden:
			return fmt.Errorf("access denied by remote peer %s (%s) — verify Tailscale owner/member access policy on the peer", origin, httpErr.Error())
		case http.StatusUnauthorized:
			return fmt.Errorf("unauthorized by remote peer %s (%s) — verify authentication credentials for this host", origin, httpErr.Error())
		case http.StatusUpgradeRequired:
			return fmt.Errorf("incompatible peer %s (%s) — upgrade the CLI or peer gridd so their API v2 versions match", origin, httpErr.Error())
		}
	}
	return err
}
