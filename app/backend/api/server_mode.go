package api

import "fmt"

// ServerMode identifies whether the HTTP server runs in headless mode (gridd)
// or transition browser-serving mode (grid serve).
type ServerMode string

const (
	// ServerModeTransition serves the embedded or filesystem browser SPA alongside the API.
	ServerModeTransition ServerMode = "transition"
	// ServerModeHeadless disables browser SPA/PWA asset routes and answers non-API/WS routes with 404.
	ServerModeHeadless ServerMode = "headless"
)

// ParseServerMode validates and parses a ServerMode string.
func ParseServerMode(raw string) (ServerMode, error) {
	switch ServerMode(raw) {
	case ServerModeTransition:
		return ServerModeTransition, nil
	case ServerModeHeadless:
		return ServerModeHeadless, nil
	default:
		return "", fmt.Errorf("api: invalid server mode %q", raw)
	}
}

// String returns the canonical wire string for the mode.
func (m ServerMode) String() string {
	if m == "" {
		return string(ServerModeTransition)
	}
	return string(m)
}

// IsHeadless reports whether the server mode disables browser UI routes.
func (m ServerMode) IsHeadless() bool {
	return m == ServerModeHeadless
}
