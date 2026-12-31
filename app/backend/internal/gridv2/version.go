// Package gridv2 defines the shared Grid Pages API v2 contract:
// public IDs (host_, pg_, tab_), internal layout-only Pane IDs (pane_<ULID>),
// transactional ID reservation and Tab close binding cleanup interfaces,
// canonical HTTPS FQDN Tab address formatting, domain types, HTTP paths,
// payloads, CAS revision, idempotent op_id, API version 2 negotiation,
// and error envelopes.
//
// This package is a pure standard-library leaf package so gridstore, api,
// gridclient, mcp, operator, and cmd/grid can all share the contract without
// import cycles.
package gridv2

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	// APIVersionCurrent is the Grid Pages HTTP API protocol version.
	APIVersionCurrent = 2
	// APIVersionMin is the lowest HTTP API version accepted by API v2 servers.
	APIVersionMin = 2
	// APIVersionMax is the highest HTTP API version accepted by API v2 servers.
	APIVersionMax = 2
	// HeaderAPIVersion is the HTTP request header carrying the client's API version.
	HeaderAPIVersion = "X-Grid-Api-Version"

	// SchemaVersionCurrent is the Grid Pages SQLite state.db schema version (v3).
	SchemaVersionCurrent = 3
)

// HealthAPIVersion advertises the server's supported HTTP API version range on GET /api/health.
type HealthAPIVersion struct {
	Current int    `json:"current"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	Header  string `json:"header"`
}

// CurrentAPIVersionInfo returns the API v2 version advertisement for GET /api/health.
func CurrentAPIVersionInfo() HealthAPIVersion {
	return HealthAPIVersion{
		Current: APIVersionCurrent,
		Min:     APIVersionMin,
		Max:     APIVersionMax,
		Header:  HeaderAPIVersion,
	}
}

// ParsePositiveAPIVersion strictly parses a positive base-10 integer without
// signs, whitespace, or overflow.
func ParsePositiveAPIVersion(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// CheckAPIVersionCompatibility verifies whether a client supporting [clientMin, clientMax]
// can interoperate with a server advertising server.
// API v2 is a clean break: servers omitting range metadata (Min == 0 && Max == 0)
// are treated as legacy v1 and rejected when clientMin > 1.
func CheckAPIVersionCompatibility(clientMin, clientMax int, server HealthAPIVersion) (int, error) {
	if clientMin <= 0 || clientMax < clientMin {
		return 0, fmt.Errorf("gridv2: invalid client API version range %d..%d", clientMin, clientMax)
	}
	if server.Min == 0 && server.Max == 0 {
		if clientMin <= 1 && 1 <= clientMax {
			return 1, nil
		}
		return 0, fmt.Errorf("gridv2: incompatible API version: client supports %d..%d, legacy server assumes 1", clientMin, clientMax)
	}
	if server.Min <= 0 || server.Max < server.Min {
		return 0, fmt.Errorf("gridv2: invalid server API version range %d..%d", server.Min, server.Max)
	}
	if clientMax < server.Min || clientMin > server.Max {
		return 0, fmt.Errorf("gridv2: incompatible API version: client supports %d..%d, server supports %d..%d", clientMin, clientMax, server.Min, server.Max)
	}
	overlapMin := max(clientMin, server.Min)
	overlapMax := min(clientMax, server.Max)
	if server.Current >= overlapMin && server.Current <= overlapMax {
		return server.Current, nil
	}
	return overlapMax, nil
}

// NegotiateAPIVersionRequest evaluates the API v2 version-guard rules for an
// incoming HTTP request:
//   - Non-/api/* paths, GET /api/health, HEAD, and OPTIONS are never blocked.
//   - Repeated or malformed X-Grid-Api-Version headers return 400 (invalid_api_version).
//   - Explicit out-of-range versions (anything other than 2) return 426 (incompatible_api_version).
//   - Missing X-Grid-Api-Version on mutating /api/* requests returns 426 (incompatible_api_version).
//   - Missing X-Grid-Api-Version on non-health GET /api/* requests is permitted for diagnostics.
//
// Returns (0, nil) when the request is allowed to proceed.
func NegotiateAPIVersionRequest(method, path string, headers http.Header) (int, *APIError) {
	if !strings.HasPrefix(path, "/api/") ||
		method == http.MethodHead ||
		method == http.MethodOptions ||
		(method == http.MethodGet && path == PathHealth) {
		return 0, nil
	}

	info := CurrentAPIVersionInfo()
	rawValues, present := headers[http.CanonicalHeaderKey(HeaderAPIVersion)]
	isMutating := method != http.MethodGet

	if !present || len(rawValues) == 0 {
		if isMutating {
			return http.StatusUpgradeRequired, &APIError{
				Code:  ErrCodeIncompatibleAPIVersion,
				Error: fmt.Sprintf("missing %s header (server requires %d)", HeaderAPIVersion, APIVersionCurrent),
				API:   &info,
			}
		}
		return 0, nil
	}

	if len(rawValues) > 1 {
		return http.StatusBadRequest, &APIError{
			Code:  ErrCodeInvalidAPIVersion,
			Error: fmt.Sprintf("multiple %s headers are not allowed", HeaderAPIVersion),
			API:   &info,
		}
	}

	trimmed := strings.TrimSpace(rawValues[0])
	if trimmed == "" {
		return http.StatusBadRequest, &APIError{
			Code:  ErrCodeInvalidAPIVersion,
			Error: fmt.Sprintf("empty %s header is not allowed", HeaderAPIVersion),
			API:   &info,
		}
	}

	v, ok := ParsePositiveAPIVersion(trimmed)
	if !ok {
		return http.StatusBadRequest, &APIError{
			Code:  ErrCodeInvalidAPIVersion,
			Error: fmt.Sprintf("invalid %s header %q", HeaderAPIVersion, trimmed),
			API:   &info,
		}
	}

	if v < APIVersionMin || v > APIVersionMax {
		clientVer := v
		return http.StatusUpgradeRequired, &APIError{
			Code:             ErrCodeIncompatibleAPIVersion,
			Error:            fmt.Sprintf("incompatible client API version %d (server supports %d..%d)", v, APIVersionMin, APIVersionMax),
			ClientAPIVersion: &clientVer,
			API:              &info,
		}
	}

	return 0, nil
}
