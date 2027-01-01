package api

// plans.go — the Plan Machine's HTTP surface. Each request joins Linear (the
// plan), tmux (workspace bindings and tabs) and the prstatus snapshot; the
// daemon stores nothing of its own beyond the in-memory Linear cache.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/prstatus"
	"grid/internal/riff"
	"grid/internal/serverruntime"
	"grid/internal/settings"
	"grid/internal/tmux"
	"grid/internal/validate"
)

const (
	// planReadTimeout and planWriteTimeout bound the Linear work of one request.
	planReadTimeout  = 30 * time.Second
	planWriteTimeout = 60 * time.Second
	// planWorkspaceTimeout bounds one tmux read of one workspace, well inside
	// a watcher pass; planWorkspaceReads bounds how many run at once.
	planWorkspaceTimeout = 5 * time.Second
	planWorkspaceReads   = 8
	// maxPlanBodyBytes bounds every plan request body.
	maxPlanBodyBytes = 64 * 1024

	planAnswerWakePrefix = "plan-answer:"
	planRejectWakePrefix = "plan-reject:"
	planStateWakePrefix  = "plan-state:"
	planPolicyWakePrefix = "plan-policy:"
	planBindWakeReason   = "plan-bind"
)

// PlanLinear is the Linear surface the plan routes use.
type PlanLinear interface {
	linear.GraphFetcher
	linear.LabeledProjectFetcher
	GetProject(ctx context.Context, idOrSlug string) (linear.Project, error)
	GetIssue(ctx context.Context, keyOrID string) (linear.Issue, error)
	CreateComment(ctx context.Context, issueID, body string) (linear.Comment, error)
	UpdateProjectContent(ctx context.Context, projectID, content string) error
	UpdateIssueState(ctx context.Context, issueID, stateID string) (linear.Issue, error)
	AddProjectLabel(ctx context.Context, projectIDOrSlug, labelName, color string) (linear.Project, bool, error)
	RemoveProjectLabel(ctx context.Context, projectIDOrSlug, labelName string) (linear.Project, bool, error)
}

// planPRSource is the read-only PR overlay the plan join uses.
type planPRSource interface {
	Snapshot() map[string]prstatus.PRStatus
	FindByIssueKey(issueKey string) (prstatus.PRStatus, bool)
}

// planDeps holds the plan routes' dependencies and in-process locks. A nil
// function field selects the production behavior, except linear: without it no
// key is configured.
type planDeps struct {
	// linear builds a client from the currently stored key on every use, so a
	// key set or changed after startup needs no restart.
	linear           func() (PlanLinear, error)
	prs              planPRSource
	boundProject     func(ctx context.Context, server string) (string, error)
	bindProject      func(ctx context.Context, server, slug string) error
	issueWindows     func(ctx context.Context, server string) ([]tmux.PlanIssueWindow, error)
	operatorRoot     func(ctx context.Context, server string) (string, error)
	paneWindow       func(ctx context.Context, server, paneID string) (string, error)
	capturePane      func(ctx context.Context, paneID string, lines int, server string) (string, error)
	listServers      func(ctx context.Context) ([]string, error)
	operatorAttempts func() ([]operator.Attempt, error)
	spawnGrid        func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error)
	resolveRepo      func(ctx context.Context, repoLabel, defaultRepo string) (string, error)
	hasFab           func(repoPath string) bool
	defaultBranch    func(ctx context.Context, repoPath string) string
	lookupEnv        func(key string) (string, bool)
	inspectWorktree  func(ctx context.Context, path string) planmachine.RetargetWorktreeStatus
	wtDelete         func(ctx context.Context, repoPath, wtName string) error
	prProbe          planmachine.PRProbe

	// workspaceTimeout overrides planWorkspaceTimeout; zero keeps it.
	workspaceTimeout time.Duration

	// v2Bindings, when configured (schema v3 / Grid Pages), backs multi-plan
	// host bindings and replaces the singleton workspace plan reference.
	v2BindingsMu sync.Mutex
	v2Bindings   *planbindings.Service

	// kicker is nil until SetPlanKick: without it a write only leaves markers.
	kicker     *planKicker
	cronTicker func() bool

	cacheOnce  sync.Once
	cache      *linear.HostCache
	locks      keyedLocks
	tickGates  sync.Map
	dedupeOnce sync.Once
	dedupe     *planmachine.NotifyDedupe

	accountStoreMu          sync.Mutex
	accountStore            *linear.AccountStore
	accountRouter           *linear.MultiHostCache
	linearEndpoint          string
	linearOAuthAuthorizeURL string
	linearOAuthTokenURL     string
	oauthClientIDFn         func() string
	oauthRedirectURIFn      func() string

	pendingOAuthMu sync.Mutex
	pendingOAuth   map[string]pendingOAuthFlow

	// artifactFetchAt throttles miss-only git fetches per resolved repo root.
	artifactFetchMu sync.Mutex
	artifactFetchAt map[string]time.Time

	opFlightsMu sync.Mutex
	opFlights   map[string]*planOpFlight
}

// keyedLocks serializes work sharing a key. Keys are taken only for issues and
// projects that exist, which bounds the map.
type keyedLocks struct{ m sync.Map }

