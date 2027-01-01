package api

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"grid/internal/hosts"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

type tailscalePeerInfo struct {
	computedName string
	fqdn         string
}

func firstDNSLabel(name string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(name), ".")
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexByte(trimmed, '.'); idx > 0 {
		return trimmed[:idx]
	}
	return trimmed
}

func normalizedURLHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

func lookupHostAlias(hostsPath, fqdn string) string {
	target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	if hostsPath == "" || target == "" {
		return ""
	}
	hf, err := hosts.Load(hostsPath)
	if err != nil {
		return ""
	}
	for _, h := range hf.Hosts {
		if normalizedURLHost(h.URL) == target || normalizedURLHost(h.CanonicalURL) == target {
			return h.Name
		}
	}
	return ""
}

func (s *Server) selfPeerName() string {
	if name := strings.TrimSpace(settings.Load().InstanceName); name != "" {
		return name
	}
	if short := firstDNSLabel(s.hostname); short != "" {
		return short
	}
	return "local"
}

// resolvePeerName resolves a display-only canonical machine name for a
// `/ws/terminals` upgrade request without invoking any system Tailscale CLI:
//  1. hosts.yaml friendly name (when embedded tsnet peer FQDN matches a registered host)
//  2. embedded tsnet WhoIs ComputedName (from request context, zero subprocess)
//  3. daemon's own canonical name on loopback (127.0.0.1 / ::1)
//  4. raw peer string fallback from peerFromRequest(r)
func (s *Server) resolvePeerName(r *http.Request) string {
	raw := peerFromRequest(r)

	var info tailscalePeerInfo
	if caller, ok := tailnet.CallerIdentityFromContext(r.Context()); ok {
		info.fqdn = strings.TrimSuffix(strings.TrimSpace(caller.NodeName), ".")
		info.computedName = strings.TrimSpace(caller.ComputedName)
		if info.computedName == "" && info.fqdn != "" {
			info.computedName = firstDNSLabel(info.fqdn)
		}
	}

	if info.fqdn != "" {
		if hPath, err := s.hostsPath(); err == nil {
			if alias := lookupHostAlias(hPath, info.fqdn); alias != "" {
				return alias
			}
		}
	}
	if info.computedName != "" {
		return info.computedName
	}

	if addr, parseErr := netip.ParseAddr(raw); parseErr == nil && addr.Unmap().IsLoopback() {
		return s.selfPeerName()
	}
	return raw
}
