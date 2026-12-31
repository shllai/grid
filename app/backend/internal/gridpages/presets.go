package gridpages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"grid/internal/gridv2"
	"grid/internal/validate"
)

// PresetBinding represents one host-Workspace-level (TabID == "") or Tab-level
// (TabID == "tab_<12>") agent_preset setting in Grid Pages.
type PresetBinding struct {
	HostID string `json:"host_id"`
	TabID  string `json:"tab_id,omitempty"` // "" for host Workspace-level binding
	Preset string `json:"preset"`
}

// ResolveGridPreset applies Grid Pages' 2-tier agent preset precedence:
// Tab.agent_preset > Workspace.agent_preset. Invalid stored names are skipped
// with a debug log so a malformed hand-edit never blocks gig.
func ResolveGridPreset(tabPreset, wsPreset, tabTitle, wsName string) (preset, source string) {
	candidates := []struct {
		value  string
		source string
	}{
		{tabPreset, "tab " + tabTitle},
		{wsPreset, "workspace " + wsName},
	}
	for _, c := range candidates {
		if c.value == "" {
			continue
		}
		if msg := validate.ValidateAgentPresetName(c.value); msg != "" {
			slog.Debug("gridpages: ignoring invalid agent_preset", "source", c.source, "reason", msg)
			continue
		}
		return c.value, c.source
	}
	return "", ""
}

// ListPresetBindings returns every non-empty host Workspace and Tab
// agent_preset binding in state.db.
func (s *Store) ListPresetBindings(ctx context.Context) ([]PresetBinding, error) {
	doc, err := s.ReadWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	var out []PresetBinding
	if doc.AgentPreset != "" {
		out = append(out, PresetBinding{
			HostID: doc.HostID,
			Preset: doc.AgentPreset,
		})
	}
	for _, pgID := range doc.PageOrder {
		pg, ok := doc.Pages[pgID]
		if !ok {
			continue
		}
		for _, tabID := range gridv2.AllTabIDs(pg.Layout) {
			tab, exists := doc.Tabs[tabID]
			if !exists || tab.AgentPreset == "" {
				continue
			}
			out = append(out, PresetBinding{
				HostID: doc.HostID,
				TabID:  tab.ID,
				Preset: tab.AgentPreset,
			})
		}
	}
	return out, nil
}

// UpdatePresetBinding atomically sets or clears (newPreset == "") the host
// Workspace or a Tab agent_preset inside an IMMEDIATE SQLite transaction.
func (s *Store) UpdatePresetBinding(ctx context.Context, tabID, newPreset string) error {
	if newPreset != "" {
		if msg := validate.ValidateAgentPresetName(newPreset); msg != "" {
			return fmt.Errorf("%w: %s", ErrValidation, msg)
		}
	}
	if tabID == "" {
		for range 3 {
			doc, err := s.ReadWorkspace(ctx)
			if err != nil {
				return err
			}
			_, merr := s.UpdateWorkspace(ctx, gridv2.UpdateWorkspaceReq{
				ExpectedRev: doc.Rev,
				AgentPreset: &newPreset,
			})
			if merr == nil {
				return nil
			}
			var rc *RevConflictError
			if !errors.As(merr, &rc) {
				return merr
			}
		}
		return errors.New("gridpages: workspace preset update conflict")
	}
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return err
	}
	return s.WithImmediateTx(ctx, func(ctx context.Context, tx gridv2.SQLTx) error {
		var specJSON string
		err := tx.QueryRowContext(ctx, `SELECT spec_json FROM tabs WHERE id = ?`, tabID).Scan(&specJSON)
		if errors.Is(err, sql.ErrNoRows) {
			retired, _ := isIDRetiredTx(ctx, tx, gridv2.PublicIDTab, tabID)
			return &NotFoundError{Kind: gridv2.PublicIDTab, ID: tabID, Retired: retired}
		}
		if err != nil {
			return err
		}
		var spec storedTabSpec
		if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
			return &CorruptError{Path: s.DBPath(), Err: err}
		}
		spec.AgentPreset = newPreset
		encoded, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		nowStr := s.nowUTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx,
			`UPDATE tabs SET spec_json = ?, updated_at = ? WHERE id = ?`,
			string(encoded), nowStr, tabID,
		); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE workspace SET rev = rev + 1, updated_at = ? WHERE id = 1`,
			nowStr,
		)
		return err
	})
}
