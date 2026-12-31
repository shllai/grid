package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"grid/internal/linear"
	"grid/internal/mcp"
)

type cliFakeLinear struct {
	mu         sync.Mutex
	multiTeam  bool
	projects   map[string]*cliFakeProj
	milestones map[string][]linear.ProjectMilestone
	issues     map[string]*cliFakeIss
	relations  []cliFakeRel
	mutations  []string
	seq        int
}

type cliFakeProj struct {
	ID, SlugID, Name, State, Desc, Content, URL, TeamID, TeamKey, TeamName string
	Labels                                                                 []string
}

type cliFakeIss struct {
	ID, Identifier, Title, Desc, URL, ProjectID, TeamID, TeamKey, TeamName string
	StateID, StateName, StateType, MilestoneID                             string
	Blocks                                                                 []string
	Comments                                                               []linear.Comment
}

type cliFakeRel struct{ ID, Type, SrcID, DstID string }

func newCLIFakeLinear() *cliFakeLinear {
	p := &cliFakeProj{
		ID:       "proj-1",
		SlugID:   "960a9fcf1722",
		Name:     "Grid Pages",
		State:    "started",
		URL:      "https://linear.app/shllai/project/grid-pages-960a9fcf1722",
		TeamID:   "team-1",
		TeamKey:  "SHL",
		TeamName: "Shll",
		Labels:   []string{"plan"},
	}
	return &cliFakeLinear{
		projects:   map[string]*cliFakeProj{p.ID: p},
		milestones: map[string][]linear.ProjectMilestone{p.ID: {}},
		issues: map[string]*cliFakeIss{
			"SHL-1": {
				ID: "iss-1", Identifier: "SHL-1", Title: "Canonical",
				Desc:      "Already https://example.com/keep",
				URL:       "https://linear.app/shllai/issue/SHL-1",
				ProjectID: p.ID, TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll",
				StateID: "st-todo", StateName: "Todo", StateType: "unstarted",
			},
			"SHL-2": {
				ID: "iss-2", Identifier: "SHL-2", Title: "Duplicate item",
				Desc:      "Spec at [doc](https://example.com/spec) and https://example.com/keep.",
				URL:       "https://linear.app/shllai/issue/SHL-2",
				ProjectID: p.ID, TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll",
				StateID: "st-todo", StateName: "Todo", StateType: "unstarted",
				Blocks:   []string{"SHL-3"},
				Comments: []linear.Comment{{ID: "c0", Body: "Mock https://example.com/mock."}},
			},
			"SHL-3": {
				ID: "iss-3", Identifier: "SHL-3", Title: "Context item",
				URL:       "https://linear.app/shllai/issue/SHL-3",
				ProjectID: p.ID, TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll",
				StateID: "st-backlog", StateName: "Backlog", StateType: "backlog",
			},
			"SHL-4": {
				ID: "iss-4", Identifier: "SHL-4", Title: "Old item",
				Desc:      "Old doc https://example.com/old",
				URL:       "https://linear.app/shllai/issue/SHL-4",
				ProjectID: p.ID, TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll",
				StateID: "st-todo", StateName: "Todo", StateType: "unstarted",
			},
		},
	}
}

func (f *cliFakeLinear) findProj(ref string) *cliFakeProj {
	for _, p := range f.projects {
		if p.ID == ref || p.SlugID == ref {
			return p
		}
	}
	return nil
}

func (f *cliFakeLinear) findIss(keyOrID string) *cliFakeIss {
	for _, iss := range f.issues {
		if strings.EqualFold(iss.Identifier, keyOrID) || iss.ID == keyOrID {
			return iss
		}
	}
	return nil
}

func (f *cliFakeLinear) projNode(p *cliFakeProj) map[string]any {
	msNodes := make([]any, 0, len(f.milestones[p.ID]))
	for _, m := range f.milestones[p.ID] {
		msNodes = append(msNodes, map[string]any{
			"id": m.ID, "name": m.Name, "description": m.Description, "targetDate": m.TargetDate, "sortOrder": m.SortOrder,
		})
	}
	lblNodes := make([]any, 0, len(p.Labels))
	for _, l := range p.Labels {
		lblNodes = append(lblNodes, map[string]any{"id": "pl-" + l, "name": l, "color": "#22c55e"})
	}
	return map[string]any{
		"id": p.ID, "name": p.Name, "slugId": p.SlugID, "state": p.State,
		"description": p.Desc, "content": p.Content, "url": p.URL,
		"updatedAt":         "2026-12-31T10:00:00Z",
		"teams":             map[string]any{"nodes": []any{map[string]any{"id": p.TeamID, "key": p.TeamKey, "name": p.TeamName}}},
		"labels":            map[string]any{"nodes": lblNodes},
		"projectMilestones": map[string]any{"nodes": msNodes},
	}
}

