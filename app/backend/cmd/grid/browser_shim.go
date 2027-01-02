package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"grid/internal/selfpath"
	"grid/internal/tmux"
)

const (
	browserShimName = "grid-browser"
	xdgOpenName     = "xdg-open"
	macOpener       = "/usr/bin/open"
	browserMarker   = "managed-by: grid agent-setup (browser shim)"
	xdgOpenMarker   = "managed-by: grid agent-setup (xdg-open shim)"

	// Legacy tmux-guard shim marker (retained strictly for ownership-checked
	// retirement/cleanup of previously installed Grid tmux shims).
	tmuxShimMarker     = tmux.ShimMarker
	tmuxShimSniffLimit = tmux.ShimSniffLimit

	shimProbeAttempts = 15
	shimProbeInterval = "0.2"

	rkShimsRelDir = tmux.ShimsRelDir
	rkBinRelDir   = selfpath.LauncherRelDir
)

const shimNormPathFunc = `# Normalize a path for comparison into $_rk_np: collapse repeated slashes and
# drop a trailing one, so ".../shims", ".../shims/", and "...//shims" all
# compare equal (what filepath.Clean gives the Go-side exclusion).
_rk_normpath() {
	_rk_np="$1"
	while :; do
		case "$_rk_np" in
		*//*) _rk_np="${_rk_np%%//*}/${_rk_np#*//}" ;;
		*) break ;;
		esac
	done
	case "$_rk_np" in
	/) ;;
	*/) _rk_np="${_rk_np%/}" ;;
	esac
}`

// tmuxShimExecTarget extracts the absolute grid path embedded in an installed
// shim script: the value between the first double-quote pair on its FIRST
// `exec` line.
func tmuxShimExecTarget(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "exec ") {
			continue
		}
		first := strings.IndexByte(line, '"')
		if first < 0 {
			continue
		}
		rest := line[first+1:]
		second := strings.IndexByte(rest, '"')
		if second < 0 {
			continue
		}
		return rest[:second]
	}
	return ""
}

// rkShimsDir is the directory `grid agent setup` installs PATH shims into.
func rkShimsDir(home string) string {
	return filepath.Join(home, filepath.FromSlash(rkShimsRelDir))
}

// rkBinDir is the per-machine pointer directory for a given home.
func rkBinDir(home string) string {
	return filepath.Dir(selfpath.LauncherFor(home))
}

func findRealTmux(pathEnv, shimDir string) (string, error) {
	bin, err := tmux.FindRealBinary(pathEnv, shimDir)
	if err != nil {
		return "", fmt.Errorf("grid: %w", err)
	}
	return bin, nil
}

const browserShimTemplate = `#!/bin/sh
# %[1]s

_rk_scrub() {
	unset _rk_path _rk_n _rk_a _rk_scheme _rk_scan _rk_ch _rk_np _rk_shims _rk_real _rk_d _rk_c _rk_ifs _rk_ifs_set
}

_rk_path="%[2]s"
_rk_n=0
while [ ! -x "$_rk_path" ] && [ "$_rk_n" -lt %[3]d ]; do
	sleep %[4]s 2>/dev/null || break
	_rk_n=$((_rk_n + 1))
done

# Doctor reads the first exec line's literal path.
if [ -x "$_rk_path" ]; then
	_rk_scrub
	exec "%[2]s" present open "$@"
fi

# The fallback must enforce the same scheme refusal while grid is unavailable.
for _rk_a do
	case "$_rk_a" in
	*:*)
		_rk_scan="${_rk_a%%%%:*}"
		_rk_scheme=
		while [ -n "$_rk_scan" ]; do
			_rk_ch="${_rk_scan%%"${_rk_scan#?}"}"
			_rk_scan="${_rk_scan#?}"
			case "$_rk_ch" in
			[[:space:][:cntrl:]]) ;;
			*) _rk_scheme="$_rk_scheme$_rk_ch" ;;
			esac
		done
		case "$_rk_scheme" in
		[Jj][Aa][Vv][Aa][Ss][Cc][Rr][Ii][Pp][Tt]|[Dd][Aa][Tt][Aa])
			echo "grid present open: javascript and data URLs are refused." >&2
			exit 1
			;;
		esac
		;;
	esac
done

%[5]s

if [ -n "$_rk_real" ]; then
	set -- "$_rk_real" "$@"
	echo "grid present open: $_rk_path is not executable (Grid may be mid-upgrade) — using the platform opener." >&2
	# xdg-open may itself consult BROWSER.
	if [ "${BROWSER-}" = "%[6]s" ]; then
		unset BROWSER
	fi
	_rk_scrub
	exec "$@"
fi
echo "grid present open: no platform opener found — install xdg-utils or fix PATH ordering." >&2
exit 1
`

const browserShimPathWalk = `%[1]s
_rk_normpath "$HOME/%[2]s"
_rk_shims="$_rk_np"
_rk_real=
_rk_ifs_set=${IFS+x}
_rk_ifs=${IFS-}
IFS=:
set -f
for _rk_d in $PATH; do
	[ -n "$_rk_d" ] || continue
	_rk_normpath "$_rk_d"
	[ "$_rk_np" != "$_rk_shims" ] || continue
	_rk_c="$_rk_d/%[3]s"
	[ -f "$_rk_c" ] && [ -x "$_rk_c" ] || continue
	# Only a clean miss excludes a relocated shim.
	grep -qF -e "%[4]s" -e "%[5]s" "$_rk_c" 2>/dev/null
	[ "$?" -eq 1 ] || continue
	_rk_real="$_rk_c"
	break
done
if [ -n "$_rk_ifs_set" ]; then
	IFS="$_rk_ifs"
else
	unset IFS
fi
set +f`

