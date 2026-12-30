package gridclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"grid/internal/gridstore"
	"grid/internal/hosts"
	"grid/internal/promptscan"
	"grid/internal/riff"
)

const (
	// EnvAPIToken is the environment variable carrying an optional bearer token
	// for authenticated remote targets (never persisted in hosts.yaml).
	EnvAPIToken = "GRID_API_TOKEN"

	// HeaderAPIVersion is the HTTP header carrying the negotiated Grid API version.
	HeaderAPIVersion = "X-Grid-Api-Version"

	// DefaultClientAPIMin / DefaultClientAPIMax bound the API versions this client supports.
	DefaultClientAPIMin = 1
	DefaultClientAPIMax = 1

	DeadlineRead      = 10 * time.Second
	DeadlineMutate    = 15 * time.Second
	DeadlineImport    = 30 * time.Second
	DeadlineTerminal  = 15 * time.Second
	DeadlineRiff      = 90 * time.Second
	DeadlineAwaitCap  = 320 * time.Second
	DeadlinePlanRead  = 30 * time.Second
	DeadlinePlanWrite = 75 * time.Second
	DeadlinePlanTick  = 300 * time.Second
	DeadlineAutopilot = 120 * time.Second
	DeadlineCronTick  = 60 * time.Second

	maxResponseBytes      = 4 * 1024 * 1024
	reconcilePollInterval = 100 * time.Millisecond
	reconcileWindow       = 10 * time.Second
)

// Options configures a Grid Host API Client.
type Options struct {
	Target         Target
	HTTPClient     *http.Client
	APIToken       string
	ClientAPIMin   int
	ClientAPIMax   int
	RequestTimeout time.Duration // optional test override for request timeout
}

// Client communicates with a local or remote gridd/grid serve HTTP API.
type Client struct {
	target         Target
	httpClient     *http.Client
	apiToken       string
	apiMin         int
	apiMax         int
	requestTimeout time.Duration

	negMu             sync.Mutex
	negotiated        bool
	negotiatedVersion int
	health            hosts.HealthInfo
}

// New constructs a Client for target.
func New(opts Options) *Client {
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	token := strings.TrimSpace(opts.APIToken)
	if token == "" {
		token = strings.TrimSpace(os.Getenv(EnvAPIToken))
	}
	apiMin := opts.ClientAPIMin
	if apiMin <= 0 {
		apiMin = DefaultClientAPIMin
	}
	apiMax := opts.ClientAPIMax
	if apiMax < apiMin {
		apiMax = DefaultClientAPIMax
		if apiMax < apiMin {
			apiMax = apiMin
		}
	}
	return &Client{
		target:         opts.Target,
		httpClient:     hc,
		apiToken:       token,
		apiMin:         apiMin,
		apiMax:         apiMax,
		requestTimeout: opts.RequestTimeout,
	}
}

// Target returns the resolved Target metadata for this client.
func (c *Client) Target() Target { return c.target }

// NegotiatedVersion returns the API version negotiated via GET /api/health.
func (c *Client) NegotiatedVersion() int {
	c.negMu.Lock()
	defer c.negMu.Unlock()
	if c.negotiatedVersion == 0 {
		return c.apiMin
	}
	return c.negotiatedVersion
}

func (c *Client) effectiveDeadline(opDefault time.Duration) time.Duration {
	if c.requestTimeout > 0 {
		return c.requestTimeout
	}
	return opDefault
}

