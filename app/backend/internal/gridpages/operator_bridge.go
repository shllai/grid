package gridpages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"grid/internal/apphome"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

// MetaInfo summarizes schema and sole-writer metadata persisted in state.db's
// meta table (surfaced on GET /api/health and writer preflight checks).
type MetaInfo struct {
	SchemaVersion int    `json:"schema_version"`
	SoleWriter    bool   `json:"sole_writer"`
	HostID        string `json:"host_id,omitempty"`
}

// ReadMetaInfo reads schema_version, sole_writer, and host_id from state.db
// without mutating the database. Returns ErrNotFound when state.db does not
// exist yet, or *IncompatibleSchemaError when an existing DB is not schema v3.
func (s *Store) ReadMetaInfo(ctx context.Context) (MetaInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := os.Stat(s.DBPath()); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return MetaInfo{}, ErrNotFound
		}
		return MetaInfo{}, err
	}
	var info MetaInfo
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		rows, err := tx.QueryContext(ctx, `SELECT key, value FROM meta`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var k, v string
			if serr := rows.Scan(&k, &v); serr != nil {
				return serr
			}
			switch k {
			case "schema_version":
				if parsed, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil {
					info.SchemaVersion = parsed
				}
			case "sole_writer":
				info.SoleWriter = strings.TrimSpace(v) == "server"
			case "host_id":
				info.HostID = strings.TrimSpace(v)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return MetaInfo{}, err
	}
	return info, nil
}

// OpenDefaultReadOnlyStore opens <apphome.GridDir()>/state.db read-only with
// plan bindings reader wired. Never creates directories or mutates state.db.
func OpenDefaultReadOnlyStore() (*Store, error) {
	gridDir, err := apphome.GridDir()
	if err != nil {
		return nil, err
	}
	ro := OpenReadOnlyStore(gridDir, StoreOptions{
		PlanBindingsReader: PlanBindingsReaderFunc(planbindings.ListBindingsTx),
	})
	return ro, nil
}

