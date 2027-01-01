package gridpages_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

// testPlanStore is a test-only SQLite implementation of gridv2.SchemaInitializer,
// gridv2.TabBindingCleaner, and gridpages.PlanBindingsReader used to exercise
// SHL-204's transactional close call site without owning production plan tables.
type testPlanStore struct {
	mu          sync.Mutex
	failOnTabID string
	calledTabs  []string
}

func (p *testPlanStore) InitSchemaTx(ctx context.Context, tx gridv2.SQLTx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS test_plan_bindings (
			plan_key        TEXT PRIMARY KEY,
			org_slug        TEXT NOT NULL,
			project_slug    TEXT NOT NULL,
			operator_tab_id TEXT NOT NULL DEFAULT '',
			operator_root   TEXT NOT NULL DEFAULT '',
			bound_at        TEXT NOT NULL,
			updated_at      TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS test_plan_issue_links (
			plan_key  TEXT NOT NULL REFERENCES test_plan_bindings(plan_key) ON DELETE CASCADE,
			issue_key TEXT NOT NULL,
			tab_id    TEXT NOT NULL,
			role      TEXT NOT NULL DEFAULT '',
			linked_at TEXT NOT NULL,
			PRIMARY KEY (plan_key, issue_key, tab_id)
		);`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (p *testPlanStore) CleanupTabBindingsTx(ctx context.Context, tx gridv2.SQLTx, tabID string) (gridv2.TabBindingCleanupResult, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.TabBindingCleanupResult{}, err
	}
	p.mu.Lock()
	p.calledTabs = append(p.calledTabs, tabID)
	failID := p.failOnTabID
	p.mu.Unlock()

	if failID != "" && failID == tabID {
		return gridv2.TabBindingCleanupResult{}, fmt.Errorf("injected cleaner failure for %s", tabID)
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT plan_key FROM test_plan_bindings WHERE operator_tab_id = ? ORDER BY plan_key`,
		tabID,
	)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, err
	}
	var cleared []string
	for rows.Next() {
		var pk string
		if err := rows.Scan(&pk); err != nil {
			_ = rows.Close()
			return gridv2.TabBindingCleanupResult{}, err
		}
		cleared = append(cleared, pk)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return gridv2.TabBindingCleanupResult{}, err
	}

	if len(cleared) > 0 {
		if _, err := tx.ExecContext(ctx,
			`UPDATE test_plan_bindings SET operator_tab_id = '' WHERE operator_tab_id = ?`,
			tabID,
		); err != nil {
			return gridv2.TabBindingCleanupResult{}, err
		}
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM test_plan_issue_links WHERE tab_id = ?`, tabID)
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return gridv2.TabBindingCleanupResult{}, err
	}

	return gridv2.TabBindingCleanupResult{
		ClearedOperatorPlanKeys: cleared,
		DeletedIssueLinks:       int(deleted),
	}, nil
}

func (p *testPlanStore) ListPlanBindingsTx(ctx context.Context, tx gridv2.SQLTx) ([]gridv2.PlanBinding, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT plan_key, org_slug, project_slug, operator_tab_id, operator_root, bound_at, updated_at
		FROM test_plan_bindings
		ORDER BY plan_key
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []gridv2.PlanBinding{}
	for rows.Next() {
		var (
			b          gridv2.PlanBinding
			boundRaw   string
			updatedRaw string
		)
		if err := rows.Scan(&b.PlanKey, &b.OrgSlug, &b.ProjectSlug, &b.OperatorTabID, &b.OperatorRoot, &boundRaw, &updatedRaw); err != nil {
			return nil, err
		}
		b.BoundAt, _ = time.Parse(time.RFC3339Nano, boundRaw)
		b.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedRaw)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (p *testPlanStore) seedBindingAndLink(t *testing.T, st *gridpages.Store, planKey, opTabID, issueKey, linkTabID string) {
	t.Helper()
	org, proj, err := gridv2.ParsePlanKey(planKey)
	if err != nil {
		t.Fatalf("ParsePlanKey: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	err = st.WithImmediateTx(context.Background(), func(ctx context.Context, tx gridv2.SQLTx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO test_plan_bindings (plan_key, org_slug, project_slug, operator_tab_id, operator_root, bound_at, updated_at)
			VALUES (?, ?, ?, ?, '/tmp', ?, ?)
			ON CONFLICT(plan_key) DO UPDATE SET operator_tab_id = excluded.operator_tab_id, updated_at = excluded.updated_at
		`, planKey, org, proj, opTabID, now, now); err != nil {
			return err
		}
		if issueKey != "" && linkTabID != "" {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO test_plan_issue_links (plan_key, issue_key, tab_id, role, linked_at)
				VALUES (?, ?, ?, 'worker', ?)
			`, planKey, issueKey, linkTabID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seedBindingAndLink: %v", err)
	}
}

func (p *testPlanStore) countIssueLinks(t *testing.T, st *gridpages.Store, planKey string) int {
	t.Helper()
	var n int
	err := st.WithImmediateTx(context.Background(), func(ctx context.Context, tx gridv2.SQLTx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM test_plan_issue_links WHERE plan_key = ?`, planKey).Scan(&n)
	})
	if err != nil {
		t.Fatalf("countIssueLinks: %v", err)
	}
	return n
}

func boolPtr(v bool) *bool        { return &v }
func intPtr(v int) *int           { return &v }
func floatPtr(v float64) *float64 { return &v }
func strPtr(v string) *string     { return &v }

