package planmachine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/textclip"
	"grid/internal/tmux"
)

// LinearClient is the minimal Linear API surface required by Tick.
// *linear.Client satisfies it directly.
type LinearClient interface {
	GetProjectGraph(ctx context.Context, idOrSlug string) (*linear.PlanGraph, error)
	GetTeamSchema(ctx context.Context, teamID string) (linear.TeamSchema, error)
	GetIssue(ctx context.Context, keyOrID string) (linear.Issue, error)
	UpdateIssueState(ctx context.Context, issueID, stateID string) (linear.Issue, error)
	CreateComment(ctx context.Context, issueID, body string) (linear.Comment, error)
	UpdateProjectStatus(ctx context.Context, projectID string, statusType linear.ProjectStatusType) error
}

// Env holds all external dependencies for one deterministic Tick pass.
// Every field except Linear is optional or injectable so tests run fast and
// offline with zero real tmux, GitHub, or Linear calls.
type Env struct {
	Linear    LinearClient
	PlanKey   operator.PlanKey
	Workspace string
	GridMode  bool

	// SelfHost names this host for single-owner fencing diagnostics. When
	// IsSelfHost is nil and SelfHost is non-empty, ownership compares
	// case-insensitively against SelfHost.
	SelfHost   string
	IsSelfHost func(ownerHost string) bool

	// ResolveRepo resolves an issue's repo label (or project default_repo) to
	// a local git repository root path (production: internal/hop -> fallback
	// workspace @rk_srv_operator_root).
	ResolveRepo func(ctx context.Context, repoLabel, defaultRepo string) (string, error)
	// HasFab reports whether repoPath contains a fab/ project directory.
	HasFab func(repoPath string) bool
	// DefaultBranch optionally resolves a repository's default branch name.
	DefaultBranch func(ctx context.Context, repoPath string) string
	// LookupEnv optionally overrides os.LookupEnv for launch preflight checks.
	LookupEnv func(key string) (string, bool)
	// RecordLaunchError optionally persists a structured LaunchError on the
	// issue's Attempt when preflight fails before Enqueue.
	RecordLaunchError func(ctx context.Context, itemID, repo, dispatchedBase string, err operator.AttemptError)

	// Autopilot engine seams.
	QueueSnapshot func(ctx context.Context) ([]autopilot.QueueSnapshotItem, error)
	Enqueue       func(ctx context.Context, entries []autopilot.Entry, mode string) error
	StepAutopilot func(ctx context.Context) error
	// CheckDead reports why DropDead would refuse an item, a StuckError when
	// only a human can change that. DropDead removes a queue item whose agent is
	// gone, so its id can be queued again, and returns the worktree and branch it
	// left. Both are set, or neither.
	CheckDead      func(ctx context.Context, itemID string) error
	DropDead       func(ctx context.Context, itemID string) (autopilot.Leftover, error)
	CheckRetryable func(ctx context.Context, itemID string) error
	DropRetryable  func(ctx context.Context, itemID string) (autopilot.Leftover, error)

	// Live tmux pane view and tab binding helpers.
	LivePanes func(ctx context.Context) (map[string]operator.PaneInfo, error)
	PlanTabs  func(ctx context.Context) ([]tmux.PlanIssueWindow, error)
	StampTab  func(ctx context.Context, paneID, issueKey string) error
	TabURL    func(ctx context.Context, paneID string) string

	// PlanOperator returns the plan's currently assigned Plan Operator Tab and
	// whether it is currently busy (used to queue operator-mode work safely).
	PlanOperator func(ctx context.Context, planKey operator.PlanKey) (PlanOperatorSnapshot, error)

	// GitHub PR/CI evidence probe.
	PR PRProbe

	// Out-of-band notification and operator wake hooks. link is a path into
	// the dashboard.
	Notify func(ctx context.Context, title, body, link string)
	Dedupe *NotifyDedupe
	Wake   func(ctx context.Context, reason string)

	// Now provides the current time for sustained-idle evaluation (defaults to time.Now).
	Now func() time.Time
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Tick executes one pure deterministic state-machine pass (zero LLM calls):
//
//  1. SNAPSHOT   — read Linear graph, Autopilot queue, live panes
//  2. RECONCILE  — verify GitHub PRs & ## Result comments, repair crashes,
//     catch escalations & fail-closed Canceled blockers
//  3. CLASSIFY   — partition into AI_READY / HITL_ACTIONABLE / BLOCKED / ...
//  4. DISPATCH   — claim-before-spawn & enqueue AI_READY leaves (depends_on: [])
//  5. QUIESCE    — deduped HITL and quiescence notify, plan-complete signal,
//     wake if chained
func Tick(ctx context.Context, env Env, projectSlug string, opts TickOptions) (TickResult, error) {
	if env.Linear == nil {
		return TickResult{}, errors.New("planmachine: Linear client is required")
	}
	if opts.MaxWorkers <= 0 {
		opts.MaxWorkers = DefaultMaxWorkers
	}

	// ── 1. SNAPSHOT ──────────────────────────────────────────────────────────
	g, err := env.Linear.GetProjectGraph(ctx, projectSlug)
	if err != nil {
		return TickResult{}, fmt.Errorf("fetch Linear project graph: %w", err)
	}
	planKey, err := resolveTickPlanKey(env.PlanKey, g.Project, projectSlug)
	if err != nil {
		return TickResult{}, err
	}
	res := TickResult{
		PlanKey:     planKey,
		ProjectSlug: g.Project.SlugID,
		ProjectName: g.Project.Name,
		Workspace:   env.Workspace,
		OwnerHost:   strings.TrimSpace(g.Project.Policy.OwnerHost),
		DryRun:      opts.DryRun,
		Actions:     []Action{},
	}

	// Single-owner fencing: when ## Policy stamps an owner_host that does not
	// match this host, skip all mutations, dispatches, PR probes, and pushes
	// while keeping read-only Frontier computation available.
	if res.OwnerHost != "" && env.hasHostIdentity() && !env.ownsHost(res.OwnerHost) {
		f := linear.ComputeFrontier(g)
		res.Frontier = f
		res.HITLQuiescent = f.HITLQuiescent
		res.PlanComplete = f.PlanComplete
		res.Skipped = true
		res.SkipReason = fmt.Sprintf(
			"owned by host %q (this host: %q); run `grid plan bind %s --takeover` to transfer ownership",
			res.OwnerHost, strings.TrimSpace(env.SelfHost), g.Project.SlugID,
		)
		return res, nil
	}

	teamID := resolvePrimaryTeamID(g)
	if teamID == "" {
		return res, fmt.Errorf("project %s has no associated Linear team", g.Project.SlugID)
	}
	schema, err := env.Linear.GetTeamSchema(ctx, teamID)
	if err != nil {
		return res, fmt.Errorf("fetch team schema: %w", err)
	}

	queueByID := map[string]autopilot.QueueSnapshotItem{}
	queueSnapshotKnown := false
	if env.QueueSnapshot != nil {
		items, qErr := env.QueueSnapshot(ctx)
		if qErr != nil {
			res.Warnings = append(res.Warnings, "autopilot snapshot: "+qErr.Error())
		} else {
			queueSnapshotKnown = true
			for _, it := range items {
				queueByID[it.ID] = it
			}
		}
	}

	// An unreadable snapshot leaves panes empty, which looks like every agent
	// is gone: panesKnown keeps that from dropping an attempt.
	panes := map[string]operator.PaneInfo{}
	panesKnown := false
	if env.LivePanes != nil {
		p, pErr := env.LivePanes(ctx)
		if pErr != nil {
			res.Warnings = append(res.Warnings, "live panes: "+pErr.Error())
		} else {
			panesKnown = true
			if p != nil {
				panes = p
			}
		}
	}

	tabsByKey := map[string][]tmux.PlanIssueWindow{}
	tabsKnown := false
	if env.PlanTabs != nil {
		tw, tErr := env.PlanTabs(ctx)
		if tErr != nil {
			res.Warnings = append(res.Warnings, "plan tabs: "+tErr.Error())
		} else {
			tabsKnown = true
			for _, w := range tw {
				if _, belongsOther := operator.PlanWorktreeMatches(w.Name, planKey); belongsOther {
					continue
				}
				tabsByKey[w.IssueKey] = append(tabsByKey[w.IssueKey], w)
			}
		}
	}

	policy := g.Project.Policy
	if policy.Authority == "" {
		policy = linear.DefaultPolicy()
	}
	dispatchPaused := linear.IsPlanPaused(g.Project)
	res.DispatchPaused = dispatchPaused

	var opSnap PlanOperatorSnapshot
	if env.PlanOperator != nil {
		snap, oErr := env.PlanOperator(ctx, planKey)
		if oErr != nil {
			res.Warnings = append(res.Warnings, "plan operator: "+oErr.Error())
		} else {
			opSnap = snap
		}
	}

	// Helper to transition an issue in Linear AND update our in-memory graph so
	// subsequent stages in the same pass see the fresh state immediately.
	transitionIssue := func(idx int, targetState, comment string, kind ActionKind, detail, prURL, tabURL string) bool {
		iss := &g.Issues[idx]
		stID, ok := schema.FindStateID(targetState)
		if !ok {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: team %s missing workflow state %q", iss.Identifier, schema.TeamKey, targetState))
			return false
		}
		act := Action{
			Kind:     kind,
			IssueKey: iss.Identifier,
			Detail:   detail,
			Applied:  !opts.DryRun,
			PRURL:    prURL,
			TabURL:   tabURL,
		}
		if !opts.DryRun {
			if comment != "" {
				if _, cErr := env.Linear.CreateComment(ctx, iss.ID, comment); cErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s comment: %v", iss.Identifier, cErr))
				}
			}
			if _, uErr := env.Linear.UpdateIssueState(ctx, iss.ID, stID); uErr != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s -> %s: %v", iss.Identifier, targetState, uErr))
				return false
			}
		}
		iss.StateName = targetState
		iss.CanonicalState = linear.CanonicalState(targetState, "")
		res.Actions = append(res.Actions, act)
		res.Changed = true
		return true
	}

	// Helper to flag an issue as Needs You via a structured Plan Machine alert
	// comment without mutating its built-in Linear workflow state. Idempotent:
	// skips when the issue already carries an active alert or legacy Needs Input.
	flagIssueAlert := func(idx int, comment string, kind ActionKind, detail, prURL, tabURL string) bool {
		iss := &g.Issues[idx]
		if alertKind, _ := linear.ActiveAlert(iss.Comments); alertKind != "" || iss.CanonicalState == linear.StateNeedsInput {
			return false
		}
		act := Action{
			Kind:     kind,
			IssueKey: iss.Identifier,
			Detail:   detail,
			Applied:  !opts.DryRun,
			PRURL:    prURL,
			TabURL:   tabURL,
		}
		var posted linear.Comment
		if !opts.DryRun {
			cm, cErr := env.Linear.CreateComment(ctx, iss.ID, comment)
			if cErr != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s comment: %v", iss.Identifier, cErr))
				return false
			}
			posted = cm
			if strings.TrimSpace(posted.Body) == "" {
				posted.Body = comment
			}
			now := env.now()
			if posted.CreatedAt.IsZero() {
				posted.CreatedAt = now
			}
			if posted.UpdatedAt.IsZero() {
				posted.UpdatedAt = posted.CreatedAt
			}
		} else {
			now := env.now()
			posted = linear.Comment{Body: comment, CreatedAt: now, UpdatedAt: now}
		}
		iss.Comments = append(iss.Comments, posted)
		res.Actions = append(res.Actions, act)
		res.Changed = true
		return true
	}

	// ── 2. RECONCILE & VERIFY EVIDENCE ───────────────────────────────────────
	// retries holds the issues whose dead attempt dispatch is to replace.
	retries := map[string]retryKind{}
	for i := range g.Issues {
		iss := &g.Issues[i]
		if iss.CanonicalState == linear.StateDone || iss.CanonicalState == linear.StateCanceled || iss.CanonicalState == linear.StateDuplicate {
			continue
		}

		effMode, _ := linear.ResolveExecutionMode(*iss, policy)
		apItem, hasAP := queueByID[AutopilotItemID(planKey, iss.Identifier)]
		var apPtr *autopilot.QueueSnapshotItem
		if hasAP {
			apCopy := apItem
			apPtr = &apCopy
		}

		// Operator mode uses explicit claim/report protocol; neither Operator Tab
		// exit nor idle state ever counts as completion.
		if effMode == linear.ExecutionModeOperator {
			if iss.CanonicalState == linear.StateInProgress && hasAP {
				// Crash recovery: verified --pass recorded before Linear Done write finished.
				if apItem.ReportStatus == operator.OperatorReportPass && apItem.ReportAttemptSeq > 0 && apItem.ReportAttemptSeq == apItem.AttemptSeq {
					verdict := VerifyCompletionEvidence(g, *iss, linear.ExecutionModeOperator, EvidenceContext{
						PlanKey:       planKey,
						Policy:        policy,
						Attempt:       apPtr,
						OperatorTabID: opSnap.TabID,
						Now:           env.now(),
					})
					if verdict.OK {
						transitionIssue(i, linear.StateDone, "", ActionMarkDone, verdict.Reason, "", "")
					}
					continue
				}
				// Reconcile released claims (from Plan Operator takeover or Tab close)
				// back to Ready so the newly assigned Plan Operator can reclaim.
				if (apItem.ClaimReleasedAt != "" || apItem.OperatorTabID == "") &&
					!linear.IsAttentionFlagged(*iss) &&
					apItem.ReportStatus != operator.OperatorReportHold {
					reason := cmp.Or(apItem.ClaimReleasedReason, "released")
					note := fmt.Sprintf("Released Plan Operator claim (%s); returned to Ready for `grid plan claim %s`.", reason, iss.Identifier)
					transitionIssue(i, linear.StateReady, note, ActionReconcileOperatorClaim, "reconciled released operator claim back to Ready", "", "")
					continue
				}
			}
			continue
		}

		// Crash recovery: if a Ready AI issue already has an active or unspawned
		// Autopilot entry (daemon died between Enqueue and Linear UpdateIssueState),
		// repair Linear to In Progress without spawning a duplicate tab.
		// When live panes are known and the spawned pane is gone, fall through
		// to retry instead of repairing a dead attempt.
		if !dispatchPaused && iss.CanonicalState == linear.StateReady && linear.IsAutoDispatchedMode(effMode) && !linear.IsAttentionFlagged(*iss) && hasAP && !apItem.Done &&
			(paneAlive(apItem, panes) ||
				(apItem.Pane == "" && len(apItem.EscalatedKeys) == 0) ||
				(env.LivePanes == nil && len(apItem.EscalatedKeys) == 0)) {
			tabURL := stampAndResolveTab(ctx, env, apItem.Pane, iss.Identifier, opts.DryRun)
			transitionIssue(i, linear.StateInProgress, "", ActionRepairClaim, "repaired Linear state to In Progress (existing autopilot attempt)", "", tabURL)
			continue
		}

		if !dispatchPaused {
			if rk := retryKindFor(*iss, policy, apItem, hasAP, panes); rk != retryNone {
				// The attempt is dropped only at dispatch: until then its record of
				// the worktree must survive.
				switch {
				case !panesKnown:
					res.Warnings = append(res.Warnings, iss.Identifier+" retry: live panes are unreadable, the earlier attempt is kept")
				case opts.DryRun:
					retries[iss.Identifier] = rk
				case rk == retryDead && env.DropDead != nil:
					retries[iss.Identifier] = rk
				case rk == retryFinished && env.DropRetryable != nil:
					retries[iss.Identifier] = rk
				}
				continue
			}
		}

		// Auto-reconcile a stale missing-result escalation once a delayed
		// ## Result is posted and passes current-attempt VerifyCompletionEvidence.
		if isStaleMissingResultAlert(g, *iss, policy, apItem, hasAP) {
			verdict := VerifyCompletionEvidence(g, *iss, linear.ExecutionModeAgent, EvidenceContext{
				PlanKey:      planKey,
				Policy:       policy,
				Attempt:      apPtr,
				Panes:        panes,
				PanesKnown:   panesKnown,
				HasLivePanes: env.LivePanes != nil,
				Now:          env.now(),
			})
			if verdict.OK {
				transitionIssue(i, linear.StateDone, "", ActionMarkDone, "verified ## Result handoff comment (cleared stale missing-result alert)", "", "")
			}
			continue
		}

		if iss.CanonicalState != linear.StateInProgress && iss.CanonicalState != linear.StateInReview {
			continue
		}

		// Keep @rk_win_plan_issue stamped on live worker tabs.
		if hasAP && apItem.Pane != "" {
			if _, alive := panes[apItem.Pane]; alive {
				_ = stampAndResolveTab(ctx, env, apItem.Pane, iss.Identifier, opts.DryRun)
			}
		}

		// Probe GitHub PR truth first so an already-merged PR still completes
		// as Done (immutable history), while open/unmerged work pauses on drift.
		var (
			pr           PRInfo
			prErr        error
			hasPR        bool
			prCheckKnown bool
			prState      = PRNone
		)
		if linear.IsPRProducingMode(effMode) && env.PR != nil {
			repoDir := ""
			if hasAP && apItem.Repo != "" {
				repoDir = apItem.Repo
			} else if env.ResolveRepo != nil {
				if r, rErr := env.ResolveRepo(ctx, iss.Repo, policy.DefaultRepo); rErr == nil {
					repoDir = r
				}
			}
			branch := ""
			if hasAP {
				branch = apItem.Branch
			}
			pr, prErr = env.PR.FindIssuePR(ctx, repoDir, planKey, branch, iss.Identifier)
			hasPR = true
			if prErr != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s PR probe: %v", iss.Identifier, prErr))
			} else {
				prCheckKnown = true
				prState = pr.State
				if pr.State == PRMerged {
					verdict := VerifyCompletionEvidence(g, *iss, effMode, EvidenceContext{
						PlanKey:      planKey,
						Policy:       policy,
						Attempt:      apPtr,
						PR:           &pr,
						PRKnown:      true,
						Panes:        panes,
						PanesKnown:   panesKnown,
						HasLivePanes: env.LivePanes != nil,
						Now:          env.now(),
					})
					if verdict.OK {
						var fallbackComment string
						if iss.Result == nil {
							fallbackComment = linear.FormatResultComment(fmt.Sprintf("PR #%d merged: %s (%s)\n_(No agent ## Result was written before merge.)_", pr.Number, pr.Title, pr.URL))
						}
						transitionIssue(i, linear.StateDone, fallbackComment, ActionMarkDone, verdict.Reason, pr.URL, "")
						continue
					}
				}
			}
		}

		// Alerted or attention-labeled issues stay in HumanFrontier until retried
		// or cleared, without re-escalating or auto-merging.
		if linear.IsAttentionFlagged(*iss) {
			continue
		}

		// Detect direct upstream ## Result drift BEFORE auto-merging an open PR
		// or marking agent work Done, pausing only this dependent.
		if hasAP && len(apItem.UpstreamResults) > 0 {
			if drifts := detectUpstreamDrift(g, apItem.UpstreamResults); len(drifts) > 0 {
				note := formatDriftComment(iss.Identifier, drifts)
				detail := formatDriftDetail(drifts)
				flagIssueAlert(i, note, ActionDriftPause, detail, pr.URL, "")
				continue
			}
		}

		// Reconcile remaining GitHub PR states (PROpen / PRClosed).
		if hasPR && prErr == nil {
			repoDir := ""
			if hasAP && apItem.Repo != "" {
				repoDir = apItem.Repo
			} else if env.ResolveRepo != nil {
				if r, rErr := env.ResolveRepo(ctx, iss.Repo, policy.DefaultRepo); rErr == nil {
					repoDir = r
				}
			}
			switch pr.State {
			case PROpen:
				effMergeMode := effectiveIssueMode(*iss, policy)
				if policy.BaseBranch != "" && pr.BaseRefName != "" && pr.BaseRefName != policy.BaseBranch {
					dispatchedBase := ""
					if hasAP {
						dispatchedBase = cmp.Or(strings.TrimSpace(apItem.DispatchedBase), strings.TrimSpace(apItem.Base))
					}
					note := formatBaseBranchMismatchComment(pr, dispatchedBase, policy.BaseBranch)
					detail := fmt.Sprintf("PR #%d targets %s, expected base_branch %s", pr.Number, pr.BaseRefName, policy.BaseBranch)
					flagIssueAlert(i, note, ActionEscalate, detail, pr.URL, "")
					continue
				}
				verdict := VerifyCompletionEvidence(g, *iss, effMode, EvidenceContext{
					PlanKey:      planKey,
					Policy:       policy,
					Attempt:      apPtr,
					PR:           &pr,
					PRKnown:      true,
					Panes:        panes,
					PanesKnown:   panesKnown,
					HasLivePanes: env.LivePanes != nil,
					Now:          env.now(),
				})
				shouldReady := pr.IsDraft && verdict.OK
				if verdict.OK {
					if !opts.DryRun {
						readyOK := true
						if shouldReady {
							if rErr := env.PR.ReadyPR(ctx, repoDir, pr.Number); rErr != nil {
								res.Warnings = append(res.Warnings, fmt.Sprintf("%s auto-ready PR #%d: %v", iss.Identifier, pr.Number, rErr))
								readyOK = false
							} else {
								pr.IsDraft = false
							}
						}
						if readyOK {
							if mErr := env.PR.MergePR(ctx, repoDir, pr.Number); mErr != nil {
								res.Warnings = append(res.Warnings, fmt.Sprintf("%s auto-merge PR #%d: %v", iss.Identifier, pr.Number, mErr))
							} else {
								var fallbackComment string
								if iss.Result == nil {
									fallbackComment = linear.FormatResultComment(fmt.Sprintf("Auto-merged green PR #%d: %s (%s)", pr.Number, pr.Title, pr.URL))
								}
								detail := fmt.Sprintf("auto-merged green PR #%d", pr.Number)
								if shouldReady {
									detail = fmt.Sprintf("readied and auto-merged green draft PR #%d", pr.Number)
								}
								res.Actions = append(res.Actions, Action{Kind: ActionAutoMerge, IssueKey: iss.Identifier, Detail: detail, Applied: true, PRURL: pr.URL})
								transitionIssue(i, linear.StateDone, fallbackComment, ActionMarkDone, fmt.Sprintf("PR #%d merged (deliver + %s)", pr.Number, effMergeMode), pr.URL, "")
								continue
							}
						}
					} else {
						detail := fmt.Sprintf("would auto-merge green PR #%d", pr.Number)
						if shouldReady {
							detail = fmt.Sprintf("would ready and auto-merge green draft PR #%d", pr.Number)
						}
						res.Actions = append(res.Actions, Action{Kind: ActionAutoMerge, IssueKey: iss.Identifier, Detail: detail, Applied: false, PRURL: pr.URL})
						res.Changed = true
					}
				}
				if iss.CanonicalState != linear.StateInReview {
					if _, hasInReview := schema.FindStateID(linear.StateInReview); hasInReview {
						transitionIssue(i, linear.StateInReview, "", ActionMarkInReview, fmt.Sprintf("PR #%d open on GitHub", pr.Number), pr.URL, "")
					} else {
						iss.HasOpenPR = true
					}
				}
				continue

			case PRClosed:
				note := fmt.Sprintf("Escalated by Plan Machine: PR #%d (%s) closed without merging.", pr.Number, pr.URL)
				flagIssueAlert(i, note, ActionEscalate, fmt.Sprintf("PR #%d closed unmerged", pr.Number), pr.URL, "")
				continue

			case PRNone, PRMerged:
				// PRNone: no PR opened yet; PRMerged already handled above.
			}
		}

		// Reconcile AI `agent` issues by current-attempt ## Result + finished worker.
		if effMode == linear.ExecutionModeAgent {
			if iss.Result != nil {
				verdict := VerifyCompletionEvidence(g, *iss, linear.ExecutionModeAgent, EvidenceContext{
					PlanKey:      planKey,
					Policy:       policy,
					Attempt:      apPtr,
					Panes:        panes,
					PanesKnown:   panesKnown,
					HasLivePanes: env.LivePanes != nil,
					Now:          env.now(),
				})
				if verdict.OK {
					transitionIssue(i, linear.StateDone, "", ActionMarkDone, "verified ## Result handoff comment", "", "")
					continue
				}
			}
			hasCurrentResult := iss.Result != nil && (attemptStartTime(apPtr).IsZero() || iss.Result.UpdatedAt.IsZero() || !iss.Result.UpdatedAt.Before(attemptStartTime(apPtr)))
			if !hasCurrentResult && workerFinishedWithoutResult(apItem, hasAP, panes, panesKnown, env.LivePanes != nil, env.now()) {
				note := MissingResultCommentPrefix + " Post ## Result or move to Ready to retry."
				flagIssueAlert(i, note, ActionEscalate, "worker finished without ## Result", "", "")
				continue
			}
		}

		// Escalate stuck/failed Autopilot workers only when no live pane is
		// currently running the attempt (Autopilot retains historical
		// escalation keys even after a subsequent step recovers and spawns a
		// live worker pane).
		if hasAP && len(apItem.EscalatedKeys) > 0 && !paneAlive(apItem, panes) {
			reason := strings.Join(apItem.EscalatedKeys, "; ")
			note := fmt.Sprintf("Escalated by Plan Machine: worker failed/escalated (%s).", reason)
			flagIssueAlert(i, note, ActionEscalate, "autopilot escalated: "+reason, "", "")
			continue
		}

		// Orphan In Progress safeguard: an auto-dispatched issue stuck in In Progress
		// with no autopilot item, no live @rk_win_plan_issue tab, and no open/merged
		// PR (verified with all required probes healthy) is flagged for Needs You.
		if linear.IsAutoDispatchedMode(effMode) && iss.CanonicalState == linear.StateInProgress &&
			queueSnapshotKnown && !hasAP &&
			tabsKnown && len(tabsByKey[iss.Identifier]) == 0 &&
			(!linear.IsPRProducingMode(effMode) || (prCheckKnown && prState == PRNone)) {
			note := fmt.Sprintf("Escalated by Plan Machine: issue is In Progress with no autopilot item %s, no live workspace tab, and no open PR. Move to Ready to dispatch or Canceled to drop.", AutopilotItemID(planKey, iss.Identifier))
			flagIssueAlert(i, note, ActionEscalate, "orphaned In Progress (no autopilot item, tab, or PR)", "", "")
			continue
		}
	}

	// Fail-closed Canceled blocker check across open Ready / In Progress leaves.
	initialFrontier := linear.ComputeFrontier(g)
	idxByKey := make(map[string]int, len(g.Issues))
	for i := range g.Issues {
		idxByKey[g.Issues[i].Identifier] = i
	}
	for _, ci := range initialFrontier.HumanFrontier {
		if len(ci.CanceledBlockers) > 0 {
			idx := idxByKey[ci.Issue.Identifier]
			note := fmt.Sprintf("Fail-closed by Plan Machine: blocker %s was Canceled. Remove the dependency edge or cancel this issue.", strings.Join(ci.CanceledBlockers, ", "))
			flagIssueAlert(idx, note, ActionFailClosed, ci.Reason, "", "")
		}
	}

	// ── 3 & 4. CLASSIFY, RANK & DISPATCH AI_READY WORK ───────────────────────
	preDispatch := linear.ComputeFrontier(g)
	capacity := NewCapacity(preDispatch, opts.MaxWorkers)

	var newlyDispatched bool
	var dispatchedAny bool
	if !dispatchPaused {
		for _, ci := range preDispatch.AIFrontier {
			iss := ci.Issue
			effExecMode := ci.EffectiveMode
			if effExecMode == "" {
				effExecMode, _ = linear.ResolveExecutionMode(iss, policy)
			}

			//exhaustive:enforce
			switch effExecMode {
			case linear.ExecutionModeHuman, "":
				continue
			case linear.ExecutionModeOperator:
				// Never spawn a worker Tab for operator mode; leave queued in Ready
				// when Plan Operator is absent or busy, or ready for `grid plan claim`.
				switch {
				case opSnap.TabID == "":
					res.QueuedOperator = append(res.QueuedOperator, fmt.Sprintf("%s (no Plan Operator Tab assigned)", iss.Identifier))
				case opSnap.Busy:
					res.QueuedOperator = append(res.QueuedOperator, fmt.Sprintf("%s (Plan Operator %s busy)", iss.Identifier, opSnap.TabID))
				default:
					res.QueuedOperator = append(res.QueuedOperator, fmt.Sprintf("%s (ready for Plan Operator %s: grid plan claim %s)", iss.Identifier, opSnap.TabID, iss.Identifier))
				}
				continue
			case linear.ExecutionModeFab, linear.ExecutionModeCode, linear.ExecutionModeAgent:
			}

			itemID := AutopilotItemID(planKey, iss.Identifier)
			rk := retries[iss.Identifier]
			prevAtt, exists := queueByID[itemID]
			if exists && rk == retryNone {
				continue
			}
			if reason := capacity.HoldForMode(effExecMode); reason != "" {
				res.WaitingCapacity = append(res.WaitingCapacity, fmt.Sprintf("%s (%s)", iss.Identifier, reason))
				continue
			}

			// Resolve target repo path via hop / workspace operator root.
			repoPath := ""
			if env.ResolveRepo != nil {
				r, rErr := env.ResolveRepo(ctx, iss.Repo, policy.DefaultRepo)
				if rErr != nil || strings.TrimSpace(r) == "" {
					idx := idxByKey[iss.Identifier]
					var (
						msg     string
						detail  = "unresolvable repo: " + iss.Repo
						repoErr *RepoResolutionError
					)
					if errors.As(rErr, &repoErr) {
						msg = FormatRepoRecoveryComment(repoErr)
						detail = fmt.Sprintf("repo %s (%s)", cmp.Or(repoErr.RepoName, iss.Repo), repoErr.Reason)
					} else {
						msg = fmt.Sprintf("Escalated by Plan Machine: cannot resolve target repo %q (%v).", iss.Repo, rErr)
					}
					if !opts.DryRun && env.RecordLaunchError != nil {
						nextSeq := 1
						if exists && prevAtt.AttemptSeq > 0 {
							nextSeq = prevAtt.AttemptSeq + 1
						}
						env.RecordLaunchError(ctx, itemID, cmp.Or(iss.Repo, policy.DefaultRepo), policy.BaseBranch, operator.AttemptError{
							Code:       "repo_unresolved",
							Phase:      operator.LaunchErrorPhasePreflight,
							Message:    detail,
							OccurredAt: env.now().UTC().Format(time.RFC3339),
							AttemptSeq: nextSeq,
						})
					}
					flagIssueAlert(idx, msg, ActionEscalate, detail, "", "")
					continue
				}
				repoPath = r
			}

			// Run Launch Preflight (mode, fab/, WORKTREE_INIT_SCRIPT / SHL-134)
			// before creating any worktree or mutating Linear state.
			pf := evaluateLaunchPreflight(ctx, g, iss, env, repoPath, true)
			if pf.Status == PreflightError {
				idx := idxByKey[iss.Identifier]
				if !opts.DryRun && env.RecordLaunchError != nil {
					nextSeq := 1
					if exists && prevAtt.AttemptSeq > 0 {
						nextSeq = prevAtt.AttemptSeq + 1
					}
					env.RecordLaunchError(ctx, itemID, repoPath, pf.BaseBranch, operator.AttemptError{
						Code:       pf.Code,
						Phase:      operator.LaunchErrorPhasePreflight,
						Message:    pf.Message,
						OccurredAt: env.now().UTC().Format(time.RFC3339),
						AttemptSeq: nextSeq,
					})
				}
				flagIssueAlert(idx, formatPreflightEscalationComment(iss, pf), ActionEscalate, pf.Message, "", "")
				continue
			}
			if pf.ExecutionMode != "" && pf.ExecutionMode != "unset" {
				if parsed, pErr := linear.ParseExecutionMode(pf.ExecutionMode); pErr == nil {
					effExecMode = parsed
				}
			}

			// Claim-before-spawn guard: re-read issue from Linear before spawning
			// to prevent duplicate spawns across hosts or concurrent ticks.
			if !opts.DryRun {
				fresh, fErr := env.Linear.GetIssue(ctx, iss.ID)
				if fErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s claim check: %v", iss.Identifier, fErr))
					continue
				}
				if fresh.CanonicalState != linear.StateReady {
					continue
				}
			}

			// Enqueue into Autopilot with orthogonal execution fields (Plan Machine owns DAG readiness).
			packet := BuildContextPacket(g, iss)
			plain := effExecMode != linear.ExecutionModeFab
			runner := autopilot.RunnerFab
			if plain {
				runner = autopilot.RunnerPlain
			}
			deliverable := autopilot.DeliverableResult
			if linear.IsPRProducingMode(effExecMode) {
				deliverable = autopilot.DeliverablePR
			}
			effMergeMode := effectiveIssueMode(iss, policy)
			stackStrategy := autopilot.StackStrategyNone
			if linear.IsPRProducingMode(effExecMode) {
				switch effMergeMode {
				case linear.MergeModeStackedPRs:
					stackStrategy = autopilot.StackStrategyStacked
				case linear.MergeModeCherryPickLadder:
					stackStrategy = autopilot.StackStrategyCherryPick
				}
			}
			autoMerge := dispatchAutoMergeForMode(policy, effExecMode, effMergeMode)
			var needsCodeFrom []string
			if stackStrategy == autopilot.StackStrategyStacked || stackStrategy == autopilot.StackStrategyCherryPick {
				needsCodeFrom = resolveNeedsCodeFrom(ctx, env, planKey, g, iss, policy, repoPath, queueByID)
				if stackStrategy == autopilot.StackStrategyStacked && len(needsCodeFrom) > 1 {
					stackStrategy = autopilot.StackStrategyCherryPick
				}
			}
			entryBase := dispatchBaseBranchForMode(policy, effExecMode, stackStrategy, needsCodeFrom)
			dispatchedBase := snapshotDispatchedBase(ctx, env, repoPath, policy, effExecMode, stackStrategy, needsCodeFrom, entryBase)
			nextSeq := 1
			if exists && prevAtt.AttemptSeq > 0 {
				nextSeq = prevAtt.AttemptSeq + 1
			}
			entry := autopilot.Entry{
				ID:              itemID,
				Repo:            repoPath,
				Base:            entryBase,
				DispatchedBase:  dispatchedBase,
				Task:            packet,
				Plain:           plain,
				Runner:          runner,
				Deliverable:     deliverable,
				NeedsCodeFrom:   needsCodeFrom,
				StackStrategy:   stackStrategy,
				AutoMerge:       &autoMerge,
				UpstreamResults: captureUpstreamResults(g, iss),
				ExecutionMode:   string(effExecMode),
				AttemptSeq:      nextSeq,
				DispatchedAt:    env.now().UTC().Format(time.RFC3339),
			}

			idx := idxByKey[iss.Identifier]
			if opts.DryRun {
				baseDetail := ""
				if entryBase != "" {
					baseDetail = ", base=" + entryBase
				}
				res.Actions = append(res.Actions, Action{
					Kind:     ActionDispatch,
					IssueKey: iss.Identifier,
					Detail:   fmt.Sprintf("would dispatch %s (runner=%s, deliverable=%s, stack=%s, auto_merge=%v%s, repo=%s, unlocks=%d)", effExecMode, runner, deliverable, stackStrategy, autoMerge, baseDetail, repoPath, ci.UnlockCount),
					Applied:  false,
				})
				res.Changed = true
				dispatchedAny = true
				capacity.Take()
				continue
			}

			stID, ok := schema.FindStateID(linear.StateInProgress)
			if !ok {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: missing In Progress state", iss.Identifier))
				continue
			}

			// A retry that cannot start must not touch local or Linear state.
			if rk != retryNone {
				var err error
				if rk == retryFinished && env.CheckRetryable != nil {
					err = env.CheckRetryable(ctx, itemID)
				} else if rk == retryDead && env.CheckDead != nil {
					err = env.CheckDead(ctx, itemID)
				}
				var stuck *autopilot.StuckError
				if errors.As(err, &stuck) {
					note := fmt.Sprintf("Escalated by Plan Machine: the retry cannot start in workspace `%s`. %s. Then retry.", env.Workspace, stuck)
					flagIssueAlert(idx, note, ActionEscalate, "retry refused: "+stuck.Error(), "", "")
					continue
				}
				if err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s retry: %v", iss.Identifier, err))
					continue
				}
				if rk == retryFinished {
					if _, dErr := env.DropRetryable(ctx, itemID); dErr != nil {
						res.Warnings = append(res.Warnings, fmt.Sprintf("%s retry: %v", iss.Identifier, dErr))
						continue
					}
				} else if rk == retryDead {
					left, dErr := env.DropDead(ctx, itemID)
					if dErr != nil {
						res.Warnings = append(res.Warnings, fmt.Sprintf("%s retry: %v", iss.Identifier, dErr))
						continue
					}
					entry.Leftover = left
				}
			}

			// Crash-safe Autopilot-first dispatch: persist locally into
			// state.yaml BEFORE moving Linear to In Progress. If Enqueue
			// fails (including ErrQueueBusy), Linear is untouched; if Linear fails
			// after Enqueue succeeds, the next tick's ActionRepairClaim heals it
			// with zero duplicate spawns.
			if env.Enqueue != nil {
				if qErr := env.Enqueue(ctx, []autopilot.Entry{entry}, effMergeMode); qErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s enqueue: %v", iss.Identifier, qErr))
					if entry.Leftover.Worktree != "" {
						res.Warnings = append(res.Warnings, fmt.Sprintf("%s retry: remove the earlier worktree %s before the next attempt", iss.Identifier, entry.Leftover.Worktree))
					}
					continue
				}
			}

			if _, uErr := env.Linear.UpdateIssueState(ctx, iss.ID, stID); uErr != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s mirror In Progress: %v", iss.Identifier, uErr))
				continue
			}

			// Refresh queue snapshot briefly to stamp @rk_win_plan_issue on the newly opened tab.
			var tabURL string
			if env.QueueSnapshot != nil {
				if freshQ, err := env.QueueSnapshot(ctx); err == nil {
					for _, qit := range freshQ {
						if qit.ID == itemID && qit.Pane != "" {
							tabURL = stampAndResolveTab(ctx, env, qit.Pane, iss.Identifier, false)
							break
						}
					}
				}
			}
			if tabURL != "" {
				_, _ = env.Linear.CreateComment(ctx, iss.ID, fmt.Sprintf("Dispatched in HexoKit workspace `%s`: %s", env.Workspace, tabURL))
			}

			g.Issues[idx].StateName = linear.StateInProgress
			g.Issues[idx].CanonicalState = linear.StateInProgress
			res.Actions = append(res.Actions, Action{
				Kind:     ActionDispatch,
				IssueKey: iss.Identifier,
				Detail:   fmt.Sprintf("dispatched %s (runner=%s, deliverable=%s, unlocks=%d)", effExecMode, runner, deliverable, ci.UnlockCount),
				Applied:  true,
				TabURL:   tabURL,
			})
			res.Changed = true
			newlyDispatched = true
			dispatchedAny = true
			capacity.Take()
		}
	}

	// ── 6. QUIESCENCE & NOTIFICATIONS ────────────────────────────────────────
	finalFrontier := linear.ComputeFrontier(g)
	res.Frontier = finalFrontier
	res.HITLQuiescent = finalFrontier.HITLQuiescent
	res.PlanComplete = finalFrontier.PlanComplete

	if !dispatchPaused {
		syncProjectStatus(ctx, env, g, finalFrontier, dispatchedAny, &res, opts.DryRun)
	}
	notifyHuman(ctx, env, planKey, g, &res, opts.DryRun)

	// If any issue moved to Done and newly unblocked work may need a follow-up
	// pass (e.g. after auto-merge or dispatch), wake the operator loop cleanly.
	if !opts.DryRun && res.Changed && env.Wake != nil && (newlyDispatched || len(finalFrontier.AIFrontier) > 0) {
		env.Wake(ctx, planTickWakeReason(planKey))
	}

	return res, nil
}