func (k *keyedLocks) lock(key string) (unlock func()) {
	v, _ := k.m.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// SetPlanLinear wires the Linear client the plan routes use.
func (s *Server) SetPlanLinear(client func() (PlanLinear, error)) {
	s.plans.linear = client
}

func (s *Server) useMultiAccountLinear() bool {
	if s.plans.linear == nil {
		return true
	}
	s.plans.accountStoreMu.Lock()
	hasMulti := s.plans.accountStore != nil || s.plans.accountRouter != nil
	s.plans.accountStoreMu.Unlock()
	return hasMulti
}

func (s *Server) planClient() (PlanLinear, error) {
	if s.plans.linear == nil {
		return nil, linear.ErrNoAPIKey
	}
	return s.plans.linear()
}

// planFetcher feeds the shared cache with whatever key is stored right now.
type planFetcher struct{ s *Server }

func (f planFetcher) ListProjects(ctx context.Context) ([]linear.ProjectSummary, error) {
	c, err := f.s.planClient()
	if err != nil {
		return nil, err
	}
	return c.ListProjects(ctx)
}

func (f planFetcher) ListProjectsByLabel(ctx context.Context, label string) ([]linear.ProjectSummary, error) {
	c, err := f.s.planClient()
	if err != nil {
		return nil, err
	}
	return c.ListProjectsByLabel(ctx, label)
}

func (f planFetcher) GetProjectGraph(ctx context.Context, idOrSlug string) (*linear.PlanGraph, error) {
	c, err := f.s.planClient()
	if err != nil {
		return nil, err
	}
	return c.GetProjectGraph(ctx, idOrSlug)
}

func (f planFetcher) GetProjectRevision(ctx context.Context, projectID string) (time.Time, error) {
	c, err := f.s.planClient()
	if err != nil {
		return time.Time{}, err
	}
	return c.GetProjectRevision(ctx, projectID)
}

func (f planFetcher) GetProjectRevisions(ctx context.Context, projectIDs []string) (map[string]time.Time, error) {
	c, err := f.s.planClient()
	if err != nil {
		return nil, err
	}
	if bf, ok := c.(linear.BatchRevisionFetcher); ok {
		return bf.GetProjectRevisions(ctx, projectIDs)
	}
	out := make(map[string]time.Time, len(projectIDs))
	for _, id := range projectIDs {
		rev, err := c.GetProjectRevision(ctx, id)
		if err != nil {
			return nil, err
		}
		out[id] = rev
	}
	return out, nil
}

func (f planFetcher) GetTeamSchema(ctx context.Context, teamID string) (linear.TeamSchema, error) {
	c, err := f.s.planClient()
	if err != nil {
		return linear.TeamSchema{}, err
	}
	return c.GetTeamSchema(ctx, teamID)
}

func (s *Server) planNotifyDedupe() *planmachine.NotifyDedupe {
	s.plans.dedupeOnce.Do(func() {
		s.plans.dedupe = planmachine.NewNotifyDedupe()
	})
	return s.plans.dedupe
}

// planCache is the one Linear cache shared by every workspace and viewer.
func (s *Server) planCache() *linear.HostCache {
	s.plans.cacheOnce.Do(func() {
		s.plans.cache = linear.NewHostCache(planFetcher{s}, linear.WithClock(s.now))
	})
	return s.plans.cache
}

// PlanCache exposes the host's shared Linear HostCache for daemon PlanTick and
// HostLoop batched revision probes.
func (s *Server) PlanCache() *linear.HostCache {
	return s.planCache()
}

// PlanGovernor returns the host's shared Linear RateLimitGovernor so every
// daemon Linear client updates and honors the same quota state.
func (s *Server) PlanGovernor() *linear.RateLimitGovernor {
	return s.planCache().Governor()
}

// PlanChanged drops the cached graph and project list for a plan and tells
// clients to refetch it. The daemon's own tick calls it after writing to Linear.
func (s *Server) PlanChanged(slug string) {
	if s.useMultiAccountLinear() {
		if router, err := s.linearRouter(); err == nil && router != nil {
			router.InvalidateProject("", slug)
		}
		s.NotifyPlansChanged(linear.ExtractProjectSlug(slug))
		return
	}
	s.planCache().InvalidateGraph(slug)
	s.planCache().InvalidateProjects()
	s.NotifyPlansChanged(slug)
}

func (s *Server) invalidatePlanCache(accountKey, slug string) {
	if s.useMultiAccountLinear() {
		if router, err := s.linearRouter(); err == nil && router != nil {
			router.InvalidateProject(accountKey, slug)
		}
		return
	}
	s.planCache().InvalidateGraph(slug)
	s.planCache().InvalidateProjects()
}

func (s *Server) useGridPlans() bool {
	return true
}

func (s *Server) isGridMultiPlanHost() bool {
	return s.useGridPlans() && s.plans.listServers == nil && s.plans.boundProject == nil && s.getGridService() != nil
}

func (s *Server) planBoundProject(ctx context.Context, server string) (string, error) {
	if s.plans.boundProject != nil {
		return s.plans.boundProject(ctx, server)
	}
	if s.useGridPlans() {
		pb := s.PlanBindingsService()
		if pb == nil {
			return "", errors.New("plan bindings service unavailable")
		}
		resp, err := pb.List(ctx)
		if err != nil {
			return "", err
		}
		if len(resp.Bindings) == 0 {
			return "", nil
		}
		return resp.Bindings[0].PlanKey, nil
	}
	return tmux.GetPlanProject(ctx, server)
}

func (s *Server) planBindProject(ctx context.Context, server, slug string) error {
	if s.plans.bindProject != nil {
		return s.plans.bindProject(ctx, server, slug)
	}
	if s.useGridPlans() {
		pb := s.PlanBindingsService()
		if pb == nil {
			return errors.New("plan bindings service unavailable")
		}
		pk, err := serverruntime.ResolvePlanKeyFromContext("", "", slug, "")
		if err != nil {
			return fmt.Errorf("invalid plan binding key %q: %w", slug, err)
		}
		for range 5 {
			cur, lerr := pb.List(ctx)
			if lerr != nil {
				return lerr
			}
			for _, b := range cur.Bindings {
				if b.PlanKey == pk.String() {
					return nil
				}
			}
			_, berr := pb.Bind(ctx, gridv2.BindPlanReq{
				ExpectedRev: cur.Rev,
				PlanKey:     pk.String(),
			})
			if berr == nil {
				return nil
			}
			if !errors.Is(berr, planbindings.ErrRevConflict) {
				return berr
			}
		}
		return fmt.Errorf("plan binding CAS conflict for %s", pk.String())
	}
	return tmux.SetPlanProject(ctx, server, slug)
}

func (s *Server) planIssueWindows(ctx context.Context, server string) ([]tmux.PlanIssueWindow, error) {
	if s.plans.issueWindows != nil {
		return s.plans.issueWindows(ctx, server)
	}
	return tmux.ListPlanIssueWindows(ctx, server)
}

func (s *Server) planOperatorRoot(ctx context.Context, server string) (string, error) {
	if s.plans.operatorRoot != nil {
		return s.plans.operatorRoot(ctx, server)
	}
	if s.useGridPlans() {
		sv := s.getGridService()
		if sv == nil {
			return "", errors.New("grid service unavailable")
		}
		doc, err := sv.Store().ReadWorkspace(ctx)
		if err != nil {
			return "", err
		}
		return doc.OperatorRoot, nil
	}
	return tmux.GetOperatorRoot(ctx, server)
}

func (s *Server) planPaneWindow(ctx context.Context, server, paneID string) (string, error) {
	if s.plans.paneWindow != nil {
		return s.plans.paneWindow(ctx, server, paneID)
	}
	return tmux.WindowIDForPane(ctx, paneID, server)
}

func (s *Server) planCapturePane(ctx context.Context, paneID string, lines int, server string) (string, error) {
	if s.plans.capturePane != nil {
		return s.plans.capturePane(ctx, paneID, lines, server)
	}
	return tmux.CapturePanePlainCtx(ctx, paneID, lines, server)
}

// planListServers lists the live workspaces strictly: an unreadable socket
// directory is an error, not an empty fleet that unbinds every plan.
func (s *Server) planListServers(ctx context.Context) ([]string, error) {
	if s.plans.listServers != nil {
		return s.plans.listServers(ctx)
	}
	if s.useGridPlans() {
		sv := s.getGridService()
		if sv == nil {
			return nil, errors.New("grid service unavailable")
		}
		hostID, err := sv.HostID(ctx)
		if err != nil {
			return nil, err
		}
		return []string{hostID}, nil
	}
	return tmux.ListServersStrict(ctx)
}

func (s *Server) planPRs() planPRSource {
	if s.plans.prs != nil {
		return s.plans.prs
	}
	if s.prStatus != nil {
		return s.prStatus
	}
	return nil
}

// planBindings maps each live workspace (or host_<12> in Grid Pages v2) to
// the list of normalized plan refs bound to it. A workspace whose option
// cannot be read is left out and reported in failed.
func (s *Server) planBindings(ctx context.Context) (bindings map[string][]string, failed []string, err error) {
	if s.useGridPlans() && s.plans.listServers == nil && s.plans.boundProject == nil {
		pb := s.PlanBindingsService()
		if pb == nil {
			return nil, nil, errors.New("list workspaces: plan bindings service unavailable")
		}
		resp, rerr := pb.List(ctx)
		if rerr != nil {
			return nil, nil, fmt.Errorf("list workspaces: %w", rerr)
		}
		bindings = make(map[string][]string)
		for _, b := range resp.Bindings {
			if norm := normalizeStoredPlanBinding(b.PlanKey); norm != "" {
				if !slices.Contains(bindings[resp.HostID], norm) {
					bindings[resp.HostID] = append(bindings[resp.HostID], norm)
				}
			}
		}
		return bindings, nil, nil
	}
	servers, err := s.planListServers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list workspaces: %w", err)
	}
	bound := make([]string, len(servers))
	errs := make([]error, len(servers))
	s.eachWorkspace(ctx, servers, func(ctx context.Context, i int, server string) {
		bound[i], errs[i] = s.planBoundProject(ctx, server)
	})
	bindings = map[string][]string{}
	for i, server := range servers {
		if errs[i] != nil {
			s.logger.Warn("plan binding unreadable", "server", server, "err", errs[i])
			failed = append(failed, server)
			continue
		}
		if norm := normalizeStoredPlanBinding(bound[i]); norm != "" {
			bindings[server] = []string{norm}
		}
	}
	return bindings, failed, nil
}

