package api

// plans_execution_host.go — whole-plan execution host selection and switching.
// Reuses Linear ## Policy owner_host fencing and workspace plan bindings so
// only the chosen host owns the plan.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/serverruntime"
	"grid/internal/validate"
)

const (
	planPeerReadMaxBytes  = 512 * 1024
	planPeerWriteMaxBytes = 64 * 1024
	planPeerProbeTimeout  = 8 * time.Second
	planPeerBindTimeout   = 20 * time.Second
	planPeerNoticeTimeout = 4 * time.Second
)

type planExecutionHostOption struct {
	HostID       string `json:"host_id,omitempty"`
	Name         string `json:"name"`
	URL          string `json:"url,omitempty"`
	CanonicalURL string `json:"canonical_url,omitempty"`
	IsLocal      bool   `json:"is_local"`
	Configured   bool   `json:"configured"`
}

type planExecutionHostView struct {
	Current             string                    `json:"current"`
	OwnerHost           string                    `json:"owner_host,omitempty"`
	LocalHost           string                    `json:"local_host"`
	IsLocal             bool                      `json:"is_local"`
	ActiveWorkers       []string                  `json:"active_workers"`
	LocalActiveAttempts []string                  `json:"local_active_attempts,omitempty"`
	Hosts               []planExecutionHostOption `json:"hosts"`
}

type planExecutionHostBody struct {
	Host      string `json:"host"`
	Workspace string `json:"workspace,omitempty"`
	OpID      string `json:"op_id,omitempty"`
}

type planExecutionHostResponse struct {
	ProjectSlug      string                `json:"project_slug"`
	OwnerHost        string                `json:"owner_host"`
	PreviousOwner    string                `json:"previous_owner,omitempty"`
	Workspace        string                `json:"workspace"`
	Policy           linear.ProjectPolicy  `json:"policy"`
	ExecutionHost    planExecutionHostView `json:"execution_host"`
	OpID             string                `json:"op_id,omitempty"`
	IdempotentReplay bool                  `json:"idempotent_replay,omitempty"`
}

type remoteExecutionHost struct {
	HostID string
	Name   string
	URL    string
}

func (s *Server) loadRemoteHosts() []remoteExecutionHost {
	hPath, err := s.hostsPath()
	if err != nil {
		s.logger.Warn("execution host: resolve hosts.yaml path failed", "err", err)
		return nil
	}
	hf, err := hosts.Load(hPath)
	if err != nil {
		s.logger.Warn("execution host: load hosts.yaml failed", "err", err)
		return nil
	}
	selfCanon := s.canonicalURL()
	selfOrigins := s.selfOrigins()
	selfID := s.selfHostID(context.Background())
	out := make([]remoteExecutionHost, 0, len(hf.Hosts))
	for _, h := range hf.Hosts {
		if (selfID != "" && h.HostID == selfID) || hosts.IsSelf(h.URL, "", selfCanon, selfOrigins) {
			continue
		}
		out = append(out, remoteExecutionHost{
			HostID: h.HostID,
			Name:   hf.DisplayName(h),
			URL:    h.URL,
		})
	}
	return out
}

func hostOriginShortLabel(rawOrigin string) string {
	if rawOrigin == "" {
		return ""
	}
	u, err := url.Parse(rawOrigin)
	if err != nil {
		return ""
	}
	return hosts.ShortHostLabel(u.Hostname())
}

func remoteHostMatchesOwner(h remoteExecutionHost, owner string) bool {
	trimmed := strings.TrimSpace(owner)
	if trimmed == "" {
		return false
	}
	if h.HostID != "" && trimmed == h.HostID {
		return true
	}
	if strings.EqualFold(h.Name, trimmed) {
		return true
	}
	shortOwner := hosts.ShortHostLabel(trimmed)
	for _, cand := range []string{h.Name, hostOriginShortLabel(h.URL)} {
		if cand != "" && (strings.EqualFold(cand, trimmed) || (shortOwner != "" && strings.EqualFold(cand, shortOwner))) {
			return true
		}
	}
	if norm, err := hosts.NormalizeOrigin(trimmed); err == nil {
		if norm == h.URL {
			return true
		}
	}
	return false
}

