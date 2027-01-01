package planmachine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"grid/internal/autopilot"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/validate"
)

// OperatorModeErrorCode classifies claim/report protocol failures for HTTP and
// CLI error mapping.
type OperatorModeErrorCode string

const (
	OpModeErrInvalidInput       OperatorModeErrorCode = "invalid_input"
	OpModeErrWrongMode          OperatorModeErrorCode = "wrong_execution_mode"
	OpModeErrOperatorUnassigned OperatorModeErrorCode = "operator_unassigned"
	OpModeErrOperatorMismatch   OperatorModeErrorCode = "operator_tab_mismatch"
	OpModeErrIssueBlocked       OperatorModeErrorCode = "issue_blocked"
	OpModeErrIssueTerminal      OperatorModeErrorCode = "issue_terminal"
	OpModeErrOwnerHost          OperatorModeErrorCode = "owner_host_mismatch"
	OpModeErrClaimConflict      OperatorModeErrorCode = "claim_conflict"
	OpModeErrUnclaimed          OperatorModeErrorCode = "claim_missing"
	OpModeErrClaimReleased      OperatorModeErrorCode = "claim_released"
	OpModeErrEvidenceFailed     OperatorModeErrorCode = "evidence_verification_failed"
	OpModeErrNotFound           OperatorModeErrorCode = "not_found"
)

// OperatorModeError is a typed protocol error returned by ClaimOperatorIssue
// and ReportOperatorIssue.
type OperatorModeError struct {
	Code   OperatorModeErrorCode
	Status int
	Msg    string
}

func (e *OperatorModeError) Error() string { return e.Msg }

func opModeErr(code OperatorModeErrorCode, status int, format string, args ...any) *OperatorModeError {
	return &OperatorModeError{
		Code:   code,
		Status: status,
		Msg:    fmt.Sprintf(format, args...),
	}
}

// ClaimOperatorInput configures ClaimOperatorIssue.
type ClaimOperatorInput struct {
	Linear        LinearClient
	StatePath     string
	Workspace     string
	PlanKey       operator.PlanKey
	ProjectRef    string
	IssueKey      string
	OperatorTabID string
	CallerTabID   string
	SelfHost      string
	IsSelfHost    func(string) bool
	Now           func() time.Time
}

// ClaimOperatorResult is the structured receipt of ClaimOperatorIssue.
type ClaimOperatorResult struct {
	Issue         string `json:"issue"`
	PlanKey       string `json:"plan_key"`
	OperatorTabID string `json:"operator_tab_id"`
	AttemptSeq    int    `json:"attempt_seq"`
	ClaimedAt     string `json:"claimed_at"`
	State         string `json:"state"`
	CommentID     string `json:"comment_id,omitempty"`
	AlreadyActive bool   `json:"already_active,omitempty"`
}