func (f *cliFakeLinear) issNode(iss *cliFakeIss) map[string]any {
	var projObj any
	if p := f.projects[iss.ProjectID]; p != nil {
		projObj = map[string]any{"id": p.ID, "slugId": p.SlugID, "name": p.Name}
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
	var rels, invs []any
	for _, b := range iss.Blocks {
		if dst := f.findIss(b); dst != nil {
			rels = append(rels, map[string]any{"id": "rb-" + iss.Identifier + "-" + dst.Identifier, "type": "blocks", "relatedIssue": map[string]any{"id": dst.ID, "identifier": dst.Identifier}})
		}
	}
	for _, r := range f.relations {
		if r.SrcID == iss.ID {
			if dst := f.findIss(r.DstID); dst != nil {
				rels = append(rels, map[string]any{"id": r.ID, "type": r.Type, "relatedIssue": map[string]any{"id": dst.ID, "identifier": dst.Identifier}})
			}
		}
		if r.DstID == iss.ID {
			if src := f.findIss(r.SrcID); src != nil {
				invs = append(invs, map[string]any{"id": r.ID, "type": r.Type, "issue": map[string]any{"id": src.ID, "identifier": src.Identifier}})
			}
		}
	}
	cms := make([]any, 0, len(iss.Comments))
	for _, c := range iss.Comments {
		cms = append(cms, map[string]any{"id": c.ID, "body": c.Body, "createdAt": "2026-12-31T10:00:00Z", "updatedAt": "2026-12-31T10:00:00Z"})
	}
	return map[string]any{
		"id": iss.ID, "identifier": iss.Identifier, "title": iss.Title, "description": iss.Desc, "url": iss.URL,
		"updatedAt":        "2026-12-31T10:00:00Z",
		"team":             map[string]any{"id": iss.TeamID, "key": iss.TeamKey, "name": iss.TeamName},
		"project":          projObj,
		"state":            map[string]any{"id": iss.StateID, "name": iss.StateName, "type": iss.StateType},
		"projectMilestone": msObj,
		"children":         map[string]any{"nodes": []any{}},
		"labels":           map[string]any{"nodes": []any{map[string]any{"name": "build", "parent": map[string]any{"name": "kind"}}}},
		"relations":        map[string]any{"nodes": rels},
		"inverseRelations": map[string]any{"nodes": invs},
		"comments":         map[string]any{"nodes": cms},
	}
}

func (f *cliFakeLinear) handler(w http.ResponseWriter, r *http.Request) {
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
		data = map[string]any{"viewer": map[string]any{
			"id": "u1", "name": "Dev", "email": "dev@shll.ai",
			"organization": map[string]any{"id": "org-1", "urlKey": "shllai", "name": "Shll AI"},
		}}
	case strings.Contains(req.Query, "projectCreate("):
		f.mutations = append(f.mutations, "projectCreate")
		inp := req.Variables["input"].(map[string]any)
		p := &cliFakeProj{
			ID: "proj-new", SlugID: "aa11bb22cc33",
			Name: inp["name"].(string), State: "planned",
			Desc: strField(inp["description"]), Content: strField(inp["content"]),
			URL:    "https://linear.app/shllai/project/new-aa11bb22cc33",
			TeamID: "team-1", TeamKey: "SHL", TeamName: "Shll", Labels: []string{"plan"},
		}
		f.projects[p.ID] = p
		data = map[string]any{"projectCreate": map[string]any{"success": true, "project": f.projNode(p)}}
	case strings.Contains(req.Query, "projectMilestoneCreate("):
		f.mutations = append(f.mutations, "projectMilestoneCreate")
		f.seq++
		inp := req.Variables["input"].(map[string]any)
		pid := strField(inp["projectId"])
		so := 0.0
		if v, ok := inp["sortOrder"].(float64); ok {
			so = v
		}
		m := linear.ProjectMilestone{
			ID: "ms-" + string(rune('0'+f.seq)), Name: strField(inp["name"]),
			Description: strField(inp["description"]), TargetDate: strField(inp["targetDate"]), SortOrder: so,
		}
		f.milestones[pid] = append(f.milestones[pid], m)
		data = map[string]any{"projectMilestoneCreate": map[string]any{
			"success": true,
			"projectMilestone": map[string]any{
				"id": m.ID, "name": m.Name, "description": m.Description, "targetDate": m.TargetDate, "sortOrder": m.SortOrder,
			},
		}}
	case strings.Contains(req.Query, "bySlug:"):
		ref, _ := req.Variables["ref"].(string)
		if p := f.findProj(ref); p != nil {
			data = map[string]any{"bySlug": map[string]any{"nodes": []any{f.projNode(p)}}}
		} else {
			data = map[string]any{"bySlug": map[string]any{"nodes": []any{}}}
		}
	case strings.Contains(req.Query, "project(id:"):
		if p := f.findProj(strField(req.Variables["id"])); p != nil {
			data = map[string]any{"project": f.projNode(p)}
		} else {
			data = map[string]any{"project": nil}
		}
	case strings.Contains(req.Query, "projectStatuses("):
		data = map[string]any{"projectStatuses": map[string]any{"nodes": []any{
			map[string]any{"id": "ps-planned", "name": "Planned", "type": "planned"},
			map[string]any{"id": "ps-started", "name": "In Progress", "type": "started"},
		}}}
	case strings.Contains(req.Query, "projectLabels("):
		data = map[string]any{"projectLabels": map[string]any{"nodes": []any{
			map[string]any{"id": "pl-plan", "name": "plan", "color": "#22c55e"},
		}}}
	case strings.Contains(req.Query, "teams(first:"):
		teams := []any{map[string]any{"id": "team-1", "key": "SHL", "name": "Shll"}}
		if f.multiTeam {
			teams = append(teams, map[string]any{"id": "team-2", "key": "ENG", "name": "Eng"})
		}
		data = map[string]any{"teams": map[string]any{"nodes": teams}}
	case strings.Contains(req.Query, "team(id:"):
		data = map[string]any{"team": map[string]any{
			"id": "team-1", "key": "SHL",
			"states": map[string]any{"nodes": []any{
				map[string]any{"id": "st-backlog", "name": "Backlog", "type": "backlog"},
				map[string]any{"id": "st-todo", "name": "Todo", "type": "unstarted"},
				map[string]any{"id": "st-done", "name": "Done", "type": "completed"},
				map[string]any{"id": "st-canceled", "name": "Canceled", "type": "canceled"},
			}},
			"labels": map[string]any{"nodes": []any{}},
		}}
	case strings.Contains(req.Query, "issue(id:"):
		if iss := f.findIss(strField(req.Variables["id"])); iss != nil {
			data = map[string]any{"issue": f.issNode(iss)}
		} else {
			errMsg = "issue not found"
		}
	case strings.Contains(req.Query, "issueUpdate("):
		f.mutations = append(f.mutations, "issueUpdate")
		iss := f.findIss(strField(req.Variables["id"]))
		inp := req.Variables["input"].(map[string]any)
		if msRaw, hasMS := inp["projectMilestoneId"]; hasMS {
			if msRaw == nil {
				iss.MilestoneID = ""
			} else {
				iss.MilestoneID = strField(msRaw)
			}
		}
		if st := strField(inp["stateId"]); st == "st-canceled" {
			iss.StateID = st
			iss.StateName = "Canceled"
			iss.StateType = "canceled"
		}
		data = map[string]any{"issueUpdate": map[string]any{"success": true, "issue": f.issNode(iss)}}
	case strings.Contains(req.Query, "commentCreate("):
		f.mutations = append(f.mutations, "commentCreate")
		f.seq++
		inp := req.Variables["input"].(map[string]any)
		iss := f.findIss(strField(inp["issueId"]))
		cid := "cm-" + string(rune('a'+f.seq))
		body := strField(inp["body"])
		iss.Comments = append(iss.Comments, linear.Comment{ID: cid, Body: body})
		data = map[string]any{"commentCreate": map[string]any{
			"success": true,
			"comment": map[string]any{"id": cid, "body": body, "createdAt": "2026-12-31T10:00:00Z", "updatedAt": "2026-12-31T10:00:00Z"},
		}}
	case strings.Contains(req.Query, "issueRelationCreate("):
		f.mutations = append(f.mutations, "issueRelationCreate")
		f.seq++
		inp := req.Variables["input"].(map[string]any)
		rid := "rel-" + string(rune('a'+f.seq))
		f.relations = append(f.relations, cliFakeRel{ID: rid, Type: strField(inp["type"]), SrcID: strField(inp["issueId"]), DstID: strField(inp["relatedIssueId"])})
		data = map[string]any{"issueRelationCreate": map[string]any{"success": true, "issueRelation": map[string]any{"id": rid}}}
	case strings.Contains(req.Query, "issueRelationDelete("):
		f.mutations = append(f.mutations, "issueRelationDelete")
		rid := strField(req.Variables["id"])
		var kept []cliFakeRel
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

func strField(v any) string {
	s, _ := v.(string)
	return s
}

func runPlanCLISplit(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := newRootCmd()
	var outBuf, errBuf bytes.Buffer
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	if stdin != "" {
		root.SetIn(strings.NewReader(stdin))
	}
	root.SetArgs(append([]string{"plan"}, args...))
	err = root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func runPlanRootCLISplit(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := newRootCmd()
	var outBuf, errBuf bytes.Buffer
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	if stdin != "" {
		root.SetIn(strings.NewReader(stdin))
	}
	root.SetArgs(args)
	err = root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func decodePlanEnvelope(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode JSON envelope: %v\nraw:\n%s", err, stdout)
	}
	if ok, _ := env["ok"].(bool); !ok {
		t.Fatalf("envelope ok=false: %s", stdout)
	}
	res, _ := env["result"].(map[string]any)
	return res
}

func TestPlanPlanningVerbs_DaemonFirstAndDirectFallback(t *testing.T) {
	fake := newCLIFakeLinear()
	setupPlanTestSeams(t, fake.handler)

	// Authenticate one account via `plan auth set - --verify`.
	if _, _, err := runPlanCLISplit(t, "lin_api_test_123456\n", "auth", "set", "-", "--verify"); err != nil {
		t.Fatalf("auth set: %v", err)
	}

	// 1. Usage errors fail fast with exit 2 before any Linear mutations.
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
	}{
		{"project create missing name", "", []string{"project", "create"}},
		{"project create double stdin", "x", []string{"project", "create", "--name", "P", "--desc", "-", "--content", "-"}},
		{"milestone create missing name", "", []string{"milestone", "create", "960a9fcf1722"}},
		{"milestone create bad date", "", []string{"milestone", "create", "960a9fcf1722", "--name", "W1", "--target-date", "2027-99-99"}},
		{"milestone assign neither", "", []string{"milestone", "assign", "SHL-1"}},
		{"milestone assign both", "", []string{"milestone", "assign", "SHL-1", "--milestone", "W1", "--clear"}},
		{"duplicate self", "", []string{"issue", "duplicate", "SHL-1", "SHL-1"}},
		{"supersede self", "", []string{"issue", "supersede", "SHL-1", "SHL-1"}},
		{"relate self", "", []string{"issue", "relate", "SHL-1", "SHL-1"}},
		{"unrelate self", "", []string{"issue", "unrelate", "SHL-1", "SHL-1"}},
	} {
		_, _, err := runPlanCLISplit(t, tc.stdin, tc.args...)
		if err == nil || exitCode(err) != exitUsage {
			t.Fatalf("%s: err=%v exit=%d, want exit 2", tc.name, err, exitCode(err))
		}
	}
	if len(fake.mutations) != 0 {
		t.Fatalf("usage errors triggered mutations: %v", fake.mutations)
	}

	// 2. Daemon-first human mode: project create --dry-run prints target on stderr and makes 0 mutations.
	out, errOut, err := runPlanCLISplit(t, "", "project", "create", "--name", "Grid Q1", "--status", "planned", "--authority", "deliver", "--dry-run")
	if err != nil {
		t.Fatalf("project create --dry-run: %v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "target: account=shllai (Shll AI) · team=SHL (Shll) · project=Grid Q1 (new)") {
		t.Fatalf("stderr missing target line: %q", errOut)
	}
	if !strings.Contains(out, "dry-run:") || len(fake.mutations) != 0 {
		t.Fatalf("unexpected dry-run stdout=%q mutations=%v", out, fake.mutations)
	}

	// 3. Daemon-first --json mode: empty stderr on success + result.target present.
	out, errOut, err = runPlanCLISplit(t, "Short desc\n", "project", "create", "--name", "Grid Q1", "--desc", "-", "--status", "planned", "--authority", "deliver", "--json")
	if err != nil {
		t.Fatalf("project create --json: %v (%s)", err, errOut)
	}
	if errOut != "" {
		t.Fatalf("expected empty stderr under --json, got %q", errOut)
	}
	res := decodePlanEnvelope(t, out)
	if tgt, ok := res["target"].(map[string]any); !ok || tgt["project_slug"] != "aa11bb22cc33" {
		t.Fatalf("missing target in JSON: %+v", res)
	}

	// Daemon exit-code parity checks (before closing daemon): unknown team -> exit 2, unknown milestone -> exit 1.
	_, _, err = runPlanCLISplit(t, "", "project", "create", "--name", "Nope", "--team", "NOPE")
	if err == nil || exitCode(err) != exitUsage {
		t.Fatalf("daemon unknown team exit=%d, want 2 (err=%v)", exitCode(err), err)
	}
	_, _, err = runPlanCLISplit(t, "", "milestone", "assign", "SHL-1", "--milestone", "NoSuchMS")
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("daemon unknown milestone exit=%d, want 1 (err=%v)", exitCode(err), err)
	}

	// 4. Stop local daemon -> verify direct Linear fallback works for all remaining verbs!
	activePlanRig.apiTS.Close()

	// Direct fallback exit-code parity checks: unknown team -> exit 2, unknown milestone -> exit 1.
	_, _, err = runPlanCLISplit(t, "", "project", "create", "--name", "Nope", "--team", "NOPE")
	if err == nil || exitCode(err) != exitUsage {
		t.Fatalf("direct unknown team exit=%d, want 2 (err=%v)", exitCode(err), err)
	}
	_, _, err = runPlanCLISplit(t, "", "milestone", "assign", "SHL-1", "--milestone", "NoSuchMS")
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("direct unknown milestone exit=%d, want 1 (err=%v)", exitCode(err), err)
	}

	// Milestone create (human + target on stderr) & list (--json).
	out, errOut, err = runPlanCLISplit(t, "", "milestone", "create", "960a9fcf1722", "--name", "Wave 1", "--target-date", "2027-01-15")
	if err != nil {
		t.Fatalf("direct milestone create: %v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "target: account=shllai (Shll AI) · team=SHL (Shll) · project=Grid Pages (960a9fcf1722)") {
		t.Fatalf("direct milestone create stderr missing target: %q", errOut)
	}
	if !strings.Contains(out, `created milestone "Wave 1"`) {
		t.Fatalf("unexpected stdout: %q", out)
	}

	out, errOut, err = runPlanCLISplit(t, "", "milestone", "list", "960a9fcf1722", "--json")
	if err != nil || errOut != "" {
		t.Fatalf("milestone list --json: err=%v stderr=%q", err, errOut)
	}
	msRes := decodePlanEnvelope(t, out)
	if msList, _ := msRes["milestones"].([]any); len(msList) != 1 {
		t.Fatalf("expected 1 milestone, got %+v", msRes)
	}

	// Milestone assign (batch SHL-1 SHL-2, project inferred) & clear.
	out, errOut, err = runPlanCLISplit(t, "", "milestone", "assign", "SHL-1", "SHL-2", "--milestone", "Wave 1")
	if err != nil {
		t.Fatalf("milestone assign: %v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "target: account=shllai (Shll AI)") || !strings.Contains(out, "assigned milestone") {
		t.Fatalf("assign out=%q err=%q", out, errOut)
	}

	// Relate + issue show (verifies Milestone + Related lines) + reversed unrelate.
	out, errOut, err = runPlanCLISplit(t, "", "issue", "relate", "SHL-1", "SHL-3")
	if err != nil || !strings.Contains(errOut, "target:") || !strings.Contains(out, "related SHL-1 <-> SHL-3") {
		t.Fatalf("relate: out=%q errOut=%q err=%v", out, errOut, err)
	}

	out, errOut, err = runPlanCLISplit(t, "", "issue", "show", "SHL-1")
	if err != nil || errOut != "" {
		t.Fatalf("issue show: err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(out, "Milestone: Wave 1") || !strings.Contains(out, "Related: SHL-3") {
		t.Fatalf("issue show missing Milestone or Related:\n%s", out)
	}

	out, errOut, err = runPlanCLISplit(t, "", "issue", "unrelate", "SHL-3", "SHL-1", "--json")
	if err != nil || errOut != "" {
		t.Fatalf("unrelate --json: err=%v stderr=%q", err, errOut)
	}
	unrelRes := decodePlanEnvelope(t, out)
	if removed, _ := unrelRes["removed"].(bool); !removed {
		t.Fatalf("expected removed=true, got %+v", unrelRes)
	}

	// Duplicate with --reason - preserves source links and warns on blocks.
	out, errOut, err = runPlanCLISplit(t, "Consolidated into SHL-1\n", "issue", "duplicate", "SHL-2", "SHL-1", "--reason", "-")
	if err != nil {
		t.Fatalf("duplicate: %v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "target:") || !strings.Contains(errOut, "warning:") || !strings.Contains(out, "preserved_links=2") {
		t.Fatalf("duplicate out=%q errOut=%q", out, errOut)
	}

	// Supersede SHL-4 -> SHL-1.
	out, errOut, err = runPlanCLISplit(t, "", "issue", "supersede", "SHL-4", "SHL-1", "--json")
	if err != nil || errOut != "" {
		t.Fatalf("supersede --json: err=%v stderr=%q", err, errOut)
	}
	supRes := decodePlanEnvelope(t, out)
	if supRes["mode"] != "supersede" || supRes["state"] != linear.StateCanceled {
		t.Fatalf("unexpected supersede result: %+v", supRes)
	}

	// 5. Fail closed (no silent direct fallback) when --host is set or MCP tool child is active!
	mutCount := len(fake.mutations)
	_, _, err = runPlanRootCLISplit(t, "", "--host", "http://127.0.0.1:1", "plan", "project", "create", "--name", "Nope")
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("--host unreachable should fail closed with exit 1, got err=%v exit=%d", err, exitCode(err))
	}

	root := newRootCmd()
	var mcpOut, mcpErr bytes.Buffer
	root.SetContext(mcp.WithToolChild(context.Background()))
	root.SetOut(&mcpOut)
	root.SetErr(&mcpErr)
	root.SetArgs([]string{"plan", "issue", "relate", "SHL-1", "SHL-3"})
	err = root.Execute()
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("MCP tool child unreachable should fail closed with exit 1, got err=%v exit=%d", err, exitCode(err))
	}

	// Verify --dry-run across milestone assign and issue verbs issues zero mutations.
	for _, dryArgs := range [][]string{
		{"milestone", "create", "960a9fcf1722", "--name", "Wave 9", "--dry-run"},
		{"milestone", "assign", "SHL-1", "--clear", "--dry-run"},
		{"issue", "duplicate", "SHL-3", "SHL-1", "--dry-run"},
		{"issue", "supersede", "SHL-3", "SHL-1", "--dry-run"},
		{"issue", "relate", "SHL-1", "SHL-3", "--dry-run"},
		{"issue", "unrelate", "SHL-1", "SHL-3", "--dry-run"},
	} {
		dOut, dErr, err := runPlanCLISplit(t, "", dryArgs...)
		if err != nil || !strings.Contains(dErr, "target:") || !strings.Contains(dOut, "dry-run:") {
			t.Fatalf("dry-run %v failed: out=%q errOut=%q err=%v", dryArgs, dOut, dErr, err)
		}
	}
	if len(fake.mutations) != mutCount {
		t.Fatalf("fail-closed or dry-run paths mutated Linear: %v", fake.mutations[mutCount:])
	}

	// Multi-account ambiguity without --account fails closed with exit 2 and sorted org list.
	store, err := planAccountStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertAccount(linear.AccountEntry{
		OrgID: "org-acme", OrgSlug: "acme", OrgName: "Acme",
		AuthKind: linear.AccountAuthKindAPIKey, APIKey: "lin_api_acme_123456",
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err = runPlanCLISplit(t, "", "project", "create", "--name", "Ambig")
	if err == nil || exitCode(err) != exitUsage || !strings.Contains(err.Error(), "acme, shllai") {
		t.Fatalf("multi-account ambiguity err=%v exit=%d, want exit 2 with sorted orgs", err, exitCode(err))
	}
}
