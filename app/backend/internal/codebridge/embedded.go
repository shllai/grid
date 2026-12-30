package codebridge

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"grid/build"
)

const (
	vsixFilename    = "grid-code-bridge.vsix"
	versionFilename = "VERSION"
)

// executablePathFn is the test seam over os.Executable.
var executablePathFn = os.Executable

// siblingCandidateDirs returns ordered candidate directories where an extracted
// candidate/release archive or FHS install places code-bridge assets relative
// to the running executable.
func siblingCandidateDirs() []string {
	exe, err := executablePathFn()
	if err != nil || exe == "" {
		return nil
	}
	var exeDirs []string
	addExeDir := func(p string) {
		dir := filepath.Clean(filepath.Dir(p))
		for _, existing := range exeDirs {
			if existing == dir {
				return
			}
		}
		exeDirs = append(exeDirs, dir)
	}
	addExeDir(exe)
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		addExeDir(resolved)
	}

	var dirs []string
	seen := map[string]bool{}
	addDir := func(d string) {
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	for _, dir := range exeDirs {
		addDir(filepath.Join(dir, "code-bridge"))
		addDir(filepath.Join(dir, "..", "share", "grid", "code-bridge"))
	}
	return dirs
}

// HasAssets reports whether code-bridge VSIX + VERSION assets are available
// either in an archive-sibling directory or in the embedded build FS.
func HasAssets() bool {
	for _, dir := range siblingCandidateDirs() {
		vsixInfo, err := os.Stat(filepath.Join(dir, vsixFilename))
		if err != nil || vsixInfo.IsDir() || vsixInfo.Size() == 0 {
			continue
		}
		verBytes, err := os.ReadFile(filepath.Join(dir, versionFilename))
		if err != nil || strings.TrimSpace(string(verBytes)) == "" {
			continue
		}
		return true
	}
	info, err := fs.Stat(build.CodeBridge, "codebridge/"+vsixFilename)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	v, err := build.CodeBridge.ReadFile("codebridge/" + versionFilename)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(v)) != ""
}

// Embedded returns the packaged grid-code-bridge VSIX and its VERSION sidecar,
// checking archive-sibling directories (<exe-dir>/code-bridge and
// <exe-dir>/../share/grid/code-bridge) before falling back to the build-time
// embedded FS. An absent VSIX is a state, not an error: a dev build without
// extension packaging returns ok=false.
func Embedded() (vsix []byte, version string, ok bool) {
	for _, dir := range siblingCandidateDirs() {
		data, err := os.ReadFile(filepath.Join(dir, vsixFilename))
		if err != nil || len(data) == 0 {
			continue
		}
		v, err := os.ReadFile(filepath.Join(dir, versionFilename))
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(v))
		if trimmed == "" {
			continue
		}
		return data, trimmed, true
	}

	data, err := build.CodeBridge.ReadFile("codebridge/" + vsixFilename)
	if err != nil || len(data) == 0 {
		return nil, "", false
	}
	v, err := build.CodeBridge.ReadFile("codebridge/" + versionFilename)
	if err != nil {
		return nil, "", false
	}
	trimmed := strings.TrimSpace(string(v))
	if trimmed == "" {
		return nil, "", false
	}
	return data, trimmed, true
}
