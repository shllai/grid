package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
	"grid/internal/serverruntime"
	"grid/internal/validate"
)

type planIssueLabelWriter interface {
	UpdateIssueLabels(ctx context.Context, issueID string, labelIDs []string) (linear.Issue, error)
}

type planClaimBody struct {
	TabID string `json:"tab_id,omitempty"`
	OpID  string `json:"op_id,omitempty"`
}

type planClaimResponse struct {
	planmachine.ClaimOperatorResult
	OpID             string `json:"op_id,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay,omitempty"`
	planWakes
}

type planReportBody struct {
	Status        string   `json:"status"`
	Evidence      string   `json:"evidence,omitempty"`
	MissingChecks []string `json:"missing_checks,omitempty"`
	TabID         string   `json:"tab_id,omitempty"`
	OpID          string   `json:"op_id,omitempty"`
}

type planReportResponse struct {
	planmachine.ReportOperatorResult
	OpID             string `json:"op_id,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay,omitempty"`
	planWakes
}

type planIssueModeBody struct {
	Mode string `json:"mode"`
}

type planIssueModeResponse struct {
	Issue         string               `json:"issue"`
	ExecutionMode linear.ExecutionMode `json:"execution_mode"`
	Labels        []string             `json:"labels,omitempty"`
	planWakes
}

func writeOperatorModeError(w http.ResponseWriter, s *Server, err error) {
	var ome *planmachine.OperatorModeError
	if errors.As(err, &ome) {
		writeErrorCode(w, ome.Status, string(ome.Code), ome.Msg)
		return
	}
	s.writePlanError(w, err)
}

func (s *Server) resolveOperatorClaimContext(ctx context.Context, explicitOrg, rawID, key string) (
	accountKey string,
	client PlanLinear,
	proj linear.Project,
	planKey operator.PlanKey,
	opTabID string,
	hostID string,
	statePath string,
	err error,
) {
	if rawID == "_" {
		accountKey, client, err = s.resolveIssueAccountClient(ctx, explicitOrg, "_", key)
		if err != nil {
			return
		}
		var iss linear.Issue
		iss, err = client.GetIssue(ctx, key)
		if err != nil {
			return
		}
		projRef := cmp.Or(iss.ProjectSlug, iss.ProjectID)
		if projRef == "" {
			err = planErrorf(http.StatusBadRequest, "issue %s has no Linear project; pass plan id", iss.Identifier)
			return
		}
		proj, err = client.GetProject(ctx, projRef)
		if err != nil {
			return
		}
	} else {
		var g *linear.PlanGraph
		accountKey, client, g, err = s.loadPlanAccount(ctx, explicitOrg, rawID)
		if err != nil {
			return
		}
		proj = g.Project
	}

	planKey, err = serverruntime.ResolvePlanKeyFromContext(accountKey, proj.URL, rawID, proj.SlugID)
	if err != nil {
		err = planErrorf(http.StatusBadRequest, "resolve plan key: %v", err)
		return
	}

	if pb := s.PlanBindingsService(); pb != nil {
		if b, ok, berr := pb.GetBinding(ctx, planKey.String()); berr == nil && ok {
			opTabID = strings.TrimSpace(b.OperatorTabID)
		}
		if hid, herr := pb.HostID(ctx); herr == nil {
			hostID = hid
		}
	}
	if sv := s.getGridService(); sv != nil && hostID == "" {
		if hid, herr := sv.HostID(ctx); herr == nil {
			hostID = hid
		}
	}
	if hostID == "" {
		hostID = operator.DefaultServer
	}
	if sp, serr := s.operatorStatePath(ctx, hostID); serr == nil && sp != "" {
		statePath = sp
	} else {
		statePath = s.operatorStatePathForHandoff()
	}
	if statePath == "" {
		err = planErrorf(http.StatusInternalServerError, "operator state path unavailable")
		return
	}
	return
}

