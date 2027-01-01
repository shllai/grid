package tailnet

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"grid/internal/gridv2"
)

const (
	// DefaultApprovalTTL is the lifetime of an explicit user-requested initial
	// health verification grant before the host is persisted in hosts.yaml.
	DefaultApprovalTTL = 60 * time.Second
	// MaxApprovalTTL caps the maximum lifetime of any temporary approval grant.
	MaxApprovalTTL = 120 * time.Second
	// MaxActiveApprovals bounds the number of concurrent temporary destination
	// verification grants held in memory.
	MaxActiveApprovals = 32
)

// ApprovalPurpose identifies why a temporary destination approval was granted.
type ApprovalPurpose string

const (
	ApprovalPurposeHealthVerify ApprovalPurpose = "health_verify"
	ApprovalPurposeHostLink     ApprovalPurpose = "host_link"
)

// ParseApprovalPurpose validates raw into a closed ApprovalPurpose (empty
// defaults to ApprovalPurposeHealthVerify).
func ParseApprovalPurpose(raw string) (ApprovalPurpose, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ApprovalPurposeHealthVerify, nil
	}
	switch ApprovalPurpose(trimmed) {
	case ApprovalPurposeHealthVerify, ApprovalPurposeHostLink:
		return ApprovalPurpose(trimmed), nil
	default:
		return "", fmt.Errorf("invalid approval purpose %q (want health_verify or host_link)", raw)
	}
}

// ApprovalGrant records an explicit, bounded temporary approval for verifying
// a candidate tailnet HTTPS origin before it is saved to hosts.yaml.
type ApprovalGrant struct {
	Origin    string          `json:"origin"`
	Authority string          `json:"authority"`
	Purpose   ApprovalPurpose `json:"purpose"`
	ExpiresAt time.Time       `json:"expires_at"`
}

// IsTailnetHost reports whether hostOrAddr refers to a tailnet DNS FQDN
// (`*.ts.net`, or `*.<extraTailnetSuffix>` when configured for a custom
// control server such as Headscale). IP literals, bare suffixes, loopback,
// and non-tailnet domains always return false.
func IsTailnetHost(hostOrAddr, extraTailnetSuffix string) bool {
	host := strings.TrimSpace(hostOrAddr)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	host = strings.TrimSuffix(host, ".")
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	if !isValidFQDNHost(host) {
		return false
	}
	if hasDomainSuffix(host, "ts.net") {
		return true
	}
	suffix := normalizeDomainSuffix(extraTailnetSuffix)
	if suffix != "" && hasDomainSuffix(host, suffix) {
		return true
	}
	return false
}

func normalizeDomainSuffix(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, ".")
	s = strings.TrimSuffix(s, ".")
	if s == "" || strings.Contains(s, "..") || !strings.Contains(s, ".") {
		return ""
	}
	if net.ParseIP(s) != nil || !isValidFQDNHost(s) {
		return ""
	}
	return s
}

func hasDomainSuffix(host, suffix string) bool {
	dotSuffix := "." + suffix
	return len(host) > len(dotSuffix) && strings.HasSuffix(host, dotSuffix)
}

func isValidFQDNHost(host string) bool {
	_, err := gridv2.ValidateHTTPSFQDNOrigin("https://" + host)
	return err == nil
}

// ParseTailnetHTTPSOrigin validates rawOrigin as a strict canonical HTTPS FQDN
// origin pointing to a tailnet host and returns its normalized origin and
// `host:port` authority (defaulting to port 443).
func ParseTailnetHTTPSOrigin(rawOrigin, extraTailnetSuffix string) (normalizedOrigin, authority string, err error) {
	norm, err := gridv2.ValidateHTTPSFQDNOrigin(strings.TrimSpace(rawOrigin))
	if err != nil {
		return "", "", fmt.Errorf("invalid HTTPS origin: %w", err)
	}
	u, err := url.Parse(norm)
	if err != nil {
		return "", "", fmt.Errorf("parse HTTPS origin: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if !IsTailnetHost(host, extraTailnetSuffix) {
		return "", "", fmt.Errorf("origin %q is not a tailnet destination", norm)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return norm, net.JoinHostPort(host, port), nil
}

// NormalizeConnectAuthority parses and validates a CONNECT request authority
// (`host:port`), rejecting IP literals, single-label names, invalid ports,
// whitespace, and non-FQDN hosts.
func NormalizeConnectAuthority(rawAuthority string) (host string, port int, authority string, err error) {
	trimmed := strings.TrimSpace(rawAuthority)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n/\\") {
		return "", 0, "", errors.New("destination must be a valid host:port")
	}
	h, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", 0, "", errors.New("destination must be host:port")
	}
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	if h == "" || net.ParseIP(h) != nil {
		return "", 0, "", errors.New("destination host must be a DNS FQDN, not an IP literal")
	}
	if !isValidFQDNHost(h) {
		return "", 0, "", fmt.Errorf("destination host %q is not a valid DNS FQDN", h)
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return "", 0, "", fmt.Errorf("destination port %q must be in 1..65535", portStr)
	}
	return h, p, net.JoinHostPort(h, strconv.Itoa(p)), nil
}