func (s *Server) planLocalActiveAttempts(accountKey string, g *linear.PlanGraph, localWorkspaces []string) []string {
	wsTargets := localWorkspaces
	if len(wsTargets) == 0 && s.isGridMultiPlanHost() {
		if sv := s.getGridService(); sv != nil {
			if hid, err := sv.HostID(context.Background()); err == nil && hid != "" {
				wsTargets = []string{hid}
			}
		}
	}
	if len(wsTargets) == 0 {
		return nil
	}
	attempts, err := s.planOperatorAttempts()
	if err != nil {
		return nil
	}
	planKey, hasPlanKey := serverruntime.ResolvePlanKeyFromContext(accountKey, g.Project.URL, "", g.Project.SlugID)
	issueKeys := make(map[string]bool, len(g.Issues))
	for _, iss := range g.Issues {
		issueKeys[iss.Identifier] = true
	}
	seen := make(map[string]bool)
	for _, att := range attempts {
		if att.IsDone() || att.Skipped || len(att.Escalated) > 0 {
			continue
		}
		if !slices.Contains(wsTargets, att.Workspace) {
			continue
		}
		attPlan := att.PlanKey
		key := strings.TrimSpace(att.IssueKey)
		if pk, parsedKey, ok := operator.ParseAttemptID(att.ID); ok {
			if attPlan.IsZero() {
				attPlan = pk
			}
			if key == "" {
				key = parsedKey
			}
		}
		// Strictly scope active-attempt check to THIS plan so sibling plans on
		// the same host Workspace never block handoff.
		if attPlan.Project != "" && g.Project.SlugID != "" && !strings.EqualFold(attPlan.Project, g.Project.SlugID) {
			continue
		}
		if hasPlanKey == nil && !attPlan.IsZero() && attPlan.Org != "" && planKey.Org != "" && !strings.EqualFold(attPlan.Org, planKey.Org) && attPlan != planKey {
			continue
		}
		if key != "" && issueKeys[key] {
			seen[key] = true
		}
	}
	out := make([]string, 0, len(seen))
	for key := range seen {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

func (s *Server) planActiveWorkers(accountKey string, g *linear.PlanGraph, board planBoard, localWorkspaces []string) ([]string, []string) {
	seen := make(map[string]bool)
	for _, ci := range board.frontier.Running {
		seen[ci.Issue.Identifier] = true
	}
	localAttempts := s.planLocalActiveAttempts(accountKey, g, localWorkspaces)
	for _, key := range localAttempts {
		seen[key] = true
	}
	out := make([]string, 0, len(seen))
	for key := range seen {
		out = append(out, key)
	}
	slices.Sort(out)
	return out, localAttempts
}

func (s *Server) buildPlanExecutionHostView(accountKey string, g *linear.PlanGraph, board planBoard, localWorkspaces []string) *planExecutionHostView {
	selfHost, isSelf := s.selfOwnerIdentity()
	localName := cmp.Or(selfHost, "local")
	remoteHosts := s.loadRemoteHosts()

	options := make([]planExecutionHostOption, 0, 1+len(remoteHosts))
	options = append(options, planExecutionHostOption{
		HostID:       s.selfHostID(context.Background()),
		Name:         localName,
		CanonicalURL: s.canonicalURL(),
		IsLocal:      true,
		Configured:   true,
	})
	for _, h := range remoteHosts {
		options = append(options, planExecutionHostOption{
			HostID:     h.HostID,
			Name:       h.Name,
			URL:        h.URL,
			IsLocal:    false,
			Configured: true,
		})
	}

	owner := strings.TrimSpace(g.Project.Policy.OwnerHost)
	current := localName
	currentIsLocal := true
	if owner != "" && !isSelf(owner) {
		currentIsLocal = false
		matched := false
		for _, h := range remoteHosts {
			if remoteHostMatchesOwner(h, owner) {
				current = h.Name
				matched = true
				break
			}
		}
		if !matched {
			current = owner
			options = append(options, planExecutionHostOption{
				Name:       owner,
				IsLocal:    false,
				Configured: false,
			})
		}
	}

	activeWorkers, localAttempts := s.planActiveWorkers(accountKey, g, board, localWorkspaces)
	return &planExecutionHostView{
		Current:             current,
		OwnerHost:           owner,
		LocalHost:           localName,
		IsLocal:             currentIsLocal,
		ActiveWorkers:       activeWorkers,
		LocalActiveAttempts: localAttempts,
		Hosts:               options,
	}
}

func isDaemonServerName(name string) bool {
	return name == activeDaemonServerName() || name == "rk-daemon" || name == "grid-daemon"
}

// pickEligibleWorkspace chooses a live non-daemon workspace on targetHost for
// this plan without disturbing any workspace bound to a different plan.
func pickEligibleWorkspace(
	hostName string,
	explicit string,
	liveServers []string,
	boundToThis []string,
	boundToOther map[string]bool,
	preferredNames []string,
	defaultRepo string,
) (string, error) {
	liveUser := make([]string, 0, len(liveServers))
	for _, srv := range liveServers {
		if srv == "" || isDaemonServerName(srv) {
			continue
		}
		liveUser = append(liveUser, srv)
	}
	slices.Sort(liveUser)

	if explicit != "" {
		if !slices.Contains(liveUser, explicit) {
			return "", planErrorf(
				http.StatusConflict,
				"destination host %q is not prepared: workspace %q is not running on %q",
				hostName, explicit, hostName,
			)
		}
		if boundToOther[explicit] {
			return "", planErrorf(
				http.StatusConflict,
				"destination host %q is not prepared: workspace %q is already bound to another plan",
				hostName, explicit,
			)
		}
		return explicit, nil
	}

	// Reuse a live workspace already bound to this plan on targetHost.
	for _, ws := range boundToThis {
		if slices.Contains(liveUser, ws) {
			return ws, nil
		}
	}

	unbound := make([]string, 0, len(liveUser))
	for _, srv := range liveUser {
		if !boundToOther[srv] {
			unbound = append(unbound, srv)
		}
	}
	if len(unbound) == 0 {
		if len(liveUser) == 0 {
			return "", planErrorf(
				http.StatusConflict,
				"destination host %q is not prepared: no running workspace is available on %q (start a workspace on %q first)",
				hostName, hostName, hostName,
			)
		}
		return "", planErrorf(
			http.StatusConflict,
			"destination host %q is not prepared: all running workspaces on %q are bound to other plans (start or unbind a workspace on %q first)",
			hostName, hostName, hostName,
		)
	}

	for _, pref := range preferredNames {
		for _, cand := range unbound {
			if strings.EqualFold(cand, pref) {
				return cand, nil
			}
		}
	}
	if repo := strings.TrimSpace(defaultRepo); repo != "" {
		for _, cand := range unbound {
			if strings.EqualFold(cand, repo) {
				return cand, nil
			}
		}
	}
	return unbound[0], nil
}

type peerErrorBody struct {
	Error string `json:"error"`
}

func readPeerErrorMessage(body []byte, status int) string {
	var pe peerErrorBody
	if json.Unmarshal(body, &pe) == nil && strings.TrimSpace(pe.Error) != "" {
		return strings.TrimSpace(pe.Error)
	}
	if s := strings.TrimSpace(string(body)); s != "" {
		if len(s) > 200 {
			s = s[:200]
		}
		return s
	}
	return http.StatusText(status)
}

func (s *Server) peerJSONRequest(ctx context.Context, method, fullURL string, reqBody any, maxBytes int64, dst any) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPost {
		req.Header.Set(HeaderAPIVersion, strconv.Itoa(APIVersionCurrent))
	}
	resp, err := s.hostsClient().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if int64(len(raw)) > maxBytes {
		return resp.StatusCode, nil, fmt.Errorf("response exceeded %d bytes", maxBytes)
	}
	if resp.StatusCode == http.StatusOK && dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			return resp.StatusCode, raw, fmt.Errorf("invalid JSON response: %w", err)
		}
	}
	return resp.StatusCode, raw, nil
}