func TestStore_FreshInitStableHostIDAndSchemaInitializer(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	ps := &testPlanStore{}

	st := gridpages.NewStore(dir, gridpages.StoreOptions{
		DefaultName:        "aws-01",
		CanonicalOrigin:    "https://HK-AWS-01.bat-ordinal.ts.net:443",
		DefaultCwd:         "/tmp/work",
		BindingCleaner:     ps,
		SchemaInitializers: []gridv2.SchemaInitializer{ps},
		PlanBindingsReader: ps,
	})
	doc, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	if doc.SchemaVersion != gridv2.SchemaVersionCurrent {
		t.Fatalf("schema_version = %d, want 3", doc.SchemaVersion)
	}
	if err := gridv2.ValidateHostID(doc.HostID); err != nil {
		t.Fatalf("invalid host_id %q: %v", doc.HostID, err)
	}
	if doc.Rev != 1 {
		t.Fatalf("initial rev = %d, want 1", doc.Rev)
	}
	if doc.CanonicalOrigin != "https://hk-aws-01.bat-ordinal.ts.net" {
		t.Fatalf("canonical_origin = %q, want normalized origin", doc.CanonicalOrigin)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Re-open writable store -> exact same durable host_id.
	st2 := gridpages.NewStore(dir, gridpages.StoreOptions{PlanBindingsReader: ps})
	defer func() { _ = st2.Close() }()
	hostID2, err := st2.HostID(ctx)
	if err != nil {
		t.Fatalf("HostID after reopen: %v", err)
	}
	if hostID2 != doc.HostID {
		t.Fatalf("host_id drifted across restart: got %s, want %s", hostID2, doc.HostID)
	}

	// Read-only store reads cleanly and rejects writes.
	ro := gridpages.OpenReadOnlyStore(dir, gridpages.StoreOptions{})
	defer func() { _ = ro.Close() }()
	roDoc, err := ro.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadOnly ReadWorkspace: %v", err)
	}
	if roDoc.HostID != doc.HostID {
		t.Fatalf("ro host_id = %s, want %s", roDoc.HostID, doc.HostID)
	}
	if _, err := ro.UpdateWorkspace(ctx, gridv2.UpdateWorkspaceReq{ExpectedRev: 1, Name: strPtr("x")}); !errors.Is(err, gridpages.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on read-only write, got %v", err)
	}

	// SchemaInitializer failure rolls back and removes partial fresh state.db.
	failDir := t.TempDir()
	failSt := gridpages.NewStore(failDir, gridpages.StoreOptions{
		SchemaInitializers: []gridv2.SchemaInitializer{
			gridv2.SchemaInitializerFunc(func(context.Context, gridv2.SQLTx) error {
				return errors.New("boom init")
			}),
		},
	})
	if _, err := failSt.ReadWorkspace(ctx); err == nil {
		t.Fatal("expected init failure when SchemaInitializer returns error")
	}
	if _, err := os.Stat(filepath.Join(failDir, "state.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial state.db should be cleaned up on fresh init failure, stat err = %v", err)
	}
}

func TestStore_IncompatibleSchemaFailsClosedWithoutModifyingDB(t *testing.T) {
	ctx := context.Background()
	for _, ver := range []int{1, 2, 4} {
		t.Run(fmt.Sprintf("schema_v%d", ver), func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "state.db")
			rawDB, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatalf("open raw db: %v", err)
			}
			if _, err := rawDB.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`); err != nil {
				t.Fatal(err)
			}
			if _, err := rawDB.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?)`, fmt.Sprintf("%d", ver)); err != nil {
				t.Fatal(err)
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			beforeBytes, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			beforeSum := sha256.Sum256(beforeBytes)

			st := gridpages.NewStore(dir, gridpages.StoreOptions{})
			defer func() { _ = st.Close() }()
			_, err = st.ReadWorkspace(ctx)
			var schemaErr *gridpages.IncompatibleSchemaError
			if !errors.As(err, &schemaErr) {
				t.Fatalf("expected IncompatibleSchemaError for v%d, got %v", ver, err)
			}
			if schemaErr.StoredVersion != ver || schemaErr.SupportedVersion != 3 {
				t.Fatalf("unexpected schema error values: %+v", schemaErr)
			}
			status, apiErr := gridpages.ToAPIError(err)
			if status != http.StatusUpgradeRequired || apiErr.Code != gridv2.ErrCodeIncompatibleSchemaVersion {
				t.Fatalf("ToAPIError = (%d, %+v), want 426 incompatible_schema_version", status, apiErr)
			}

			afterBytes, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if sha256.Sum256(afterBytes) != beforeSum {
				t.Fatalf("incompatible schema v%d state.db was modified on failed open!", ver)
			}
		})
	}
}