func normalizeStoredPlanBinding(raw string) string {
	parsed := linear.ParseProjectRef(raw)
	if parsed.SlugID == "" {
		return ""
	}
	return linear.FormatBindingRef(parsed.OrgSlug, parsed.SlugID)
}

// eachWorkspace calls read for every workspace, at most planWorkspaceReads at a
// time, and returns when all have. Each call has its own deadline, so a hung
// tmux server costs only its own read. Callers store results by i, which keeps
// completion order out of them.
func (s *Server) eachWorkspace(ctx context.Context, workspaces []string, read func(ctx context.Context, i int, server string)) {
	timeout := cmp.Or(s.plans.workspaceTimeout, planWorkspaceTimeout)
	slots := make(chan struct{}, planWorkspaceReads)
	var wg sync.WaitGroup
	for i, server := range workspaces {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			read(ctx, i, server)
		}()
	}
	wg.Wait()
}

// planWorkspaces lists the workspaces bound to the project, sorted.
func planWorkspaces(bindings map[string][]string, p linear.Project) []string {
	out := []string{}
	for server, refs := range bindings {
		for _, raw := range refs {
			ref := linear.ExtractProjectSlug(raw)
			if ref == p.SlugID || (p.ID != "" && ref == p.ID) {
				if !slices.Contains(out, server) {
					out = append(out, server)
				}
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

// boundWorkspaces lists the workspaces (or host ID in schema v3) bound to the
// project and those whose binding could not be read. Both are sorted.
func (s *Server) boundWorkspaces(ctx context.Context, p linear.Project) (bound, unreadable []string, err error) {
	byRef, failed, err := s.planBindingsByRef(ctx)
	if err != nil {
		return nil, nil, err
	}
	slices.Sort(failed)
	pOrg := linear.ParseProjectRef(p.URL).OrgSlug
	out := []string{}
	for raw, targets := range byRef {
		parsed := linear.ParseProjectRef(raw)
		if parsed.OrgSlug != "" && pOrg != "" && parsed.OrgSlug != pOrg {
			continue
		}
		if parsed.SlugID == p.SlugID || (p.ID != "" && parsed.SlugID == p.ID) {
			for _, t := range targets {
				if !slices.Contains(out, t) {
					out = append(out, t)
				}
			}
		}
	}
	slices.Sort(out)
	return out, failed, nil
}

// planError is a failure with a chosen status. Any other error reaching
// writePlanError came from Linear.
type planError struct {
	status int
	msg    string
}

func (e *planError) Error() string { return e.msg }

func planErrorf(status int, format string, args ...any) error {
	return &planError{status: status, msg: fmt.Sprintf(format, args...)}
}

func planErrorStatus(err error) (int, string) {
	var (
		pe            *planError
		notAnswerable *planmachine.NotAnswerableError
		missingState  *planmachine.MissingStateError
		staleErr      *planmachine.StaleIssueError
		retValErr     *planmachine.RetargetValidationError
		rlErr         *linear.RateLimitError
		permErr       *linear.PermissionError
	)
	switch {
	case errors.As(err, &pe):
		return pe.status, pe.msg
	case errors.As(err, &staleErr):
		return http.StatusConflict, staleErr.Error()
	case errors.As(err, &retValErr):
		switch retValErr.Code {
		case "not_found":
			return http.StatusNotFound, retValErr.Message
		case "retarget_cycle":
			return http.StatusConflict, retValErr.Message
		default:
			return http.StatusBadRequest, retValErr.Message
		}
	case errors.As(err, &notAnswerable), errors.As(err, &missingState):
		return http.StatusConflict, err.Error()
	case errors.Is(err, linear.ErrNoAPIKey):
		return http.StatusServiceUnavailable, linear.ErrNoAPIKey.Error()
	case errors.Is(err, linear.ErrAmbiguousAccount):
		return http.StatusConflict, err.Error()
	case errors.Is(err, linear.ErrAccountNotFound):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, linear.ErrProjectNotFound):
		return http.StatusNotFound, "unknown plan"
	case errors.As(err, &permErr):
		return http.StatusForbidden, permErr.Error()
	case errors.As(err, &rlErr):
		return http.StatusTooManyRequests, rlErr.Error()
	default:
		return http.StatusBadGateway, "Linear request failed: " + err.Error()
	}
}

func (s *Server) writePlanError(w http.ResponseWriter, err error) {
	var permErr *linear.PermissionError
	if errors.As(err, &permErr) {
		writeErrorCode(w, http.StatusForbidden, "linear_permission_denied", permErr.Error())
		return
	}
	var staleErr *planmachine.StaleIssueError
	if errors.As(err, &staleErr) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":                    "stale_issue",
			"error":                   staleErr.Error(),
			"issue":                   staleErr.Issue,
			"current_state":           staleErr.CurrentState,
			"current_canonical_state": staleErr.CurrentCanonicalState,
			"current_updated_at":      staleErr.CurrentUpdatedAt.UTC().Format(time.RFC3339Nano),
		})
		return
	}
	var valErr *planmachine.RetargetValidationError
	if errors.As(err, &valErr) {
		status := http.StatusBadRequest
		switch valErr.Code {
		case "not_found":
			status = http.StatusNotFound
		case "retarget_cycle":
			status = http.StatusConflict
		}
		writeErrorCode(w, status, valErr.Code, valErr.Message)
		return
	}
	var rlErr *linear.RateLimitError
	if errors.As(err, &rlErr) && !rlErr.ResetAt.IsZero() {
		if secs := int(time.Until(rlErr.ResetAt).Seconds()); secs > 0 {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", secs))
		}
	}
	status, msg := planErrorStatus(err)
	if status >= http.StatusInternalServerError && status != http.StatusServiceUnavailable {
		s.logger.Warn("plan request failed", "status", status, "err", err)
	}
	writeError(w, status, msg)
}