type peerPlanDetail struct {
	Workspaces    []string               `json:"workspaces"`
	ExecutionHost *planExecutionHostView `json:"execution_host,omitempty"`
}

type peerServerEntry struct {
	Name string `json:"name"`
}

type peerPlanRow struct {
	SlugID     string   `json:"slug_id"`
	OrgSlug    string   `json:"org_slug,omitempty"`
	Workspaces []string `json:"workspaces"`
}

type peerPlanList struct {
	Configured bool          `json:"configured"`
	Plans      []peerPlanRow `json:"plans"`
}

func (s *Server) listRemotePeerWorkspaces(ctx context.Context, peer remoteExecutionHost) ([]string, bool, error) {
	// Prefer Grid's SQLite workspace list (GET /api/grid/workspace); fall back to
	// legacy /api/servers only when the peer returns 404 or 503.
	gridCtx, gridCancel := context.WithTimeout(ctx, planPeerProbeTimeout)
	var gridWS struct {
		Workspace struct {
			HostID string `json:"host_id"`
		} `json:"workspace"`
	}
	gridCode, gridRaw, gridErr := s.peerJSONRequest(
		gridCtx,
		http.MethodGet,
		peer.URL+gridv2.PathWorkspace,
		nil,
		planPeerReadMaxBytes,
		&gridWS,
	)
	gridCancel()
	if gridErr == nil && gridCode == http.StatusOK && gridWS.Workspace.HostID != "" {
		return []string{gridWS.Workspace.HostID}, true, nil
	}
	if gridErr != nil || (gridCode != http.StatusNotFound && gridCode != http.StatusServiceUnavailable) {
		msg := ""
		if gridErr != nil {
			msg = gridErr.Error()
		} else {
			msg = readPeerErrorMessage(gridRaw, gridCode)
		}
		return nil, false, planErrorf(
			http.StatusBadGateway,
			"destination host %q is unavailable: could not list workspaces (%s)",
			peer.Name, msg,
		)
	}

	srvCtx, srvCancel := context.WithTimeout(ctx, planPeerProbeTimeout)
	var remoteServers []peerServerEntry
	srvCode, srvRaw, srvErr := s.peerJSONRequest(
		srvCtx,
		http.MethodGet,
		peer.URL+"/api/servers",
		nil,
		planPeerReadMaxBytes,
		&remoteServers,
	)
	srvCancel()
	if srvErr != nil || srvCode != http.StatusOK {
		msg := ""
		if srvErr != nil {
			msg = srvErr.Error()
		} else {
			msg = readPeerErrorMessage(srvRaw, srvCode)
		}
		return nil, false, planErrorf(
			http.StatusBadGateway,
			"destination host %q is unavailable: could not list workspaces (%s)",
			peer.Name, msg,
		)
	}
	out := make([]string, 0, len(remoteServers))
	for _, srv := range remoteServers {
		if name := strings.TrimSpace(srv.Name); name != "" {
			out = append(out, name)
		}
	}
	return out, false, nil
}