func TestStore_CorruptDBRefusedWithoutDestruction(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	garbage := []byte("definitely-not-a-valid-sqlite-database-file")
	if err := os.WriteFile(dbPath, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	st := gridpages.NewStore(dir, gridpages.StoreOptions{})
	defer func() { _ = st.Close() }()

	_, err := st.ReadWorkspace(context.Background())
	var ce *gridpages.CorruptError
	if !errors.As(err, &ce) {
		t.Fatalf("expected CorruptError, got %v", err)
	}
	status, apiErr := gridpages.ToAPIError(err)
	if status != http.StatusInternalServerError || apiErr.Code != gridv2.ErrCodeStoreCorrupt {
		t.Fatalf("ToAPIError = (%d, %+v), want 500 store_corrupt", status, apiErr)
	}
	after, err := os.ReadFile(dbPath)
	if err != nil || string(after) != string(garbage) {
		t.Fatalf("corrupt state.db must not be deleted or modified")
	}
}

func TestStore_IDCollisionRetriesExhaustionAndDurableRetirement(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	hostID := "host_y8m4k2qx7n3p"
	pg1 := "pg_3mx8k4qp9w2d"
	pg2 := "pg_6rv2t8yn4h5c"
	tab1 := "tab_7kf3m9x2qp4d"
	tab2 := "tab_4vn8p2w6ry9z"
	tab3 := "tab_8cj5t3b7hm2e"

	var seqMu sync.Mutex
	queues := map[gridv2.PublicIDKind][]string{
		gridv2.PublicIDHost: {hostID},
		gridv2.PublicIDPage: {pg1, pg1, pg2},       // pg1 collides once -> retries -> pg2
		gridv2.PublicIDTab:  {tab1, tab1, tab2},    // tab1 collides once -> retries -> tab2
	}
	gen := func(kind gridv2.PublicIDKind) (string, error) {
		seqMu.Lock()
		defer seqMu.Unlock()
		q := queues[kind]
		if len(q) == 0 {
			return gridv2.NewPublicID(kind)
		}
		next := q[0]
		queues[kind] = q[1:]
		return next, nil
	}

	st := gridpages.NewStore(dir, gridpages.StoreOptions{
		IDGenerator:              gen,
		MaxIDReservationAttempts: 4,
	})

	// First page gets pg1 & tab1.
	c1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "First",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "First",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/1"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}
	if c1.Page.ID != pg1 || c1.Tab.ID != tab1 {
		t.Fatalf("got (%s, %s), want (%s, %s)", c1.Page.ID, c1.Tab.ID, pg1, tab1)
	}

	// Second page collides on active pg1 and active tab1, then retries and gets pg2 & tab2.
	c2, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: c1.Workspace.Rev,
		Title:       "Second",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Second",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/2"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage 2 (collision retry): %v", err)
	}
	if c2.Page.ID != pg2 || c2.Tab.ID != tab2 {
		t.Fatalf("got (%s, %s), want (%s, %s)", c2.Page.ID, c2.Tab.ID, pg2, tab2)
	}

	// Close tab1 (which also empties and retires pg1).
	closed, _, err := st.CloseTab(ctx, tab1, gridv2.CloseTabReq{ExpectedRev: c2.Workspace.Rev})
	if err != nil {
		t.Fatalf("CloseTab tab1: %v", err)
	}
	if closed.ClosedTabID != tab1 || closed.ClosedPageID != pg1 {
		t.Fatalf("unexpected close resp: %+v", closed)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen Store after restart -> retired tab1 and pg1 MUST STILL be unavailable!
	seqMu.Lock()
	queues[gridv2.PublicIDTab] = []string{tab1, tab1, tab3} // retired tab1 collides twice -> gets tab3
	seqMu.Unlock()

	st2 := gridpages.NewStore(dir, gridpages.StoreOptions{
		IDGenerator:              gen,
		MaxIDReservationAttempts: 4,
	})
	defer func() { _ = st2.Close() }()

	c3, err := st2.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: closed.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pg2},
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabSettings,
			Title:    "Settings",
			Settings: &gridv2.SettingsTabSpec{Section: "hosts"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreateTab after restart with retired collision: %v", err)
	}
	if c3.Tab.ID != tab3 {
		t.Fatalf("got tab %s, want %s (retired %s must never be reused)", c3.Tab.ID, tab3, tab1)
	}

	// Lookup/resolve of retired tab1 reports 404 with retired=true.
	_, err = st2.ResolveTarget(ctx, tab1)
	var nf *gridpages.NotFoundError
	if !errors.As(err, &nf) || !nf.Retired {
		t.Fatalf("ResolveTarget(%s) err = %v, want NotFoundError{Retired: true}", tab1, err)
	}

	// Exhaustion returns ErrIDReservationExhausted -> 500 id_reservation_exhausted and leaves rev intact.
	seqMu.Lock()
	queues[gridv2.PublicIDTab] = []string{tab1, tab2, tab3, tab1}
	seqMu.Unlock()
	_, err = st2.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: c3.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pg2},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Never"},
	}, gridpages.TerminalBinding{})
	if !errors.Is(err, gridv2.ErrIDReservationExhausted) {
		t.Fatalf("expected ErrIDReservationExhausted, got %v", err)
	}
	status, apiErr := gridpages.ToAPIError(err)
	if status != http.StatusInternalServerError || apiErr.Code != gridv2.ErrCodeIDReservationExhausted {
		t.Fatalf("ToAPIError = (%d, %+v), want 500 id_reservation_exhausted", status, apiErr)
	}
	docAfter, err := st2.ReadWorkspace(ctx)
	if err != nil || docAfter.Rev != c3.Workspace.Rev {
		t.Fatalf("exhausted tx must roll back cleanly: rev=%d want %d (err=%v)", docAfter.Rev, c3.Workspace.Rev, err)
	}
}

