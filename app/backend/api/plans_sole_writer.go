package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"grid/internal/gridstore"
	"grid/internal/linear"
	"grid/internal/planmachine"
	"grid/internal/serverruntime"
	"grid/internal/validate"
)

type planIssueWriter interface {
	PlanLinear
	CreateIssue(ctx context.Context, in linear.CreateIssueInput) (linear.Issue, error)
	CreateBlockRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	DeleteRelation(ctx context.Context, relationID string) error
}

type planTickLinearAdapter struct {
	planAnswerClient
}

func (a planTickLinearAdapter) UpdateProjectStatus(ctx context.Context, projectID string, statusType linear.ProjectStatusType) error {
	if updater, ok := a.PlanLinear.(interface {
		UpdateProjectStatus(context.Context, string, linear.ProjectStatusType) error
	}); ok {
		return updater.UpdateProjectStatus(ctx, projectID, statusType)
	}
	return nil
}

func (s *Server) resolveIssueAccountClient(ctx context.Context, explicitOrg, slug, key string) (string, PlanLinear, error) {
	if !s.useMultiAccountLinear() {
		c, err := s.planClient()
		return "", c, err
	}
	router, err := s.linearRouter()
	if err != nil {
		return "", nil, err
	}
	if slug != "" && slug != "_" {
		accountKey, _, rc, err := router.ResolveProjectClient(ctx, explicitOrg, slug)
		return accountKey, rc, err
	}
	accountKey, rc, err := router.ResolveIssueClient(ctx, explicitOrg, key)
	return accountKey, rc, err
}

func (s *Server) resolveWritableGridWorkspace(raw string) (gridstore.WorkspaceDoc, error) {
	sv := s.getGridService()
	if sv == nil {
		return gridstore.WorkspaceDoc{}, planErrorf(http.StatusInternalServerError, "grid service unavailable")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return gridstore.WorkspaceDoc{}, planErrorf(http.StatusBadRequest, "workspace is required")
	}
	if gridstore.ValidateWorkspaceID(trimmed) != nil && gridstore.ValidateWorkspaceSlug(trimmed) != nil {
		return gridstore.WorkspaceDoc{}, planErrorf(http.StatusBadRequest, "invalid workspace slug or id")
	}
	wsID, err := sv.Store().ResolveWorkspaceID(trimmed)
	if err != nil {
		if errors.Is(err, gridstore.ErrNotFound) {
			return gridstore.WorkspaceDoc{}, planErrorf(http.StatusNotFound, "no workspace %q", trimmed)
		}
		return gridstore.WorkspaceDoc{}, planErrorf(http.StatusBadRequest, "invalid workspace %q: %v", trimmed, err)
	}
	doc, err := sv.Store().ReadWorkspace(wsID)
	if err != nil {
		if errors.Is(err, gridstore.ErrNotFound) {
			return gridstore.WorkspaceDoc{}, planErrorf(http.StatusNotFound, "no workspace %q", trimmed)
		}
		return gridstore.WorkspaceDoc{}, planErrorf(http.StatusInternalServerError, "read workspace %q: %v", trimmed, err)
	}
	if doc.Protected {
		return gridstore.WorkspaceDoc{}, planErrorf(http.StatusForbidden, "workspace %q is protected", doc.Slug)
	}
	return doc, nil
}

// --- POST /api/plans/unbind ---

type planUnbindBody struct {
	Workspace string `json:"workspace"`
	Server    string `json:"server"`
}

type planUnbindResponse struct {
	Workspace    string `json:"workspace"`
	Previous     string `json:"previous"`
	OwnerCleared bool   `json:"owner_cleared"`
}

