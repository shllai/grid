// Package apphome owns Grid's on-disk home directory names and their
// resolution: the config root ($HOME/.config/grid) and the state root
// (${XDG_STATE_HOME:-$HOME/.local/state}/grid). Every consumer resolves
// through this package so the rules can never drift apart.
//
// The config root is fixed under $HOME — never $XDG_CONFIG_HOME, never
// os.UserConfigDir: grid runs as daemon + CLI + agents-in-panes, and an
// env-dependent path would silently fork which file each context reads. The
// state root follows the XDG rule with the ~/.local/state fallback.
package apphome

import (
	"os"
	"path/filepath"

	"grid/internal/buildid"
)

const (
	// Name is Grid's home dir name.
	Name = "grid"
	// ContextsLeaf holds private agent handoff notes in the state home.
	ContextsLeaf = "contexts"
)

// ActiveName returns Grid's home dir name ("grid").
func ActiveName() string {
	return buildid.Current().HomeName
}

// ConfigDir resolves Grid's config home: $HOME/.config/grid. Only $HOME moves
// the root.
func ConfigDir() (string, error) {
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ActiveName()), nil
}

// StateDir resolves Grid's state home:
// ${XDG_STATE_HOME:-$HOME/.local/state}/grid.
func StateDir() (string, error) {
	root, err := stateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ActiveName()), nil
}

// VAPIDPath is the web-push VAPID keypair file; writers keep mode 0600.
func VAPIDPath() (string, error) {
	return stateLeaf("vapid.json")
}

// LegacyTelemetryPath is where an earlier usage sender kept its own install ID.
// The daemon only deletes it if present.
func LegacyTelemetryPath() (string, error) {
	return stateLeaf("telemetry.json")
}

// AnnouncementsPath is the host's notice and post marks file.
func AnnouncementsPath() (string, error) {
	return stateLeaf("announcements.json")
}

// PushSubscriptionsPath is the web-push subscription store.
func PushSubscriptionsPath() (string, error) {
	return stateLeaf("push-subscriptions.json")
}

// CodeServerBinDir is the managed code-server install root,
// <state>/code-server/bin, holding one <version>/ dir per installed release
// plus the `current` symlink.
func CodeServerBinDir() (string, error) {
	return stateLeaf("code-server", "bin")
}

// CodeServerProfileDir is the code-server --user-data-dir (seeded
// settings.json, extensions, hot-exit state).
func CodeServerProfileDir() (string, error) {
	return stateLeaf("code-server", "profile")
}

// OpenAIMCPDir is the ChatGPT connector's root, <state>/openai-mcp.
func OpenAIMCPDir() (string, error) {
	return stateLeaf("openai-mcp")
}

// TailnetDir is the embedded Tailscale (tsnet) state root, <state>/tsnet,
// holding node private keys and WireGuard state.
func TailnetDir() (string, error) {
	return stateLeaf("tsnet")
}

// TailnetTransportPath is the 0600 descriptor file written by local gridd
// advertising its loopback-only authenticated private tailnet transport
// (<state>/tailnet-transport.json).
func TailnetTransportPath() (string, error) {
	return stateLeaf("tailnet-transport.json")
}

// LogsDir holds per-window job logs, <state>/logs/<window>.log.
func LogsDir() (string, error) {
	return stateLeaf("logs")
}

// ContextsDir holds private agent handoff notes, <state>/contexts/<id>.md.
func ContextsDir() (string, error) {
	return stateLeaf(ContextsLeaf)
}

// DesktopDir is the Linux desktop install root, <state>/desktop (macOS
// installs to /Applications and never resolves here).
func DesktopDir() (string, error) {
	return stateLeaf("desktop")
}

// LinearKeyPath is the 0600 fallback file for a legacy Linear personal API key.
// Never written under ~/.config.
func LinearKeyPath() (string, error) {
	return stateLeaf("linear-key")
}

// LinearOAuthPath is the 0600 JSON credential file for Linear OAuth 2.0
// Bearer tokens (written by `grid plan auth login` and refreshed automatically).
func LinearOAuthPath() (string, error) {
	return stateLeaf("linear-oauth.json")
}

// LinearAccountsPath is the 0600 JSON credential store for multiple connected
// Linear organizations, keyed by org slug. Lives in the state home rather than
// ~/.config so secrets never leak into dotfiles repositories (Constitution II).
func LinearAccountsPath() (string, error) {
	return stateLeaf("linear-accounts.json")
}

// HomeSeededPath is the one-time marker written once fresh-install `home`
// workspace seeding has been evaluated.
func HomeSeededPath() (string, error) {
	return stateLeaf("home-seeded")
}

// GridDir is the Grid workspace/tab/layout store root, <state>/grid.
func GridDir() (string, error) {
	return stateLeaf("grid")
}

// MuxDir is the single host gmuxd state root, <state>/mux.
func MuxDir() (string, error) {
	return stateLeaf("mux")
}

// AgentStateDir holds ephemeral agent-hook telemetry sidecars keyed by
// <state>/agent-state/<terminal_id>.json.
func AgentStateDir() (string, error) {
	return stateLeaf("agent-state")
}

// UploadsDir holds user-uploaded attachment files, <state>/uploads.
func UploadsDir() (string, error) {
	return stateLeaf("uploads")
}

// stateLeaf joins the resolved state home with the given path elements.
func stateLeaf(parts ...string) (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{dir}, parts...)...), nil
}

// configRoot is the fixed config parent: $HOME/.config (never $XDG_CONFIG_HOME).
func configRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config"), nil
}

// stateRoot is the XDG state parent: $XDG_STATE_HOME when set, else
// $HOME/.local/state.
func stateRoot() (string, error) {
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state"), nil
}
