package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"grid/internal/gridv2"
)

const (
	// ProbeTimeout bounds each /api/health probe request.
	ProbeTimeout = 5 * time.Second
	// DefaultCheckConcurrency bounds concurrent /api/health probes in CheckAll.
	DefaultCheckConcurrency = 8

	maxProbeBodyBytes = 64 * 1024
)

// HealthAPIVersion describes the API version range advertised on GET /api/health.
type HealthAPIVersion struct {
	Current int    `json:"current"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	Header  string `json:"header"`
}

// HealthHostIdentity describes the durable host identity and metadata on GET /api/health.
type HealthHostIdentity struct {
	ID              string `json:"id,omitempty"`
	Hostname        string `json:"hostname"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	InstanceName    string `json:"instanceName,omitempty"`
	InstanceColor   string `json:"instanceColor,omitempty"`
	CanonicalURL    string `json:"canonicalUrl,omitempty"`
	CanonicalOrigin string `json:"canonicalOrigin,omitempty"`
}

// HealthStoreInfo describes store schema and sole-writer posture on GET /api/health.
type HealthStoreInfo struct {
	SchemaVersion int  `json:"schemaVersion"`
	SoleWriter    bool `json:"soleWriter"`
}

// HealthCapabilities describes runtime capabilities advertised on GET /api/health.
type HealthCapabilities struct {
	Headless       bool `json:"headless"`
	UI             bool `json:"ui"`
	GridStore      bool `json:"gridStore"`
	SoleWriter     bool `json:"soleWriter"`
	Gmux           bool `json:"gmux"`
	Tmux           bool `json:"tmux"`
	MCP            bool `json:"mcp"`
	Tunnel         bool `json:"tunnel"`
	CodeBridge     bool `json:"codeBridge"`
	APINegotiation bool `json:"apiNegotiation"`
	Hop            bool `json:"hop"`
	Git            bool `json:"git"`
	GH             bool `json:"gh"`
	WT             bool `json:"wt"`
	Fab            bool `json:"fab"`
	LinearAuth     bool `json:"linearAuth"`
}

// HealthInfo is the subset of GET /api/health consumed by host registration,
// identity verification, cache refresh, and health checking.
type HealthInfo struct {
	Status        string              `json:"status"`
	HostID        string              `json:"host_id,omitempty"`
	Hostname      string              `json:"hostname"`
	InstanceName  string              `json:"instanceName,omitempty"`
	InstanceColor string              `json:"instanceColor,omitempty"`
	CanonicalURL  string              `json:"canonicalUrl,omitempty"`
	OS            string              `json:"os,omitempty"`
	Version       string              `json:"version,omitempty"`
	Tunnel        int                 `json:"tunnel,omitempty"`
	ServerMode    string              `json:"serverMode,omitempty"`
	API           *HealthAPIVersion   `json:"api,omitempty"`
	Host          *HealthHostIdentity `json:"host,omitempty"`
	Store         *HealthStoreInfo    `json:"store,omitempty"`
	Capabilities  *HealthCapabilities `json:"capabilities,omitempty"`
}

// VerifiedHostID extracts and validates the durable host_<12> ID advertised on
// GET /api/health (preferring host.id over top-level host_id).
func (h HealthInfo) VerifiedHostID() (string, error) {
	id := ""
	if h.Host != nil && strings.TrimSpace(h.Host.ID) != "" {
		id = strings.TrimSpace(h.Host.ID)
	} else if strings.TrimSpace(h.HostID) != "" {
		id = strings.TrimSpace(h.HostID)
	}
	if id == "" {
		return "", ErrMissingHostID
	}
	if err := gridv2.ValidateHostID(id); err != nil {
		return "", fmt.Errorf("%w: %v", ErrMissingHostID, err)
	}
	return id, nil
}

// DisplayName returns the host's authoritative display label from /api/health:
// instanceName when set, falling back to the short reported hostname.
func (h HealthInfo) DisplayName() string {
	inst := strings.TrimSpace(h.InstanceName)
	if h.Host != nil && strings.TrimSpace(h.Host.InstanceName) != "" {
		inst = strings.TrimSpace(h.Host.InstanceName)
	}
	if inst != "" {
		return inst
	}
	host := strings.TrimSpace(h.Hostname)
	if h.Host != nil && strings.TrimSpace(h.Host.Hostname) != "" {
		host = strings.TrimSpace(h.Host.Hostname)
	}
	return ShortHostLabel(host)
}

