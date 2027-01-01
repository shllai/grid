package gridpages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"grid/internal/gridv2"
)

func defaultTitleForKind(kind gridv2.TabKind) string {
	//exhaustive:enforce
	switch kind {
	case gridv2.TabTerminal:
		return "Terminal"
	case gridv2.TabWebview:
		return "Webview"
	case gridv2.TabPlan:
		return "Plan"
	case gridv2.TabSettings:
		return "Settings"
	}
	return "Tab"
}

func buildTabFromSpec(tabID, pageID, canonicalOrigin string, spec gridv2.NewTabSpec, now time.Time) (gridv2.Tab, error) {
	title := strings.TrimSpace(spec.Title)
	if title == "" && spec.Kind != gridv2.TabTerminal {
		title = defaultTitleForKind(spec.Kind)
	}
	addr, err := gridv2.FormatTabAddress(canonicalOrigin, tabID)
	if err != nil {
		return gridv2.Tab{}, err
	}
	tab := gridv2.Tab{
		ID:           tabID,
		PageID:       pageID,
		Kind:         spec.Kind,
		Title:        title,
		CanonicalURL: addr.CanonicalURL,
		Terminal:     cloneTerminalSpec(spec.Terminal),
		Webview:      cloneWebviewSpec(spec.Webview),
		Plan:         clonePlanSpec(spec.Plan),
		Settings:     cloneSettingsSpec(spec.Settings),
		Tags:         append([]string(nil), spec.Tags...),
		Color:        spec.Color,
		Marker:       spec.Marker,
		Flair:        spec.Flair,
		Note:         cloneTabNote(spec.Note),
		Role:         spec.Role,
		Owner:        spec.Owner,
		AgentPreset:  spec.AgentPreset,
		PlanKey:      spec.PlanKey,
		PlanIssue:    spec.PlanIssue,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := gridv2.ValidateTab(tab, canonicalOrigin); err != nil {
		return gridv2.Tab{}, err
	}
	return tab, nil
}

func cloneTerminalSpec(src *gridv2.TerminalTabSpec) *gridv2.TerminalTabSpec {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Spawn != nil {
		sp := *src.Spawn
		if src.Spawn.Argv != nil {
			sp.Argv = append([]string(nil), src.Spawn.Argv...)
		}
		if src.Spawn.Env != nil {
			sp.Env = make(map[string]string, len(src.Spawn.Env))
			for k, v := range src.Spawn.Env {
				sp.Env[k] = v
			}
		}
		cp.Spawn = &sp
	}
	return &cp
}

func cloneWebviewSpec(src *gridv2.WebviewTabSpec) *gridv2.WebviewTabSpec {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func clonePlanSpec(src *gridv2.PlanTabSpec) *gridv2.PlanTabSpec {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Viewport != nil {
		vp := *src.Viewport
		if src.Viewport.Filters != nil {
			vp.Filters = make(map[string]string, len(src.Viewport.Filters))
			for k, v := range src.Viewport.Filters {
				vp.Filters[k] = v
			}
		}
		cp.Viewport = &vp
	}
	return &cp
}

func cloneSettingsSpec(src *gridv2.SettingsTabSpec) *gridv2.SettingsTabSpec {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func cloneTabNote(src *gridv2.TabNote) *gridv2.TabNote {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func insertPageRowTx(ctx context.Context, tx gridv2.SQLTx, pg gridv2.Page) error {
	layoutBytes, err := json.Marshal(pg.Layout)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO pages (id, title, focused_pane_id, focused_tab_id, layout_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`,
		pg.ID,
		pg.Title,
		pg.FocusedPaneID,
		pg.FocusedTabID,
		string(layoutBytes),
		pg.CreatedAt.UTC().Format(time.RFC3339Nano),
		pg.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func updatePageRowTx(ctx context.Context, tx gridv2.SQLTx, pg gridv2.Page) error {
	layoutBytes, err := json.Marshal(pg.Layout)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE pages
		SET title = ?, focused_pane_id = ?, focused_tab_id = ?, layout_json = ?, updated_at = ?
		WHERE id = ?
	`,
		pg.Title,
		pg.FocusedPaneID,
		pg.FocusedTabID,
		string(layoutBytes),
		pg.UpdatedAt.UTC().Format(time.RFC3339Nano),
		pg.ID,
	)
	return err
}

func insertTabRowTx(ctx context.Context, tx gridv2.SQLTx, tab gridv2.Tab, binding TerminalBinding) error {
	specBytes, err := json.Marshal(extractStoredSpec(tab))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO tabs (id, page_id, kind, title, spec_json, terminal_id, last_incarnation, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		tab.ID,
		tab.PageID,
		tab.Kind.String(),
		tab.Title,
		string(specBytes),
		int64(binding.TerminalID),
		int64(binding.LastIncarnation),
		tab.CreatedAt.UTC().Format(time.RFC3339Nano),
		tab.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func updateTabRowMetadataTx(ctx context.Context, tx gridv2.SQLTx, tab gridv2.Tab) error {
	specBytes, err := json.Marshal(extractStoredSpec(tab))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE tabs
		SET page_id = ?, title = ?, spec_json = ?, updated_at = ?
		WHERE id = ?
	`,
		tab.PageID,
		tab.Title,
		string(specBytes),
		tab.UpdatedAt.UTC().Format(time.RFC3339Nano),
		tab.ID,
	)
	return err
}

func saveWorkspaceRowTx(ctx context.Context, tx gridv2.SQLTx, doc gridv2.WorkspaceDoc, expectedRev int64) error {
	orderBytes, err := json.Marshal(doc.PageOrder)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE workspace
		SET rev = ?, updated_at = ?, name = ?, default_cwd = ?, agent_preset = ?,
		    operator_root = ?, host_operator_tab_id = ?, selected_page_id = ?, page_order_json = ?
		WHERE id = 1 AND rev = ?
	`,
		doc.Rev,
		doc.UpdatedAt.UTC().Format(time.RFC3339Nano),
		doc.Name,
		doc.DefaultCwd,
		doc.AgentPreset,
		doc.OperatorRoot,
		doc.HostOperatorTabID,
		doc.SelectedPageID,
		string(orderBytes),
		expectedRev,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return &RevConflictError{ExpectedRev: expectedRev, CurrentRev: doc.Rev - 1}
	}
	return nil
}

func checkCAS(expectedRev, currentRev int64) error {
	if expectedRev != currentRev {
		return &RevConflictError{ExpectedRev: expectedRev, CurrentRev: currentRev}
	}
	return nil
}

func (s *Store) pageNotFoundTx(ctx context.Context, tx gridv2.SQLTx, pageID string) error {
	retired, _ := isIDRetiredTx(ctx, tx, gridv2.PublicIDPage, pageID)
	return &NotFoundError{Kind: gridv2.PublicIDPage, ID: pageID, Retired: retired}
}

func (s *Store) tabNotFoundTx(ctx context.Context, tx gridv2.SQLTx, tabID string) error {
	retired, _ := isIDRetiredTx(ctx, tx, gridv2.PublicIDTab, tabID)
	return &NotFoundError{Kind: gridv2.PublicIDTab, ID: tabID, Retired: retired}
}

// UpdateWorkspace updates host Workspace metadata with CAS and idempotent op_id.
func (s *Store) UpdateWorkspace(ctx context.Context, req gridv2.UpdateWorkspaceReq) (gridv2.WorkspaceMutationResp, error) {
	digest, err := DigestOperation("workspace.update", "", req)
	if err != nil {
		return gridv2.WorkspaceMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.WorkspaceMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		if req.Name != nil {
			doc.Name = *req.Name
		}
		if req.DefaultCwd != nil {
			doc.DefaultCwd = *req.DefaultCwd
		}
		if req.AgentPreset != nil {
			doc.AgentPreset = *req.AgentPreset
		}
		if req.OperatorRoot != nil {
			doc.OperatorRoot = *req.OperatorRoot
		}

		now := s.nowUTC()
		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.WorkspaceMutationResp{
			Workspace: doc,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// SetHostOperator assigns or clears (operator_tab_id == "") the optional Host
// Operator terminal Tab on the host Workspace inside an atomic IMMEDIATE tx.
func (s *Store) SetHostOperator(ctx context.Context, req gridv2.SetHostOperatorReq) (gridv2.SetHostOperatorResp, error) {
	if req.ExpectedRev < 1 {
		return gridv2.SetHostOperatorResp{}, fmt.Errorf("%w: expected_rev must be >= 1, got %d", ErrValidation, req.ExpectedRev)
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.SetHostOperatorResp{}, err
		}
	}
	if req.OperatorTabID != "" {
		if err := gridv2.ValidateTabID(req.OperatorTabID); err != nil {
			return gridv2.SetHostOperatorResp{}, err
		}
	}
	if req.ExpectedOperatorTabID != nil && *req.ExpectedOperatorTabID != "" {
		if err := gridv2.ValidateTabID(*req.ExpectedOperatorTabID); err != nil {
			return gridv2.SetHostOperatorResp{}, err
		}
	}
	if req.TargetHostID != "" {
		if err := gridv2.ValidateHostID(req.TargetHostID); err != nil {
			return gridv2.SetHostOperatorResp{}, err
		}
	}

	digest, err := DigestOperation("workspace.operator", "", req)
	if err != nil {
		return gridv2.SetHostOperatorResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.SetHostOperatorResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if req.TargetHostID != "" && req.TargetHostID != doc.HostID {
			return &ForeignTabError{
				HostID:       doc.HostID,
				TargetHostID: req.TargetHostID,
				TabID:        req.OperatorTabID,
			}
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}
		if req.ExpectedOperatorTabID != nil && *req.ExpectedOperatorTabID != doc.HostOperatorTabID {
			return &RevConflictError{
				ExpectedRev: req.ExpectedRev,
				CurrentRev:  doc.Rev,
				Detail:      fmt.Sprintf("host operator_tab_id conflict: expected %q, current is %q", *req.ExpectedOperatorTabID, doc.HostOperatorTabID),
			}
		}

		if req.OperatorTabID != "" {
			tab, ok := doc.Tabs[req.OperatorTabID]
			if !ok {
				return s.tabNotFoundTx(ctx, tx, req.OperatorTabID)
			}
			if tab.Kind != gridv2.TabTerminal {
				return fmt.Errorf("%w: host operator tab %s must be kind terminal, got %s", ErrValidation, req.OperatorTabID, tab.Kind)
			}
		}

		prevOp := doc.HostOperatorTabID
		doc.HostOperatorTabID = req.OperatorTabID

		now := s.nowUTC()
		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		var previous string
		if prevOp != "" && prevOp != req.OperatorTabID {
			previous = prevOp
		}
		resp = gridv2.SetHostOperatorResp{
			Workspace:             doc,
			Selection:             gridv2.DeriveSelection(doc),
			PreviousOperatorTabID: previous,
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// Select updates host-scoped Page and/or Tab selection with CAS and idempotent op_id.
func (s *Store) Select(ctx context.Context, req gridv2.SelectReq) (gridv2.WorkspaceMutationResp, error) {
	if req.PageID == "" && req.TabID == "" {
		return gridv2.WorkspaceMutationResp{}, fmt.Errorf("%w: select requires page_id or tab_id", ErrValidation)
	}
	if req.PageID != "" {
		if err := gridv2.ValidatePageID(req.PageID); err != nil {
			return gridv2.WorkspaceMutationResp{}, err
		}
	}
	if req.TabID != "" {
		if err := gridv2.ValidateTabID(req.TabID); err != nil {
			return gridv2.WorkspaceMutationResp{}, err
		}
	}

	digest, err := DigestOperation("workspace.select", "", req)
	if err != nil {
		return gridv2.WorkspaceMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.WorkspaceMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		now := s.nowUTC()
		if req.TabID != "" {
			tab, ok := doc.Tabs[req.TabID]
			if !ok {
				return s.tabNotFoundTx(ctx, tx, req.TabID)
			}
			if req.PageID != "" && tab.PageID != req.PageID {
				return fmt.Errorf("%w: tab %s belongs to page %s, not %s", ErrValidation, req.TabID, tab.PageID, req.PageID)
			}
			pg := doc.Pages[tab.PageID]
			pane := gridv2.FindPaneByTab(pg.Layout, tab.ID)
			if pane == nil {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("tab %s missing from page %s layout", tab.ID, pg.ID)}
			}
			pane.ActiveTabID = tab.ID
			pg.FocusedPaneID = pane.ID
			pg.FocusedTabID = tab.ID
			pg.UpdatedAt = now
			doc.Pages[pg.ID] = pg
			doc.SelectedPageID = pg.ID
			if err := updatePageRowTx(ctx, tx, pg); err != nil {
				return err
			}
		} else {
			if _, ok := doc.Pages[req.PageID]; !ok {
				return s.pageNotFoundTx(ctx, tx, req.PageID)
			}
			doc.SelectedPageID = req.PageID
		}

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.WorkspaceMutationResp{
			Workspace: doc,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// CreatePage creates a new solo Page with one initial Tab in one ACID transaction.
// terminalBinding is non-zero only when Service pre-spawned a terminal PTY.
func (s *Store) CreatePage(ctx context.Context, req gridv2.CreatePageReq, terminalBinding TerminalBinding) (gridv2.CreatePageResp, error) {
	if err := gridv2.ValidateNewTabSpec(req.Tab); err != nil {
		return gridv2.CreatePageResp{}, err
	}
	digest, err := DigestOperation("page.create", "", req)
	if err != nil {
		return gridv2.CreatePageResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.CreatePageResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		pageID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDPage, s, s.allocateOpts()...)
		if err != nil {
			return err
		}
		tabID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDTab, s, s.allocateOpts()...)
		if err != nil {
			return err
		}
		paneID, err := gridv2.NewPaneID()
		if err != nil {
			return err
		}

		now := s.nowUTC()
		pageTitle := strings.TrimSpace(req.Title)

		tab, err := buildTabFromSpec(tabID, pageID, doc.CanonicalOrigin, req.Tab, now)
		if err != nil {
			return err
		}
		pg := gridv2.Page{
			ID:            pageID,
			Title:         pageTitle,
			FocusedPaneID: paneID,
			FocusedTabID:  tabID,
			Layout: &gridv2.LayoutNode{
				Type:        gridv2.LayoutPane,
				ID:          paneID,
				ActiveTabID: tabID,
				TabIDs:      []string{tabID},
			},
			CreatedAt: now,
			UpdatedAt: now,
		}

		doc.PageOrder = append(doc.PageOrder, pageID)
		doc.Pages[pageID] = pg
		doc.Tabs[tabID] = tab

		shouldSelect := req.Select == nil || *req.Select
		if shouldSelect || doc.SelectedPageID == "" {
			doc.SelectedPageID = pageID
		}

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}

		if err := insertPageRowTx(ctx, tx, pg); err != nil {
			return err
		}
		if err := insertTabRowTx(ctx, tx, tab, terminalBinding); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.CreatePageResp{
			Workspace: doc,
			Page:      pg,
			Tab:       tab,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// ReorderPages reorders workspace.page_order (exact permutation of all pg_<12> IDs).
func (s *Store) ReorderPages(ctx context.Context, req gridv2.ReorderPagesReq) (gridv2.WorkspaceMutationResp, error) {
	digest, err := DigestOperation("pages.order", "", req)
	if err != nil {
		return gridv2.WorkspaceMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.WorkspaceMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		if len(req.PageOrder) != len(doc.Pages) {
			return fmt.Errorf("%w: page_order length %d != %d existing pages", ErrValidation, len(req.PageOrder), len(doc.Pages))
		}
		seen := make(map[string]struct{}, len(req.PageOrder))
		for _, id := range req.PageOrder {
			if err := gridv2.ValidatePageID(id); err != nil {
				return err
			}
			if _, dup := seen[id]; dup {
				return fmt.Errorf("%w: duplicate page_id %q in page_order", ErrValidation, id)
			}
			if _, exists := doc.Pages[id]; !exists {
				return s.pageNotFoundTx(ctx, tx, id)
			}
			seen[id] = struct{}{}
		}

		now := s.nowUTC()
		doc.PageOrder = append([]string(nil), req.PageOrder...)
		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.WorkspaceMutationResp{
			Workspace: doc,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// UpdatePage updates Page metadata with CAS and idempotent op_id.
func (s *Store) UpdatePage(ctx context.Context, pageID string, req gridv2.UpdatePageReq) (gridv2.PageMutationResp, error) {
	if err := gridv2.ValidatePageID(pageID); err != nil {
		return gridv2.PageMutationResp{}, err
	}
	digest, err := DigestOperation("page.update", pageID, req)
	if err != nil {
		return gridv2.PageMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.PageMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		pg, ok := doc.Pages[pageID]
		if !ok {
			return s.pageNotFoundTx(ctx, tx, pageID)
		}

		now := s.nowUTC()
		if req.Title != nil {
			pg.Title = strings.TrimSpace(*req.Title)
		}
		pg.UpdatedAt = now
		doc.Pages[pageID] = pg

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := updatePageRowTx(ctx, tx, pg); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.PageMutationResp{
			Workspace: doc,
			Page:      pg,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// SetSplitWeights updates split weights along the child-index path on pageID.
func (s *Store) SetSplitWeights(ctx context.Context, pageID string, req gridv2.SetSplitWeightsReq) (gridv2.PageMutationResp, error) {
	if err := gridv2.ValidatePageID(pageID); err != nil {
		return gridv2.PageMutationResp{}, err
	}
	digest, err := DigestOperation("page.weights", pageID, req)
	if err != nil {
		return gridv2.PageMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.PageMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		pg, ok := doc.Pages[pageID]
		if !ok {
			return s.pageNotFoundTx(ctx, tx, pageID)
		}
		if err := setSplitWeightsAtPath(pg.Layout, req.Path, req.Weights); err != nil {
			return err
		}

		now := s.nowUTC()
		pg.UpdatedAt = now
		doc.Pages[pageID] = pg

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := updatePageRowTx(ctx, tx, pg); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.PageMutationResp{
			Workspace: doc,
			Page:      pg,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// CreateTab creates a new Tab using Placement (solo, top_left, focused, or tab_pane).
func (s *Store) CreateTab(ctx context.Context, req gridv2.CreateTabReq, terminalBinding TerminalBinding) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidatePlacement(req.Placement); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if err := gridv2.ValidateNewTabSpec(req.Tab); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	digest, err := DigestOperation("tab.create", "", req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.TabMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		now := s.nowUTC()
		shouldFocus := req.Placement.Focus == nil || *req.Placement.Focus

		var (
			targetPage  gridv2.Page
			tab         gridv2.Tab
			createdPage bool
		)

		//exhaustive:enforce
		switch req.Placement.Mode {
		case gridv2.PlacementSolo:
			pageID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDPage, s, s.allocateOpts()...)
			if err != nil {
				return err
			}
			tabID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDTab, s, s.allocateOpts()...)
			if err != nil {
				return err
			}
			paneID, err := gridv2.NewPaneID()
			if err != nil {
				return err
			}
			pageTitle := strings.TrimSpace(req.Placement.PageTitle)
			tab, err = buildTabFromSpec(tabID, pageID, doc.CanonicalOrigin, req.Tab, now)
			if err != nil {
				return err
			}
			targetPage = gridv2.Page{
				ID:            pageID,
				Title:         pageTitle,
				FocusedPaneID: paneID,
				FocusedTabID:  tabID,
				Layout: &gridv2.LayoutNode{
					Type:        gridv2.LayoutPane,
					ID:          paneID,
					ActiveTabID: tabID,
					TabIDs:      []string{tabID},
				},
				CreatedAt: now,
				UpdatedAt: now,
			}
			doc.PageOrder = append(doc.PageOrder, pageID)
			doc.Pages[pageID] = targetPage
			doc.Tabs[tabID] = tab
			if shouldFocus || doc.SelectedPageID == "" {
				doc.SelectedPageID = pageID
			}
			createdPage = true

		case gridv2.PlacementTopLeft:
			pg, ok := doc.Pages[req.Placement.PageID]
			if !ok {
				return s.pageNotFoundTx(ctx, tx, req.Placement.PageID)
			}
			pane := gridv2.TopLeftPane(pg.Layout)
			if pane == nil {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("page %s has no top-left pane", pg.ID)}
			}
			tabID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDTab, s, s.allocateOpts()...)
			if err != nil {
				return err
			}
			tab, err = buildTabFromSpec(tabID, pg.ID, doc.CanonicalOrigin, req.Tab, now)
			if err != nil {
				return err
			}
			pane.TabIDs = insertTabIDAt(pane.TabIDs, tabID, req.Placement.Index)
			if shouldFocus {
				pane.ActiveTabID = tabID
				pg.FocusedPaneID = pane.ID
				pg.FocusedTabID = tabID
				doc.SelectedPageID = pg.ID
			}
			pg.UpdatedAt = now
			doc.Pages[pg.ID] = pg
			doc.Tabs[tabID] = tab
			targetPage = pg

		case gridv2.PlacementFocused:
			pageID := req.Placement.PageID
			if pageID == "" {
				pageID = doc.SelectedPageID
			}
			if pageID == "" {
				return &NotFoundError{Kind: gridv2.PublicIDPage, Detail: "no selected page exists on host"}
			}
			pg, ok := doc.Pages[pageID]
			if !ok {
				return s.pageNotFoundTx(ctx, tx, pageID)
			}
			pane := gridv2.FindPaneByID(pg.Layout, pg.FocusedPaneID)
			if pane == nil {
				pane = gridv2.TopLeftPane(pg.Layout)
			}
			if pane == nil {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("page %s has no pane", pg.ID)}
			}
			tabID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDTab, s, s.allocateOpts()...)
			if err != nil {
				return err
			}
			tab, err = buildTabFromSpec(tabID, pg.ID, doc.CanonicalOrigin, req.Tab, now)
			if err != nil {
				return err
			}
			pane.TabIDs = insertTabIDAt(pane.TabIDs, tabID, req.Placement.Index)
			if shouldFocus {
				pane.ActiveTabID = tabID
				pg.FocusedPaneID = pane.ID
				pg.FocusedTabID = tabID
				doc.SelectedPageID = pg.ID
			}
			pg.UpdatedAt = now
			doc.Pages[pg.ID] = pg
			doc.Tabs[tabID] = tab
			targetPage = pg

		case gridv2.PlacementTabPane:
			anchor, ok := doc.Tabs[req.Placement.AnchorTabID]
			if !ok {
				return s.tabNotFoundTx(ctx, tx, req.Placement.AnchorTabID)
			}
			pg := doc.Pages[anchor.PageID]
			pane := gridv2.FindPaneByTab(pg.Layout, anchor.ID)
			if pane == nil {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("anchor tab %s missing from page %s layout", anchor.ID, pg.ID)}
			}
			tabID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDTab, s, s.allocateOpts()...)
			if err != nil {
				return err
			}
			tab, err = buildTabFromSpec(tabID, pg.ID, doc.CanonicalOrigin, req.Tab, now)
			if err != nil {
				return err
			}
			pane.TabIDs = insertTabIDAt(pane.TabIDs, tabID, req.Placement.Index)
			if shouldFocus {
				pane.ActiveTabID = tabID
				pg.FocusedPaneID = pane.ID
				pg.FocusedTabID = tabID
				doc.SelectedPageID = pg.ID
			}
			pg.UpdatedAt = now
			doc.Pages[pg.ID] = pg
			doc.Tabs[tabID] = tab
			targetPage = pg
		}

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}

		if createdPage {
			if err := insertPageRowTx(ctx, tx, targetPage); err != nil {
				return err
			}
		} else {
			if err := updatePageRowTx(ctx, tx, targetPage); err != nil {
				return err
			}
		}
		if err := insertTabRowTx(ctx, tx, tab, terminalBinding); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.TabMutationResp{
			Workspace: doc,
			Page:      targetPage,
			Tab:       tab,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// UpdateTab performs a partial-merge update on mutable Tab metadata and
// kind-specific fields. Tab.Kind is immutable.
func (s *Store) UpdateTab(ctx context.Context, tabID string, req gridv2.UpdateTabReq) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	digest, err := DigestOperation("tab.update", tabID, req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.TabMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		tab, ok := doc.Tabs[tabID]
		if !ok {
			return s.tabNotFoundTx(ctx, tx, tabID)
		}

		if req.Title != nil {
			tab.Title = strings.TrimSpace(*req.Title)
		}
		if req.Tags != nil {
			for _, tag := range *req.Tags {
				if err := gridv2.ValidateTag(tag); err != nil {
					return err
				}
			}
			tab.Tags = append([]string(nil), (*req.Tags)...)
		}
		if req.Color != nil {
			tab.Color = *req.Color
		}
		if req.Marker != nil {
			tab.Marker = *req.Marker
		}
		if req.Flair != nil {
			tab.Flair = *req.Flair
		}
		if req.ClearNote {
			tab.Note = nil
		} else if req.Note != nil {
			tab.Note = cloneTabNote(req.Note)
		}
		if req.WebviewURL != nil {
			if tab.Kind != gridv2.TabWebview {
				return fmt.Errorf("%w: webview_url can only update webview tabs (got %s)", ErrValidation, tab.Kind)
			}
			if tab.Webview == nil {
				tab.Webview = &gridv2.WebviewTabSpec{}
			}
			tab.Webview.URL = *req.WebviewURL
		}
		if req.Viewport != nil {
			if tab.Kind != gridv2.TabPlan {
				return fmt.Errorf("%w: viewport can only update plan tabs (got %s)", ErrValidation, tab.Kind)
			}
			if tab.Plan == nil {
				return fmt.Errorf("%w: plan tab %s missing plan spec", ErrValidation, tab.ID)
			}
			vp := *req.Viewport
			if req.Viewport.Filters != nil {
				vp.Filters = make(map[string]string, len(req.Viewport.Filters))
				for k, v := range req.Viewport.Filters {
					vp.Filters[k] = v
				}
			}
			tab.Plan.Viewport = &vp
		}
		if req.Section != nil {
			if tab.Kind != gridv2.TabSettings {
				return fmt.Errorf("%w: section can only update settings tabs (got %s)", ErrValidation, tab.Kind)
			}
			if tab.Settings == nil {
				tab.Settings = &gridv2.SettingsTabSpec{}
			}
			tab.Settings.Section = *req.Section
		}

		now := s.nowUTC()
		tab.UpdatedAt = now
		if err := gridv2.ValidateTab(tab, doc.CanonicalOrigin); err != nil {
			return err
		}
		doc.Tabs[tabID] = tab
		pg := doc.Pages[tab.PageID]

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := updateTabRowMetadataTx(ctx, tx, tab); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.TabMutationResp{
			Workspace: doc,
			Page:      pg,
			Tab:       tab,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// SplitTab splits the Pane containing anchorTabID along req.Dir and places a
// newly created Tab into the sibling Pane.
func (s *Store) SplitTab(ctx context.Context, anchorTabID string, req gridv2.SplitTabReq, terminalBinding TerminalBinding) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidateTabID(anchorTabID); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if _, err := gridv2.ParseSplitDir(string(req.Dir)); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	side := req.Side
	if side == "" {
		side = gridv2.SplitAfter
	} else if _, err := gridv2.ParseSplitSide(string(side)); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	ratio := 0.5
	if req.Ratio != nil {
		ratio = *req.Ratio
		if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 || ratio >= 1 {
			return gridv2.TabMutationResp{}, fmt.Errorf("%w: split ratio %v must be in (0, 1)", ErrValidation, ratio)
		}
	}
	if err := gridv2.ValidateNewTabSpec(req.Tab); err != nil {
		return gridv2.TabMutationResp{}, err
	}

	digest, err := DigestOperation("tab.split", anchorTabID, req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.TabMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		anchor, ok := doc.Tabs[anchorTabID]
		if !ok {
			return s.tabNotFoundTx(ctx, tx, anchorTabID)
		}
		pg := doc.Pages[anchor.PageID]
		anchorPane := gridv2.FindPaneByTab(pg.Layout, anchor.ID)
		if anchorPane == nil {
			return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("anchor tab %s missing from page %s layout", anchor.ID, pg.ID)}
		}

		tabID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDTab, s, s.allocateOpts()...)
		if err != nil {
			return err
		}
		newPaneID, err := gridv2.NewPaneID()
		if err != nil {
			return err
		}

		now := s.nowUTC()
		tab, err := buildTabFromSpec(tabID, pg.ID, doc.CanonicalOrigin, req.Tab, now)
		if err != nil {
			return err
		}
		newPane := &gridv2.LayoutNode{
			Type:        gridv2.LayoutPane,
			ID:          newPaneID,
			ActiveTabID: tabID,
			TabIDs:      []string{tabID},
		}

		nextRoot, replaced := splitPaneNode(pg.Layout, anchorPane.ID, req.Dir, side, ratio, newPane)
		if !replaced {
			return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("failed to split pane %s", anchorPane.ID)}
		}
		pg.Layout = nextRoot
		shouldFocus := req.Focus == nil || *req.Focus
		if shouldFocus {
			pg.FocusedPaneID = newPaneID
			pg.FocusedTabID = tabID
			doc.SelectedPageID = pg.ID
		}
		pg.UpdatedAt = now
		doc.Pages[pg.ID] = pg
		doc.Tabs[tabID] = tab

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := updatePageRowTx(ctx, tx, pg); err != nil {
			return err
		}
		if err := insertTabRowTx(ctx, tx, tab, terminalBinding); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.TabMutationResp{
			Workspace: doc,
			Page:      pg,
			Tab:       tab,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// MoveTab atomically moves tabID within the same host Workspace.
// Cross-host moves (target_host_id != host_id) are rejected with *CrossHostMoveError.
// Moves change layout only: tab_<12>, private terminal_id/last_incarnation,
// and all associations remain untouched.
func (s *Store) MoveTab(ctx context.Context, tabID string, req gridv2.MoveTabReq) (gridv2.MoveTabResp, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.MoveTabResp{}, err
	}
	if req.TargetHostID != "" {
		if err := gridv2.ValidateHostID(req.TargetHostID); err != nil {
			return gridv2.MoveTabResp{}, err
		}
	}
	if err := gridv2.ValidateMoveTarget(req.Target); err != nil {
		return gridv2.MoveTabResp{}, err
	}
	if req.Target.Mode == gridv2.MoveSplitTab && req.Target.TargetTabID == tabID {
		return gridv2.MoveTabResp{}, fmt.Errorf("%w: cannot split tab %s relative to itself", ErrValidation, tabID)
	}

	digest, err := DigestOperation("tab.move", tabID, req)
	if err != nil {
		return gridv2.MoveTabResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.MoveTabResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		// Reject cross-host moves before CAS so callers get 422 cross_host_move_forbidden clearly.
		if req.TargetHostID != "" && req.TargetHostID != doc.HostID {
			return &CrossHostMoveError{
				HostID:       doc.HostID,
				TargetHostID: req.TargetHostID,
				TabID:        tabID,
			}
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		tab, ok := doc.Tabs[tabID]
		if !ok {
			return s.tabNotFoundTx(ctx, tx, tabID)
		}

		now := s.nowUTC()
		sourcePageID := tab.PageID
		sourcePage := doc.Pages[sourcePageID]
		sourcePane := gridv2.FindPaneByTab(sourcePage.Layout, tabID)
		if sourcePane == nil {
			return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("tab %s missing from page %s layout", tabID, sourcePageID)}
		}

		var (
			targetPageID      string
			targetPane        *gridv2.LayoutNode
			sourcePageRemoved bool
			createdTargetPage bool
			createdTargetPane bool
			modifiedPages     = make(map[string]struct{})
		)

		detachFromSource := func() error {
			nextRoot, removed, _ := removeTabFromTree(sourcePage.Layout, tabID)
			if !removed {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("failed to detach tab %s from page %s", tabID, sourcePageID)}
			}
			if nextRoot == nil {
				delete(doc.Pages, sourcePageID)
				doc.PageOrder, _ = removePageFromOrder(doc.PageOrder, sourcePageID)
				sourcePageRemoved = true
				return nil
			}
			sourcePage.Layout = nextRoot
			repairPageFocus(&sourcePage)
			sourcePage.UpdatedAt = now
			doc.Pages[sourcePageID] = sourcePage
			modifiedPages[sourcePageID] = struct{}{}
			return nil
		}

		//exhaustive:enforce
		switch req.Target.Mode {
		case gridv2.MoveNewPage:
			newPageID, err := gridv2.AllocateID(ctx, tx, gridv2.PublicIDPage, s, s.allocateOpts()...)
			if err != nil {
				return err
			}
			newPaneID, err := gridv2.NewPaneID()
			if err != nil {
				return err
			}
			if err := detachFromSource(); err != nil {
				return err
			}
			pageTitle := strings.TrimSpace(req.Target.PageTitle)
			targetPane = &gridv2.LayoutNode{
				Type:        gridv2.LayoutPane,
				ID:          newPaneID,
				ActiveTabID: tabID,
				TabIDs:      []string{tabID},
			}
			newPage := gridv2.Page{
				ID:            newPageID,
				Title:         pageTitle,
				FocusedPaneID: newPaneID,
				FocusedTabID:  tabID,
				Layout:        targetPane,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			doc.PageOrder = append(doc.PageOrder, newPageID)
			doc.Pages[newPageID] = newPage
			targetPageID = newPageID
			createdTargetPage = true
			createdTargetPane = true

		case gridv2.MovePageTopLeft:
			if _, ok := doc.Pages[req.Target.TargetPageID]; !ok {
				return s.pageNotFoundTx(ctx, tx, req.Target.TargetPageID)
			}
			targetPageID = req.Target.TargetPageID
			if targetPageID == sourcePageID && gridv2.TopLeftPane(sourcePage.Layout) == sourcePane {
				if err := reorderTabInPane(sourcePane, tabID, req.Target.Index); err != nil {
					return err
				}
				targetPane = sourcePane
				sourcePage.UpdatedAt = now
				doc.Pages[sourcePageID] = sourcePage
				modifiedPages[sourcePageID] = struct{}{}
			} else {
				if err := detachFromSource(); err != nil {
					return err
				}
				tp := doc.Pages[targetPageID]
				tl := gridv2.TopLeftPane(tp.Layout)
				if tl == nil {
					return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("target page %s has no top-left pane", targetPageID)}
				}
				tl.TabIDs = insertTabIDAt(tl.TabIDs, tabID, req.Target.Index)
				targetPane = tl
				tp.UpdatedAt = now
				doc.Pages[targetPageID] = tp
				modifiedPages[targetPageID] = struct{}{}
			}

		case gridv2.MoveTabPane:
			destTab, ok := doc.Tabs[req.Target.TargetTabID]
			if !ok {
				return s.tabNotFoundTx(ctx, tx, req.Target.TargetTabID)
			}
			targetPageID = destTab.PageID
			destPage := doc.Pages[targetPageID]
			destPane := gridv2.FindPaneByTab(destPage.Layout, destTab.ID)
			if destPane == nil {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("target tab %s missing from page %s layout", destTab.ID, targetPageID)}
			}
			if targetPageID == sourcePageID && destPane.ID == sourcePane.ID {
				if err := reorderTabInPane(sourcePane, tabID, req.Target.Index); err != nil {
					return err
				}
				targetPane = sourcePane
				sourcePage.UpdatedAt = now
				doc.Pages[sourcePageID] = sourcePage
				modifiedPages[sourcePageID] = struct{}{}
			} else {
				if err := detachFromSource(); err != nil {
					return err
				}
				tp := doc.Pages[targetPageID]
				dp := gridv2.FindPaneByTab(tp.Layout, destTab.ID)
				if dp == nil {
					return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("target tab %s missing after detach", destTab.ID)}
				}
				dp.TabIDs = insertTabIDAt(dp.TabIDs, tabID, req.Target.Index)
				targetPane = dp
				tp.UpdatedAt = now
				doc.Pages[targetPageID] = tp
				modifiedPages[targetPageID] = struct{}{}
			}

		case gridv2.MoveSplitTab:
			destTab, ok := doc.Tabs[req.Target.TargetTabID]
			if !ok {
				return s.tabNotFoundTx(ctx, tx, req.Target.TargetTabID)
			}
			targetPageID = destTab.PageID
			if err := detachFromSource(); err != nil {
				return err
			}
			tp := doc.Pages[targetPageID]
			dp := gridv2.FindPaneByTab(tp.Layout, destTab.ID)
			if dp == nil {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("target tab %s missing after detach", destTab.ID)}
			}
			newPaneID, err := gridv2.NewPaneID()
			if err != nil {
				return err
			}
			side := req.Target.Side
			if side == "" {
				side = gridv2.SplitAfter
			}
			ratio := 0.5
			if req.Target.Ratio != nil {
				ratio = *req.Target.Ratio
			}
			targetPane = &gridv2.LayoutNode{
				Type:        gridv2.LayoutPane,
				ID:          newPaneID,
				ActiveTabID: tabID,
				TabIDs:      []string{tabID},
			}
			nextRoot, ok := splitPaneNode(tp.Layout, dp.ID, req.Target.Dir, side, ratio, targetPane)
			if !ok {
				return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("failed to split pane %s", dp.ID)}
			}
			tp.Layout = nextRoot
			tp.UpdatedAt = now
			doc.Pages[targetPageID] = tp
			modifiedPages[targetPageID] = struct{}{}
			createdTargetPane = true
		}

		tab.PageID = targetPageID
		tab.UpdatedAt = now
		doc.Tabs[tabID] = tab

		shouldFocus := req.Focus == nil || *req.Focus
		tp := doc.Pages[targetPageID]
		if shouldFocus {
			targetPane.ActiveTabID = tabID
			tp.FocusedPaneID = targetPane.ID
			tp.FocusedTabID = tabID
			doc.Pages[targetPageID] = tp
			doc.SelectedPageID = targetPageID
		} else {
			if createdTargetPane {
				targetPane.ActiveTabID = tabID
			}
			if sourcePageRemoved && doc.SelectedPageID == sourcePageID {
				doc.SelectedPageID = targetPageID
			}
		}

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}

		// Persist SQL changes in foreign-key-safe order:
		// 1. Insert new target page (if any) BEFORE moving tab row to it.
		if createdTargetPage {
			if err := insertPageRowTx(ctx, tx, doc.Pages[targetPageID]); err != nil {
				return err
			}
		}
		// 2. Update tab.page_id (preserving private terminal_id & last_incarnation).
		if _, err := tx.ExecContext(ctx,
			`UPDATE tabs SET page_id = ?, updated_at = ? WHERE id = ?`,
			tab.PageID, tab.UpdatedAt.UTC().Format(time.RFC3339Nano), tab.ID,
		); err != nil {
			return err
		}
		// 3. Update modified existing pages.
		for pgID := range modifiedPages {
			if pgID == targetPageID && createdTargetPage {
				continue
			}
			if err := updatePageRowTx(ctx, tx, doc.Pages[pgID]); err != nil {
				return err
			}
		}
		// 4. Delete and durably retire emptied source page AFTER tab moved off it.
		if sourcePageRemoved {
			if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE id = ?`, sourcePageID); err != nil {
				return err
			}
			if err := s.RetireIDTx(ctx, tx, gridv2.PublicIDPage, sourcePageID); err != nil {
				return err
			}
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.MoveTabResp{
			Workspace:         doc,
			SourcePageID:      sourcePageID,
			SourcePageRemoved: sourcePageRemoved,
			TargetPageID:      targetPageID,
			Tab:               tab,
			Selection:         gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// CloseTab atomically invokes TabBindingCleaner.CleanupTabBindingsTx, removes
// tabID (and its Page if that was the last Tab on the Page), and durably
// retires the closed ID(s). Returns the closed Tab's private TerminalBinding
// (non-zero only for terminal Tabs) so Service can terminate ONLY that PTY
// after commit. On idempotent replay, returned TerminalBinding is zero so
// side effects never re-execute.
func (s *Store) CloseTab(ctx context.Context, tabID string, req gridv2.CloseTabReq) (gridv2.CloseTabResp, TerminalBinding, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.CloseTabResp{}, TerminalBinding{}, err
	}
	digest, err := DigestOperation("tab.close", tabID, req)
	if err != nil {
		return gridv2.CloseTabResp{}, TerminalBinding{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var (
		resp          gridv2.CloseTabResp
		closedBinding TerminalBinding
	)
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		tab, ok := doc.Tabs[tabID]
		if !ok {
			return s.tabNotFoundTx(ctx, tx, tabID)
		}

		// Read private terminal binding before deletion.
		var tid, inc int64
		if err := tx.QueryRowContext(ctx,
			`SELECT terminal_id, last_incarnation FROM tabs WHERE id = ?`,
			tabID,
		).Scan(&tid, &inc); err != nil {
			return err
		}

		// Atomically clean up plan bindings/issue links inside the same SQLite transaction.
		cleanupRes, err := s.bindingCleaner().CleanupTabBindingsTx(ctx, tx, tabID)
		if err != nil {
			return err
		}
		if doc.HostOperatorTabID == tabID {
			doc.HostOperatorTabID = ""
			cleanupRes.ClearedHostOperator = true
		}

		now := s.nowUTC()
		pg := doc.Pages[tab.PageID]
		nextRoot, removed, _ := removeTabFromTree(pg.Layout, tabID)
		if !removed {
			return &CorruptError{Path: s.DBPath(), Err: fmt.Errorf("tab %s missing from page %s layout", tabID, pg.ID)}
		}

		delete(doc.Tabs, tabID)
		if _, err := tx.ExecContext(ctx, `DELETE FROM tabs WHERE id = ?`, tabID); err != nil {
			return err
		}
		if err := s.RetireIDTx(ctx, tx, gridv2.PublicIDTab, tabID); err != nil {
			return err
		}

		var closedPageID string
		if nextRoot == nil {
			closedPageID = pg.ID
			delete(doc.Pages, pg.ID)
			var removedIdx int
			doc.PageOrder, removedIdx = removePageFromOrder(doc.PageOrder, pg.ID)
			if doc.SelectedPageID == pg.ID {
				doc.SelectedPageID = pickReplacementPage(doc.PageOrder, removedIdx)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE id = ?`, pg.ID); err != nil {
				return err
			}
			if err := s.RetireIDTx(ctx, tx, gridv2.PublicIDPage, pg.ID); err != nil {
				return err
			}
		} else {
			pg.Layout = nextRoot
			repairPageFocus(&pg)
			pg.UpdatedAt = now
			doc.Pages[pg.ID] = pg
			if err := updatePageRowTx(ctx, tx, pg); err != nil {
				return err
			}
		}

		// Refresh PlanBindings snapshot after cleaner ran inside this tx.
		if s.opts.PlanBindingsReader != nil {
			bindings, berr := s.opts.PlanBindingsReader.ListPlanBindingsTx(ctx, tx)
			if berr != nil {
				return berr
			}
			if bindings == nil {
				bindings = []gridv2.PlanBinding{}
			}
			doc.PlanBindings = bindings
		}

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		closedBinding = TerminalBinding{
			TabID: tabID,
			Kind:  tab.Kind,
		}
		if tab.Kind == gridv2.TabTerminal && tid > 0 {
			closedBinding.TerminalID = uint64(tid)
			closedBinding.LastIncarnation = uint64(inc)
		}

		resp = gridv2.CloseTabResp{
			Workspace:      doc,
			ClosedTabID:    tabID,
			ClosedPageID:   closedPageID,
			BindingCleanup: cleanupRes,
			Selection:      gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	if err != nil {
		return gridv2.CloseTabResp{}, TerminalBinding{}, err
	}
	return resp, closedBinding, nil
}

// ClosePage atomically closes pageID and all its Tabs, invokes
// TabBindingCleaner.CleanupTabBindingsTx for every Tab in the same SQLite
// transaction, and durably retires the Page and all closed Tab IDs.
func (s *Store) ClosePage(ctx context.Context, pageID string, req gridv2.ClosePageReq) (gridv2.ClosePageResp, []TerminalBinding, error) {
	if err := gridv2.ValidatePageID(pageID); err != nil {
		return gridv2.ClosePageResp{}, nil, err
	}
	digest, err := DigestOperation("page.close", pageID, req)
	if err != nil {
		return gridv2.ClosePageResp{}, nil, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var (
		resp           gridv2.ClosePageResp
		closedBindings []TerminalBinding
	)
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		pg, ok := doc.Pages[pageID]
		if !ok {
			return s.pageNotFoundTx(ctx, tx, pageID)
		}

		tabIDs := gridv2.AllTabIDs(pg.Layout)
		clearedKeySet := make(map[string]struct{})
		var totalDeletedLinks int
		var bindingsToClose []TerminalBinding
		clearedHostOp := false

		for _, tabID := range tabIDs {
			tab := doc.Tabs[tabID]
			tabClearedHostOp := false
			if doc.HostOperatorTabID == tabID {
				doc.HostOperatorTabID = ""
				clearedHostOp = true
				tabClearedHostOp = true
			}
			var tid, inc int64
			if err := tx.QueryRowContext(ctx,
				`SELECT terminal_id, last_incarnation FROM tabs WHERE id = ?`,
				tabID,
			).Scan(&tid, &inc); err != nil {
				return err
			}
			tb := TerminalBinding{
				TabID: tabID,
				Kind:  tab.Kind,
			}
			if tab.Kind == gridv2.TabTerminal && tid > 0 {
				tb.TerminalID = uint64(tid)
				tb.LastIncarnation = uint64(inc)
			}

			cRes, cerr := s.bindingCleaner().CleanupTabBindingsTx(ctx, tx, tabID)
			if cerr != nil {
				return cerr
			}
			for _, pk := range cRes.ClearedOperatorPlanKeys {
				clearedKeySet[pk] = struct{}{}
			}
			totalDeletedLinks += cRes.DeletedIssueLinks

			perTabCleanup := gridv2.TabBindingCleanupResult{
				ClearedHostOperator:     tabClearedHostOp,
				ClearedOperatorPlanKeys: append([]string(nil), cRes.ClearedOperatorPlanKeys...),
				DeletedIssueLinks:       cRes.DeletedIssueLinks,
			}
			tb.BindingCleanup = &perTabCleanup
			bindingsToClose = append(bindingsToClose, tb)
		}

		for _, tabID := range tabIDs {
			delete(doc.Tabs, tabID)
			if _, err := tx.ExecContext(ctx, `DELETE FROM tabs WHERE id = ?`, tabID); err != nil {
				return err
			}
			if err := s.RetireIDTx(ctx, tx, gridv2.PublicIDTab, tabID); err != nil {
				return err
			}
		}

		delete(doc.Pages, pageID)
		var removedIdx int
		doc.PageOrder, removedIdx = removePageFromOrder(doc.PageOrder, pageID)
		if doc.SelectedPageID == pageID {
			doc.SelectedPageID = pickReplacementPage(doc.PageOrder, removedIdx)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE id = ?`, pageID); err != nil {
			return err
		}
		if err := s.RetireIDTx(ctx, tx, gridv2.PublicIDPage, pageID); err != nil {
			return err
		}

		if s.opts.PlanBindingsReader != nil {
			bindings, berr := s.opts.PlanBindingsReader.ListPlanBindingsTx(ctx, tx)
			if berr != nil {
				return berr
			}
			if bindings == nil {
				bindings = []gridv2.PlanBinding{}
			}
			doc.PlanBindings = bindings
		}

		now := s.nowUTC()
		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		var clearedKeys []string
		if len(clearedKeySet) > 0 {
			clearedKeys = make([]string, 0, len(clearedKeySet))
			for pk := range clearedKeySet {
				clearedKeys = append(clearedKeys, pk)
			}
			sort.Strings(clearedKeys)
		}
		closedBindings = bindingsToClose

		resp = gridv2.ClosePageResp{
			Workspace:    doc,
			ClosedPageID: pageID,
			ClosedTabIDs: tabIDs,
			BindingCleanup: gridv2.TabBindingCleanupResult{
				ClearedHostOperator:     clearedHostOp,
				ClearedOperatorPlanKeys: clearedKeys,
				DeletedIssueLinks:       totalDeletedLinks,
			},
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	if err != nil {
		return gridv2.ClosePageResp{}, nil, err
	}
	return resp, closedBindings, nil
}

// CommitTabRespawn atomically updates a terminal Tab's private terminal_id and
// last_incarnation (and optional spawn cols/rows) while keeping its tab_<12> ID,
// layout placement, and associations intact.
func (s *Store) CommitTabRespawn(
	ctx context.Context,
	tabID string,
	req gridv2.RespawnTabReq,
	newBinding TerminalBinding,
) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	digest, err := DigestOperation("tab.respawn", tabID, req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.TabMutationResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		tab, ok := doc.Tabs[tabID]
		if !ok {
			return s.tabNotFoundTx(ctx, tx, tabID)
		}
		if tab.Kind != gridv2.TabTerminal {
			return fmt.Errorf("%w: cannot respawn non-terminal tab %s (kind=%s)", ErrValidation, tabID, tab.Kind)
		}

		if req.Cols > 0 || req.Rows > 0 {
			if tab.Terminal == nil {
				tab.Terminal = &gridv2.TerminalTabSpec{}
			}
			if tab.Terminal.Spawn == nil {
				tab.Terminal.Spawn = &gridv2.TerminalSpawnSpec{}
			}
			if req.Cols > 0 {
				tab.Terminal.Spawn.Cols = req.Cols
			}
			if req.Rows > 0 {
				tab.Terminal.Spawn.Rows = req.Rows
			}
		}

		now := s.nowUTC()
		tab.UpdatedAt = now
		doc.Tabs[tabID] = tab
		pg := doc.Pages[tab.PageID]

		doc.Rev++
		doc.UpdatedAt = now
		if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
			return err
		}

		specBytes, err := json.Marshal(extractStoredSpec(tab))
		if err != nil {
			return err
		}
		if newBinding.TerminalID != 0 {
			if _, err := tx.ExecContext(ctx, `
				UPDATE tabs
				SET terminal_id = 0, last_incarnation = 0
				WHERE terminal_id = ? AND id != ?
			`, int64(newBinding.TerminalID), tab.ID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE tabs
			SET spec_json = ?, terminal_id = ?, last_incarnation = ?, updated_at = ?
			WHERE id = ?
		`,
			string(specBytes),
			int64(newBinding.TerminalID),
			int64(newBinding.LastIncarnation),
			tab.UpdatedAt.UTC().Format(time.RFC3339Nano),
			tab.ID,
		); err != nil {
			return err
		}
		if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
			return err
		}

		resp = gridv2.TabMutationResp{
			Workspace: doc,
			Page:      pg,
			Tab:       tab,
			Selection: gridv2.DeriveSelection(doc),
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// CommitTabRespawnBatch atomically commits a batch of respawned terminal
// bindings (and optional spawn cols/rows) while keeping every tab_<12> ID,
// Page/Pane layout placement, and Operator/Plan association intact.
func (s *Store) CommitTabRespawnBatch(
	ctx context.Context,
	req gridv2.RespawnTabsBatchReq,
	newBindings map[string]TerminalBinding,
	results []gridv2.RespawnTabBatchResult,
) (gridv2.RespawnTabsBatchResp, error) {
	digest, err := DigestOperation("tab.respawn_batch", "", req)
	if err != nil {
		return gridv2.RespawnTabsBatchResp{}, err
	}
	op := OpSpec{OpID: req.OpID, Digest: digest}
	var resp gridv2.RespawnTabsBatchResp
	err = s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if raw, replayed, rerr := checkOpReplayTx(ctx, tx, op); rerr != nil {
			return rerr
		} else if replayed {
			if uerr := json.Unmarshal(raw, &resp); uerr != nil {
				return &CorruptError{Path: s.DBPath(), Err: uerr}
			}
			resp.IdempotentReplay = true
			return nil
		}

		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}

		now := s.nowUTC()
		resCopy := make([]gridv2.RespawnTabBatchResult, len(results))
		copy(resCopy, results)

		if len(newBindings) > 0 {
			// Clear stale terminal_id bindings first so freshly assigned gmuxd
			// terminal IDs after a restart never collide with UNIQUE(terminal_id).
			tabIDs := make([]string, 0, len(newBindings))
			for tabID, nb := range newBindings {
				tabIDs = append(tabIDs, tabID)
				if _, err := tx.ExecContext(ctx, `
					UPDATE tabs
					SET terminal_id = 0, last_incarnation = 0
					WHERE id = ? OR (terminal_id = ? AND terminal_id != 0)
				`, tabID, int64(nb.TerminalID)); err != nil {
					return err
				}
			}
			sort.Strings(tabIDs)

			updated := 0
			for _, tabID := range tabIDs {
				nb := newBindings[tabID]
				tab, ok := doc.Tabs[tabID]
				if !ok || tab.Kind != gridv2.TabTerminal {
					continue
				}
				if req.Cols > 0 || req.Rows > 0 {
					if tab.Terminal == nil {
						tab.Terminal = &gridv2.TerminalTabSpec{}
					}
					if tab.Terminal.Spawn == nil {
						tab.Terminal.Spawn = &gridv2.TerminalSpawnSpec{}
					}
					if req.Cols > 0 {
						tab.Terminal.Spawn.Cols = req.Cols
					}
					if req.Rows > 0 {
						tab.Terminal.Spawn.Rows = req.Rows
					}
				}
				tab.UpdatedAt = now
				doc.Tabs[tabID] = tab

				specBytes, err := json.Marshal(extractStoredSpec(tab))
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE tabs
					SET spec_json = ?, terminal_id = ?, last_incarnation = ?, updated_at = ?
					WHERE id = ?
				`,
					string(specBytes),
					int64(nb.TerminalID),
					int64(nb.LastIncarnation),
					tab.UpdatedAt.UTC().Format(time.RFC3339Nano),
					tab.ID,
				); err != nil {
					return err
				}
				updated++
			}

			if updated > 0 {
				doc.Rev++
				doc.UpdatedAt = now
				if err := gridv2.ValidateWorkspaceDoc(doc); err != nil {
					return err
				}
				if err := saveWorkspaceRowTx(ctx, tx, doc, req.ExpectedRev); err != nil {
					return err
				}
			}
		}

		resp = gridv2.RespawnTabsBatchResp{
			Workspace: doc,
			Selection: gridv2.DeriveSelection(doc),
			Results:   resCopy,
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, doc.Rev, raw, now)
	})
	return resp, err
}

// ResolveTarget resolves either a bare tab_<12> ID or a canonical HTTPS URL
// targeting this host. For HTTPS URLs, the origin MUST match this host's
// registered canonical_origin exactly; mismatched origins and retired IDs
// return *NotFoundError without substituting another host or Tab.
func (s *Store) ResolveTarget(ctx context.Context, rawTarget string) (gridv2.ResolvedTab, error) {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return gridv2.ResolvedTab{}, fmt.Errorf("%w: target is required", ErrValidation)
	}

	var (
		wantOrigin string
		tabID      string
	)
	if strings.Contains(target, "://") {
		origin, id, err := gridv2.ParseCanonicalTabURL(target)
		if err != nil {
			return gridv2.ResolvedTab{}, err
		}
		wantOrigin = origin
		tabID = id
	} else {
		if err := gridv2.ValidateTabID(target); err != nil {
			return gridv2.ResolvedTab{}, err
		}
		tabID = target
	}

	var out gridv2.ResolvedTab
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if wantOrigin != "" && doc.CanonicalOrigin != wantOrigin {
			return &NotFoundError{
				Kind:   gridv2.PublicIDTab,
				ID:     tabID,
				Detail: fmt.Sprintf("origin %s does not match this host", wantOrigin),
			}
		}
		tab, ok := doc.Tabs[tabID]
		if !ok {
			return s.tabNotFoundTx(ctx, tx, tabID)
		}
		out = gridv2.ResolvedTab{
			HostID:       doc.HostID,
			PageID:       tab.PageID,
			TabID:        tab.ID,
			Kind:         tab.Kind,
			Title:        tab.Title,
			CanonicalURL: tab.CanonicalURL,
		}
		return nil
	})
	return out, err
}

// Helper used by Service to validate whether a create/split request's target
// exists and CAS matches before lazily spawning a gmuxd terminal.
func (s *Store) preflightCheckCreateTab(ctx context.Context, req gridv2.CreateTabReq) error {
	return s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
			return err
		}
		//exhaustive:enforce
		switch req.Placement.Mode {
		case gridv2.PlacementSolo:
			return nil
		case gridv2.PlacementTopLeft:
			if _, ok := doc.Pages[req.Placement.PageID]; !ok {
				return s.pageNotFoundTx(ctx, tx, req.Placement.PageID)
			}
			return nil
		case gridv2.PlacementFocused:
			pageID := req.Placement.PageID
			if pageID == "" {
				pageID = doc.SelectedPageID
			}
			if pageID == "" {
				return &NotFoundError{Kind: gridv2.PublicIDPage, Detail: "no selected page exists on host"}
			}
			if _, ok := doc.Pages[pageID]; !ok {
				return s.pageNotFoundTx(ctx, tx, pageID)
			}
			return nil
		case gridv2.PlacementTabPane:
			if _, ok := doc.Tabs[req.Placement.AnchorTabID]; !ok {
				return s.tabNotFoundTx(ctx, tx, req.Placement.AnchorTabID)
			}
			return nil
		}
		return nil
	})
}

func (s *Store) preflightCheckSplitTab(ctx context.Context, anchorTabID string, expectedRev int64) error {
	return s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkCAS(expectedRev, doc.Rev); err != nil {
			return err
		}
		if _, ok := doc.Tabs[anchorTabID]; !ok {
			return s.tabNotFoundTx(ctx, tx, anchorTabID)
		}
		return nil
	})
}

func (s *Store) preflightCheckRev(ctx context.Context, expectedRev int64) error {
	return s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		doc, err := s.readWorkspaceTx(ctx, tx)
		if err != nil {
			return err
		}
		return checkCAS(expectedRev, doc.Rev)
	})
}

// isExpectedNotFound reports whether err is a NotFoundError.
func isExpectedNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}
