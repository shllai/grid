package planbindings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"grid/internal/gridv2"
	"grid/internal/operator"
)

// TabOwnership classifies a candidate Tab ID with respect to this host Workspace.
type TabOwnership int

const (
	// TabOwned means the Tab is currently active and owned by this host.
	TabOwned TabOwnership = iota
	// TabUnknown means no Tab with this ID exists on this host (and it is not retired or foreign).
	TabUnknown
	// TabRetired means the Tab ID was previously closed and durably retired on this host.
	TabRetired
	// TabForeign means the Tab is known to belong to another host.
	TabForeign
)

// TabOwnershipChecker verifies inside an open transaction whether tabID is an
// active Tab owned by this host, unknown, retired, or foreign.
type TabOwnershipChecker interface {
	CheckTabOwnershipTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (TabOwnership, error)
}

// TabKindChecker optionally reports the TabKind of an owned Tab inside tx so
// Operator assignment can reject non-terminal Tabs with 400 invalid_request.
type TabKindChecker interface {
	CheckTabKindTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (gridv2.TabKind, error)
}

// WorkspaceCoordinator is the narrow bridge between SHL-203's plan bindings
// service and SHL-204's schema v3 core host Workspace store.
//
// SHL-206 wires SHL-204's store into WorkspaceCoordinator at gridd startup.
// Isolated tests and standalone deployments use SQLiteHost.
type WorkspaceCoordinator interface {
	HostID(ctx context.Context) (string, error)
	ReadTx(ctx context.Context, fn func(ctx context.Context, tx gridv2.SQLTx, hostID string, rev int64) error) error
	MutateTx(
		ctx context.Context,
		expectedRev int64,
		opID string,
		opDigest string,
		fn func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) (resultJSON []byte, err error),
	) (resultJSON []byte, replay bool, err error)
	TabOwnershipChecker
}

// ServiceOption configures a Service.
type ServiceOption func(*Service)

// WithClock overrides the service clock (primarily for deterministic tests).
func WithClock(now func() time.Time) ServiceOption {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// Service coordinates multi-plan bindings and plan-scoped issue links over a
// host WorkspaceCoordinator with CAS expected_rev, idempotent op_id, and strict
// same-host Tab ownership enforcement.
type Service struct {
	coord WorkspaceCoordinator
	now   func() time.Time
}

// NewService constructs a plan bindings Service backed by coord.
func NewService(coord WorkspaceCoordinator, opts ...ServiceOption) *Service {
	s := &Service{
		coord: coord,
		now:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// HostID returns the host Workspace's public host_<12> identifier.
func (s *Service) HostID(ctx context.Context) (string, error) {
	if s == nil || s.coord == nil {
		return "", errors.New("planbindings: service not configured")
	}
	return s.coord.HostID(ctx)
}

// List returns the host's bound plans and plan-scoped issue links atomically
// along with the current host_id and Workspace rev.
func (s *Service) List(ctx context.Context) (gridv2.ListPlanBindingsResp, error) {
	if s == nil || s.coord == nil {
		return gridv2.ListPlanBindingsResp{}, errors.New("planbindings: service not configured")
	}
	var out gridv2.ListPlanBindingsResp
	err := s.coord.ReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx, hostID string, rev int64) error {
		bindings, err := ListBindingsTx(ctx, tx)
		if err != nil {
			return err
		}
		links, err := ListIssueLinksTx(ctx, tx, "")
		if err != nil {
			return err
		}
		out = gridv2.ListPlanBindingsResp{
			HostID:     hostID,
			Rev:        rev,
			Bindings:   bindings,
			IssueLinks: links,
		}
		return nil
	})
	if err != nil {
		return gridv2.ListPlanBindingsResp{}, err
	}
	return out, nil
}

// ListBoundPlanKeys enumerates all bound qualified PlanKeys on this host
// (including plans without an assigned Operator Tab).
func (s *Service) ListBoundPlanKeys(ctx context.Context) ([]operator.PlanKey, error) {
	if s == nil || s.coord == nil {
		return nil, errors.New("planbindings: service not configured")
	}
	var keys []operator.PlanKey
	err := s.coord.ReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx, _ string, _ int64) error {
		var lerr error
		keys, lerr = ListBoundPlanKeysTx(ctx, tx)
		return lerr
	})
	return keys, err
}

