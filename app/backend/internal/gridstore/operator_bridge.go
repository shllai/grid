package gridstore

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// OperatorTabSpec describes an operator attempt spawned directly into a Grid workspace tab.
type OperatorTabSpec struct {
	Workspace         string // ws_id or slug
	OpID              string // optional idempotency op_<ULID>
	Group             string // Attempt.Group -> Tab.Tags + Tab.OriginGroup
	Title             string
	Cwd               string
	Argv              []string
	Env               map[string]string
	PlanIssue         string
	OperatorRun       string
	OperatorWorkspace string
	Note              string
	Cols              uint16
	Rows              uint16
}

// OperatorTabResult reports the created public Grid workspace/tab/surface/resource IDs.
type OperatorTabResult struct {
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceSlug string `json:"workspace_slug"`
	TabID         string `json:"tab_id"`
	SurfaceID     string `json:"surface_id"`
	ResourceID    string `json:"resource_id"`
}

// SpawnOperatorTab spawns an operator attempt terminal directly into a Grid
// workspace tab stamped with tags=[spec.Group], origin_group=spec.Group,
// owner="operator", marker="auto", and optional note/plan_issue — with zero
// dummy tmux sessions required.
func (sv *Service) SpawnOperatorTab(ctx context.Context, spec OperatorTabSpec) (OperatorTabResult, error) {
	if sv == nil || sv.store == nil {
		return OperatorTabResult{}, fmt.Errorf("%w: nil gridstore service", ErrValidation)
	}
	wsID, err := sv.store.ResolveWorkspaceID(spec.Workspace)
	if err != nil {
		return OperatorTabResult{}, err
	}
	wsDoc, err := sv.store.ReadWorkspace(wsID)
	if err != nil {
		return OperatorTabResult{}, err
	}

	var tags []string
	group := strings.TrimSpace(spec.Group)
	if group != "" {
		if err := ValidateTag(group); err != nil {
			return OperatorTabResult{}, err
		}
		tags = []string{group}
	}

	title := strings.TrimSpace(spec.Title)
	if title == "" {
		if spec.PlanIssue != "" {
			title = spec.PlanIssue
		} else if group != "" {
			title = group
		} else {
			title = "operator"
		}
	}

	var note *TabNote
	if strings.TrimSpace(spec.Note) != "" {
		note = &TabNote{Text: strings.TrimSpace(spec.Note), At: time.Now().Unix()}
	}

	req := CreateTabReq{
		ExpectedRev:       wsDoc.Rev,
		OpID:              spec.OpID,
		Title:             title,
		Tags:              tags,
		Marker:            "auto",
		Note:              note,
		Owner:             "operator",
		OriginGroup:       group,
		PlanIssue:         spec.PlanIssue,
		OperatorRun:       spec.OperatorRun,
		OperatorWorkspace: spec.OperatorWorkspace,
		Surface: &SurfaceSpec{
			Kind: SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{
				Cwd:  spec.Cwd,
				Argv: append([]string(nil), spec.Argv...),
				Env:  spec.Env,
				Cols: spec.Cols,
				Rows: spec.Rows,
			},
		},
	}

	updated, tab, _, err := sv.CreateTab(ctx, wsID, req)
	if err != nil {
		return OperatorTabResult{}, err
	}

	var sfcID, resID string
	if tab.Layout != nil {
		surfaces := DFSSurfaces(tab.Layout)
		if len(surfaces) > 0 {
			sfcID = surfaces[0]
			if sfc, ok := updated.Surfaces[sfcID]; ok {
				resID = sfc.ResourceID
			}
		}
	}

	return OperatorTabResult{
		WorkspaceID:   updated.ID,
		WorkspaceSlug: updated.Slug,
		TabID:         tab.ID,
		SurfaceID:     sfcID,
		ResourceID:    resID,
	}, nil
}
