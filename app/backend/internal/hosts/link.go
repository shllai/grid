package hosts

import (
	"fmt"
	"strings"
)

// LinkFailureCode is the closed set of peer link failure classifications that
// indicate local setup succeeded while the peer could not be reached or denied
// access.
type LinkFailureCode string

const (
	LinkFailureNone            LinkFailureCode = ""
	LinkFailurePeerUnreachable LinkFailureCode = "peer_unreachable"
	LinkFailurePeerForbidden   LinkFailureCode = "peer_forbidden"
)

// ParseLinkFailureCode parses a raw string into the closed LinkFailureCode set.
func ParseLinkFailureCode(s string) (LinkFailureCode, error) {
	switch LinkFailureCode(s) {
	case LinkFailureNone:
		return LinkFailureNone, nil
	case LinkFailurePeerUnreachable:
		return LinkFailurePeerUnreachable, nil
	case LinkFailurePeerForbidden:
		return LinkFailurePeerForbidden, nil
	default:
		return LinkFailureNone, fmt.Errorf("invalid link failure code %q", s)
	}
}

// FormatFallbackAddCommand builds the `grid hosts add <url>` command to run on
// the source machine when this target host could not call back automatically.
func FormatFallbackAddCommand(selfURL string) string {
	u := strings.TrimSpace(selfURL)
	if u == "" {
		return ""
	}
	return fmt.Sprintf("grid hosts add %s", u)
}
