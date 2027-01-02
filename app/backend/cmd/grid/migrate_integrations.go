package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"grid/internal/daemon/autostart"
	"grid/internal/gigfacts"
	"grid/internal/selfpath"
)

// autostartGOOS / autostartBackendFn resolve the legacy Grid autostart backend
// solely for migrating previously installed Grid-managed startup service
// definitions (`grid-daemon.service` / `ai.shll.grid.daemon.plist`) to
// `grid daemon supervise`.
var (
	autostartGOOS      = runtime.GOOS
	autostartBackendFn = func() (autostart.Backend, error) {
		return autostart.For(autostartGOOS)
	}
	migrateHooksStatusFn    = gigfacts.HooksStatus
	migrateHooksSubscribeFn = gigfacts.HooksSubscribe
	migrateUserHomeDirFn    = os.UserHomeDir
	migrateGetenvFn         = os.Getenv
)

// migrationReport summarizes what migrateInstalledIntegrations changed.
type migrationReport struct {
	HookSubscriberMigrated bool
	HookFilesMigrated      []string
	AutostartMigrated      bool
	BrowserShimsMigrated   []string
	TmuxShimRemoved        bool
	ShellFilesMigrated     []string
}

// migrateInstalledIntegrations idempotently migrates previously installed
// Grid-managed integrations on this host to supported entry points:
//   - Grid-managed hook invocations -> `grid agent hook`
//   - Grid-managed legacy autostart service definitions -> `grid daemon supervise`
//   - Grid-managed browser shims -> `grid present open`
//   - Grid-managed legacy tmux-guard shim -> retired/removed
//   - Grid-managed shell startup blocks -> drop `$TMUX_PANE`-only guard
//
// Strictly preserves unrelated settings, user-owned files/symlinks, and
// separate HexoKit (`xk`/`rk`/`hexokit`) installations.
func migrateInstalledIntegrations(ctx context.Context, sink outputSink, hookBin string) migrationReport {
	var rep migrationReport

	home, err := migrateUserHomeDirFn()
	if err == nil && home != "" {
		zdotdir := migrateGetenvFn("ZDOTDIR")
		if hookBin != "" {
			migrateGridHooks(ctx, sink, home, hookBin, &rep)
			migrateGridShims(sink, home, hookBin, autostartGOOS, &rep)
		}
		migrateGridShellBlocks(sink, home, zdotdir, &rep)
	}

	migrateLegacyAutostartToSupervise(ctx, sink, &rep)
	return rep
}

// migrateGridHooks migrates Grid's gig relay subscriber (when registered under
// tool "grid" with stale argv) and any legacy direct Grid `agent-hook`
// invocations in standard agent config JSON files.
func migrateGridHooks(ctx context.Context, sink outputSink, home, hookBin string, rep *migrationReport) {
	// 1. gig relay subscriber for tool "grid" (never touches "hexokit" or other tools).
	wantArgv := gigfacts.RelayHookArgv(hookBin)
	stCtx, cancel := context.WithTimeout(ctx, autostartRefreshTimeout)
	st, stErr := migrateHooksStatusFn(stCtx)
	cancel()
	if stErr == nil {
		if sub, found := findSubscriber(st.Subscribers, gigfacts.ToolName); found {
			if !slices.Equal(sub.Argv, wantArgv) || !sub.Runnable {
				subCtx, subCancel := context.WithTimeout(ctx, autostartRefreshTimeout)
				_, subErr := migrateHooksSubscribeFn(subCtx, gigfacts.ToolName, wantArgv)
				subCancel()
				if subErr != nil {
					sink.Notef("warning: could not migrate Grid gig hook subscriber: %v\n", subErr)
				} else {
					rep.HookSubscriberMigrated = true
					sink.Notef("Migrated Grid gig hook subscriber to `%s agent hook --gig-event`.\n", hookBin)
				}
			}
		}
	}

	// 2. Direct JSON agent hook files carrying legacy Grid `agent-hook` invocations.
	migrated := migrateGridDirectHookFiles(sink, home)
	rep.HookFilesMigrated = append(rep.HookFilesMigrated, migrated...)

	if rep.HookSubscriberMigrated || len(rep.HookFilesMigrated) > 0 {
		sink.Notef("Note: running agent sessions cache hook commands at startup — restart running sessions (or run /hooks in Codex) to pick up updated `grid agent hook` entries.\n")
	}
}

