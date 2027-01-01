package planmachine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"grid/internal/linear"
)

// PreflightStatus is the closed severity/outcome of a launch preflight check.
type PreflightStatus string

const (
	PreflightOK      PreflightStatus = "ok"
	PreflightWarning PreflightStatus = "warning"
	PreflightError   PreflightStatus = "error"
)

// ParsePreflightStatus parses a wire PreflightStatus value.
func ParsePreflightStatus(raw string) (PreflightStatus, error) {
	switch s := PreflightStatus(strings.ToLower(strings.TrimSpace(raw))); s {
	case PreflightOK, PreflightWarning, PreflightError:
		return s, nil
	default:
		return "", fmt.Errorf("invalid preflight status %q (valid: ok, warning, error)", raw)
	}
}

// WorktreeInitSource identifies where WORKTREE_INIT_SCRIPT was resolved from.
type WorktreeInitSource string

const (
	WorktreeInitNone      WorktreeInitSource = "none"
	WorktreeInitRepoEnvrc WorktreeInitSource = "repo_envrc"
	WorktreeInitHostEnv   WorktreeInitSource = "host_env"
)

// ParseWorktreeInitSource parses a wire WorktreeInitSource value.
func ParseWorktreeInitSource(raw string) (WorktreeInitSource, error) {
	switch s := WorktreeInitSource(strings.ToLower(strings.TrimSpace(raw))); s {
	case WorktreeInitNone, WorktreeInitRepoEnvrc, WorktreeInitHostEnv:
		return s, nil
	default:
		return "", fmt.Errorf("invalid worktree_init_source %q (valid: none, repo_envrc, host_env)", raw)
	}
}

// PreflightCheck is a single diagnostic emitted by EvaluateLaunchPreflight.
type PreflightCheck struct {
	Code        string          `json:"code"`
	Severity    PreflightStatus `json:"severity"`
	Message     string          `json:"message"`
	Remediation string          `json:"remediation,omitempty"`
}

// PlanLaunchPreflightView captures the resolved launch contract and mismatch
// checks for one plan issue before worktree creation/dispatch.
type PlanLaunchPreflightView struct {
	Status              PreflightStatus    `json:"status"`
	Code                string             `json:"code,omitempty"`
	Message             string             `json:"message,omitempty"`
	Remediation         string             `json:"remediation,omitempty"`
	RepoName            string             `json:"repo_name,omitempty"`
	RepoPath            string             `json:"repo_path,omitempty"`
	RepoResolved        bool               `json:"repo_resolved"`
	RepoRecovery        *RepoRecoveryView  `json:"repo_recovery,omitempty"`
	BaseBranch          string             `json:"base_branch,omitempty"`
	BaseSource          string             `json:"base_source,omitempty"`
	ExecutionMode       string             `json:"execution_mode,omitempty"`
	ExecutionModeSource string             `json:"execution_mode_source,omitempty"`
	HasFab              bool               `json:"has_fab"`
	WorktreeInitScript  string             `json:"worktree_init_script,omitempty"`
	WorktreeInitSource  WorktreeInitSource `json:"worktree_init_source"`
	HostEnvSanitized    bool               `json:"host_env_sanitized,omitempty"`
	Checks              []PreflightCheck   `json:"checks,omitempty"`
}

var (
	envrcAssignRe = regexp.MustCompile(`^(?:export\s+)?WORKTREE_INIT_SCRIPT=(.*)$`)
	envrcUnsetRe  = regexp.MustCompile(`^unset\s+WORKTREE_INIT_SCRIPT(?:\s|$|#)`)
)

// EvaluateLaunchPreflight resolves repo, base branch, execution mode, fab/
// directory presence, and WORKTREE_INIT_SCRIPT (statically from <repo>/.envrc
// and inherited daemon env, with zero shell execution per Constitution I) and
// detects Fab-vs-non-Fab mismatches (SHL-134).
func EvaluateLaunchPreflight(ctx context.Context, g *linear.PlanGraph, iss linear.Issue, env Env) PlanLaunchPreflightView {
	return evaluateLaunchPreflight(ctx, g, iss, env, "", false)
}