func resolveTickPlanKey(explicit operator.PlanKey, project linear.Project, rawRef string) (operator.PlanKey, error) {
	if !explicit.IsZero() {
		if !explicit.Valid() {
			return operator.PlanKey{}, fmt.Errorf("planmachine: invalid PlanKey %q:%q", explicit.Org, explicit.Project)
		}
		return explicit, nil
	}
	urlRef := linear.ParseProjectRef(project.URL)
	raw := linear.ParseProjectRef(rawRef)
	org := cmp.Or(urlRef.OrgSlug, raw.OrgSlug)
	slug := cmp.Or(strings.TrimSpace(project.SlugID), urlRef.SlugID, raw.SlugID)
	pk, err := operator.NewPlanKey(org, slug)
	if err != nil {
		return operator.PlanKey{}, fmt.Errorf("planmachine: PlanKey (org:project) is required: %w", err)
	}
	return pk, nil
}

func planTickWakeReason(plan operator.PlanKey) string {
	reason := "plan-tick:" + plan.String()
	if _, err := operator.NormalizeWakeReason(reason); err == nil {
		return reason
	}
	return "plan-tick:" + plan.Digest()
}

type retryKind int

const (
	retryNone retryKind = iota
	retryDead
	retryFinished
)

// retryKindFor classifies a Ready AI issue whose existing Autopilot attempt has
// no live pane so Tick can reset the stale entry and re-dispatch it.
func retryKindFor(iss linear.Issue, policy linear.ProjectPolicy, ap autopilot.QueueSnapshotItem, hasAP bool, panes map[string]operator.PaneInfo) retryKind {
	effMode, _ := linear.ResolveExecutionMode(iss, policy)
	if iss.CanonicalState != linear.StateReady || !linear.IsAutoDispatchedMode(effMode) || linear.IsAttentionFlagged(iss) || !hasAP {
		return retryNone
	}
	if paneAlive(ap, panes) {
		return retryNone
	}
	if ap.Done {
		return retryFinished
	}
	if len(ap.EscalatedKeys) > 0 || ap.Pane != "" {
		return retryDead
	}
	return retryNone
}

