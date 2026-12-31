package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"grid/internal/gridv2"
	"grid/internal/linear"
)

func dialGridPlanSocket(t *testing.T, rig *gridPlanRig) *planSocket {
	t.Helper()
	rig.srv.initSSEHub()
	srv := httptest.NewServer(rig.router)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/state", nil)
	if err != nil {
		t.Fatalf("dial /ws/state: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	for _, msg := range []clientMsg{{Op: opHello, Conn: "plans-planning-ws"}, {Op: opPing}} {
		if err := conn.WriteJSON(msg); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var m map[string]json.RawMessage
		if err := conn.ReadJSON(&m); err != nil {
			t.Fatalf("read pong: %v", err)
		}
		if rawStr(m, "op") == "pong" {
			break
		}
	}
	conn.SetReadDeadline(time.Time{})
	sock := &planSocket{t: t, rig: &planRig{srv: rig.srv}, events: make(chan plansFrame, 32)}
	go func() {
		for {
			var m map[string]json.RawMessage
			if err := conn.ReadJSON(&m); err != nil {
				return
			}
			var frame plansFrame
			if rawStr(m, "type") == "plans" && json.Unmarshal(m["data"], &frame) == nil {
				sock.events <- frame
			}
		}
	}()
	return sock
}

func assertNoHostWakeFile(t *testing.T, srv *Server) {
	t.Helper()
	wakePath, err := srv.hostWakePath()
	if err != nil {
		t.Fatalf("hostWakePath: %v", err)
	}
	if _, serr := os.Stat(wakePath); !os.IsNotExist(serr) {
		t.Fatalf("unexpected operator/host.wake file written at %s (stat err=%v)", wakePath, serr)
	}
}

type fakePlanningState struct {
	mu           sync.Mutex
	hasDupState  bool
	multiTeam    bool
	projects     map[string]*fakePlanningProject
	milestones   map[string][]linear.ProjectMilestone
	issues       map[string]*fakePlanningIssue
	relations    []fakePlanningRelation
	projLabels   map[string]linear.ProjectLabel
	mutations    []string
	createdSeq   int
	blockLabelOp bool
}

type fakePlanningProject struct {
	ID          string
	SlugID      string
	Name        string
	State       string
	Description string
	Content     string
	URL         string
	TeamID      string
	TeamKey     string
	TeamName    string
	Labels      []string
}

type fakePlanningIssue struct {
	ID          string
	Identifier  string
	Title       string
	Description string
	URL         string
	ProjectID   string
	TeamID      string
	TeamKey     string
	TeamName    string
	StateID     string
	StateName   string
	StateType   string
	MilestoneID string
	Blocks      []string
	Comments    []linear.Comment
}

type fakePlanningRelation struct {
	ID       string
	Type     string
	SourceID string
	TargetID string
}

func newFakePlanningState() *fakePlanningState {
	p := &fakePlanningProject{
		ID:       "proj-1",
		SlugID:   planSlug,
		Name:     "Grid Pages",
		State:    "started",
		URL:      "https://linear.app/shllai/project/grid-pages-" + planSlug,
		TeamID:   "team-1",
		TeamKey:  "SHL",
		TeamName: "Shll",
		Labels:   []string{"plan"},
	}
	return &fakePlanningState{
		projects: map[string]*fakePlanningProject{
			p.ID: p,
		},
		milestones: map[string][]linear.ProjectMilestone{
			p.ID: {
				{ID: "ms-2", Name: "Wave 2", SortOrder: 2},
			},
		},
		issues: map[string]*fakePlanningIssue{
			"SHL-1": {
				ID:          "iss-1",
				Identifier:  "SHL-1",
				Title:       "Canonical core",
				Description: "Existing spec https://example.com/already",
				URL:         "https://linear.app/shllai/issue/SHL-1",
				ProjectID:   p.ID,
				TeamID:      "team-1",
				TeamKey:     "SHL",
				TeamName:    "Shll",
				StateID:     "st-todo",
				StateName:   "Todo",
				StateType:   "unstarted",
			},
			"SHL-2": {
				ID:          "iss-2",
				Identifier:  "SHL-2",
				Title:       "Duplicate entry",
				Description: "See [design](https://example.com/design) and https://example.com/already.",
				URL:         "https://linear.app/shllai/issue/SHL-2",
				ProjectID:   p.ID,
				TeamID:      "team-1",
				TeamKey:     "SHL",
				TeamName:    "Shll",
				StateID:     "st-todo",
				StateName:   "Todo",
				StateType:   "unstarted",
				Blocks:      []string{"SHL-3"},
				Comments: []linear.Comment{
					{ID: "c-old", Body: "Notes at https://example.com/notes."},
				},
			},
			"SHL-3": {
				ID:          "iss-3",
				Identifier:  "SHL-3",
				Title:       "Follow-up",
				Description: "Depends on SHL-2",
				URL:         "https://linear.app/shllai/issue/SHL-3",
				ProjectID:   p.ID,
				TeamID:      "team-1",
				TeamKey:     "SHL",
				TeamName:    "Shll",
				StateID:     "st-backlog",
				StateName:   "Backlog",
				StateType:   "backlog",
			},
			"SHL-4": {
				ID:          "iss-4",
				Identifier:  "SHL-4",
				Title:       "Old attempt",
				Description: "Draft https://example.com/old-draft",
				URL:         "https://linear.app/shllai/issue/SHL-4",
				ProjectID:   p.ID,
				TeamID:      "team-1",
				TeamKey:     "SHL",
				TeamName:    "Shll",
				StateID:     "st-todo",
				StateName:   "Todo",
				StateType:   "unstarted",
			},
			"OTH-1": {
				ID:         "iss-oth",
				Identifier: "OTH-1",
				Title:      "Other project issue",
				URL:        "https://linear.app/shllai/issue/OTH-1",
				ProjectID:  "proj-other",
				TeamID:     "team-1",
				TeamKey:    "SHL",
				TeamName:   "Shll",
				StateID:    "st-todo",
				StateName:  "Todo",
				StateType:  "unstarted",
			},
		},
		projLabels: map[string]linear.ProjectLabel{
			"plan": {ID: "pl-plan", Name: "plan", Color: "#22c55e"},
		},
	}
}

func (f *fakePlanningState) findProjectLocked(ref string) *fakePlanningProject {
	for _, p := range f.projects {
		if p.ID == ref || p.SlugID == ref {
			return p
		}
	}
	return nil
}

func (f *fakePlanningState) findIssueLocked(keyOrID string) *fakePlanningIssue {
	for _, iss := range f.issues {
		if strings.EqualFold(iss.Identifier, keyOrID) || iss.ID == keyOrID {
			return iss
		}
	}
	return nil
}

func (f *fakePlanningState) projectPayloadLocked(p *fakePlanningProject) map[string]any {
	ms := f.milestones[p.ID]
	msNodes := make([]any, 0, len(ms))
	for _, m := range ms {
		msNodes = append(msNodes, map[string]any{
			"id":          m.ID,
			"name":        m.Name,
			"description": m.Description,
			"targetDate":  m.TargetDate,
			"sortOrder":   m.SortOrder,
		})
	}
	lblNodes := make([]any, 0, len(p.Labels))
	for _, ln := range p.Labels {
		if lbl, ok := f.projLabels[strings.ToLower(ln)]; ok {
			lblNodes = append(lblNodes, map[string]any{"id": lbl.ID, "name": lbl.Name, "color": lbl.Color})
		} else {
			lblNodes = append(lblNodes, map[string]any{"id": "pl-" + ln, "name": ln})
		}
	}
	return map[string]any{
		"id":          p.ID,
		"name":        p.Name,
		"slugId":      p.SlugID,
		"state":       p.State,
		"description": p.Description,
		"content":     p.Content,
		"url":         p.URL,
		"updatedAt":   "2026-12-31T10:00:00Z",
		"teams":       nodes(map[string]any{"id": p.TeamID, "key": p.TeamKey, "name": p.TeamName}),
		"labels":      nodes(lblNodes...),
		"projectMilestones": map[string]any{
			"nodes": msNodes,
		},
	}
}

func (f *fakePlanningState) issuePayloadLocked(iss *fakePlanningIssue) map[string]any {
	var projObj any
	if p := f.projects[iss.ProjectID]; p != nil {
		projObj = map[string]any{"id": p.ID, "slugId": p.SlugID, "name": p.Name}
	} else if iss.ProjectID == "proj-other" {
		projObj = map[string]any{"id": "proj-other", "slugId": "other11112222", "name": "Other Plan"}
	}
	var msObj any
	if iss.MilestoneID != "" {
		for _, m := range f.milestones[iss.ProjectID] {
			if m.ID == iss.MilestoneID {
				msObj = map[string]any{"id": m.ID, "name": m.Name}
				break
			}
		}
	}

	var relNodes, invNodes []any
	for _, bKey := range iss.Blocks {
		if target := f.findIssueLocked(bKey); target != nil {
			relNodes = append(relNodes, map[string]any{
				"id":           "rel-blk-" + iss.Identifier + "-" + target.Identifier,
				"type":         "blocks",
				"relatedIssue": map[string]any{"id": target.ID, "identifier": target.Identifier},
			})
		}
	}
	for _, rel := range f.relations {
		if rel.SourceID == iss.ID {
			if target := f.findIssueLocked(rel.TargetID); target != nil {
				relNodes = append(relNodes, map[string]any{
					"id":           rel.ID,
					"type":         rel.Type,
					"relatedIssue": map[string]any{"id": target.ID, "identifier": target.Identifier},
				})
			}
		}
		if rel.TargetID == iss.ID {
			if src := f.findIssueLocked(rel.SourceID); src != nil {
				invNodes = append(invNodes, map[string]any{
					"id":    rel.ID,
					"type":  rel.Type,
					"issue": map[string]any{"id": src.ID, "identifier": src.Identifier},
				})
			}
		}
	}

	cmNodes := make([]any, 0, len(iss.Comments))
	for _, c := range iss.Comments {
		cmNodes = append(cmNodes, map[string]any{
			"id":        c.ID,
			"body":      c.Body,
			"createdAt": "2026-12-31T10:00:00Z",
			"updatedAt": "2026-12-31T10:00:00Z",
		})
	}
	return map[string]any{
		"id":               iss.ID,
		"identifier":       iss.Identifier,
		"title":            iss.Title,
		"description":      iss.Description,
		"url":              iss.URL,
		"updatedAt":        "2026-12-31T10:00:00Z",
		"team":             map[string]any{"id": iss.TeamID, "key": iss.TeamKey, "name": iss.TeamName},
		"project":          projObj,
		"state":            map[string]any{"id": iss.StateID, "name": iss.StateName, "type": iss.StateType},
		"projectMilestone": msObj,
		"children":         nodes(),
		"labels":           nodes(map[string]any{"name": "build", "parent": map[string]any{"name": "kind"}}),
		"relations":        nodes(relNodes...),
		"inverseRelations": nodes(invNodes...),
		"comments":         nodes(cmNodes...),
	}
}

func (f *fakePlanningState) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")

		f.mu.Lock()
		defer f.mu.Unlock()

		var data any
		var errMsg string

		switch {
		case strings.Contains(req.Query, "viewer"):
			data = map[string]any{
				"viewer": map[string]any{
					"id": "u1", "name": "Dev", "email": "dev@shll.ai",
					"organization": map[string]any{"id": "org-1", "urlKey": "shllai", "name": "Shll AI"},
				},
			}
		case strings.Contains(req.Query, "projectCreate("):
			f.mutations = append(f.mutations, "projectCreate")
			f.createdSeq++
			inp := req.Variables["input"].(map[string]any)
			slug := "newproj111222"
			id := "proj-new-1"
			name, _ := inp["name"].(string)
			desc, _ := inp["description"].(string)
			content, _ := inp["content"].(string)
			state := "backlog"
			if inp["statusId"] == "ps-planned" {
				state = "planned"
			} else if inp["statusId"] == "ps-started" {
				state = "started"
			}
			var labels []string
			if rawIDs, ok := inp["labelIds"].([]any); ok {
				for _, rid := range rawIDs {
					for _, pl := range f.projLabels {
						if pl.ID == rid {
							labels = append(labels, pl.Name)
						}
					}
				}
			}
			p := &fakePlanningProject{
				ID:          id,
				SlugID:      slug,
				Name:        name,
				State:       state,
				Description: desc,
				Content:     content,
				URL:         "https://linear.app/shllai/project/new-" + slug,
				TeamID:      "team-1",
				TeamKey:     "SHL",
				TeamName:    "Shll",
				Labels:      labels,
			}
			f.projects[id] = p
			data = map[string]any{
				"projectCreate": map[string]any{"success": true, "project": f.projectPayloadLocked(p)},
			}
		case strings.Contains(req.Query, "projectMilestoneCreate("):
			f.mutations = append(f.mutations, "projectMilestoneCreate")
			f.createdSeq++
			inp := req.Variables["input"].(map[string]any)
			pid, _ := inp["projectId"].(string)
			name, _ := inp["name"].(string)
			desc, _ := inp["description"].(string)
			td, _ := inp["targetDate"].(string)
			so := 0.0
			if v, ok := inp["sortOrder"].(float64); ok {
				so = v
			}
			m := linear.ProjectMilestone{
				ID:          "ms-new-" + string(rune('0'+f.createdSeq)),
				Name:        name,
				Description: desc,
				TargetDate:  td,
				SortOrder:   so,
			}
			f.milestones[pid] = append(f.milestones[pid], m)
			data = map[string]any{
				"projectMilestoneCreate": map[string]any{
					"success": true,
					"projectMilestone": map[string]any{
						"id": m.ID, "name": m.Name, "description": m.Description, "targetDate": m.TargetDate, "sortOrder": m.SortOrder,
					},
				},
			}
		case strings.Contains(req.Query, "bySlug:"):
			ref, _ := req.Variables["ref"].(string)
			if p := f.findProjectLocked(ref); p != nil {
				data = map[string]any{"bySlug": nodes(f.projectPayloadLocked(p))}
			} else {
				data = map[string]any{"bySlug": nodes()}
			}
		case strings.Contains(req.Query, "project(id:"):
			pid, _ := req.Variables["id"].(string)
			if p := f.findProjectLocked(pid); p != nil {
				data = map[string]any{"project": f.projectPayloadLocked(p)}
			} else {
				data = map[string]any{"project": nil}
			}
		case strings.Contains(req.Query, "projectStatuses("):
			data = map[string]any{
				"projectStatuses": nodes(
					map[string]any{"id": "ps-backlog", "name": "Backlog", "type": "backlog"},
					map[string]any{"id": "ps-planned", "name": "Planned", "type": "planned"},
					map[string]any{"id": "ps-started", "name": "In Progress", "type": "started"},
				),
			}
		case strings.Contains(req.Query, "projectLabels("):
			if f.blockLabelOp {
				errMsg = "forbidden: missing label scope"
				break
			}
			lbls := make([]any, 0, len(f.projLabels))
			for _, l := range f.projLabels {
				lbls = append(lbls, map[string]any{"id": l.ID, "name": l.Name, "color": l.Color})
			}
			data = map[string]any{"projectLabels": nodes(lbls...)}
		case strings.Contains(req.Query, "teams(first:"):
			teams := []any{map[string]any{"id": "team-1", "key": "SHL", "name": "Shll"}}
			if f.multiTeam {
				teams = append(teams, map[string]any{"id": "team-2", "key": "ENG", "name": "Engineering"})
			}
			data = map[string]any{"teams": nodes(teams...)}
		case strings.Contains(req.Query, "team(id:"):
			states := []any{
				map[string]any{"id": "st-backlog", "name": "Backlog", "type": "backlog"},
				map[string]any{"id": "st-todo", "name": "Todo", "type": "unstarted"},
				map[string]any{"id": "st-prog", "name": "In Progress", "type": "started"},
				map[string]any{"id": "st-done", "name": "Done", "type": "completed"},
				map[string]any{"id": "st-canceled", "name": "Canceled", "type": "canceled"},
			}
			if f.hasDupState {
				states = append(states, map[string]any{"id": "st-dup", "name": "Duplicate", "type": "canceled"})
			}
			data = map[string]any{"team": map[string]any{"id": "team-1", "key": "SHL", "states": nodes(states...), "labels": nodes()}}
		case strings.Contains(req.Query, "workflowStateCreate"):
			f.mutations = append(f.mutations, "workflowStateCreate")
			errMsg = "unexpected workflowStateCreate"
		case strings.Contains(req.Query, "issue(id:"):
			id, _ := req.Variables["id"].(string)
			if iss := f.findIssueLocked(id); iss != nil {
				data = map[string]any{"issue": f.issuePayloadLocked(iss)}
			} else {
				errMsg = "issue not found"
			}
		case strings.Contains(req.Query, "issueUpdate("):
			f.mutations = append(f.mutations, "issueUpdate")
			id, _ := req.Variables["id"].(string)
			inp := req.Variables["input"].(map[string]any)
			iss := f.findIssueLocked(id)
			if iss == nil {
				errMsg = "issue not found"
				break
			}
			if msRaw, hasMS := inp["projectMilestoneId"]; hasMS {
				if msRaw == nil {
					iss.MilestoneID = ""
				} else if msStr, ok := msRaw.(string); ok {
					iss.MilestoneID = msStr
				}
			}
			if stID, ok := inp["stateId"].(string); ok {
				iss.StateID = stID
				switch stID {
				case "st-dup":
					iss.StateName = "Duplicate"
					iss.StateType = "canceled"
				case "st-canceled":
					iss.StateName = "Canceled"
					iss.StateType = "canceled"
				}
			}
			data = map[string]any{"issueUpdate": map[string]any{"success": true, "issue": f.issuePayloadLocked(iss)}}
		case strings.Contains(req.Query, "commentCreate("):
			f.mutations = append(f.mutations, "commentCreate")
			f.createdSeq++
			inp := req.Variables["input"].(map[string]any)
			iid, _ := inp["issueId"].(string)
			body, _ := inp["body"].(string)
			iss := f.findIssueLocked(iid)
			if iss == nil {
				errMsg = "issue not found"
				break
			}
			cid := "cm-" + string(rune('a'+f.createdSeq))
			iss.Comments = append(iss.Comments, linear.Comment{ID: cid, Body: body})
			data = map[string]any{"commentCreate": map[string]any{
				"success": true,
				"comment": map[string]any{"id": cid, "body": body, "createdAt": "2026-12-31T10:00:00Z", "updatedAt": "2026-12-31T10:00:00Z"},
			}}
		case strings.Contains(req.Query, "issueRelationCreate("):
			f.mutations = append(f.mutations, "issueRelationCreate")
			f.createdSeq++
			inp := req.Variables["input"].(map[string]any)
			relType, _ := inp["type"].(string)
			srcID, _ := inp["issueId"].(string)
			dstID, _ := inp["relatedIssueId"].(string)
			rid := "rel-" + relType + "-" + string(rune('a'+f.createdSeq))
			f.relations = append(f.relations, fakePlanningRelation{ID: rid, Type: relType, SourceID: srcID, TargetID: dstID})
			data = map[string]any{"issueRelationCreate": map[string]any{"success": true, "issueRelation": map[string]any{"id": rid}}}
		case strings.Contains(req.Query, "issueRelationDelete("):
			f.mutations = append(f.mutations, "issueRelationDelete")
			rid, _ := req.Variables["id"].(string)
			kept := make([]fakePlanningRelation, 0, len(f.relations))
			for _, rel := range f.relations {
				if rel.ID != rid {
					kept = append(kept, rel)
				}
			}
			f.relations = kept
			data = map[string]any{"issueRelationDelete": map[string]any{"success": true}}
		default:
			errMsg = "unexpected query: " + req.Query
		}

		if errMsg != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": errMsg}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}
}