// planContext outlives the request: a client that disconnects must not cancel
// a fetch other viewers share or cut a sequence of writes short.
func planContext(r *http.Request, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
}

// planIDParam reads and validates the {id} path segment, preserving any
// `<org_slug>:` qualifier for multi-account routing.
func planIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if msg := validate.ValidatePlanID(id); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return "", false
	}
	return strings.TrimSpace(id), true
}

// planAccountParam reads and validates the optional ?account=<org> query param.
func planAccountParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("account")))
	if raw == "" {
		return "", true
	}
	if msg := validate.ValidateOrgSlug(raw); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return "", false
	}
	return raw, true
}

func planIssueParams(w http.ResponseWriter, r *http.Request) (slug, key string, ok bool) {
	slug, ok = planIDParam(w, r)
	if !ok {
		return "", "", false
	}
	key = chi.URLParam(r, "key")
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return "", "", false
	}
	return slug, key, true
}

// decodePlanBody reads a size-bounded JSON body. optional accepts no body.
func decodePlanBody(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxPlanBodyBytes)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil || (optional && errors.Is(err, io.EOF)) {
		return true
	}
	writeError(w, http.StatusBadRequest, "Invalid JSON body")
	return false
}

// decodePlanBodyStrict reads a size-bounded JSON object strictly, rejecting
// unknown fields and trailing data. When optional is true, an empty body is
// accepted as the zero value.
func decodePlanBodyStrict(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	if optional && r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPlanBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if optional && errors.Is(err, io.EOF) {
			return true
		}
		writeError(w, http.StatusBadRequest, "Invalid JSON body: "+err.Error())
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeError(w, http.StatusBadRequest, "Invalid JSON body: unexpected trailing data")
		return false
	}
	return true
}

func (s *Server) loadPlanAccount(ctx context.Context, explicitOrg, rawRef string) (string, PlanLinear, *linear.PlanGraph, error) {
	if !s.useMultiAccountLinear() {
		client, err := s.planClient()
		if err != nil {
			return "", nil, nil, err
		}
		g, err := s.planCache().GetGraph(ctx, rawRef)
		if err != nil {
			return "", nil, nil, err
		}
		return "", client, g, nil
	}
	router, err := s.linearRouter()
	if err != nil {
		return "", nil, nil, err
	}
	accountKey, ref, rc, err := router.ResolveProjectClient(ctx, explicitOrg, rawRef)
	if err != nil {
		return "", nil, nil, err
	}
	g, err := rc.GetProjectGraph(ctx, ref.SlugID)
	if err != nil {
		return accountKey, nil, nil, err
	}
	return accountKey, rc, g, nil
}

func (s *Server) resolvePlanClient(ctx context.Context, explicitOrg, rawRef string) (string, linear.ProjectRef, PlanLinear, error) {
	if !s.useMultiAccountLinear() {
		c, err := s.planClient()
		return "", linear.ParseProjectRef(rawRef), c, err
	}
	router, err := s.linearRouter()
	if err != nil {
		return "", linear.ProjectRef{}, nil, err
	}
	return router.ResolveProjectClient(ctx, explicitOrg, rawRef)
}

func (s *Server) planConfigured() bool {
	if !s.useMultiAccountLinear() {
		_, err := s.planClient()
		return !errors.Is(err, linear.ErrNoAPIKey)
	}
	store, err := s.linearAccountStore()
	if err != nil {
		return false
	}
	accs, err := store.ListAccounts()
	return err == nil && len(accs) > 0
}

func (s *Server) planOrgInfo(accountKey, projectURL string) (orgSlug, orgName string) {
	if !s.useMultiAccountLinear() {
		return "", ""
	}
	if accountKey != "" {
		if store, err := s.linearAccountStore(); err == nil {
			if acc, rerr := store.ResolveAccount(accountKey); rerr == nil && acc.Metadata.Source == linear.AccountSourceAccounts {
				return acc.Metadata.OrgSlug, acc.Metadata.OrgName
			}
		}
	}
	if parsed := linear.ParseProjectRef(projectURL); parsed.OrgSlug != "" {
		return parsed.OrgSlug, ""
	}
	return "", ""
}

func findPlanIssue(g *linear.PlanGraph, key string) (linear.Issue, error) {
	for _, iss := range g.Issues {
		if iss.Identifier == key {
			return iss, nil
		}
	}
	return linear.Issue{}, planErrorf(http.StatusNotFound, "issue %s is not in this plan", key)
}

// planWake reports the wake of one workspace. Loop is false when nothing will
// consume the marker: the workspace has no operator-loop cron entry.
type planWake struct {
	Workspace string `json:"workspace"`
	Loop      bool   `json:"loop"`
}