func evaluateLaunchPreflight(ctx context.Context, g *linear.PlanGraph, iss linear.Issue, env Env, preResolvedRepo string, hasPreResolvedRepo bool) PlanLaunchPreflightView {
	var policy linear.ProjectPolicy
	if g != nil {
		policy = g.Project.Policy
	}
	effMode, modeSource := linear.ResolveExecutionMode(iss, policy)
	modeLabel := string(effMode)
	if modeLabel == "" {
		modeLabel = "unset"
	}
	repoLabel := cmp.Or(strings.TrimSpace(iss.Repo), strings.TrimSpace(policy.DefaultRepo))

	view := PlanLaunchPreflightView{
		Status:              PreflightOK,
		RepoName:            repoLabel,
		ExecutionMode:       modeLabel,
		ExecutionModeSource: string(modeSource),
		WorktreeInitSource:  WorktreeInitNone,
		Checks:              []PreflightCheck{},
	}

	addCheck := func(chk PreflightCheck) {
		view.Checks = append(view.Checks, chk)
		//exhaustive:enforce
		switch chk.Severity {
		case PreflightOK:
			// Informational pass check; does not worsen overall status.
		case PreflightWarning:
			if view.Status == PreflightOK {
				view.Status = PreflightWarning
				view.Code = chk.Code
				view.Message = chk.Message
				view.Remediation = chk.Remediation
			}
		case PreflightError:
			if view.Status != PreflightError {
				view.Status = PreflightError
				view.Code = chk.Code
				view.Message = chk.Message
				view.Remediation = chk.Remediation
			}
		}
	}

	if effMode == "" {
		addCheck(PreflightCheck{
			Code:        "mode_unset",
			Severity:    PreflightError,
			Message:     fmt.Sprintf("Issue %s has no resolved execution mode.", iss.Identifier),
			Remediation: "Set an exec:<mode> label on the issue (fab, code, agent, operator, or human) or set default_mode in ## Policy.",
		})
	}

	if hasPreResolvedRepo {
		if strings.TrimSpace(preResolvedRepo) != "" {
			view.RepoPath = strings.TrimSpace(preResolvedRepo)
			view.RepoResolved = true
		}
	} else if env.ResolveRepo != nil {
		rPath, rErr := env.ResolveRepo(ctx, iss.Repo, policy.DefaultRepo)
		if rErr != nil || strings.TrimSpace(rPath) == "" {
			var repoErr *RepoResolutionError
			if errors.As(rErr, &repoErr) {
				rv := repoErr.RecoveryView()
				view.RepoName = cmp.Or(repoErr.RepoName, repoLabel)
				view.RepoRecovery = &rv
				addCheck(PreflightCheck{
					Code:        "repo_unresolved",
					Severity:    PreflightError,
					Message:     fmt.Sprintf("Cannot resolve repo %q (%s).", cmp.Or(repoErr.RepoName, repoLabel), repoErr.Reason),
					Remediation: cmp.Or(repoErr.Remediation, "Register the repository with hop, clone it into operator_root, or update the repo: label."),
				})
			} else {
				addCheck(PreflightCheck{
					Code:        "repo_unresolved",
					Severity:    PreflightError,
					Message:     fmt.Sprintf("Cannot resolve repo %q: %v", repoLabel, rErr),
					Remediation: "Ensure the target repository is cloned and registered on the owning host.",
				})
			}
		} else {
			view.RepoPath = strings.TrimSpace(rPath)
			view.RepoResolved = true
		}
	}

	if policy.BaseBranch != "" {
		view.BaseBranch = strings.TrimSpace(policy.BaseBranch)
		view.BaseSource = "policy"
	} else if view.RepoResolved {
		defBranch := ""
		if env.DefaultBranch != nil {
			defBranch = strings.TrimSpace(env.DefaultBranch(ctx, view.RepoPath))
		}
		if defBranch == "" {
			defBranch = resolveRepoDefaultBranch(ctx, view.RepoPath)
		}
		if defBranch != "" {
			view.BaseBranch = defBranch
			view.BaseSource = "repo_default"
		}
	}

	if view.RepoResolved {
		if env.HasFab != nil {
			view.HasFab = env.HasFab(view.RepoPath)
		} else {
			view.HasFab = dirExists(filepath.Join(view.RepoPath, "fab"))
		}

		// Inspect WORKTREE_INIT_SCRIPT statically from <repo>/.envrc first,
		// falling back to inherited daemon environment (never executing shell).
		if repoInit, ok := ResolveRepoWorktreeInitScript(view.RepoPath); ok && repoInit != "" {
			view.WorktreeInitScript = repoInit
			view.WorktreeInitSource = WorktreeInitRepoEnvrc
		} else {
			lookup := env.LookupEnv
			if lookup == nil {
				lookup = os.LookupEnv
			}
			if hostInit, ok := lookup("WORKTREE_INIT_SCRIPT"); ok && strings.TrimSpace(hostInit) != "" {
				view.WorktreeInitScript = strings.TrimSpace(hostInit)
				view.WorktreeInitSource = WorktreeInitHostEnv
			}
		}
	}

	// Explicit fab mode on a repo without fab/ must fail preflight cleanly
	// before creating any worktree (legacy KindBuild without exec: label
	// downgrades to code when non-Fab, matching Tick's compatibility rule).
	effectiveForDispatch := effMode
	if effMode == linear.ExecutionModeFab && view.RepoResolved && !view.HasFab {
		if iss.ExecutionMode == linear.ExecutionModeFab || modeSource == linear.ExecutionModeSourcePlanDefault {
			addCheck(PreflightCheck{
				Code:        "fab_dir_missing_for_fab_mode",
				Severity:    PreflightError,
				Message:     fmt.Sprintf("Issue %s is configured for fab execution mode, but repo %s has no fab/ directory.", iss.Identifier, view.RepoPath),
				Remediation: "Switch the issue execution mode to code or initialize fab/ in the repository.",
			})
		} else {
			effectiveForDispatch = linear.ExecutionModeCode
			view.ExecutionMode = string(linear.ExecutionModeCode)
			addCheck(PreflightCheck{
				Code:     "non_fab_repo_code_mode",
				Severity: PreflightOK,
				Message:  fmt.Sprintf("Repo %s has no fab/ directory; dispatching in plain code mode.", view.RepoPath),
			})
		}
	}

	if linear.IsAutoDispatchedMode(effectiveForDispatch) && view.RepoResolved && !view.HasFab {
		if ScriptInvokesFab(view.WorktreeInitScript) {
			//exhaustive:enforce
			switch view.WorktreeInitSource {
			case WorktreeInitRepoEnvrc:
				addCheck(PreflightCheck{
					Code:        "worktree_init_fab_mismatch",
					Severity:    PreflightError,
					Message:     fmt.Sprintf("Repo %s .envrc sets WORKTREE_INIT_SCRIPT=%q (invokes fab), but repo has no fab/ directory.", view.RepoPath, view.WorktreeInitScript),
					Remediation: "Remove or update WORKTREE_INIT_SCRIPT in <repo>/.envrc, or initialize fab/ in the repository.",
				})
			case WorktreeInitHostEnv:
				view.HostEnvSanitized = true
				addCheck(PreflightCheck{
					Code:        "host_env_worktree_init_leaked",
					Severity:    PreflightWarning,
					Message:     fmt.Sprintf("Daemon environment carries WORKTREE_INIT_SCRIPT=%q invoking fab for non-Fab repo %s; spawn will strip it automatically.", view.WorktreeInitScript, view.RepoPath),
					Remediation: "Unset WORKTREE_INIT_SCRIPT in the daemon environment if not needed globally.",
				})
			case WorktreeInitNone:
				// No script configured.
			}
		}
	}

	if effectiveForDispatch == linear.ExecutionModeFab && view.RepoResolved && view.HasFab && view.WorktreeInitSource == WorktreeInitNone {
		addCheck(PreflightCheck{
			Code:        "fab_mode_without_init",
			Severity:    PreflightWarning,
			Message:     "Repo uses fab mode with no WORKTREE_INIT_SCRIPT configured in .envrc or host env.",
			Remediation: "Configure WORKTREE_INIT_SCRIPT=\"fab sync\" in .envrc if new worktrees require fab initialization.",
		})
	}

	return view
}

