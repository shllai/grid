package planbindings

import (
	"context"

	"grid/internal/gridv2"
)

// ListPlanBindingsTx aliases ListBindingsTx to satisfy structural
// PlanBindingsReader interfaces (e.g. gridpages.PlanBindingsReader) without
// introducing a package import dependency.
func ListPlanBindingsTx(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error) {
	return ListBindingsTx(ctx, tx)
}

// StoreHooks bundles the three transactional integration hooks published by
// SHL-203 for schema v3 cutover wiring (SHL-206):
//   - gridv2.SchemaInitializer (InitSchemaTx)
//   - gridv2.TabBindingCleaner (CleanupTabBindingsTx)
//   - PlanBindingsReader (ListPlanBindingsTx)
type StoreHooks struct{}

var (
	_ gridv2.SchemaInitializer = StoreHooks{}
	_ gridv2.TabBindingCleaner = StoreHooks{}
)

// InitSchemaTx implements gridv2.SchemaInitializer.
func (StoreHooks) InitSchemaTx(ctx context.Context, tx gridv2.SQLTx) error {
	return InitSchemaTx(ctx, tx)
}

// CleanupTabBindingsTx implements gridv2.TabBindingCleaner.
func (StoreHooks) CleanupTabBindingsTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (gridv2.TabBindingCleanupResult, error) {
	return CleanupTabBindingsTx(ctx, tx, tabID)
}

// ListPlanBindingsTx reads all durable plan_bindings inside an open SQLite
// transaction (satisfies gridpages.PlanBindingsReader structurally).
func (StoreHooks) ListPlanBindingsTx(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error) {
	return ListBindingsTx(ctx, tx)
}

// DefaultHooks is the zero-allocation StoreHooks value ready to pass to
// schema v3 StoreOptions.
var DefaultHooks = StoreHooks{}