// ClaimOperatorIssue accepts an operator-mode issue for the assigned Plan
// Operator Tab, persisting the claim durably in operator/state.yaml BEFORE
// transitioning Linear to In Progress.
func ClaimOperatorIssue(ctx context.Context, in ClaimOperatorInput) (ClaimOperatorResult, error) {
	if in.Linear == nil {
		return ClaimOperatorResult{}, errors.New("planmachine: Linear client is required")
	}
	if strings.TrimSpace(in.StatePath) == "" {
		return ClaimOperatorResult{}, errors.New("planmachine: operator state path is required")
	}
	if !in.PlanKey.Valid() {
		return ClaimOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid plan key %q:%q", in.PlanKey.Org, in.PlanKey.Project)
	}
	key := strings.ToUpper(strings.TrimSpace(in.IssueKey))
	if msg := validate.ValidateIssueKey(key); msg != "" {
		return ClaimOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "%s", msg)
	}
	opTabID := strings.TrimSpace(in.OperatorTabID)
	if opTabID == "" {
		return ClaimOperatorResult{}, opModeErr(OpModeErrOperatorUnassigned, http.StatusConflict, "plan %s has no assigned Plan Operator Tab", in.PlanKey.String())
	}
	if err := gridv2.ValidateTabID(opTabID); err != nil {
		return ClaimOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid operator tab id %q: %v", opTabID, err)
	}
	callerTabID := strings.TrimSpace(in.CallerTabID)
	if callerTabID != "" {
		if err := gridv2.ValidateTabID(callerTabID); err != nil {
			return ClaimOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid caller tab id %q: %v", callerTabID, err)
		}
		if callerTabID != opTabID {
			return ClaimOperatorResult{}, opModeErr(OpModeErrOperatorMismatch, http.StatusConflict, "tab %s is not the assigned Plan Operator Tab (%s) for %s", callerTabID, opTabID, in.PlanKey.String())
		}
	}

	projRef := cmp.Or(strings.TrimSpace(in.ProjectRef), in.PlanKey.Project)
	g, err := in.Linear.GetProjectGraph(ctx, projRef)
	if err != nil {
		return ClaimOperatorResult{}, err
	}
	if err := checkOwnerHostFence(g.Project, in.SelfHost, in.IsSelfHost); err != nil {
		return ClaimOperatorResult{}, err
	}

	iss, found := findIssueInGraph(g, key)
	if !found {
		return ClaimOperatorResult{}, opModeErr(OpModeErrNotFound, http.StatusNotFound, "issue %s is not in plan %s", key, g.Project.SlugID)
	}
	if fresh, ferr := in.Linear.GetIssue(ctx, iss.ID); ferr == nil {
		iss = fresh
	}

	effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
	if effMode != linear.ExecutionModeOperator {
		modeLabel := string(effMode)
		if modeLabel == "" {
			modeLabel = "unset"
		}
		return ClaimOperatorResult{}, opModeErr(OpModeErrWrongMode, http.StatusBadRequest, "issue %s has execution mode %q (claim requires operator mode)", iss.Identifier, modeLabel)
	}

	switch iss.CanonicalState {
	case linear.StateDone, linear.StateCanceled, linear.StateDuplicate:
		return ClaimOperatorResult{}, opModeErr(OpModeErrIssueTerminal, http.StatusConflict, "issue %s is %s (terminal)", iss.Identifier, iss.CanonicalState)
	}

	f := linear.ComputeFrontier(g)
	for _, ci := range f.HumanFrontier {
		if ci.Issue.Identifier == iss.Identifier && len(ci.CanceledBlockers) > 0 {
			return ClaimOperatorResult{}, opModeErr(OpModeErrIssueBlocked, http.StatusConflict, "issue %s has canceled blocker(s): %s", iss.Identifier, strings.Join(ci.CanceledBlockers, ", "))
		}
	}
	for _, ci := range f.Blocked {
		if ci.Issue.Identifier == iss.Identifier {
			return ClaimOperatorResult{}, opModeErr(OpModeErrIssueBlocked, http.StatusConflict, "issue %s is blocked by %s", iss.Identifier, strings.Join(ci.UnmetBlockers, ", "))
		}
	}

	nowFn := in.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	nowStr := nowFn().UTC().Format(time.RFC3339)
	itemID := AutopilotItemID(in.PlanKey, iss.Identifier)
	upstream := captureUpstreamResults(g, iss)

	var (
		attemptSeq    int
		claimedAt     string
		alreadyActive bool
	)
	ws := cmp.Or(strings.TrimSpace(in.Workspace), operator.DefaultServer)
	if err := operator.Mutate(in.StatePath, func(st *operator.State) error {
		idx := operator.IndexOfAttempt(st.Attempts, itemID)
		if idx < 0 {
			attemptSeq = 1
			claimedAt = nowStr
			a := operator.Attempt{
				ID:              itemID,
				Workspace:       ws,
				PlanKey:         in.PlanKey,
				IssueKey:        iss.Identifier,
				ExecutionMode:   string(linear.ExecutionModeOperator),
				AttemptSeq:      attemptSeq,
				DispatchedAt:    nowStr,
				OperatorTabID:   opTabID,
				ClaimedAt:       claimedAt,
				Escalated:       map[string]interface{}{},
				UpstreamResults: upstream,
				AddedAt:         nowStr,
				UpdatedAt:       nowStr,
			}
			if verr := operator.ValidateAttempt(a); verr != nil {
				return verr
			}
			st.Attempts = append(st.Attempts, a)
			return nil
		}

		a := &st.Attempts[idx]
		if a.IsDone() {
			return opModeErr(OpModeErrIssueTerminal, http.StatusConflict, "issue %s attempt is already Done", iss.Identifier)
		}
		if a.OperatorTabID != "" && a.ClaimReleasedAt == "" {
			if a.OperatorTabID == opTabID {
				alreadyActive = true
				attemptSeq = max(a.AttemptSeq, 1)
				claimedAt = cmp.Or(a.ClaimedAt, nowStr)
				return nil
			}
			return opModeErr(OpModeErrClaimConflict, http.StatusConflict, "issue %s is already claimed by operator tab %s", iss.Identifier, a.OperatorTabID)
		}

		// Reconcile released/stale claim cleanly onto the newly claiming Operator Tab.
		attemptSeq = max(a.AttemptSeq, 0) + 1
		claimedAt = nowStr
		a.Workspace = ws
		a.ExecutionMode = string(linear.ExecutionModeOperator)
		a.AttemptSeq = attemptSeq
		a.DispatchedAt = nowStr
		a.OperatorTabID = opTabID
		a.ClaimedAt = claimedAt
		a.ClaimReleasedAt = ""
		a.ClaimReleasedReason = ""
		a.ReportStatus = ""
		a.ReportEvidence = ""
		a.ReportMissingChecks = nil
		a.ReportedAt = ""
		a.ReportAttemptSeq = 0
		a.Escalated = map[string]interface{}{}
		a.UpstreamResults = upstream
		a.UpdatedAt = nowStr
		return nil
	}); err != nil {
		return ClaimOperatorResult{}, err
	}

	var commentID string
	if !alreadyActive {
		note := fmt.Sprintf("Claimed by Plan Operator (`%s`, attempt #%d).", opTabID, attemptSeq)
		if cm, cerr := in.Linear.CreateComment(ctx, iss.ID, note); cerr == nil {
			commentID = cm.ID
		}
	}
	if iss.CanonicalState != linear.StateInProgress {
		teamID := cmp.Or(iss.TeamID, resolvePrimaryTeamID(g))
		if teamID == "" {
			return ClaimOperatorResult{}, fmt.Errorf("issue %s has no Linear team", iss.Identifier)
		}
		schema, serr := in.Linear.GetTeamSchema(ctx, teamID)
		if serr != nil {
			return ClaimOperatorResult{}, serr
		}
		stID, ok := schema.FindStateID(linear.StateInProgress)
		if !ok {
			return ClaimOperatorResult{}, &MissingStateError{TeamKey: cmp.Or(schema.TeamKey, iss.TeamKey), State: linear.StateInProgress}
		}
		if _, uerr := in.Linear.UpdateIssueState(ctx, iss.ID, stID); uerr != nil {
			return ClaimOperatorResult{}, uerr
		}
	}

	return ClaimOperatorResult{
		Issue:         iss.Identifier,
		PlanKey:       in.PlanKey.String(),
		OperatorTabID: opTabID,
		AttemptSeq:    attemptSeq,
		ClaimedAt:     claimedAt,
		State:         linear.StateInProgress,
		CommentID:     commentID,
		AlreadyActive: alreadyActive,
	}, nil
}