// EnsureCompatible probes GET /api/health and negotiates API version
// compatibility before any mutation. Incompatible servers fail closed.
func (c *Client) EnsureCompatible(ctx context.Context) (hosts.HealthInfo, error) {
	c.negMu.Lock()
	if c.negotiated {
		h := c.health
		c.negMu.Unlock()
		return h, nil
	}
	c.negMu.Unlock()

	if c.target.Origin == "" {
		return hosts.HealthInfo{}, &ClientError{
			Kind:    ErrKindUsage,
			Target:  c.target,
			Message: "host target has no origin URL",
			Remedy:  "pass a valid --host or check 'grid hosts default'",
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, c.effectiveDeadline(DeadlineRead))
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, c.target.Origin+"/api/health", nil)
	if err != nil {
		return hosts.HealthInfo{}, &ClientError{
			Kind:    ErrKindUsage,
			Target:  c.target,
			Message: fmt.Sprintf("build health request: %v", err),
			Cause:   err,
		}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return hosts.HealthInfo{}, c.classifyTransportErr(err, probeCtx, ctx, false)
	}
	defer resp.Body.Close()

	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 128*1024+1))
	if rerr != nil {
		return hosts.HealthInfo{}, c.classifyTransportErr(rerr, probeCtx, ctx, false)
	}
	if resp.StatusCode != http.StatusOK {
		return hosts.HealthInfo{}, c.classifyHTTPError(resp.StatusCode, raw)
	}

	var info hosts.HealthInfo
	if uerr := json.Unmarshal(raw, &info); uerr != nil {
		return hosts.HealthInfo{}, &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("invalid /api/health JSON from %s: %v", c.target.DisplayHost(), uerr),
			Remedy:  unreachableRemedy(c.target),
			Cause:   uerr,
		}
	}
	if info.Status != "ok" {
		return hosts.HealthInfo{}, &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("server health check returned status %q", info.Status),
			Remedy:  unreachableRemedy(c.target),
		}
	}

	var srvAPI hosts.HealthAPIVersion
	if info.API != nil {
		srvAPI = *info.API
	}
	ver, nerr := hosts.NegotiateAPIVersion(c.apiMin, c.apiMax, srvAPI)
	if nerr != nil {
		return hosts.HealthInfo{}, &ClientError{
			Kind:    ErrKindIncompatible,
			Target:  c.target,
			Message: nerr.Error(),
			Remedy:  fmt.Sprintf("upgrade or align grid client and server on %s", c.target.DisplayHost()),
			Cause:   nerr,
		}
	}

	if info.Capabilities != nil && !info.Capabilities.GridStore {
		return hosts.HealthInfo{}, &ClientError{
			Kind:    ErrKindPrecondition,
			Target:  c.target,
			Message: "server does not advertise gridStore capability",
			Remedy:  fmt.Sprintf("upgrade server on %s to a Grid-capable gridd/grid release", c.target.DisplayHost()),
		}
	}

	c.negMu.Lock()
	c.negotiated = true
	c.negotiatedVersion = ver
	c.health = info
	c.negMu.Unlock()
	return info, nil
}

func (c *Client) newRequest(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.target.Origin+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(HeaderAPIVersion, strconv.Itoa(c.NegotiatedVersion()))
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}
	return req, nil
}

func (c *Client) doOnce(ctx context.Context, method, path string, timeout time.Duration, reqBody, outResp any, neverReplay bool) error {
	opCtx, cancel := context.WithTimeout(ctx, c.effectiveDeadline(timeout))
	defer cancel()

	req, err := c.newRequest(opCtx, method, path, reqBody)
	if err != nil {
		return &ClientError{
			Kind:    ErrKindUsage,
			Target:  c.target,
			Message: err.Error(),
			Cause:   err,
		}
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return c.classifyTransportErr(err, opCtx, ctx, neverReplay)
	}
	defer resp.Body.Close()

	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if rerr != nil {
		return c.classifyTransportErr(rerr, opCtx, ctx, neverReplay)
	}
	if len(raw) > maxResponseBytes {
		return &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("response from %s exceeded %d bytes", path, maxResponseBytes),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.classifyHTTPError(resp.StatusCode, raw)
	}
	if outResp != nil && len(raw) > 0 {
		if uerr := json.Unmarshal(raw, outResp); uerr != nil {
			return &ClientError{
				Kind:    ErrKindOperational,
				Target:  c.target,
				Message: fmt.Sprintf("decode response from %s: %v", path, uerr),
				Cause:   uerr,
			}
		}
	}
	return nil
}

func isAmbiguousNetErr(err error, opCtx, parentCtx context.Context) bool {
	if err == nil {
		return false
	}
	if errors.Is(opCtx.Err(), context.DeadlineExceeded) && parentCtx.Err() == nil {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() || errors.Is(ue.Err, io.EOF) || errors.Is(ue.Err, io.ErrUnexpectedEOF) {
			return true
		}
	}
	return false
}

func (c *Client) classifyTransportErr(err error, opCtx, parentCtx context.Context, neverReplay bool) *ClientError {
	if isAmbiguousNetErr(err, opCtx, parentCtx) {
		remedy := "inspect server state or retry safely with op_id reconciliation"
		kind := ErrKindTimeout
		if neverReplay {
			kind = ErrKindAmbiguousTimeout
			remedy = "terminal input was NOT replayed; inspect the terminal with 'grid mux capture' or 'grid mux await' before deciding whether to send again"
		}
		return &ClientError{
			Kind:    kind,
			Target:  c.target,
			Message: fmt.Sprintf("request to %s timed out or dropped ambiguously (%v)", c.target.DisplayHost(), err),
			Remedy:  remedy,
			Cause:   err,
		}
	}
	cause := err
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		cause = ue.Err
	}
	return &ClientError{
		Kind:    ErrKindUnreachable,
		Target:  c.target,
		Message: fmt.Sprintf("host %s is unreachable (%v)", c.target.DisplayHost(), cause),
		Remedy:  unreachableRemedy(c.target),
		Cause:   err,
	}
}

