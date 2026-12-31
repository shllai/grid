package planbindings

import (
	"context"
	"errors"
	"fmt"
	"time"

	"grid/internal/gridv2"
)

// CleanupTabBindingsTx atomically clears plan_bindings.operator_tab_id and
// deletes affected plan_issue_links rows for tabID inside the caller's open
// SQLite transaction.
//
// Clearing affects only the closing Tab: plan_bindings rows themselves,
// sibling Tabs' issue links, and unrelated plans remain intact. If the caller
// rolls back tx, all cleanup changes roll back atomically with Tab close.
func CleanupTabBindingsTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (gridv2.TabBindingCleanupResult, error) {
	return CleanupTabBindingsTxAt(ctx, tx, tabID, time.Now().UTC())
}

// CleanupTabBindingsTxAt is CleanupTabBindingsTx with an explicit timestamp
// for deterministic updated_at stamping.
func CleanupTabBindingsTxAt(ctx context.Context, tx gridv2.SQLTx, tabID string, now time.Time) (gridv2.TabBindingCleanupResult, error) {
	if tx == nil {
		return gridv2.TabBindingCleanupResult{}, errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return gridv2.TabBindingCleanupResult{}, err
	}
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT plan_key FROM plan_bindings WHERE operator_tab_id = ? ORDER BY plan_key ASC`,
		tabID,
	)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: query operator bindings for %s: %w", tabID, err)
	}
	var cleared []string
	for rows.Next() {
		var pk string
		if serr := rows.Scan(&pk); serr != nil {
			_ = rows.Close()
			return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: scan operator binding for %s: %w", tabID, serr)
		}
		cleared = append(cleared, pk)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: iterate operator bindings for %s: %w", tabID, err)
	}
	if err := rows.Close(); err != nil {
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: close operator bindings cursor for %s: %w", tabID, err)
	}

	if len(cleared) > 0 {
		if _, err := tx.ExecContext(ctx,
			`UPDATE plan_bindings SET operator_tab_id = '', updated_at = ? WHERE operator_tab_id = ?`,
			formatTime(now), tabID,
		); err != nil {
			return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: clear operator_tab_id for %s: %w", tabID, err)
		}
	}

	res, err := tx.ExecContext(ctx,
		`DELETE FROM plan_issue_links WHERE tab_id = ?`,
		tabID,
	)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: delete plan_issue_links for %s: %w", tabID, err)
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("planbindings: deleted plan_issue_links count for %s: %w", tabID, err)
	}

	return gridv2.TabBindingCleanupResult{
		ClearedOperatorPlanKeys: cleared,
		DeletedIssueLinks:       int(deleted),
	}, nil
}

// TabBindingCleaner implements gridv2.TabBindingCleaner for Tab/Page close
// transactions.
var TabBindingCleaner gridv2.TabBindingCleaner = gridv2.TabBindingCleanerFunc(CleanupTabBindingsTx)
