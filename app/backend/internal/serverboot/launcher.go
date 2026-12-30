package serverboot

import (
	"fmt"
	"log/slog"
	"os"

	"grid/internal/selfpath"
)

// LauncherHooks holds injectable filesystem/path seams for launcher symlink repair.
type LauncherHooks struct {
	ResolveSelf    func() (string, error)
	LauncherPath   func() (string, error)
	Lstat          func(string) (os.FileInfo, error)
	Readlink       func(string) (string, error)
	ReplaceSymlink func(target, linkPath string) error
}

func (h LauncherHooks) withDefaults() LauncherHooks {
	if h.ResolveSelf == nil {
		h.ResolveSelf = selfpath.Resolve
	}
	if h.LauncherPath == nil {
		h.LauncherPath = selfpath.Launcher
	}
	if h.Lstat == nil {
		h.Lstat = os.Lstat
	}
	if h.Readlink == nil {
		h.Readlink = os.Readlink
	}
	if h.ReplaceSymlink == nil {
		h.ReplaceSymlink = selfpath.ReplaceSymlink
	}
	return h
}

// LauncherRepointStatus describes what RepointLauncherTarget observed/did.
type LauncherRepointStatus int

const (
	LauncherAbsent    LauncherRepointStatus = iota // no entry at launcher path
	LauncherForeign                                // non-symlink at launcher path (user-owned)
	LauncherCurrent                                // symlink already targets the desired binary
	LauncherRepointed                              // symlink atomically swapped to the desired binary
)

// LauncherRepointResult summarizes the result of RepointLauncherTarget.
type LauncherRepointResult struct {
	Status   LauncherRepointStatus
	Launcher string
	Prev     string
	Target   string
}

// ResolveManagedInstalled reports whether the running binary is a managed install
// (shll direct install or Homebrew Cellar keg).
func ResolveManagedInstalled(resolveSelf func() (string, error)) bool {
	if resolveSelf == nil {
		resolveSelf = selfpath.Resolve
	}
	p, err := resolveSelf()
	if err != nil {
		return false
	}
	return selfpath.IsManagedInstalled(p)
}

// RepointLauncherTarget atomically points the managed launcher symlink at resolveTarget()
// when a Grid-owned symlink already exists there.
func RepointLauncherTarget(hooks LauncherHooks, resolveTarget func() (string, error)) (LauncherRepointResult, error) {
	h := hooks.withDefaults()
	launcher, err := h.LauncherPath()
	if err != nil {
		return LauncherRepointResult{}, err
	}
	info, err := h.Lstat(launcher)
	if err != nil {
		if os.IsNotExist(err) {
			return LauncherRepointResult{Status: LauncherAbsent, Launcher: launcher}, nil
		}
		return LauncherRepointResult{Launcher: launcher}, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return LauncherRepointResult{Status: LauncherForeign, Launcher: launcher}, nil
	}
	prev, err := h.Readlink(launcher)
	if err != nil {
		return LauncherRepointResult{Launcher: launcher}, err
	}
	target, err := resolveTarget()
	if err != nil {
		return LauncherRepointResult{Launcher: launcher, Prev: prev}, err
	}
	if target == "" {
		return LauncherRepointResult{Launcher: launcher, Prev: prev}, fmt.Errorf("resolved launcher target is empty")
	}
	if prev == target {
		return LauncherRepointResult{Status: LauncherCurrent, Launcher: launcher, Prev: prev, Target: target}, nil
	}
	if err := h.ReplaceSymlink(target, launcher); err != nil {
		return LauncherRepointResult{Launcher: launcher, Prev: prev, Target: target}, err
	}
	return LauncherRepointResult{Status: LauncherRepointed, Launcher: launcher, Prev: prev, Target: target}, nil
}

// RepointLauncher re-points the managed launcher symlink at the running daemon's
// resolved binary when managedDaemon is true.
func RepointLauncher(managedDaemon bool, hooks LauncherHooks) {
	if !managedDaemon {
		return
	}
	h := hooks.withDefaults()
	res, err := RepointLauncherTarget(h, h.ResolveSelf)
	if err != nil {
		slog.Warn("launcher re-point skipped", "path", res.Launcher, "err", err)
		return
	}
	//exhaustive:enforce
	switch res.Status {
	case LauncherAbsent, LauncherCurrent:
		// Absent is the installer's to create; current needs no write.
	case LauncherForeign:
		slog.Info("launcher is not grid-owned (not a symlink) — leaving it untouched", "path", res.Launcher)
	case LauncherRepointed:
		slog.Info("re-pointed launcher", "path", res.Launcher, "from", res.Prev, "to", res.Target)
	}
}
