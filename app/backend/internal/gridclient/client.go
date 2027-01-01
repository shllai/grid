package gridclient

import (
	"bytes"
	"context"
	"crypto/tls"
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

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/promptscan"
	"grid/internal/riff"
	"grid/internal/tailnet"
)

const (
	// EnvAPIToken is the environment variable carrying an optional bearer token
	// for authenticated remote targets (never persisted in hosts.yaml).
	EnvAPIToken = "GRID_API_TOKEN"

	// HeaderAPIVersion is the HTTP header carrying the negotiated Grid API version.
	HeaderAPIVersion = gridv2.HeaderAPIVersion

	// DefaultClientAPIMin / DefaultClientAPIMax bound the API versions this client supports (API v2 clean break).
	DefaultClientAPIMin = gridv2.APIVersionMin
	DefaultClientAPIMax = gridv2.APIVersionMax

	DeadlineRead         = 10 * time.Second
	DeadlineMutate       = 15 * time.Second
	DeadlineBatchRespawn = 60 * time.Second
	DeadlineTerminal     = 15 * time.Second
	DeadlineRiff         = 90 * time.Second
	DeadlineAwaitCap     = 320 * time.Second
	DeadlinePlanRead     = 30 * time.Second
	DeadlinePlanWrite    = 75 * time.Second
	DeadlinePlanTick     = 300 * time.Second
	DeadlineAutopilot    = 120 * time.Second
	DeadlineCronTick     = 60 * time.Second

	maxResponseBytes      = 4 * 1024 * 1024
	reconcilePollInterval = 100 * time.Millisecond
	reconcileWindow       = 10 * time.Second
)

// Options configures a Grid Host API v2 Client.
type Options struct {
	Target             Target
	HTTPClient         *http.Client
	TransportClient    *tailnet.TransportClient
	TLSClientConfig    *tls.Config
	ExtraTailnetSuffix string
	APIToken           string
	ClientAPIMin       int
	ClientAPIMax       int
	RequestTimeout     time.Duration // optional test override for request timeout
	ReconcileWindow    time.Duration // optional override for receipt reconciliation window
}

// Client communicates with a local or remote gridd/grid serve HTTP API v2.
type Client struct {
	target          Target
	httpClient      *http.Client
	apiToken        string
	apiMin          int
	apiMax          int
	requestTimeout  time.Duration
	reconcileWindow time.Duration

	negMu             sync.Mutex
	negotiated        bool
	negotiatedVersion int
	health            hosts.HealthInfo
}

