// Package gridclient implements Grid Host HTTP API target selection,
// bearer/tsnet authentication, /api/health API version negotiation, bounded
// deadlines, idempotent operation reconciliation, and fail-closed error mapping.
package gridclient

import (
	"fmt"
	"net/url"
	"strings"

	"grid/internal/hosts"
)

// TargetSource is the closed set of how a Grid host target was selected.
type TargetSource string

const (
	TargetSourceFlag    TargetSource = "flag"
	TargetSourceDefault TargetSource = "default"
	TargetSourceLocal   TargetSource = "local"
)

// String returns the canonical wire string.
func (s TargetSource) String() string {
	//exhaustive:enforce
	switch s {
	case TargetSourceFlag:
		return "flag"
	case TargetSourceDefault:
		return "default"
	case TargetSourceLocal:
		return "local"
	}
	return string(s)
}

// ParseTargetSource parses a raw string into the closed TargetSource set.
func ParseTargetSource(raw string) (TargetSource, error) {
	switch TargetSource(raw) {
	case TargetSourceFlag:
		return TargetSourceFlag, nil
	case TargetSourceDefault:
		return TargetSourceDefault, nil
	case TargetSourceLocal:
		return TargetSourceLocal, nil
	default:
		return "", fmt.Errorf("invalid target source %q", raw)
	}
}

// Target identifies the resolved Grid server and how it was selected.
type Target struct {
	Source       TargetSource `json:"source"`
	Name         string       `json:"name,omitempty"`
	Origin       string       `json:"origin"`
	CanonicalURL string       `json:"canonical_url,omitempty"`
}

// DisplayHost returns a human-readable host descriptor (never containing credentials).
func (t Target) DisplayHost() string {
	switch {
	case t.Name != "" && t.Origin != "":
		return fmt.Sprintf("%s (%s)", t.Name, t.Origin)
	case t.Name != "":
		return t.Name
	case t.Origin != "":
		return t.Origin
	default:
		return "(unresolved host)"
	}
}

// SourceLabel returns the user-facing provenance label for diagnostics.
func (t Target) SourceLabel() string {
	//exhaustive:enforce
	switch t.Source {
	case TargetSourceFlag:
		return "--host"
	case TargetSourceDefault:
		return "default_host"
	case TargetSourceLocal:
		return "local"
	}
	return string(t.Source)
}

// ResolveOptions configures Grid host target resolution.
type ResolveOptions struct {
	HostFlag        string
	HostFlagChanged bool
	HostsPath       string
	LocalOrigin     string
}

