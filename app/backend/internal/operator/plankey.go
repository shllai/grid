package operator

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"grid/internal/validate"
)

var (
	planKeyProjectRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	nonPlanWorktreeKeyRe = regexp.MustCompile(`[^a-z0-9-]+`)
	compactedDigestRe    = regexp.MustCompile(`^[a-f0-9]{24}$`)
)

// PlanKey uniquely identifies one Linear plan across organizations and
// projects on a host.
//
// Canonical unambiguous encodings (Org and Project strictly contain [a-z0-9-]
// with no ':', '_', '.', or '/'):
//   - String / YAML / JSON: "<org>:<project>" (e.g. "shllai:960a9fcf1722")
//   - Filesystem / lock token (FileToken): "<org>_<project>"
//   - Wake scope (PlanWakeScope): "plan:<org>:<project>"
//   - Attempt ID (AttemptID): "plan:<org>:<project>:<KEY>"
//   - Worktree / branch name (PlanWorktreeName):
//     "plan-<org>_<project>_<lower(key)>" (or compacted with "__<digest>_" when > 128 bytes)
type PlanKey struct {
	Org     string
	Project string
}

// NewPlanKey validates and normalizes a Linear organization slug and project
// slugId/UUID into a canonical PlanKey.
func NewPlanKey(org, project string) (PlanKey, error) {
	o := strings.ToLower(strings.TrimSpace(org))
	if msg := validate.ValidateOrgSlug(o); msg != "" {
		return PlanKey{}, invalidf("invalid plan org %q: %s", org, msg)
	}
	p := strings.ToLower(strings.TrimSpace(project))
	if !planKeyProjectRe.MatchString(p) {
		return PlanKey{}, invalidf("invalid plan project %q: must be 1-64 lowercase letters, digits, or hyphens starting with a letter or digit", project)
	}
	return PlanKey{Org: o, Project: p}, nil
}

// ParsePlanKey parses a canonical "<org>:<project>" plan key string.
func ParsePlanKey(raw string) (PlanKey, error) {
	s := strings.TrimSpace(raw)
	org, project, ok := strings.Cut(s, ":")
	if !ok || strings.Contains(project, ":") {
		return PlanKey{}, invalidf("invalid plan key %q (want <org>:<project>)", raw)
	}
	return NewPlanKey(org, project)
}

// IsZero reports whether k is the empty non-plan value.
func (k PlanKey) IsZero() bool {
	return k.Org == "" && k.Project == ""
}

// Valid reports whether k is a non-zero, canonically normalized PlanKey.
func (k PlanKey) Valid() bool {
	if k.IsZero() {
		return false
	}
	norm, err := NewPlanKey(k.Org, k.Project)
	return err == nil && norm == k
}

// String returns the canonical "<org>:<project>" form, or "" when invalid.
func (k PlanKey) String() string {
	if !k.Valid() {
		return ""
	}
	return k.Org + ":" + k.Project
}

// FileToken returns the bijective filesystem- and lock-safe encoding
// "<org>_<project>", or "" when invalid. Neither Org nor Project may contain
// '_', so ParsePlanKeyFileToken inverts FileToken without ambiguity.
func (k PlanKey) FileToken() string {
	if !k.Valid() {
		return ""
	}
	return k.Org + "_" + k.Project
}

// ParsePlanKeyFileToken inverts PlanKey.FileToken ("<org>_<project>").
func ParsePlanKeyFileToken(tok string) (PlanKey, error) {
	org, project, ok := strings.Cut(tok, "_")
	if !ok || strings.Contains(project, "_") {
		return PlanKey{}, invalidf("invalid plan key file token %q (want <org>_<project>)", tok)
	}
	pk, err := NewPlanKey(org, project)
	if err != nil {
		return PlanKey{}, err
	}
	if pk.Org != org || pk.Project != project {
		return PlanKey{}, invalidf("non-canonical plan key file token %q", tok)
	}
	return pk, nil
}

// Digest returns a deterministic 24-character lowercase hex SHA-256 prefix of
// k.String(), or "" when invalid.
func (k PlanKey) Digest() string {
	if !k.Valid() {
		return ""
	}
	sum := sha256.Sum256([]byte(k.String()))
	return hex.EncodeToString(sum[:12])
}