// GetBinding returns the PlanBinding for planKey on this host, if bound.
func (s *Service) GetBinding(ctx context.Context, planKey string) (gridv2.PlanBinding, bool, error) {
	if s == nil || s.coord == nil {
		return gridv2.PlanBinding{}, false, errors.New("planbindings: service not configured")
	}
	var (
		b  gridv2.PlanBinding
		ok bool
	)
	err := s.coord.ReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx, _ string, _ int64) error {
		var gerr error
		b, ok, gerr = GetBindingTx(ctx, tx, planKey)
		return gerr
	})
	return b, ok, err
}

// ListIssueLinks returns plan-scoped issue links for planKey (or all links
// across all bound plans when planKey == "").
func (s *Service) ListIssueLinks(ctx context.Context, planKey string) ([]gridv2.PlanIssueLink, error) {
	if s == nil || s.coord == nil {
		return nil, errors.New("planbindings: service not configured")
	}
	var links []gridv2.PlanIssueLink
	err := s.coord.ReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx, _ string, _ int64) error {
		var lerr error
		links, lerr = ListIssueLinksTx(ctx, tx, planKey)
		return lerr
	})
	return links, err
}

// Bind binds a qualified plan_key to this host with optional opaque
// operator_tab_id and operator_root under CAS expected_rev and optional op_id.
func (s *Service) Bind(ctx context.Context, req gridv2.BindPlanReq) (gridv2.PlanBindingMutationResp, error) {
	if s == nil || s.coord == nil {
		return gridv2.PlanBindingMutationResp{}, errors.New("planbindings: service not configured")
	}
	if err := validateMutationHeader(req.ExpectedRev, req.OpID); err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	pk, err := ParsePlanKey(req.PlanKey)
	if err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	if req.OperatorTabID != "" {
		if err := gridv2.ValidateTabID(req.OperatorTabID); err != nil {
			return gridv2.PlanBindingMutationResp{}, fmt.Errorf("%w: invalid operator_tab_id: %v", ErrValidation, err)
		}
	}
	opRoot := strings.TrimSpace(req.OperatorRoot)

	digest := computeDigest(struct {
		Op            string `json:"op"`
		PlanKey       string `json:"plan_key"`
		OperatorTabID string `json:"operator_tab_id"`
		OperatorRoot  string `json:"operator_root"`
	}{
		Op:            "bind",
		PlanKey:       pk.String(),
		OperatorTabID: req.OperatorTabID,
		OperatorRoot:  opRoot,
	})

	raw, replay, err := s.coord.MutateTx(ctx, req.ExpectedRev, req.OpID, digest, func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) ([]byte, error) {
		if req.OperatorTabID != "" {
			if err := s.verifyOperatorTabTx(ctx, tx, hostID, req.OperatorTabID); err != nil {
				return nil, err
			}
		}
		binding, err := BindTx(ctx, tx, s.now(), pk.String(), req.OperatorTabID, opRoot)
		if err != nil {
			return nil, err
		}
		bindings, err := ListBindingsTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		resp := gridv2.PlanBindingMutationResp{
			HostID:           hostID,
			Rev:              nextRev,
			Binding:          binding,
			Bindings:         bindings,
			IdempotentReplay: false,
		}
		return json.Marshal(resp)
	})
	if err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	var resp gridv2.PlanBindingMutationResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return gridv2.PlanBindingMutationResp{}, &StoreCorruptError{Err: fmt.Errorf("decode bind receipt: %w", err)}
	}
	resp.IdempotentReplay = replay
	return resp, nil
}

