package buildid

import "testing"

func TestCurrentStandaloneGridProfile(t *testing.T) {
	p := Current()
	checks := []struct {
		name string
		got  string
		want string
	}{
		{"BinaryName", p.BinaryName, "grid"},
		{"HomeName", p.HomeName, "grid"},
		{"Repo", p.Repo, "shllai/grid"},
		{"DaemonSocket", p.DaemonSocket, "grid-daemon"},
		{"DaemonSession", p.DaemonSession, "grid-daemon"},
		{"DaemonCacheDir", p.DaemonCacheDir, "grid"},
		{"LaunchdLabel", p.LaunchdLabel, "ai.shll.grid.daemon"},
		{"LaunchdStartLabel", p.LaunchdStartLabel, "ai.shll.grid.daemon-start"},
		{"SystemdUnitName", p.SystemdUnitName, "grid-daemon.service"},
		{"TailnetHostnamePrefix", p.TailnetHostnamePrefix, "grid-"},
		{"TailnetFallbackHost", p.TailnetFallbackHost, "grid-host"},
		{"DesktopProductName", p.DesktopProductName, "Grid"},
		{"DesktopAppBundleName", p.DesktopAppBundleName, "Grid.app"},
		{"DesktopBundleID", p.DesktopBundleID, "ai.shll.grid"},
		{"DesktopAssetPrefix", p.DesktopAssetPrefix, "grid-desktop-"},
		{"DesktopLinuxEntryName", p.DesktopLinuxEntryName, "grid-desktop.desktop"},
		{"DesktopLinuxBinName", p.DesktopLinuxBinName, "grid-desktop"},
		{"DesktopLinuxIconName", p.DesktopLinuxIconName, "grid-desktop"},
		{"TarballPrefix", p.TarballPrefix, "grid-"},
	}
	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