func parsePlanOrWildcardIssueParams(w http.ResponseWriter, r *http.Request) (rawID, key string, ok bool) {
	rawID = strings.TrimSpace(chi.URLParam(r, "id"))
	key = strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, vok := planIDParam(w, r)
		if !vok {
			return "", "", false
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return "", "", false
	}
	return rawID, strings.ToUpper(key), true
}

// handlePlanClaim serves POST /api/plans/{id}/issues/{key}/claim.
func (s *Server) handlePlanClaim(w http.ResponseWriter, r *http.Request) {
	rawID, key, ok := parsePlanOrWildcardIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planClaimBody
	if !decodePlanBodyStrict(w, r, &body, true) {
		return
	}
	body.TabID = strings.TrimSpace(body.TabID)
	body.OpID = strings.TrimSpace(body.OpID)

	exec, replayHandled := s.beginPlanOp(w, r, "plan.claim", rawID+":"+key, body.OpID, body)
	if replayHandled {
		return
	}
	defer exec.cleanupOnPanic()

	failOp := func(err error) {
		exec.abort(err)
		writeOperatorModeError(w, s, err)
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, proj, planKey, opTabID, hostID, statePath, err := s.resolveOperatorClaimContext(ctx, explicitOrg, rawID, key)
	if err != nil {
		failOp(err)
		return
	}

	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	selfHost, isSelf := s.selfOwnerIdentity()
	res, err := planmachine.ClaimOperatorIssue(ctx, planmachine.ClaimOperatorInput{
		Linear:        planTickLinearAdapter{planAnswerClient{client, s}},
		StatePath:     statePath,
		Workspace:     hostID,
		PlanKey:       planKey,
		ProjectRef:    proj.SlugID,
		IssueKey:      key,
		OperatorTabID: opTabID,
		CallerTabID:   body.TabID,
		SelfHost:      selfHost,
		IsSelfHost:    isSelf,
		Now:           s.now,
	})
	if err != nil {
		failOp(err)
		return
	}

	s.invalidatePlanCache(accountKey, proj.SlugID)
	woke := s.wakeBoundWorkspaces(ctx, accountKey, proj, "plan-claim:"+res.Issue)
	s.NotifyPlansChanged(proj.SlugID)

	resp := planClaimResponse{
		ClaimOperatorResult: res,
		OpID:                execOpID(exec),
		planWakes:           woke,
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePlanReport serves POST /api/plans/{id}/issues/{key}/report.
func (s *Server) handlePlanReport(w http.ResponseWriter, r *http.Request) {
	rawID, key, ok := parsePlanOrWildcardIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planReportBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	body.Status = strings.TrimSpace(body.Status)
	body.TabID = strings.TrimSpace(body.TabID)
	body.OpID = strings.TrimSpace(body.OpID)

	status, serr := operator.ParseOperatorReportStatus(body.Status)
	if serr != nil {
		writeErrorCode(w, http.StatusBadRequest, string(planmachine.OpModeErrInvalidInput), serr.Error())
		return
	}

	exec, replayHandled := s.beginPlanOp(w, r, "plan.report", rawID+":"+key, body.OpID, body)
	if replayHandled {
		return
	}
	defer exec.cleanupOnPanic()

	failOp := func(err error) {
		exec.abort(err)
		writeOperatorModeError(w, s, err)
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, proj, planKey, opTabID, _, statePath, err := s.resolveOperatorClaimContext(ctx, explicitOrg, rawID, key)
	if err != nil {
		failOp(err)
		return
	}

	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	selfHost, isSelf := s.selfOwnerIdentity()
	res, err := planmachine.ReportOperatorIssue(ctx, planmachine.ReportOperatorInput{
		Linear:        planTickLinearAdapter{planAnswerClient{client, s}},
		StatePath:     statePath,
		PlanKey:       planKey,
		ProjectRef:    proj.SlugID,
		IssueKey:      key,
		OperatorTabID: opTabID,
		CallerTabID:   body.TabID,
		Status:        status,
		Evidence:      body.Evidence,
		MissingChecks: body.MissingChecks,
		SelfHost:      selfHost,
		IsSelfHost:    isSelf,
		Now:           s.now,
	})
	s.invalidatePlanCache(accountKey, proj.SlugID)
	if err != nil {
		s.NotifyPlansChanged(proj.SlugID)
		failOp(err)
		return
	}

	woke := s.wakeBoundWorkspaces(ctx, accountKey, proj, "plan-report:"+res.Issue)
	s.NotifyPlansChanged(proj.SlugID)

	resp := planReportResponse{
		ReportOperatorResult: res,
		OpID:                 execOpID(exec),
		planWakes:            woke,
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePlanIssueMode serves POST /api/plans/{id}/issues/{key}/mode.
func (s *Server) handlePlanIssueMode(w http.ResponseWriter, r *http.Request) {
	rawID, key, ok := parsePlanOrWildcardIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planIssueModeBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	mode, err := linear.ParseExecutionMode(body.Mode)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueLabelWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support label updates")
		return
	}

	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	schema, err := planAnswerClient{client, s}.GetTeamSchema(ctx, iss.TeamID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	newExecID, ok := schema.FindGroupedLabelID("exec", string(mode))
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("label exec:%s not found on team %s (run `grid plan init`)", mode, cmp.Or(schema.TeamKey, iss.TeamKey)))
		return
	}

	labelIDs := rebuildIssueLabelsForMode(iss, schema, newExecID)
	updated, err := writer.UpdateIssueLabels(ctx, iss.ID, labelIDs)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	projSlug := cmp.Or(updated.ProjectSlug, iss.ProjectSlug)
	if rawID != "_" {
		projSlug = cmp.Or(projSlug, linear.ExtractProjectSlug(rawID))
	}
	s.invalidatePlanCache(accountKey, projSlug)
	var woke planWakes
	if projSlug != "" {
		if proj, perr := client.GetProject(ctx, projSlug); perr == nil {
			woke = s.wakeBoundWorkspaces(ctx, accountKey, proj, "plan-mode:"+updated.Identifier)
			s.NotifyPlansChanged(proj.SlugID)
		} else {
			s.NotifyPlansChanged(projSlug)
		}
	} else {
		s.NotifyPlansChanged("")
	}

	writeJSON(w, http.StatusOK, planIssueModeResponse{
		Issue:         updated.Identifier,
		ExecutionMode: mode,
		Labels:        updated.Labels,
		planWakes:     woke,
	})
}

func rebuildIssueLabelsForMode(iss linear.Issue, schema linear.TeamSchema, newExecID string) []string {
	isDroppedExecLabel := func(l linear.Label) bool {
		if strings.EqualFold(l.ParentName, "exec") {
			return true
		}
		if strings.EqualFold(l.ParentName, "mode") {
			if _, err := linear.ParseExecutionMode(l.Name); err == nil {
				return true
			}
		}
		return false
	}

	droppedIDs := map[string]bool{}
	for _, l := range schema.Labels {
		if isDroppedExecLabel(l) && l.ID != "" {
			droppedIDs[l.ID] = true
		}
	}

	seen := map[string]bool{}
	var out []string
	addID := func(id string) {
		if id == "" || droppedIDs[id] || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}

	if len(iss.LabelIDs) > 0 {
		for _, id := range iss.LabelIDs {
			addID(id)
		}
	} else {
		for _, raw := range iss.Labels {
			if group, name, hasColon := strings.Cut(raw, ":"); hasColon {
				if strings.EqualFold(group, "exec") {
					continue
				}
				if strings.EqualFold(group, "mode") {
					if _, err := linear.ParseExecutionMode(name); err == nil {
						continue
					}
				}
				if id, ok := schema.FindGroupedLabelID(group, name); ok {
					addID(id)
				}
				continue
			}
			for _, l := range schema.Labels {
				if l.ParentName == "" && !l.IsGroup && strings.EqualFold(l.Name, raw) {
					addID(l.ID)
					break
				}
			}
		}
	}

	if !slices.Contains(out, newExecID) {
		out = append(out, newExecID)
	}
	return out
}