func (c *Client) classifyHTTPError(status int, raw []byte) *ClientError {
	var doc struct {
		Error    string `json:"error"`
		Code     string `json:"code"`
		Hint     string `json:"hint"`
		ExitCode int    `json:"exit_code"`
	}
	_ = json.Unmarshal(raw, &doc)
	msg := strings.TrimSpace(doc.Error)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d from %s", status, c.target.DisplayHost())
	}

	var kind ErrorKind
	remedy := strings.TrimSpace(doc.Hint)

	switch {
	case status == http.StatusUnauthorized || doc.Code == "unauthorized":
		kind = ErrKindUnauthorized
		if remedy == "" {
			remedy = fmt.Sprintf("set matching %s in the environment (never in hosts.yaml) or verify Tailscale access on %s", EnvAPIToken, c.target.DisplayHost())
		}
	case status == http.StatusForbidden:
		kind = ErrKindUnauthorized
		if remedy == "" {
			remedy = fmt.Sprintf("verify Tailscale or bearer token access on %s", c.target.DisplayHost())
		}
	case status == http.StatusUpgradeRequired || doc.Code == "incompatible_api_version" || doc.Code == "incompatible_schema_version":
		kind = ErrKindIncompatible
		if remedy == "" {
			remedy = fmt.Sprintf("upgrade or align client and server versions on %s", c.target.DisplayHost())
		}
	case doc.Code == "stale_target" || doc.Code == "gone":
		kind = ErrKindStaleTarget
		if remedy == "" {
			remedy = "re-resolve target with 'grid grid resolve' or list live terminals with 'grid mux panes'"
		}
	case doc.Code == "subprocess" || doc.ExitCode == 3:
		kind = ErrKindSubprocess
	case doc.Code == "precondition" || doc.ExitCode == 1:
		kind = ErrKindPrecondition
	case status == http.StatusBadRequest || doc.Code == "validation" || doc.Code == "invalid_request" || doc.ExitCode == 2:
		kind = ErrKindValidation
	case status == http.StatusNotFound || doc.Code == "not_found":
		kind = ErrKindNotFound
	case status == http.StatusConflict || doc.Code == "rev_conflict" || doc.Code == "idempotency_conflict" || doc.Code == "agent_busy" || doc.Code == "agent_waiting" || doc.Code == "protected" || doc.Code == "duplicate_slug":
		kind = ErrKindConflict
	default:
		kind = ErrKindOperational
	}

	return &ClientError{
		Kind:       kind,
		Target:     c.target,
		StatusCode: status,
		ServerCode: doc.Code,
		Message:    msg,
		Remedy:     remedy,
	}
}

func (c *Client) doGet(ctx context.Context, path string, timeout time.Duration, outResp any) error {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return err
	}
	return c.doOnce(ctx, http.MethodGet, path, timeout, nil, outResp, false)
}

func (c *Client) doPost(ctx context.Context, path string, timeout time.Duration, reqBody, outResp any) error {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return err
	}
	return c.doOnce(ctx, http.MethodPost, path, timeout, reqBody, outResp, false)
}

func (c *Client) doIdempotentPost(ctx context.Context, path, opID, scope string, timeout time.Duration, reqBody, outResp any) error {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return err
	}
	err := c.doOnce(ctx, http.MethodPost, path, timeout, reqBody, outResp, false)
	if err == nil {
		return nil
	}
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindTimeout || opID == "" {
		return err
	}

	// Reconcile receipt via GET /api/grid/ops/{opId} before deciding whether to retry.
	recDeadline := time.Now().Add(reconcileWindow)
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(recDeadline) {
		recDeadline = parentDeadline
	}

	for {
		lookup, lerr := c.LookupOp(ctx, opID, scope)
		if lerr == nil {
			opSt, perr := gridstore.ParseOpLookupStatus(lookup.Status)
			if perr == nil {
				//exhaustive:enforce
				switch opSt {
				case gridstore.OpStatusCommitted:
					if err := c.decodeCommittedOpReceipt(opID, lookup.Result, outResp); err != nil {
						return err
					}
					return nil
				case gridstore.OpStatusUnknown:
					// First call never reached/reserved on server — safe to retry once with same op_id.
					return c.doOnce(ctx, http.MethodPost, path, timeout, reqBody, outResp, false)
				case gridstore.OpStatusInFlight:
					// Still executing on server — wait and poll, NEVER launch a second worker.
				}
			}
		}
		if !time.Now().Before(recDeadline) {
			return &ClientError{
				Kind:    ErrKindAmbiguousTimeout,
				Target:  c.target,
				Message: fmt.Sprintf("operation %s timed out and remained in-flight during reconciliation", opID),
				Remedy:  fmt.Sprintf("inspect operation receipt with 'GET %s/api/grid/ops/%s' before retrying", c.target.Origin, opID),
				Cause:   err,
			}
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(reconcilePollInterval):
		}
	}
}