func TestPlansPlanning_ProjectCreateAndValidation(t *testing.T) {
	rig := newGridPlanRig(t)
	fake := newFakePlanningState()
	gql := httptest.NewServer(fake.handler())
	defer gql.Close()

	rig.srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient(planKey, linear.WithEndpoint(gql.URL))
	})
	sock := dialGridPlanSocket(t, rig)

	// 1. Validation failures return 400 with zero mutations.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty name", `{"name":"   "}`},
		{"bad status", `{"name":"Q1","status":"bogus"}`},
		{"bad authority", `{"name":"Q1","authority":"root"}`},
		{"unknown team", `{"name":"Q1","team":"NOPE"}`},
		{"unknown json field", `{"name":"Q1","extra_field":true}`},
	} {
		rec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/projects/create", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400: %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Ambiguous multi-team fails closed with 400.
	fake.mu.Lock()
	fake.multiTeam = true
	fake.mu.Unlock()
	ambig := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/projects/create", `{"name":"Q1"}`)
	if ambig.Code != http.StatusBadRequest {
		t.Fatalf("multi-team without team = %d, want 400: %s", ambig.Code, ambig.Body.String())
	}
	fake.mu.Lock()
	fake.multiTeam = false
	fake.mu.Unlock()

	// 2. Dry-run executes zero mutations.
	dry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/projects/create",
		`{"name":"Grid Q1","status":"planned","authority":"deliver","merge_mode":"merge-auto","dry_run":true}`)
	if dry.Code != http.StatusOK {
		t.Fatalf("dry_run status = %d: %s", dry.Code, dry.Body.String())
	}
	var dryResp struct {
		DryRun         bool                 `json:"dry_run"`
		Target         linear.TargetContext `json:"target"`
		Linked         bool                 `json:"linked"`
		PlannedActions []string             `json:"planned_actions"`
	}
	_ = json.Unmarshal(dry.Body.Bytes(), &dryResp)
	if !dryResp.DryRun || dryResp.Target.TeamKey != "SHL" || dryResp.Target.ProjectSlug != "new" || !dryResp.Linked || len(dryResp.PlannedActions) == 0 {
		t.Fatalf("unexpected dryResp: %+v", dryResp)
	}
	if len(fake.mutations) != 0 {
		t.Fatalf("dry-run performed mutations: %v", fake.mutations)
	}
	sock.expectSilence()

	// 3. Live create merges policy, attaches `plan` label, emits event: plans, and triggers zero wake/state.db writes.
	live := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/projects/create",
		`{"name":"Grid Q1","description":"Core roadmap","status":"planned","authority":"deliver","merge_mode":"merge-auto","review_cap":5,"default_repo":"grid"}`)
	if live.Code != http.StatusOK {
		t.Fatalf("live status = %d: %s", live.Code, live.Body.String())
	}
	var liveResp struct {
		DryRun  bool                 `json:"dry_run"`
		Target  linear.TargetContext `json:"target"`
		Project *linear.Project      `json:"project"`
		Linked  bool                 `json:"linked"`
	}
	_ = json.Unmarshal(live.Body.Bytes(), &liveResp)
	if liveResp.DryRun || !liveResp.Linked || liveResp.Project == nil || liveResp.Project.SlugID != "newproj111222" {
		t.Fatalf("unexpected liveResp: %+v", liveResp)
	}
	if liveResp.Project.Policy.Authority != linear.AuthorityDeliver || liveResp.Project.Policy.MergeMode != linear.MergeModeMergeAuto || liveResp.Project.Policy.ReviewCap != 5 || liveResp.Project.Policy.DefaultRepo != "grid" {
		t.Fatalf("policy not merged: %+v", liveResp.Project.Policy)
	}
	if liveResp.Target.Account != "shllai" || liveResp.Target.TeamKey != "SHL" || liveResp.Target.ProjectSlug != "newproj111222" {
		t.Fatalf("target incomplete: %+v", liveResp.Target)
	}

	// Verify event: plans broadcast, zero real operator/host.wake side effect, and zero workspace binding changes.
	sock.expect("newproj111222")
	assertNoHostWakeFile(t, rig.srv)
	if listed, _ := rig.pb.List(t.Context()); len(listed.Bindings) != 0 {
		t.Fatalf("project create unexpectedly bound workspace %q to %+v", rig.hostID, listed.Bindings)
	}
}

