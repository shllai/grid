package planmachine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"grid/internal/hop"
	"grid/internal/linear"
)

// RepoMissingReason is the closed set of repository resolution failures
// returned by ResolveRepoRoot and surfaced on RepoRecoveryView.
type RepoMissingReason string

const (
	RepoMissingHopMissing       RepoMissingReason = "hop_missing"
	RepoMissingHopUnconfigured  RepoMissingReason = "hop_unconfigured"
	RepoMissingUnregistered     RepoMissingReason = "repo_unregistered"
	RepoMissingNotCloned        RepoMissingReason = "repo_not_cloned"
	RepoMissingCloneAuthFailed  RepoMissingReason = "clone_auth_failed"
	RepoMissingCloneFailed      RepoMissingReason = "clone_failed"
	RepoMissingNoRepoConfigured RepoMissingReason = "no_repo_configured"
)

// String returns the wire string of the missing reason.
func (r RepoMissingReason) String() string { return string(r) }

// ParseRepoMissingReason accepts exactly the closed RepoMissingReason wire values.
func ParseRepoMissingReason(raw string) (RepoMissingReason, error) {
	norm := RepoMissingReason(strings.ToLower(strings.TrimSpace(raw)))
	//exhaustive:enforce
	switch norm {
	case RepoMissingHopMissing,
		RepoMissingHopUnconfigured,
		RepoMissingUnregistered,
		RepoMissingNotCloned,
		RepoMissingCloneAuthFailed,
		RepoMissingCloneFailed,
		RepoMissingNoRepoConfigured:
		return norm, nil
	}
	return "", fmt.Errorf("unknown repo missing reason %q", raw)
}

// RepoResolutionError describes why a target repository could not be resolved
// or cloned on the owning host, including actionable remediation guidance.
type RepoResolutionError struct {
	Reason      RepoMissingReason `json:"reason"`
	RepoName    string            `json:"repo,omitempty"`
	Host        string            `json:"host,omitempty"`
	Missing     string            `json:"missing"`
	CanClone    bool              `json:"can_clone"`
	CloneURL    string            `json:"clone_url,omitempty"`
	Remediation string            `json:"remediation,omitempty"`
	Cause       error             `json:"-"`
}

func (e *RepoResolutionError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Missing) != "" {
		if strings.TrimSpace(e.Remediation) != "" {
			return fmt.Sprintf("%s (%s)", e.Missing, e.Remediation)
		}
		return e.Missing
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return string(e.Reason)
}

