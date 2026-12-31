package gridclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"grid/internal/gridv2"
)

// PlanBindingsError carries a structured API v2 gridv2.APIError alongside its
// classified *ClientError so callers can inspect both CLI error kind and rich
// v2 fields (current_rev, tab_id, retired, plan_key, host_id, target_host_id).
type PlanBindingsError struct {
	ClientErr *ClientError
	API       gridv2.APIError
}

func (e *PlanBindingsError) Error() string {
	if e.ClientErr != nil {
		return e.ClientErr.Error()
	}
	return e.API.Error
}

func (e *PlanBindingsError) Unwrap() error {
	if e.ClientErr == nil {
		return nil
	}
	return e.ClientErr
}

// ListHostPlanBindings calls GET /api/grid/plan-bindings with API v2 headers.
func (c *Client) ListHostPlanBindings(ctx context.Context) (gridv2.ListPlanBindingsResp, error) {
	var out gridv2.ListPlanBindingsResp
	if err := c.doPlanBindingsV2(ctx, http.MethodGet, gridv2.PathPlanBindings, DeadlineRead, nil, &out); err != nil {
		return gridv2.ListPlanBindingsResp{}, err
	}
	return out, nil
}

func ensurePlanBindingOpID(opID string) (string, error) {
	if opID != "" {
		return opID, nil
	}
	id, err := gridv2.NewOpID()
	if err != nil {
		return "", fmt.Errorf("generate op_id: %w", err)
	}
	return id, nil
}

// BindHostPlan calls POST /api/grid/plan-bindings/bind to bind a qualified
// plan_key (<org_slug>:<project_slug>) to this host with optional
// operator_tab_id and operator_root.
func (c *Client) BindHostPlan(ctx context.Context, req gridv2.BindPlanReq) (gridv2.PlanBindingMutationResp, error) {
	opID, err := ensurePlanBindingOpID(req.OpID)
	if err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	req.OpID = opID
	var out gridv2.PlanBindingMutationResp
	if err := c.doPlanBindingsV2(ctx, http.MethodPost, gridv2.PathPlanBindingsBind, DeadlineMutate, req, &out); err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	return out, nil
}

// UnbindHostPlan calls POST /api/grid/plan-bindings/unbind to remove one
// qualified plan_key binding and its plan-scoped issue links from this host.
func (c *Client) UnbindHostPlan(ctx context.Context, req gridv2.UnbindPlanReq) (gridv2.UnbindPlanResp, error) {
	opID, err := ensurePlanBindingOpID(req.OpID)
	if err != nil {
		return gridv2.UnbindPlanResp{}, err
	}
	req.OpID = opID
	var out gridv2.UnbindPlanResp
	if err := c.doPlanBindingsV2(ctx, http.MethodPost, gridv2.PathPlanBindingsUnbind, DeadlineMutate, req, &out); err != nil {
		return gridv2.UnbindPlanResp{}, err
	}
	return out, nil
}

// SetHostPlanOperator calls POST /api/grid/plan-bindings/operator to assign an
// opaque Tab ID (or clear with "") as Operator Tab for a bound plan_key.
func (c *Client) SetHostPlanOperator(ctx context.Context, req gridv2.SetPlanOperatorReq) (gridv2.PlanBindingMutationResp, error) {
	opID, err := ensurePlanBindingOpID(req.OpID)
	if err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	req.OpID = opID
	var out gridv2.PlanBindingMutationResp
	if err := c.doPlanBindingsV2(ctx, http.MethodPost, gridv2.PathPlanBindingsOperator, DeadlineMutate, req, &out); err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	return out, nil
}

// ClearHostPlanOperator clears the Operator Tab assignment (operator_tab_id="")
// for a bound plan_key while keeping the plan bound on this host.
func (c *Client) ClearHostPlanOperator(ctx context.Context, expectedRev int64, opID, planKey string) (gridv2.PlanBindingMutationResp, error) {
	return c.SetHostPlanOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   expectedRev,
		OpID:          opID,
		PlanKey:       planKey,
		OperatorTabID: "",
	})
}

func (c *Client) doPlanBindingsV2(ctx context.Context, method, path string, timeout time.Duration, reqBody, outResp any) error {
	if c.target.Origin == "" {
		return &ClientError{
			Kind:    ErrKindUsage,
			Target:  c.target,
			Message: "host target has no origin URL",
			Remedy:  "pass a valid --host or check 'grid hosts default'",
		}
	}

	opCtx, cancel := context.WithTimeout(ctx, c.effectiveDeadline(timeout))
	defer cancel()

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return &ClientError{
				Kind:    ErrKindUsage,
				Target:  c.target,
				Message: fmt.Sprintf("marshal request: %v", err),
				Cause:   err,
			}
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(opCtx, method, c.target.Origin+path, bodyReader)
	if err != nil {
		return &ClientError{
			Kind:    ErrKindUsage,
			Target:  c.target,
			Message: err.Error(),
			Cause:   err,
		}
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(gridv2.HeaderAPIVersion, strconv.Itoa(gridv2.APIVersionCurrent))
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return c.classifyTransportErr(err, opCtx, ctx, false)
	}
	defer resp.Body.Close()

	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if rerr != nil {
		return c.classifyTransportErr(rerr, opCtx, ctx, false)
	}
	if len(raw) > maxResponseBytes {
		return &ClientError{
			Kind:    ErrKindOperational,
			Target:  c.target,
			Message: fmt.Sprintf("response from %s exceeded %d bytes", path, maxResponseBytes),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.classifyPlanBindingsV2Error(resp.StatusCode, raw)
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

func (c *Client) classifyPlanBindingsV2Error(status int, raw []byte) error {
	var apiErr gridv2.APIError
	_ = json.Unmarshal(raw, &apiErr)

	msg := strings.TrimSpace(apiErr.Error)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d from %s", status, c.target.DisplayHost())
	}

	var kind ErrorKind
	var remedy string
	switch apiErr.Code {
	case gridv2.ErrCodeUnauthorized:
		kind = ErrKindUnauthorized
		remedy = fmt.Sprintf("set matching %s in the environment or verify host access on %s", EnvAPIToken, c.target.DisplayHost())
	case gridv2.ErrCodeIncompatibleAPIVersion, gridv2.ErrCodeIncompatibleSchemaVersion:
		kind = ErrKindIncompatible
		remedy = fmt.Sprintf("upgrade or align client and server versions on %s", c.target.DisplayHost())
	case gridv2.ErrCodeNotFound:
		kind = ErrKindNotFound
	case gridv2.ErrCodeRevConflict, gridv2.ErrCodeIdempotencyConflict, gridv2.ErrCodePlanAlreadyBound:
		kind = ErrKindConflict
	case gridv2.ErrCodeInvalidRequest, gridv2.ErrCodeInvalidAPIVersion, gridv2.ErrCodeForeignTab, gridv2.ErrCodeCrossHostMoveForbidden:
		kind = ErrKindValidation
	default:
		switch {
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			kind = ErrKindUnauthorized
		case status == http.StatusUpgradeRequired:
			kind = ErrKindIncompatible
		case status == http.StatusNotFound:
			kind = ErrKindNotFound
		case status == http.StatusConflict:
			kind = ErrKindConflict
		case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
			kind = ErrKindValidation
		default:
			kind = ErrKindOperational
		}
	}

	return &PlanBindingsError{
		ClientErr: &ClientError{
			Kind:       kind,
			Target:     c.target,
			StatusCode: status,
			ServerCode: string(apiErr.Code),
			Message:    msg,
			Remedy:     remedy,
		},
		API: apiErr,
	}
}
