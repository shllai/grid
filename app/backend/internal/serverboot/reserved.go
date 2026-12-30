package serverboot

import (
	"fmt"
	"log/slog"
	"strings"

	"grid/internal/config"
	"grid/internal/portpolicy"
)

// ReservedCollisions returns port-policy blocks colliding with cfg's daemon or
// resolved code-server port. Dev builds ("dev") drop the rig block because
// worktree dev/e2e rigs live there by design.
func ReservedCollisions(cfg config.Config, version string) []portpolicy.Block {
	hits := portpolicy.Collisions(cfg.Port, cfg.ResolvedCodeServerPort())
	if version != "dev" {
		return hits
	}
	out := hits[:0]
	for _, b := range hits {
		if b.Name != portpolicy.Rig.Name {
			out = append(out, b)
		}
	}
	return out
}

// FootprintHit describes one daemon-footprint port that landed inside a reserved block.
type FootprintHit struct {
	Kind   string // "daemon" or "code-server"
	Port   int
	EnvVar string
}

// String renders the hit as "daemon :21900" / "code-server :21900".
func (h FootprintHit) String() string {
	return fmt.Sprintf("%s :%d", h.Kind, h.Port)
}

// BlockFootprintHits reports which footprint ports fall inside b, daemon first.
func BlockFootprintHits(cfg config.Config, b portpolicy.Block) []FootprintHit {
	var hits []FootprintHit
	if b.Contains(cfg.Port) {
		hits = append(hits, FootprintHit{Kind: "daemon", Port: cfg.Port, EnvVar: "GRID_PORT"})
	}
	if cs := cfg.ResolvedCodeServerPort(); cs != 0 && b.Contains(cs) {
		envVar := "GRID_PORT"
		if cfg.CodeServerPort >= 1 && cfg.CodeServerPort <= 65535 {
			envVar = "GRID_CODE_SERVER_PORT"
		}
		hits = append(hits, FootprintHit{Kind: "code-server", Port: cs, EnvVar: envVar})
	}
	return hits
}

// FootprintSummary joins hit fragments and collects unique remedy env vars in order.
func FootprintSummary(hits []FootprintHit) (ports string, envVars []string) {
	parts := make([]string, len(hits))
	seen := make(map[string]bool, len(hits))
	for i, h := range hits {
		parts[i] = h.String()
		if !seen[h.EnvVar] {
			seen[h.EnvVar] = true
			envVars = append(envVars, h.EnvVar)
		}
	}
	return strings.Join(parts, ", "), envVars
}

// WarnReservedPorts logs warnings when the daemon or code-server port lands in a reserved block.
func WarnReservedPorts(cfg config.Config, version string) {
	for _, b := range ReservedCollisions(cfg, version) {
		ports, envVars := FootprintSummary(BlockFootprintHits(cfg, b))
		slog.Warn(fmt.Sprintf("port inside a reserved block — set %s outside it", strings.Join(envVars, " / ")),
			"ports", ports, "block", b.Name, "start", b.Start, "end", b.End)
	}
}