type driftDiff struct {
	upKey      string
	oldHash    string
	newHash    string
	oldSummary string
	newSummary string
}

func captureUpstreamResults(g *linear.PlanGraph, iss linear.Issue) map[string]autopilot.UpstreamResultSnapshot {
	deps := directUpstream(g, iss)
	if len(deps) == 0 {
		return nil
	}
	var out map[string]autopilot.UpstreamResultSnapshot
	for _, dep := range deps {
		if dep.Result == nil || dep.Result.Hash == "" {
			continue
		}
		if out == nil {
			out = make(map[string]autopilot.UpstreamResultSnapshot)
		}
		out[dep.Identifier] = autopilot.UpstreamResultSnapshot{
			Hash:    dep.Result.Hash,
			Summary: clipDriftSummary(dep.Result.Body),
		}
	}
	return out
}

func clipDriftSummary(body string) string {
	trimmed := strings.TrimSpace(body)
	if first, rest, ok := strings.Cut(trimmed, "\n"); ok && strings.EqualFold(strings.TrimSpace(first), "## result") {
		if r := strings.TrimSpace(rest); r != "" {
			trimmed = r
		}
	}
	return textclip.Truncate(trimmed, MaxGistBytes)
}

func detectUpstreamDrift(g *linear.PlanGraph, recorded map[string]autopilot.UpstreamResultSnapshot) []driftDiff {
	byKey := make(map[string]linear.Issue, len(g.Issues))
	for _, it := range g.Issues {
		byKey[it.Identifier] = it
	}
	keys := make([]string, 0, len(recorded))
	for k := range recorded {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var diffs []driftDiff
	for _, upKey := range keys {
		snap := recorded[upKey]
		up, ok := byKey[upKey]
		if !ok || up.Result == nil {
			diffs = append(diffs, driftDiff{
				upKey:      upKey,
				oldHash:    shortDriftHash(snap.Hash),
				newHash:    "(removed)",
				oldSummary: fallbackSummary(snap.Summary),
				newSummary: "(no ## Result present)",
			})
			continue
		}
		if up.Result.Hash != snap.Hash {
			diffs = append(diffs, driftDiff{
				upKey:      upKey,
				oldHash:    shortDriftHash(snap.Hash),
				newHash:    shortDriftHash(up.Result.Hash),
				oldSummary: fallbackSummary(snap.Summary),
				newSummary: fallbackSummary(clipDriftSummary(up.Result.Body)),
			})
		}
	}
	return diffs
}

func shortDriftHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func fallbackSummary(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(empty)"
	}
	return s
}