// ReportOperatorInput configures ReportOperatorIssue.
type ReportOperatorInput struct {
	Linear        LinearClient
	StatePath     string
	PlanKey       operator.PlanKey
	ProjectRef    string
	IssueKey      string
	OperatorTabID string
	CallerTabID   string
	Status        operator.OperatorReportStatus
	Evidence      string
	MissingChecks []string
	SelfHost      string
	IsSelfHost    func(string) bool
	Now           func() time.Time
}

// ReportOperatorResult is the structured receipt of ReportOperatorIssue.
type ReportOperatorResult struct {
	Issue         string                        `json:"issue"`
	PlanKey       string                        `json:"plan_key"`
	OperatorTabID string                        `json:"operator_tab_id"`
	AttemptSeq    int                           `json:"attempt_seq"`
	Status        operator.OperatorReportStatus `json:"status"`
	State         string                        `json:"state"`
	Verified      bool                          `json:"verified"`
	VerdictReason string                        `json:"verdict_reason,omitempty"`
	Evidence      string                        `json:"evidence,omitempty"`
	MissingChecks []string                      `json:"missing_checks,omitempty"`
	CommentID     string                        `json:"comment_id,omitempty"`
	ReportedAt    string                        `json:"reported_at"`
}

// ReportOperatorIssue records a Plan Operator `--pass` or `--hold` report for
// an actively claimed operator-mode issue. `--pass` writes evidence before
// running VerifyCompletionEvidence and transitioning Linear to Done; `--hold`
// records missing checks and posts an Operator Hold alert without setting DoneAt.
func ReportOperatorIssue(ctx context.Context, in ReportOperatorInput) (ReportOperatorResult, error) {
	if in.Linear == nil {
		return ReportOperatorResult{}, errors.New("planmachine: Linear client is required")
	}
	if strings.TrimSpace(in.StatePath) == "" {
		return ReportOperatorResult{}, errors.New("planmachine: operator state path is required")
	}
	if !in.PlanKey.Valid() {
		return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid plan key %q:%q", in.PlanKey.Org, in.PlanKey.Project)
	}
	key := strings.ToUpper(strings.TrimSpace(in.IssueKey))
	if msg := validate.ValidateIssueKey(key); msg != "" {
		return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "%s", msg)
	}
	status, err := operator.ParseOperatorReportStatus(string(in.Status))
	if err != nil {
		return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "%s", err.Error())
	}

	evidence := strings.TrimSpace(in.Evidence)
	missingChecks := normalizeMissingChecks(in.MissingChecks)
	if status == operator.OperatorReportPass && evidence == "" {
		return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "--pass requires non-empty evidence")
	}
	if status == operator.OperatorReportHold && evidence == "" && len(missingChecks) == 0 {
		return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "--hold requires a reason or at least one --missing check")
	}

	opTabID := strings.TrimSpace(in.OperatorTabID)
	if opTabID == "" {
		return ReportOperatorResult{}, opModeErr(OpModeErrOperatorUnassigned, http.StatusConflict, "plan %s has no assigned Plan Operator Tab", in.PlanKey.String())
	}
	if err := gridv2.ValidateTabID(opTabID); err != nil {
		return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid operator tab id %q: %v", opTabID, err)
	}
	callerTabID := strings.TrimSpace(in.CallerTabID)
	if callerTabID != "" {
		if err := gridv2.ValidateTabID(callerTabID); err != nil {
			return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid caller tab id %q: %v", callerTabID, err)
		}
		if callerTabID != opTabID {
			return ReportOperatorResult{}, opModeErr(OpModeErrOperatorMismatch, http.StatusConflict, "tab %s is not the assigned Plan Operator Tab (%s) for %s", callerTabID, opTabID, in.PlanKey.String())
		}
	}

	projRef := cmp.Or(strings.TrimSpace(in.ProjectRef), in.PlanKey.Project)
	g, err := in.Linear.GetProjectGraph(ctx, projRef)
	if err != nil {
		return ReportOperatorResult{}, err
	}
	if err := checkOwnerHostFence(g.Project, in.SelfHost, in.IsSelfHost); err != nil {
		return ReportOperatorResult{}, err
	}

	iss, found := findIssueInGraph(g, key)
	if !found {
		return ReportOperatorResult{}, opModeErr(OpModeErrNotFound, http.StatusNotFound, "issue %s is not in plan %s", key, g.Project.SlugID)
	}
	if fresh, ferr := in.Linear.GetIssue(ctx, iss.ID); ferr == nil {
		iss = fresh
	}

	effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
	if effMode != linear.ExecutionModeOperator {
		modeLabel := string(effMode)
		if modeLabel == "" {
			modeLabel = "unset"
		}
		return ReportOperatorResult{}, opModeErr(OpModeErrWrongMode, http.StatusBadRequest, "issue %s has execution mode %q (report requires operator mode)", iss.Identifier, modeLabel)
	}
	switch iss.CanonicalState {
	case linear.StateDone, linear.StateCanceled, linear.StateDuplicate:
		return ReportOperatorResult{}, opModeErr(OpModeErrIssueTerminal, http.StatusConflict, "issue %s is %s (terminal)", iss.Identifier, iss.CanonicalState)
	}

	itemID := AutopilotItemID(in.PlanKey, iss.Identifier)
	st, err := operator.Load(in.StatePath)
	if err != nil {
		return ReportOperatorResult{}, err
	}
	idx := operator.IndexOfAttempt(st.Attempts, itemID)
	if idx < 0 {
		return ReportOperatorResult{}, opModeErr(OpModeErrUnclaimed, http.StatusConflict, "issue %s has no active claim; run `grid plan claim %s` first", iss.Identifier, iss.Identifier)
	}
	att := st.Attempts[idx]
	if err := validateActiveOperatorClaim(att, iss.Identifier, opTabID); err != nil {
		return ReportOperatorResult{}, err
	}

	nowFn := in.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	nowStr := now.Format(time.RFC3339)

	//exhaustive:enforce
	switch status {
	case operator.OperatorReportPass:
		// 1. Write canonical ## Result evidence comment to Linear BEFORE state/Done.
		resultBody := linear.FormatResultComment(fmt.Sprintf("%s\n\n_Plan Operator (`%s`, attempt #%d)_", evidence, opTabID, att.AttemptSeq))
		cm, cerr := in.Linear.CreateComment(ctx, iss.ID, resultBody)
		if cerr != nil {
			return ReportOperatorResult{}, cerr
		}
		if cm.Body == "" {
			cm.Body = resultBody
		}
		if cm.CreatedAt.IsZero() {
			cm.CreatedAt = now
		}
		if cm.UpdatedAt.IsZero() {
			cm.UpdatedAt = cm.CreatedAt
		}
		iss.Comments = append(iss.Comments, cm)
		iss.Result = linear.ExtractResult(iss.Comments)

		// 2. Persist pass report durably in operator/state.yaml under lock.
		var snapItem autopilot.QueueSnapshotItem
		if merr := operator.Mutate(in.StatePath, func(fresh *operator.State) error {
			fIdx := operator.IndexOfAttempt(fresh.Attempts, itemID)
			if fIdx < 0 {
				return opModeErr(OpModeErrUnclaimed, http.StatusConflict, "issue %s claim disappeared", iss.Identifier)
			}
			fa := &fresh.Attempts[fIdx]
			if verr := validateActiveOperatorClaim(*fa, iss.Identifier, opTabID); verr != nil {
				return verr
			}
			if fa.AttemptSeq != att.AttemptSeq {
				return opModeErr(OpModeErrClaimConflict, http.StatusConflict, "issue %s was reclaimed (attempt #%d -> #%d)", iss.Identifier, att.AttemptSeq, fa.AttemptSeq)
			}
			fa.ReportStatus = operator.OperatorReportPass
			fa.ReportEvidence = evidence
			fa.ReportMissingChecks = nil
			fa.ReportedAt = nowStr
			fa.ReportAttemptSeq = fa.AttemptSeq
			fa.UpdatedAt = nowStr
			snapItem = queueSnapshotFromAttempt(*fa)
			return nil
		}); merr != nil {
			return ReportOperatorResult{}, merr
		}

		// 3. Central current-attempt evidence verification BEFORE writing Done.
		verdict := VerifyCompletionEvidence(g, iss, linear.ExecutionModeOperator, EvidenceContext{
			PlanKey:       in.PlanKey,
			Policy:        g.Project.Policy,
			Attempt:       &snapItem,
			OperatorTabID: opTabID,
			Now:           now,
		})
		out := ReportOperatorResult{
			Issue:         iss.Identifier,
			PlanKey:       in.PlanKey.String(),
			OperatorTabID: opTabID,
			AttemptSeq:    snapItem.AttemptSeq,
			Status:        operator.OperatorReportPass,
			State:         iss.CanonicalState,
			Verified:      verdict.OK,
			VerdictReason: verdict.Reason,
			Evidence:      evidence,
			CommentID:     cm.ID,
			ReportedAt:    nowStr,
		}
		if !verdict.OK {
			if len(snapItem.UpstreamResults) > 0 {
				if drifts := detectUpstreamDrift(g, snapItem.UpstreamResults); len(drifts) > 0 {
					_, _ = in.Linear.CreateComment(ctx, iss.ID, formatDriftComment(iss.Identifier, drifts))
				}
			}
			return out, opModeErr(OpModeErrEvidenceFailed, http.StatusConflict, "completion evidence rejected for %s: %s", iss.Identifier, verdict.Reason)
		}

		// 4. Move Linear to Done first, then record DoneAt in state.yaml.
		teamID := cmp.Or(iss.TeamID, resolvePrimaryTeamID(g))
		if teamID == "" {
			return out, fmt.Errorf("issue %s has no Linear team", iss.Identifier)
		}
		schema, serr := in.Linear.GetTeamSchema(ctx, teamID)
		if serr != nil {
			return out, serr
		}
		stID, ok := schema.FindStateID(linear.StateDone)
		if !ok {
			return out, &MissingStateError{TeamKey: cmp.Or(schema.TeamKey, iss.TeamKey), State: linear.StateDone}
		}
		if _, uerr := in.Linear.UpdateIssueState(ctx, iss.ID, stID); uerr != nil {
			return out, uerr
		}
		_ = operator.Mutate(in.StatePath, func(fresh *operator.State) error {
			fIdx := operator.IndexOfAttempt(fresh.Attempts, itemID)
			if fIdx < 0 {
				return nil
			}
			fa := &fresh.Attempts[fIdx]
			if fa.AttemptSeq == snapItem.AttemptSeq && !fa.IsDone() {
				doneAt := nowStr
				fa.DoneAt = &doneAt
				fa.UpdatedAt = nowStr
			}
			return nil
		})
		out.State = linear.StateDone
		return out, nil

	case operator.OperatorReportHold:
		var holdSeq int
		if merr := operator.Mutate(in.StatePath, func(fresh *operator.State) error {
			fIdx := operator.IndexOfAttempt(fresh.Attempts, itemID)
			if fIdx < 0 {
				return opModeErr(OpModeErrUnclaimed, http.StatusConflict, "issue %s has no active claim", iss.Identifier)
			}
			fa := &fresh.Attempts[fIdx]
			if verr := validateActiveOperatorClaim(*fa, iss.Identifier, opTabID); verr != nil {
				return verr
			}
			if fa.AttemptSeq != att.AttemptSeq {
				return opModeErr(OpModeErrClaimConflict, http.StatusConflict, "issue %s was reclaimed (attempt #%d -> #%d)", iss.Identifier, att.AttemptSeq, fa.AttemptSeq)
			}
			fa.ReportStatus = operator.OperatorReportHold
			fa.ReportEvidence = evidence
			fa.ReportMissingChecks = append([]string(nil), missingChecks...)
			fa.ReportedAt = nowStr
			fa.ReportAttemptSeq = fa.AttemptSeq
			fa.UpdatedAt = nowStr
			holdSeq = fa.AttemptSeq
			return nil
		}); merr != nil {
			return ReportOperatorResult{}, merr
		}

		holdBody := formatOperatorHoldComment(opTabID, holdSeq, evidence, missingChecks)
		cm, cerr := in.Linear.CreateComment(ctx, iss.ID, holdBody)
		if cerr != nil {
			return ReportOperatorResult{}, cerr
		}

		return ReportOperatorResult{
			Issue:         iss.Identifier,
			PlanKey:       in.PlanKey.String(),
			OperatorTabID: opTabID,
			AttemptSeq:    holdSeq,
			Status:        operator.OperatorReportHold,
			State:         iss.CanonicalState,
			Verified:      false,
			Evidence:      evidence,
			MissingChecks: missingChecks,
			CommentID:     cm.ID,
			ReportedAt:    nowStr,
		}, nil
	}

	return ReportOperatorResult{}, opModeErr(OpModeErrInvalidInput, http.StatusBadRequest, "invalid report status %q", status)
}

