package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"grid/internal/hosts"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

const (
	hostsLinkHTTPTimeout     = 15 * time.Second
	hostsLinkMaxRespBodySize = 64 * 1024
	hostsLinkMaxBodySize     = 16 * 1024
)

type hostSelfResponse struct {
	HostID        string `json:"hostId,omitempty"`
	Hostname      string `json:"hostname"`
	InstanceName  string `json:"instanceName,omitempty"`
	InstanceColor string `json:"instanceColor,omitempty"`
	CanonicalURL  string `json:"canonicalUrl,omitempty"`
	Version       string `json:"version,omitempty"`
	OS            string `json:"os"`
}

type hostListEntry struct {
	HostID        string          `json:"hostId,omitempty"`
	Name          string          `json:"name"`
	InstanceColor string          `json:"instanceColor,omitempty"`
	URL           string          `json:"url"`
	Transport     hosts.Transport `json:"transport"`
	Verified      bool            `json:"verified"`
	Default       bool            `json:"default,omitempty"`
}

type hostsListResponse struct {
	Self         hostSelfResponse    `json:"self"`
	DefaultHost  string              `json:"defaultHost,omitempty"`
	Hosts        []hostListEntry     `json:"hosts"`
	LegacyIssues []hosts.LegacyIssue `json:"legacyIssues,omitempty"`
}

type hostsAddRequest struct {
	URL     string `json:"url"`
	Name    string `json:"name,omitempty"`
	NoProbe bool   `json:"noProbe"`
	Offline bool   `json:"offline"`
}

type hostsAddResponse struct {
	Host     hostListEntry `json:"host"`
	Probed   bool          `json:"probed"`
	Existing bool          `json:"existing"`
	Warning  string        `json:"warning,omitempty"`
}

type hostsRemoveRequest struct {
	HostID string `json:"hostId,omitempty"`
	URL    string `json:"url,omitempty"`
	Name   string `json:"name,omitempty"`
}

type hostsCheckRequest struct {
	HostID string   `json:"hostId,omitempty"`
	Name   string   `json:"name,omitempty"`
	Names  []string `json:"names,omitempty"`
}

type hostsUpdateURLRequest struct {
	HostID     string `json:"hostId,omitempty"`
	CurrentURL string `json:"currentUrl,omitempty"`
	Name       string `json:"name,omitempty"`
	URL        string `json:"url"`
}

type hostsLinkRequest struct {
	PeerURL string `json:"peerUrl"`
	Name    string `json:"name"`
	OneWay  bool   `json:"oneWay"`
}

type hostsLinkResponse struct {
	SelfURL         string `json:"selfUrl"`
	SelfName        string `json:"selfName"`
	PeerURL         string `json:"peerUrl"`
	PeerName        string `json:"peerName,omitempty"`
	Mutual          bool   `json:"mutual"`
	ExistingOnPeer  bool   `json:"existingOnPeer"`
	ExistingLocally bool   `json:"existingLocally"`
	Warning         string `json:"warning,omitempty"`
}

func isTsnetDialHost(addr string) bool {
	return tailnet.IsTailnetHost(addr, "")
}

func (s *Server) isTailnetDialTarget(addr string) bool {
	extraSuffix := ""
	if s.tailnet != nil {
		extraSuffix = s.tailnet.Status().Tailnet
	}
	return tailnet.IsTailnetHost(addr, extraSuffix)
}

// SetHostsPathFn overrides the hosts.yaml path used by /api/hosts/* handlers
// (primarily for multi-host isolation in tests).
func (s *Server) SetHostsPathFn(fn func() (string, error)) {
	s.hostsPathFn = fn
}

// SetHostsHTTPClient overrides the outbound HTTP client used by /api/hosts/*
// handlers (primarily for injecting test TLS CAs and simulated tailnet routes).
func (s *Server) SetHostsHTTPClient(hc *http.Client) {
	s.hostsHTTPClient = hc
}

