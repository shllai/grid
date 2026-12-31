package hosts

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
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
	ID            string `json:"id,omitempty"`
	Hostname      string `json:"hostname"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	InstanceName  string `json:"instanceName,omitempty"`
	InstanceColor string `json:"instanceColor,omitempty"`
	CanonicalURL  string `json:"canonicalUrl,omitempty"`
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

// HealthInfo is the subset of GET /api/health consumed by host registration
// and health checking.
type HealthInfo struct {
	Status       string              `json:"status"`
	Hostname     string              `json:"hostname"`
	InstanceName string              `json:"instanceName,omitempty"`
	CanonicalURL string              `json:"canonicalUrl,omitempty"`
	OS           string              `json:"os,omitempty"`
	Version      string              `json:"version,omitempty"`
	Tunnel       int                 `json:"tunnel,omitempty"`
	ServerMode   string              `json:"serverMode,omitempty"`
	API          *HealthAPIVersion   `json:"api,omitempty"`
	Host         *HealthHostIdentity `json:"host,omitempty"`
	Store        *HealthStoreInfo    `json:"store,omitempty"`
	Capabilities *HealthCapabilities `json:"capabilities,omitempty"`
}

// CheckTarget describes one host entry to probe concurrently in CheckAll.
type CheckTarget struct {
	Name         string
	URL          string
	CanonicalURL string
	Transport    Transport
}

// CheckResult captures the reachability, version, latency, and canonical-URL
// drift (or reachability-gated auto-switch) for one probed host.
type CheckResult struct {
	Name               string    `json:"name"`
	URL                string    `json:"url"`
	Transport          Transport `json:"transport"`
	Reachable          bool      `json:"reachable"`
	Version            string    `json:"version,omitempty"`
	CanonicalURL       string    `json:"canonicalUrl,omitempty"`
	StoredCanonicalURL string    `json:"storedCanonicalUrl,omitempty"`
	Drift              bool      `json:"drift"`
	AutoSwitched       bool      `json:"autoSwitched,omitempty"`
	PreviousURL        string    `json:"previousUrl,omitempty"`
	LatencyMs          int64     `json:"latencyMs,omitempty"`
	Error              string    `json:"error,omitempty"`
	derivedName        string
}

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
		return HealthInfo{}, latency, fmt.Errorf("health probe %s returned HTTP %d", norm, resp.StatusCode)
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
	if info.CanonicalURL != "" {
		if normCanonical, err := NormalizeOrigin(info.CanonicalURL); err == nil {
			info.CanonicalURL = normCanonical
		} else {
			info.CanonicalURL = ""
		}
	}
	return info, latency, nil
}

// CheckAll probes targets concurrently with bounded concurrency and returns
// results in the exact input order.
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
			Name:               tgt.Name,
			URL:                tgt.URL,
			Transport:          transport,
			StoredCanonicalURL: tgt.CanonicalURL,
		}

		wg.Add(1)
		go func(idx int, target CheckTarget, tr Transport) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			info, latency, err := Probe(ctx, client, target.URL)
			if err != nil {
				results[idx].Error = err.Error()
				return
			}
			results[idx].Reachable = true
			results[idx].Version = info.Version
			results[idx].CanonicalURL = info.CanonicalURL
			results[idx].LatencyMs = latency.Milliseconds()
			if derived, err := DeriveName(info); err == nil {
				results[idx].derivedName = derived
			}

			if info.CanonicalURL != "" {
				if !IsLoopbackOrigin(target.URL) {
					if normURL, err := NormalizeOrigin(target.URL); err == nil && info.CanonicalURL != normURL {
						results[idx].Drift = true
					} else if target.CanonicalURL != "" {
						if normCanon, err := NormalizeOrigin(target.CanonicalURL); err == nil && info.CanonicalURL != normCanon {
							results[idx].Drift = true
						}
					}
				} else {
					expected := target.CanonicalURL
					if expected == "" {
						expected = target.URL
					}
					if normExpected, err := NormalizeOrigin(expected); err == nil && info.CanonicalURL != normExpected {
						results[idx].Drift = true
					}
				}
			}
		}(i, tgt, transport)
	}

	wg.Wait()
	return results
}

// CheckAndAutoSwitch runs CheckAll, refreshes cached peer names in hostsPath
// from /api/health (DeriveName) when changed and collision-free, and for each
// reachable non-loopback host whose *.ts.net URL differs from its reported
// *.ts.net canonicalUrl, probes GET <canonicalUrl>/api/health first. Only when
// that probe succeeds and no collision occurs in hostsPath does it atomically
// update hosts.yaml in place and reflect the new URL with Drift=false and
// AutoSwitched=true.
func CheckAndAutoSwitch(ctx context.Context, client *http.Client, hostsPath string, targets []CheckTarget, maxConcurrency int) []CheckResult {
	results := CheckAll(ctx, client, targets, maxConcurrency)
	if hostsPath == "" || len(results) == 0 {
		return results
	}

	var eligible []int
	for i, res := range results {
		if res.Reachable && CanAutoSwitchURL(res.URL, res.CanonicalURL) {
			eligible = append(eligible, i)
		}
	}
	if len(eligible) > 0 {
		conc := maxConcurrency
		if conc <= 0 {
			conc = DefaultCheckConcurrency
		}
		if conc > len(eligible) {
			conc = len(eligible)
		}

		probeOK := make([]bool, len(results))
		sem := make(chan struct{}, conc)
		var wg sync.WaitGroup
		for _, idx := range eligible {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				if _, _, err := Probe(ctx, client, results[i].CanonicalURL); err == nil {
					probeOK[i] = true
				}
			}(idx)
		}
		wg.Wait()

		for _, idx := range eligible {
			if !probeOK[idx] {
				continue
			}
			res := results[idx]
			updated, err := UpdateURL(hostsPath, res.Name, res.CanonicalURL, res.CanonicalURL)
			if err != nil {
				continue
			}
			results[idx].PreviousURL = res.URL
			results[idx].URL = updated.URL
			results[idx].StoredCanonicalURL = updated.CanonicalURL
			results[idx].Transport = ClassifyTransport(updated.URL)
			results[idx].Drift = false
			results[idx].AutoSwitched = true
		}
	}

	// Refresh cached peer names from /api/health when unambiguous (no collision).
	for i, res := range results {
		if !res.Reachable || res.derivedName == "" || res.derivedName == res.Name {
			continue
		}
		updated, err := UpdateName(hostsPath, res.Name, res.derivedName)
		if err != nil {
			continue
		}
		results[i].Name = updated.Name
	}

	return results
}