func (c *Client) decodeCommittedOpReceipt(opID string, raw json.RawMessage, outResp any) error {
	if outResp == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("empty receipt for committed op %s", opID),
		}
	}

	failDecode := func(err error) error {
		return &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("decode reconciled op %s receipt: %v", opID, err),
			Cause:   err,
		}
	}

	switch dst := outResp.(type) {
	case *HostMutationResponse:
		var wrapped HostMutationResponse
		if err := json.Unmarshal(trimmed, &wrapped); err == nil &&
			(wrapped.Host.SchemaVersion != 0 || wrapped.Host.Rev != 0 || wrapped.Host.Workspaces != nil || wrapped.Host.WorkspaceOrder != nil) {
			wrapped.IdempotentReplay = true
			*dst = wrapped
			return nil
		}
		var host gridstore.HostDoc
		if err := json.Unmarshal(trimmed, &host); err != nil {
			return failDecode(err)
		}
		if host.SchemaVersion == 0 && host.Rev == 0 && host.Workspaces == nil && host.WorkspaceOrder == nil {
			return failDecode(errors.New("committed receipt missing host payload"))
		}
		*dst = HostMutationResponse{Host: host, IdempotentReplay: true}
		return nil

	case *WorkspaceMutationResponse:
		var wrapped WorkspaceMutationResponse
		if err := json.Unmarshal(trimmed, &wrapped); err == nil && wrapped.Workspace.ID != "" {
			wrapped.IdempotentReplay = true
			*dst = wrapped
			return nil
		}
		var two struct {
			Src gridstore.WorkspaceDoc `json:"src"`
			Dst gridstore.WorkspaceDoc `json:"dst"`
		}
		if err := json.Unmarshal(trimmed, &two); err == nil && (two.Src.ID != "" || two.Dst.ID != "") {
			ws := two.Src
			if ws.ID == "" {
				ws = two.Dst
			}
			*dst = WorkspaceMutationResponse{Workspace: ws, IdempotentReplay: true}
			return nil
		}
		var ws gridstore.WorkspaceDoc
		if err := json.Unmarshal(trimmed, &ws); err != nil {
			return failDecode(err)
		}
		if ws.ID == "" {
			return failDecode(errors.New("committed receipt missing workspace payload"))
		}
		*dst = WorkspaceMutationResponse{Workspace: ws, IdempotentReplay: true}
		return nil

	case *WorkspaceCreateResponse:
		if err := json.Unmarshal(trimmed, dst); err != nil {
			return failDecode(err)
		}
		if dst.Workspace.ID == "" {
			return failDecode(errors.New("committed receipt missing created workspace payload"))
		}
		dst.IdempotentReplay = true
		return nil

	case *TabCreateResponse:
		if err := json.Unmarshal(trimmed, dst); err != nil {
			return failDecode(err)
		}
		if dst.Tab.ID == "" || dst.Workspace.ID == "" {
			return failDecode(errors.New("committed receipt missing created tab payload"))
		}
		dst.IdempotentReplay = true
		return nil

	case *SurfaceAddResponse:
		if err := json.Unmarshal(trimmed, dst); err != nil {
			return failDecode(err)
		}
		if dst.Surface.ID == "" || dst.Workspace.ID == "" {
			return failDecode(errors.New("committed receipt missing added surface payload"))
		}
		dst.IdempotentReplay = true
		return nil

	case *RiffResponse:
		if err := json.Unmarshal(trimmed, dst); err != nil {
			return failDecode(err)
		}
		if len(dst.Results) == 0 && dst.OpID == "" {
			return failDecode(errors.New("committed receipt missing riff payload"))
		}
		dst.IdempotentReplay = true
		return nil

	default:
		if err := json.Unmarshal(trimmed, outResp); err != nil {
			return failDecode(err)
		}
		return nil
	}
}

// OpLookupResponse is the response returned by GET /api/grid/ops/{opId}.
type OpLookupResponse struct {
	OpID             string          `json:"op_id"`
	Scope            string          `json:"scope,omitempty"`
	Status           string          `json:"status"`
	Rev              int64           `json:"rev,omitempty"`
	Result           json.RawMessage `json:"result,omitempty"`
	IdempotentReplay bool            `json:"idempotent_replay,omitempty"`
}