// DisplayColor returns the host's authoritative accent color from /api/health
// (empty when unset or cleared).
func (h HealthInfo) DisplayColor() string {
	if h.Host != nil && strings.TrimSpace(h.Host.InstanceColor) != "" {
		return strings.TrimSpace(h.Host.InstanceColor)
	}
	return strings.TrimSpace(h.InstanceColor)
}

// CacheEntry derives the display-only cache entry from /api/health.
// Cleared values on the host produce empty fields so refreshing overwrites stale cache.
func (h HealthInfo) CacheEntry() CacheEntry {
	return CacheEntry{
		Name:          h.DisplayName(),
		InstanceColor: h.DisplayColor(),
	}
}

// CheckTarget describes one host entry to probe concurrently in CheckAll.
type CheckTarget struct {
	HostID    string
	Name      string
	URL       string
	Transport Transport
}

// CheckResult captures reachability, identity verification, version, latency,
// cache refresh, and canonical-URL drift for one probed host.
type CheckResult struct {
	HostID           string    `json:"hostId,omitempty"`
	ExpectedHostID   string    `json:"expectedHostId,omitempty"`
	ActualHostID     string    `json:"actualHostId,omitempty"`
	Name             string    `json:"name"`
	InstanceColor    string    `json:"instanceColor,omitempty"`
	URL              string    `json:"url"`
	Transport        Transport `json:"transport"`
	Reachable        bool      `json:"reachable"`
	Verified         bool      `json:"verified"`
	IdentityMismatch bool      `json:"identityMismatch,omitempty"`
	Version          string    `json:"version,omitempty"`
	CanonicalURL     string    `json:"canonicalUrl,omitempty"`
	Drift            bool      `json:"drift"`
	AutoSwitched     bool      `json:"autoSwitched,omitempty"`
	PreviousURL      string    `json:"previousUrl,omitempty"`
	LatencyMs        int64     `json:"latencyMs,omitempty"`
	Error            string    `json:"error,omitempty"`
	rawErr           error
	cacheEntry       CacheEntry
	hasCacheEntry    bool
}

// RawError returns the underlying probe error (if any) so CLI callers can
// classify transport, TLS, or HTTP errors without losing typed causes.
func (r CheckResult) RawError() error { return r.rawErr }

// APIVersionDefaultLegacy is assumed when an older server omits the api block on /api/health.
const APIVersionDefaultLegacy = 1

// CheckAPIVersionCompatibility verifies whether a client supporting [clientMin, clientMax]
// can interoperate with a server advertising HealthAPIVersion.
// When the server omits version metadata (Min == 0 && Max == 0, a pre-negotiation server),
// compatibility holds iff clientMin <= APIVersionDefaultLegacy <= clientMax.
func CheckAPIVersionCompatibility(clientMin, clientMax int, server HealthAPIVersion) error {
	if clientMin <= 0 || clientMax < clientMin {
		return fmt.Errorf("invalid client API version range %d..%d", clientMin, clientMax)
	}
	if server.Min == 0 && server.Max == 0 {
		if clientMin <= APIVersionDefaultLegacy && APIVersionDefaultLegacy <= clientMax {
			return nil
		}
		return fmt.Errorf("incompatible API version: client supports %d..%d, legacy server assumes %d", clientMin, clientMax, APIVersionDefaultLegacy)
	}
	if server.Min <= 0 || server.Max < server.Min {
		return fmt.Errorf("invalid server API version range %d..%d", server.Min, server.Max)
	}
	if clientMax < server.Min || clientMin > server.Max {
		return fmt.Errorf("incompatible API version: client supports %d..%d, server supports %d..%d", clientMin, clientMax, server.Min, server.Max)
	}
	return nil
}

// NegotiateAPIVersion returns the highest mutually supported API version in
// [clientMin, clientMax] against server, or an error if incompatible.
func NegotiateAPIVersion(clientMin, clientMax int, server HealthAPIVersion) (int, error) {
	if err := CheckAPIVersionCompatibility(clientMin, clientMax, server); err != nil {
		return 0, err
	}
	if server.Min == 0 && server.Max == 0 {
		return APIVersionDefaultLegacy, nil
	}
	if clientMax < server.Max {
		return clientMax, nil
	}
	return server.Max, nil
}