// ResolveTarget resolves the Grid host target with strict precedence:
//  1. Explicit --host <name|http(s)://url>
//  2. Configured default_host in hosts.yaml
//  3. Local server origin
//
// Missing host names, dangling default_host entries, invalid URLs, or
// credential-bearing URLs/files fail closed before any mutation with zero
// fallback to local disk or a running local server.
func ResolveTarget(opts ResolveOptions) (Target, error) {
	hPath := strings.TrimSpace(opts.HostsPath)
	if hPath == "" {
		var err error
		hPath, err = hosts.DefaultPath()
		if err != nil && !opts.HostFlagChanged {
			return Target{}, &ClientError{
				Kind:    ErrKindOperational,
				Target:  Target{Source: TargetSourceLocal},
				Message: fmt.Sprintf("resolve hosts.yaml path: %v", err),
				Remedy:  "set HOME or GRID_CONFIG_DIR",
				Cause:   err,
			}
		}
	}

	if opts.HostFlagChanged {
		raw := strings.TrimSpace(opts.HostFlag)
		if raw == "" {
			return Target{}, &ClientError{
				Kind:    ErrKindUsage,
				Target:  Target{Source: TargetSourceFlag},
				Message: "--host cannot be empty",
				Remedy:  "pass --host <name|http(s)://url> or omit --host",
			}
		}
		if strings.Contains(raw, "://") || strings.ContainsAny(raw, "/?#") {
			norm, err := hosts.NormalizeOrigin(raw)
			if err != nil {
				safeRaw := redactURLCredentials(raw)
				msg := fmt.Sprintf("invalid --host URL: %v", err)
				var cause error = err
				if safeRaw != raw {
					msg = fmt.Sprintf("invalid --host URL %q: must not contain embedded credentials", safeRaw)
					cause = nil
				}
				return Target{}, &ClientError{
					Kind:    ErrKindUsage,
					Target:  Target{Source: TargetSourceFlag, Origin: safeRaw},
					Message: msg,
					Remedy:  "pass an http:// or https:// origin with no credentials (e.g. https://vm1.tail1234.ts.net)",
					Cause:   cause,
				}
			}
			t := Target{
				Source: TargetSourceFlag,
				Origin: norm,
			}
			if hPath != "" {
				if hf, lerr := hosts.Load(hPath); lerr == nil {
					if h := hf.FindByURL(norm); h != nil {
						t.Name = h.Name
						t.CanonicalURL = h.CanonicalURL
					}
				}
			}
			return t, nil
		}

		if msg := hosts.ValidateName(raw); msg != "" {
			return Target{}, &ClientError{
				Kind:    ErrKindUsage,
				Target:  Target{Source: TargetSourceFlag, Name: raw},
				Message: fmt.Sprintf("invalid --host name %q: %s", raw, msg),
				Remedy:  "pass a registered host name ('grid hosts list') or a full http(s):// URL",
			}
		}
		hf, err := hosts.Load(hPath)
		if err != nil {
			return Target{}, &ClientError{
				Kind:    ErrKindOperational,
				Target:  Target{Source: TargetSourceFlag, Name: raw},
				Message: fmt.Sprintf("load hosts.yaml: %v", err),
				Remedy:  "fix or inspect ~/.config/grid/hosts.yaml",
				Cause:   err,
			}
		}
		h := hf.FindByName(raw)
		if h == nil {
			return Target{}, &ClientError{
				Kind:    ErrKindUsage,
				Target:  Target{Source: TargetSourceFlag, Name: raw},
				Message: fmt.Sprintf("unknown host %q", raw),
				Remedy:  fmt.Sprintf("run 'grid hosts list' to see registered hosts or 'grid hosts add <url> --name %s'", raw),
			}
		}
		return Target{
			Source:       TargetSourceFlag,
			Name:         h.Name,
			Origin:       h.URL,
			CanonicalURL: h.CanonicalURL,
		}, nil
	}

	hf, err := hosts.Load(hPath)
	if err != nil {
		return Target{}, &ClientError{
			Kind:    ErrKindOperational,
			Target:  Target{Source: TargetSourceDefault},
			Message: fmt.Sprintf("load hosts.yaml: %v", err),
			Remedy:  "fix or remove invalid entries in hosts.yaml (credentials are not allowed)",
			Cause:   err,
		}
	}

	if hf.DefaultHost != "" {
		h := hf.FindByName(hf.DefaultHost)
		if h == nil {
			return Target{}, &ClientError{
				Kind:    ErrKindPrecondition,
				Target:  Target{Source: TargetSourceDefault, Name: hf.DefaultHost},
				Message: fmt.Sprintf("default_host %q is not registered in hosts.yaml", hf.DefaultHost),
				Remedy:  fmt.Sprintf("run 'grid hosts default --clear' to restore local targeting, or 'grid hosts add <url> --name %s'", hf.DefaultHost),
			}
		}
		return Target{
			Source:       TargetSourceDefault,
			Name:         h.Name,
			Origin:       h.URL,
			CanonicalURL: h.CanonicalURL,
		}, nil
	}

	localOrig := strings.TrimSpace(opts.LocalOrigin)
	normLocal, err := hosts.NormalizeOrigin(localOrig)
	if err != nil {
		return Target{}, &ClientError{
			Kind:    ErrKindUsage,
			Target:  Target{Source: TargetSourceLocal, Origin: localOrig},
			Message: fmt.Sprintf("invalid local origin %q: %v", localOrig, err),
			Remedy:  "check GRID_HOST / GRID_PORT or ~/.config/grid/config.yaml",
			Cause:   err,
		}
	}
	return Target{
		Source: TargetSourceLocal,
		Origin: normLocal,
	}, nil
}

func redactURLCredentials(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		u.User = url.User("REDACTED")
		return u.String()
	}
	if schemeSep := strings.Index(raw, "://"); schemeSep >= 0 {
		rest := raw[schemeSep+3:]
		slashIdx := strings.IndexAny(rest, "/?#")
		authority := rest
		suffix := ""
		if slashIdx >= 0 {
			authority = rest[:slashIdx]
			suffix = rest[slashIdx:]
		}
		if at := strings.LastIndexByte(authority, '@'); at >= 0 {
			return raw[:schemeSep+3] + "REDACTED@" + authority[at+1:] + suffix
		}
	}
	return raw
}