func (s *Server) handlePlanUnbind(w http.ResponseWriter, r *http.Request) {
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planUnbindBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	target := strings.TrimSpace(body.Workspace)
	if target == "" {
		target = strings.TrimSpace(body.Server)
	}
	if rejectDaemonWorkspaceCreate(w, target) {
		return
	}
	doc, err := s.resolveWritableGridWorkspace(target)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	sv := s.getGridService()
	previous := doc.PlanProject
	if previous == "" {
		writeJSON(w, http.StatusOK, planUnbindResponse{Workspace: doc.Slug})
		return
	}

	if err := sv.Store().ClearPlanProject(doc.ID); err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "clear workspace binding: %v", err))
		return
	}

	prevSlug := linear.ExtractProjectSlug(previous)
	ownerCleared := false
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	bindings, err := sv.Store().ListPlanBindings()
	stillBound := false
	if err == nil {
		for _, boundRef := range bindings {
			if linear.ExtractProjectSlug(boundRef) == prevSlug {
				stillBound = true
				break
			}
		}
	}
	if !stillBound && prevSlug != "" {
		if accountKey, _, client, cerr := s.resolvePlanClient(ctx, explicitOrg, previous); cerr == nil && client != nil {
			unlock := s.plans.locks.lock("content:" + prevSlug)
			proj, gerr := client.GetProject(ctx, prevSlug)
			if gerr == nil {
				_, isSelf := s.selfOwnerIdentity()
				if curOwner := strings.TrimSpace(proj.Policy.OwnerHost); curOwner != "" && isSelf(curOwner) {
					empty := ""
					updated := linear.UpdateProjectPolicy(proj.Content, linear.PolicyPatch{OwnerHost: &empty})
					if uerr := client.UpdateProjectContent(ctx, proj.ID, updated); uerr == nil {
						ownerCleared = true
					}
				}
			}
			s.invalidatePlanCache(accountKey, prevSlug)
			unlock()
		}
	}
	s.NotifyPlansChanged(prevSlug)
	writeJSON(w, http.StatusOK, planUnbindResponse{
		Workspace:    doc.Slug,
		Previous:     previous,
		OwnerCleared: ownerCleared,
	})
}

// --- POST /api/plans/tick & POST /api/plans/{id}/tick ---

type planTickBody struct {
	Workspace  string `json:"workspace"`
	Server     string `json:"server"`
	DryRun     bool   `json:"dry_run"`
	MaxWorkers int    `json:"max_workers"`
}

func (s *Server) handlePlanTick(w http.ResponseWriter, r *http.Request) {
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	rawID := ""
	if rawParam := strings.TrimSpace(chi.URLParam(r, "id")); rawParam != "" {
		rawID = rawParam
	}
	if rawID != "" {
		validated, vok := planIDParam(w, r)
		if !vok {
			return
		}
		rawID = validated
	}

	var body planTickBody
	if !decodePlanBody(w, r, &body, true) {
		return
	}
	if body.MaxWorkers < 0 {
		writeError(w, http.StatusBadRequest, "max_workers must be >= 0")
		return
	}

	sv := s.getGridService()
	if sv == nil {
		writeError(w, http.StatusInternalServerError, "grid service unavailable")
		return
	}

	wsTarget := strings.TrimSpace(body.Workspace)
	if wsTarget == "" {
		wsTarget = strings.TrimSpace(body.Server)
	}
	if wsTarget == "" && rawID != "" {
		// Resolve single bound workspace for this plan when omitted.
		bindings, err := sv.Store().ListPlanBindings()
		if err != nil {
			s.writePlanError(w, planErrorf(http.StatusInternalServerError, "list bindings: %v", err))
			return
		}
		wantSlug := linear.ExtractProjectSlug(rawID)
		var matched []string
		for ws, bound := range bindings {
			if linear.ExtractProjectSlug(bound) == wantSlug {
				matched = append(matched, ws)
			}
		}
		slices.Sort(matched)
		if len(matched) == 1 {
			wsTarget = matched[0]
		} else if len(matched) > 1 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("multiple workspaces bound to %s (%s); specify workspace", wantSlug, strings.Join(matched, ", ")))
			return
		}
	}
	if wsTarget == "" {
		writeError(w, http.StatusBadRequest, "workspace is required")
		return
	}
	if rejectDaemonWorkspaceCreate(w, wsTarget) {
		return
	}
	doc, err := s.resolveWritableGridWorkspace(wsTarget)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	projectRef := rawID
	if projectRef == "" {
		projectRef = strings.TrimSpace(doc.PlanProject)
		if projectRef == "" {
			writeError(w, http.StatusConflict, fmt.Sprintf("workspace %q has no bound plan", doc.Slug))
			return
		}
	}

	ctx, cancel := planContext(r, planKickTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, projectRef)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	planKey, kerr := serverruntime.ResolvePlanKeyFromContext(accountKey, "", projectRef, ref.SlugID)
	if kerr != nil || accountKey == "" || accountKey == linear.LegacyOAuthAccountSlug || accountKey == linear.LegacyKeyAccountSlug {
		if proj, perr := client.GetProject(ctx, ref.SlugID); perr == nil {
			if resolved, rerr := serverruntime.ResolvePlanKeyFromContext(accountKey, proj.URL, projectRef, proj.SlugID); rerr == nil {
				planKey = resolved
				kerr = nil
			}
		}
	}
	if kerr != nil {
		s.writePlanError(w, planErrorf(http.StatusBadRequest, "resolve plan key: %v", kerr))
		return
	}

	unlock, err := s.LockPlanTick(ctx, planKey)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusConflict, "%v", err))
		return
	}
	defer unlock()

	if !body.DryRun {
		s.invalidatePlanCache(accountKey, ref.SlugID)
	}
	statePath, err := s.operatorStatePath(ctx, doc.Slug)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "resolve operator state path: %v", err))
		return
	}

	selfHost, isSelf := s.selfOwnerIdentity()
	env, err := serverruntime.BuildGridPlanMachineEnv(ctx, serverruntime.GridPlanEnvOptions{
		Service:    sv,
		Workspace:  doc.Slug,
		PlanKey:    planKey,
		StatePath:  statePath,
		DryRun:     body.DryRun,
		Origin:     s.CanonicalOrigin(),
		Linear:     planTickLinearAdapter{planAnswerClient{client, s}},
		Dedupe:     s.planNotifyDedupe(),
		SelfHost:   selfHost,
		IsSelfHost: isSelf,
		Notify:     s.Notify,
		Wake: func(_ context.Context, reason string) {
			s.wakePlanWorkspaces([]string{doc.Slug}, reason)
		},
	})
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "build plan env: %v", err))
		return
	}

	res, err := planmachine.Tick(ctx, env, ref.SlugID, planmachine.TickOptions{
		DryRun:     body.DryRun,
		MaxWorkers: body.MaxWorkers,
	})
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if res.Changed && !body.DryRun {
		s.invalidatePlanCache(accountKey, ref.SlugID)
		s.NotifyPlansChanged(ref.SlugID)
	}
	writeJSON(w, http.StatusOK, res)
}

