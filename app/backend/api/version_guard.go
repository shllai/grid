package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	// APIVersionCurrent is the preferred Grid HTTP API protocol version.
	APIVersionCurrent = 1
	// APIVersionMin is the lowest Grid HTTP API protocol version accepted by this server.
	APIVersionMin = 1
	// APIVersionMax is the highest Grid HTTP API protocol version accepted by this server.
	APIVersionMax = 1
	// HeaderAPIVersion is the HTTP request header carrying the client's selected API version.
	HeaderAPIVersion = "X-Grid-Api-Version"
)

// HealthAPIVersion advertises the server's supported HTTP API version range on GET /api/health.
type HealthAPIVersion struct {
	Current int    `json:"current"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	Header  string `json:"header"`
}

// CurrentAPIVersionInfo returns the server's supported API version advertisement.
func CurrentAPIVersionInfo() HealthAPIVersion {
	return HealthAPIVersion{
		Current: APIVersionCurrent,
		Min:     APIVersionMin,
		Max:     APIVersionMax,
		Header:  HeaderAPIVersion,
	}
}

// CheckAPIVersionCompatibility verifies whether a client supporting [clientMin, clientMax]
// can interoperate with a server advertising HealthAPIVersion.
// When the server omits version metadata (Min == 0 && Max == 0, a pre-negotiation server),
// compatibility holds iff clientMin <= APIVersionCurrent <= clientMax.
func CheckAPIVersionCompatibility(clientMin, clientMax int, server HealthAPIVersion) error {
	if clientMin <= 0 || clientMax < clientMin {
		return fmt.Errorf("invalid client API version range %d..%d", clientMin, clientMax)
	}
	if server.Min == 0 && server.Max == 0 {
		if clientMin <= APIVersionCurrent && APIVersionCurrent <= clientMax {
			return nil
		}
		return fmt.Errorf("incompatible API version: client supports %d..%d, legacy server assumes %d", clientMin, clientMax, APIVersionCurrent)
	}
	if server.Min <= 0 || server.Max < server.Min {
		return fmt.Errorf("invalid server API version range %d..%d", server.Min, server.Max)
	}
	if clientMax < server.Min || clientMin > server.Max {
		return fmt.Errorf("incompatible API version: client supports %d..%d, server supports %d..%d", clientMin, clientMax, server.Min, server.Max)
	}
	return nil
}

// parsePositiveAPIVersion strictly parses a positive base-10 integer without signs,
// whitespace, or overflow.
func parsePositiveAPIVersion(raw string) (int, bool) {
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

// apiVersionGuardMiddleware rejects incompatible or malformed X-Grid-Api-Version
// headers on mutating /api/* requests before any handler or store state is touched.
// GET/HEAD/OPTIONS (including GET /api/health) are never blocked so clients can
// always probe and negotiate. Absent headers are allowed during the transition release.
func (s *Server) apiVersionGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") ||
			r.Method == http.MethodGet ||
			r.Method == http.MethodHead ||
			r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}

		raw, present := r.Header[http.CanonicalHeaderKey(HeaderAPIVersion)]
		if !present || len(raw) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		if len(raw) > 1 {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("multiple %s headers are not allowed", HeaderAPIVersion),
				"code":  "invalid_api_version",
				"api":   CurrentAPIVersionInfo(),
			})
			return
		}
		trimmed := strings.TrimSpace(raw[0])
		if trimmed == "" {
			next.ServeHTTP(w, r)
			return
		}

		v, ok := parsePositiveAPIVersion(trimmed)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("invalid %s header %q", HeaderAPIVersion, trimmed),
				"code":  "invalid_api_version",
				"api":   CurrentAPIVersionInfo(),
			})
			return
		}

		if v < APIVersionMin || v > APIVersionMax {
			writeJSON(w, http.StatusUpgradeRequired, map[string]any{
				"error":            fmt.Sprintf("incompatible client API version %d (server supports %d..%d)", v, APIVersionMin, APIVersionMax),
				"code":             "incompatible_api_version",
				"clientApiVersion": v,
				"api":              CurrentAPIVersionInfo(),
			})
			return
		}

		next.ServeHTTP(w, r)
	})
}