func (s *Server) bestEffortUnbindRemotePlan(ctx context.Context, peer remoteExecutionHost, planRef string) {
	uctx, cancel := context.WithTimeout(ctx, planPeerNoticeTimeout)
	defer cancel()
	endpoint := peer.URL + "/api/plans/unbind"
	body := planUnbindBody{PlanKey: planRef, PreserveOwner: true}
	if _, _, err := s.peerJSONRequest(uctx, http.MethodPost, endpoint, body, planPeerReadMaxBytes, nil); err != nil {
		s.logger.Debug("execution host: best-effort remote unbind failed", "host", peer.Name, "plan", planRef, "err", err)
	}
}

func (s *Server) bestEffortUnbindLocalPlan(ctx context.Context, pb *planbindings.Service, planRef, projectSlug string) {
	if pb == nil {
		return
	}
	listed, err := pb.List(ctx)
	if err != nil {
		return
	}
	wantSlug := cmp.Or(linear.ExtractProjectSlug(planRef), projectSlug)
	for _, b := range listed.Bindings {
		if b.PlanKey == planRef || (wantSlug != "" && linear.ExtractProjectSlug(b.PlanKey) == wantSlug) {
			if _, uerr := pb.Unbind(ctx, gridv2.UnbindPlanReq{
				ExpectedRev: listed.Rev,
				PlanKey:     b.PlanKey,
			}); uerr != nil {
				s.logger.Debug("execution host: best-effort local unbind failed", "plan", b.PlanKey, "err", uerr)
			}
			return
		}
	}
}

func (s *Server) bestEffortRefreshRemotePlan(ctx context.Context, peer remoteExecutionHost, planRef string) {
	rctx, cancel := context.WithTimeout(ctx, planPeerNoticeTimeout)
	defer cancel()
	endpoint := peer.URL + "/api/plans/" + url.PathEscape(planRef) + "/refresh"
	if _, _, err := s.peerJSONRequest(rctx, http.MethodPost, endpoint, map[string]any{}, planPeerReadMaxBytes, nil); err != nil {
		s.logger.Debug("execution host: best-effort remote cache refresh failed", "host", peer.Name, "err", err)
	}
}

func (s *Server) bestEffortRemoteActiveAttempts(ctx context.Context, peer remoteExecutionHost, planRef string) []string {
	rctx, cancel := context.WithTimeout(ctx, planPeerNoticeTimeout)
	defer cancel()
	endpoint := peer.URL + "/api/plans/" + url.PathEscape(planRef)
	var detail peerPlanDetail
	code, _, err := s.peerJSONRequest(rctx, http.MethodGet, endpoint, nil, planPeerReadMaxBytes, &detail)
	if err != nil || code != http.StatusOK || detail.ExecutionHost == nil {
		return nil
	}
	return detail.ExecutionHost.LocalActiveAttempts
}

