package gridclient

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"grid/internal/tailnet"
)

// GriddInstalledFn reports whether the local `gridd` binary appears to be
// installed on this machine. Tests may override it to exercise both the
// missing-binary and stopped-daemon diagnostic paths deterministically.
var GriddInstalledFn = defaultGriddInstalled

func defaultGriddInstalled() bool {
	if exe, err := os.Executable(); err == nil && exe != "" {
		sibling := filepath.Join(filepath.Dir(exe), "gridd")
		if isExecutableFile(sibling) {
			return true
		}
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
			if isExecutableFile(filepath.Join(filepath.Dir(resolved), "gridd")) {
				return true
			}
		}
	}
	if p, err := exec.LookPath("gridd"); err == nil && isExecutableFile(p) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, cand := range []string{
			filepath.Join(home, ".local", "share", "shll", "bin", "gridd"),
			filepath.Join(home, ".local", "share", "grid", "bin", "gridd"),
			filepath.Join(home, ".local", "bin", "gridd"),
		} {
			if isExecutableFile(cand) {
				return true
			}
		}
	}
	return false
}

func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// NewTransportHTTPClient constructs an *http.Client that routes tailnet
// destinations (`*.ts.net` and any extraTailnetSuffix) strictly through local
// gridd's private authenticated HTTP CONNECT transport with ZERO system dial
// fallback, while preserving direct independent HTTPS and local loopback
// connections without requiring local gridd.
func NewTransportHTTPClient(
	tc *tailnet.TransportClient,
	directDialer *net.Dialer,
	tlsConfig *tls.Config,
	extraTailnetSuffix string,
) *http.Client {
	if tc == nil {
		tc = tailnet.NewTransportClient(tailnet.TransportClientOptions{})
	}
	if directDialer == nil {
		directDialer = &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
	}
	tr := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && tailnet.IsTailnetHost(req.URL.Host, extraTailnetSuffix) {
				return nil, nil
			}
			return http.ProxyFromEnvironment(req)
		},
		DialContext:           tc.RoutingDialContext(directDialer, extraTailnetSuffix),
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// IsTLSError reports whether err stems from TLS handshake or X.509 certificate
// verification failure so callers distinguish peer TLS failures from local
// gridd setup/outage failures.
func IsTLSError(err error) bool {
	if err == nil {
		return false
	}
	var (
		unknownAuth   x509.UnknownAuthorityError
		hostnameErr   x509.HostnameError
		certInvalid   x509.CertificateInvalidError
		sysRoots      x509.SystemRootsError
		recordHdr     tls.RecordHeaderError
		certVerifyErr *tls.CertificateVerificationError
		alertErr      tls.AlertError
	)
	if errors.As(err, &unknownAuth) ||
		errors.As(err, &hostnameErr) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &sysRoots) ||
		errors.As(err, &recordHdr) ||
		errors.As(err, &certVerifyErr) ||
		errors.As(err, &alertErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:")
}

// FormatTransportError translates private tailnet transport and TLS errors into
// actionable diagnostics that clearly distinguish local gridd install/start/
// enrollment failures from remote peer reachability, policy, or TLS failures.
func FormatTransportError(err error, hostLabel, targetOrigin string) (kind ErrorKind, serverCode, message, remedy string, matched bool) {
	if err == nil {
		return "", "", "", "", false
	}
	if hostLabel == "" {
		hostLabel = targetOrigin
	}
	if hostLabel == "" {
		hostLabel = "remote host"
	}

	var tErr *tailnet.TransportDialError
	if errors.As(err, &tErr) {
		//exhaustive:enforce
		switch tErr.Code {
		case tailnet.TransportErrUnavailable:
			if !GriddInstalledFn() {
				return ErrKindPrecondition,
					string(tErr.Code),
					fmt.Sprintf("local gridd is required for tailnet connections to %s, but gridd is not installed", hostLabel),
					"install headless gridd with 'shll install gridd', start it with 'grid daemon supervise on --now', and enroll with 'grid tailscale on'",
					true
			}
			return ErrKindPrecondition,
				string(tErr.Code),
				fmt.Sprintf("local gridd is required for tailnet connections to %s, but local gridd is not running or unreachable", hostLabel),
				"start local gridd with 'grid daemon supervise on --now' (or 'grid daemon start') and check 'grid daemon supervise status'",
				true

		case tailnet.TransportErrAuthRequired:
			return ErrKindUnreachable,
				string(tErr.Code),
				fmt.Sprintf("local gridd private transport credentials rotated while connecting to %s (local gridd restarted)", hostLabel),
				"retry the command; if the error persists, check 'grid daemon supervise status'",
				true

		case tailnet.TransportErrTailnetDisabled:
			return ErrKindPrecondition,
				string(tErr.Code),
				fmt.Sprintf("local Grid embedded Tailscale is disabled — cannot reach tailnet host %s", hostLabel),
				"enroll and enable embedded Tailscale on this machine with 'grid tailscale on' (system Tailscale is not required)",
				true

		case tailnet.TransportErrTailnetNotReady:
			detail := strings.TrimSpace(tErr.Message)
			if detail != "" {
				return ErrKindPrecondition,
					string(tErr.Code),
					fmt.Sprintf("local Grid embedded Tailscale is not ready for outbound connections to %s (%s)", hostLabel, detail),
					"finish sign-in or inspect progress with 'grid tailscale status' or 'grid tailscale on'",
					true
			}
			return ErrKindPrecondition,
				string(tErr.Code),
				fmt.Sprintf("local Grid embedded Tailscale is not ready for outbound connections to %s", hostLabel),
				"finish sign-in or inspect progress with 'grid tailscale status' or 'grid tailscale on'",
				true

		case tailnet.TransportErrDestinationNotAllowed:
			addTarget := targetOrigin
			if addTarget == "" {
				addTarget = hostLabel
			}
			return ErrKindPrecondition,
				string(tErr.Code),
				fmt.Sprintf("tailnet destination %s is not registered in hosts.yaml", hostLabel),
				fmt.Sprintf("register it first with 'grid hosts add %s'", addTarget),
				true

		case tailnet.TransportErrDialFailed:
			return ErrKindUnreachable,
				string(tErr.Code),
				fmt.Sprintf("remote peer %s is unreachable over Grid's tailnet connection (local gridd is running, but the peer did not answer or Tailscale ACLs blocked access): %s", hostLabel, tErr.Message),
				"verify gridd is running on the remote peer and check reachability with 'grid hosts check'",
				true
		}
		return ErrKindUnreachable, string(tErr.Code), tErr.Error(), "check local gridd with 'grid daemon supervise status' and 'grid tailscale status'", true
	}

	if IsTLSError(err) {
		return ErrKindOperational,
			"tls_error",
			fmt.Sprintf("TLS verification failed for %s: %v", hostLabel, err),
			"verify the peer's HTTPS certificate and canonical origin (end-to-end TLS is required)",
			true
	}

	return "", "", "", "", false
}

// isAmbiguousConnectionDrop reports whether err represents a mid-flight
// transport interruption (such as local gridd restarting and severing active
// CONNECT tunnels while an HTTP request was already in flight). Pre-send dial
// errors (TransportDialError) and TLS handshake errors return false because
// the remote server never received the request.
func isAmbiguousConnectionDrop(err error) bool {
	if err == nil {
		return false
	}
	var tErr *tailnet.TransportDialError
	if errors.As(err, &tErr) {
		return false
	}
	if IsTLSError(err) {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNABORTED) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unexpected eof") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "use of closed network connection")
}
