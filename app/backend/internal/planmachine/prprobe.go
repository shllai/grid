package planmachine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"grid/internal/operator"
)

const ghProbeTimeout = 15 * time.Second

var (
	prPlanMarkerRe     = regexp.MustCompile(`(?i)\bplan\s*:\s*([a-z0-9][a-z0-9-]{0,62}):([a-z0-9][a-z0-9-]{0,63})\b`)
	prProjectURLRe     = regexp.MustCompile(`(?i)linear\.app/([a-z0-9][a-z0-9-]{0,62})/project/(?:[^/\s)\]>]+-)?([a-z0-9][a-z0-9-]{0,63})(?:/|\s|[)\]>]|$)`)
	prIssueURLRe       = regexp.MustCompile(`(?i)linear\.app/([a-z0-9][a-z0-9-]{0,62})/issue/([a-z][a-z0-9]*-[0-9]+)(?:/|\s|[)\]>]|$)`)
)

// PRProbe queries, readies, and merges GitHub PRs directly so Plan Machine
// never trusts Linear's GitHub webhook alone to prove code integration.
type PRProbe interface {
	FindIssuePR(ctx context.Context, repoDir string, plan operator.PlanKey, branch, issueKey string) (PRInfo, error)
	ReadyPR(ctx context.Context, repoDir string, prNumber int) error
	MergePR(ctx context.Context, repoDir string, prNumber int) error
}

// GHPRProbe is the production PRProbe backed by the `gh` CLI (explicit argv
// slice with bounded timeout — Constitution I).
type GHPRProbe struct{}

type ghPRPayload struct {
	Number            int              `json:"number"`
	URL               string           `json:"url"`
	Title             string           `json:"title"`
	Body              string           `json:"body"`
	State             string           `json:"state"`
	HeadRefName       string           `json:"headRefName"`
	BaseRefName       string           `json:"baseRefName"`
	IsDraft           bool             `json:"isDraft"`
	StatusCheckRollup []ghCheckContext `json:"statusCheckRollup"`
}

type ghCheckContext struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
}

// FindIssuePR checks GitHub directly while strictly isolating PRs by plan:
//  1. Recorded worktree branch (`gh pr view <branch>`, exact headRefName match).
//  2. Canonical plan worktree branch (`PlanWorktreeName(plan, issueKey)`).
//  3. Title search (`<issueKey> in:title`) filtered to candidates that both
//     match issueKey as a whole token in title/headRef AND prove membership in
//     plan via canonical plan branch, `Plan: <org>:<project>`, or Linear URL.
//
// It never shares a PR across plans when issue keys repeat in different orgs.
func (GHPRProbe) FindIssuePR(ctx context.Context, repoDir string, plan operator.PlanKey, branch, issueKey string) (PRInfo, error) {
	if strings.TrimSpace(repoDir) == "" || !plan.Valid() {
		return PRInfo{State: PRNone}, nil
	}
	const fields = "number,url,title,body,state,headRefName,baseRefName,isDraft,statusCheckRollup"

	checkBranch := func(b string) (PRInfo, bool) {
		if b == "" {
			return PRInfo{}, false
		}
		out, err := runGH(ctx, repoDir, "pr", "view", b, "--json", fields)
		if err != nil {
			return PRInfo{}, false
		}
		var p ghPRPayload
		if jErr := json.Unmarshal([]byte(out), &p); jErr == nil && p.Number > 0 && p.HeadRefName == b {
			return p.toPRInfo(), true
		}
		return PRInfo{}, false
	}

	b := strings.TrimSpace(branch)
	if pr, ok := checkBranch(b); ok {
		return pr, nil
	}

	key := strings.TrimSpace(issueKey)
	if key == "" {
		return PRInfo{State: PRNone}, nil
	}
	expectedBranch := operator.PlanWorktreeName(plan, key)
	if expectedBranch != "" && expectedBranch != b {
		if pr, ok := checkBranch(expectedBranch); ok {
			return pr, nil
		}
	}

	search := fmt.Sprintf("%s in:title", key)
	out, err := runGH(ctx, repoDir, "pr", "list", "--state", "all", "--search", search, "--limit", "10", "--json", fields)
	if err != nil {
		return PRInfo{State: PRNone}, err
	}
	var list []ghPRPayload
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return PRInfo{State: PRNone}, fmt.Errorf("parse gh pr list: %w", err)
	}
	return selectMatchingPR(list, plan, key), nil
}

func selectMatchingPR(list []ghPRPayload, plan operator.PlanKey, issueKey string) PRInfo {
	if !plan.Valid() {
		return PRInfo{State: PRNone}
	}
	var best *ghPRPayload
	for i := range list {
		cand := &list[i]
		if !matchesIssueKey(cand.Title, cand.HeadRefName, issueKey) {
			continue
		}
		if !prMatchesPlan(*cand, plan, issueKey) {
			continue
		}
		if best == nil || prStateRank(cand.State) > prStateRank(best.State) {
			best = cand
		}
	}
	if best == nil {
		return PRInfo{State: PRNone}
	}
	return best.toPRInfo()
}