// --- POST /api/plans/{id}/issues/{key}/retry ---

type planRetryBody struct {
	Hint string `json:"hint"`
}

type planRetryResponse struct {
	Issue         string `json:"issue"`
	State         string `json:"state"`
	HintCommentID string `json:"hint_comment_id,omitempty"`
	planWakes
}

func (s *Server) handlePlanRetry(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planRetryBody
	if !decodePlanBody(w, r, &body, true) {
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	// Re-fetch fresh issue state before mutating.
	iss, err := findPlanIssue(g, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	freshIss, ferr := client.GetIssue(ctx, iss.Identifier)
	if ferr == nil {
		iss = freshIss
	}
	if linear.ActorForKind(iss.Kind) != linear.ActorAI {
		s.writePlanError(w, planErrorf(http.StatusConflict, "%s is %q (not an AI-owned issue); only build, research, or prototype issues can be retried", key, iss.Kind))
		return
	}
	switch iss.CanonicalState {
	case linear.StateDone, linear.StateCanceled, linear.StateDuplicate:
		s.writePlanError(w, planErrorf(http.StatusConflict, "%s is %s (terminal); cannot retry a closed issue", key, iss.CanonicalState))
		return
	}

	var hintCommentID string
	hint := strings.TrimSpace(body.Hint)
	commentBody := linear.RetryCommentPrefix + "."
	if hint != "" {
		commentBody = linear.RetryHintCommentPrefix + " " + hint
	}
	cm, cerr := client.CreateComment(ctx, iss.ID, commentBody)
	if cerr != nil {
		s.writePlanError(w, cerr)
		return
	}
	if hint != "" {
		hintCommentID = cm.ID
	}

	err = planmachine.MoveIssue(ctx, planAnswerClient{client, s}, iss, linear.StateReady)
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	woke := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, "plan-retry:"+iss.Identifier)
	s.NotifyPlansChanged(g.Project.SlugID)
	writeJSON(w, http.StatusOK, planRetryResponse{
		Issue:         iss.Identifier,
		State:         linear.StateReady,
		HintCommentID: hintCommentID,
		planWakes:     woke,
	})
}

// --- POST /api/plans/{id}/issues/{key}/result ---

type planResultBody struct {
	Result string `json:"result"`
}

type planResultResponse struct {
	Issue     string `json:"issue"`
	CommentID string `json:"comment_id"`
	Body      string `json:"body"`
	planWakes
}

func (s *Server) handlePlanResult(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, ok := planIDParam(w, r)
		if !ok {
			return
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planResultBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Result) == "" {
		writeError(w, http.StatusBadRequest, "result summary must not be empty")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	formatted := linear.FormatResultComment(body.Result)
	cm, err := client.CreateComment(ctx, iss.ID, formatted)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	var woke planWakes
	if rawID != "_" {
		s.invalidatePlanCache(accountKey, rawID)
		if proj, perr := client.GetProject(ctx, rawID); perr == nil {
			woke = s.wakeBoundWorkspaces(ctx, accountKey, proj, "plan-result:"+iss.Identifier)
			s.NotifyPlansChanged(proj.SlugID)
		}
	} else {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
	}
	writeJSON(w, http.StatusOK, planResultResponse{
		Issue:     iss.Identifier,
		CommentID: cm.ID,
		Body:      cm.Body,
		planWakes: woke,
	})
}

// --- POST /api/plans/{id}/propose ---

type planProposeBody struct {
	Title     string   `json:"title"`
	Kind      string   `json:"kind"`
	Repo      string   `json:"repo"`
	Parent    string   `json:"parent"`
	Desc      string   `json:"desc"`
	Blocks    []string `json:"blocks"`
	BlockedBy []string `json:"blocked_by"`
}

type planProposeResponse struct {
	Issue       linear.Issue `json:"issue"`
	Parent      string       `json:"parent,omitempty"`
	Blocks      []string     `json:"blocks"`
	BlockedBy   []string     `json:"blocked_by"`
	RelationIDs []string     `json:"relation_ids"`
}

func (s *Server) handlePlanPropose(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planProposeBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Title) == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	normKind := strings.ToLower(strings.TrimSpace(body.Kind))
	if normKind != "" && linear.ActorForKind(normKind) == "" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid kind %q (valid: build, research, prototype, decision, gate)", body.Kind))
		return
	}
	normParent := strings.ToUpper(strings.TrimSpace(body.Parent))
	if normParent != "" {
		if msg := validate.ValidateIssueKey(normParent); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	blocks, err := normalizePlanEdgeKeys(body.Blocks)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	blockedBy, err := normalizePlanEdgeKeys(body.BlockedBy)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, k := range blocks {
		if slices.Contains(blockedBy, k) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("contradictory edges: %s cannot be in both blocks and blocked_by", k))
			return
		}
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support issue creation")
		return
	}
	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if len(proj.Teams) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("project %s has no associated team", proj.SlugID))
		return
	}
	teamID := proj.Teams[0].ID
	schema, err := planAnswerClient{client, s}.GetTeamSchema(ctx, teamID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	backlogID, sok := schema.FindStateID(linear.StateBacklog)
	if !sok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("workflow state %q not found on team %s", linear.StateBacklog, schema.TeamKey))
		return
	}

	in := linear.CreateIssueInput{
		TeamID:      teamID,
		ProjectID:   proj.ID,
		Title:       strings.TrimSpace(body.Title),
		Description: body.Desc,
		StateID:     backlogID,
	}
	if normKind != "" {
		if lID, lok := schema.FindGroupedLabelID("kind", normKind); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label kind:%s not found on team %s", normKind, schema.TeamKey))
			return
		}
	}
	if repo := strings.TrimSpace(body.Repo); repo != "" {
		if lID, lok := schema.FindGroupedLabelID("repo", repo); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label repo:%s not found on team %s", repo, schema.TeamKey))
			return
		}
	}

	resolved := map[string]linear.Issue{}
	resolveIssue := func(key string) (linear.Issue, error) {
		if iss, cached := resolved[key]; cached {
			return iss, nil
		}
		iss, gerr := client.GetIssue(ctx, key)
		if gerr != nil {
			return linear.Issue{}, gerr
		}
		resolved[key] = iss
		return iss, nil
	}
	if normParent != "" {
		pIss, perr := resolveIssue(normParent)
		if perr != nil {
			s.writePlanError(w, perr)
			return
		}
		in.ParentID = pIss.ID
	}
	for _, k := range blocks {
		if _, rerr := resolveIssue(k); rerr != nil {
			s.writePlanError(w, rerr)
			return
		}
	}
	for _, k := range blockedBy {
		if _, rerr := resolveIssue(k); rerr != nil {
			s.writePlanError(w, rerr)
			return
		}
	}

	created, err := writer.CreateIssue(ctx, in)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	relIDs := make([]string, 0, len(blocks)+len(blockedBy))
	for _, k := range blocks {
		relID, rerr := writer.CreateBlockRelation(ctx, created.ID, resolved[k].ID)
		if rerr != nil {
			s.invalidatePlanCache(accountKey, proj.SlugID)
			s.writePlanError(w, rerr)
			return
		}
		relIDs = append(relIDs, relID)
	}
	for _, k := range blockedBy {
		relID, rerr := writer.CreateBlockRelation(ctx, resolved[k].ID, created.ID)
		if rerr != nil {
			s.invalidatePlanCache(accountKey, proj.SlugID)
			s.writePlanError(w, rerr)
			return
		}
		relIDs = append(relIDs, relID)
	}

	s.invalidatePlanCache(accountKey, proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	if blocks == nil {
		blocks = []string{}
	}
	if blockedBy == nil {
		blockedBy = []string{}
	}
	writeJSON(w, http.StatusOK, planProposeResponse{
		Issue:       created,
		Parent:      normParent,
		Blocks:      blocks,
		BlockedBy:   blockedBy,
		RelationIDs: relIDs,
	})
}