// ResolveRepoWorktreeInitScript statically parses <repoPath>/.envrc for
// WORKTREE_INIT_SCRIPT without executing any shell code (Constitution I).
func ResolveRepoWorktreeInitScript(repoPath string) (string, bool) {
	trimmed := strings.TrimSpace(repoPath)
	if trimmed == "" {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(trimmed, ".envrc"))
	if err != nil {
		return "", false
	}
	return ParseWorktreeInitScriptFromEnvrc(string(raw))
}

// ParseWorktreeInitScriptFromEnvrc statically extracts WORKTREE_INIT_SCRIPT
// assignments from .envrc text without shell evaluation.
func ParseWorktreeInitScriptFromEnvrc(content string) (string, bool) {
	var (
		script string
		found  bool
	)
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if envrcUnsetRe.MatchString(line) {
			script = ""
			found = false
			continue
		}
		m := envrcAssignRe.FindStringSubmatch(line)
		if len(m) != 2 {
			continue
		}
		val := parseEnvrcValue(m[1])
		if val == "" {
			script = ""
			found = false
			continue
		}
		script = val
		found = true
	}
	return script, found
}

func parseEnvrcValue(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	switch s[0] {
	case '"':
		if end := findClosingQuote(s, '"'); end > 0 {
			return strings.TrimSpace(s[1:end])
		}
		return strings.TrimSpace(strings.Trim(s, `"`))
	case '\'':
		if end := findClosingQuote(s, '\''); end > 0 {
			return strings.TrimSpace(s[1:end])
		}
		return strings.TrimSpace(strings.Trim(s, `'`))
	default:
		if idx := strings.Index(s, " #"); idx >= 0 {
			s = s[:idx]
		}
		return strings.TrimSpace(s)
	}
}