// ExtractRegisteredOriginsFromHostsYAML reads raw origin strings (`url` and
// `canonical_url`) from hosts.yaml, supporting both schema version 1 and
// schema version 2 without coupling internal/tailnet to internal/hosts.
// Missing files return (nil, nil).
func ExtractRegisteredOriginsFromHostsYAML(hostsPath string) ([]string, error) {
	if strings.TrimSpace(hostsPath) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(hostsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Hosts []struct {
			URL          string `yaml:"url"`
			CanonicalURL string `yaml:"canonical_url"`
		} `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse hosts.yaml: %w", err)
	}
	out := make([]string, 0, len(doc.Hosts)*2)
	for _, h := range doc.Hosts {
		if u := strings.TrimSpace(h.URL); u != "" {
			out = append(out, u)
		}
		if c := strings.TrimSpace(h.CanonicalURL); c != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

// DestinationPolicyOptions configures a DestinationPolicy.
type DestinationPolicyOptions struct {
	// HostsPath, when set and RegisteredOrigins is nil, reads registered host
	// origins dynamically from hosts.yaml.
	HostsPath string
	// RegisteredOrigins overrides hosts.yaml reading when non-nil.
	RegisteredOrigins func() ([]string, error)
	// TailnetSuffix optionally returns the active tailnet DNS suffix (e.g. from
	// Manager.Status().Tailnet) in addition to the standard `.ts.net` suffix.
	TailnetSuffix func() string
	// Now overrides the clock for deterministic expiry tests.
	Now func() time.Time
}

// DestinationPolicy strictly gates which tailnet destinations the local
// private transport may dial: only registered Grid hosts and explicit,
// short-lived user-requested verification grants are permitted.
type DestinationPolicy struct {
	registeredOrigins func() ([]string, error)
	tailnetSuffix     func() string
	nowFn             func() time.Time

	mu     sync.Mutex
	grants map[string]ApprovalGrant // keyed by normalized authority "fqdn:port"
}

// NewDestinationPolicy constructs a DestinationPolicy.
func NewDestinationPolicy(opts DestinationPolicyOptions) *DestinationPolicy {
	regFn := opts.RegisteredOrigins
	if regFn == nil && strings.TrimSpace(opts.HostsPath) != "" {
		path := opts.HostsPath
		regFn = func() ([]string, error) {
			return ExtractRegisteredOriginsFromHostsYAML(path)
		}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &DestinationPolicy{
		registeredOrigins: regFn,
		tailnetSuffix:     opts.TailnetSuffix,
		nowFn:             nowFn,
		grants:            make(map[string]ApprovalGrant),
	}
}

func (p *DestinationPolicy) activeSuffix() string {
	if p == nil || p.tailnetSuffix == nil {
		return ""
	}
	return normalizeDomainSuffix(p.tailnetSuffix())
}

// Approve records a bounded, explicit verification grant for rawOrigin (e.g.
// initial health verification during Add existing host / Link new host).
func (p *DestinationPolicy) Approve(rawOrigin string, purpose ApprovalPurpose, ttl time.Duration) (ApprovalGrant, error) {
	if p == nil {
		return ApprovalGrant{}, errors.New("destination policy unavailable")
	}
	parsedPurpose, err := ParseApprovalPurpose(string(purpose))
	if err != nil {
		return ApprovalGrant{}, err
	}
	normOrigin, authority, err := ParseTailnetHTTPSOrigin(rawOrigin, p.activeSuffix())
	if err != nil {
		return ApprovalGrant{}, err
	}
	if ttl <= 0 {
		ttl = DefaultApprovalTTL
	}
	if ttl > MaxApprovalTTL {
		ttl = MaxApprovalTTL
	}
	now := p.nowFn().UTC()
	grant := ApprovalGrant{
		Origin:    normOrigin,
		Authority: authority,
		Purpose:   parsedPurpose,
		ExpiresAt: now.Add(ttl),
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneExpiredLocked(now)
	if _, exists := p.grants[authority]; !exists && len(p.grants) >= MaxActiveApprovals {
		return ApprovalGrant{}, fmt.Errorf("too many active verification approvals (limit %d)", MaxActiveApprovals)
	}
	p.grants[authority] = grant
	return grant, nil
}

// Revoke removes a temporary verification grant for rawOrigin if present.
func (p *DestinationPolicy) Revoke(rawOrigin string) bool {
	if p == nil {
		return false
	}
	_, authority, err := ParseTailnetHTTPSOrigin(rawOrigin, p.activeSuffix())
	if err != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.grants[authority]; !ok {
		return false
	}
	delete(p.grants, authority)
	return true
}

// ClearApprovals removes all temporary verification grants.
func (p *DestinationPolicy) ClearApprovals() {
	if p == nil {
		return
	}
	p.mu.Lock()
	clear(p.grants)
	p.mu.Unlock()
}

// ActiveApprovalCount returns the number of unexpired temporary verification grants.
func (p *DestinationPolicy) ActiveApprovalCount() int {
	if p == nil {
		return 0
	}
	now := p.nowFn().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneExpiredLocked(now)
	return len(p.grants)
}

func (p *DestinationPolicy) pruneExpiredLocked(now time.Time) {
	for k, g := range p.grants {
		if !now.Before(g.ExpiresAt) {
			delete(p.grants, k)
		}
	}
}

// Check verifies whether rawAuthority (`host:port`) is an approved tailnet
// destination. Returns the normalized authority or an error explaining why
// forwarding was refused.
func (p *DestinationPolicy) Check(rawAuthority string) (string, error) {
	if p == nil {
		return "", errors.New("destination policy unavailable")
	}
	host, _, authority, err := NormalizeConnectAuthority(rawAuthority)
	if err != nil {
		return "", err
	}
	suffix := p.activeSuffix()
	if !IsTailnetHost(host, suffix) {
		return "", fmt.Errorf("destination %q is not a tailnet host; arbitrary forwarding is forbidden", authority)
	}

	now := p.nowFn().UTC()
	p.mu.Lock()
	p.pruneExpiredLocked(now)
	_, granted := p.grants[authority]
	p.mu.Unlock()
	if granted {
		return authority, nil
	}

	if p.registeredOrigins != nil {
		origins, err := p.registeredOrigins()
		if err != nil {
			return "", fmt.Errorf("load registered hosts: %w", err)
		}
		for _, rawOrigin := range origins {
			_, regAuth, parseErr := ParseTailnetHTTPSOrigin(rawOrigin, suffix)
			if parseErr == nil && regAuth == authority {
				return authority, nil
			}
		}
	}

	return "", fmt.Errorf("destination %q is not a registered Grid host or approved for initial verification", authority)
}

// ApprovedTailnetHosts returns a sorted deduplicated list of currently approved
// tailnet hostnames (both registered hosts and active verification grants).
func (p *DestinationPolicy) ApprovedTailnetHosts() []string {
	if p == nil {
		return nil
	}
	suffix := p.activeSuffix()
	seen := make(map[string]struct{})

	now := p.nowFn().UTC()
	p.mu.Lock()
	p.pruneExpiredLocked(now)
	for auth := range p.grants {
		if h, _, err := net.SplitHostPort(auth); err == nil {
			seen[h] = struct{}{}
		}
	}
	p.mu.Unlock()

	if p.registeredOrigins != nil {
		if origins, err := p.registeredOrigins(); err == nil {
			for _, rawOrigin := range origins {
				if _, auth, parseErr := ParseTailnetHTTPSOrigin(rawOrigin, suffix); parseErr == nil {
					if h, _, err := net.SplitHostPort(auth); err == nil {
						seen[h] = struct{}{}
					}
				}
			}
		}
	}

	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}