// MarshalText implements encoding.TextMarshaler for YAML and JSON encoding.
func (k PlanKey) MarshalText() ([]byte, error) {
	if k.IsZero() {
		return nil, nil
	}
	if !k.Valid() {
		return nil, invalidf("invalid plan key %q:%q", k.Org, k.Project)
	}
	return []byte(k.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler for YAML and JSON decoding.
func (k *PlanKey) UnmarshalText(text []byte) error {
	s := strings.TrimSpace(string(text))
	if s == "" {
		*k = PlanKey{}
		return nil
	}
	pk, err := ParsePlanKey(s)
	if err != nil {
		return err
	}
	*k = pk
	return nil
}

// PlanWakeScope encodes k as a host.wake trigger scope ("plan:<org>:<project>"),
// disjoint from both HostScope and every valid workspace name.
func PlanWakeScope(k PlanKey) string {
	if !k.Valid() {
		return ""
	}
	return "plan:" + k.String()
}

// ParsePlanWakeScope parses a plan-scoped host.wake key ("plan:<org>:<project>").
func ParsePlanWakeScope(raw string) (PlanKey, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(raw), "plan:")
	if !ok {
		return PlanKey{}, false
	}
	pk, err := ParsePlanKey(rest)
	if err != nil || pk.String() != rest {
		return PlanKey{}, false
	}
	return pk, true
}

// PlanWorktreeName derives a deterministic, git-safe, unambiguous worktree and
// branch name for (plan, issueKey) within validate.MaxNameLength (128 bytes).
// Normal keys produce "plan-<org>_<project>_<lower(key)>". Overlong keys
// compact deterministically using a double-underscore "__<digest>_" separator
// that cannot collide with uncompacted names.
func PlanWorktreeName(plan PlanKey, issueKey string) string {
	if !plan.Valid() {
		return ""
	}
	cleanKey := sanitizePlanWorktreeKey(issueKey)
	full := "plan-" + plan.Org + "_" + plan.Project + "_" + cleanKey
	if len(full) <= validate.MaxNameLength {
		return full
	}
	if len(cleanKey) > 64 {
		cleanKey = strings.TrimRight(cleanKey[:64], "-")
		if cleanKey == "" {
			cleanKey = "issue"
		}
	}
	tail := "__" + plan.Digest() + "_" + cleanKey
	budget := validate.MaxNameLength - len("plan-") - len(tail)
	if budget >= 1 {
		prefix := plan.Org
		if len(prefix) > budget {
			prefix = prefix[:budget]
		}
		prefix = strings.TrimRight(prefix, "-")
		if prefix != "" {
			return "plan-" + prefix + tail
		}
	}
	return "plan-p" + tail
}

// ParsePlanWorktreeName inverts an uncompacted PlanWorktreeName
// ("plan-<org>_<project>_<key>") into its PlanKey and uppercased issue key.
func ParsePlanWorktreeName(name string) (plan PlanKey, issueKey string, ok bool) {
	rest, found := strings.CutPrefix(name, "plan-")
	if !found || strings.Contains(rest, "__") {
		return PlanKey{}, "", false
	}
	org, afterOrg, ok1 := strings.Cut(rest, "_")
	project, key, ok2 := strings.Cut(afterOrg, "_")
	if !ok1 || !ok2 || key == "" || strings.Contains(key, "_") {
		return PlanKey{}, "", false
	}
	if sanitizePlanWorktreeKey(key) != key {
		return PlanKey{}, "", false
	}
	pk, err := NewPlanKey(org, project)
	if err != nil || pk.Org != org || pk.Project != project {
		return PlanKey{}, "", false
	}
	return pk, strings.ToUpper(key), true
}

// PlanWorktreeMatches classifies a branch or tab/worktree name relative to plan:
//   - (true, false): name is a canonical plan worktree belonging to plan.
//   - (false, true): name is a canonical plan worktree belonging to a different plan.
//   - (false, false): name is not a canonical plan worktree name.
func PlanWorktreeMatches(name string, plan PlanKey) (belongsToThisPlan, belongsToOtherPlan bool) {
	if pk, _, ok := ParsePlanWorktreeName(name); ok {
		if plan.Valid() && pk == plan {
			return true, false
		}
		return false, true
	}
	if digest, ok := parseCompactedPlanWorktreeDigest(name); ok {
		if plan.Valid() && digest == plan.Digest() {
			return true, false
		}
		return false, true
	}
	return false, false
}

func parseCompactedPlanWorktreeDigest(name string) (string, bool) {
	rest, found := strings.CutPrefix(name, "plan-")
	if !found {
		return "", false
	}
	prefix, after, ok := strings.Cut(rest, "__")
	if !ok || prefix == "" {
		return "", false
	}
	digest, key, ok := strings.Cut(after, "_")
	if !ok || key == "" || strings.Contains(key, "_") || !compactedDigestRe.MatchString(digest) {
		return "", false
	}
	if sanitizePlanWorktreeKey(key) != key {
		return "", false
	}
	return digest, true
}

func sanitizePlanWorktreeKey(s string) string {
	clean := nonPlanWorktreeKeyRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	clean = strings.Trim(clean, "-")
	if clean == "" {
		return "issue"
	}
	return clean
}