// Unbind removes one qualified plan_key binding and its plan-scoped issue links
// from this host while leaving all other bound plans and all Tabs intact.
func (s *Service) Unbind(ctx context.Context, req gridv2.UnbindPlanReq) (gridv2.UnbindPlanResp, error) {
	if s == nil || s.coord == nil {
		return gridv2.UnbindPlanResp{}, errors.New("planbindings: service not configured")
	}
	if err := validateMutationHeader(req.ExpectedRev, req.OpID); err != nil {
		return gridv2.UnbindPlanResp{}, err
	}
	pk, err := ParsePlanKey(req.PlanKey)
	if err != nil {
		return gridv2.UnbindPlanResp{}, err
	}

	digest := computeDigest(struct {
		Op      string `json:"op"`
		PlanKey string `json:"plan_key"`
	}{
		Op:      "unbind",
		PlanKey: pk.String(),
	})

	raw, replay, err := s.coord.MutateTx(ctx, req.ExpectedRev, req.OpID, digest, func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) ([]byte, error) {
		if err := UnbindTx(ctx, tx, pk.String()); err != nil {
			return nil, err
		}
		bindings, err := ListBindingsTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		resp := gridv2.UnbindPlanResp{
			HostID:           hostID,
			Rev:              nextRev,
			UnboundPlanKey:   pk.String(),
			Bindings:         bindings,
			IdempotentReplay: false,
		}
		return json.Marshal(resp)
	})
	if err != nil {
		return gridv2.UnbindPlanResp{}, err
	}
	var resp gridv2.UnbindPlanResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return gridv2.UnbindPlanResp{}, &StoreCorruptError{Err: fmt.Errorf("decode unbind receipt: %w", err)}
	}
	resp.IdempotentReplay = replay
	return resp, nil
}

// SetOperator assigns an opaque terminal Tab ID on this host as Operator Tab
// for a bound plan_key, or clears the Operator Tab when req.OperatorTabID == "".
func (s *Service) SetOperator(ctx context.Context, req gridv2.SetPlanOperatorReq) (gridv2.PlanBindingMutationResp, error) {
	if s == nil || s.coord == nil {
		return gridv2.PlanBindingMutationResp{}, errors.New("planbindings: service not configured")
	}
	if err := validateMutationHeader(req.ExpectedRev, req.OpID); err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	pk, err := ParsePlanKey(req.PlanKey)
	if err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	if req.OperatorTabID != "" {
		if err := gridv2.ValidateTabID(req.OperatorTabID); err != nil {
			return gridv2.PlanBindingMutationResp{}, fmt.Errorf("%w: invalid operator_tab_id: %v", ErrValidation, err)
		}
	}
	if req.ExpectedOperatorTabID != nil && *req.ExpectedOperatorTabID != "" {
		if err := gridv2.ValidateTabID(*req.ExpectedOperatorTabID); err != nil {
			return gridv2.PlanBindingMutationResp{}, fmt.Errorf("%w: invalid expected_operator_tab_id: %v", ErrValidation, err)
		}
	}
	if req.TargetHostID != "" {
		if err := gridv2.ValidateHostID(req.TargetHostID); err != nil {
			return gridv2.PlanBindingMutationResp{}, fmt.Errorf("%w: invalid target_host_id: %v", ErrValidation, err)
		}
	}

	digest := computeDigest(struct {
		Op                    string  `json:"op"`
		PlanKey               string  `json:"plan_key"`
		OperatorTabID         string  `json:"operator_tab_id"`
		ExpectedOperatorTabID *string `json:"expected_operator_tab_id,omitempty"`
		TargetHostID          string  `json:"target_host_id"`
		HandoffNote           string  `json:"handoff_note,omitempty"`
		DeliverHandoff        bool    `json:"deliver_handoff,omitempty"`
	}{
		Op:                    "set_operator",
		PlanKey:               pk.String(),
		OperatorTabID:         req.OperatorTabID,
		ExpectedOperatorTabID: req.ExpectedOperatorTabID,
		TargetHostID:          req.TargetHostID,
		HandoffNote:           req.HandoffNote,
		DeliverHandoff:        req.DeliverHandoff,
	})

	raw, replay, err := s.coord.MutateTx(ctx, req.ExpectedRev, req.OpID, digest, func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) ([]byte, error) {
		if req.TargetHostID != "" && req.TargetHostID != hostID {
			return nil, &ForeignTabError{
				HostID:       hostID,
				TargetHostID: req.TargetHostID,
				TabID:        req.OperatorTabID,
			}
		}
		if req.OperatorTabID != "" {
			if err := s.verifyOperatorTabTx(ctx, tx, hostID, req.OperatorTabID); err != nil {
				return nil, err
			}
		}
		binding, prevOp, err := SetOperatorTakeoverTx(ctx, tx, s.now(), pk.String(), req.OperatorTabID, req.ExpectedOperatorTabID, nextRev-1)
		if err != nil {
			return nil, err
		}
		bindings, err := ListBindingsTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		resp := gridv2.PlanBindingMutationResp{
			HostID:                hostID,
			Rev:                   nextRev,
			Binding:               binding,
			Bindings:              bindings,
			PreviousOperatorTabID: prevOp,
			IdempotentReplay:      false,
		}
		return json.Marshal(resp)
	})
	if err != nil {
		return gridv2.PlanBindingMutationResp{}, err
	}
	var resp gridv2.PlanBindingMutationResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return gridv2.PlanBindingMutationResp{}, &StoreCorruptError{Err: fmt.Errorf("decode set_operator receipt: %w", err)}
	}
	resp.IdempotentReplay = replay
	return resp, nil
}