// New constructs a Client for target.
func New(opts Options) *Client {
	hc := opts.HTTPClient
	if hc == nil {
		hc = NewTransportHTTPClient(opts.TransportClient, nil, opts.TLSClientConfig, opts.ExtraTailnetSuffix)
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
		target:          opts.Target,
		httpClient:      hc,
		apiToken:        token,
		apiMin:          apiMin,
		apiMax:          apiMax,
		requestTimeout:  opts.RequestTimeout,
		reconcileWindow: opts.ReconcileWindow,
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

func (c *Client) effectiveReconcileWindow() time.Duration {
	if c.reconcileWindow > 0 {
		return c.reconcileWindow
	}
	return reconcileWindow
}

// EnsureCompatible probes GET /api/health and negotiates API v2 compatibility
// before any request. Incompatible servers fail closed.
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

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, c.target.Origin+gridv2.PathHealth, nil)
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
	ver, verr := hosts.NegotiateAPIVersion(c.apiMin, c.apiMax, srvAPI)
	if verr != nil {
		return hosts.HealthInfo{}, &ClientError{
			Kind:       ErrKindIncompatible,
			StatusCode: http.StatusUpgradeRequired,
			ServerCode: string(gridv2.ErrCodeIncompatibleAPIVersion),
			Target:     c.target,
			Message:    verr.Error(),
			Remedy:     "upgrade the CLI or target host gridd so their API v2 versions match",
			Cause:      verr,
		}
	}

	if c.target.HostID != "" {
		actualID, idErr := info.VerifiedHostID()
		if idErr != nil {
			return hosts.HealthInfo{}, &ClientError{
				Kind:    ErrKindIdentityMismatch,
				Target:  c.target,
				Message: fmt.Sprintf("host %s did not report expected host_id %s", c.target.Origin, c.target.HostID),
				Remedy:  "verify the server identity with 'grid hosts check' before sending work",
				Cause:   idErr,
			}
		}
		if actualID != c.target.HostID {
			mismatchErr := &hosts.IdentityMismatchError{
				URL:            c.target.Origin,
				ExpectedHostID: c.target.HostID,
				ActualHostID:   actualID,
			}
			return hosts.HealthInfo{}, &ClientError{
				Kind:    ErrKindIdentityMismatch,
				Target:  c.target,
				Message: mismatchErr.Error(),
				Remedy:  fmt.Sprintf("confirm replacement with 'grid hosts replace-identity %s --confirm %s' or check the address before retrying", c.target.Origin, actualID),
				Cause:   mismatchErr,
			}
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
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request JSON: %w", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.target.Origin+path, rdr)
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

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return &ClientError{
			Kind:       ErrKindOperational,
			StatusCode: resp.StatusCode,
			Target:     c.target,
			Message:    fmt.Sprintf("unexpected HTTP %d redirect from %s (redirects are refused)", resp.StatusCode, path),
			Remedy:     "verify the host URL points directly to gridd/grid serve with no auth redirect",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.classifyHTTPError(resp.StatusCode, raw)
	}

	if outResp != nil {
		if err := json.Unmarshal(raw, outResp); err != nil {
			return &ClientError{
				Kind:    ErrKindOperational,
				Target:  c.target,
				Message: fmt.Sprintf("decode %s response JSON: %v", path, err),
				Cause:   err,
			}
		}
	}
	return nil
}

func (c *Client) classifyTransportErr(err error, opCtx, parentCtx context.Context, neverReplay bool) *ClientError {
	if kind, code, msg, remedy, ok := FormatTransportError(err, c.target.DisplayHost(), c.target.Origin); ok {
		return &ClientError{
			Kind:       kind,
			ServerCode: code,
			Target:     c.target,
			Message:    msg,
			Remedy:     remedy,
			Cause:      err,
		}
	}
	if errors.Is(opCtx.Err(), context.DeadlineExceeded) && parentCtx.Err() == nil {
		if neverReplay {
			return &ClientError{
				Kind:    ErrKindAmbiguousTimeout,
				Target:  c.target,
				Message: fmt.Sprintf("terminal send to %s timed out with uncertain delivery (never auto-replayed)", c.target.DisplayHost()),
				Remedy:  "inspect the terminal with 'grid mux capture' before resending",
				Cause:   err,
			}
		}
		return &ClientError{
			Kind:    ErrKindTimeout,
			Target:  c.target,
			Message: fmt.Sprintf("request to %s timed out", c.target.DisplayHost()),
			Remedy:  unreachableRemedy(c.target),
			Cause:   err,
		}
	}
	if neverReplay && isAmbiguousConnectionDrop(err) {
		return &ClientError{
			Kind:    ErrKindAmbiguousTimeout,
			Target:  c.target,
			Message: fmt.Sprintf("terminal send to %s lost connection with uncertain delivery (never auto-replayed): %v", c.target.DisplayHost(), err),
			Remedy:  "inspect the terminal with 'grid mux capture' before resending",
			Cause:   err,
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		kind := ErrKindTimeout
		if neverReplay {
			kind = ErrKindAmbiguousTimeout
		}
		return &ClientError{
			Kind:    kind,
			Target:  c.target,
			Message: fmt.Sprintf("request to %s timed out: %v", c.target.DisplayHost(), err),
			Remedy:  unreachableRemedy(c.target),
			Cause:   err,
		}
	}
	return &ClientError{
		Kind:    ErrKindUnreachable,
		Target:  c.target,
		Message: fmt.Sprintf("Grid host %s unreachable: %v", c.target.DisplayHost(), err),
		Remedy:  unreachableRemedy(c.target),
		Cause:   err,
	}
}

func (c *Client) classifyHTTPError(status int, raw []byte) *ClientError {
	var envelope struct {
		Error      string `json:"error"`
		Code       string `json:"code"`
		Reason     string `json:"reason"`
		Hint       string `json:"hint"`
		ExitCode   int    `json:"exit_code"`
		CurrentRev int64  `json:"current_rev"`
		Retired    bool   `json:"retired"`
	}
	_ = json.Unmarshal(raw, &envelope)
	msg := strings.TrimSpace(envelope.Error)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d %s", status, http.StatusText(status))
	}

	ce := &ClientError{
		StatusCode: status,
		ServerCode: envelope.Code,
		Target:     c.target,
		Message:    msg,
		Remedy:     envelope.Hint,
	}

	switch status {
	case http.StatusUnauthorized:
		ce.Kind = ErrKindUnauthorized
		if ce.Remedy == "" {
			ce.Remedy = fmt.Sprintf("set %s to a valid token for %s", EnvAPIToken, c.target.DisplayHost())
		}
	case http.StatusForbidden:
		ce.Kind = ErrKindUnauthorized
		if ce.ServerCode == "" {
			ce.ServerCode = "forbidden"
		}
		if ce.Remedy == "" {
			ce.Remedy = fmt.Sprintf("access denied by peer %s — verify Tailscale owner/member access policy on that host", c.target.DisplayHost())
		}
	case http.StatusUpgradeRequired:
		ce.Kind = ErrKindIncompatible
		if ce.Remedy == "" {
			if envelope.Code == string(gridv2.ErrCodeIncompatibleSchemaVersion) {
				ce.Remedy = "run `grid doctor` on the host for state.db recovery steps"
			} else {
				ce.Remedy = "upgrade the CLI or target host gridd so their API v2 versions match"
			}
		}
	case http.StatusBadRequest:
		ce.Kind = ErrKindValidation
	case http.StatusUnprocessableEntity:
		ce.Kind = ErrKindValidation
	case http.StatusNotFound:
		ce.Kind = ErrKindNotFound
		if envelope.Retired && ce.Remedy == "" {
			ce.Remedy = "this Tab ID was closed and durably retired"
		}
	case http.StatusConflict:
		if envelope.Code == string(gridv2.ErrCodeStaleTarget) {
			ce.Kind = ErrKindStaleTarget
		} else {
			ce.Kind = ErrKindConflict
		}
		if envelope.Code == string(gridv2.ErrCodeRevConflict) && ce.Remedy == "" {
			ce.Remedy = fmt.Sprintf("workspace rev is now %d; re-read and retry", envelope.CurrentRev)
		}
	case http.StatusPreconditionFailed:
		ce.Kind = ErrKindPrecondition
	case http.StatusBadGateway:
		if envelope.Code == "subprocess" || envelope.ExitCode == 3 {
			ce.Kind = ErrKindSubprocess
		} else {
			ce.Kind = ErrKindOperational
		}
	default:
		ce.Kind = ErrKindOperational
	}
	return ce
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

func (c *Client) doIdempotentPost(ctx context.Context, path, opID string, timeout time.Duration, reqBody, outResp any) error {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return err
	}
	err := c.doOnce(ctx, http.MethodPost, path, timeout, reqBody, outResp, false)
	if err == nil {
		return nil
	}
	var ce *ClientError
	if !errors.As(err, &ce) || opID == "" {
		return err
	}
	shouldReconcile := ce.Kind == ErrKindTimeout || (ce.Kind == ErrKindUnreachable && isAmbiguousConnectionDrop(ce.Cause))
	if !shouldReconcile {
		return err
	}

	// Reconcile receipt via GET /api/grid/ops/{opId} before deciding whether to retry
	// (handles both request timeouts and mid-flight local gridd restarts that sever
	// active CONNECT tunnels and rotate tailnet-transport.json).
	recDeadline := time.Now().Add(c.effectiveReconcileWindow())
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(recDeadline) {
		recDeadline = parentDeadline
	}

	for {
		lookup, lerr := c.LookupOp(ctx, opID)
		if lerr == nil {
			//exhaustive:enforce
			switch lookup.Status {
			case gridv2.OpStatusCommitted:
				if err := c.decodeCommittedOpReceipt(opID, lookup.Result, outResp); err != nil {
					return err
				}
				return nil
			case gridv2.OpStatusUnknown:
				// First call never reached/reserved on server — safe to retry once with same op_id.
				return c.doOnce(ctx, http.MethodPost, path, timeout, reqBody, outResp, false)
			case gridv2.OpStatusInFlight:
				// Still executing on server — wait and poll, NEVER launch a second worker.
			}
		}
		if !time.Now().Before(recDeadline) {
			return &ClientError{
				Kind:    ErrKindAmbiguousTimeout,
				Target:  c.target,
				Message: fmt.Sprintf("operation %s was interrupted and could not be reconciled within %s", opID, c.effectiveReconcileWindow()),
				Remedy:  fmt.Sprintf("inspect operation receipt with 'grid grid op %s' before retrying", opID),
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
	if err := json.Unmarshal(trimmed, outResp); err != nil {
		return &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("decode reconciled op %s receipt: %v", opID, err),
			Cause:   err,
		}
	}
	switch dst := outResp.(type) {
	case *gridv2.WorkspaceMutationResp:
		dst.IdempotentReplay = true
	case *gridv2.SetHostOperatorResp:
		dst.IdempotentReplay = true
	case *gridv2.CreatePageResp:
		dst.IdempotentReplay = true
	case *gridv2.PageMutationResp:
		dst.IdempotentReplay = true
	case *gridv2.TabMutationResp:
		dst.IdempotentReplay = true
	case *gridv2.RespawnTabsBatchResp:
		dst.IdempotentReplay = true
	case *gridv2.MoveTabResp:
		dst.IdempotentReplay = true
	case *gridv2.CloseTabResp:
		dst.IdempotentReplay = true
	case *gridv2.ClosePageResp:
		dst.IdempotentReplay = true
	case *RiffResponse:
		dst.IdempotentReplay = true
	case *PlanRetryResponse:
		dst.IdempotentReplay = true
	case *PlanCloneAndRetryResponse:
		dst.IdempotentReplay = true
	}
	return nil
}

// --- Operation Lookup ---

func (c *Client) LookupOp(ctx context.Context, opID string) (gridv2.OpLookupResp, error) {
	var out gridv2.OpLookupResp
	err := c.doGet(ctx, gridv2.OpLookupPath(opID), DeadlineRead, &out)
	return out, err
}

// --- Singleton Host Workspace ---

func (c *Client) GetWorkspace(ctx context.Context) (gridv2.ReconciledWorkspace, error) {
	var out gridv2.ReconciledWorkspace
	err := c.doGet(ctx, gridv2.PathWorkspace, DeadlineRead, &out)
	return out, err
}

func (c *Client) UpdateWorkspace(ctx context.Context, req gridv2.UpdateWorkspaceReq) (gridv2.WorkspaceMutationResp, error) {
	var out gridv2.WorkspaceMutationResp
	err := c.doIdempotentPost(ctx, gridv2.PathWorkspaceUpdate, req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) Select(ctx context.Context, req gridv2.SelectReq) (gridv2.WorkspaceMutationResp, error) {
	var out gridv2.WorkspaceMutationResp
	err := c.doIdempotentPost(ctx, gridv2.PathWorkspaceSelect, req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) SetHostOperator(ctx context.Context, req gridv2.SetHostOperatorReq) (gridv2.SetHostOperatorResp, error) {
	var out gridv2.SetHostOperatorResp
	err := c.doIdempotentPost(ctx, gridv2.PathWorkspaceOperator, req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) Resolve(ctx context.Context, target string) (gridv2.ResolvedTab, error) {
	q := url.Values{}
	if strings.TrimSpace(target) != "" {
		q.Set("target", strings.TrimSpace(target))
	}
	p := gridv2.PathResolve
	if enc := q.Encode(); enc != "" {
		p += "?" + enc
	}
	var out gridv2.ResolvedTab
	err := c.doGet(ctx, p, DeadlineRead, &out)
	return out, err
}

// --- Pages ---

func (c *Client) CreatePage(ctx context.Context, req gridv2.CreatePageReq) (gridv2.CreatePageResp, error) {
	var out gridv2.CreatePageResp
	err := c.doIdempotentPost(ctx, gridv2.PathPages, req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) ReorderPages(ctx context.Context, req gridv2.ReorderPagesReq) (gridv2.WorkspaceMutationResp, error) {
	var out gridv2.WorkspaceMutationResp
	err := c.doIdempotentPost(ctx, gridv2.PathPagesOrder, req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) UpdatePage(ctx context.Context, pageID string, req gridv2.UpdatePageReq) (gridv2.PageMutationResp, error) {
	var out gridv2.PageMutationResp
	err := c.doIdempotentPost(ctx, gridv2.PageUpdatePath(pageID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) SetSplitWeights(ctx context.Context, pageID string, req gridv2.SetSplitWeightsReq) (gridv2.PageMutationResp, error) {
	var out gridv2.PageMutationResp
	err := c.doIdempotentPost(ctx, gridv2.PageLayoutWeightsPath(pageID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) ClosePage(ctx context.Context, pageID string, req gridv2.ClosePageReq) (gridv2.ClosePageResp, error) {
	var out gridv2.ClosePageResp
	err := c.doIdempotentPost(ctx, gridv2.PageClosePath(pageID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

// --- Tabs ---

func (c *Client) CreateTab(ctx context.Context, req gridv2.CreateTabReq) (gridv2.TabMutationResp, error) {
	var out gridv2.TabMutationResp
	err := c.doIdempotentPost(ctx, gridv2.PathTabs, req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) GetTab(ctx context.Context, tabID string) (gridv2.ReconciledTab, error) {
	var out gridv2.ReconciledTab
	err := c.doGet(ctx, gridv2.TabGetPath(tabID), DeadlineRead, &out)
	return out, err
}

func (c *Client) UpdateTab(ctx context.Context, tabID string, req gridv2.UpdateTabReq) (gridv2.TabMutationResp, error) {
	var out gridv2.TabMutationResp
	err := c.doIdempotentPost(ctx, gridv2.TabUpdatePath(tabID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) SplitTab(ctx context.Context, tabID string, req gridv2.SplitTabReq) (gridv2.TabMutationResp, error) {
	var out gridv2.TabMutationResp
	err := c.doIdempotentPost(ctx, gridv2.TabSplitPath(tabID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) MoveTab(ctx context.Context, tabID string, req gridv2.MoveTabReq) (gridv2.MoveTabResp, error) {
	var out gridv2.MoveTabResp
	err := c.doIdempotentPost(ctx, gridv2.TabMovePath(tabID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) CloseTab(ctx context.Context, tabID string, req gridv2.CloseTabReq) (gridv2.CloseTabResp, error) {
	var out gridv2.CloseTabResp
	err := c.doIdempotentPost(ctx, gridv2.TabClosePath(tabID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) RespawnTab(ctx context.Context, tabID string, req gridv2.RespawnTabReq) (gridv2.TabMutationResp, error) {
	var out gridv2.TabMutationResp
	err := c.doIdempotentPost(ctx, gridv2.TabRespawnPath(tabID), req.OpID, DeadlineMutate, req, &out)
	return out, err
}

func (c *Client) RespawnTabsBatch(ctx context.Context, req gridv2.RespawnTabsBatchReq) (gridv2.RespawnTabsBatchResp, error) {
	var out gridv2.RespawnTabsBatchResp
	err := c.doIdempotentPost(ctx, gridv2.PathTabsRespawnBatch, req.OpID, DeadlineBatchRespawn, req, &out)
	return out, err
}

// --- Terminals (strictly tab_<12>) ---

type CaptureRequest = gridpages.CaptureTerminalReq
type CaptureQuestions = gridpages.CaptureQuestions
type CaptureResponse = gridpages.CaptureTerminalResp
type SendRequest = gridpages.SendTerminalReq
type SendResponse = gridpages.SendTerminalResp
type AwaitRequest = gridpages.AwaitTerminalReq
type AwaitResponse = gridpages.AwaitTerminalResp
type KillRequest = gridpages.KillTerminalReq
type KillResponse = gridpages.KillTerminalResp

// CaptureQuestionsToPromptScan converts CaptureQuestions into promptscan.Result.
func CaptureQuestionsToPromptScan(q *CaptureQuestions) promptscan.Result {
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

func (c *Client) ListTerminals(ctx context.Context) ([]gridv2.ReconciledTab, error) {
	var out struct {
		Terminals []gridv2.ReconciledTab `json:"terminals"`
	}
	err := c.doGet(ctx, gridv2.PathTerminals, DeadlineRead, &out)
	return out.Terminals, err
}

func (c *Client) CaptureTerminal(ctx context.Context, req CaptureRequest) (CaptureResponse, error) {
	var out CaptureResponse
	err := c.doPost(ctx, gridv2.PathTerminalsCapture, DeadlineTerminal, req, &out)
	return out, err
}

// SendTerminal delivers terminal input via POST /api/grid/terminals/send.
// NEVER retried or replayed on ambiguous timeout.
func (c *Client) SendTerminal(ctx context.Context, req SendRequest) (SendResponse, error) {
	if _, err := c.EnsureCompatible(ctx); err != nil {
		return SendResponse{}, err
	}
	var out SendResponse
	err := c.doOnce(ctx, http.MethodPost, gridv2.PathTerminalsSend, DeadlineTerminal, req, &out, true)
	return out, err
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
	err := c.doPost(ctx, gridv2.PathTerminalsAwait, deadline, req, &out)
	return out, err
}

func (c *Client) KillTerminal(ctx context.Context, req KillRequest) (KillResponse, error) {
	var out KillResponse
	err := c.doPost(ctx, gridv2.PathTerminalsKill, DeadlineTerminal, req, &out)
	return out, err
}

// --- Riff ---

type RiffRequest struct {
	OpID               string          `json:"op_id,omitempty"`
	PageID             string          `json:"page_id,omitempty"`
	Solo               bool            `json:"solo,omitempty"`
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
	PlanKey            string          `json:"plan_key,omitempty"`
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

func (c *Client) Riff(ctx context.Context, req RiffRequest) (RiffResponse, error) {
	if req.OpID == "" {
		if id, err := gridv2.NewOpID(); err == nil {
			req.OpID = id
		}
	}
	var out RiffResponse
	err := c.doIdempotentPost(ctx, "/api/grid/riff", req.OpID, DeadlineRiff, req, &out)
	return out, err
}