func validateActiveOperatorClaim(att operator.Attempt, issueKey, expectedTabID string) error {
	if att.IsDone() {
		return opModeErr(OpModeErrIssueTerminal, http.StatusConflict, "issue %s attempt is already Done", issueKey)
	}
	if att.ClaimReleasedAt != "" || att.OperatorTabID == "" {
		reason := cmp.Or(att.ClaimReleasedReason, "released")
		return opModeErr(OpModeErrClaimReleased, http.StatusConflict, "operator claim for %s was released (%s); reclaim with `grid plan claim %s`", issueKey, reason, issueKey)
	}
	if att.OperatorTabID != expectedTabID {
		return opModeErr(OpModeErrOperatorMismatch, http.StatusConflict, "issue %s is claimed by tab %s, not assigned Plan Operator Tab %s", issueKey, att.OperatorTabID, expectedTabID)
	}
	return nil
}

func formatOperatorHoldComment(tabID string, seq int, reason string, missing []string) string {
	var parts []string
	if reason != "" {
		parts = append(parts, reason)
	}
	if len(missing) > 0 {
		parts = append(parts, "missing checks: "+strings.Join(missing, ", "))
	}
	if len(parts) == 0 {
		parts = append(parts, "verification checks incomplete")
	}
	return fmt.Sprintf("%s %s (`%s`, attempt #%d). Re-report with `--pass` once satisfied or `grid plan retry` to requeue.",
		linear.OperatorHoldCommentPrefix, strings.Join(parts, "; "), tabID, seq)
}