func browserShimScript(rkPath, marker string, darwin bool) string {
	fallback := fmt.Sprintf(browserShimPathWalk, shimNormPathFunc, rkShimsRelDir, xdgOpenName, browserMarker, xdgOpenMarker)
	if darwin {
		fallback = fmt.Sprintf("_rk_real=\nif [ -x %q ]; then _rk_real=%q; fi", macOpener, macOpener)
	}
	return fmt.Sprintf(browserShimTemplate, marker, rkPath, shimProbeAttempts, shimProbeInterval, fallback, browserShimName)
}

type managedShim struct {
	name, label, marker, script string
}

func applyManagedShimsFiles(sink outputSink, reader *bufio.Reader, home, rkPath string, uninstall bool, cons consent, goos string) (bool, error) {
	// Always retire any Grid-owned legacy tmux-guard shim (tmux-guard is retired).
	if err := retireLegacyTmuxShim(sink, reader, tmuxShimPath(home), cons); err != nil {
		return false, err
	}
	shims := []managedShim{
		{browserShimName, "browser opener", browserMarker, browserShimScript(rkPath, browserMarker, goos == "darwin")},
	}
	if goos == "linux" || uninstall {
		shims = append(shims, managedShim{
			xdgOpenName, "browser opener", xdgOpenMarker, browserShimScript(rkPath, xdgOpenMarker, false),
		})
	}
	inPlace := true
	for _, shim := range shims {
		path := filepath.Join(rkShimsDir(home), shim.name)
		if uninstall {
			if err := removeManagedShim(sink, reader, path, shim.marker, shim.label, shim.name, cons); err != nil {
				return false, err
			}
			continue
		}
		installed, err := installManagedShim(sink, reader, path, shim.marker, shim.label, shim.name, shim.script, cons)
		if err != nil {
			return false, err
		}
		inPlace = inPlace && installed
	}
	return inPlace, nil
}

func applyManagedShims(sink outputSink, reader *bufio.Reader, home, zdotdir, rkPath string, uninstall bool, cons consent, goos string) error {
	inPlace, err := applyManagedShimsFiles(sink, reader, home, rkPath, uninstall, cons, goos)
	if err != nil {
		return err
	}
	if !inPlace {
		sink.Notef("grid agent setup: skipping the PATH block (a managed shim is not in place).\n")
		return nil
	}
	return applyTmuxGuardPathBlocks(sink, reader, home, zdotdir, uninstall, cons)
}

// isGridOwnedTmuxShim reports whether content at a regular-file shimPath is a
// Grid-managed legacy tmux-guard shim (never matching user scripts or separate
// HexoKit shims).
func isGridOwnedTmuxShim(content string) bool {
	if hasShimOwnership(content, tmuxShimMarker) {
		return true
	}
	target := tmuxShimExecTarget(content)
	base := filepath.Base(target)
	return (base == "grid") && strings.Contains(content, "tmux-guard")
}

// retireLegacyTmuxShim removes a Grid-owned regular-file tmux shim at
// ~/.local/share/grid/shims/tmux through the standard consent flow while
// leaving non-Grid files, symlinks, and browser shims intact.
func retireLegacyTmuxShim(sink outputSink, reader *bufio.Reader, shimPath string, cons consent) error {
	current, info, err := readShimEntry(shimPath)
	if err != nil {
		sink.Notef("tmux shim: cannot read %s (%v); leaving it untouched.\n", shimPath, err)
		return nil
	}
	if info == nil {
		return nil
	}
	if !info.Mode().IsRegular() || !isGridOwnedTmuxShim(current) {
		sink.Notef("tmux shim: leaving non-Grid file at %s untouched.\n", shimPath)
		return nil
	}
	dryMsg := fmt.Sprintf("tmux shim: dry run — would remove retired Grid tmux shim at %s.", shimPath)
	prompt := fmt.Sprintf("Remove retired Grid tmux shim at %s? [y/N] ", shimPath)
	ok, err := cons.authorizeWrite(sink.data, reader, dryMsg, prompt)
	if err != nil {
		return err
	}
	if !ok {
		if !cons.dryRun {
			sink.Notef("tmux shim: retired shim left in place at %s.\n", shimPath)
		}
		return nil
	}
	if err := os.Remove(shimPath); err != nil {
		return fmt.Errorf("tmux shim: remove %s: %w", shimPath, err)
	}
	sink.Notef("tmux shim: removed retired Grid tmux shim at %s.\n", shimPath)
	return nil
}

// readShimEntry inspects the directory entry before reading. A symlink
// belongs to the user even when it points at a marked shim or a missing file.
func readShimEntry(path string) (string, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", info, err
	}
	data, err := os.ReadFile(path)
	return string(data), info, err
}

func hasShimOwnership(content, marker string) bool {
	_, rest, _ := strings.Cut(content, "\n")
	header, _, _ := strings.Cut(rest, "\n")
	return header == "# "+marker
}