// planWakes reports who was woken after a write. Unreadable workspaces are not
// woken: they may belong to no plan.
type planWakes struct {
	Woke       []planWake `json:"woke"`
	Unreadable []string   `json:"unreadable"`
}

// wakePlanWorkspaces writes each workspace's trigger into operator/host.wake
// and notifies HostLoop. The Linear write it follows is already durable, so a
// failure here is only logged. muted reflects !s.planCronTicker().
func (s *Server) wakePlanWorkspaces(servers []string, reason string) (out []planWake, muted map[string]bool) {
	out, muted = []planWake{}, map[string]bool{}
	wakePath, err := s.hostWakePath()
	tickerOn := s.planCronTicker()
	wroteAny := false
	for _, server := range servers {
		wake := planWake{Workspace: server}
		werr := err
		if werr == nil {
			werr = operator.WriteHostWake(wakePath, server, reason, s.now())
		}
		if werr != nil {
			s.logger.Warn("plan wake marker not written", "server", server, "err", werr)
		} else {
			wake.Loop = tickerOn
			wroteAny = true
		}
		muted[server] = !tickerOn
		out = append(out, wake)
	}
	if wroteAny {
		s.notifyHostWake()
	}
	return out, muted
}

type planBindBody struct {
	Server   string `json:"server"`
	Takeover bool   `json:"takeover,omitempty"`
}

type planBindResponse struct {
	Workspace     string `json:"workspace"`
	SlugID        string `json:"slug_id"`
	OrgSlug       string `json:"org_slug,omitempty"`
	Name          string `json:"name"`
	Previous      string `json:"previous"`
	OwnerHost     string `json:"owner_host,omitempty"`
	PreviousOwner string `json:"previous_owner,omitempty"`
	accountKey    string
	projectURL    string
}

func (s *Server) selfOwnerIdentity() (string, func(string) bool) {
	stored := settings.Load()
	inst := strings.TrimSpace(stored.InstanceName)
	hostShort := hosts.ShortHostLabel(s.hostname)
	canon := s.canonicalURL()

	info := hosts.HealthInfo{
		Hostname:     s.hostname,
		InstanceName: inst,
		CanonicalURL: canon,
	}
	derived, err := hosts.DeriveName(info)
	if err != nil {
		derived = strings.ToLower(strings.TrimSpace(cmp.Or(inst, hostShort)))
	}

	seen := map[string]bool{}
	var selfNames []string
	add := func(raw string) {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" || seen[lower] {
			return
		}
		seen[lower] = true
		selfNames = append(selfNames, lower)
	}
	add(derived)
	add(inst)
	add(hostShort)
	if canon != "" {
		if u, uErr := url.Parse(canon); uErr == nil {
			add(hosts.ShortHostLabel(u.Hostname()))
		}
	}

	selfOrigins := s.selfOrigins()
	matches := func(owner string) bool {
		return hosts.MatchesOwnerHost(owner, selfNames, canon, selfOrigins)
	}
	return derived, matches
}

// handlePlanBind serves POST /api/plans/{id}/bind.
func (s *Server) handlePlanBind(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planBindBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if s.useGridPlans() {
		if body.Server != "" && gridv2.ValidateHostID(body.Server) != nil {
			if msg := validate.ValidateServerName(body.Server); msg != "" {
				writeError(w, http.StatusBadRequest, msg)
				return
			}
		}
		if rejectDaemonWorkspaceCreate(w, body.Server) {
			return
		}
	} else {
		if msg := validate.ValidateServerName(body.Server); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		if rejectDaemonWorkspaceCreate(w, body.Server) {
			return
		}
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	res, err := s.bindPlanWithAccount(ctx, explicitOrg, slug, body.Server, body.Takeover)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	s.invalidatePlanCache(res.accountKey, res.SlugID)
	woke, muted := s.wakePlanWorkspaces([]string{res.Workspace}, planBindWakeReason)
	if pk, kerr := serverruntime.ResolvePlanKeyFromContext(cmp.Or(res.OrgSlug, res.accountKey), res.projectURL, slug, res.SlugID); kerr == nil {
		for _, wk := range woke {
			s.kickPlanTick(wk.Workspace, pk, muted[wk.Workspace])
		}
	}
	s.NotifyPlansChanged(res.SlugID, linear.ExtractProjectSlug(res.Previous))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) bindPlanWithAccount(ctx context.Context, explicitOrg, rawSlug, server string, takeover bool) (planBindResponse, error) {
	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, rawSlug)
	if err != nil {
		return planBindResponse{}, err
	}
	if s.useGridPlans() && s.plans.listServers == nil {
		sv := s.getGridService()
		if sv == nil {
			return planBindResponse{}, planErrorf(http.StatusInternalServerError, "grid service unavailable")
		}
		doc, derr := sv.Store().ReadWorkspace(ctx)
		if derr != nil {
			return planBindResponse{}, planErrorf(http.StatusInternalServerError, "read host workspace: %v", derr)
		}
		if server != "" && server != doc.HostID && server != doc.Name {
			return planBindResponse{}, planErrorf(http.StatusNotFound, "no workspace %q (host workspace is %s)", server, doc.HostID)
		}
		server = doc.HostID
	} else {
		// Setting an option would start a server that is not running.
		live, err := s.planListServers(ctx)
		if err != nil {
			return planBindResponse{}, planErrorf(http.StatusInternalServerError, "list workspaces: %v", err)
		}
		if !slices.Contains(live, server) {
			return planBindResponse{}, planErrorf(http.StatusNotFound, "no workspace %q", server)
		}
	}
	project, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		return planBindResponse{}, err
	}
	// Share the per-project content lock with answer, reject, policy, and
	// execution-host so owner_host stamping never clobbers concurrent
	// Project.content edits.
	unlock := s.plans.locks.lock("content:" + project.SlugID)
	defer unlock()
	project, err = client.GetProject(ctx, project.SlugID)
	if err != nil {
		return planBindResponse{}, err
	}
	return s.bindPlanLocked(ctx, accountKey, client, project, server, takeover)
}