// ErrIncompatiblePeer indicates a probed server advertised an incompatible Grid
// HTTP API version range.
var ErrIncompatiblePeer = errors.New("incompatible peer API version")

// ProbeHTTPError is returned by Probe when GET <origin>/api/health returns a
// non-200 HTTP response, preserving server-provided error and hint fields.
type ProbeHTTPError struct {
	StatusCode int
	Origin     string
	Code       string
	Message    string
	Hint       string
}

func (e *ProbeHTTPError) Error() string {
	base := fmt.Sprintf("health probe %s returned HTTP %d", e.Origin, e.StatusCode)
	if e.Message != "" {
		base += ": " + e.Message
	}
	if e.Hint != "" {
		base += " — " + e.Hint
	}
	return base
}

// Probe queries GET <origin>/api/health under a bounded 5 s timeout, refuses
// redirects, caps the body at 64 KiB, and verifies HTTP 200 with status=="ok".
func Probe(ctx context.Context, client *http.Client, origin string) (HealthInfo, time.Duration, error) {
	norm, err := NormalizeOrigin(origin)
	if err != nil {
		return HealthInfo{}, 0, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()

	var hc http.Client
	if client != nil {
		hc = *client
	}
	if hc.Timeout == 0 || hc.Timeout > ProbeTimeout {
		hc.Timeout = ProbeTimeout
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, norm+"/api/health", nil)
	if err != nil {
		return HealthInfo{}, 0, fmt.Errorf("building health request for %s: %w", norm, err)
	}
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := hc.Do(req)
	latency := time.Since(start)
	if err != nil {
		return HealthInfo{}, latency, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		var doc struct {
			Error string `json:"error"`
			Code  string `json:"code"`
			Hint  string `json:"hint"`
		}
		_ = json.Unmarshal(rawErr, &doc)
		return HealthInfo{}, latency, &ProbeHTTPError{
			StatusCode: resp.StatusCode,
			Origin:     norm,
			Code:       strings.TrimSpace(doc.Code),
			Message:    strings.TrimSpace(doc.Error),
			Hint:       strings.TrimSpace(doc.Hint),
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeBodyBytes+1))
	if err != nil {
		return HealthInfo{}, latency, fmt.Errorf("reading health response from %s: %w", norm, err)
	}
	if len(body) > maxProbeBodyBytes {
		return HealthInfo{}, latency, fmt.Errorf("health response from %s exceeded %d bytes", norm, maxProbeBodyBytes)
	}

	var info HealthInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return HealthInfo{}, latency, fmt.Errorf("decoding health response from %s: %w", norm, err)
	}
	if info.Status != "ok" {
		return HealthInfo{}, latency, fmt.Errorf("health probe %s returned status %q", norm, info.Status)
	}
	// Normalize canonicalUrl from host.canonicalOrigin / host.canonicalUrl / canonicalUrl.
	rawCanon := strings.TrimSpace(info.CanonicalURL)
	if rawCanon == "" && info.Host != nil {
		rawCanon = strings.TrimSpace(info.Host.CanonicalOrigin)
		if rawCanon == "" {
			rawCanon = strings.TrimSpace(info.Host.CanonicalURL)
		}
	}
	if rawCanon != "" {
		if normCanonical, err := NormalizeOrigin(rawCanon); err == nil {
			info.CanonicalURL = normCanonical
		} else {
			info.CanonicalURL = ""
		}
	}
	return info, latency, nil
}

// VerifiedProbeResult captures the verified origin, durable host_id, and fresh
// display cache obtained from probing a remote host (and verifying its
// advertised canonical origin when different).
type VerifiedProbeResult struct {
	Origin       string
	HostID       string
	Health       HealthInfo
	Cache        CacheEntry
	AdoptedCanon bool
}