func (s *Server) hostsClient() *http.Client {
	if s.hostsHTTPClient != nil {
		return s.hostsHTTPClient
	}
	s.hostsClientOnce.Do(func() {
		baseDialer := &net.Dialer{Timeout: hosts.ProbeTimeout}
		s.defaultHostsClient = &http.Client{
			Timeout: hostsLinkHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					if s.isTailnetDialTarget(addr) {
						if s.tailnet == nil {
							return nil, fmt.Errorf("tailnet destination %s requires Grid embedded Tailscale: %w", addr, tailnet.ErrDisabled)
						}
						// Strictly dial through embedded tsnet; NEVER fall back to system network.
						return s.tailnet.DialContext(ctx, network, addr)
					}
					return baseDialer.DialContext(ctx, network, addr)
				},
			},
		}
	})
	return s.defaultHostsClient
}

func (s *Server) hostsPath() (string, error) {
	if s.hostsPathFn != nil {
		return s.hostsPathFn()
	}
	return hosts.DefaultPath()
}

func (s *Server) selfHostID(ctx context.Context) string {
	if sv := s.healthGridService(); sv != nil {
		if id, err := sv.HostID(ctx); err == nil {
			return id
		}
	}
	return ""
}

func (s *Server) selfOrigins() []string {
	if s.listenPort <= 0 {
		return nil
	}
	return []string{
		fmt.Sprintf("http://127.0.0.1:%d", s.listenPort),
		fmt.Sprintf("http://localhost:%d", s.listenPort),
		fmt.Sprintf("http://[::1]:%d", s.listenPort),
	}
}

// webTargetOrigins collects every origin that resolves to this daemon for
// present/web-tab URL normalization: the inbound request's origin, the
// canonical Tailscale HTTPS origin (when ready), and local loopback aliases.
func (s *Server) webTargetOrigins(r *http.Request) []string {
	local := s.selfOrigins()
	origins := make([]string, 0, 2+len(local))
	if reqOrig := requestOrigin(r); reqOrig != "" {
		origins = append(origins, reqOrig)
	}
	if canonical := s.canonicalURL(); canonical != "" {
		origins = append(origins, canonical)
	}
	origins = append(origins, local...)
	return origins
}

func toHostListEntry(hf hosts.File, h hosts.Host) hostListEntry {
	return hostListEntry{
		HostID:        h.HostID,
		Name:          hf.DisplayName(h),
		InstanceColor: hf.DisplayColor(h),
		URL:           h.URL,
		Transport:     hosts.ClassifyTransport(h.URL),
		Verified:      h.Verified(),
		Default:       hf.DefaultHost != "" && h.HostID == hf.DefaultHost,
	}
}

func (s *Server) handleHostsList(w http.ResponseWriter, r *http.Request) {
	hPath, err := s.hostsPath()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	entries := make([]hostListEntry, 0, len(hf.Hosts))
	for _, h := range hf.Hosts {
		entries = append(entries, toHostListEntry(hf, h))
	}

	stored := settings.Load()
	writeJSON(w, http.StatusOK, hostsListResponse{
		Self: hostSelfResponse{
			HostID:        s.selfHostID(r.Context()),
			Hostname:      s.hostname,
			InstanceName:  stored.InstanceName,
			InstanceColor: stored.InstanceColor,
			CanonicalURL:  s.canonicalURL(),
			Version:       s.version,
			OS:            runtime.GOOS,
		},
		DefaultHost:  hf.DefaultHost,
		Hosts:        entries,
		LegacyIssues: hf.LegacyIssues,
	})
}

type hostHTTPError struct {
	status int
	msg    string
}

func (e *hostHTTPError) Error() string { return e.msg }

type hostsLinkErrorResponse struct {
	Error           string                `json:"error"`
	Code            hosts.LinkFailureCode `json:"code"`
	Hint            string                `json:"hint"`
	SelfURL         string                `json:"selfUrl"`
	PeerURL         string                `json:"peerUrl"`
	FallbackCommand string                `json:"fallbackCommand"`
}

type hostLinkFallbackError struct {
	status int
	body   hostsLinkErrorResponse
}

func (e *hostLinkFallbackError) Error() string { return e.body.Error }