func TestStore_PlacementSplitMovesCrossHostAndReplay(t *testing.T) {
	ctx := context.Background()
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "aws-01",
		CanonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
	})
	defer func() { _ = st.Close() }()

	// Create solo Page A with a terminal Tab carrying private terminal_id=42, inc=3.
	pA, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		OpID:        "op_create_page_a",
		Title:       "Release",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "Operator",
			Role:      "operator",
			PlanKey:   "shllai:960a9fcf1722",
			PlanIssue: "SHL-204",
			Terminal:  &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"}},
		},
	}, gridpages.TerminalBinding{TerminalID: 42, LastIncarnation: 3})
	if err != nil {
		t.Fatalf("CreatePage A: %v", err)
	}
	if !gridv2.IsSoloPage(pA.Page) {
		t.Fatalf("expected Page A to be solo")
	}
	wantURL := "https://hk-aws-01.bat-ordinal.ts.net/" + pA.Tab.ID
	if pA.Tab.CanonicalURL != wantURL {
		t.Fatalf("canonical_url = %q, want %q", pA.Tab.CanonicalURL, wantURL)
	}

	// Split Operator horizontally to create a Plan Tab on the right pane.
	sp1, err := st.SplitTab(ctx, pA.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: pA.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Ratio:       floatPtr(0.45),
		Focus:       boolPtr(true),
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Plan DAG",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport:   &gridv2.PlanTabViewport{Mode: gridv2.PlanViewportDAG, Zoom: 1.0},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("SplitTab: %v", err)
	}
	if sp1.Selection.FocusedTabID != sp1.Tab.ID {
		t.Fatalf("expected split to focus new Plan Tab %s, got %s", sp1.Tab.ID, sp1.Selection.FocusedTabID)
	}
	if len(sp1.Selection.VisibleTabIDs) != 2 {
		t.Fatalf("expected 2 visible tabs, got %v", sp1.Selection.VisibleTabIDs)
	}

	// Create a second Plan Tab in the focused (right) pane with independent List viewport.
	plan2, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: sp1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementFocused, PageID: pA.Page.ID, Focus: boolPtr(true)},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Plan List",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport:   &gridv2.PlanTabViewport{Mode: gridv2.PlanViewportList, Zoom: 1.25},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreateTab focused plan2: %v", err)
	}

	// Create a background Tab via top_left placement with focus=false -> MUST land in top-left pane (Operator's pane) without stealing focus!
	bgTab, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: plan2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pA.Page.ID, Focus: boolPtr(false)},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Preview",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/preview"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreateTab top_left: %v", err)
	}
	tlPane := gridv2.TopLeftPane(bgTab.Page.Layout)
	if len(tlPane.TabIDs) != 2 || tlPane.TabIDs[0] != pA.Tab.ID || tlPane.TabIDs[1] != bgTab.Tab.ID {
		t.Fatalf("unexpected top-left pane tab_ids: %v", tlPane.TabIDs)
	}
	if bgTab.Selection.FocusedTabID != plan2.Tab.ID {
		t.Fatalf("top_left with focus=false should preserve focus on %s, got %s", plan2.Tab.ID, bgTab.Selection.FocusedTabID)
	}

	// Update weights on root split.
	wResp, err := st.SetSplitWeights(ctx, pA.Page.ID, gridv2.SetSplitWeightsReq{
		ExpectedRev: bgTab.Workspace.Rev,
		Path:        []int{},
		Weights:     []float64{0.6, 0.4},
	})
	if err != nil {
		t.Fatalf("SetSplitWeights: %v", err)
	}
	if wResp.Page.Layout.Weights[0] != 0.6 {
		t.Fatalf("weights = %v, want [0.6 0.4]", wResp.Page.Layout.Weights)
	}

	// Intra-pane reorder via MoveTabPane with index=0 moves bgTab ahead of Operator in top-left pane.
	reordered, err := st.MoveTab(ctx, bgTab.Tab.ID, gridv2.MoveTabReq{
		ExpectedRev: wResp.Workspace.Rev,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MoveTabPane, TargetTabID: pA.Tab.ID, Index: intPtr(0)},
		Focus:       boolPtr(false),
	})
	if err != nil {
		t.Fatalf("MoveTab intra-pane reorder: %v", err)
	}
	tlAfterReorder := gridv2.TopLeftPane(reordered.Workspace.Pages[pA.Page.ID].Layout)
	if len(tlAfterReorder.TabIDs) != 2 || tlAfterReorder.TabIDs[0] != bgTab.Tab.ID || tlAfterReorder.TabIDs[1] != pA.Tab.ID {
		t.Fatalf("unexpected top-left tab_ids after reorder: %v", tlAfterReorder.TabIDs)
	}

	// Cross-host move MUST fail with 422 cross_host_move_forbidden and leave state untouched.
	otherHost := "host_9p3n7xq2k4m8"
	if otherHost == reordered.Workspace.HostID {
		otherHost = "host_2bc4df6gh8jk"
	}
	_, err = st.MoveTab(ctx, pA.Tab.ID, gridv2.MoveTabReq{
		ExpectedRev:  reordered.Workspace.Rev,
		TargetHostID: otherHost,
		Target:       gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage, PageTitle: "Forbidden"},
	})
	var chErr *gridpages.CrossHostMoveError
	if !errors.As(err, &chErr) {
		t.Fatalf("expected CrossHostMoveError, got %v", err)
	}
	status, apiErr := gridpages.ToAPIError(err)
	if status != http.StatusUnprocessableEntity || apiErr.Code != gridv2.ErrCodeCrossHostMoveForbidden {
		t.Fatalf("ToAPIError = (%d, %+v), want 422 cross_host_move_forbidden", status, apiErr)
	}

	// Same-host move of Operator Tab to a new solo Page preserves tab_id, private terminal_id/incarnation, and associations!
	mv1, err := st.MoveTab(ctx, pA.Tab.ID, gridv2.MoveTabReq{
		ExpectedRev:  reordered.Workspace.Rev,
		OpID:         "op_move_operator",
		TargetHostID: reordered.Workspace.HostID,
		Target:       gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage, PageTitle: "Ops"},
		Focus:        boolPtr(true),
	})
	if err != nil {
		t.Fatalf("MoveTab new_page: %v", err)
	}
	if mv1.SourcePageRemoved || mv1.Tab.ID != pA.Tab.ID || mv1.Tab.PageID != mv1.TargetPageID {
		t.Fatalf("unexpected MoveTab result: %+v", mv1)
	}
	if mv1.Tab.Role != "operator" || mv1.Tab.PlanKey != "shllai:960a9fcf1722" || mv1.Tab.PlanIssue != "SHL-204" {
		t.Fatalf("associations lost on move: %+v", mv1.Tab)
	}
	binding, _, err := st.ReadTabTerminalBinding(ctx, pA.Tab.ID)
	if err != nil || binding.TerminalID != 42 || binding.LastIncarnation != 3 {
		t.Fatalf("private terminal binding changed on move: %+v (err=%v)", binding, err)
	}

	// Move Operator back from solo Page "Ops" onto Page A via split_tab -> "Ops" becomes empty, removed, and retired!
	mv2, err := st.MoveTab(ctx, pA.Tab.ID, gridv2.MoveTabReq{
		ExpectedRev: mv1.Workspace.Rev,
		Target: gridv2.TabMoveTarget{
			Mode:        gridv2.MoveSplitTab,
			TargetTabID: sp1.Tab.ID,
			Dir:         gridv2.SplitVertical,
			Side:        gridv2.SplitBefore,
			Ratio:       floatPtr(0.5),
		},
	})
	if err != nil {
		t.Fatalf("MoveTab split_tab: %v", err)
	}
	if !mv2.SourcePageRemoved {
		t.Fatalf("expected emptied source solo page %s to be removed", mv1.TargetPageID)
	}
	retired, err := st.IsIDRetired(ctx, gridv2.PublicIDPage, mv1.TargetPageID)
	if err != nil || !retired {
		t.Fatalf("expected emptied source page %s to be durably retired (retired=%v, err=%v)", mv1.TargetPageID, retired, err)
	}

	// Idempotency replay checked BEFORE CAS: rev has advanced far past 1, yet replaying op_create_page_a succeeds with IdempotentReplay=true!
	replay, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		OpID:        "op_create_page_a",
		Title:       "Release",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "Operator",
			Role:      "operator",
			PlanKey:   "shllai:960a9fcf1722",
			PlanIssue: "SHL-204",
			Terminal:  &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"}},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("idempotent replay failed: %v", err)
	}
	if !replay.IdempotentReplay || replay.Tab.ID != pA.Tab.ID || replay.Page.ID != pA.Page.ID {
		t.Fatalf("unexpected replay response: %+v", replay)
	}

	// Reusing op_create_page_a with a different payload returns 409 idempotency_conflict.
	_, err = st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: mv2.Workspace.Rev,
		OpID:        "op_create_page_a",
		Title:       "Different Title",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Settings"},
	}, gridpages.TerminalBinding{})
	var idemErr *gridpages.IdempotencyConflictError
	if !errors.As(err, &idemErr) {
		t.Fatalf("expected IdempotencyConflictError, got %v", err)
	}

	// CAS conflict without matching op_id returns 409 rev_conflict with current_rev.
	_, err = st.UpdateWorkspace(ctx, gridv2.UpdateWorkspaceReq{
		ExpectedRev: 1,
		Name:        strPtr("stale"),
	})
	var revErr *gridpages.RevConflictError
	if !errors.As(err, &revErr) || revErr.CurrentRev != mv2.Workspace.Rev {
		t.Fatalf("expected RevConflictError(current=%d), got %v", mv2.Workspace.Rev, err)
	}

	// ResolveTarget works for both bare tab_id and exact canonical URL, and rejects wrong origin.
	r1, err := st.ResolveTarget(ctx, pA.Tab.ID)
	if err != nil || r1.TabID != pA.Tab.ID || r1.PageID != pA.Page.ID {
		t.Fatalf("ResolveTarget bare id: %+v, %v", r1, err)
	}
	r2, err := st.ResolveTarget(ctx, wantURL)
	if err != nil || r2.TabID != pA.Tab.ID {
		t.Fatalf("ResolveTarget canonical URL: %+v, %v", r2, err)
	}
	if _, err := st.ResolveTarget(ctx, "https://other.example.org/"+pA.Tab.ID); !errors.Is(err, gridpages.ErrNotFound) {
		t.Fatalf("ResolveTarget wrong origin must return ErrNotFound, got %v", err)
	}
}