func formatDriftComment(issueKey string, diffs []driftDiff) string {
	var b strings.Builder
	b.WriteString(DriftCommentPrefix)
	b.WriteString("\n\n")
	for _, d := range diffs {
		fmt.Fprintf(&b, "- **%s**: `%s` -> `%s`\n  - Before: %s\n  - Now: %s\n",
			d.upKey, d.oldHash, d.newHash, d.oldSummary, d.newSummary)
	}
	fmt.Fprintf(&b, "\nRun `xk plan retry %s` to restart with the updated upstream `## Result`, or cancel this issue.", issueKey)
	return b.String()
}

func formatDriftDetail(diffs []driftDiff) string {
	keys := make([]string, 0, len(diffs))
	for _, d := range diffs {
		keys = append(keys, fmt.Sprintf("%s (%s -> %s)", d.upKey, d.oldHash, d.newHash))
	}
	return "upstream ## Result drifted: " + strings.Join(keys, ", ")
}

func resolveNeedsCodeFrom(
	ctx context.Context,
	env Env,
	planKey operator.PlanKey,
	g *linear.PlanGraph,
	iss linear.Issue,
	policy linear.ProjectPolicy,
	repoPath string,
	queueByID map[string]autopilot.QueueSnapshotItem,
) []string {
	byKey := make(map[string]linear.Issue, len(g.Issues))
	for _, item := range g.Issues {
		byKey[item.Identifier] = item
	}
	issRepo := iss.Repo
	if issRepo == "" {
		issRepo = policy.DefaultRepo
	}
	var refs []string
	seen := map[string]bool{}
	for _, bKey := range iss.BlockedBy {
		blocker, ok := byKey[bKey]
		if !ok {
			continue
		}
		bMode, _ := linear.ResolveExecutionMode(blocker, policy)
		if !linear.IsPRProducingMode(bMode) || !linear.IsEffectivelyInReviewForPolicy(blocker, policy, nil) {
			continue
		}
		bRepo := blocker.Repo
		if bRepo == "" {
			bRepo = policy.DefaultRepo
		}
		if issRepo == "" || bRepo == "" || !strings.EqualFold(issRepo, bRepo) {
			continue
		}
		branch := ""
		if ap, hasAP := queueByID[AutopilotItemID(planKey, bKey)]; hasAP && strings.TrimSpace(ap.Branch) != "" {
			branch = strings.TrimSpace(ap.Branch)
		} else if env.PR != nil {
			if pr, err := env.PR.FindIssuePR(ctx, repoPath, planKey, "", bKey); err == nil && strings.TrimSpace(pr.HeadRef) != "" {
				branch = strings.TrimSpace(pr.HeadRef)
			}
		}
		if branch != "" && !seen[branch] {
			seen[branch] = true
			refs = append(refs, branch)
		}
	}
	return refs
}