func (s *Server) upsertHost(ctx context.Context, rawOrigin string, noProbe, allowOffline bool) (hostsAddResponse, error) {
	origin, err := hosts.NormalizeRemoteOrigin(rawOrigin)
	if err != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusBadRequest, err.Error()}
	}
	selfCanonical := s.canonicalURL()
	selfOrigins := s.selfOrigins()
	selfID := s.selfHostID(ctx)
	if hosts.IsSelf(origin, "", selfCanonical, selfOrigins) {
		return hostsAddResponse{}, &hostHTTPError{http.StatusConflict, fmt.Sprintf("refusing to add this host (%s) to itself", origin)}
	}

	hPath, err := s.hostsPath()
	if err != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusInternalServerError, err.Error()}
	}

	if noProbe {
		saved, existing, err := hosts.AddOffline(hPath, origin)
		if err != nil {
			return hostsAddResponse{}, &hostHTTPError{http.StatusInternalServerError, err.Error()}
		}
		if !existing {
			s.NotifyHostsChanged()
		}
		hf, _ := hosts.Load(hPath)
		return hostsAddResponse{
			Host:     toHostListEntry(hf, saved),
			Probed:   false,
			Existing: existing,
		}, nil
	}

	probed, probeErr := hosts.ProbeAndVerifyCanonical(ctx, s.hostsClient(), origin)
	if probeErr != nil {
		if errors.Is(probeErr, hosts.ErrIdentityMismatch) {
			return hostsAddResponse{}, &hostHTTPError{http.StatusConflict, probeErr.Error()}
		}
		if errors.Is(probeErr, hosts.ErrIncompatiblePeer) {
			return hostsAddResponse{}, &hostHTTPError{http.StatusUpgradeRequired, probeErr.Error()}
		}
		var httpProbeErr *hosts.ProbeHTTPError
		if errors.As(probeErr, &httpProbeErr) {
			if httpProbeErr.StatusCode == http.StatusUpgradeRequired {
				return hostsAddResponse{}, &hostHTTPError{http.StatusUpgradeRequired, httpProbeErr.Error()}
			}
			if httpProbeErr.StatusCode == http.StatusForbidden {
				return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("access denied by peer %s (%s)", origin, httpProbeErr.Error())}
			}
		}
		if errors.Is(probeErr, hosts.ErrMissingHostID) {
			return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, probeErr.Error()}
		}
		if isPeerTLSError(probeErr) && !allowOffline {
			return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("TLS verification failed for %s (%v)", origin, probeErr)}
		}
		if !allowOffline {
			return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("could not reach %s/api/health (%v); pass offline=true or noProbe=true to save unverified", origin, probeErr)}
		}
		saved, existing, err := hosts.AddOffline(hPath, origin)
		if err != nil {
			return hostsAddResponse{}, &hostHTTPError{http.StatusInternalServerError, err.Error()}
		}
		if !existing {
			s.NotifyHostsChanged()
		}
		hf, _ := hosts.Load(hPath)
		return hostsAddResponse{
			Host:     toHostListEntry(hf, saved),
			Probed:   false,
			Existing: existing,
			Warning:  fmt.Sprintf("could not reach %s/api/health (%v); saved unverified", origin, probeErr),
		}, nil
	}

	if (selfID != "" && probed.HostID == selfID) || hosts.IsSelf(probed.Origin, probed.Health.CanonicalURL, selfCanonical, selfOrigins) {
		return hostsAddResponse{}, &hostHTTPError{http.StatusConflict, fmt.Sprintf("refusing to add this host (%s) to itself", probed.Origin)}
	}

	beforeBytes, _ := os.ReadFile(hPath)
	saved, existing, err := hosts.UpsertVerified(hPath, probed.Origin, probed.HostID, probed.Cache)
	if err != nil {
		switch {
		case errors.Is(err, hosts.ErrIdentityMismatch), errors.Is(err, hosts.ErrHostIDCollision), errors.Is(err, hosts.ErrURLCollision):
			return hostsAddResponse{}, &hostHTTPError{http.StatusConflict, err.Error()}
		default:
			return hostsAddResponse{}, &hostHTTPError{http.StatusInternalServerError, err.Error()}
		}
	}
	afterBytes, _ := os.ReadFile(hPath)
	if !bytes.Equal(beforeBytes, afterBytes) {
		s.NotifyHostsChanged()
	}

	hf, _ := hosts.Load(hPath)
	return hostsAddResponse{
		Host:     toHostListEntry(hf, saved),
		Probed:   true,
		Existing: existing,
	}, nil
}

