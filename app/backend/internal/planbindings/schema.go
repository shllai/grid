// Package planbindings implements Schema v3 multi-plan host bindings
// (plan_bindings and plan-scoped plan_issue_links), the narrow Tab-close
// transactional cleanup helper (gridv2.TabBindingCleaner), and the schema
// initializer (gridv2.SchemaInitializer).
//
// Multiple independent Linear plans (keyed by qualified operator.PlanKey
// "<org>:<project>") may be bound on a single host Workspace with or without
// an opaque Operator Tab (tab_<12>). Core layout tables and Tab close callers
// live in the parallel layout PR (SHL-204); cutover (SHL-206) wires this
// package's SchemaInitializer, TabBindingCleaner, and WorkspaceCoordinator
// together at gridd startup.
package planbindings

import (
	"context"
	"errors"
	"fmt"

	"grid/internal/gridv2"
)

var schemaDDL = []string{
	`CREATE TABLE IF NOT EXISTS plan_bindings (
		plan_key        TEXT PRIMARY KEY,
		org_slug        TEXT NOT NULL,
		project_slug    TEXT NOT NULL,
		operator_tab_id TEXT NOT NULL DEFAULT '',
		operator_root   TEXT NOT NULL DEFAULT '',
		bound_at        TEXT NOT NULL,
		updated_at      TEXT NOT NULL
	);`,
	`CREATE INDEX IF NOT EXISTS idx_plan_bindings_operator_tab
		ON plan_bindings(operator_tab_id) WHERE operator_tab_id != '';`,
	`CREATE TABLE IF NOT EXISTS plan_issue_links (
		plan_key  TEXT NOT NULL REFERENCES plan_bindings(plan_key) ON DELETE CASCADE,
		issue_key TEXT NOT NULL,
		tab_id    TEXT NOT NULL,
		role      TEXT NOT NULL DEFAULT '',
		linked_at TEXT NOT NULL,
		PRIMARY KEY (plan_key, issue_key, tab_id)
	);`,
	`CREATE INDEX IF NOT EXISTS idx_plan_issue_links_tab_id
		ON plan_issue_links(tab_id);`,
}

// InitSchemaTx initializes the schema v3 plan_bindings and plan_issue_links
// tables and indexes inside an open SQLite transaction.
func InitSchemaTx(ctx context.Context, tx gridv2.SQLTx) error {
	if tx == nil {
		return errors.New("planbindings: nil SQLTx")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, stmt := range schemaDDL {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("planbindings: init schema: %w", err)
		}
	}
	return nil
}

// SchemaInitializer implements gridv2.SchemaInitializer for fresh schema v3
// database initialization.
var SchemaInitializer gridv2.SchemaInitializer = gridv2.SchemaInitializerFunc(InitSchemaTx)