func TestPlansPlanning_MilestonesAndRelationsAndConsolidation(t *testing.T) {
	rig := newGridPlanRig(t)
	if listed, err := rig.pb.List(t.Context()); err != nil {
		t.Fatal(err)
	} else if _, err := rig.pb.Bind(t.Context(), gridv2.BindPlanReq{
		ExpectedRev: listed.Rev,
		PlanKey:     "x:" + planSlug,
	}); err != nil {
		t.Fatal(err)
	}
	fake := newFakePlanningState()
	gql := httptest.NewServer(fake.handler())
	defer gql.Close()

	rig.srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient(planKey, linear.WithEndpoint(gql.URL))
	})
	sock := dialGridPlanSocket(t, rig)

	// 1. Milestone create (bad date -> 400; dry-run -> 0 mutations; live -> created: true; repeat -> created: false).
	badDate := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/milestones/create",
		`{"name":"Wave 1","target_date":"2027-99-99"}`)
	if badDate.Code != http.StatusBadRequest {
		t.Fatalf("bad target_date = %d, want 400", badDate.Code)
	}

	dryMS := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/milestones/create",
		`{"name":"Wave 1","target_date":"2027-01-15","sort_order":1,"dry_run":true}`)
	if dryMS.Code != http.StatusOK || len(fake.mutations) != 0 {
		t.Fatalf("dry milestone create = %d, mutations=%v", dryMS.Code, fake.mutations)
	}
	sock.expectSilence()

	createMS := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/milestones/create",
		`{"name":"Wave 1","target_date":"2027-01-15","sort_order":1}`)
	if createMS.Code != http.StatusOK {
		t.Fatalf("create milestone = %d: %s", createMS.Code, createMS.Body.String())
	}
	sock.expect(planSlug)
	var msCreateResp struct {
		Created   bool                    `json:"created"`
		Milestone linear.ProjectMilestone `json:"milestone"`
	}
	_ = json.Unmarshal(createMS.Body.Bytes(), &msCreateResp)
	if !msCreateResp.Created || msCreateResp.Milestone.ID == "" {
		t.Fatalf("unexpected msCreateResp: %+v", msCreateResp)
	}

	repeatMS := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/milestones/create",
		`{"name":"wave 1"}`)
	var msCreateResp2 struct {
		Created   bool                    `json:"created"`
		Milestone linear.ProjectMilestone `json:"milestone"`
	}
	_ = json.Unmarshal(repeatMS.Body.Bytes(), &msCreateResp2)
	if msCreateResp2.Created {
		t.Fatalf("repeat milestone create should be idempotent (created=false)")
	}
	sock.expectSilence()

	// Milestone list is sorted by SortOrder (Wave 1=1 before Wave 2=2).
	listMS := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug+"/milestones", "")
	if listMS.Code != http.StatusOK {
		t.Fatalf("list milestones = %d: %s", listMS.Code, listMS.Body.String())
	}
	var listResp struct {
		Milestones []linear.ProjectMilestone `json:"milestones"`
	}
	_ = json.Unmarshal(listMS.Body.Bytes(), &listResp)
	if len(listResp.Milestones) != 2 || listResp.Milestones[0].Name != "Wave 1" || listResp.Milestones[1].Name != "Wave 2" {
		t.Fatalf("unexpected milestone list: %+v", listResp.Milestones)
	}

	// 2. Milestone assign: cross-project fails closed before any mutation; batch assign + idempotent + clear.
	crossProj := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/milestones/assign",
		`{"issues":["SHL-1","OTH-1"],"milestone":"Wave 1"}`)
	if crossProj.Code != http.StatusBadRequest {
		t.Fatalf("cross-project assign = %d, want 400: %s", crossProj.Code, crossProj.Body.String())
	}
	bothFlags := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/milestones/assign",
		`{"issues":["SHL-1"],"milestone":"Wave 1","clear":true}`)
	if bothFlags.Code != http.StatusBadRequest {
		t.Fatalf("milestone+clear = %d, want 400", bothFlags.Code)
	}

	assignLive := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/milestones/assign",
		`{"issues":["SHL-1","SHL-2"],"milestone":"Wave 1"}`)
	if assignLive.Code != http.StatusOK {
		t.Fatalf("assignLive = %d: %s", assignLive.Code, assignLive.Body.String())
	}
	sock.expect(planSlug)
	var assignResp struct {
		Updated []string `json:"updated"`
		Skipped []string `json:"skipped"`
		Changed bool     `json:"changed"`
	}
	_ = json.Unmarshal(assignLive.Body.Bytes(), &assignResp)
	if !assignResp.Changed || len(assignResp.Updated) != 2 || len(assignResp.Skipped) != 0 {
		t.Fatalf("unexpected assignResp: %+v", assignResp)
	}

	assignRepeat := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/milestones/assign",
		`{"issues":["SHL-1","SHL-2"],"milestone":"Wave 1"}`)
	var assignResp2 struct {
		Updated []string `json:"updated"`
		Skipped []string `json:"skipped"`
		Changed bool     `json:"changed"`
	}
	_ = json.Unmarshal(assignRepeat.Body.Bytes(), &assignResp2)
	if assignResp2.Changed || len(assignResp2.Skipped) != 2 {
		t.Fatalf("repeat assign should skip both: %+v", assignResp2)
	}
	sock.expectSilence()

	clearLive := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/milestones/assign",
		`{"issues":["SHL-1"],"clear":true}`)
	sock.expect(planSlug)
	var assignResp3 struct {
		Updated []string `json:"updated"`
		Skipped []string `json:"skipped"`
		Changed bool     `json:"changed"`
	}
	_ = json.Unmarshal(clearLive.Body.Bytes(), &assignResp3)
	if !assignResp3.Changed || len(assignResp3.Updated) != 1 {
		t.Fatalf("clearLive = %+v", assignResp3)
	}

	// 3. Relate & reversed unrelate (blocks edges untouched; never broadcasts "_").
	mutsBefore := len(fake.mutations)
	dryRel := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-1/relate", `{"target":"SHL-3","dry_run":true}`)
	if dryRel.Code != http.StatusOK || len(fake.mutations) != mutsBefore {
		t.Fatalf("dry relate mutated Linear: %d %v", dryRel.Code, fake.mutations)
	}
	sock.expectSilence()
	liveRel := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-1/relate", `{"target":"SHL-3"}`)
	if liveRel.Code != http.StatusOK {
		t.Fatalf("live relate = %d: %s", liveRel.Code, liveRel.Body.String())
	}
	sock.expect(planSlug)
	var relResp struct {
		Changed bool `json:"changed"`
		Removed bool `json:"removed"`
	}
	_ = json.Unmarshal(liveRel.Body.Bytes(), &relResp)
	if !relResp.Changed {
		t.Fatalf("expected changed=true on first relate")
	}
	repeatRel := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-1/relate", `{"target":"SHL-3"}`)
	var relResp2 struct {
		Changed bool `json:"changed"`
		Removed bool `json:"removed"`
	}
	_ = json.Unmarshal(repeatRel.Body.Bytes(), &relResp2)
	if relResp2.Changed {
		t.Fatalf("expected changed=false on repeat relate")
	}
	sock.expectSilence()
	// Unrelate from opposite direction SHL-3 -> SHL-1.
	liveUnrel := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-3/unrelate", `{"target":"SHL-1"}`)
	sock.expect(planSlug)
	var unrelResp struct {
		Changed bool `json:"changed"`
		Removed bool `json:"removed"`
	}
	_ = json.Unmarshal(liveUnrel.Body.Bytes(), &unrelResp)
	if !unrelResp.Changed || !unrelResp.Removed {
		t.Fatalf("expected reversed unrelate to remove link: %+v", unrelResp)
	}
	repeatUnrel := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-3/unrelate", `{"target":"SHL-1"}`)
	var unrelResp2 struct {
		Changed bool `json:"changed"`
		Removed bool `json:"removed"`
	}
	_ = json.Unmarshal(repeatUnrel.Body.Bytes(), &unrelResp2)
	if unrelResp2.Changed || unrelResp2.Removed {
		t.Fatalf("expected repeat unrelate no-op: %+v", unrelResp2)
	}

	// 4. Duplicate on default team (no Duplicate state -> falls back to Canceled, zero workflowStateCreate, preserves links + warns on blocks).
	dupSelf := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-2/duplicate", `{"target":"SHL-2"}`)
	if dupSelf.Code != http.StatusBadRequest {
		t.Fatalf("self duplicate = %d, want 400", dupSelf.Code)
	}

	dupLive := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-2/duplicate",
		`{"target":"SHL-1","reason":"Merged into core"}`)
	if dupLive.Code != http.StatusOK {
		t.Fatalf("dupLive = %d: %s", dupLive.Code, dupLive.Body.String())
	}
	sock.expect(planSlug)
	var dupResp struct {
		State          string   `json:"state"`
		PreservedLinks []string `json:"preserved_links"`
		Warnings       []string `json:"warnings"`
		Changed        bool     `json:"changed"`
	}
	_ = json.Unmarshal(dupLive.Body.Bytes(), &dupResp)
	if dupResp.State != linear.StateCanceled || !dupResp.Changed {
		t.Fatalf("unexpected dupResp: %+v", dupResp)
	}
	if !slices.Equal(dupResp.PreservedLinks, []string{"https://example.com/design", "https://example.com/notes"}) {
		t.Fatalf("preserved_links = %v", dupResp.PreservedLinks)
	}
	if len(dupResp.Warnings) == 0 || !strings.Contains(dupResp.Warnings[0], "SHL-3") {
		t.Fatalf("expected blocks warning mentioning SHL-3, got %v", dupResp.Warnings)
	}
	// Retry duplicate is idempotent.
	mutsBeforeDupRetry := len(fake.mutations)
	dupRetry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-2/duplicate",
		`{"target":"SHL-1","reason":"Merged into core"}`)
	var dupResp2 struct {
		State          string   `json:"state"`
		PreservedLinks []string `json:"preserved_links"`
		Warnings       []string `json:"warnings"`
		Changed        bool     `json:"changed"`
	}
	_ = json.Unmarshal(dupRetry.Body.Bytes(), &dupResp2)
	if dupResp2.Changed || len(fake.mutations) != mutsBeforeDupRetry {
		t.Fatalf("duplicate retry mutated Linear: changed=%v muts=%v", dupResp2.Changed, fake.mutations[mutsBeforeDupRetry:])
	}
	sock.expectSilence()

	// Explicit {id} rejects an unassigned issue consistently with milestone assign.
	fake.mu.Lock()
	fake.issues["SHL-9"] = &fakePlanningIssue{
		ID: "iss-9", Identifier: "SHL-9", Title: "Unassigned", URL: "https://linear.app/shllai/issue/SHL-9",
		ProjectID: "", TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll",
		StateID: "st-todo", StateName: "Todo", StateType: "unstarted",
	}
	fake.mu.Unlock()
	unassignedDup := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-9/duplicate", `{"target":"SHL-1"}`)
	if unassignedDup.Code != http.StatusBadRequest {
		t.Fatalf("unassigned issue under explicit project = %d, want 400: %s", unassignedDup.Code, unassignedDup.Body.String())
	}

	// 5. Supersede on SHL-4 -> SHL-1.
	supLive := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-4/supersede",
		`{"target":"SHL-1","reason":"Replaced by unified design"}`)
	if supLive.Code != http.StatusOK {
		t.Fatalf("supLive = %d: %s", supLive.Code, supLive.Body.String())
	}
	sock.expect(planSlug)
	var supResp struct {
		Mode           string   `json:"mode"`
		State          string   `json:"state"`
		PreservedLinks []string `json:"preserved_links"`
		Changed        bool     `json:"changed"`
	}
	_ = json.Unmarshal(supLive.Body.Bytes(), &supResp)
	if supResp.Mode != "supersede" || supResp.State != linear.StateCanceled || !supResp.Changed {
		t.Fatalf("unexpected supResp: %+v", supResp)
	}
	if !slices.Equal(supResp.PreservedLinks, []string{"https://example.com/old-draft"}) {
		t.Fatalf("sup preserved_links = %v", supResp.PreservedLinks)
	}

	// 6. Team WITH Duplicate state transitions duplicate source to Duplicate.
	fake.mu.Lock()
	fake.hasDupState = true
	fake.issues["SHL-5"] = &fakePlanningIssue{
		ID: "iss-5", Identifier: "SHL-5", Title: "Dup 5", URL: "https://linear.app/shllai/issue/SHL-5",
		ProjectID: "proj-1", TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll",
		StateID: "st-todo", StateName: "Todo", StateType: "unstarted",
	}
	fake.mu.Unlock()
	rig.srv.PlanCache().InvalidateTeamSchema("team-1")
	dupNative := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/_/issues/SHL-5/duplicate", `{"target":"SHL-1"}`)
	var dupNativeResp struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(dupNative.Body.Bytes(), &dupNativeResp)
	if dupNativeResp.State != linear.StateDuplicate {
		t.Fatalf("expected Duplicate state when team defines it, got %q", dupNativeResp.State)
	}

	// Verify zero workflowStateCreate, zero blocks rewiring, and zero real operator/host.wake side effect.
	assertNoHostWakeFile(t, rig.srv)
	if slices.Contains(fake.mutations, "workflowStateCreate") {
		t.Fatal("unexpected workflowStateCreate mutation")
	}
	if gotBlocks := fake.findIssueLocked("SHL-1").Blocks; len(gotBlocks) != 0 {
		t.Fatalf("SHL-1 unexpectedly inherited blocks edges: %v", gotBlocks)
	}
}