func mergeUniqueSorted(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func peerRowMatchesPlan(row peerPlanRow, slugID, orgSlug string) bool {
	if row.SlugID != slugID {
		return false
	}
	if row.OrgSlug != "" && orgSlug != "" && !strings.EqualFold(row.OrgSlug, orgSlug) {
		return false
	}
	return true
}

// handlePlanExecutionHost serves POST /api/plans/{id}/execution-host.
// Switches a whole plan's execution host between the local host and any
// configured remote Grid (or HexoKit) host by reusing Linear ## Policy
// owner_host and workspace plan bindings.
func (s *Server) handlePlanExecutionHost(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planExecutionHostBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	targetHost := strings.TrimSpace(body.Host)
	if targetHost == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	targetWS := strings.TrimSpace(body.Workspace)
	if targetWS != "" {
		if gridv2.ValidateHostID(targetWS) != nil {
			if msg := validate.ValidateServerName(targetWS); msg != "" {
				writeError(w, http.StatusBadRequest, msg)
				return
			}
		}
		if rejectDaemonWorkspaceCreate(w, targetWS) {
			return
		}
	}

	selfHost, isSelf := s.selfOwnerIdentity()
	localName := cmp.Or(selfHost, "local")
	remoteHosts := s.loadRemoteHosts()

	targetIsLocal := isSelf(targetHost) || strings.EqualFold(targetHost, localName)
	var destRemote *remoteExecutionHost
	if !targetIsLocal {
		var matches []remoteExecutionHost
		for i := range remoteHosts {
			if remoteHosts[i].HostID != "" && remoteHosts[i].HostID == targetHost {
				matches = []remoteExecutionHost{remoteHosts[i]}
				break
			}
			if norm, err := hosts.NormalizeOrigin(targetHost); err == nil && remoteHosts[i].URL == norm {
				matches = []remoteExecutionHost{remoteHosts[i]}
				break
			}
			if strings.EqualFold(remoteHosts[i].Name, targetHost) || remoteHostMatchesOwner(remoteHosts[i], targetHost) {
				matches = append(matches, remoteHosts[i])
			}
		}
		if len(matches) > 1 {
			parts := make([]string, 0, len(matches))
			for _, m := range matches {
				parts = append(parts, fmt.Sprintf("%s (%s)", m.HostID, m.URL))
			}
			writeError(w, http.StatusConflict, fmt.Sprintf("ambiguous execution host %q on %s matches multiple peers: %s — specify a host_id or https:// URL", targetHost, localName, strings.Join(parts, "; ")))
			return
		}
		if len(matches) == 0 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown execution host %q on %s (not local host %q or a configured remote host — register it on %s with 'grid hosts add <https-url>')", targetHost, localName, localName, localName))
			return
		}
		m := matches[0]
		destRemote = &m
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	body.OpID = strings.TrimSpace(body.OpID)
	exec, replayHandled := s.beginPlanOp(w, r, "plan.execution_host", slug, body.OpID, body)
	if replayHandled {
		return
	}
	defer exec.cleanupOnPanic()

	failOp := func(err error) {
		exec.abort(err)
		s.writePlanError(w, err)
	}

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		failOp(err)
		return
	}
	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		failOp(err)
		return
	}

	// Share the per-project content lock with bind, policy, answer, and reject.
	unlock := s.plans.locks.lock("content:" + proj.SlugID)
	defer unlock()

	// Always read a fresh graph so active-worker and owner_host checks never
	// decide on stale cached state.
	g, err := client.GetProjectGraph(ctx, proj.SlugID)
	if err != nil {
		failOp(err)
		return
	}

	localBindings, _, err := s.planBindings(ctx)
	if err != nil {
		failOp(planErrorf(http.StatusInternalServerError, "%v", err))
		return
	}
	localBound := planWorkspaces(localBindings, g.Project)
	board := classifyPlanWithPRs(g, openPRKeysFromSource(g, s.planPRs()), s.effectivePlanMaxWorkers())

	orgSlug, _ := s.planOrgInfo(accountKey, g.Project.URL)
	planRef := linear.FormatBindingRef(orgSlug, g.Project.SlugID)
	previousOwner := strings.TrimSpace(g.Project.Policy.OwnerHost)

	var prevRemote *remoteExecutionHost
	if previousOwner != "" && !isSelf(previousOwner) {
		for i := range remoteHosts {
			if remoteHostMatchesOwner(remoteHosts[i], previousOwner) {
				prevRemote = &remoteHosts[i]
				break
			}
		}
	}

	activeWorkers, _ := s.planActiveWorkers(accountKey, g, board, localBound)
	if prevRemote != nil && (destRemote == nil || prevRemote.URL != destRemote.URL) {
		activeWorkers = mergeUniqueSorted(activeWorkers, s.bestEffortRemoteActiveAttempts(ctx, *prevRemote, planRef))
	}
	if len(activeWorkers) > 0 {
		failOp(planErrorf(
			http.StatusConflict,
			"active workers (%s) must finish before switching execution host",
			strings.Join(activeWorkers, ", "),
		))
		return
	}

	if targetIsLocal {
		s.switchPlanExecutionHostLocal(ctx, w, exec, accountKey, client, g, board, localBindings, localBound, localName, targetWS, prevRemote, planRef)
		return
	}
	s.switchPlanExecutionHostRemote(ctx, w, exec, accountKey, g, board, localBound, orgSlug, planRef, previousOwner, prevRemote, destRemote, targetWS)
}

