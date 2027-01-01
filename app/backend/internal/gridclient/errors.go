package gridclient

import (
	"fmt"
	"strings"
)

// ErrorKind classifies client/server errors for CLI exit code and JSON envelope mapping.
type ErrorKind string

const (
	ErrKindUsage            ErrorKind = "usage"
	ErrKindValidation       ErrorKind = "validation"
	ErrKindPrecondition     ErrorKind = "precondition"
	ErrKindSubprocess       ErrorKind = "subprocess"
	ErrKindUnreachable      ErrorKind = "unreachable"
	ErrKindTimeout          ErrorKind = "timeout"
	ErrKindAmbiguousTimeout ErrorKind = "ambiguous_timeout"
	ErrKindUnauthorized     ErrorKind = "unauthorized"
	ErrKindIncompatible     ErrorKind = "incompatible"
	ErrKindIdentityMismatch ErrorKind = "identity_mismatch"
	ErrKindStaleTarget      ErrorKind = "stale_target"
	ErrKindNotFound         ErrorKind = "not_found"
	ErrKindConflict         ErrorKind = "conflict"
	ErrKindOperational      ErrorKind = "operational"
)

// String returns the canonical wire string.
func (k ErrorKind) String() string {
	//exhaustive:enforce
	switch k {
	case ErrKindUsage:
		return "usage"
	case ErrKindValidation:
		return "validation"
	case ErrKindPrecondition:
		return "precondition"
	case ErrKindSubprocess:
		return "subprocess"
	case ErrKindUnreachable:
		return "unreachable"
	case ErrKindTimeout:
		return "timeout"
	case ErrKindAmbiguousTimeout:
		return "ambiguous_timeout"
	case ErrKindUnauthorized:
		return "unauthorized"
	case ErrKindIncompatible:
		return "incompatible"
	case ErrKindIdentityMismatch:
		return "identity_mismatch"
	case ErrKindStaleTarget:
		return "stale_target"
	case ErrKindNotFound:
		return "not_found"
	case ErrKindConflict:
		return "conflict"
	case ErrKindOperational:
		return "operational"
	}
	return string(k)
}

// ParseErrorKind parses a canonical ErrorKind string.
func ParseErrorKind(raw string) (ErrorKind, error) {
	switch ErrorKind(raw) {
	case ErrKindUsage:
		return ErrKindUsage, nil
	case ErrKindValidation:
		return ErrKindValidation, nil
	case ErrKindPrecondition:
		return ErrKindPrecondition, nil
	case ErrKindSubprocess:
		return ErrKindSubprocess, nil
	case ErrKindUnreachable:
		return ErrKindUnreachable, nil
	case ErrKindTimeout:
		return ErrKindTimeout, nil
	case ErrKindAmbiguousTimeout:
		return ErrKindAmbiguousTimeout, nil
	case ErrKindUnauthorized:
		return ErrKindUnauthorized, nil
	case ErrKindIncompatible:
		return ErrKindIncompatible, nil
	case ErrKindIdentityMismatch:
		return ErrKindIdentityMismatch, nil
	case ErrKindStaleTarget:
		return ErrKindStaleTarget, nil
	case ErrKindNotFound:
		return ErrKindNotFound, nil
	case ErrKindConflict:
		return ErrKindConflict, nil
	case ErrKindOperational:
		return ErrKindOperational, nil
	default:
		return "", fmt.Errorf("invalid error kind %q", raw)
	}
}

// ClientError carries host selection provenance, failure class, and an
// actionable remedy so every CLI failure identifies the selected host.
type ClientError struct {
	Kind       ErrorKind
	Target     Target
	StatusCode int
	ServerCode string
	Message    string
	Remedy     string
	Cause      error
}

func (e *ClientError) Error() string {
	var b strings.Builder
	b.WriteString(e.Message)
	if e.Target.Origin != "" || e.Target.Name != "" {
		fmt.Fprintf(&b, " [host: %s, via %s]", e.Target.DisplayHost(), e.Target.SourceLabel())
	}
	if e.Remedy != "" {
		fmt.Fprintf(&b, " — %s", e.Remedy)
	}
	return b.String()
}

func (e *ClientError) Unwrap() error {
	return e.Cause
}

// CLIExitCode maps ClientError onto stable Grid CLI exit codes (0/1/2/3).
func (e *ClientError) CLIExitCode() int {
	//exhaustive:enforce
	switch e.Kind {
	case ErrKindUsage, ErrKindValidation:
		return 2
	case ErrKindSubprocess:
		return 3
	case ErrKindPrecondition,
		ErrKindUnreachable,
		ErrKindTimeout,
		ErrKindAmbiguousTimeout,
		ErrKindUnauthorized,
		ErrKindIncompatible,
		ErrKindIdentityMismatch,
		ErrKindStaleTarget,
		ErrKindNotFound,
		ErrKindConflict,
		ErrKindOperational:
		return 1
	}
	return 1
}

func unreachableRemedy(t Target) string {
	//exhaustive:enforce
	switch t.Source {
	case TargetSourceDefault:
		if t.Name != "" {
			return fmt.Sprintf("check reachability with 'grid hosts check %s', override with '--host <other>', or clear default with 'grid hosts default --clear'", t.Name)
		}
		return "override with '--host <other>' or clear default with 'grid hosts default --clear'"
	case TargetSourceFlag:
		if t.Name != "" {
			return fmt.Sprintf("check reachability with 'grid hosts check %s' or verify gridd/grid serve is running on %s", t.Name, t.Origin)
		}
		return fmt.Sprintf("verify gridd/grid serve is running at %s", t.Origin)
	case TargetSourceLocal:
		return "start the local server with 'grid daemon start' or check 'grid daemon status'"
	}
	return ""
}