func (e Env) hasHostIdentity() bool {
	return e.IsSelfHost != nil || strings.TrimSpace(e.SelfHost) != ""
}

func (e Env) ownsHost(owner string) bool {
	if e.IsSelfHost != nil {
		return e.IsSelfHost(owner)
	}
	return strings.EqualFold(strings.TrimSpace(owner), strings.TrimSpace(e.SelfHost))
}

func resolvePrimaryTeamID(g *linear.PlanGraph) string {
	if len(g.Project.Teams) > 0 && g.Project.Teams[0].ID != "" {
		return g.Project.Teams[0].ID
	}
	for _, iss := range g.Issues {
		if iss.TeamID != "" {
			return iss.TeamID
		}
	}
	return ""
}

func effectiveIssueMode(iss linear.Issue, pol linear.ProjectPolicy) string {
	if iss.Mode != "" && iss.Mode != linear.MergeModePlain {
		return iss.Mode
	}
	if pol.MergeMode != "" && pol.MergeMode != linear.MergeModePlain {
		return pol.MergeMode
	}
	return linear.MergeModeCherryPickLadder
}

func canAutoMergePolicy(policy linear.ProjectPolicy, effMode string, pr PRInfo) bool {
	if policy.Authority != linear.AuthorityDeliver || !pr.ChecksGreen {
		return false
	}
	switch effMode {
	case linear.MergeModeMergeAuto:
		return policy.BaseBranch == "" || pr.BaseRefName == policy.BaseBranch
	case linear.MergeModeIntegrationBranch:
		return policy.BaseBranch != "" && pr.BaseRefName == policy.BaseBranch
	default:
		return false
	}
}