// gridDirectHookConfigPaths returns the standard user-level JSON hook config
// files where older Grid versions may have written direct `grid agent-hook` lines.
func gridDirectHookConfigPaths(home string) []string {
	return []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".codex", "hooks.json"),
		filepath.Join(home, ".gemini", "settings.json"),
		filepath.Join(home, ".copilot", "hooks.json"),
		filepath.Join(home, ".config", "github-copilot", "hooks.json"),
		filepath.Join(home, ".cursor", "hooks.json"),
	}
}

func findGridDirectAgentHookFiles(home string) []string {
	var paths []string
	for _, path := range gridDirectHookConfigPaths(home) {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(raw), "agent-hook") {
			continue
		}
		var root map[string]any
		if json.Unmarshal(raw, &root) != nil {
			continue
		}
		if hooksVal, ok := root["hooks"]; ok && rewriteHooksValue(hooksVal) {
			paths = append(paths, path)
		}
	}
	return paths
}

func migrateGridDirectHookFiles(sink outputSink, home string) []string {
	var migrated []string
	for _, path := range gridDirectHookConfigPaths(home) {
		changed, err := migrateSingleHookJSONFile(path)
		if err != nil {
			sink.Notef("warning: skipped hook migration for %s: %v\n", path, err)
			continue
		}
		if changed {
			migrated = append(migrated, path)
			sink.Notef("Migrated Grid agent-hook entries in %s to `grid agent hook`.\n", path)
		}
	}
	return migrated
}

func migrateSingleHookJSONFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Preserve symlinks and non-regular files untouched.
	if !info.Mode().IsRegular() {
		return false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if !strings.Contains(string(raw), "agent-hook") {
		return false, nil
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return false, nil
	}
	hooksVal, ok := root["hooks"]
	if !ok {
		return false, nil
	}
	if !rewriteHooksValue(hooksVal) {
		return false, nil
	}
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false, err
	}
	encoded = append(encoded, '\n')
	if err := writeFileAtomicPreserveMode(path, encoded, info.Mode().Perm()); err != nil {
		return false, err
	}
	return true, nil
}

func rewriteHooksValue(v any) bool {
	changed := false
	switch node := v.(type) {
	case map[string]any:
		if cmdStr, ok := node["command"].(string); ok {
			if next, ok := rewriteGridAgentHookCommand(cmdStr); ok {
				node["command"] = next
				changed = true
			}
		}
		for k, child := range node {
			if k == "command" {
				continue
			}
			if rewriteHooksValue(child) {
				changed = true
			}
		}
	case []any:
		for _, child := range node {
			if rewriteHooksValue(child) {
				changed = true
			}
		}
	}
	return changed
}

// gridAgentHookCmdRe matches a Grid-managed `agent-hook` invocation (never
// matching `xk`, `rk`, `hexokit`, `run-kit`, or arbitrary commands):
//   - optional leading shell separator / whitespace / start of string
//   - a token ending in `/grid` or bare `grid` (optionally wrapped in single or
//     double quotes, e.g. `"$HOME/.local/share/grid/bin/grid"`, `/usr/local/bin/grid`, `grid`)
//   - whitespace followed by the standalone subcommand `agent-hook`
var gridAgentHookCmdRe = regexp.MustCompile(`(^|[\s;&|()])((?:"[^"\s]*/grid"|'[^'\s]*/grid'|[^\s"';&|()]*/grid|"grid"|'grid'|grid))(\s+)agent-hook(\s|$)`)