func TestStore_TabBindingCleanerAtomicCommitAndRollback(t *testing.T) {
	ctx := context.Background()
	ps := &testPlanStore{}
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		BindingCleaner:     ps,
		SchemaInitializers: []gridv2.SchemaInitializer{ps},
		PlanBindingsReader: ps,
	})
	defer func() { _ = st.Close() }()

	// Create Page with Operator terminal Tab, Worker terminal Tab, and Plan view Tab.
	p1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Plan Page",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Operator", Role: "operator"},
	}, gridpages.TerminalBinding{TerminalID: 101, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	workerResp, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Worker"},
	}, gridpages.TerminalBinding{TerminalID: 102, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	planTabResp, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: workerResp.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Grid Pages",
			Plan:  &gridv2.PlanTabSpec{ProjectRef: "shllai:960a9fcf1722"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}

	// Seed binding with Operator Tab + issue links for Operator and Worker.
	ps.seedBindingAndLink(t, st, "shllai:960a9fcf1722", p1.Tab.ID, "SHL-204", p1.Tab.ID)
	ps.seedBindingAndLink(t, st, "shllai:960a9fcf1722", p1.Tab.ID, "SHL-205", workerResp.Tab.ID)

	// 1. Closing the Plan view Tab leaves plan binding and Operator intact!
	closedPlan, _, err := st.CloseTab(ctx, planTabResp.Tab.ID, gridv2.CloseTabReq{
		ExpectedRev: planTabResp.Workspace.Rev,
	})
	if err != nil {
		t.Fatalf("CloseTab plan view: %v", err)
	}
	if len(closedPlan.BindingCleanup.ClearedOperatorPlanKeys) != 0 || closedPlan.BindingCleanup.DeletedIssueLinks != 0 {
		t.Fatalf("closing plan view tab should not clear operator or issue links: %+v", closedPlan.BindingCleanup)
	}
	if len(closedPlan.Workspace.PlanBindings) != 1 || closedPlan.Workspace.PlanBindings[0].OperatorTabID != p1.Tab.ID {
		t.Fatalf("plan binding or operator changed when closing plan view tab: %+v", closedPlan.Workspace.PlanBindings)
	}

	// 2. Rollback proof: inject cleaner error on Operator Tab close -> entire close rolls back!
	ps.mu.Lock()
	ps.failOnTabID = p1.Tab.ID
	ps.mu.Unlock()
	_, _, err = st.CloseTab(ctx, p1.Tab.ID, gridv2.CloseTabReq{ExpectedRev: closedPlan.Workspace.Rev})
	if err == nil {
		t.Fatal("expected error when TabBindingCleaner fails")
	}
	docAfterFail, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if docAfterFail.Rev != closedPlan.Workspace.Rev {
		t.Fatalf("rev changed on rolled-back close: got %d want %d", docAfterFail.Rev, closedPlan.Workspace.Rev)
	}
	if _, ok := docAfterFail.Tabs[p1.Tab.ID]; !ok {
		t.Fatalf("tab %s disappeared despite cleaner rollback!", p1.Tab.ID)
	}
	if retired, _ := st.IsIDRetired(ctx, gridv2.PublicIDTab, p1.Tab.ID); retired {
		t.Fatalf("tab %s must NOT be retired on rollback", p1.Tab.ID)
	}
	if ps.countIssueLinks(t, st, "shllai:960a9fcf1722") != 2 {
		t.Fatalf("issue links must remain intact after rollback")
	}

	// 3. Rollback proof for ClosePage: inject cleaner failure on the 2nd tab (worker) -> 1st tab's cleanup AND page close BOTH roll back!
	ps.mu.Lock()
	ps.failOnTabID = workerResp.Tab.ID
	ps.mu.Unlock()
	_, _, err = st.ClosePage(ctx, p1.Page.ID, gridv2.ClosePageReq{ExpectedRev: docAfterFail.Rev})
	if err == nil {
		t.Fatal("expected ClosePage failure when 2nd tab cleaner errors")
	}
	docAfterPageFail, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(docAfterPageFail.Pages) != 1 || len(docAfterPageFail.Tabs) != 2 {
		t.Fatalf("ClosePage rollback must preserve page and both tabs: pages=%d tabs=%d", len(docAfterPageFail.Pages), len(docAfterPageFail.Tabs))
	}
	if docAfterPageFail.PlanBindings[0].OperatorTabID != p1.Tab.ID || ps.countIssueLinks(t, st, "shllai:960a9fcf1722") != 2 {
		t.Fatalf("ClosePage rollback must revert 1st tab's binding cleanup too: bindings=%+v links=%d",
			docAfterPageFail.PlanBindings, ps.countIssueLinks(t, st, "shllai:960a9fcf1722"))
	}

	// 4. Clear failure -> CloseTab Operator commits atomically: clears operator_tab_id, deletes ONLY Operator's issue link, preserves Worker's link & plan binding!
	ps.mu.Lock()
	ps.failOnTabID = ""
	ps.mu.Unlock()
	closedOp, closedBinding, err := st.CloseTab(ctx, p1.Tab.ID, gridv2.CloseTabReq{ExpectedRev: docAfterPageFail.Rev})
	if err != nil {
		t.Fatalf("CloseTab operator: %v", err)
	}
	if closedBinding.TerminalID != 101 {
		t.Fatalf("closedBinding = %+v, want TerminalID=101", closedBinding)
	}
	if len(closedOp.BindingCleanup.ClearedOperatorPlanKeys) != 1 || closedOp.BindingCleanup.ClearedOperatorPlanKeys[0] != "shllai:960a9fcf1722" {
		t.Fatalf("unexpected cleared operator plan keys: %+v", closedOp.BindingCleanup)
	}
	if closedOp.BindingCleanup.DeletedIssueLinks != 1 {
		t.Fatalf("deleted_issue_links = %d, want 1", closedOp.BindingCleanup.DeletedIssueLinks)
	}
	if len(closedOp.Workspace.PlanBindings) != 1 || closedOp.Workspace.PlanBindings[0].OperatorTabID != "" {
		t.Fatalf("expected plan binding intact with cleared operator_tab_id: %+v", closedOp.Workspace.PlanBindings)
	}
	if ps.countIssueLinks(t, st, "shllai:960a9fcf1722") != 1 {
		t.Fatalf("expected worker's sibling issue link to remain intact")
	}
}

