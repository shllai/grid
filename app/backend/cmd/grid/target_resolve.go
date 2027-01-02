package main

import (
	"context"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"grid/internal/hosts"
	"grid/internal/settings"
)

const selfHealthProbeTimeout = 1500 * time.Millisecond

// Package seams so local host identity tests run without a live daemon,
// ~/.config files, or OS hostname lookups.
var (
	targetResolveOriginFn = resolveOrigin
	targetSettingsLoadFn  = settings.Load
	targetOSHostnameFn    = os.Hostname
	targetSelfHealthFn    = func(ctx context.Context, localOrigin string) (hosts.HealthInfo, bool) {
		return selfHealthFn(ctx, localOrigin)
	}
)

type localHostIdentity struct {
	localOrigin  string
	selfOrigins  []string
	canonicalURL string
	displayName  string
	selfNames    []string
}

func resolveLocalHostIdentity(ctx context.Context) localHostIdentity {
	if ctx == nil {
		ctx = context.Background()
	}
	localOrigin := targetResolveOriginFn(ctx)
	selfOrigins := selfOriginsForOrigin(localOrigin)
	storedName := strings.TrimSpace(targetSettingsLoadFn().InstanceName)
	osHost, _ := targetOSHostnameFn()
	osShort := shortHostLabel(osHost)

	probeCtx, cancel := context.WithTimeout(ctx, selfHealthProbeTimeout)
	defer cancel()
	health, healthOK := targetSelfHealthFn(probeCtx, localOrigin)

	var canonicalURL string
	if healthOK && health.CanonicalURL != "" {
		if norm, err := hosts.NormalizeOrigin(health.CanonicalURL); err == nil {
			canonicalURL = norm
		}
	}

	healthInst := strings.TrimSpace(health.InstanceName)
	healthShort := shortHostLabel(health.Hostname)

	displayName := storedName
	switch {
	case healthOK && healthInst != "":
		displayName = healthInst
	case displayName != "":
	case healthOK && healthShort != "":
		displayName = healthShort
	default:
		displayName = osShort
	}

	seen := make(map[string]bool)
	var selfNames []string
	addSelfName := func(raw string) {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" || seen[lower] {
			return
		}
		seen[lower] = true
		selfNames = append(selfNames, lower)
	}
	if healthOK {
		addSelfName(healthInst)
		addSelfName(healthShort)
		if derived, err := hosts.DeriveName(health); err == nil {
			addSelfName(derived)
		}
	}
	addSelfName(storedName)
	addSelfName(osShort)
	if derived, err := hosts.DeriveName(hosts.HealthInfo{InstanceName: displayName, Hostname: displayName}); err == nil {
		addSelfName(derived)
	}
	if canonicalURL != "" {
		if u, err := url.Parse(canonicalURL); err == nil {
			addSelfName(shortHostLabel(u.Hostname()))
		}
	}

	return localHostIdentity{
		localOrigin:  localOrigin,
		selfOrigins:  selfOrigins,
		canonicalURL: canonicalURL,
		displayName:  displayName,
		selfNames:    selfNames,
	}
}

func (id localHostIdentity) matchesName(name string) bool {
	return slices.Contains(id.selfNames, strings.ToLower(strings.TrimSpace(name)))
}

// ownerHostName returns this host's canonical normalized short name for
// stamping into Linear ## Policy owner_host (matching hosts.yaml naming).
func (id localHostIdentity) ownerHostName() string {
	if derived, err := hosts.DeriveName(hosts.HealthInfo{InstanceName: id.displayName, Hostname: id.displayName}); err == nil {
		return derived
	}
	return strings.ToLower(strings.TrimSpace(id.displayName))
}

func shortHostLabel(host string) string {
	return hosts.ShortHostLabel(host)
}