// rewriteGridAgentHookCommand rewrites Grid-managed `agent-hook` invocations
// inside a hook command string to `agent hook`. Returns (rewritten, true) only
// when a Grid-managed invocation was changed; separate HexoKit (`xk`/`rk`/
// `hexokit`/`run-kit`) and unrelated user commands are left strictly untouched.
func rewriteGridAgentHookCommand(cmd string) (string, bool) {
	if !strings.Contains(cmd, "agent-hook") {
		return cmd, false
	}
	next := gridAgentHookCmdRe.ReplaceAllString(cmd, "${1}${2}${3}agent hook${4}")
	if next == cmd {
		return cmd, false
	}
	return next, true
}

// migrateLegacyAutostartToSupervise migrates a previously installed
// Grid-managed legacy autostart registration (`grid-daemon.service` on Linux,
// `ai.shll.grid.daemon.plist` on macOS) to `grid daemon supervise`.
// Non-Grid / user-owned service files (lacking autostart.ManagedMarker) and
// separate HexoKit units (`rk-daemon.service` / `ai.shll.hexokit.*`) are never
// touched.
func migrateLegacyAutostartToSupervise(ctx context.Context, sink outputSink, rep *migrationReport) {
	legacy, err := autostartBackendFn()
	if err != nil {
		return
	}
	asCtx, cancel := context.WithTimeout(ctx, autostartRefreshTimeout)
	defer cancel()

	st, err := legacy.Status(asCtx)
	if err != nil {
		sink.Notef("warning: could not check legacy daemon autostart status: %v\n", err)
		return
	}
	if !st.Registered {
		return
	}
	// Ownership double-check when the registration path is readable on disk.
	if st.Path != "" {
		if data, rerr := os.ReadFile(st.Path); rerr == nil {
			if !strings.Contains(string(data), autostart.ManagedMarker) {
				sink.Notef("warning: leaving non-Grid service file at %s untouched.\n", st.Path)
				return
			}
		}
	}

	wasActive := st.IsActive()
	if _, err := legacy.Off(asCtx); err != nil {
		sink.Notef("warning: could not remove legacy daemon autostart registration: %v\n", err)
		return
	}
	rep.AutostartMigrated = true
	sink.Notef("Removed legacy Grid daemon autostart registration (%s).\n", st.Name)

	if !wasActive {
		return
	}
	sup, err := superviseBackendFn()
	if err != nil {
		sink.Notef("warning: could not resolve supervisor backend after autostart migration: %v\n", err)
		return
	}
	supSt, err := sup.Status(asCtx)
	if err != nil {
		sink.Notef("warning: could not check gridd supervision status: %v\n", err)
		return
	}
	if !supSt.Registered || supSt.Stale {
		if _, err := sup.Install(asCtx, autostart.SuperviseInstallOptions{Now: false, NonInteractive: true}); err != nil {
			sink.Notef("warning: could not install gridd supervision after autostart migration: %v\n", err)
			return
		}
		sink.Notef("Migrated Grid startup service to `grid daemon supervise` (%s).\n", supSt.Name)
	}
}

// migrateGridShims rewrites existing Grid-managed browser shims (`grid-browser`
// and `xdg-open` on Linux) from `grid browse` to `grid present open`, and
// removes any retired Grid-owned tmux-guard shim. User-owned files, symlinks,
// and separate HexoKit shims are never modified.
func migrateGridShims(sink outputSink, home, hookBin, goos string, rep *migrationReport) {
	// 1. Retire legacy Grid-owned tmux-guard shim if present.
	tmuxPath := tmuxShimPath(home)
	if content, info, err := readShimEntry(tmuxPath); err == nil && info != nil && info.Mode().IsRegular() && isGridOwnedTmuxShim(content) {
		if err := os.Remove(tmuxPath); err != nil {
			sink.Notef("warning: could not remove retired Grid tmux shim at %s: %v\n", tmuxPath, err)
		} else {
			rep.TmuxShimRemoved = true
			sink.Notef("Removed retired Grid tmux shim at %s.\n", tmuxPath)
		}
	}

	// 2. Migrate existing Grid-owned browser shims in-place (never installs new shims on upgrade).
	shims := []struct {
		name   string
		marker string
		darwin bool
	}{
		{browserShimName, browserMarker, goos == "darwin"},
		{xdgOpenName, xdgOpenMarker, false},
	}
	for _, shim := range shims {
		path := filepath.Join(rkShimsDir(home), shim.name)
		content, info, err := readShimEntry(path)
		if err != nil || info == nil || !info.Mode().IsRegular() {
			continue
		}
		if !hasShimOwnership(content, shim.marker) {
			continue
		}
		desired := browserShimScript(hookBin, shim.marker, shim.darwin)
		if content == desired {
			continue
		}
		if err := writeFileAtomicPreserveMode(path, []byte(desired), 0o755); err != nil {
			sink.Notef("warning: could not migrate Grid browser shim at %s: %v\n", path, err)
			continue
		}
		rep.BrowserShimsMigrated = append(rep.BrowserShimsMigrated, path)
		sink.Notef("Migrated Grid browser shim at %s to `grid present open`.\n", path)
	}
}