// bindPlanLocked stamps owner_host in Linear and binds server to project.
// Callers MUST hold s.plans.locks.lock("content:" + project.SlugID) and pass a
// freshly fetched project.
func (s *Server) bindPlanLocked(ctx context.Context, accountKey string, client PlanLinear, project linear.Project, server string, takeover bool) (planBindResponse, error) {
	selfHost, isSelf := s.selfOwnerIdentity()
	currentOwner := strings.TrimSpace(project.Policy.OwnerHost)
	previousOwner := ""
	if currentOwner != "" && !isSelf(currentOwner) {
		if !takeover {
			return planBindResponse{}, planErrorf(
				http.StatusConflict,
				"plan %s is owned by host %q (this host: %q); pass takeover: true to transfer ownership",
				project.SlugID, currentOwner, selfHost,
			)
		}
		previousOwner = currentOwner
	}

	previous := ""
	if !s.isGridMultiPlanHost() {
		var berr error
		previous, berr = s.planBoundProject(ctx, server)
		if berr != nil {
			return planBindResponse{}, planErrorf(http.StatusInternalServerError, "read the current binding: %v", berr)
		}
	}

	stampedOwner := false
	updatedContent := project.Content
	if selfHost != "" && (currentOwner == "" || !strings.EqualFold(currentOwner, selfHost)) {
		updatedContent = linear.UpdateProjectPolicy(project.Content, linear.PolicyPatch{OwnerHost: &selfHost})
		if err := client.UpdateProjectContent(ctx, project.ID, updatedContent); err != nil {
			s.invalidatePlanCache(accountKey, project.SlugID)
			return planBindResponse{}, err
		}
		stampedOwner = true
		s.invalidatePlanCache(accountKey, project.SlugID)
	}

	orgSlug, _ := s.planOrgInfo(accountKey, project.URL)
	if orgSlug == "" {
		orgSlug = linear.ParseProjectRef(project.URL).OrgSlug
	}
	if orgSlug == "" && project.URL != "" {
		if u, uerr := url.Parse(project.URL); uerr == nil {
			segs := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(segs) >= 2 && segs[1] == "project" && segs[0] != "" {
				orgSlug = strings.ToLower(segs[0])
			}
		}
	}
	bindTarget := project.SlugID
	if orgSlug != "" {
		bindTarget = orgSlug + ":" + project.SlugID
	} else if s.useMultiAccountLinear() {
		if router, rerr := s.linearRouter(); rerr == nil && router != nil {
			bindTarget = router.BindingTargetForAccount(accountKey, project.SlugID)
		}
	}
	if err := s.planBindProject(ctx, server, bindTarget); err != nil {
		if stampedOwner {
			restored := linear.UpdateProjectPolicy(updatedContent, linear.PolicyPatch{OwnerHost: &currentOwner})
			if rerr := client.UpdateProjectContent(ctx, project.ID, restored); rerr != nil {
				s.logger.Warn("rollback owner_host after bind failure failed", "project", project.SlugID, "err", rerr)
			}
			s.invalidatePlanCache(accountKey, project.SlugID)
		}
		return planBindResponse{}, planErrorf(http.StatusInternalServerError, "bind workspace: %v", err)
	}
	if _, _, lerr := client.AddProjectLabel(ctx, project.SlugID, linear.PlanProjectLabel, linear.PlanProjectLabelColor); lerr != nil {
		s.logger.Warn("plan bind auto-label failed", "project", project.SlugID, "err", lerr)
	}
	return planBindResponse{
		Workspace:     server,
		SlugID:        project.SlugID,
		OrgSlug:       orgSlug,
		Name:          project.Name,
		Previous:      previous,
		OwnerHost:     selfHost,
		PreviousOwner: previousOwner,
		accountKey:    accountKey,
		projectURL:    project.URL,
	}, nil
}

// handlePlanRefresh serves POST /api/plans/{id}/refresh.
func (s *Server) handlePlanRefresh(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()
	var (
		accountKey string
		g          *linear.PlanGraph
		err        error
	)
	if !s.useMultiAccountLinear() {
		if _, err := s.planClient(); err != nil {
			s.writePlanError(w, err)
			return
		}
		s.planCache().InvalidateProjects()
		g, err = s.planCache().RefreshGraph(ctx, slug)
	} else {
		var router *linear.MultiHostCache
		router, err = s.linearRouter()
		if err == nil {
			var ref linear.ProjectRef
			accountKey, ref, err = router.ResolveProjectAccount(ctx, explicitOrg, slug)
			if err == nil {
				var hc *linear.HostCache
				hc, err = router.CacheFor(accountKey)
				if err == nil {
					hc.InvalidateProjects()
					g, err = hc.RefreshGraph(ctx, ref.SlugID)
					if err == nil && g != nil {
						router.IndexGraph(accountKey, g)
					}
				}
			}
		}
	}
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	s.kickStatusRefresh()
	detail, err := s.planDetailWithAccount(ctx, accountKey, g)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	s.NotifyPlansChanged(g.Project.SlugID)
	writeJSON(w, http.StatusOK, detail)
}

type planAnswerBody struct {
	Result string `json:"result"`
	Gist   string `json:"gist"`
}

type planAnswerResponse struct {
	Issue  string               `json:"issue"`
	State  string               `json:"state"`
	Result *linear.ResultRecord `json:"result"`
	planWakes
}

// handlePlanAnswer serves POST /api/plans/{id}/issues/{key}/answer.
func (s *Server) handlePlanAnswer(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planAnswerBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	answer := planmachine.Answer{Result: body.Result, Gist: body.Gist}
	if err := answer.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err == nil {
		_, err = findPlanIssue(g, key)
	}
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	// One content write per project at a time: ## Decisions So Far and ## Policy
	// share Project.content and are written back whole.
	unlock := s.plans.locks.lock("content:" + g.Project.SlugID)
	defer unlock()
	record, err := planmachine.RecordAnswer(ctx, planAnswerClient{client, s}, g.Project.SlugID, key, answer)
	// Dropped on failure too: earlier steps may already be written.
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	woke := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, planAnswerWakePrefix+key)
	s.NotifyPlansChanged(g.Project.SlugID)
	writeJSON(w, http.StatusOK, planAnswerResponse{Issue: key, State: linear.StateDone, Result: record, planWakes: woke})
}

type planRejectBody struct {
	Reason string `json:"reason"`
}

// handlePlanReject serves POST /api/plans/{id}/issues/{key}/reject.
func (s *Server) handlePlanReject(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planRejectBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if err := planmachine.ValidateRejectReason(body.Reason); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err == nil {
		_, err = findPlanIssue(g, key)
	}
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	// Share the per-project content lock with handlePlanAnswer and handlePlanPolicy.
	unlock := s.plans.locks.lock("content:" + g.Project.SlugID)
	defer unlock()
	record, err := planmachine.RecordReject(ctx, planAnswerClient{client, s}, g.Project.SlugID, key, body.Reason)
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	woke := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, planRejectWakePrefix+key)
	s.NotifyPlansChanged(g.Project.SlugID)
	writeJSON(w, http.StatusOK, planAnswerResponse{Issue: key, State: linear.StateCanceled, Result: record, planWakes: woke})
}