func (e *RepoResolutionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// RecoveryView converts the error into the API/UI RepoRecoveryView payload.
func (e *RepoResolutionError) RecoveryView() RepoRecoveryView {
	needsURL := e.Reason == RepoMissingUnregistered || e.Reason == RepoMissingNoRepoConfigured
	canCloneByName := e.CanClone && e.RepoName != "" && !needsURL
	return RepoRecoveryView{
		Reason:         e.Reason,
		Repo:           e.RepoName,
		Host:           e.Host,
		Missing:        e.Missing,
		Remediation:    e.Remediation,
		CloneURL:       e.CloneURL,
		CanCloneByName: canCloneByName,
		NeedsURL:       needsURL,
	}
}

// RepoRecoveryView is the structured missing-repo recovery payload attached to
// BlockerCard and PlanIssueView when an issue was escalated for missing repo,
// configuration, checkout, or credentials on its owning host.
type RepoRecoveryView struct {
	Reason         RepoMissingReason `json:"reason"`
	Repo           string            `json:"repo,omitempty"`
	Host           string            `json:"host,omitempty"`
	Missing        string            `json:"missing"`
	Remediation    string            `json:"remediation,omitempty"`
	CloneURL       string            `json:"clone_url,omitempty"`
	CanCloneByName bool              `json:"can_clone_by_name"`
	NeedsURL       bool              `json:"needs_url"`
}

const repoRecoveryLinePrefix = "- **Repo recovery:** `"

// FormatRepoRecoveryComment renders an Escalated Linear comment carrying both
// human-readable details and the deterministic RepoRecoveryView marker so
// GET /api/plans/{id} can surface structured recovery metadata reliably.
func FormatRepoRecoveryComment(err *RepoResolutionError) string {
	if err == nil {
		return linear.EscalatedCommentPrefix + " cannot resolve target repository."
	}
	view := err.RecoveryView()
	var b strings.Builder
	target := view.Repo
	if target == "" {
		target = "(unspecified)"
	}
	hostDesc := view.Host
	if hostDesc == "" {
		hostDesc = "owner host"
	}
	fmt.Fprintf(&b, "%s cannot resolve target repo `%s` on `%s` (`%s`).\n",
		linear.EscalatedCommentPrefix, target, hostDesc, view.Reason)
	if view.Missing != "" {
		fmt.Fprintf(&b, "\n- **Missing:** %s", view.Missing)
	}
	if view.Remediation != "" {
		fmt.Fprintf(&b, "\n- **Remediation:** %s", view.Remediation)
	}
	if raw, merr := json.Marshal(view); merr == nil {
		fmt.Fprintf(&b, "\n%s%s`", repoRecoveryLinePrefix, string(raw))
	}
	return b.String()
}

// ExtractRepoRecovery parses structured RepoRecoveryView metadata from an
// issue's currently active Plan Machine escalation alert comment, if present.
func ExtractRepoRecovery(iss linear.Issue) *RepoRecoveryView {
	kind, active := linear.ActiveAlert(iss.Comments)
	if kind != linear.AlertEscalated || active == nil {
		return nil
	}
	for _, line := range strings.Split(active.Body, "\n") {
		trimmed := strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(trimmed, repoRecoveryLinePrefix)
		if !ok {
			continue
		}
		rawJSON, ok := strings.CutSuffix(rest, "`")
		if !ok {
			continue
		}
		var view RepoRecoveryView
		if err := json.Unmarshal([]byte(rawJSON), &view); err != nil {
			continue
		}
		if _, perr := ParseRepoMissingReason(string(view.Reason)); perr != nil {
			continue
		}
		return &view
	}
	return nil
}

// RepoSources are the places a plan issue's repo can be resolved or cloned from.
type RepoSources struct {
	// ListRepos reads the hop registry.
	ListRepos func(ctx context.Context) (hop.ListResult, error)
	// CloneRepo clones a registered repo by name via `hop clone <name>`.
	CloneRepo func(ctx context.Context, name string) (hop.CloneResult, error)
	// OperatorRoot reads the workspace's @rk_srv_operator_root / operator_root.
	OperatorRoot func(ctx context.Context, server string) (string, error)
	// Host names the owning host for structured diagnostic messages.
	Host string
	// DryRun disables side-effecting auto-clones during dry-run ticks.
	DryRun bool
	// StrictRepoMatch refuses to fall back to OperatorRoot when an explicit
	// repo label or default_repo is set and OperatorRoot's basename differs.
	StrictRepoMatch bool
	// Stat overrides os.Stat for testing absolute path verification.
	Stat func(string) (os.FileInfo, error)
}

func (s RepoSources) statFn() func(string) (os.FileInfo, error) {
	if s.Stat != nil {
		return s.Stat
	}
	return os.Stat
}

var (
	httpUserinfoPattern = regexp.MustCompile(`(?i)\b(https?://)([^/\s@]+)@`)
	sshPassPattern      = regexp.MustCompile(`(?i)\b(ssh://)([^/\s:@]+:[^/\s@]+)@`)
)

// RedactRepoCredentials strips embedded URL userinfo credentials
// (https://user:token@host, http://token@host, ssh://user:pass@host) from URLs
// and error strings so secrets never leak into Linear comments or HTTP errors.
func RedactRepoCredentials(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") && !strings.ContainsAny(raw, " \t\r\n") {
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			scheme := strings.ToLower(u.Scheme)
			_, hasPass := u.User.Password()
			if scheme == "http" || scheme == "https" || hasPass {
				u.User = url.User("redacted")
				return u.String()
			}
		}
	}
	out := httpUserinfoPattern.ReplaceAllString(raw, "${1}redacted@")
	out = sshPassPattern.ReplaceAllString(out, "${1}redacted@")
	return out
}