// LookupOp queries GET /api/grid/ops/{opId}.
func (c *Client) LookupOp(ctx context.Context, opID, scope string) (OpLookupResponse, error) {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return OpLookupResponse{}, err
	}
	p := "/api/grid/ops/" + url.PathEscape(opID)
	if scope != "" {
		p += "?scope=" + url.QueryEscape(scope)
	}
	var out OpLookupResponse
	if err := c.doOnce(ctx, http.MethodGet, p, DeadlineRead, nil, &out, false); err != nil {
		return OpLookupResponse{}, err
	}
	return out, nil
}

// --- Host, Workspace, Tab, Surface, Layout, Closed, Resolve, Import ---

func (c *Client) GetHost(ctx context.Context) (gridstore.ReconciledHost, error) {
	var out gridstore.ReconciledHost
	err := c.doGet(ctx, "/api/grid/host", DeadlineRead, &out)
	return out, err
}

type WorkspaceCreateResponse struct {
	Host             gridstore.HostDoc      `json:"host"`
	Workspace        gridstore.WorkspaceDoc `json:"workspace"`
	IdempotentReplay bool                   `json:"idempotent_replay"`
}

func (c *Client) CreateWorkspace(ctx context.Context, req gridstore.CreateWorkspaceReq) (WorkspaceCreateResponse, error) {
	var out WorkspaceCreateResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces", req.OpID, "host", DeadlineMutate, req, &out)
	return out, err
}

type HostMutationResponse struct {
	Host             gridstore.HostDoc `json:"host"`
	IdempotentReplay bool              `json:"idempotent_replay"`
}

func (c *Client) ReorderWorkspaces(ctx context.Context, req gridstore.ReorderWorkspacesReq) (HostMutationResponse, error) {
	var out HostMutationResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/order", req.OpID, "host", DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) GetWorkspace(ctx context.Context, wsIDOrSlug string) (gridstore.ReconciledWorkspace, error) {
	var out gridstore.ReconciledWorkspace
	err := c.doGet(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug), DeadlineRead, &out)
	return out, err
}

type WorkspaceMutationResponse struct {
	Workspace        gridstore.WorkspaceDoc `json:"workspace"`
	IdempotentReplay bool                   `json:"idempotent_replay"`
}

func (c *Client) UpdateWorkspace(ctx context.Context, wsIDOrSlug string, req gridstore.UpdateWorkspaceReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/update", req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) DeleteWorkspace(ctx context.Context, wsIDOrSlug string, req gridstore.DeleteWorkspaceReq) (HostMutationResponse, error) {
	var out HostMutationResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/delete", req.OpID, "host", DeadlineMutate, req, &out)
	return out, err
}

type TabCreateResponse struct {
	Workspace        gridstore.WorkspaceDoc `json:"workspace"`
	Tab              gridstore.Tab          `json:"tab"`
	IdempotentReplay bool                   `json:"idempotent_replay"`
}