func TestStore_ConcurrencyRaceCASAndIdempotentReplay(t *testing.T) {
	ctx := context.Background()
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "race-host"})
	defer func() { _ = st.Close() }()

	seed, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Main",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Root"},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}

	const workers = 10
	const opsPerWorker = 5

	var (
		wg          sync.WaitGroup
		createdMu   sync.Mutex
		createdTabs = make(map[string]struct{})
		casRetries  atomic.Int64
	)

	// Concurrent writers using CAS retry loops + concurrent readers.
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			for i := 0; i < opsPerWorker; i++ {
				opID := fmt.Sprintf("op_race_w%d_i%d", workerIdx, i)
				for {
					doc, rerr := st.ReadWorkspace(ctx)
					if rerr != nil {
						t.Errorf("ReadWorkspace: %v", rerr)
						return
					}
					resp, cerr := st.CreateTab(ctx, gridv2.CreateTabReq{
						ExpectedRev: doc.Rev,
						OpID:        opID,
						Placement: gridv2.TabPlacement{
							Mode:   gridv2.PlacementTopLeft,
							PageID: seed.Page.ID,
							Focus:  boolPtr(false),
						},
						Tab: gridv2.NewTabSpec{
							Kind:    gridv2.TabWebview,
							Title:   fmt.Sprintf("W%d-%d", workerIdx, i),
							Webview: &gridv2.WebviewTabSpec{URL: fmt.Sprintf("https://example.org/%d/%d", workerIdx, i)},
						},
					}, gridpages.TerminalBinding{})
					if errors.Is(cerr, gridpages.ErrRevConflict) {
						casRetries.Add(1)
						continue
					}
					if cerr != nil {
						t.Errorf("CreateTab worker %d/%d: %v", workerIdx, i, cerr)
						return
					}
					createdMu.Lock()
					createdTabs[resp.Tab.ID] = struct{}{}
					createdMu.Unlock()
					break
				}
			}
		}(w)
	}

	// Concurrent read storm while writes are running.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 4; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					if _, rerr := st.ReadWorkspace(ctx); rerr != nil {
						t.Errorf("concurrent ReadWorkspace: %v", rerr)
						return
					}
				}
			}
		}()
	}

	wg.Wait()
	close(stopReaders)
	readerWG.Wait()

	finalDoc, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantTabs := 1 + workers*opsPerWorker
	if len(finalDoc.Tabs) != wantTabs {
		t.Fatalf("final tabs = %d, want %d (created=%d, casRetries=%d)", len(finalDoc.Tabs), wantTabs, len(createdTabs), casRetries.Load())
	}
	if finalDoc.Rev != int64(2+workers*opsPerWorker) {
		t.Fatalf("final rev = %d, want %d", finalDoc.Rev, 2+workers*opsPerWorker)
	}

	// Concurrent identical op_id storm: exactly 1 commit, N-1 replays, same Tab ID!
	stormOpID := "op_concurrent_replay_storm"
	stormRev := finalDoc.Rev
	const stormN = 8
	var (
		stormWG  sync.WaitGroup
		stormIDs = make([]string, stormN)
		replays  atomic.Int64
	)
	for i := 0; i < stormN; i++ {
		stormWG.Add(1)
		go func(idx int) {
			defer stormWG.Done()
			resp, err := st.CreateTab(ctx, gridv2.CreateTabReq{
				ExpectedRev: stormRev,
				OpID:        stormOpID,
				Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: seed.Page.ID},
				Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Storm"},
			}, gridpages.TerminalBinding{})
			if err != nil {
				t.Errorf("storm CreateTab[%d]: %v", idx, err)
				return
			}
			stormIDs[idx] = resp.Tab.ID
			if resp.IdempotentReplay {
				replays.Add(1)
			}
		}(i)
	}
	stormWG.Wait()

	sort.Strings(stormIDs)
	if stormIDs[0] == "" || stormIDs[0] != stormIDs[len(stormIDs)-1] {
		t.Fatalf("concurrent op_id storm produced divergent tab IDs: %v", stormIDs)
	}
	if replays.Load() != stormN-1 {
		t.Fatalf("expected %d idempotent replays, got %d", stormN-1, replays.Load())
	}
}