func canAutoMergePR(policy linear.ProjectPolicy, effMode string, pr PRInfo) bool {
	return !pr.IsDraft && canAutoMergePolicy(policy, effMode, pr)
}

// canAutoReadyDraftPR reports whether a still-Draft PR under deliver +
// merge-auto/integration-branch is safe to un-draft (`gh pr ready`) before
// auto-merging. It requires policy/mode/checks/base_branch eligibility
// (fail-closed on base_branch), a posted ## Result on Linear, and verified
// worker completion (fab ship done/skipped or finished non-fab worker) so
// in-flight apply/review/hydrate draft PRs are never un-drafted.
func canAutoReadyDraftPR(
	policy linear.ProjectPolicy,
	effMode string,
	pr PRInfo,
	iss linear.Issue,
	apItem autopilot.QueueSnapshotItem,
	hasAP bool,
	panes map[string]operator.PaneInfo,
	panesKnown bool,
	hasLivePanes bool,
) bool {
	if !pr.IsDraft || iss.Result == nil || !canAutoMergePolicy(policy, effMode, pr) {
		return false
	}
	if hasAP && apItem.Pane != "" {
		if hasLivePanes && !panesKnown {
			return false
		}
		if p, alive := panes[apItem.Pane]; alive {
			if p.Stage != "" {
				return operator.BuiltInCompleted("ship", p.Stage, p.DisplayState)
			}
			return !paneActive(p) && !operator.HasActiveSibling(p, panes)
		}
	}
	if hasAP && !apItem.Done && apItem.Runner == autopilot.RunnerFab && apItem.Stage != "" {
		return apItem.Stage == "ship" || apItem.Stage == "review-pr"
	}
	return true
}