// ProbeAndVerifyCanonical probes rawURL, validates its durable host_id, and —
// if the host advertises a different canonical HTTPS remote origin — probes
// that canonical origin too and adopts it ONLY if both reach the exact same
// host_id. If the advertised canonical origin reports a different host_id, it
// fails closed with IdentityMismatchError.
func ProbeAndVerifyCanonical(ctx context.Context, client *http.Client, rawURL string) (VerifiedProbeResult, error) {
	return ProbeAndVerifyCanonicalWithHook(ctx, client, rawURL, nil)
}

// ProbeAndVerifyCanonicalWithHook behaves like ProbeAndVerifyCanonical and
// invokes beforeProbe (when non-nil) immediately before probing each remote
// origin (strictly outside any store lock). Callers use beforeProbe to request
// bounded explicit initial health-verification approval from local gridd's
// private tailnet transport before saving a newly added host.
func ProbeAndVerifyCanonicalWithHook(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	beforeProbe func(ctx context.Context, origin string) error,
) (VerifiedProbeResult, error) {
	norm, err := NormalizeRemoteOrigin(rawURL)
	if err != nil {
		return VerifiedProbeResult{}, err
	}
	if beforeProbe != nil {
		if err := beforeProbe(ctx, norm); err != nil {
			return VerifiedProbeResult{}, err
		}
	}
	info, _, err := Probe(ctx, client, norm)
	if err != nil {
		return VerifiedProbeResult{}, err
	}
	if info.API != nil {
		if verr := CheckAPIVersionCompatibility(gridv2.APIVersionMin, gridv2.APIVersionMax, *info.API); verr != nil {
			return VerifiedProbeResult{}, fmt.Errorf("%s: %w (%v)", norm, ErrIncompatiblePeer, verr)
		}
	}
	hostID, err := info.VerifiedHostID()
	if err != nil {
		return VerifiedProbeResult{}, fmt.Errorf("%s: %w", norm, err)
	}

	finalOrigin := norm
	finalHealth := info
	adopted := false

	if info.CanonicalURL != "" {
		if normCanon, cerr := NormalizeRemoteOrigin(info.CanonicalURL); cerr == nil && normCanon != norm {
			if beforeProbe != nil {
				_ = beforeProbe(ctx, normCanon)
			}
			canonInfo, _, perr := Probe(ctx, client, normCanon)
			if perr == nil {
				if canonInfo.API != nil {
					if verr := CheckAPIVersionCompatibility(gridv2.APIVersionMin, gridv2.APIVersionMax, *canonInfo.API); verr != nil {
						return VerifiedProbeResult{}, fmt.Errorf("advertised canonical origin %s: %w (%v)", normCanon, ErrIncompatiblePeer, verr)
					}
				}
				canonID, idErr := canonInfo.VerifiedHostID()
				if idErr != nil {
					return VerifiedProbeResult{}, fmt.Errorf("advertised canonical origin %s did not report a valid host_id: %w", normCanon, idErr)
				}
				if canonID != hostID {
					return VerifiedProbeResult{}, &IdentityMismatchError{
						URL:            normCanon,
						ExpectedHostID: hostID,
						ActualHostID:   canonID,
					}
				}
				finalOrigin = normCanon
				finalHealth = canonInfo
				adopted = true
			}
		}
	}

	return VerifiedProbeResult{
		Origin:       finalOrigin,
		HostID:       hostID,
		Health:       finalHealth,
		Cache:        finalHealth.CacheEntry(),
		AdoptedCanon: adopted,
	}, nil
}

