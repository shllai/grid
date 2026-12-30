package main

import (
	"grid/internal/config"
	"grid/internal/portpolicy"
	"grid/internal/serverboot"
)

func reservedCollisions(cfg config.Config) []portpolicy.Block {
	return serverboot.ReservedCollisions(cfg, version)
}

type footprintHit = serverboot.FootprintHit

func blockFootprintHits(cfg config.Config, b portpolicy.Block) []footprintHit {
	return serverboot.BlockFootprintHits(cfg, b)
}

func footprintSummary(hits []footprintHit) (ports string, envVars []string) {
	return serverboot.FootprintSummary(hits)
}
