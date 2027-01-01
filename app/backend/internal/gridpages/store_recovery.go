package gridpages

import (
	"errors"
	"fmt"

	"grid/internal/buildid"
)

// DescribeUnusableStore explains an error that IsUnusableStoreError accepts and
// how to recover from it. stopCmd and startCmd are the server commands that fit
// the install. Recovery keeps the file: moving it aside is the user's decision
// and never automatic.
func DescribeUnusableStore(err error, dbPath, stopCmd, startCmd string) (problem, recovery string) {
	moveAside := fmt.Sprintf("stop the server with `%s`, move %s (and state.db-wal and state.db-shm, if present) together to a backup folder, then run `%s`; Grid starts with an empty workspace",
		stopCmd, dbPath, startCmd)

	var schema *IncompatibleSchemaError
	if !errors.As(err, &schema) {
		return fmt.Sprintf("the saved workspace is damaged (%v)", err),
			"to keep the damaged file and start again, " + moveAside
	}
	if schema.StoredVersion > schema.SupportedVersion {
		return fmt.Sprintf("the saved workspace was written by a newer Grid (store schema v%d; this version supports v%d)", schema.StoredVersion, schema.SupportedVersion),
			fmt.Sprintf("upgrade Grid with `%s update`, then run `%s`", buildid.Current().BinaryName, startCmd)
	}
	origin := fmt.Sprintf("is from an older, incompatible Grid (store schema v%d", schema.StoredVersion)
	if schema.StoredVersion <= 0 {
		origin = "is not in a format this Grid recognizes (no store schema version"
	}
	return fmt.Sprintf("the saved workspace %s; this version needs v%d)", origin, schema.SupportedVersion),
		"the old workspace cannot be migrated. To keep it as a backup and start again, " + moveAside
}