// LinkIssueTab atomically associates a plan-scoped issue_key with an owned Tab
// on this host under CAS expected_rev and optional op_id.
func (s *Service) LinkIssueTab(ctx context.Context, expectedRev int64, opID string, link gridv2.PlanIssueLink) (gridv2.PlanIssueLink, int64, bool, error) {
	if s == nil || s.coord == nil {
		return gridv2.PlanIssueLink{}, 0, false, errors.New("planbindings: service not configured")
	}
	if err := validateMutationHeader(expectedRev, opID); err != nil {
		return gridv2.PlanIssueLink{}, 0, false, err
	}
	pk, err := ParsePlanKey(link.PlanKey)
	if err != nil {
		return gridv2.PlanIssueLink{}, 0, false, err
	}
	link.PlanKey = pk.String()
	link.Role = strings.TrimSpace(link.Role)
	if err := gridv2.ValidatePlanIssueLink(link); err != nil {
		return gridv2.PlanIssueLink{}, 0, false, fmt.Errorf("%w: %v", ErrValidation, err)
	}

	digest := computeDigest(struct {
		Op       string `json:"op"`
		PlanKey  string `json:"plan_key"`
		IssueKey string `json:"issue_key"`
		TabID    string `json:"tab_id"`
		Role     string `json:"role"`
	}{
		Op:       "link_issue_tab",
		PlanKey:  link.PlanKey,
		IssueKey: link.IssueKey,
		TabID:    link.TabID,
		Role:     link.Role,
	})

	type linkReceipt struct {
		Rev  int64                `json:"rev"`
		Link gridv2.PlanIssueLink `json:"link"`
	}

	raw, replay, err := s.coord.MutateTx(ctx, expectedRev, opID, digest, func(ctx context.Context, tx gridv2.SQLTx, hostID string, nextRev int64) ([]byte, error) {
		if err := s.verifyOwnedTabTx(ctx, tx, hostID, link.TabID); err != nil {
			return nil, err
		}
		saved, err := LinkIssueTabTx(ctx, tx, s.now(), link)
		if err != nil {
			return nil, err
		}
		return json.Marshal(linkReceipt{Rev: nextRev, Link: saved})
	})
	if err != nil {
		return gridv2.PlanIssueLink{}, 0, false, err
	}
	var rec linkReceipt
	if err := json.Unmarshal(raw, &rec); err != nil {
		return gridv2.PlanIssueLink{}, 0, false, &StoreCorruptError{Err: fmt.Errorf("decode link_issue_tab receipt: %w", err)}
	}
	return rec.Link, rec.Rev, replay, nil
}