func normalizePlanEdgeKeys(raw []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			trimmed := strings.ToUpper(strings.TrimSpace(part))
			if trimmed == "" {
				continue
			}
			if msg := validate.ValidateIssueKey(trimmed); msg != "" {
				return nil, errors.New(msg)
			}
			if !seen[trimmed] {
				seen[trimmed] = true
				out = append(out, trimmed)
			}
		}
	}
	return out, nil
}

// --- POST /api/plans/{id}/issues/create ---

type planIssueCreateBody struct {
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Repo   string `json:"repo"`
	State  string `json:"state"`
	Parent string `json:"parent"`
	Desc   string `json:"desc"`
}

func (s *Server) handlePlanIssueCreate(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planIssueCreateBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Title) == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support issue creation")
		return
	}
	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if len(proj.Teams) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("project %s has no associated team", proj.SlugID))
		return
	}
	teamID := proj.Teams[0].ID
	schema, err := planAnswerClient{client, s}.GetTeamSchema(ctx, teamID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	state := strings.TrimSpace(body.State)
	if state == "" {
		state = linear.StateBacklog
	}
	stID, sok := schema.FindStateID(state)
	if !sok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("workflow state %q not found on team %s", state, schema.TeamKey))
		return
	}
	in := linear.CreateIssueInput{
		TeamID:      teamID,
		ProjectID:   proj.ID,
		Title:       strings.TrimSpace(body.Title),
		Description: body.Desc,
		StateID:     stID,
	}
	if kind := strings.ToLower(strings.TrimSpace(body.Kind)); kind != "" {
		if lID, lok := schema.FindGroupedLabelID("kind", kind); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label kind:%s not found on team %s", kind, schema.TeamKey))
			return
		}
	}
	if repo := strings.TrimSpace(body.Repo); repo != "" {
		if lID, lok := schema.FindGroupedLabelID("repo", repo); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label repo:%s not found on team %s", repo, schema.TeamKey))
			return
		}
	}
	if parentKey := strings.ToUpper(strings.TrimSpace(body.Parent)); parentKey != "" {
		if msg := validate.ValidateIssueKey(parentKey); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		parent, perr := client.GetIssue(ctx, parentKey)
		if perr != nil {
			s.writePlanError(w, perr)
			return
		}
		in.ParentID = parent.ID
	}

	created, err := writer.CreateIssue(ctx, in)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	s.invalidatePlanCache(accountKey, proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	writeJSON(w, http.StatusOK, created)
}