func (s *Server) handleHostsAdd(w http.ResponseWriter, r *http.Request) {
	var req hostsAddRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	resp, err := s.upsertHost(r.Context(), req.URL, req.NoProbe, req.Offline)
	if err != nil {
		var httpErr *hostHTTPError
		if errors.As(err, &httpErr) {
			writeError(w, httpErr.status, httpErr.msg)
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func (s *Server) handleHostsRemove(w http.ResponseWriter, r *http.Request) {
	var req hostsRemoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	selector := firstNonEmpty(req.HostID, req.URL, req.Name)
	if selector == "" {
		writeError(w, http.StatusBadRequest, "hostId, url, or name is required")
		return
	}

	hPath, err := s.hostsPath()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var removedHost hosts.Host
	var removedName string
	removed := false
	_, err = hosts.Update(hPath, func(f *hosts.File) (bool, error) {
		target, rerr := f.ResolveForManagement(selector)
		if errors.Is(rerr, hosts.ErrUnverifiedHost) && req.HostID == "" && req.URL == "" {
			var matches []*hosts.Host
			for i := range f.Hosts {
				h := &f.Hosts[i]
				if !h.Verified() && strings.EqualFold(f.DisplayName(*h), selector) {
					matches = append(matches, h)
				}
			}
			if len(matches) == 1 {
				target, rerr = matches[0], nil
			}
		}
		if rerr != nil {
			return false, rerr
		}
		removedHost = *target
		removedName = f.DisplayName(*target)
		var next hosts.File
		var ok bool
		if target.HostID != "" {
			next, ok = f.RemoveByID(target.HostID)
		} else {
			next, ok = f.RemoveByURL(target.URL)
		}
		if !ok {
			return false, nil
		}
		*f = next
		removed = true
		return true, nil
	})
	if err != nil {
		switch {
		case errors.Is(err, hosts.ErrHostNotFound):
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown host %q", selector))
		case errors.Is(err, hosts.ErrAmbiguousHost):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, hosts.ErrUnverifiedHost):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown host %q", selector))
		return
	}

	s.NotifyHostsChanged()
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": true,
		"hostId":  removedHost.HostID,
		"url":     removedHost.URL,
		"name":    removedName,
	})
}

func (s *Server) handleHostsCheck(w http.ResponseWriter, r *http.Request) {
	var req hostsCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	var requested []string
	if id := strings.TrimSpace(req.HostID); id != "" {
		requested = append(requested, id)
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		requested = append(requested, name)
	}
	for _, n := range req.Names {
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			writeError(w, http.StatusBadRequest, "names must not contain empty entries")
			return
		}
		requested = append(requested, trimmed)
	}

	hPath, err := s.hostsPath()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var targets []hosts.CheckTarget
	if len(requested) == 0 {
		targets = make([]hosts.CheckTarget, 0, len(hf.Hosts))
		for _, h := range hf.Hosts {
			targets = append(targets, hosts.CheckTarget{
				HostID:    h.HostID,
				Name:      hf.DisplayName(h),
				URL:       h.URL,
				Transport: hosts.ClassifyTransport(h.URL),
			})
		}
	} else {
		targets = make([]hosts.CheckTarget, 0, len(requested))
		for _, sel := range requested {
			h, rerr := hf.ResolveForManagement(sel)
			if rerr != nil {
				if errors.Is(rerr, hosts.ErrAmbiguousHost) {
					writeError(w, http.StatusConflict, rerr.Error())
				} else {
					writeError(w, http.StatusNotFound, fmt.Sprintf("unknown host %q", sel))
				}
				return
			}
			targets = append(targets, hosts.CheckTarget{
				HostID:    h.HostID,
				Name:      hf.DisplayName(*h),
				URL:       h.URL,
				Transport: hosts.ClassifyTransport(h.URL),
			})
		}
	}

	results := hosts.CheckAndRefresh(r.Context(), s.hostsClient(), hPath, targets, hosts.DefaultCheckConcurrency)
	for i, res := range results {
		if res.AutoSwitched || res.HostID != targets[i].HostID || res.Name != targets[i].Name {
			s.NotifyHostsChanged()
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
	})
}