func dispatchBaseBranchForMode(policy linear.ProjectPolicy, mode linear.ExecutionMode, stackStrategy autopilot.StackStrategy, needsCodeFrom []string) string {
	if !linear.IsPRProducingMode(mode) || policy.BaseBranch == "" {
		return ""
	}
	if stackStrategy == autopilot.StackStrategyStacked && len(needsCodeFrom) > 0 {
		return ""
	}
	return policy.BaseBranch
}

func snapshotDispatchedBase(
	ctx context.Context,
	env Env,
	repoPath string,
	policy linear.ProjectPolicy,
	mode linear.ExecutionMode,
	stackStrategy autopilot.StackStrategy,
	needsCodeFrom []string,
	entryBase string,
) string {
	if !linear.IsPRProducingMode(mode) {
		return ""
	}
	if stackStrategy == autopilot.StackStrategyStacked && len(needsCodeFrom) > 0 {
		return strings.TrimSpace(needsCodeFrom[0])
	}
	if strings.TrimSpace(entryBase) != "" {
		return strings.TrimSpace(entryBase)
	}
	if strings.TrimSpace(policy.BaseBranch) != "" {
		return strings.TrimSpace(policy.BaseBranch)
	}
	if env.DefaultBranch != nil {
		if b := strings.TrimSpace(env.DefaultBranch(ctx, repoPath)); b != "" {
			return b
		}
	}
	return resolveRepoDefaultBranch(ctx, repoPath)
}

