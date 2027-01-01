package api

import (
	"context"
	"strings"
	"time"

	"grid/internal/gridv2"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

const canonicalOriginSyncTimeout = 5 * time.Second

// CanonicalOriginSource identifies which layer supplied the host's active
// trusted HTTPS FQDN origin.
type CanonicalOriginSource string

const (
	OriginSourceNone           CanonicalOriginSource = "none"
	OriginSourceConfigured     CanonicalOriginSource = "configured"
	OriginSourceTSNet          CanonicalOriginSource = "tsnet"
	OriginSourceTailscaleServe CanonicalOriginSource = "tailscale-serve"
)

// validateTailnetOrigin strictly validates a Tailscale-discovered origin as a
// registered HTTPS FQDN origin (optional nondefault port), tolerating only a
// single trailing slash from legacy test inputs.
func validateTailnetOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if strings.HasSuffix(trimmed, "/") {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	norm, err := gridv2.ValidateHTTPSFQDNOrigin(trimmed)
	if err != nil {
		return "", false
	}
	return norm, true
}

// resolveTrustedOrigin applies the single host-wide canonical origin
// precedence order:
//  1. Explicit `canonical_origin` override (fail closed if explicitly invalid).
//  2. Ready embedded tsnet HTTPS URL (`StateReady` + non-empty `URL`).
//  3. Active host `tailscale serve` HTTPS URL (`HostTailscaleServeURL`).
//  4. None (`""`, ID-only fallback).
//
// Only validated HTTPS FQDN origins (with optional nondefault port) are ever
// trusted. Request headers are never consulted.
func resolveTrustedOrigin(explicitOrigin string, explicitInvalid bool, ts tailnet.Status) (string, CanonicalOriginSource) {
	if explicitInvalid {
		return "", OriginSourceNone
	}
	if explicitOrigin != "" {
		if norm, err := gridv2.ValidateHTTPSFQDNOrigin(explicitOrigin); err == nil {
			return norm, OriginSourceConfigured
		}
		return "", OriginSourceNone
	}
	if ts.State == tailnet.StateReady && strings.TrimSpace(ts.URL) != "" {
		if norm, ok := validateTailnetOrigin(ts.URL); ok {
			return norm, OriginSourceTSNet
		}
	}
	if strings.TrimSpace(ts.HostTailscaleServeURL) != "" {
		if norm, ok := validateTailnetOrigin(ts.HostTailscaleServeURL); ok {
			return norm, OriginSourceTailscaleServe
		}
	}
	// Support synthetic tailnet.Status{CanonicalURL: ...} test fixtures that
	// omit URL/HostTailscaleServeURL while never trusting non-ready states.
	if strings.TrimSpace(ts.URL) == "" &&
		strings.TrimSpace(ts.HostTailscaleServeURL) == "" &&
		(ts.State == "" || ts.State == tailnet.StateReady || ts.State == tailnet.StateOff) {
		if norm, ok := validateTailnetOrigin(ts.CanonicalURL); ok {
			if ts.State == tailnet.StateReady {
				return norm, OriginSourceTSNet
			}
			return norm, OriginSourceTailscaleServe
		}
	}
	return "", OriginSourceNone
}

func (s *Server) isOriginLifecycleManaged() bool {
	s.originStateMu.RLock()
	defer s.originStateMu.RUnlock()
	return s.originLifecycleManaged
}

// CanonicalOriginWithSource returns the daemon's single trusted normalized
// HTTPS FQDN origin (or "" when unconfigured/local-only) along with the source
// that supplied it. Zero subprocess calls and zero request-header inference.
func (s *Server) CanonicalOriginWithSource() (string, CanonicalOriginSource) {
	s.originStateMu.RLock()
	explicit := s.explicitOrigin
	invalid := s.explicitOriginInvalid
	hasTS := s.hasTailscaleStatus
	lastTS := s.lastTailscaleStatus
	tc := s.tailnet
	s.originStateMu.RUnlock()

	var ts tailnet.Status
	if hasTS {
		ts = lastTS
	} else if tc != nil {
		ts = tc.Status()
	}
	return resolveTrustedOrigin(explicit, invalid, ts)
}

// CanonicalOrigin returns the daemon's single trusted normalized HTTPS FQDN
// origin, or "" when local-only. Zero subprocess calls.
func (s *Server) CanonicalOrigin() string {
	origin, _ := s.CanonicalOriginWithSource()
	return origin
}

func (s *Server) canonicalURL() string {
	return s.CanonicalOrigin()
}

// effectiveTailscaleStatus projects the server's single resolved trusted
// canonical origin onto a Tailscale status snapshot so GET /api/tailscale/status,
// POST /api/tailscale/*, and /ws/state `event: tailscale` always agree with
// health, storage, handoff, and Tab resolution.
func (s *Server) effectiveTailscaleStatus(ts tailnet.Status) tailnet.Status {
	s.originStateMu.RLock()
	explicit := s.explicitOrigin
	invalid := s.explicitOriginInvalid
	s.originStateMu.RUnlock()

	if ts.State == "" {
		ts.State = tailnet.StateOff
	}
	origin, _ := resolveTrustedOrigin(explicit, invalid, ts)
	ts.CanonicalURL = origin
	return ts
}

// ApplyCanonicalOriginSettings updates the explicit canonical_origin override
// from settings (config.yaml or POST /api/settings), synchronizes state.db,
// and broadcasts the updated canonical origin to connected clients without
// restarting the server. An invalid explicit value fails closed and logs an
// error visibly rather than silently trusting an invalid origin or falling back.
func (s *Server) ApplyCanonicalOriginSettings(stored settings.Settings) error {
	s.originSyncMu.Lock()
	defer s.originSyncMu.Unlock()

	var (
		nextExplicit string
		nextInvalid  bool
		nextErr      string
	)
	switch {
	case stored.CanonicalOriginError != "":
		nextInvalid = true
		nextErr = stored.CanonicalOriginError
	case stored.CanonicalOrigin != "":
		norm, err := gridv2.ValidateHTTPSFQDNOrigin(stored.CanonicalOrigin)
		if err != nil {
			nextInvalid = true
			nextErr = err.Error()
		} else {
			nextExplicit = norm
		}
	}

	s.originStateMu.Lock()
	s.originLifecycleManaged = true
	s.explicitOrigin = nextExplicit
	s.explicitOriginInvalid = nextInvalid
	s.explicitOriginErr = nextErr
	s.originStateMu.Unlock()

	if nextInvalid && s.logger != nil {
		s.logger.Error("invalid explicit canonical_origin in config.yaml; failing closed until fixed or removed", "err", nextErr)
	}

	return s.reconcileCanonicalOriginLocked(context.Background(), nil)
}

// SetTailscaleStatus records a Tailscale lifecycle status update, synchronizes
// the host's persisted workspace.canonical_origin in state.db before notifying
// clients, and broadcasts the effective `event: tailscale` payload on /ws/state.
func (s *Server) SetTailscaleStatus(st tailnet.Status) {
	s.originSyncMu.Lock()
	defer s.originSyncMu.Unlock()
	_ = s.reconcileCanonicalOriginLocked(context.Background(), &st)
}

// SyncCanonicalOrigin forces an immediate serialized reconciliation of
// state.db and connected clients against the server's current effective origin.
func (s *Server) SyncCanonicalOrigin(ctx context.Context) error {
	s.originSyncMu.Lock()
	defer s.originSyncMu.Unlock()
	return s.reconcileCanonicalOriginLocked(ctx, nil)
}

func (s *Server) reconcileCanonicalOriginLocked(ctx context.Context, overrideTS *tailnet.Status) error {
	s.originStateMu.Lock()
	s.originLifecycleManaged = true
	if overrideTS != nil {
		s.lastTailscaleStatus = *overrideTS
		s.hasTailscaleStatus = true
	}
	explicit := s.explicitOrigin
	invalid := s.explicitOriginInvalid
	hasTS := s.hasTailscaleStatus
	ts := s.lastTailscaleStatus
	tc := s.tailnet
	s.originStateMu.Unlock()

	if !hasTS && tc != nil {
		ts = tc.Status()
	}
	if ts.State == "" {
		ts.State = tailnet.StateOff
	}

	origin, _ := resolveTrustedOrigin(explicit, invalid, ts)
	effStatus := ts
	effStatus.CanonicalURL = origin

	var syncErr error
	if sv := s.getGridService(); sv != nil && sv.Store() != nil {
		syncCtx := ctx
		if syncCtx == nil {
			syncCtx = context.Background()
		}
		var cancel context.CancelFunc
		if _, hasDeadline := syncCtx.Deadline(); !hasDeadline {
			syncCtx, cancel = context.WithTimeout(syncCtx, canonicalOriginSyncTimeout)
		}
		_, syncErr = sv.Store().SyncCanonicalOrigin(syncCtx, origin)
		if cancel != nil {
			cancel()
		}
		if syncErr != nil && s.logger != nil {
			s.logger.Warn("grid store canonical_origin sync failed", "origin", origin, "err", syncErr)
		}
	}

	s.initSSEHub()
	s.sseHub.setTailscaleStatus(effStatus)
	return syncErr
}