func findClosingQuote(s string, quote byte) int {
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == quote {
			return i
		}
	}
	return -1
}

// ScriptInvokesFab reports whether a WORKTREE_INIT_SCRIPT command string
// invokes the `fab` CLI binary as a command token.
func ScriptInvokesFab(script string) bool {
	s := strings.TrimSpace(script)
	if s == "" {
		return false
	}
	// Split on shell command separators without executing anything.
	replacer := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n")
	for _, segment := range strings.Split(replacer.Replace(s), "\n") {
		fields := strings.Fields(segment)
		for _, tok := range fields {
			// Skip leading ENV=val prefixes before the command name.
			if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
				continue
			}
			base := filepath.Base(tok)
			if base == "fab" {
				return true
			}
			break
		}
	}
	return false
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func formatPreflightEscalationComment(iss linear.Issue, pf PlanLaunchPreflightView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Escalated by Plan Machine: launch preflight failed for %s (`%s`): %s",
		iss.Identifier, pf.Code, pf.Message)
	if pf.Remediation != "" {
		fmt.Fprintf(&b, "\n- Remediation: %s", pf.Remediation)
	}
	if pf.RepoPath != "" {
		fmt.Fprintf(&b, "\n- Repo: `%s` (has_fab=%v)", pf.RepoPath, pf.HasFab)
	}
	if pf.WorktreeInitScript != "" {
		fmt.Fprintf(&b, "\n- WORKTREE_INIT_SCRIPT (%s): `%s`", pf.WorktreeInitSource, pf.WorktreeInitScript)
	}
	return b.String()
}
