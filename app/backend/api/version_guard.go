package api

import (
	"net/http"

	"grid/internal/gridv2"
	"grid/internal/hosts"
)

const (
	// APIVersionCurrent is the Grid Pages HTTP API protocol version (v2).
	APIVersionCurrent = gridv2.APIVersionCurrent
	// APIVersionMin is the lowest Grid HTTP API protocol version accepted by this server (v2).
	APIVersionMin = gridv2.APIVersionMin
	// APIVersionMax is the highest Grid HTTP API protocol version accepted by this server (v2).
	APIVersionMax = gridv2.APIVersionMax
	// HeaderAPIVersion is the HTTP request header carrying the client's selected API version.
	HeaderAPIVersion = gridv2.HeaderAPIVersion
)

// HealthAPIVersion advertises the server's supported HTTP API version range on GET /api/health.
type HealthAPIVersion = gridv2.HealthAPIVersion

// CurrentAPIVersionInfo returns the server's supported API version advertisement.
func CurrentAPIVersionInfo() HealthAPIVersion {
	return gridv2.CurrentAPIVersionInfo()
}

// CheckAPIVersionCompatibility verifies whether a client supporting [clientMin, clientMax]
// can interoperate with a server advertising HealthAPIVersion.
func CheckAPIVersionCompatibility(clientMin, clientMax int, server HealthAPIVersion) error {
	return hosts.CheckAPIVersionCompatibility(clientMin, clientMax, hosts.HealthAPIVersion(server))
}

// apiVersionGuardMiddleware enforces Grid Pages API v2 version negotiation on
// all /api/* routes (exempting GET /api/health, HEAD, and OPTIONS):
//   - Repeated, empty, or malformed X-Grid-Api-Version headers return 400 (invalid_api_version).
//   - Missing header on mutating /api/* requests, or any version outside 2..2
//     on non-health /api/* requests, returns 426 (incompatible_api_version).
func (s *Server) apiVersionGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, apiErr := gridv2.NegotiateAPIVersionRequest(r.Method, r.URL.Path, r.Header); apiErr != nil {
			writeJSON(w, status, apiErr)
			return
		}
		next.ServeHTTP(w, r)
	})
}
