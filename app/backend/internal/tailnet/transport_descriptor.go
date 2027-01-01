package tailnet

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"grid/internal/fsatomic"
)

const (
	// TransportDescriptorVersion is the current wire/file schema version of
	// tailnet-transport.json.
	TransportDescriptorVersion = 1

	// TransportProtocolHTTPConnect identifies the authenticated loopback HTTP
	// CONNECT private transport protocol.
	TransportProtocolHTTPConnect = "http-connect"

	// TransportUsername is the fixed Basic-auth username paired with the
	// per-boot random hex token in tailnet-transport.json.
	TransportUsername = "grid-local"

	// TransportTokenHeader is the HTTP header used by authorized local Grid
	// clients when calling loopback-only transport control endpoints such as
	// POST /api/tailscale/transport/approve.
	TransportTokenHeader = "X-Grid-Transport-Token"

	// TransportAuthRealm is the Proxy-Authenticate Basic realm emitted on 407.
	TransportAuthRealm = "grid-tailnet-transport"

	transportTokenBytes = 32
	transportFileMode   = 0o600
	transportDirMode    = 0o700
)

// TransportDescriptor is written atomically with mode 0600 by local gridd so
// authorized local Grid clients (CLI and Electron main process) can discover
// and authenticate to the loopback-only private tailnet transport.
type TransportDescriptor struct {
	Version      int    `json:"version"`
	Protocol     string `json:"protocol"`
	Address      string `json:"address"`
	ProxyURL     string `json:"proxy_url"`
	Username     string `json:"username"`
	Token        string `json:"token"`
	PID          int    `json:"pid"`
	DaemonOrigin string `json:"daemon_origin,omitempty"`
	StartedAt    string `json:"started_at"`
}

// Validate verifies that d is a well-formed, loopback-only private transport
// descriptor.
func (d TransportDescriptor) Validate() error {
	if d.Version != TransportDescriptorVersion {
		return fmt.Errorf("unsupported transport descriptor version %d (want %d)", d.Version, TransportDescriptorVersion)
	}
	if d.Protocol != TransportProtocolHTTPConnect {
		return fmt.Errorf("unsupported transport protocol %q", d.Protocol)
	}
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(d.Address))
	if err != nil {
		return fmt.Errorf("invalid transport address %q: %w", d.Address, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("transport address %q must be a loopback IP", d.Address)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid transport port %q", portStr)
	}
	if strings.TrimSpace(d.ProxyURL) != "" {
		u, err := url.Parse(d.ProxyURL)
		if err != nil || u.Scheme != "http" || u.Host != d.Address || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("transport proxy_url %q does not match loopback address %q", d.ProxyURL, d.Address)
		}
	}
	if strings.TrimSpace(d.Username) == "" {
		return errors.New("transport username must not be empty")
	}
	if len(strings.TrimSpace(d.Token)) < 32 {
		return errors.New("transport token must be at least 32 characters")
	}
	if d.DaemonOrigin != "" {
		u, err := url.Parse(d.DaemonOrigin)
		if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("invalid daemon_origin %q", d.DaemonOrigin)
		}
		h := strings.ToLower(strings.TrimSpace(u.Hostname()))
		if h != "localhost" {
			dip := net.ParseIP(h)
			if dip == nil || !dip.IsLoopback() {
				return fmt.Errorf("daemon_origin %q must be loopback", d.DaemonOrigin)
			}
		}
	}
	return nil
}

// GenerateTransportToken returns a cryptographically random 64-character hex
// token for one gridd transport server lifetime.
func GenerateTransportToken() (string, error) {
	b := make([]byte, transportTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate transport token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// WriteTransportDescriptor validates and atomically writes d to path with mode
// 0600 inside a 0700 parent directory.
func WriteTransportDescriptor(path string, d TransportDescriptor) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("transport descriptor path must not be empty")
	}
	if d.ProxyURL == "" && d.Address != "" {
		d.ProxyURL = "http://" + d.Address
	}
	if d.StartedAt == "" {
		d.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := d.Validate(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, transportDirMode); err != nil {
		return fmt.Errorf("create transport descriptor directory: %w", err)
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal transport descriptor: %w", err)
	}
	raw = append(raw, '\n')
	if err := fsatomic.WriteFile(path, raw, transportFileMode); err != nil {
		return fmt.Errorf("write transport descriptor: %w", err)
	}
	_ = os.Chmod(path, transportFileMode)
	return nil
}

// LoadTransportDescriptor reads and validates tailnet-transport.json from path.
func LoadTransportDescriptor(path string) (TransportDescriptor, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return TransportDescriptor{}, err
	}
	var d TransportDescriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		return TransportDescriptor{}, fmt.Errorf("parse transport descriptor %s: %w", path, err)
	}
	if d.ProxyURL == "" && d.Address != "" {
		d.ProxyURL = "http://" + d.Address
	}
	if err := d.Validate(); err != nil {
		return TransportDescriptor{}, fmt.Errorf("invalid transport descriptor %s: %w", path, err)
	}
	return d, nil
}

// RemoveTransportDescriptorIfTokenMatches removes path only when its current
// token matches expectedToken so a shutting-down gridd never removes a newer
// restarted gridd's descriptor.
func RemoveTransportDescriptorIfTokenMatches(path, expectedToken string) error {
	if strings.TrimSpace(path) == "" || expectedToken == "" {
		return nil
	}
	cur, err := LoadTransportDescriptor(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return nil
	}
	if cur.Token != expectedToken {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
