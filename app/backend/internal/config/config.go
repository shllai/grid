package config

import (
	"os"
	"strconv"

	"grid/internal/portpolicy"
	"grid/internal/settings"
)

// Deployment-binding env var names — the ONLY keys with env forms
// (Constitution IV). Named constants so the daemon's `-e` pass and every
// reader share one spelling.
const (
	// PortEnvVar wins over the config.yaml `port` key when set to a valid port.
	PortEnvVar = "GRID_PORT"
	// HostEnvVar overrides the default bind host when set non-empty.
	HostEnvVar = "GRID_HOST"
	// CodeServerPortEnvVar is the optional code-server port override; unset or
	// invalid falls back to the resolved port + 2 convention.
	CodeServerPortEnvVar = "GRID_CODE_SERVER_PORT"
)

// Config holds server configuration.
type Config struct {
	Port int
	Host string
	// CodeServerPort is the optional code-server port OVERRIDE (env
	// GRID_CODE_SERVER_PORT); 0 means unset (invalid values load as unset).
	// Consumers call ResolvedCodeServerPort, which falls back to GRID_PORT+2.
	CodeServerPort int
}

// ResolvedCodeServerPort returns the effective code-server port: the preset
// GRID_CODE_SERVER_PORT when valid, else the port+2 convention.
func (c Config) ResolvedCodeServerPort() int {
	if validPort(c.CodeServerPort) {
		return c.CodeServerPort
	}
	if validPort(c.Port + 2) {
		return c.Port + 2
	}
	return 0
}

var defaults = Config{
	Host: "127.0.0.1",
}

// validPort returns true if the port is in the valid range 1-65535.
func validPort(p int) bool {
	return p >= 1 && p <= 65535
}

// Load resolves configuration: code default (6133) < config.yaml < env.
// GRID_PORT wins over config.yaml's `port`; GRID_HOST and
// GRID_CODE_SERVER_PORT stay env-only.
func Load() Config {
	cfg := defaults
	cfg.Port = portpolicy.ActiveDaemonDefault()

	if p := settings.Load().Port; validPort(p) {
		cfg.Port = p
	}

	if portStr := os.Getenv(PortEnvVar); portStr != "" {
		if p, err := strconv.Atoi(portStr); err == nil && validPort(p) {
			cfg.Port = p
		}
	}

	if host := os.Getenv(HostEnvVar); host != "" {
		cfg.Host = host
	}

	if csPortStr := os.Getenv(CodeServerPortEnvVar); csPortStr != "" {
		if p, err := strconv.Atoi(csPortStr); err == nil && validPort(p) {
			cfg.CodeServerPort = p
		}
	}

	return cfg
}
