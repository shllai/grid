package gridstore

import (
	"encoding/json"
	"time"
)

// storedTerminalResource is the private state.db JSON representation of
// TerminalResource preserving TerminalID and LastIncarnation on disk while
// TerminalResource itself omits them from public wire serialization.
type storedTerminalResource struct {
	TerminalID      uint64             `json:"terminal_id"`
	LastIncarnation uint64             `json:"last_incarnation"`
	Spawn           *TerminalSpawnSpec `json:"spawn,omitempty"`
	LegacyPaneID    string             `json:"legacy_pane_id,omitempty"`
}

type storedResource struct {
	ID       string                  `json:"id"`
	Kind     SurfaceKind             `json:"kind"`
	Terminal *storedTerminalResource `json:"terminal,omitempty"`
	Webview  *WebviewResource        `json:"webview,omitempty"`
	VSCode   *VSCodeResource         `json:"vscode,omitempty"`
	GUI      *GuiResource            `json:"gui,omitempty"`
}

type storedWorkspaceDoc struct {
	SchemaVersion int                       `json:"schema_version"`
	Rev           int64                     `json:"rev"`
	UpdatedAt     time.Time                 `json:"updated_at"`
	ID            string                    `json:"id"`
	Slug          string                    `json:"slug"`
	Name          string                    `json:"name"`
	DefaultCwd    string                    `json:"default_cwd,omitempty"`
	AgentPreset   string                    `json:"agent_preset,omitempty"`
	OperatorRoot  string                    `json:"operator_root,omitempty"`
	PlanProject   string                    `json:"plan_project,omitempty"`
	Ephemeral     bool                      `json:"ephemeral,omitempty"`
	Protected     bool                      `json:"protected,omitempty"`
	TagStyles     map[string]TagStyle       `json:"tag_styles,omitempty"`
	TabOrder      []string                  `json:"tab_order"`
	Tabs          map[string]Tab            `json:"tabs"`
	Surfaces      map[string]Surface        `json:"surfaces"`
	Resources     map[string]storedResource `json:"resources"`
}

type storedClosedEntry struct {
	ID          string           `json:"id"`
	ClosedAt    time.Time        `json:"closed_at"`
	WorkspaceID string           `json:"workspace_id"`
	Kind        ClosedKind       `json:"kind"`
	TabID       string           `json:"tab_id,omitempty"`
	Tab         *Tab             `json:"tab,omitempty"`
	Surfaces    []Surface        `json:"surfaces,omitempty"`
	Resources   []storedResource `json:"resources,omitempty"`
}

func toStoredResource(r Resource) storedResource {
	sr := storedResource{
		ID:      r.ID,
		Kind:    r.Kind,
		Webview: r.Webview,
		VSCode:  r.VSCode,
		GUI:     r.GUI,
	}
	if r.Terminal != nil {
		sr.Terminal = &storedTerminalResource{
			TerminalID:      r.Terminal.TerminalID,
			LastIncarnation: r.Terminal.LastIncarnation,
			Spawn:           r.Terminal.Spawn,
			LegacyPaneID:    r.Terminal.LegacyPaneID,
		}
	}
	return sr
}

func fromStoredResource(sr storedResource) Resource {
	r := Resource{
		ID:      sr.ID,
		Kind:    sr.Kind,
		Webview: sr.Webview,
		VSCode:  sr.VSCode,
		GUI:     sr.GUI,
	}
	if sr.Terminal != nil {
		r.Terminal = &TerminalResource{
			TerminalID:      sr.Terminal.TerminalID,
			LastIncarnation: sr.Terminal.LastIncarnation,
			Spawn:           sr.Terminal.Spawn,
			LegacyPaneID:    sr.Terminal.LegacyPaneID,
		}
	}
	return r
}

