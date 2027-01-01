package autostart

import (
	"grid/internal/gridpages"
)

const (
	griddExitFailure = 1
	// GriddExitStoreUnusable (sysexits EX_CONFIG) is gridd's exit status when
	// state.db can never open with this build, so restarting cannot help. The
	// systemd unit lists it in RestartPreventExitStatus.
	GriddExitStoreUnusable = 78

	launchdPID = 1
)

// GriddExitCode maps a server startup or runtime error to gridd's exit status.
//
// launchd's KeepAlive can only tell zero from nonzero, so an unusable store
// exits 0 there or launchd would restart gridd forever. A parent PID of 1 on
// macOS means launchd is the only reader of the status: anyone running gridd
// from a shell or script still gets GriddExitStoreUnusable. DiagnoseHost
// reports the failure from state.db itself, not from this status.
func GriddExitCode(err error, goos string, parentPID int) int {
	switch {
	case err == nil:
		return 0
	case !gridpages.IsUnusableStoreError(err):
		return griddExitFailure
	case goos == "darwin" && parentPID == launchdPID:
		return 0
	default:
		return GriddExitStoreUnusable
	}
}