func (s *Server) wakeBoundWorkspaces(ctx context.Context, accountKey string, p linear.Project, reason string) planWakes {
	servers, unreadable, err := s.boundWorkspaces(ctx, p)
	if err != nil {
		s.logger.Warn("plan wake skipped", "project", p.SlugID, "err", err)
	}
	woke, muted := s.wakePlanWorkspaces(servers, reason)
	if pk, kerr := serverruntime.ResolvePlanKeyFromContext(accountKey, p.URL, "", p.SlugID); kerr == nil {
		for _, w := range woke {
			s.kickPlanTick(w.Workspace, pk, muted[w.Workspace])
		}
	}
	return planWakes{Woke: woke, Unreadable: append([]string{}, unreadable...)}
}

// planAnswerClient serves team schemas from the shared cache.
type planAnswerClient struct {
	PlanLinear
	s *Server
}

func (c planAnswerClient) GetTeamSchema(ctx context.Context, teamID string) (linear.TeamSchema, error) {
	if c.s != nil && c.s.useMultiAccountLinear() && c.PlanLinear != nil {
		return c.PlanLinear.GetTeamSchema(ctx, teamID)
	}
	return c.s.planCache().GetTeamSchema(ctx, teamID)
}

// planTargetState is the closed set of states a human may move an issue to.
type planTargetState string

const (
	planTargetBacklog    planTargetState = linear.StateBacklog
	planTargetReady      planTargetState = linear.StateReady
	planTargetNeedsInput planTargetState = linear.StateNeedsInput
	planTargetCanceled   planTargetState = linear.StateCanceled
)

// parsePlanTargetState accepts the four permitted states and Todo for Ready.
// Done needs an answer, and In Progress and In Review are claims Tick owns.
func parsePlanTargetState(raw string) (planTargetState, error) {
	switch raw {
	case string(planTargetBacklog):
		return planTargetBacklog, nil
	case string(planTargetReady), "Todo":
		return planTargetReady, nil
	case string(planTargetNeedsInput):
		return planTargetNeedsInput, nil
	case string(planTargetCanceled):
		return planTargetCanceled, nil
	case linear.StateDone:
		return "", errors.New("Done is recorded with an answer: POST .../issues/{key}/answer")
	default:
		return "", errors.New("state must be one of: Backlog, Ready, Needs Input, Canceled")
	}
}

type planStateBody struct {
	State             string `json:"state"`
	ExpectedUpdatedAt string `json:"expected_updated_at,omitempty"`
}