// migrateGridShellBlocks updates existing Grid-managed shell startup blocks
// (in rc files and `<shll-home>/env.d/grid.sh`) to replace `$TMUX_PANE`-only
// guards with `${GMUX_TERMINAL_ID-}`. Only Grid-owned marker blocks and
// Grid-owned `env.d/grid.sh` drop-ins are touched; user lines and separate
// HexoKit blocks/files are preserved verbatim.
func migrateGridShellBlocks(sink outputSink, home, zdotdir string, rep *migrationReport) {
	for _, path := range tmuxGuardStartupFiles(home, zdotdir) {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		current := string(raw)
		next := current

		if _, _, found, err := markerBlockBounds(strings.Split(next, "\n"), guiDisplayBlockBegin, guiDisplayBlockEnd); err == nil && found {
			if updated, uerr := upsertMarkerBlock(next, guiDisplayBlockBegin, guiDisplayBlockEnd, guiDisplayBlock); uerr == nil {
				next = updated
			}
		}
		if _, _, found, err := markerBlockBounds(strings.Split(next, "\n"), tmuxGuardBlockBegin, tmuxGuardBlockEnd); err == nil && found {
			if updated, uerr := upsertMarkerBlock(next, tmuxGuardBlockBegin, tmuxGuardBlockEnd, tmuxGuardPathBlock); uerr == nil {
				next = updated
			}
		}
		if next == current {
			continue
		}
		if err := writeFileAtomicPreserveMode(path, []byte(next), info.Mode().Perm()); err != nil {
			sink.Notef("warning: could not migrate Grid shell block in %s: %v\n", path, err)
			continue
		}
		rep.ShellFilesMigrated = append(rep.ShellFilesMigrated, path)
		sink.Notef("Migrated Grid shell block in %s.\n", path)
	}

	_, dropIn, _ := shllEnvPaths(home)
	if info, err := os.Lstat(dropIn); err == nil && info.Mode().IsRegular() {
		if raw, rerr := os.ReadFile(dropIn); rerr == nil {
			current := string(raw)
			if strings.HasPrefix(current, "# Managed by grid (") {
				includeShims := strings.Contains(current, "export BROWSER=") || strings.Contains(current, rkShimsRelDir)
				includeGui := strings.Contains(current, "gui env")
				desired := buildShllEnvDropIn(includeShims, includeGui)
				if desired != "" && desired != current {
					if err := writeFileAtomicPreserveMode(dropIn, []byte(desired), info.Mode().Perm()); err != nil {
						sink.Notef("warning: could not migrate Grid shell env drop-in %s: %v\n", dropIn, err)
					} else {
						rep.ShellFilesMigrated = append(rep.ShellFilesMigrated, dropIn)
						sink.Notef("Migrated Grid shell env drop-in %s.\n", dropIn)
					}
				}
			}
		}
	}
}

func writeFileAtomicPreserveMode(path string, data []byte, mode fs.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".grid-migrate-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// resolveHookBinForMigration prefers the stable launcher symlink when it
// exists, falling back to stableBin.
func resolveHookBinForMigration(home, stableBin string) string {
	if home != "" {
		launcher := selfpath.LauncherFor(home)
		if info, err := os.Lstat(launcher); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return launcher
		}
	}
	return stableBin
}
