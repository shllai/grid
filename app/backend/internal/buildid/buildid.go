// Package buildid owns Grid's single standalone runtime identity values
// (binary name, app home, daemon socket, autostart labels, Tailscale prefix,
// and desktop bundle metadata).
package buildid

// Profile holds every runtime identity value for Grid.
type Profile struct {
	BinaryName            string
	HomeName              string
	Repo                  string
	DaemonSocket          string
	DaemonSession         string
	DaemonCacheDir        string
	LaunchdLabel          string
	LaunchdStartLabel     string
	LaunchdServerLabel    string
	LaunchdMuxLabel       string
	SystemdUnitName       string
	SystemdServerUnitName string
	SystemdMuxUnit        string
	TailnetHostnamePrefix string
	TailnetFallbackHost   string
	DesktopProductName    string
	DesktopAppBundleName  string
	DesktopBundleID       string
	DesktopAssetPrefix    string
	DesktopLinuxEntryName string
	DesktopLinuxBinName   string
	DesktopLinuxIconName  string
	TarballPrefix         string
}

var gridProfile = Profile{
	BinaryName:            "grid",
	HomeName:              "grid",
	Repo:                  "shllai/grid",
	DaemonSocket:          "grid-daemon",
	DaemonSession:         "grid-daemon",
	DaemonCacheDir:        "grid",
	LaunchdLabel:          "ai.shll.grid.daemon",
	LaunchdStartLabel:     "ai.shll.grid.daemon-start",
	LaunchdServerLabel:    "ai.shll.grid.gridd",
	LaunchdMuxLabel:       "ai.shll.grid.mux",
	SystemdUnitName:       "grid-daemon.service",
	SystemdServerUnitName: "gridd.service",
	SystemdMuxUnit:        "grid-mux.service",
	TailnetHostnamePrefix: "grid-",
	TailnetFallbackHost:   "grid-host",
	DesktopProductName:    "Grid",
	DesktopAppBundleName:  "Grid.app",
	DesktopBundleID:       "ai.shll.grid",
	DesktopAssetPrefix:    "grid-desktop-",
	DesktopLinuxEntryName: "grid-desktop.desktop",
	DesktopLinuxBinName:   "grid-desktop",
	DesktopLinuxIconName:  "grid-desktop",
	TarballPrefix:         "grid-",
}

// Current returns Grid's standalone runtime identity profile.
func Current() Profile {
	return gridProfile
}