// UnlinkIssueTab atomically removes one plan-scoped issue link under CAS.
func (s *Service) UnlinkIssueTab(ctx context.Context, expectedRev int64, opID, planKey, issueKey, tabID string) (bool, int64, bool, error) {
	if s == nil || s.coord == nil {
		return false, 0, false, errors.New("planbindings: service not configured")
	}
	if err := validateMutationHeader(expectedRev, opID); err != nil {
		return false, 0, false, err
	}
	pk, err := ParsePlanKey(planKey)
	if err != nil {
		return false, 0, false, err
	}
	if err := gridv2.ValidateIssueKey(issueKey); err != nil {
		return false, 0, false, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return false, 0, false, fmt.Errorf("%w: %v", ErrValidation, err)
	}

	digest := computeDigest(struct {
		Op       string `json:"op"`
		PlanKey  string `json:"plan_key"`
		IssueKey string `json:"issue_key"`
		TabID    string `json:"tab_id"`
	}{
		Op:       "unlink_issue_tab",
		PlanKey:  pk.String(),
		IssueKey: issueKey,
		TabID:    tabID,
	})

	type unlinkReceipt struct {
		Rev     int64 `json:"rev"`
		Deleted bool  `json:"deleted"`
	}

	raw, replay, err := s.coord.MutateTx(ctx, expectedRev, opID, digest, func(ctx context.Context, tx gridv2.SQLTx, _ string, nextRev int64) ([]byte, error) {
		deleted, err := UnlinkIssueTabTx(ctx, tx, pk.String(), issueKey, tabID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(unlinkReceipt{Rev: nextRev, Deleted: deleted})
	})
	if err != nil {
		return false, 0, false, err
	}
	var rec unlinkReceipt
	if err := json.Unmarshal(raw, &rec); err != nil {
		return false, 0, false, &StoreCorruptError{Err: fmt.Errorf("decode unlink_issue_tab receipt: %w", err)}
	}
	return rec.Deleted, rec.Rev, replay, nil
}

func (s *Service) verifyOperatorTabTx(ctx context.Context, tx gridv2.SQLTx, hostID, tabID string) error {
	if err := s.verifyOwnedTabTx(ctx, tx, hostID, tabID); err != nil {
		return err
	}
	if kc, ok := s.coord.(TabKindChecker); ok {
		kind, err := kc.CheckTabKindTx(ctx, tx, tabID)
		if err != nil {
			return err
		}
		if kind != gridv2.TabTerminal {
			return fmt.Errorf("%w: operator tab %s must be kind terminal, got %s", ErrValidation, tabID, kind)
		}
	}
	return nil
}

func (s *Service) verifyOwnedTabTx(ctx context.Context, tx gridv2.SQLTx, hostID, tabID string) error {
	ownership, err := s.coord.CheckTabOwnershipTx(ctx, tx, tabID)
	if err != nil {
		return err
	}
	switch ownership {
	case TabOwned:
		return nil
	case TabForeign:
		return &ForeignTabError{HostID: hostID, TabID: tabID}
	case TabRetired:
		return &TabNotFoundError{TabID: tabID, Retired: true}
	default:
		return &TabNotFoundError{TabID: tabID, Retired: false}
	}
}

func validateMutationHeader(expectedRev int64, opID string) error {
	if expectedRev < 1 {
		return fmt.Errorf("%w: expected_rev must be >= 1, got %d", ErrValidation, expectedRev)
	}
	if opID != "" {
		if err := gridv2.ValidateOpID(opID); err != nil {
			return fmt.Errorf("%w: %v", ErrValidation, err)
		}
	}
	return nil
}

func computeDigest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