func TestStoreSyncCanonicalOriginLifecycle(t *testing.T) {
	ctx := context.Background()
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "origin-host"})
	t.Cleanup(func() { _ = st.Close() })

	doc0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace initial: %v", err)
	}
	if doc0.CanonicalOrigin != "" {
		t.Fatalf("initial CanonicalOrigin = %q, want empty", doc0.CanonicalOrigin)
	}
	created, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: doc0.Rev,
		Title:       "Work",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Prefs"},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if created.Tab.CanonicalURL != "" {
		t.Fatalf("initial Tab.CanonicalURL = %q, want empty (ID-only)", created.Tab.CanonicalURL)
	}
	rev := created.Workspace.Rev

	// Idempotent empty sync is a strict no-op (does not bump rev).
	changed, err := st.SyncCanonicalOrigin(ctx, "")
	if err != nil || changed {
		t.Fatalf("SyncCanonicalOrigin(empty) = (%v, %v), want (false, nil)", changed, err)
	}
	doc, err := st.ReadWorkspace(ctx)
	if err != nil || doc.Rev != rev {
		t.Fatalf("rev after no-op empty sync = %d, want %d (err=%v)", doc.Rev, rev, err)
	}

	// Enable origin (with normalization of uppercase + :443) -> bumps rev and populates canonical_url.
	changed, err = st.SyncCanonicalOrigin(ctx, "HTTPS://Grid.Example.ORG:443")
	if err != nil || !changed {
		t.Fatalf("SyncCanonicalOrigin(enable) = (%v, %v), want (true, nil)", changed, err)
	}
	doc, err = st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace after enable: %v", err)
	}
	if doc.Rev != rev+1 || doc.CanonicalOrigin != "https://grid.example.org" {
		t.Fatalf("after enable: rev=%d origin=%q", doc.Rev, doc.CanonicalOrigin)
	}
	wantURL := "https://grid.example.org/" + created.Tab.ID
	if got := doc.Tabs[created.Tab.ID].CanonicalURL; got != wantURL {
		t.Fatalf("Tab.CanonicalURL = %q, want %q", got, wantURL)
	}
	if _, err := st.ResolveTarget(ctx, wantURL); err != nil {
		t.Fatalf("ResolveTarget(%q) = %v, want nil", wantURL, err)
	}
	rev = doc.Rev

	// Repeating the same origin (in unnormalized form) is a no-op and does not bump rev.
	changed, err = st.SyncCanonicalOrigin(ctx, "https://grid.example.org")
	if err != nil || changed {
		t.Fatalf("SyncCanonicalOrigin(repeat) = (%v, %v), want (false, nil)", changed, err)
	}
	doc, _ = st.ReadWorkspace(ctx)
	if doc.Rev != rev {
		t.Fatalf("rev bumped on repeat sync: %d != %d", doc.Rev, rev)
	}

	// Invalid origin fails visibly and leaves store untouched.
	if changed, err := st.SyncCanonicalOrigin(ctx, "http://grid.example.org"); err == nil || changed {
		t.Fatalf("SyncCanonicalOrigin(http) = (%v, %v), want error", changed, err)
	}
	doc, _ = st.ReadWorkspace(ctx)
	if doc.Rev != rev || doc.CanonicalOrigin != "https://grid.example.org" {
		t.Fatalf("invalid sync mutated store: rev=%d origin=%q", doc.Rev, doc.CanonicalOrigin)
	}

	// Rename to nondefault port -> bumps rev, resolves new URL, rejects old URL.
	changed, err = st.SyncCanonicalOrigin(ctx, "https://moved.example.org:8443")
	if err != nil || !changed {
		t.Fatalf("SyncCanonicalOrigin(rename) = (%v, %v), want (true, nil)", changed, err)
	}
	doc, _ = st.ReadWorkspace(ctx)
	newURL := "https://moved.example.org:8443/" + created.Tab.ID
	if doc.Rev != rev+1 || doc.CanonicalOrigin != "https://moved.example.org:8443" || doc.Tabs[created.Tab.ID].CanonicalURL != newURL {
		t.Fatalf("after rename: rev=%d origin=%q url=%q", doc.Rev, doc.CanonicalOrigin, doc.Tabs[created.Tab.ID].CanonicalURL)
	}
	if _, err := st.ResolveTarget(ctx, newURL); err != nil {
		t.Fatalf("ResolveTarget(newURL) = %v", err)
	}
	if _, err := st.ResolveTarget(ctx, wantURL); !errors.Is(err, gridpages.ErrNotFound) {
		t.Fatalf("ResolveTarget(oldURL) = %v, want ErrNotFound", err)
	}
	rev = doc.Rev

	// Clear origin -> bumps rev, drops canonical_url, rejects old URL, bare ID still resolves.
	changed, err = st.SyncCanonicalOrigin(ctx, "")
	if err != nil || !changed {
		t.Fatalf("SyncCanonicalOrigin(clear) = (%v, %v), want (true, nil)", changed, err)
	}
	doc, _ = st.ReadWorkspace(ctx)
	if doc.Rev != rev+1 || doc.CanonicalOrigin != "" || doc.Tabs[created.Tab.ID].CanonicalURL != "" {
		t.Fatalf("after clear: rev=%d origin=%q url=%q", doc.Rev, doc.CanonicalOrigin, doc.Tabs[created.Tab.ID].CanonicalURL)
	}
	if _, err := st.ResolveTarget(ctx, newURL); !errors.Is(err, gridpages.ErrNotFound) {
		t.Fatalf("ResolveTarget(old after clear) = %v, want ErrNotFound", err)
	}
	if _, err := st.ResolveTarget(ctx, created.Tab.ID); err != nil {
		t.Fatalf("ResolveTarget(bare ID after clear) = %v", err)
	}
}