// ResolveTerminalOwner maps a private gmuxd terminal_id back to its owning
// host Workspace, Page, and Tab for local hooks (agent hooks, gig context,
// and own-terminal CLI commands).
func (s *Store) ResolveTerminalOwner(ctx context.Context, terminalID uint64) (gridv2.WorkspaceDoc, gridv2.Page, *gridv2.Tab, bool, error) {
	if terminalID == 0 {
		return gridv2.WorkspaceDoc{}, gridv2.Page{}, nil, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		wsDoc gridv2.WorkspaceDoc
		pg    gridv2.Page
		tab   *gridv2.Tab
		found bool
	)
	err := s.withReadTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var tabID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM tabs WHERE terminal_id = ?`, int64(terminalID)).Scan(&tabID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		doc, rerr := s.readWorkspaceTx(ctx, tx)
		if rerr != nil {
			return rerr
		}
		t, ok := doc.Tabs[tabID]
		if !ok {
			return nil
		}
		p := doc.Pages[t.PageID]
		wsDoc = doc
		pg = p
		tabCopy := t
		tab = &tabCopy
		found = true
		return nil
	})
	return wsDoc, pg, tab, found, err
}

// RecordExternalOp records an idempotency receipt for a server-coordinated
// multi-step operation (such as POST /api/grid/riff) in state.db's idempotency
// table without changing Workspace layout.
func (s *Store) RecordExternalOp(ctx context.Context, op OpSpec, resultJSON []byte) error {
	if op.OpID == "" {
		return nil
	}
	if err := gridv2.ValidateOpID(op.OpID); err != nil {
		return err
	}
	return s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		if _, found, err := checkOpReplayTx(ctx, tx, op); err != nil {
			return err
		} else if found {
			return nil
		}
		var rev int64
		if err := tx.QueryRowContext(ctx, `SELECT rev FROM workspace WHERE id = 1`).Scan(&rev); err != nil {
			return err
		}
		return recordOpTx(ctx, tx, op, rev, resultJSON, s.nowUTC())
	})
}

// ResolveTerminalTarget resolves a public tab_<12> (or canonical HTTPS URL)
// to its server-private TerminalBinding for /ws/grid/terminals and terminal RPCs.
func (sv *Service) ResolveTerminalTarget(ctx context.Context, rawTarget string) (TerminalBinding, error) {
	if sv == nil || sv.store == nil {
		return TerminalBinding{}, errors.New("gridpages: service not initialized")
	}
	trimmed := strings.TrimSpace(rawTarget)
	tabID := trimmed
	if err := gridv2.ValidateTabID(tabID); err != nil {
		resolved, rerr := sv.store.ResolveTarget(ctx, trimmed)
		if rerr != nil {
			return TerminalBinding{}, rerr
		}
		tabID = resolved.TabID
	}
	binding, kind, err := sv.store.ReadTabTerminalBinding(ctx, tabID)
	if err != nil {
		return TerminalBinding{}, err
	}
	if kind != gridv2.TabTerminal {
		return TerminalBinding{}, fmt.Errorf("%w: tab %s is kind %q, not terminal", ErrValidation, tabID, kind)
	}
	if binding.TerminalID == 0 {
		return TerminalBinding{}, fmt.Errorf("%w: terminal tab %s has no live engine binding", ErrEngineUnavailable, tabID)
	}
	return binding, nil
}

// OperatorTabSpec describes an operator/plan attempt spawned directly into a
// Grid Pages terminal Tab using deterministic top-left placement when a Page
// exists on the host (or a solo Page when the host has no Pages yet).
type OperatorTabSpec struct {
	PageID    string // optional explicit target pg_<12> (empty -> selected or first Page, else solo)
	OpID      string // optional idempotency op_id
	Group     string // Attempt.Group -> Tab.Tags
	Title     string
	Cwd       string
	Argv      []string
	Env       map[string]string
	PlanKey   string
	PlanIssue string
	Note      string
	Cols      uint16
	Rows      uint16
	Focus     *bool // defaults to false for background plan/operator launches when nil
}

// OperatorTabResult reports the created public Grid Pages identifiers.
type OperatorTabResult struct {
	HostID       string `json:"host_id"`
	PageID       string `json:"page_id"`
	TabID        string `json:"tab_id"`
	CanonicalURL string `json:"canonical_url,omitempty"`
}

func decodeCommittedOperatorTab(raw json.RawMessage) (OperatorTabResult, bool) {
	if len(raw) == 0 {
		return OperatorTabResult{}, false
	}
	var mut gridv2.TabMutationResp
	if err := json.Unmarshal(raw, &mut); err == nil && mut.Tab.ID != "" {
		return OperatorTabResult{
			HostID:       mut.Workspace.HostID,
			PageID:       mut.Page.ID,
			TabID:        mut.Tab.ID,
			CanonicalURL: mut.Tab.CanonicalURL,
		}, true
	}
	var direct OperatorTabResult
	if err := json.Unmarshal(raw, &direct); err == nil && direct.TabID != "" {
		return direct, true
	}
	return OperatorTabResult{}, false
}

// SpawnOperatorTab spawns an operator/plan attempt terminal directly into the
// host Workspace using top-left placement on the target Page (or a new solo
// Page when the host has no Pages yet), with bounded CAS retry.
func (sv *Service) SpawnOperatorTab(ctx context.Context, spec OperatorTabSpec) (OperatorTabResult, error) {
	if sv == nil || sv.store == nil {
		return OperatorTabResult{}, fmt.Errorf("%w: nil gridpages service", ErrValidation)
	}

	opID := strings.TrimSpace(spec.OpID)
	if opID != "" {
		if err := gridv2.ValidateOpID(opID); err != nil {
			return OperatorTabResult{}, err
		}
		if lookup, err := sv.store.LookupCommittedOp(ctx, opID); err == nil && lookup.Status == gridv2.OpStatusCommitted {
			if cached, ok := decodeCommittedOperatorTab(lookup.Result); ok {
				return cached, nil
			}
		}
	}

	var tags []string
	if group := strings.TrimSpace(spec.Group); group != "" {
		if err := gridv2.ValidateTag(group); err != nil {
			return OperatorTabResult{}, err
		}
		tags = []string{group}
	}

	title := strings.TrimSpace(spec.Title)
	if title == "" {
		if spec.PlanIssue != "" {
			title = spec.PlanIssue
		} else if len(tags) > 0 {
			title = tags[0]
		} else {
			title = "operator"
		}
	}

	var note *gridv2.TabNote
	if strings.TrimSpace(spec.Note) != "" {
		note = &gridv2.TabNote{Text: strings.TrimSpace(spec.Note), At: sv.now().UTC().Unix()}
	}

	focus := false
	if spec.Focus != nil {
		focus = *spec.Focus
	}

	for range 5 {
		if opID != "" {
			if lookup, err := sv.store.LookupCommittedOp(ctx, opID); err == nil && lookup.Status == gridv2.OpStatusCommitted {
				if cached, ok := decodeCommittedOperatorTab(lookup.Result); ok {
					return cached, nil
				}
			}
		}

		doc, err := sv.store.ReadWorkspace(ctx)
		if err != nil {
			return OperatorTabResult{}, err
		}

		targetPageID := strings.TrimSpace(spec.PageID)
		if targetPageID == "" {
			if doc.SelectedPageID != "" {
				if _, ok := doc.Pages[doc.SelectedPageID]; ok {
					targetPageID = doc.SelectedPageID
				}
			}
			if targetPageID == "" && len(doc.PageOrder) > 0 {
				targetPageID = doc.PageOrder[0]
			}
		}

		placement := gridv2.TabPlacement{
			Mode:  gridv2.PlacementSolo,
			Focus: &focus,
		}
		if targetPageID != "" {
			placement = gridv2.TabPlacement{
				Mode:   gridv2.PlacementTopLeft,
				PageID: targetPageID,
				Focus:  &focus,
			}
		}

		req := gridv2.CreateTabReq{
			ExpectedRev: doc.Rev,
			OpID:        opID,
			Placement:   placement,
			Tab: gridv2.NewTabSpec{
				Kind:  gridv2.TabTerminal,
				Title: title,
				Terminal: &gridv2.TerminalTabSpec{
					Spawn: &gridv2.TerminalSpawnSpec{
						Cwd:  spec.Cwd,
						Argv: append([]string(nil), spec.Argv...),
						Env:  spec.Env,
						Cols: spec.Cols,
						Rows: spec.Rows,
					},
				},
				Tags:      tags,
				Marker:    "auto",
				Note:      note,
				Owner:     "operator",
				PlanKey:   strings.TrimSpace(spec.PlanKey),
				PlanIssue: strings.TrimSpace(spec.PlanIssue),
			},
		}

		resp, err := sv.CreateTab(ctx, req)
		if err != nil {
			var rc *RevConflictError
			if errors.As(err, &rc) {
				continue
			}
			return OperatorTabResult{}, err
		}

		return OperatorTabResult{
			HostID:       resp.Workspace.HostID,
			PageID:       resp.Page.ID,
			TabID:        resp.Tab.ID,
			CanonicalURL: resp.Tab.CanonicalURL,
		}, nil
	}

	return OperatorTabResult{}, fmt.Errorf("gridpages: CAS conflict spawning operator tab after retries")
}