func (s *Server) handleHostsUpdateURL(w http.ResponseWriter, r *http.Request) {
	var req hostsUpdateURLRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	selector := firstNonEmpty(req.HostID, req.CurrentURL, req.Name)
	if selector == "" {
		writeError(w, http.StatusBadRequest, "hostId, currentUrl, or name is required")
		return
	}
	if _, err := hosts.NormalizeRemoteOrigin(req.URL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	hPath, err := s.hostsPath()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	target, rerr := hf.ResolveForManagement(selector)
	if rerr != nil {
		switch {
		case errors.Is(rerr, hosts.ErrAmbiguousHost):
			writeError(w, http.StatusConflict, rerr.Error())
		default:
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown host %q", selector))
		}
		return
	}

	updated, _, err := hosts.VerifyAndUpdateURL(
		r.Context(),
		s.hostsClient(),
		hPath,
		*target,
		req.URL,
		s.selfHostID(r.Context()),
		s.canonicalURL(),
		s.selfOrigins(),
	)
	if err != nil {
		switch {
		case errors.Is(err, hosts.ErrIdentityMismatch), errors.Is(err, hosts.ErrURLCollision), errors.Is(err, hosts.ErrUnverifiedHost):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, hosts.ErrHostNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		default:
			if strings.Contains(err.Error(), "refusing to point host") {
				writeError(w, http.StatusConflict, err.Error())
			} else {
				writeError(w, http.StatusBadGateway, err.Error())
			}
		}
		return
	}

	s.NotifyHostsChanged()
	reloaded, _ := hosts.Load(hPath)
	writeJSON(w, http.StatusOK, map[string]any{
		"host": toHostListEntry(reloaded, updated),
	})
}

func (s *Server) handleHostsLink(w http.ResponseWriter, r *http.Request) {
	if _, fromTsnet := tailnet.CallerIdentityFromContext(r.Context()); fromTsnet {
		writeError(w, http.StatusForbidden, "hosts link is only available from the local host")
		return
	}
	if !isLoopbackRemoteAddr(r.RemoteAddr) ||
		strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != "" ||
		strings.TrimSpace(r.Header.Get("Forwarded")) != "" {
		writeError(w, http.StatusForbidden, "hosts link is only available from the local host")
		return
	}

	var req hostsLinkRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, hostsLinkMaxBodySize)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	peerOrigin, err := hosts.NormalizePeerOrigin(req.PeerURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name != "" {
		if msg := hosts.ValidateName(name); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}

	selfCanonical := s.CanonicalOrigin()
	if selfCanonical == "" {
		writeError(w, http.StatusConflict, "this host does not have a canonical HTTPS URL yet; run 'grid tailscale on' first")
		return
	}
	if hosts.IsSelf(peerOrigin, "", selfCanonical, s.selfOrigins()) {
		writeError(w, http.StatusConflict, "refusing to link this host to itself")
		return
	}
	peerOrigin, err = hosts.NormalizeRemoteOrigin(peerOrigin)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Register this target on the source peer FIRST (network calls strictly
	// outside any local hosts.yaml store lock).
	peerResp, err := s.postPeerHostAdd(r.Context(), peerOrigin, selfCanonical, name)
	if err != nil {
		var fallbackErr *hostLinkFallbackError
		if errors.As(err, &fallbackErr) {
			writeJSON(w, fallbackErr.status, fallbackErr.body)
			return
		}
		var httpErr *hostHTTPError
		if errors.As(err, &httpErr) {
			writeError(w, httpErr.status, httpErr.msg)
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	var warnings []string
	if peerResp.Warning != "" {
		warnings = append(warnings, peerResp.Warning)
	}

	var (
		peerName        string
		mutual          bool
		existingLocally bool
	)
	if !req.OneWay {
		localRes, localErr := s.upsertHost(r.Context(), peerOrigin, false, false)
		if localErr != nil {
			warn := fmt.Sprintf("registered this host on %s, but local registration failed: %s", peerOrigin, localErr.Error())
			if !strings.Contains(localErr.Error(), "identity mismatch") {
				warn += fmt.Sprintf(" — run 'grid hosts add %s' on this host to finish reverse registration", peerOrigin)
			}
			warnings = append(warnings, warn)
		} else {
			mutual = true
			peerName = localRes.Host.Name
			existingLocally = localRes.Existing
			if localRes.Warning != "" {
				warnings = append(warnings, localRes.Warning)
			}
		}
	}

	writeJSON(w, http.StatusOK, hostsLinkResponse{
		SelfURL:         selfCanonical,
		SelfName:        peerResp.Host.Name,
		PeerURL:         peerOrigin,
		PeerName:        peerName,
		Mutual:          mutual,
		ExistingOnPeer:  peerResp.Existing,
		ExistingLocally: existingLocally,
		Warning:         strings.Join(warnings, "; "),
	})
}

func (s *Server) postPeerHostAdd(ctx context.Context, peerOrigin, selfCanonical, name string) (hostsAddResponse, error) {
	reqCtx, cancel := context.WithTimeout(ctx, hostsLinkHTTPTimeout)
	defer cancel()

	var hc http.Client
	if base := s.hostsClient(); base != nil {
		hc = *base
	}
	if hc.Timeout == 0 || hc.Timeout > hostsLinkHTTPTimeout {
		hc.Timeout = hostsLinkHTTPTimeout
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	// Negotiate API v2 compatibility and reject alias self-links via GET /api/health
	// BEFORE sending any mutating POST /api/hosts/add request to the peer.
	peerHealth, _, probeErr := hosts.Probe(reqCtx, &hc, peerOrigin)
	if probeErr != nil {
		var httpProbeErr *hosts.ProbeHTTPError
		if errors.As(probeErr, &httpProbeErr) {
			switch httpProbeErr.StatusCode {
			case http.StatusForbidden:
				fallbackCmd := hosts.FormatFallbackAddCommand(selfCanonical)
				msg := httpProbeErr.Message
				if msg == "" {
					msg = fmt.Sprintf("peer %s returned HTTP 403", peerOrigin)
				}
				if httpProbeErr.Hint != "" {
					msg += " — " + httpProbeErr.Hint
				}
				return hostsAddResponse{}, &hostLinkFallbackError{
					status: http.StatusBadGateway,
					body: hostsLinkErrorResponse{
						Error:           msg,
						Code:            hosts.LinkFailurePeerForbidden,
						Hint:            fmt.Sprintf("This host does not have access to %s. Run '%s' on the other machine instead (or update peer access settings).", peerOrigin, fallbackCmd),
						SelfURL:         selfCanonical,
						PeerURL:         peerOrigin,
						FallbackCommand: fallbackCmd,
					},
				}
			case http.StatusUpgradeRequired:
				return hostsAddResponse{}, &hostHTTPError{http.StatusUpgradeRequired, httpProbeErr.Error()}
			default:
				return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, httpProbeErr.Error()}
			}
		}
		if isPeerTLSError(probeErr) {
			return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("TLS verification failed for %s: %v", peerOrigin, probeErr)}
		}
		fallbackCmd := hosts.FormatFallbackAddCommand(selfCanonical)
		return hostsAddResponse{}, &hostLinkFallbackError{
			status: http.StatusBadGateway,
			body: hostsLinkErrorResponse{
				Error:           fmt.Sprintf("could not reach %s/api/health (%v)", peerOrigin, probeErr),
				Code:            hosts.LinkFailurePeerUnreachable,
				Hint:            fmt.Sprintf("This host may not have Tailscale ACL access to %s, or the peer may be offline. Run '%s' on the other machine instead.", peerOrigin, fallbackCmd),
				SelfURL:         selfCanonical,
				PeerURL:         peerOrigin,
				FallbackCommand: fallbackCmd,
			},
		}
	}

	var srvAPI hosts.HealthAPIVersion
	if peerHealth.API != nil {
		srvAPI = *peerHealth.API
	}
	negotiatedVer, verr := hosts.NegotiateAPIVersion(APIVersionMin, APIVersionMax, srvAPI)
	if verr != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusUpgradeRequired, fmt.Sprintf("peer %s: %v", peerOrigin, verr)}
	}
	selfID := s.selfHostID(reqCtx)
	if peerID, idErr := peerHealth.VerifiedHostID(); idErr == nil {
		if (selfID != "" && peerID == selfID) || hosts.IsSelf(peerOrigin, peerHealth.CanonicalURL, selfCanonical, s.selfOrigins()) {
			return hostsAddResponse{}, &hostHTTPError{http.StatusConflict, "refusing to link this host to itself"}
		}
	}

	bodyBytes, err := json.Marshal(hostsAddRequest{
		URL:  selfCanonical,
		Name: name,
	})
	if err != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusInternalServerError, err.Error()}
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, peerOrigin+"/api/hosts/add", bytes.NewReader(bodyBytes))
	if err != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusBadRequest, err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(HeaderAPIVersion, strconv.Itoa(negotiatedVer))

	resp, err := hc.Do(req)
	if err != nil {
		if isPeerTLSError(err) {
			return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("TLS verification failed for %s: %v", peerOrigin, err)}
		}
		fallbackCmd := hosts.FormatFallbackAddCommand(selfCanonical)
		return hostsAddResponse{}, &hostLinkFallbackError{
			status: http.StatusBadGateway,
			body: hostsLinkErrorResponse{
				Error:           fmt.Sprintf("could not reach %s/api/hosts/add (%v)", peerOrigin, err),
				Code:            hosts.LinkFailurePeerUnreachable,
				Hint:            fmt.Sprintf("This host may not have Tailscale ACL access to %s, or the peer may be offline. Run '%s' on the other machine instead.", peerOrigin, fallbackCmd),
				SelfURL:         selfCanonical,
				PeerURL:         peerOrigin,
				FallbackCommand: fallbackCmd,
			},
		}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, hostsLinkMaxRespBodySize+1))
	if err != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("reading response from %s/api/hosts/add: %v", peerOrigin, err)}
	}
	if len(raw) > hostsLinkMaxRespBodySize {
		return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("response from %s/api/hosts/add exceeded %d bytes", peerOrigin, hostsLinkMaxRespBodySize)}
	}

	if resp.StatusCode != http.StatusOK {
		var errDoc struct {
			Error string `json:"error"`
			Hint  string `json:"hint"`
		}
		msg := ""
		if json.Unmarshal(raw, &errDoc) == nil && errDoc.Error != "" {
			msg = errDoc.Error
			if hint := strings.TrimSpace(errDoc.Hint); hint != "" {
				msg += " — " + hint
			}
		} else {
			msg = fmt.Sprintf("peer %s returned HTTP %d", peerOrigin, resp.StatusCode)
		}
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusConflict, http.StatusUpgradeRequired:
			return hostsAddResponse{}, &hostHTTPError{resp.StatusCode, msg}
		case http.StatusForbidden:
			fallbackCmd := hosts.FormatFallbackAddCommand(selfCanonical)
			return hostsAddResponse{}, &hostLinkFallbackError{
				status: http.StatusBadGateway,
				body: hostsLinkErrorResponse{
					Error:           msg,
					Code:            hosts.LinkFailurePeerForbidden,
					Hint:            fmt.Sprintf("This host does not have access to %s. Run '%s' on the other machine instead (or update peer access settings).", peerOrigin, fallbackCmd),
					SelfURL:         selfCanonical,
					PeerURL:         peerOrigin,
					FallbackCommand: fallbackCmd,
				},
			}
		default:
			return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, msg}
		}
	}

	var parsed hostsAddResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return hostsAddResponse{}, &hostHTTPError{http.StatusBadGateway, fmt.Sprintf("decoding response from %s/api/hosts/add: %v", peerOrigin, err)}
	}
	return parsed, nil
}

func isPeerTLSError(err error) bool {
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