// VerifyAndUpdateURL accepts an explicit URL change for a verified registered
// host ONLY after probing newURL and confirming it reports the exact same
// host_id. Rejects remote HTTP, loopback, credentials, unverified entries,
// identity mismatches, self-references, and URL collisions without modifying disk.
func VerifyAndUpdateURL(
	ctx context.Context,
	client *http.Client,
	hostsPath string,
	target Host,
	newURL string,
	selfHostID string,
	selfCanonical string,
	selfOrigins []string,
) (Host, CacheEntry, error) {
	if !target.Verified() {
		return Host{}, CacheEntry{}, fmt.Errorf("%w: %s must be verified before changing its URL", ErrUnverifiedHost, target.URL)
	}
	normNew, err := NormalizeRemoteOrigin(newURL)
	if err != nil {
		return Host{}, CacheEntry{}, err
	}
	if IsSelf(normNew, "", selfCanonical, selfOrigins) {
		return Host{}, CacheEntry{}, fmt.Errorf("refusing to point host %s to this host (%s)", target.HostID, normNew)
	}

	info, _, err := Probe(ctx, client, normNew)
	if err != nil {
		return Host{}, CacheEntry{}, fmt.Errorf("could not reach %s/api/health (%w)", normNew, err)
	}
	actualID, err := info.VerifiedHostID()
	if err != nil {
		return Host{}, CacheEntry{}, fmt.Errorf("%s: %w", normNew, err)
	}
	if (selfHostID != "" && actualID == selfHostID) || IsSelf(normNew, info.CanonicalURL, selfCanonical, selfOrigins) {
		return Host{}, CacheEntry{}, fmt.Errorf("refusing to point host %s to this host (%s)", target.HostID, normNew)
	}
	if actualID != target.HostID {
		return Host{}, CacheEntry{}, &IdentityMismatchError{
			URL:            normNew,
			ExpectedHostID: target.HostID,
			ActualHostID:   actualID,
		}
	}

	cache := info.CacheEntry()
	updated, err := UpdateURLByID(hostsPath, target.HostID, normNew, &cache)
	if err != nil {
		return Host{}, CacheEntry{}, err
	}
	return updated, cache, nil
}

// CheckAll probes targets concurrently with bounded concurrency, verifying
// host_id identity and detecting canonicalUrl drift, returning results in the
// exact input order.
func CheckAll(ctx context.Context, client *http.Client, targets []CheckTarget, maxConcurrency int) []CheckResult {
	if len(targets) == 0 {
		return []CheckResult{}
	}
	if maxConcurrency <= 0 {
		maxConcurrency = DefaultCheckConcurrency
	}
	if maxConcurrency > len(targets) {
		maxConcurrency = len(targets)
	}

	results := make([]CheckResult, len(targets))
	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup

	for i, tgt := range targets {
		transport := tgt.Transport
		if transport == "" {
			transport = ClassifyTransport(tgt.URL)
		}
		results[i] = CheckResult{
			HostID:         tgt.HostID,
			ExpectedHostID: tgt.HostID,
			Name:           tgt.Name,
			URL:            tgt.URL,
			Transport:      transport,
			Verified:       tgt.HostID != "",
		}

		wg.Add(1)
		go func(idx int, target CheckTarget) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			info, latency, err := Probe(ctx, client, target.URL)
			if err != nil {
				results[idx].rawErr = err
				results[idx].Error = err.Error()
				return
			}
			if info.API != nil {
				if verr := CheckAPIVersionCompatibility(gridv2.APIVersionMin, gridv2.APIVersionMax, *info.API); verr != nil {
					incompatErr := fmt.Errorf("%s: %w (%v)", target.URL, ErrIncompatiblePeer, verr)
					results[idx].rawErr = incompatErr
					results[idx].Error = incompatErr.Error()
					return
				}
			}
			results[idx].Reachable = true
			results[idx].Version = info.Version
			results[idx].CanonicalURL = info.CanonicalURL
			results[idx].LatencyMs = latency.Milliseconds()

			actualID, idErr := info.VerifiedHostID()
			if idErr != nil {
				if target.HostID != "" {
					results[idx].IdentityMismatch = true
					results[idx].Verified = false
					results[idx].Error = fmt.Sprintf("host %s did not report expected host_id %s (%v)", target.URL, target.HostID, idErr)
				} else {
					results[idx].Verified = false
					results[idx].Error = fmt.Sprintf("host %s did not report a valid host_id (%v)", target.URL, idErr)
				}
				return
			}

			results[idx].ActualHostID = actualID
			if target.HostID != "" && actualID != target.HostID {
				results[idx].IdentityMismatch = true
				results[idx].Verified = false
				results[idx].Error = (&IdentityMismatchError{
					URL:            target.URL,
					ExpectedHostID: target.HostID,
					ActualHostID:   actualID,
				}).Error()
				return
			}

			results[idx].HostID = actualID
			results[idx].Verified = true
			ce := info.CacheEntry()
			results[idx].cacheEntry = ce
			results[idx].hasCacheEntry = true
			if ce.Name != "" {
				results[idx].Name = ce.Name
			}
			results[idx].InstanceColor = ce.InstanceColor

			if info.CanonicalURL != "" {
				if normURL, err := NormalizeOrigin(target.URL); err == nil && info.CanonicalURL != normURL {
					results[idx].Drift = true
				}
			}
		}(i, tgt)
	}

	wg.Wait()
	return results
}