// --- POST /api/plans/{id}/issues/{key}/comment ---

type planCommentBody struct {
	Text string `json:"text"`
}

func (s *Server) handlePlanIssueComment(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, ok := planIDParam(w, r)
		if !ok {
			return
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planCommentBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeError(w, http.StatusBadRequest, "comment text must not be empty")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	cm, err := client.CreateComment(ctx, iss.ID, body.Text)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if rawID != "_" {
		s.invalidatePlanCache(accountKey, rawID)
		s.NotifyPlansChanged(linear.ExtractProjectSlug(rawID))
	} else {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issue":      iss.Identifier,
		"comment_id": cm.ID,
	})
}

// --- POST /api/plans/{id}/issues/{key}/block & unblock ---

type planBlockEdgeBody struct {
	Target string `json:"target"`
}

func (s *Server) handlePlanIssueBlock(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueBlockEdge(w, r, true)
}

func (s *Server) handlePlanIssueUnblock(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueBlockEdge(w, r, false)
}

func (s *Server) handlePlanIssueBlockEdge(w http.ResponseWriter, r *http.Request, add bool) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, ok := planIDParam(w, r)
		if !ok {
			return
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planBlockEdgeBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	targetKey := strings.ToUpper(strings.TrimSpace(body.Target))
	if msg := validate.ValidateIssueKey(targetKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support block relations")
		return
	}
	src, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if add {
		dst, derr := client.GetIssue(ctx, targetKey)
		if derr != nil {
			s.writePlanError(w, derr)
			return
		}
		relID, rerr := writer.CreateBlockRelation(ctx, src.ID, dst.ID)
		if rerr != nil {
			s.writePlanError(w, rerr)
			return
		}
		if rawID != "_" {
			s.invalidatePlanCache(accountKey, rawID)
			s.NotifyPlansChanged(linear.ExtractProjectSlug(rawID))
		} else {
			s.invalidatePlanCache(accountKey, "")
			s.NotifyPlansChanged("")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"relation_id": relID,
			"blocker":     src.Identifier,
			"blocked":     dst.Identifier,
		})
		return
	}

	var relID string
	for _, rel := range src.BlockRelationIDs {
		if strings.EqualFold(rel.TargetKey, targetKey) {
			relID = rel.ID
			break
		}
	}
	if relID == "" {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no blocks edge found from %s to %s", src.Identifier, targetKey))
		return
	}
	if err := writer.DeleteRelation(ctx, relID); err != nil {
		s.writePlanError(w, err)
		return
	}
	if rawID != "_" {
		s.invalidatePlanCache(accountKey, rawID)
		s.NotifyPlansChanged(linear.ExtractProjectSlug(rawID))
	} else {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed":     true,
		"relation_id": relID,
		"blocker":     src.Identifier,
		"blocked":     targetKey,
	})
}

