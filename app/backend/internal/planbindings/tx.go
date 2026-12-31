package planbindings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"grid/internal/gridv2"
	"grid/internal/operator"
)

// ParsePlanKey strictly validates and parses a canonical qualified plan key
// ("<org_slug>:<project_slug>") compatible with both gridv2 wire validation
// and operator.PlanKey worker/lock isolation.
func ParsePlanKey(raw string) (operator.PlanKey, error) {
	org, proj, err := gridv2.ParsePlanKey(raw)
	if err != nil {
		return operator.PlanKey{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	pk, err := operator.NewPlanKey(org, proj)
	if err != nil {
		return operator.PlanKey{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if pk.String() != raw {
		return operator.PlanKey{}, fmt.Errorf("%w: plan_key %q must be canonical lowercase %q", ErrValidation, raw, pk.String())
	}
	return pk, nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// ListBindingsTx reads all host plan_bindings ordered deterministically by plan_key.
func ListBindingsTx(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error) {
	if tx == nil {
		return nil, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT plan_key, org_slug, project_slug, operator_tab_id, operator_root, bound_at, updated_at
		FROM plan_bindings
		ORDER BY plan_key ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("planbindings: list plan_bindings: %w", err)
	}
	defer rows.Close()

	out := []gridv2.PlanBinding{}
	for rows.Next() {
		var (
			b          gridv2.PlanBinding
			boundRaw   string
			updatedRaw string
		)
		if err := rows.Scan(
			&b.PlanKey,
			&b.OrgSlug,
			&b.ProjectSlug,
			&b.OperatorTabID,
			&b.OperatorRoot,
			&boundRaw,
			&updatedRaw,
		); err != nil {
			return nil, fmt.Errorf("planbindings: scan plan_binding: %w", err)
		}
		var perr error
		if b.BoundAt, perr = parseTime(boundRaw); perr != nil {
			return nil, &StoreCorruptError{Err: fmt.Errorf("invalid bound_at %q on %s: %w", boundRaw, b.PlanKey, perr)}
		}
		if b.UpdatedAt, perr = parseTime(updatedRaw); perr != nil {
			return nil, &StoreCorruptError{Err: fmt.Errorf("invalid updated_at %q on %s: %w", updatedRaw, b.PlanKey, perr)}
		}
		if verr := gridv2.ValidatePlanBinding(b); verr != nil {
			return nil, &StoreCorruptError{Err: fmt.Errorf("invalid stored plan_binding %q: %w", b.PlanKey, verr)}
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("planbindings: iterate plan_bindings: %w", err)
	}
	return out, nil
}

// GetBindingTx reads a single plan_bindings row by qualified planKey.
func GetBindingTx(ctx context.Context, tx gridv2.SQLTx, planKey string) (gridv2.PlanBinding, bool, error) {
	if tx == nil {
		return gridv2.PlanBinding{}, false, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return gridv2.PlanBinding{}, false, err
	}
	pk, err := ParsePlanKey(planKey)
	if err != nil {
		return gridv2.PlanBinding{}, false, err
	}

	var (
		b          gridv2.PlanBinding
		boundRaw   string
		updatedRaw string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT plan_key, org_slug, project_slug, operator_tab_id, operator_root, bound_at, updated_at
		FROM plan_bindings
		WHERE plan_key = ?
	`, pk.String()).Scan(
		&b.PlanKey,
		&b.OrgSlug,
		&b.ProjectSlug,
		&b.OperatorTabID,
		&b.OperatorRoot,
		&boundRaw,
		&updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return gridv2.PlanBinding{}, false, nil
	}
	if err != nil {
		return gridv2.PlanBinding{}, false, fmt.Errorf("planbindings: get plan_binding %s: %w", pk.String(), err)
	}
	if b.BoundAt, err = parseTime(boundRaw); err != nil {
		return gridv2.PlanBinding{}, false, &StoreCorruptError{Err: fmt.Errorf("invalid bound_at %q on %s: %w", boundRaw, b.PlanKey, err)}
	}
	if b.UpdatedAt, err = parseTime(updatedRaw); err != nil {
		return gridv2.PlanBinding{}, false, &StoreCorruptError{Err: fmt.Errorf("invalid updated_at %q on %s: %w", updatedRaw, b.PlanKey, err)}
	}
	if verr := gridv2.ValidatePlanBinding(b); verr != nil {
		return gridv2.PlanBinding{}, false, &StoreCorruptError{Err: fmt.Errorf("invalid stored plan_binding %q: %w", b.PlanKey, verr)}
	}
	return b, true, nil
}

// ListBoundPlanKeysTx returns all bound operator.PlanKey entries on this host,
// regardless of whether an Operator Tab is assigned.
func ListBoundPlanKeysTx(ctx context.Context, tx gridv2.SQLTx) ([]operator.PlanKey, error) {
	bindings, err := ListBindingsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make([]operator.PlanKey, 0, len(bindings))
	for _, b := range bindings {
		pk, perr := ParsePlanKey(b.PlanKey)
		if perr != nil {
			return nil, &StoreCorruptError{Err: perr}
		}
		out = append(out, pk)
	}
	return out, nil
}

// ListIssueLinksTx reads plan-scoped plan_issue_links rows ordered by
// (plan_key, issue_key, tab_id). Pass planKey == "" to read all links across
// all bound plans on this host.
func ListIssueLinksTx(ctx context.Context, tx gridv2.SQLTx, planKey string) ([]gridv2.PlanIssueLink, error) {
	if tx == nil {
		return nil, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		rows *sql.Rows
		err  error
	)
	if planKey != "" {
		pk, perr := ParsePlanKey(planKey)
		if perr != nil {
			return nil, perr
		}
		rows, err = tx.QueryContext(ctx, `
			SELECT plan_key, issue_key, tab_id, role, linked_at
			FROM plan_issue_links
			WHERE plan_key = ?
			ORDER BY plan_key ASC, issue_key ASC, tab_id ASC
		`, pk.String())
	} else {
		rows, err = tx.QueryContext(ctx, `
			SELECT plan_key, issue_key, tab_id, role, linked_at
			FROM plan_issue_links
			ORDER BY plan_key ASC, issue_key ASC, tab_id ASC
		`)
	}
	if err != nil {
		return nil, fmt.Errorf("planbindings: list plan_issue_links: %w", err)
	}
	defer rows.Close()

	out := []gridv2.PlanIssueLink{}
	for rows.Next() {
		var (
			l         gridv2.PlanIssueLink
			linkedRaw string
		)
		if err := rows.Scan(&l.PlanKey, &l.IssueKey, &l.TabID, &l.Role, &linkedRaw); err != nil {
			return nil, fmt.Errorf("planbindings: scan plan_issue_link: %w", err)
		}
		var perr error
		if l.LinkedAt, perr = parseTime(linkedRaw); perr != nil {
			return nil, &StoreCorruptError{Err: fmt.Errorf("invalid linked_at %q on %s/%s: %w", linkedRaw, l.PlanKey, l.IssueKey, perr)}
		}
		if verr := gridv2.ValidatePlanIssueLink(l); verr != nil {
			return nil, &StoreCorruptError{Err: fmt.Errorf("invalid stored plan_issue_link %s/%s: %w", l.PlanKey, l.IssueKey, verr)}
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("planbindings: iterate plan_issue_links: %w", err)
	}
	return out, nil
}

// BindTx inserts a new plan_bindings row inside tx. Returns *PlanAlreadyBoundError
// if planKey is already bound. Callers must validate Tab ownership before calling
// BindTx when operatorTabID != "".
func BindTx(ctx context.Context, tx gridv2.SQLTx, now time.Time, planKey, operatorTabID, operatorRoot string) (gridv2.PlanBinding, error) {
	if tx == nil {
		return gridv2.PlanBinding{}, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return gridv2.PlanBinding{}, err
	}
	pk, err := ParsePlanKey(planKey)
	if err != nil {
		return gridv2.PlanBinding{}, err
	}
	if operatorTabID != "" {
		if err := gridv2.ValidateTabID(operatorTabID); err != nil {
			return gridv2.PlanBinding{}, fmt.Errorf("%w: invalid operator_tab_id: %v", ErrValidation, err)
		}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM plan_bindings WHERE plan_key = ?`, pk.String()).Scan(&exists)
	if err == nil {
		return gridv2.PlanBinding{}, &PlanAlreadyBoundError{PlanKey: pk.String()}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return gridv2.PlanBinding{}, fmt.Errorf("planbindings: check existing binding %s: %w", pk.String(), err)
	}

	b := gridv2.PlanBinding{
		PlanKey:       pk.String(),
		OrgSlug:       pk.Org,
		ProjectSlug:   pk.Project,
		OperatorTabID: operatorTabID,
		OperatorRoot:  strings.TrimSpace(operatorRoot),
		BoundAt:       now,
		UpdatedAt:     now,
	}
	ts := formatTime(now)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plan_bindings (plan_key, org_slug, project_slug, operator_tab_id, operator_root, bound_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, b.PlanKey, b.OrgSlug, b.ProjectSlug, b.OperatorTabID, b.OperatorRoot, ts, ts); err != nil {
		return gridv2.PlanBinding{}, fmt.Errorf("planbindings: insert plan_binding %s: %w", b.PlanKey, err)
	}
	return b, nil
}

// UnbindTx removes a single plan_key binding and its plan-scoped plan_issue_links
// inside tx while preserving all other plans and Tabs. Returns *PlanNotBoundError
// when planKey is not bound.
func UnbindTx(ctx context.Context, tx gridv2.SQLTx, planKey string) error {
	if tx == nil {
		return errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pk, err := ParsePlanKey(planKey)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM plan_issue_links WHERE plan_key = ?`, pk.String()); err != nil {
		return fmt.Errorf("planbindings: delete plan_issue_links for %s: %w", pk.String(), err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM plan_bindings WHERE plan_key = ?`, pk.String())
	if err != nil {
		return fmt.Errorf("planbindings: delete plan_binding %s: %w", pk.String(), err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("planbindings: unbind rows affected for %s: %w", pk.String(), err)
	}
	if n == 0 {
		return &PlanNotBoundError{PlanKey: pk.String()}
	}
	return nil
}

// SetOperatorTx assigns or clears (operatorTabID == "") the optional opaque
// operator_tab_id for an already bound plan_key inside tx. Callers must verify
// Tab ownership and kind before calling SetOperatorTx when operatorTabID != "".
func SetOperatorTx(ctx context.Context, tx gridv2.SQLTx, now time.Time, planKey, operatorTabID string) (gridv2.PlanBinding, error) {
	b, _, err := SetOperatorTakeoverTx(ctx, tx, now, planKey, operatorTabID, nil, 0)
	return b, err
}

// SetOperatorTakeoverTx atomically assigns or clears operator_tab_id for an
// already bound plan_key inside tx, enforcing optional expectedOperatorTabID
// CAS and returning the demoted previous operator_tab_id (when changed).
func SetOperatorTakeoverTx(
	ctx context.Context,
	tx gridv2.SQLTx,
	now time.Time,
	planKey string,
	operatorTabID string,
	expectedOperatorTabID *string,
	currentRev int64,
) (gridv2.PlanBinding, string, error) {
	if tx == nil {
		return gridv2.PlanBinding{}, "", errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return gridv2.PlanBinding{}, "", err
	}
	pk, err := ParsePlanKey(planKey)
	if err != nil {
		return gridv2.PlanBinding{}, "", err
	}
	if operatorTabID != "" {
		if err := gridv2.ValidateTabID(operatorTabID); err != nil {
			return gridv2.PlanBinding{}, "", fmt.Errorf("%w: invalid operator_tab_id: %v", ErrValidation, err)
		}
	}
	if expectedOperatorTabID != nil && *expectedOperatorTabID != "" {
		if err := gridv2.ValidateTabID(*expectedOperatorTabID); err != nil {
			return gridv2.PlanBinding{}, "", fmt.Errorf("%w: invalid expected_operator_tab_id: %v", ErrValidation, err)
		}
	}
	b, ok, err := GetBindingTx(ctx, tx, pk.String())
	if err != nil {
		return gridv2.PlanBinding{}, "", err
	}
	if !ok {
		return gridv2.PlanBinding{}, "", &PlanNotBoundError{PlanKey: pk.String()}
	}
	if expectedOperatorTabID != nil && *expectedOperatorTabID != b.OperatorTabID {
		return gridv2.PlanBinding{}, "", &RevConflictError{
			ExpectedRev: currentRev,
			CurrentRev:  currentRev,
			Detail:      fmt.Sprintf("operator_tab_id conflict on %s: expected %q, current is %q", pk.String(), *expectedOperatorTabID, b.OperatorTabID),
		}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	prevOp := b.OperatorTabID
	if _, err := tx.ExecContext(ctx, `
		UPDATE plan_bindings
		SET operator_tab_id = ?, updated_at = ?
		WHERE plan_key = ?
	`, operatorTabID, formatTime(now), pk.String()); err != nil {
		return gridv2.PlanBinding{}, "", fmt.Errorf("planbindings: update operator_tab_id for %s: %w", pk.String(), err)
	}
	b.OperatorTabID = operatorTabID
	b.UpdatedAt = now
	if prevOp == operatorTabID {
		prevOp = ""
	}
	return b, prevOp, nil
}

// LinkIssueTabTx upserts one plan-scoped plan_issue_links row inside tx.
// Requires link.PlanKey to be bound on this host. Callers must verify Tab
// ownership before calling LinkIssueTabTx.
func LinkIssueTabTx(ctx context.Context, tx gridv2.SQLTx, now time.Time, link gridv2.PlanIssueLink) (gridv2.PlanIssueLink, error) {
	if tx == nil {
		return gridv2.PlanIssueLink{}, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return gridv2.PlanIssueLink{}, err
	}
	pk, err := ParsePlanKey(link.PlanKey)
	if err != nil {
		return gridv2.PlanIssueLink{}, err
	}
	link.PlanKey = pk.String()
	link.Role = strings.TrimSpace(link.Role)
	if err := gridv2.ValidatePlanIssueLink(link); err != nil {
		return gridv2.PlanIssueLink{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM plan_bindings WHERE plan_key = ?`, link.PlanKey).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return gridv2.PlanIssueLink{}, &PlanNotBoundError{PlanKey: link.PlanKey}
	}
	if err != nil {
		return gridv2.PlanIssueLink{}, fmt.Errorf("planbindings: check binding for issue link %s/%s: %w", link.PlanKey, link.IssueKey, err)
	}

	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	link.LinkedAt = now

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plan_issue_links (plan_key, issue_key, tab_id, role, linked_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(plan_key, issue_key, tab_id)
		DO UPDATE SET role = excluded.role, linked_at = excluded.linked_at
	`, link.PlanKey, link.IssueKey, link.TabID, link.Role, formatTime(now)); err != nil {
		return gridv2.PlanIssueLink{}, fmt.Errorf("planbindings: upsert plan_issue_link %s/%s/%s: %w", link.PlanKey, link.IssueKey, link.TabID, err)
	}
	return link, nil
}

// UnlinkIssueTabTx removes a single plan-scoped plan_issue_links row inside tx.
func UnlinkIssueTabTx(ctx context.Context, tx gridv2.SQLTx, planKey, issueKey, tabID string) (bool, error) {
	if tx == nil {
		return false, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	pk, err := ParsePlanKey(planKey)
	if err != nil {
		return false, err
	}
	if err := gridv2.ValidateIssueKey(issueKey); err != nil {
		return false, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return false, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	res, err := tx.ExecContext(ctx, `
		DELETE FROM plan_issue_links
		WHERE plan_key = ? AND issue_key = ? AND tab_id = ?
	`, pk.String(), issueKey, tabID)
	if err != nil {
		return false, fmt.Errorf("planbindings: delete plan_issue_link %s/%s/%s: %w", pk.String(), issueKey, tabID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("planbindings: unlink rows affected: %w", err)
	}
	return n > 0, nil
}