// CheckAndRefresh runs CheckAll, verifies newly probed offline entries,
// refreshes cache[host_id] from each verified host (including cleared values),
// and for each verified reachable *.ts.net host whose *.ts.net canonicalUrl
// differs, probes GET <canonicalUrl>/api/health first and verifies the exact
// same host_id before updating hosts.yaml in place. Identity mismatches are
// never silently overwritten.
func CheckAndRefresh(ctx context.Context, client *http.Client, hostsPath string, targets []CheckTarget, maxConcurrency int) []CheckResult {
	return CheckAndRefreshWithHook(ctx, client, hostsPath, targets, maxConcurrency, nil)
}

// CheckAndRefreshWithHook behaves like CheckAndRefresh and invokes
// beforeCanonicalProbe (when non-nil) immediately before probing a drifted
// *.ts.net canonicalUrl (outside any store lock).
func CheckAndRefreshWithHook(
	ctx context.Context,
	client *http.Client,
	hostsPath string,
	targets []CheckTarget,
	maxConcurrency int,
	beforeCanonicalProbe func(ctx context.Context, origin string) error,
) []CheckResult {
	results := CheckAll(ctx, client, targets, maxConcurrency)
	if hostsPath == "" || len(results) == 0 {
		return results
	}

	// Step 1: bind host_id for previously unverified entries and refresh cache for verified entries.
	for i := range results {
		res := &results[i]
		if !res.Reachable || res.IdentityMismatch || !res.Verified || res.ActualHostID == "" {
			continue
		}
		if res.ExpectedHostID == "" {
			_, _, err := UpsertVerified(hostsPath, res.URL, res.ActualHostID, res.cacheEntry)
			if err != nil {
				if errors.Is(err, ErrHostIDCollision) || errors.Is(err, ErrIdentityMismatch) {
					res.Verified = false
					res.Error = err.Error()
				}
				continue
			}
		} else if res.hasCacheEntry {
			_, _ = RefreshCache(hostsPath, res.ActualHostID, res.cacheEntry)
		}
	}

	// Step 2: reachability + same-host_id gated auto-switch for *.ts.net canonicalUrl drift.
	var eligible []int
	for i, res := range results {
		if res.Reachable && res.Verified && !res.IdentityMismatch && res.HostID != "" && CanAutoSwitchURL(res.URL, res.CanonicalURL) {
			eligible = append(eligible, i)
		}
	}
	if len(eligible) == 0 {
		return results
	}

	conc := maxConcurrency
	if conc <= 0 {
		conc = DefaultCheckConcurrency
	}
	if conc > len(eligible) {
		conc = len(eligible)
	}

	type canonProbe struct {
		ok    bool
		cache CacheEntry
	}
	probes := make([]canonProbe, len(results))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for _, idx := range eligible {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if beforeCanonicalProbe != nil {
				if err := beforeCanonicalProbe(ctx, results[i].CanonicalURL); err != nil {
					return
				}
			}
			info, _, err := Probe(ctx, client, results[i].CanonicalURL)
			if err != nil {
				return
			}
			actualID, idErr := info.VerifiedHostID()
			if idErr != nil || actualID != results[i].HostID {
				return
			}
			probes[i] = canonProbe{ok: true, cache: info.CacheEntry()}
		}(idx)
	}
	wg.Wait()

	for _, idx := range eligible {
		if !probes[idx].ok {
			continue
		}
		res := results[idx]
		ce := probes[idx].cache
		updated, err := UpdateURLByID(hostsPath, res.HostID, res.CanonicalURL, &ce)
		if err != nil {
			continue
		}
		results[idx].PreviousURL = res.URL
		results[idx].URL = updated.URL
		results[idx].Transport = ClassifyTransport(updated.URL)
		results[idx].Drift = false
		results[idx].AutoSwitched = true
		if ce.Name != "" {
			results[idx].Name = ce.Name
		}
		results[idx].InstanceColor = ce.InstanceColor
	}

	return results
}
