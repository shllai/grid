package autostart

import (
	"fmt"
	"os/exec"
	"path/filepath"

	"grid/internal/selfpath"
)

const griddBinaryName = "gridd"

// GriddPath resolves the version-stable `gridd` executable for OS supervision:
// the sibling `gridd` next to `selfpath.Stable()` (verified regular and
// executable via os.Stat) so shll/Homebrew upgrades do not break registered
// units, falling back to `exec.LookPath("gridd")`.
func GriddPath() (string, error) {
	return resolveGriddPath(selfpath.Stable, exec.LookPath, systemdIsExecutable)
}

func resolveGriddPath(
	stableFn func() (string, error),
	lookPathFn func(string) (string, error),
	isExec func(string) bool,
) (string, error) {
	var stableErr error
	if stableFn != nil {
		if stable, err := stableFn(); err == nil && stable != "" {
			sibling := filepath.Join(filepath.Dir(stable), griddBinaryName)
			if isExec(sibling) {
				return sibling, nil
			}
		} else if err != nil {
			stableErr = err
		}
	}
	if lookPathFn != nil {
		if p, err := lookPathFn(griddBinaryName); err == nil && p != "" {
			if abs, absErr := filepath.Abs(p); absErr == nil && isExec(abs) {
				return abs, nil
			}
			if isExec(p) {
				return p, nil
			}
		}
	}
	if stableErr != nil {
		return "", fmt.Errorf("resolving gridd binary (stable grid lookup: %w, PATH lookup failed)", stableErr)
	}
	return "", fmt.Errorf("gridd binary not found next to grid or on PATH: %w", exec.ErrNotFound)
}