// prMatchesPlan verifies that cand belongs to plan (and not another plan or an
// unqualified PR when issue keys repeat across Linear organizations).
func prMatchesPlan(cand ghPRPayload, plan operator.PlanKey, issueKey string) bool {
	if !plan.Valid() {
		return false
	}
	if belongsThis, belongsOther := operator.PlanWorktreeMatches(cand.HeadRefName, plan); belongsThis || belongsOther {
		return belongsThis
	}

	text := cand.Title + "\n" + cand.Body
	matchedPlan := false
	matchedIssueURL := false
	conflicting := false

	for _, m := range prPlanMarkerRe.FindAllStringSubmatch(text, -1) {
		pk, err := operator.NewPlanKey(m[1], m[2])
		if err != nil {
			continue
		}
		if pk == plan {
			matchedPlan = true
		} else {
			conflicting = true
		}
	}
	for _, m := range prProjectURLRe.FindAllStringSubmatch(text, -1) {
		pk, err := operator.NewPlanKey(m[1], m[2])
		if err != nil {
			continue
		}
		if pk == plan {
			matchedPlan = true
		} else {
			conflicting = true
		}
	}
	wantKey := strings.ToUpper(strings.TrimSpace(issueKey))
	for _, m := range prIssueURLRe.FindAllStringSubmatch(text, -1) {
		if !strings.EqualFold(m[2], wantKey) {
			continue
		}
		if strings.EqualFold(m[1], plan.Org) {
			matchedIssueURL = true
		} else {
			conflicting = true
		}
	}
	if conflicting {
		return false
	}
	return matchedPlan || matchedIssueURL
}

// matchesIssueKey reports whether issueKey appears as a whole token
// (bounded on both sides by non-alphanumeric characters or string edges,
// case-insensitive) in either the PR title or head branch name.
func matchesIssueKey(title, headRef, issueKey string) bool {
	key := strings.ToUpper(strings.TrimSpace(issueKey))
	if key == "" {
		return false
	}
	return containsWholeToken(strings.ToUpper(title), key) || containsWholeToken(strings.ToUpper(headRef), key)
}

func containsWholeToken(haystack, needle string) bool {
	if haystack == "" || needle == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(haystack[start:], needle)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(needle)
		leftOK := pos == 0 || !isASCIIAlphaNum(haystack[pos-1])
		rightOK := end == len(haystack) || !isASCIIAlphaNum(haystack[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// ReadyPR marks a draft PR ready for review (used only under authority=deliver
// before auto-merging a completed, checks-green PR whose base branch matches
// policy).
func (GHPRProbe) ReadyPR(ctx context.Context, repoDir string, prNumber int) error {
	_, err := runGH(ctx, repoDir, "pr", "ready", strconv.Itoa(prNumber))
	return err
}

// MergePR squash-merges an approved, checks-green PR (used only under
// authority=deliver + merge_mode=merge-auto).
func (GHPRProbe) MergePR(ctx context.Context, repoDir string, prNumber int) error {
	_, err := runGH(ctx, repoDir, "pr", "merge", strconv.Itoa(prNumber), "--squash", "--delete-branch")
	return err
}

func runGH(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ghProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("gh %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

func prStateRank(s string) int {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "MERGED":
		return 3
	case "OPEN":
		return 2
	case "CLOSED":
		return 1
	default:
		return 0
	}
}

func (p ghPRPayload) toPRInfo() PRInfo {
	st := PRNone
	switch strings.ToUpper(strings.TrimSpace(p.State)) {
	case "OPEN":
		st = PROpen
	case "MERGED":
		st = PRMerged
	case "CLOSED":
		st = PRClosed
	}
	return PRInfo{
		Number:      p.Number,
		URL:         p.URL,
		Title:       p.Title,
		State:       st,
		HeadRef:     p.HeadRefName,
		BaseRefName: p.BaseRefName,
		IsDraft:     p.IsDraft,
		ChecksGreen: checksAreGreen(p.StatusCheckRollup),
	}
}

func checksAreGreen(rollup []ghCheckContext) bool {
	if len(rollup) == 0 {
		return false
	}
	for _, c := range rollup {
		// StatusContext uses State (SUCCESS/PENDING/FAILURE/ERROR).
		if s := strings.ToUpper(strings.TrimSpace(c.State)); s != "" {
			if s != "SUCCESS" {
				return false
			}
			continue
		}
		// CheckRun uses Status + Conclusion.
		status := strings.ToUpper(strings.TrimSpace(c.Status))
		conclusion := strings.ToUpper(strings.TrimSpace(c.Conclusion))
		if status != "COMPLETED" {
			return false
		}
		switch conclusion {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		default:
			return false
		}
	}
	return true
}