func resolveRepoDefaultBranch(ctx context.Context, repoPath string) string {
	trimmed := strings.TrimSpace(repoPath)
	if trimmed == "" {
		return ""
	}
	info, err := os.Stat(trimmed)
	if err != nil || !info.IsDir() {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, gitInspectTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "-C", trimmed, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	ref := strings.TrimSpace(string(out))
	ref = strings.TrimPrefix(ref, "origin/")
	return strings.TrimSpace(ref)
}

func formatBaseBranchMismatchComment(pr PRInfo, dispatchedBase, policyBase string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s PR #%d (%s) targets `%s`, while plan `base_branch` is now `%s`.",
		BaseBranchMismatchCommentPrefix, pr.Number, pr.URL, pr.BaseRefName, policyBase)
	if strings.TrimSpace(dispatchedBase) != "" {
		fmt.Fprintf(&b, "\n- Dispatched base: `%s`", strings.TrimSpace(dispatchedBase))
	}
	fmt.Fprintf(&b, "\n- PR base: `%s`\n- Plan base_branch: `%s`\n\nChoose an explicit action: retarget PR #%d's base branch to `%s` on GitHub, merge it manually into `%s`, or retry with a fresh worktree against `%s`.",
		pr.BaseRefName, policyBase, pr.Number, policyBase, pr.BaseRefName, policyBase)
	return b.String()
}

func dispatchAutoMergeForMode(policy linear.ProjectPolicy, mode linear.ExecutionMode, effMode string) bool {
	if policy.Authority != linear.AuthorityDeliver || !linear.IsPRProducingMode(mode) {
		return false
	}
	return effMode == linear.MergeModeMergeAuto ||
		(effMode == linear.MergeModeIntegrationBranch && policy.BaseBranch != "")
}

func paneAlive(ap autopilot.QueueSnapshotItem, panes map[string]operator.PaneInfo) bool {
	if ap.Pane == "" {
		return false
	}
	_, ok := panes[ap.Pane]
	return ok
}

func paneActive(row operator.PaneInfo) bool {
	switch strings.ToLower(strings.TrimSpace(row.AgentState)) {
	case "idle", "stopped", "exited":
		return false
	}
	return true
}

func workerFinishedWithResult(ap autopilot.QueueSnapshotItem, hasAP bool, panes map[string]operator.PaneInfo, panesKnown, hasLivePanes bool) bool {
	if !hasAP || ap.Pane == "" {
		return true
	}
	if !hasLivePanes {
		return true
	}
	if !panesKnown {
		return false
	}
	row, alive := panes[ap.Pane]
	if !alive {
		return true
	}
	return !paneActive(row) && !operator.HasActiveSibling(row, panes)
}

func hasCanceledBlocker(g *linear.PlanGraph, iss linear.Issue) bool {
	if len(iss.BlockedBy) == 0 {
		return false
	}
	byKey := make(map[string]string, len(g.Issues))
	for _, it := range g.Issues {
		byKey[it.Identifier] = it.CanonicalState
	}
	for _, bKey := range iss.BlockedBy {
		if st := byKey[bKey]; st == linear.StateCanceled || st == linear.StateDuplicate {
			return true
		}
	}
	return false
}

// isStaleMissingResultAlert reports whether a Ready, In Progress, or legacy
// Needs Input agent issue was escalated solely for a missing ## Result and
// now carries a valid delayed ## Result with no canceled blocker and no
// upstream drift.
func isStaleMissingResultAlert(g *linear.PlanGraph, iss linear.Issue, policy linear.ProjectPolicy, apItem autopilot.QueueSnapshotItem, hasAP bool) bool {
	switch iss.CanonicalState {
	case linear.StateReady, linear.StateInProgress, linear.StateNeedsInput:
	default:
		return false
	}
	effMode, _ := linear.ResolveExecutionMode(iss, policy)
	if effMode != linear.ExecutionModeAgent {
		return false
	}
	if iss.Result == nil {
		return false
	}
	if hasCanceledBlocker(g, iss) {
		return false
	}
	if hasAP && len(apItem.UpstreamResults) > 0 && len(detectUpstreamDrift(g, apItem.UpstreamResults)) > 0 {
		return false
	}
	alertKind, latest := linear.ActiveAlert(iss.Comments)
	if alertKind != linear.AlertEscalated || latest == nil || !strings.HasPrefix(strings.TrimSpace(latest.Body), MissingResultCommentPrefix) {
		return false
	}
	alertTS := latest.CreatedAt
	if alertTS.IsZero() {
		alertTS = latest.UpdatedAt
	}
	if !iss.Result.UpdatedAt.IsZero() && !alertTS.IsZero() && iss.Result.UpdatedAt.Before(alertTS) {
		return false
	}
	return true
}

func workerFinishedWithoutResult(ap autopilot.QueueSnapshotItem, hasAP bool, panes map[string]operator.PaneInfo, panesKnown, hasLivePanes bool, now time.Time) bool {
	if !hasAP {
		return false
	}
	if hasLivePanes && !panesKnown {
		return false
	}
	if !hasLivePanes || ap.Pane == "" {
		return ap.Done
	}
	row, alive := panes[ap.Pane]
	if !alive {
		return true
	}
	return operator.PaneResultCompleted(row, panes, now)
}

func stampAndResolveTab(ctx context.Context, env Env, paneID, issueKey string, dryRun bool) string {
	if paneID == "" {
		return ""
	}
	if !dryRun && env.StampTab != nil {
		_ = env.StampTab(ctx, paneID, issueKey)
	}
	if env.TabURL != nil {
		return env.TabURL(ctx, paneID)
	}
	return ""
}

func desiredProjectStatus(rawState string, f linear.FrontierSummary, dispatchedAny bool) (linear.ProjectStatusType, linear.ProjectStatusType, bool) {
	cur, err := linear.ParseProjectStatusType(rawState)
	if err != nil {
		return "", "", false
	}
	hasActive := dispatchedAny || len(f.Running) > 0 || len(f.InReview) > 0
	//exhaustive:enforce
	switch cur {
	case linear.ProjectStatusCanceled:
		// Human override: never automatically overwrite a canceled project.
		return cur, "", false
	case linear.ProjectStatusPaused:
		// Human override: respect a manually paused project.
		return cur, "", false
	case linear.ProjectStatusBacklog, linear.ProjectStatusPlanned:
		if f.PlanComplete {
			return cur, linear.ProjectStatusCompleted, true
		}
		if hasActive || len(f.Done) > 0 {
			return cur, linear.ProjectStatusStarted, true
		}
		return cur, "", false
	case linear.ProjectStatusStarted:
		if f.PlanComplete {
			return cur, linear.ProjectStatusCompleted, true
		}
		return cur, "", false
	case linear.ProjectStatusCompleted:
		if hasActive {
			return cur, linear.ProjectStatusStarted, true
		}
		return cur, "", false
	}
	return cur, "", false
}

func syncProjectStatus(
	ctx context.Context,
	env Env,
	g *linear.PlanGraph,
	f linear.FrontierSummary,
	dispatchedAny bool,
	res *TickResult,
	dryRun bool,
) {
	cur, target, ok := desiredProjectStatus(g.Project.State, f, dispatchedAny)
	if !ok {
		return
	}
	if dryRun {
		res.Actions = append(res.Actions, Action{
			Kind:    ActionProjectStatus,
			Detail:  fmt.Sprintf("would update project status: %s -> %s", cur, target),
			Applied: false,
		})
		res.Changed = true
		return
	}
	if err := env.Linear.UpdateProjectStatus(ctx, g.Project.ID, target); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("project status %s -> %s: %v", cur, target, err))
		return
	}
	g.Project.State = string(target)
	res.Frontier.Project.State = string(target)
	res.Actions = append(res.Actions, Action{
		Kind:    ActionProjectStatus,
		Detail:  fmt.Sprintf("updated project status: %s -> %s", cur, target),
		Applied: true,
	})
	res.Changed = true
}