func (c *Client) CreateTab(ctx context.Context, wsIDOrSlug string, req gridstore.CreateTabReq) (TabCreateResponse, error) {
	var out TabCreateResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/tabs", req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) ReorderTabs(ctx context.Context, wsIDOrSlug string, req gridstore.ReorderTabsReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/tabs/order", req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) UpdateTab(ctx context.Context, wsIDOrSlug, tabID string, req gridstore.UpdateTabReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	p := "/api/grid/workspaces/" + url.PathEscape(wsIDOrSlug) + "/tabs/" + url.PathEscape(tabID) + "/update"
	err := c.doIdempotentPost(ctx, p, req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) CloseTab(ctx context.Context, wsIDOrSlug, tabID string, req gridstore.CloseReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	p := "/api/grid/workspaces/" + url.PathEscape(wsIDOrSlug) + "/tabs/" + url.PathEscape(tabID) + "/close"
	err := c.doIdempotentPost(ctx, p, req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

type SurfaceAddResponse struct {
	Workspace        gridstore.WorkspaceDoc `json:"workspace"`
	Surface          gridstore.Surface      `json:"surface"`
	IdempotentReplay bool                   `json:"idempotent_replay"`
}

func (c *Client) AddSurface(ctx context.Context, wsIDOrSlug string, req gridstore.AddSurfaceReq) (SurfaceAddResponse, error) {
	var out SurfaceAddResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/surfaces/add", req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) MoveSurface(ctx context.Context, wsIDOrSlug string, req gridstore.MoveSurfaceReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/surfaces/move", req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) UpdateSurface(ctx context.Context, wsIDOrSlug, surfaceID string, req gridstore.UpdateSurfaceReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	p := "/api/grid/workspaces/" + url.PathEscape(wsIDOrSlug) + "/surfaces/" + url.PathEscape(surfaceID) + "/update"
	err := c.doIdempotentPost(ctx, p, req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) CloseSurface(ctx context.Context, wsIDOrSlug, surfaceID string, req gridstore.CloseReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	p := "/api/grid/workspaces/" + url.PathEscape(wsIDOrSlug) + "/surfaces/" + url.PathEscape(surfaceID) + "/close"
	err := c.doIdempotentPost(ctx, p, req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) UpdateLayout(ctx context.Context, wsIDOrSlug string, req gridstore.UpdateLayoutReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	err := c.doIdempotentPost(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/layout", req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) ListClosed(ctx context.Context, wsIDOrSlug string) ([]gridstore.ClosedEntry, error) {
	var out struct {
		Entries []gridstore.ClosedEntry `json:"entries"`
	}
	err := c.doGet(ctx, "/api/grid/workspaces/"+url.PathEscape(wsIDOrSlug)+"/closed", DeadlineRead, &out)
	return out.Entries, err
}

func (c *Client) ReopenClosed(ctx context.Context, wsIDOrSlug, closedID string, req gridstore.ReopenClosedReq) (WorkspaceMutationResponse, error) {
	var out WorkspaceMutationResponse
	p := "/api/grid/workspaces/" + url.PathEscape(wsIDOrSlug) + "/closed/" + url.PathEscape(closedID) + "/reopen"
	err := c.doIdempotentPost(ctx, p, req.OpID, wsIDOrSlug, DeadlineMutate, req, &out)
	return out, err
}

type ResolveResponse struct {
	gridstore.ResolvedTarget
	TerminalID     uint64                      `json:"terminal_id,omitempty"`
	Incarnation    uint64                      `json:"incarnation,omitempty"`
	TerminalState  gridstore.TerminalLiveState `json:"terminal_state,omitempty"`
	OwnerConnected bool                        `json:"owner_connected,omitempty"`
	OwnerClientID  string                      `json:"owner_client_id,omitempty"`
	ViewerCount    int                         `json:"viewer_count,omitempty"`
	Viewers        []gridstore.ViewerSummary   `json:"viewers,omitempty"`
}

func (c *Client) Resolve(ctx context.Context, ref, workspace, tab, fragment string, expectedIncarnation uint64) (ResolveResponse, error) {
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	if workspace != "" {
		q.Set("workspace", workspace)
	}
	if tab != "" {
		q.Set("tab", tab)
	}
	if fragment != "" {
		q.Set("fragment", fragment)
	}
	if expectedIncarnation > 0 {
		q.Set("expected_incarnation", strconv.FormatUint(expectedIncarnation, 10))
	}
	var out ResolveResponse
	err := c.doGet(ctx, "/api/grid/resolve?"+q.Encode(), DeadlineRead, &out)
	return out, err
}

type ImportTmuxRequest struct {
	Server string `json:"server"`
	Slug   string `json:"slug,omitempty"`
	Name   string `json:"name,omitempty"`
}

type ImportTmuxResponse struct {
	Workspace gridstore.WorkspaceDoc `json:"workspace"`
	Host      gridstore.HostDoc      `json:"host"`
}

func (c *Client) ImportTmux(ctx context.Context, req ImportTmuxRequest) (ImportTmuxResponse, error) {
	var out ImportTmuxResponse
	err := c.doPost(ctx, "/api/grid/import-tmux", DeadlineImport, req, &out)
	return out, err
}

// --- Terminals ---

type TerminalInfo struct {
	MuxID              string                      `json:"mux_id"`
	TerminalID         uint64                      `json:"terminal_id"`
	Incarnation        uint64                      `json:"incarnation"`
	State              gridstore.TerminalLiveState `json:"state"`
	Title              string                      `json:"title,omitempty"`
	Cwd                string                      `json:"cwd,omitempty"`
	Command            string                      `json:"command,omitempty"`
	Argv               []string                    `json:"argv,omitempty"`
	WorkspaceID        string                      `json:"workspace_id,omitempty"`
	WorkspaceSlug      string                      `json:"workspace_slug,omitempty"`
	TabID              string                      `json:"tab_id,omitempty"`
	SurfaceID          string                      `json:"surface_id,omitempty"`
	ResourceID         string                      `json:"resource_id,omitempty"`
	AgentState         *string                     `json:"agent_state,omitempty"`
	AgentStateDuration *string                     `json:"agent_state_duration,omitempty"`
	OwnerConnected     bool                        `json:"owner_connected"`
	OwnerClientID      string                      `json:"owner_client_id,omitempty"`
	ViewerCount        int                         `json:"viewer_count"`
	Viewers            []gridstore.ViewerSummary   `json:"viewers,omitempty"`
}

func (c *Client) ListTerminals(ctx context.Context, muxID, workspace string) ([]TerminalInfo, error) {
	q := url.Values{}
	if muxID != "" {
		q.Set("mux_id", muxID)
	}
	if workspace != "" {
		q.Set("workspace", workspace)
	}
	p := "/api/grid/terminals"
	if enc := q.Encode(); enc != "" {
		p += "?" + enc
	}
	var out struct {
		Terminals []TerminalInfo `json:"terminals"`
	}
	err := c.doGet(ctx, p, DeadlineRead, &out)
	return out.Terminals, err
}

type CaptureRequest struct {
	Target              string `json:"target,omitempty"`
	MuxID               string `json:"mux_id,omitempty"`
	TerminalID          uint64 `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64 `json:"expected_incarnation,omitempty"`
	Lines               int    `json:"lines,omitempty"`
	Classify            bool   `json:"classify,omitempty"`
}

type CaptureQuestions struct {
	Indicator   string  `json:"indicator"`
	Reason      *string `json:"reason"`
	Snippet     string  `json:"snippet,omitempty"`
	Input       string  `json:"input,omitempty"`
	Highlighted int     `json:"highlighted,omitempty"`
}

type CaptureResponse struct {
	MuxID              string                    `json:"mux_id"`
	TerminalID         uint64                    `json:"terminal_id"`
	Incarnation        uint64                    `json:"incarnation"`
	Pane               string                    `json:"pane"`
	Lines              int                       `json:"lines"`
	Content            string                    `json:"content"`
	CWD                string                    `json:"cwd,omitempty"`
	AgentState         *string                   `json:"agent_state,omitempty"`
	AgentStateDuration *string                   `json:"agent_state_duration,omitempty"`
	Questions          *CaptureQuestions         `json:"questions,omitempty"`
	OwnerConnected     bool                      `json:"owner_connected"`
	OwnerClientID      string                    `json:"owner_client_id,omitempty"`
	ViewerCount        int                       `json:"viewer_count"`
	Viewers            []gridstore.ViewerSummary `json:"viewers,omitempty"`
}

// ToPromptScan converts Questions into promptscan.Result for CLI rendering.
func (q *CaptureQuestions) ToPromptScan() promptscan.Result {
	if q == nil {
		return promptscan.Result{}
	}
	res := promptscan.Result{
		Indicator:   q.Indicator,
		Snippet:     q.Snippet,
		Input:       q.Input,
		Highlighted: q.Highlighted,
	}
	if q.Reason != nil {
		res.Reason = *q.Reason
	}
	return res
}

func (c *Client) CaptureTerminal(ctx context.Context, req CaptureRequest) (CaptureResponse, error) {
	var out CaptureResponse
	err := c.doPost(ctx, "/api/grid/terminals/capture", DeadlineTerminal, req, &out)
	return out, err
}

type SendRequest struct {
	Target              string   `json:"target,omitempty"`
	MuxID               string   `json:"mux_id,omitempty"`
	TerminalID          uint64   `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64   `json:"expected_incarnation,omitempty"`
	Text                string   `json:"text,omitempty"`
	Keys                []string `json:"keys,omitempty"`
	Raw                 bool     `json:"raw,omitempty"`
	NoEnter             bool     `json:"no_enter,omitempty"`
	Answer              bool     `json:"answer,omitempty"`
	Force               bool     `json:"force,omitempty"`
}

type SendResponse struct {
	Report      string `json:"report"`
	Target      string `json:"target"`
	MuxID       string `json:"mux_id"`
	TerminalID  uint64 `json:"terminal_id"`
	Incarnation uint64 `json:"incarnation"`
	Enter       bool   `json:"enter"`
}

// SendTerminal delivers terminal input via POST /api/grid/terminals/send.
// NEVER retried or replayed on ambiguous timeout.
func (c *Client) SendTerminal(ctx context.Context, req SendRequest) (SendResponse, error) {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return SendResponse{}, err
	}
	var out SendResponse
	err := c.doOnce(ctx, http.MethodPost, "/api/grid/terminals/send", DeadlineTerminal, req, &out, true)
	return out, err
}

type AwaitRequest struct {
	Target              string `json:"target,omitempty"`
	MuxID               string `json:"mux_id,omitempty"`
	TerminalID          uint64 `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64 `json:"expected_incarnation,omitempty"`
	Until               string `json:"until,omitempty"`
	AfterActive         bool   `json:"after_active,omitempty"`
	File                string `json:"file,omitempty"`
	Timeout             int    `json:"timeout,omitempty"`
}

type AwaitResponse struct {
	Report      string `json:"report"`
	Target      string `json:"target"`
	MuxID       string `json:"mux_id"`
	TerminalID  uint64 `json:"terminal_id"`
	Incarnation uint64 `json:"incarnation"`
	ElapsedMs   int64  `json:"elapsed_ms"`
}

func (c *Client) AwaitTerminal(ctx context.Context, req AwaitRequest) (AwaitResponse, error) {
	deadline := DeadlineTerminal
	if req.Timeout > 0 {
		d := time.Duration(req.Timeout)*time.Second + 10*time.Second
		if d > deadline {
			deadline = d
		}
		if deadline > DeadlineAwaitCap {
			deadline = DeadlineAwaitCap
		}
	}
	var out AwaitResponse
	err := c.doPost(ctx, "/api/grid/terminals/await", deadline, req, &out)
	return out, err
}

type KillRequest struct {
	Target              string `json:"target,omitempty"`
	MuxID               string `json:"mux_id,omitempty"`
	TerminalID          uint64 `json:"terminal_id,omitempty"`
	ExpectedIncarnation uint64 `json:"expected_incarnation,omitempty"`
	Force               bool   `json:"force,omitempty"`
}

type KillResponse struct {
	Report      string `json:"report"`
	Target      string `json:"target"`
	MuxID       string `json:"mux_id"`
	TerminalID  uint64 `json:"terminal_id"`
	Incarnation uint64 `json:"incarnation"`
}

func (c *Client) KillTerminal(ctx context.Context, req KillRequest) (KillResponse, error) {
	var out KillResponse
	err := c.doPost(ctx, "/api/grid/terminals/kill", DeadlineTerminal, req, &out)
	return out, err
}

// --- Riff ---

type RiffRequest struct {
	OpID               string          `json:"op_id,omitempty"`
	Workspace          string          `json:"workspace,omitempty"`
	Group              string          `json:"group,omitempty"`
	RepoRoot           string          `json:"repo_root,omitempty"`
	Where              string          `json:"where,omitempty"`
	ExistingWorktree   string          `json:"existing_worktree,omitempty"`
	WorktreeName       string          `json:"worktree_name,omitempty"`
	WorktreeBase       string          `json:"worktree_base,omitempty"`
	WorktreeBranch     string          `json:"worktree_branch,omitempty"`
	CheckoutBranch     string          `json:"checkout_branch,omitempty"`
	WorktreeFetch      bool            `json:"worktree_fetch,omitempty"`
	WorktreeNoUpstream bool            `json:"worktree_no_upstream,omitempty"`
	TabTitle           string          `json:"tab_title,omitempty"`
	Task               string          `json:"task,omitempty"`
	PlanIssue          string          `json:"plan_issue,omitempty"`
	Owner              string          `json:"owner,omitempty"`
	Marker             string          `json:"marker,omitempty"`
	Note               string          `json:"note,omitempty"`
	AgentPreset        string          `json:"agent_preset,omitempty"`
	Approval           string          `json:"approval,omitempty"`
	Layout             string          `json:"layout,omitempty"`
	LayoutExplicit     bool            `json:"layout_explicit,omitempty"`
	Count              int             `json:"count,omitempty"`
	RiffPreset         string          `json:"riff_preset,omitempty"`
	RemainingArgs      []string        `json:"remaining_args,omitempty"`
	Panes              []riff.PaneSpec `json:"panes,omitempty"`
	WtArgs             []string        `json:"wt_args,omitempty"`
}

type RiffResponse struct {
	OpID             string            `json:"op_id,omitempty"`
	Results          []riff.GridResult `json:"results"`
	IdempotentReplay bool              `json:"idempotent_replay"`
}

// Riff executes POST /api/grid/riff with op_id singleflight + GET /api/grid/ops/{opId}
// reconciliation on ambiguous timeouts.
func (c *Client) Riff(ctx context.Context, req RiffRequest) (RiffResponse, error) {
	if req.OpID == "" {
		req.OpID = gridstore.NewOpID()
	}
	var out RiffResponse
	err := c.doIdempotentPost(ctx, "/api/grid/riff", req.OpID, req.Workspace, DeadlineRiff, req, &out)
	return out, err
}