type planStateResponse struct {
	Issue              string `json:"issue"`
	State              string `json:"state"`
	StateName          string `json:"state_name,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
	WorkerStillRunning bool   `json:"worker_still_running,omitempty"`
	LiveTabs           int    `json:"live_tabs,omitempty"`
	planWakes
}

func parseOptionalUpdatedAt(raw string) (time.Time, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false, nil
	}
	ts, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, false, errors.New("expected_updated_at must be an RFC3339 timestamp")
	}
	return ts, true, nil
}

func matchesExpectedUpdatedAt(fresh linear.Issue, expected time.Time) bool {
	return fresh.UpdatedAt.UTC().Truncate(time.Millisecond).Equal(expected.UTC().Truncate(time.Millisecond))
}

func writeStaleIssueConflict(w http.ResponseWriter, fresh linear.Issue) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"code":                    "stale_issue",
		"error":                   fmt.Sprintf("%s was modified in Linear since last loaded; refresh and retry", fresh.Identifier),
		"issue":                   fresh.Identifier,
		"current_state":           cmp.Or(fresh.StateName, fresh.CanonicalState),
		"current_canonical_state": fresh.CanonicalState,
		"current_updated_at":      fresh.UpdatedAt.UTC().Format(time.RFC3339Nano),
	})
}

// handlePlanState serves POST /api/plans/{id}/issues/{key}/state.
func (s *Server) handlePlanState(w http.ResponseWriter, r *http.Request) {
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
	var body planStateBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	expectedUpdatedAt, hasExpected, err := parseOptionalUpdatedAt(body.ExpectedUpdatedAt)
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	if body.State == linear.StateDone {
		s.refuseManualPlanDone(w, ctx, explicitOrg, rawID, key)
		return
	}

	target, err := parsePlanTargetState(body.State)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if rawID == "_" {
		accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, "_", key)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		fresh, err := client.GetIssue(ctx, key)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		if hasExpected && !matchesExpectedUpdatedAt(fresh, expectedUpdatedAt) {
			s.invalidatePlanCache(accountKey, fresh.ProjectSlug)
			writeStaleIssueConflict(w, fresh)
			return
		}
		moved, err := planmachine.MoveIssueReturning(ctx, planAnswerClient{client, s}, fresh, string(target))
		s.invalidatePlanCache(accountKey, fresh.ProjectSlug)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		liveTabs := 0
		if projRef := cmp.Or(fresh.ProjectSlug, fresh.ProjectID); projRef != "" {
			if ws, _, berr := s.boundWorkspaces(ctx, linear.Project{SlugID: fresh.ProjectSlug, ID: fresh.ProjectID, URL: fresh.URL}); berr == nil && len(ws) > 0 {
				tabs, _, _ := s.planTabs(ctx, ws)
				liveTabs = len(tabs[fresh.Identifier])
			}
		}
		var updatedStr string
		if !moved.UpdatedAt.IsZero() {
			updatedStr = moved.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
		s.NotifyPlansChanged(fresh.ProjectSlug)
		writeJSON(w, http.StatusOK, planStateResponse{
			Issue:              fresh.Identifier,
			State:              string(target),
			StateName:          cmp.Or(moved.StateName, string(target)),
			UpdatedAt:          updatedStr,
			WorkerStillRunning: liveTabs > 0,
			LiveTabs:           liveTabs,
			planWakes:          planWakes{Woke: []planWake{}},
		})
		return
	}
	accountKey, client, g, err := s.loadPlanAccount(ctx, explicitOrg, rawID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	issue, err := findPlanIssue(g, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	fresh, err := client.GetIssue(ctx, issue.ID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if hasExpected && !matchesExpectedUpdatedAt(fresh, expectedUpdatedAt) {
		s.invalidatePlanCache(accountKey, g.Project.SlugID)
		writeStaleIssueConflict(w, fresh)
		return
	}
	moved, err := planmachine.MoveIssueReturning(ctx, planAnswerClient{client, s}, fresh, string(target))
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	workspaces, _, _ := s.boundWorkspaces(ctx, g.Project)
	tabs, _, _ := s.planTabs(ctx, workspaces)
	liveTabs := len(tabs[key])
	woke := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, planStateWakePrefix+key)
	s.NotifyPlansChanged(g.Project.SlugID)
	var updatedStr string
	if !moved.UpdatedAt.IsZero() {
		updatedStr = moved.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, planStateResponse{
		Issue:              key,
		State:              string(target),
		StateName:          cmp.Or(moved.StateName, string(target)),
		UpdatedAt:          updatedStr,
		WorkerStillRunning: liveTabs > 0,
		LiveTabs:           liveTabs,
		planWakes:          woke,
	})
}

func (s *Server) refuseManualPlanDone(w http.ResponseWriter, ctx context.Context, explicitOrg, rawID, key string) {
	var (
		iss    linear.Issue
		policy linear.ProjectPolicy
	)
	if rawID == "_" {
		_, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, "_", key)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		iss, err = client.GetIssue(ctx, key)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		if projRef := cmp.Or(iss.ProjectSlug, iss.ProjectID); projRef != "" {
			if proj, perr := client.GetProject(ctx, projRef); perr == nil {
				policy = proj.Policy
			}
		}
	} else {
		_, _, g, err := s.loadPlanAccount(ctx, explicitOrg, rawID)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		iss, err = findPlanIssue(g, key)
		if err != nil {
			s.writePlanError(w, err)
			return
		}
		policy = g.Project.Policy
	}

	effMode, _ := linear.ResolveExecutionMode(iss, policy)
	//exhaustive:enforce
	switch effMode {
	case linear.ExecutionModeHuman:
		writeError(w, http.StatusBadRequest, "Done is recorded with an answer: POST .../issues/{key}/answer")
	case linear.ExecutionModeOperator:
		writeErrorCode(w, http.StatusConflict, "manual_done_blocked", fmt.Sprintf("cannot manually mark %s Done (mode=operator): Plan Operator must use `grid plan report %s --pass` with evidence", iss.Identifier, iss.Identifier))
	case linear.ExecutionModeFab, linear.ExecutionModeCode:
		writeErrorCode(w, http.StatusConflict, "manual_done_blocked", fmt.Sprintf("cannot manually mark %s Done (mode=%s): gridd requires verified PR and merge evidence", iss.Identifier, effMode))
	case linear.ExecutionModeAgent:
		writeErrorCode(w, http.StatusConflict, "manual_done_blocked", fmt.Sprintf("cannot manually mark %s Done (mode=agent): gridd requires verified current-attempt ## Result and finished worker evidence", iss.Identifier))
	case "":
		writeErrorCode(w, http.StatusConflict, "manual_done_blocked", fmt.Sprintf("cannot manually mark %s Done: execution mode is unset (Choose execution mode)", iss.Identifier))
	}
}

type planPolicyResponse struct {
	ProjectSlug string               `json:"project_slug"`
	Policy      linear.ProjectPolicy `json:"policy"`
	planWakes
}

// handlePlanPolicy serves POST /api/plans/{id}/policy.
func (s *Server) handlePlanPolicy(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var patch linear.PolicyPatch
	if !decodePlanBodyStrict(w, r, &patch, false) {
		return
	}
	if err := patch.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	// Share the per-project content lock with handlePlanAnswer so concurrent
	// ## Policy and ## Decisions So Far edits never clobber each other.
	unlock := s.plans.locks.lock("content:" + g.Project.SlugID)
	defer unlock()

	proj, err := client.GetProject(ctx, g.Project.SlugID)
	if err != nil {
		s.invalidatePlanCache(accountKey, g.Project.SlugID)
		s.writePlanError(w, err)
		return
	}
	updated := linear.UpdateProjectPolicy(proj.Content, patch)
	err = client.UpdateProjectContent(ctx, proj.ID, updated)
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	woke := s.wakeBoundWorkspaces(ctx, accountKey, proj, planPolicyWakePrefix+proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	writeJSON(w, http.StatusOK, planPolicyResponse{
		ProjectSlug: proj.SlugID,
		Policy:      linear.ParseProjectPolicy(updated),
		planWakes:   woke,
	})
}

type planLinkBody struct {
	Account string `json:"account,omitempty"`
}

type planLinkResponse struct {
	SlugID  string `json:"slug_id"`
	Name    string `json:"name"`
	OrgSlug string `json:"org_slug,omitempty"`
	OrgName string `json:"org_name,omitempty"`
	Label   string `json:"label"`
	Linked  bool   `json:"linked"`
	Changed bool   `json:"changed"`
}

// handlePlanLink serves POST /api/plans/{id}/link.
func (s *Server) handlePlanLink(w http.ResponseWriter, r *http.Request) {
	s.handlePlanLabelMutation(w, r, true)
}

// handlePlanUnlink serves POST /api/plans/{id}/unlink.
func (s *Server) handlePlanUnlink(w http.ResponseWriter, r *http.Request) {
	s.handlePlanLabelMutation(w, r, false)
}

func (s *Server) handlePlanLabelMutation(w http.ResponseWriter, r *http.Request, link bool) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planLinkBody
	if !decodePlanBodyStrict(w, r, &body, true) {
		return
	}
	if bodyAcct := strings.ToLower(strings.TrimSpace(body.Account)); bodyAcct != "" {
		if msg := validate.ValidateOrgSlug(bodyAcct); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		if explicitOrg != "" && explicitOrg != bodyAcct {
			writeError(w, http.StatusBadRequest, "conflicting account in query and body")
			return
		}
		explicitOrg = bodyAcct
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	lockSlug := cmp.Or(ref.SlugID, linear.ExtractProjectSlug(slug), slug)
	unlock := s.plans.locks.lock("content:" + lockSlug)
	defer unlock()

	var (
		proj    linear.Project
		changed bool
	)
	if link {
		proj, changed, err = client.AddProjectLabel(ctx, lockSlug, linear.PlanProjectLabel, linear.PlanProjectLabelColor)
	} else {
		proj, changed, err = client.RemoveProjectLabel(ctx, lockSlug, linear.PlanProjectLabel)
	}
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	resolvedSlug := cmp.Or(proj.SlugID, lockSlug)
	s.invalidatePlanCache(accountKey, resolvedSlug)
	s.NotifyPlansChanged(resolvedSlug)
	orgSlug, orgName := s.planOrgInfo(accountKey, proj.URL)
	writeJSON(w, http.StatusOK, planLinkResponse{
		SlugID:  resolvedSlug,
		Name:    proj.Name,
		OrgSlug: orgSlug,
		OrgName: orgName,
		Label:   linear.PlanProjectLabel,
		Linked:  link,
		Changed: changed,
	})
}