func toStoredWorkspaceDoc(doc WorkspaceDoc) storedWorkspaceDoc {
	resources := make(map[string]storedResource, len(doc.Resources))
	for id, r := range doc.Resources {
		resources[id] = toStoredResource(r)
	}
	return storedWorkspaceDoc{
		SchemaVersion: doc.SchemaVersion,
		Rev:           doc.Rev,
		UpdatedAt:     doc.UpdatedAt,
		ID:            doc.ID,
		Slug:          doc.Slug,
		Name:          doc.Name,
		DefaultCwd:    doc.DefaultCwd,
		AgentPreset:   doc.AgentPreset,
		OperatorRoot:  doc.OperatorRoot,
		PlanProject:   doc.PlanProject,
		Ephemeral:     doc.Ephemeral,
		Protected:     doc.Protected,
		TagStyles:     doc.TagStyles,
		TabOrder:      doc.TabOrder,
		Tabs:          doc.Tabs,
		Surfaces:      doc.Surfaces,
		Resources:     resources,
	}
}

func fromStoredWorkspaceDoc(s storedWorkspaceDoc) WorkspaceDoc {
	doc := WorkspaceDoc{
		SchemaVersion: s.SchemaVersion,
		Rev:           s.Rev,
		UpdatedAt:     s.UpdatedAt,
		ID:            s.ID,
		Slug:          s.Slug,
		Name:          s.Name,
		DefaultCwd:    s.DefaultCwd,
		AgentPreset:   s.AgentPreset,
		OperatorRoot:  s.OperatorRoot,
		PlanProject:   s.PlanProject,
		Ephemeral:     s.Ephemeral,
		Protected:     s.Protected,
		TagStyles:     s.TagStyles,
		TabOrder:      s.TabOrder,
		Tabs:          s.Tabs,
		Surfaces:      s.Surfaces,
		Resources:     make(map[string]Resource, len(s.Resources)),
	}
	for id, sr := range s.Resources {
		doc.Resources[id] = fromStoredResource(sr)
	}
	if doc.TabOrder == nil {
		doc.TabOrder = []string{}
	}
	if doc.Tabs == nil {
		doc.Tabs = map[string]Tab{}
	}
	if doc.Surfaces == nil {
		doc.Surfaces = map[string]Surface{}
	}
	return doc
}

func marshalStoredWorkspaceDoc(doc WorkspaceDoc) ([]byte, error) {
	return json.Marshal(toStoredWorkspaceDoc(doc))
}

func unmarshalStoredWorkspaceDoc(data []byte) (WorkspaceDoc, error) {
	var s storedWorkspaceDoc
	if err := json.Unmarshal(data, &s); err != nil {
		return WorkspaceDoc{}, err
	}
	return fromStoredWorkspaceDoc(s), nil
}

func marshalStoredClosedEntry(entry ClosedEntry) ([]byte, error) {
	res := make([]storedResource, 0, len(entry.Resources))
	for _, r := range entry.Resources {
		res = append(res, toStoredResource(r))
	}
	return json.Marshal(storedClosedEntry{
		ID:          entry.ID,
		ClosedAt:    entry.ClosedAt,
		WorkspaceID: entry.WorkspaceID,
		Kind:        entry.Kind,
		TabID:       entry.TabID,
		Tab:         entry.Tab,
		Surfaces:    entry.Surfaces,
		Resources:   res,
	})
}

func unmarshalStoredClosedEntry(data []byte) (ClosedEntry, error) {
	var s storedClosedEntry
	if err := json.Unmarshal(data, &s); err != nil {
		return ClosedEntry{}, err
	}
	res := make([]Resource, 0, len(s.Resources))
	for _, sr := range s.Resources {
		res = append(res, fromStoredResource(sr))
	}
	return ClosedEntry{
		ID:          s.ID,
		ClosedAt:    s.ClosedAt,
		WorkspaceID: s.WorkspaceID,
		Kind:        s.Kind,
		TabID:       s.TabID,
		Tab:         s.Tab,
		Surfaces:    s.Surfaces,
		Resources:   res,
	}, nil
}
