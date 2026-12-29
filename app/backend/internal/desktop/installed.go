package desktop

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// installedBundlePath returns the bundle path status reads and process probes
// target: Grid.app under the install root. Darwin only.
func (ins *Installer) installedBundlePath() string {
	return ins.AppPath()
}

// CurrentBundleInstalled reports whether Grid.app is present.
func (ins *Installer) CurrentBundleInstalled() bool {
	if ins.GOOS == "linux" {
		return true
	}
	_, err := os.Stat(filepath.Join(ins.AppPath(), "Contents", "Info.plist"))
	return err == nil
}

// installedAppName is the installed application's name as osascript
// addresses it and messages show it.
func (ins *Installer) installedAppName() string {
	if ins.GOOS == "linux" {
		return ins.productName()
	}
	return strings.TrimSuffix(filepath.Base(ins.installedBundlePath()), ".app")
}

// installedBundlePaths returns Grid.app's bundle path on darwin.
func (ins *Installer) installedBundlePaths() []string {
	return []string{ins.AppPath()}
}

// runningBundlePath probes each installed bundle for a live process and
// returns the first hit ("" when nothing is running) — the darwin quit flow's
// target when both bundles exist and the legacy one is the live install.
func (ins *Installer) runningBundlePath(ctx context.Context) string {
	for _, path := range ins.installedBundlePaths() {
		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		_, err := ins.Run(probeCtx, "pgrep", "-f", filepath.Join(path, "Contents", "MacOS"))
		cancel()
		if err == nil {
			return path
		}
	}
	return ""
}


// InstalledVersion derives the installed desktop app's version at check time.
// On darwin it reads <root>/HexoKit.app/Contents/Info.plist (or the legacy
// pre-rename bundle's, see installedBundlePath)
// (CFBundleShortVersionString, via `plutil -extract … raw` through the Runner
// seam — an argument slice, never a constructed shell string); on linux it
// reads the current symlink's target basename. It is never assumed equal to
// the rk CLI version: a CLI upgrade does not move the app (Constitution II —
// derive, no state file). Returns ("", nil) when the app is not installed.
func (ins *Installer) InstalledVersion(ctx context.Context) (string, error) {
	if ins.GOOS == "linux" {
		root, err := ins.effectiveInstallDir()
		if err != nil {
			return "", err
		}
		return installedVersionLinux(root)
	}
	plist := filepath.Join(ins.installedBundlePath(), "Contents", "Info.plist")
	if _, err := os.Stat(plist); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("checking installed app: %w", err)
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := ins.Run(probeCtx, "plutil", "-extract", "CFBundleShortVersionString", "raw", "-o", "-", plist)
	if err != nil {
		return "", fmt.Errorf("reading installed app version from %s: %w", plist, err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("empty CFBundleShortVersionString in %s", plist)
	}
	return v, nil
}

// AppRunning reports whether the installed app has a live process. On darwin
// it is a `pgrep -f` against each installed bundle's Contents/MacOS path
// (which also matches Electron helper processes — any hit means the app is
// live); when both the current and legacy bundles exist, both are probed — a
// live legacy process must not read as "not running" or the swap would
// remove it while it runs. On linux it is `pgrep -f` against the installed
// version dir's ELF path (see linux.go). Detection is best-effort: pgrep
// exits 1 on no match, so any error reads as "not running" (a rare probe
// failure must not block an install that would otherwise succeed).
func (ins *Installer) AppRunning(ctx context.Context) bool {
	if ins.GOOS == "linux" {
		root, err := ins.effectiveInstallDir()
		if err != nil {
			return false
		}
		return ins.appRunningLinux(ctx, root)
	}
	return ins.runningBundlePath(ctx) != ""
}