// --- POST /api/plans/{id}/map ---

type planMapUpdateBody struct {
	Decision string `json:"decision"`
	Gist     string `json:"gist"`
}

func (s *Server) handlePlanMapUpdate(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planMapUpdateBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	decisionKey := strings.ToUpper(strings.TrimSpace(body.Decision))
	if msg := validate.ValidateIssueKey(decisionKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if strings.TrimSpace(body.Gist) == "" {
		writeError(w, http.StatusBadRequest, "gist is required")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	unlock := s.plans.locks.lock("content:" + ref.SlugID)
	defer unlock()

	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := client.GetIssue(ctx, decisionKey)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	updated := linear.AppendDecisionToMap(proj.Content, iss.Identifier, iss.Title, iss.URL, body.Gist)
	if err := client.UpdateProjectContent(ctx, proj.ID, updated); err != nil {
		s.invalidatePlanCache(accountKey, proj.SlugID)
		s.writePlanError(w, err)
		return
	}
	s.invalidatePlanCache(accountKey, proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	writeJSON(w, http.StatusOK, map[string]any{
		"project_slug": proj.SlugID,
		"decision":     iss.Identifier,
		"updated":      true,
	})
}

// --- GET /api/plans/issues/{key} ---

func (s *Server) handlePlanIssueShow(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()
	_, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, "_", key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, iss)
}