func normalizeMissingChecks(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	return out
}

func findIssueInGraph(g *linear.PlanGraph, key string) (linear.Issue, bool) {
	if g == nil {
		return linear.Issue{}, false
	}
	for _, iss := range g.Issues {
		if strings.EqualFold(iss.Identifier, key) {
			return iss, true
		}
	}
	return linear.Issue{}, false
}

func checkOwnerHostFence(proj linear.Project, selfHost string, isSelfHost func(string) bool) error {
	owner := strings.TrimSpace(proj.Policy.OwnerHost)
	if owner == "" || (isSelfHost == nil && strings.TrimSpace(selfHost) == "") {
		return nil
	}
	env := Env{SelfHost: selfHost, IsSelfHost: isSelfHost}
	if env.ownsHost(owner) {
		return nil
	}
	return opModeErr(OpModeErrOwnerHost, http.StatusConflict, "plan %s is owned by host %q (this host: %q)", proj.SlugID, owner, strings.TrimSpace(selfHost))
}

func queueSnapshotFromAttempt(a operator.Attempt) autopilot.QueueSnapshotItem {
	keys := make([]string, 0, len(a.Escalated))
	for k := range a.Escalated {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return autopilot.QueueSnapshotItem{
		ID:                  a.ID,
		Workspace:           a.Workspace,
		PlanKey:             a.PlanKey,
		IssueKey:            a.IssueKey,
		Repo:                a.Repo,
		Done:                a.IsDone(),
		EscalatedKeys:       keys,
		UpstreamResults:     operator.CloneUpstreamResults(a.UpstreamResults),
		ExecutionMode:       a.ExecutionMode,
		AttemptSeq:          a.AttemptSeq,
		DispatchedAt:        a.DispatchedAt,
		OperatorTabID:       a.OperatorTabID,
		ClaimedAt:           a.ClaimedAt,
		ClaimReleasedAt:     a.ClaimReleasedAt,
		ClaimReleasedReason: a.ClaimReleasedReason,
		ReportStatus:        a.ReportStatus,
		ReportEvidence:      a.ReportEvidence,
		ReportMissingChecks: append([]string(nil), a.ReportMissingChecks...),
		ReportedAt:          a.ReportedAt,
		ReportAttemptSeq:    a.ReportAttemptSeq,
		AddedAt:             a.AddedAt,
	}
}
