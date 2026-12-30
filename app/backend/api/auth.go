package api

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"
)

// EnvAPIToken is the optional environment variable configuring server-side
// bearer token authentication on /api/* endpoints (excluding GET /api/health).
const EnvAPIToken = "GRID_API_TOKEN"

// SetAPIToken sets an explicit bearer token on the server (used by tests and
// custom embeds). When empty, the server checks GRID_API_TOKEN from the environment.
func (s *Server) SetAPIToken(token string) {
	s.apiToken = strings.TrimSpace(token)
}

func (s *Server) effectiveAPIToken() string {
	if s.apiToken != "" {
		return s.apiToken
	}
	return strings.TrimSpace(os.Getenv(EnvAPIToken))
}

// apiAuthMiddleware enforces optional constant-time Authorization: Bearer <token>
// authentication on /api/* routes (excluding GET/HEAD /api/health liveness probes
// and OPTIONS CORS preflights) whenever GRID_API_TOKEN is configured.
func (s *Server) apiAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := s.effectiveAPIToken()
		if expected == "" {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/health" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}

		if !matchBearerToken(r.Header.Get("Authorization"), expected) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="grid"`)
			writeErrorCode(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func matchBearerToken(headerValue, expected string) bool {
	if len(headerValue) <= len("Bearer ") || !strings.EqualFold(headerValue[:7], "Bearer ") {
		return false
	}
	supplied := headerValue[7:]
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) == 1
}