// IsCloneAuthError reports whether err indicates missing SSH/HTTPS git
// credentials rather than a generic network/remote failure.
func IsCloneAuthError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, needle := range []string{
		"permission denied",
		"publickey",
		"could not read username",
		"authentication failed",
		"401",
		"403",
		"host key verification failed",
		"access denied",
		"invalid username or password",
		"terminal prompts disabled",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// ResolveRepoRoot maps a Linear `repo:<name>` label (or project default_repo)
// through `internal/hop` (Constitution III — zero duplicate repo path config),
// auto-cloning registered uncloned repos via `hop clone <name>` when CloneRepo
// is wired, or returning a structured *RepoResolutionError explaining what
// binary, config, registration, or credentials are missing on the owning host.
func ResolveRepoRoot(ctx context.Context, src RepoSources, server, repoLabel, defaultRepo string) (string, error) {
	want := strings.TrimSpace(repoLabel)
	if want == "" {
		want = strings.TrimSpace(defaultRepo)
	}
	hostLabel := strings.TrimSpace(src.Host)
	if hostLabel == "" {
		hostLabel = strings.TrimSpace(server)
	}
	if hostLabel == "" {
		hostLabel = "owner host"
	}

	readFallbackRoot := func() string {
		if src.OperatorRoot == nil {
			return ""
		}
		root, err := src.OperatorRoot(ctx, server)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(root)
	}
	fallbackMatches := func(root string) bool {
		if root == "" {
			return false
		}
		if !src.StrictRepoMatch || want == "" {
			return true
		}
		return strings.EqualFold(filepath.Base(root), want)
	}
	stat := src.statFn()

	if want != "" {
		if filepath.IsAbs(want) {
			info, err := stat(want)
			if err != nil || !info.IsDir() {
				return "", &RepoResolutionError{
					Reason:      RepoMissingNotCloned,
					RepoName:    want,
					Host:        hostLabel,
					Missing:     fmt.Sprintf("repository path %q does not exist on %s", want, hostLabel),
					Remediation: fmt.Sprintf("Clone or restore %s on %s, or switch to a registered hop repo.", want, hostLabel),
					Cause:       err,
				}
			}
			return want, nil
		}

		if src.ListRepos != nil {
			res, err := src.ListRepos(ctx)
			if err != nil {
				if root := readFallbackRoot(); fallbackMatches(root) {
					return root, nil
				}
				return "", &RepoResolutionError{
					Reason:      RepoMissingHopMissing,
					RepoName:    want,
					Host:        hostLabel,
					Missing:     fmt.Sprintf("hop registry lookup failed on %s: %v", hostLabel, err),
					Remediation: fmt.Sprintf("Install `hop` and configure ~/.config/hop/hop.yaml on %s, then retry.", hostLabel),
					Cause:       err,
				}
			}

			//exhaustive:enforce
			switch res.Status {
			case hop.StatusReady:
				for _, r := range res.Repos {
					if !strings.EqualFold(r.Name, want) {
						continue
					}
					if r.Cloned && r.Path != "" {
						return r.Path, nil
					}
					if src.CloneRepo != nil {
						safeURL := RedactRepoCredentials(r.URL)
						if src.DryRun {
							return "", &RepoResolutionError{
								Reason:      RepoMissingNotCloned,
								RepoName:    r.Name,
								Host:        hostLabel,
								Missing:     fmt.Sprintf("repo %q is registered in hop on %s but not cloned locally", r.Name, hostLabel),
								CanClone:    true,
								CloneURL:    safeURL,
								Remediation: fmt.Sprintf("Run `hop clone %s` on %s or use Clone & Retry.", r.Name, hostLabel),
							}
						}
						cloned, cerr := src.CloneRepo(ctx, r.Name)
						if cerr == nil {
							if path := strings.TrimSpace(cloned.Repo.Path); path != "" {
								return path, nil
							}
							if r.Path != "" {
								return r.Path, nil
							}
							cerr = errors.New("hop clone returned empty repository path")
						}
						safeErr := RedactRepoCredentials(cerr.Error())
						if IsCloneAuthError(cerr) {
							return "", &RepoResolutionError{
								Reason:      RepoMissingCloneAuthFailed,
								RepoName:    r.Name,
								Host:        hostLabel,
								Missing:     fmt.Sprintf("git SSH/HTTPS credentials failed cloning %q on %s: %s", r.Name, hostLabel, safeErr),
								CanClone:    true,
								CloneURL:    safeURL,
								Remediation: fmt.Sprintf("Configure git SSH keys or HTTPS credentials on %s, then run Clone & Retry.", hostLabel),
								Cause:       errors.New(safeErr),
							}
						}
						return "", &RepoResolutionError{
							Reason:      RepoMissingCloneFailed,
							RepoName:    r.Name,
							Host:        hostLabel,
							Missing:     fmt.Sprintf("hop clone %s failed on %s: %s", r.Name, hostLabel, safeErr),
							CanClone:    true,
							CloneURL:    safeURL,
							Remediation: fmt.Sprintf("Check the remote URL and network access on %s, then run Clone & Retry.", hostLabel),
							Cause:       errors.New(safeErr),
						}
					}
					if r.Path != "" {
						if info, serr := stat(r.Path); serr == nil && info.IsDir() {
							return r.Path, nil
						}
					}
					return "", &RepoResolutionError{
						Reason:      RepoMissingNotCloned,
						RepoName:    r.Name,
						Host:        hostLabel,
						Missing:     fmt.Sprintf("repo %q is registered in hop on %s but not cloned locally", r.Name, hostLabel),
						CanClone:    true,
						CloneURL:    RedactRepoCredentials(r.URL),
						Remediation: fmt.Sprintf("Clone %q on %s via `hop clone %s` or Clone & Retry.", r.Name, hostLabel, r.Name),
					}
				}
				if root := readFallbackRoot(); fallbackMatches(root) {
					return root, nil
				}
				return "", &RepoResolutionError{
					Reason:      RepoMissingUnregistered,
					RepoName:    want,
					Host:        hostLabel,
					Missing:     fmt.Sprintf("repo %q is not registered in hop on %s", want, hostLabel),
					CanClone:    true,
					Remediation: fmt.Sprintf("Provide a git URL in Clone & Retry (or run `hop clone <url>` / `hop add <dir>` on %s).", hostLabel),
				}
			case hop.StatusMissing:
				if root := readFallbackRoot(); fallbackMatches(root) {
					return root, nil
				}
				return "", &RepoResolutionError{
					Reason:      RepoMissingHopMissing,
					RepoName:    want,
					Host:        hostLabel,
					Missing:     fmt.Sprintf("`hop` binary is not installed on %s (cannot resolve repo %q)", hostLabel, want),
					CanClone:    false,
					Remediation: fmt.Sprintf("Install `hop` and configure ~/.config/hop/hop.yaml on %s, then retry.", hostLabel),
				}
			case hop.StatusUnconfigured:
				if root := readFallbackRoot(); fallbackMatches(root) {
					return root, nil
				}
				return "", &RepoResolutionError{
					Reason:      RepoMissingHopUnconfigured,
					RepoName:    want,
					Host:        hostLabel,
					Missing:     fmt.Sprintf("hop is not configured (~/.config/hop/hop.yaml missing or empty) on %s (cannot resolve repo %q)", hostLabel, want),
					CanClone:    false,
					Remediation: fmt.Sprintf("Configure hop (`hop add <dir>` or `hop clone <url>`) on %s, then retry.", hostLabel),
				}
			}
		}
	}

	if root := readFallbackRoot(); root != "" {
		return root, nil
	}
	if want != "" {
		return "", &RepoResolutionError{
			Reason:      RepoMissingUnregistered,
			RepoName:    want,
			Host:        hostLabel,
			Missing:     fmt.Sprintf("repo %q not found in hop registry and host %s has no operator root", want, hostLabel),
			CanClone:    true,
			Remediation: fmt.Sprintf("Provide a git URL in Clone & Retry on %s.", hostLabel),
		}
	}
	return "", &RepoResolutionError{
		Reason:      RepoMissingNoRepoConfigured,
		Host:        hostLabel,
		Missing:     fmt.Sprintf("no `repo:<name>` label on issue, no `default_repo` in ## Policy, and no operator root on %s", hostLabel),
		CanClone:    false,
		Remediation: fmt.Sprintf("Add a `repo:<name>` label, set `default_repo` in ## Policy, or clone a repo URL on %s.", hostLabel),
	}
}