func (s *Server) switchPlanExecutionHostLocal(
	ctx context.Context,
	w http.ResponseWriter,
	exec *planOpExecution,
	accountKey string,
	client PlanLinear,
	g *linear.PlanGraph,
	board planBoard,
	localBindings map[string][]string,
	localBound []string,
	localName string,
	targetWS string,
	prevRemote *remoteExecutionHost,
	planRef string,
) {
	failOp := func(err error) {
		exec.abort(err)
		s.writePlanError(w, err)
	}
	liveServers, lerr := s.planListServers(ctx)
	if lerr != nil {
		failOp(planErrorf(http.StatusInternalServerError, "list workspaces: %v", lerr))
		return
	}
	boundToOther := make(map[string]bool)
	if !s.isGridMultiPlanHost() {
		for srv, refs := range localBindings {
			if !slices.Contains(localBound, srv) && len(refs) > 0 {
				boundToOther[srv] = true
			}
		}
	}
	chosenWS, perr := pickEligibleWorkspace(
		localName,
		targetWS,
		liveServers,
		localBound,
		boundToOther,
		nil,
		g.Project.Policy.DefaultRepo,
	)
	if perr != nil {
		failOp(perr)
		return
	}
	bindRes, berr := s.bindPlanLocked(ctx, accountKey, client, g.Project, chosenWS, true)
	if berr != nil {
		failOp(berr)
		return
	}
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	woke, muted := s.wakePlanWorkspaces([]string{chosenWS}, planBindWakeReason)
	if pk, kerr := serverruntime.ResolvePlanKeyFromContext(cmp.Or(bindRes.OrgSlug, accountKey), g.Project.URL, planRef, g.Project.SlugID); kerr == nil {
		for _, wk := range woke {
			s.kickPlanTick(wk.Workspace, pk, muted[wk.Workspace])
		}
	}
	if prevRemote != nil {
		s.bestEffortUnbindRemotePlan(ctx, *prevRemote, planRef)
		s.bestEffortRefreshRemotePlan(ctx, *prevRemote, planRef)
	}
	s.NotifyPlansChanged(g.Project.SlugID, linear.ExtractProjectSlug(bindRes.Previous))

	updatedPolicy := g.Project.Policy
	updatedPolicy.OwnerHost = bindRes.OwnerHost
	g.Project.Policy = updatedPolicy
	if !slices.Contains(localBound, chosenWS) {
		localBound = append(localBound, chosenWS)
		slices.Sort(localBound)
	}
	execView := s.buildPlanExecutionHostView(accountKey, g, board, localBound)
	resp := planExecutionHostResponse{
		ProjectSlug:   g.Project.SlugID,
		OwnerHost:     bindRes.OwnerHost,
		PreviousOwner: bindRes.PreviousOwner,
		Workspace:     chosenWS,
		Policy:        updatedPolicy,
		ExecutionHost: *execView,
		OpID:          execOpID(exec),
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) switchPlanExecutionHostRemote(
	ctx context.Context,
	w http.ResponseWriter,
	exec *planOpExecution,
	accountKey string,
	g *linear.PlanGraph,
	board planBoard,
	localBound []string,
	orgSlug string,
	planRef string,
	previousOwner string,
	prevRemote *remoteExecutionHost,
	destRemote *remoteExecutionHost,
	targetWS string,
) {
	failOp := func(err error) {
		exec.abort(err)
		s.writePlanError(w, err)
	}
	remoteDetail, remoteLive, remoteBoundOther, probeErr := s.probeRemotePlanExecutionTarget(ctx, *destRemote, planRef, g.Project.SlugID, orgSlug)
	if probeErr != nil {
		failOp(probeErr)
		return
	}

	chosenWS, perr := pickEligibleWorkspace(
		destRemote.Name,
		targetWS,
		remoteLive,
		remoteDetail.Workspaces,
		remoteBoundOther,
		localBound,
		g.Project.Policy.DefaultRepo,
	)
	if perr != nil {
		failOp(perr)
		return
	}

	bindCtx, bindCancel := context.WithTimeout(ctx, planPeerBindTimeout)
	var remoteBind planBindResponse
	bindCode, bindRaw, bindErr := s.peerJSONRequest(
		bindCtx,
		http.MethodPost,
		destRemote.URL+"/api/plans/"+url.PathEscape(planRef)+"/bind",
		planBindBody{Server: chosenWS, Takeover: true},
		planPeerWriteMaxBytes,
		&remoteBind,
	)
	bindCancel()
	if bindErr != nil {
		failOp(planErrorf(
			http.StatusBadGateway,
			"failed to bind plan on destination host %q: %v",
			destRemote.Name, bindErr,
		))
		return
	}
	if bindCode != http.StatusOK {
		peerMsg := readPeerErrorMessage(bindRaw, bindCode)
		status := http.StatusBadGateway
		if bindCode == http.StatusConflict || bindCode == http.StatusNotFound || bindCode == http.StatusServiceUnavailable {
			status = http.StatusConflict
		} else if bindCode == http.StatusTooManyRequests {
			status = http.StatusTooManyRequests
		}
		failOp(planErrorf(
			status,
			"destination host %q could not bind plan: %s",
			destRemote.Name, peerMsg,
		))
		return
	}

	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if s.isGridMultiPlanHost() && len(localBound) > 0 {
		s.bestEffortUnbindLocalPlan(ctx, s.PlanBindingsService(), planRef, g.Project.SlugID)
		localBound = nil
	}
	if prevRemote != nil && prevRemote.URL != destRemote.URL {
		s.bestEffortUnbindRemotePlan(ctx, *prevRemote, planRef)
		s.bestEffortRefreshRemotePlan(ctx, *prevRemote, planRef)
	}
	s.NotifyPlansChanged(g.Project.SlugID)

	newOwner := cmp.Or(strings.TrimSpace(remoteBind.OwnerHost), destRemote.Name)
	updatedPolicy := g.Project.Policy
	updatedPolicy.OwnerHost = newOwner
	g.Project.Policy = updatedPolicy
	execView := s.buildPlanExecutionHostView(accountKey, g, board, localBound)
	resp := planExecutionHostResponse{
		ProjectSlug:   g.Project.SlugID,
		OwnerHost:     newOwner,
		PreviousOwner: cmp.Or(remoteBind.PreviousOwner, previousOwner),
		Workspace:     cmp.Or(remoteBind.Workspace, chosenWS),
		Policy:        updatedPolicy,
		ExecutionHost: *execView,
		OpID:          execOpID(exec),
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func execOpID(exec *planOpExecution) string {
	if exec == nil {
		return ""
	}
	return exec.opID
}

func (s *Server) probeRemotePlanExecutionTarget(
	ctx context.Context,
	destRemote remoteExecutionHost,
	planRef string,
	projectSlug string,
	orgSlug string,
) (peerPlanDetail, []string, map[string]bool, error) {
	probeCtx, probeCancel := context.WithTimeout(ctx, planPeerProbeTimeout)
	health, _, probeErr := hosts.Probe(probeCtx, s.hostsClient(), destRemote.URL)
	probeCancel()
	if probeErr != nil {
		return peerPlanDetail{}, nil, nil, planErrorf(
			http.StatusBadGateway,
			"destination host %q is unavailable: %v",
			destRemote.Name, probeErr,
		)
	}
	if destRemote.HostID != "" {
		actualID, idErr := health.VerifiedHostID()
		if idErr != nil {
			return peerPlanDetail{}, nil, nil, planErrorf(
				http.StatusConflict,
				"destination host %q (%s) did not report expected host_id %s",
				destRemote.Name, destRemote.URL, destRemote.HostID,
			)
		}
		if actualID != destRemote.HostID {
			return peerPlanDetail{}, nil, nil, planErrorf(
				http.StatusConflict,
				"destination host %q (%s) identity mismatch: expected %s, got %s — confirm replacement before handing off plan",
				destRemote.Name, destRemote.URL, destRemote.HostID, actualID,
			)
		}
	}

	planProbeCtx, planProbeCancel := context.WithTimeout(ctx, planPeerProbeTimeout)
	var remoteDetail peerPlanDetail
	detailCode, detailRaw, detailErr := s.peerJSONRequest(
		planProbeCtx,
		http.MethodGet,
		destRemote.URL+"/api/plans/"+url.PathEscape(planRef),
		nil,
		planPeerReadMaxBytes,
		&remoteDetail,
	)
	planProbeCancel()
	if detailErr != nil {
		return peerPlanDetail{}, nil, nil, planErrorf(
			http.StatusBadGateway,
			"destination host %q is unavailable: %v",
			destRemote.Name, detailErr,
		)
	}
	if detailCode != http.StatusOK {
		peerMsg := readPeerErrorMessage(detailRaw, detailCode)
		switch detailCode {
		case http.StatusServiceUnavailable:
			return peerPlanDetail{}, nil, nil, planErrorf(
				http.StatusConflict,
				"destination host %q is not prepared: Linear authentication is not configured on %q",
				destRemote.Name, destRemote.Name,
			)
		case http.StatusNotFound, http.StatusBadRequest:
			return peerPlanDetail{}, nil, nil, planErrorf(
				http.StatusConflict,
				"destination host %q is not prepared: plan %s is not accessible from Linear on %q (%s)",
				destRemote.Name, projectSlug, destRemote.Name, peerMsg,
			)
		case http.StatusTooManyRequests:
			return peerPlanDetail{}, nil, nil, planErrorf(
				http.StatusTooManyRequests,
				"destination host %q is rate-limited by Linear: %s",
				destRemote.Name, peerMsg,
			)
		default:
			return peerPlanDetail{}, nil, nil, planErrorf(
				http.StatusBadGateway,
				"destination host %q is unavailable: %s",
				destRemote.Name, peerMsg,
			)
		}
	}

	if remoteDetail.ExecutionHost != nil && len(remoteDetail.ExecutionHost.LocalActiveAttempts) > 0 {
		return peerPlanDetail{}, nil, nil, planErrorf(
			http.StatusConflict,
			"active workers (%s) must finish before switching execution host",
			strings.Join(remoteDetail.ExecutionHost.LocalActiveAttempts, ", "),
		)
	}

	remoteLive, remoteIsMultiPlan, listWSErr := s.listRemotePeerWorkspaces(ctx, destRemote)
	if listWSErr != nil {
		return peerPlanDetail{}, nil, nil, listWSErr
	}

	listCtx, listCancel := context.WithTimeout(ctx, planPeerProbeTimeout)
	var remotePlans peerPlanList
	listCode, listRaw, listErr := s.peerJSONRequest(
		listCtx,
		http.MethodGet,
		destRemote.URL+"/api/plans",
		nil,
		planPeerReadMaxBytes,
		&remotePlans,
	)
	listCancel()
	if listErr != nil || listCode != http.StatusOK {
		msg := ""
		if listErr != nil {
			msg = listErr.Error()
		} else {
			msg = readPeerErrorMessage(listRaw, listCode)
		}
		return peerPlanDetail{}, nil, nil, planErrorf(
			http.StatusBadGateway,
			"destination host %q is unavailable: could not inspect workspace bindings (%s)",
			destRemote.Name, msg,
		)
	}
	if !remotePlans.Configured {
		return peerPlanDetail{}, nil, nil, planErrorf(
			http.StatusConflict,
			"destination host %q is not prepared: Linear authentication is not configured on %q",
			destRemote.Name, destRemote.Name,
		)
	}

	remoteBoundOther := make(map[string]bool)
	if !remoteIsMultiPlan {
		for _, row := range remotePlans.Plans {
			if peerRowMatchesPlan(row, projectSlug, orgSlug) {
				continue
			}
			for _, ws := range row.Workspaces {
				remoteBoundOther[ws] = true
			}
		}
	}

	return remoteDetail, remoteLive, remoteBoundOther, nil
}
