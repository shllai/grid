package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/prstatus"
)

type fakeRetargetGQLState struct {
	mu              sync.Mutex
	clock           time.Time
	hasPausedStatus bool
	forbidMutation  string
	projectState    string
	projectContent  string
	issues          []*fakeRetargetGQLIssue
	nextSeq         int
	relations       []fakeRetargetGQLRel
	nextRelSeq      int
	writes          []string
}

type fakeRetargetGQLIssue struct {
	ID          string
	Identifier  string
	Title       string
	Description string
	URL         string
	State       string
	MilestoneID string
	Milestone   string
	ParentID    string
	ParentKey   string
	Repo        string
	ExecMode    string
	UpdatedAt   time.Time
	Comments    []linear.Comment
}

type fakeRetargetGQLRel struct {
	ID       string
	Type     string
	SourceID string
	TargetID string
}

func newFakeRetargetGQLState() *fakeRetargetGQLState {
	t0 := time.Date(2027, 1, 1, 1, 26, 0, 0, time.UTC)
	return &fakeRetargetGQLState{
		clock:           t0,
		hasPausedStatus: true,
		projectState:    "started",
		projectContent:  "## Goal\nShip Grid.\n\n## Policy\n- **authority:** `build`\n- **default_repo:** `grid`\n",
		nextSeq:         250,
		nextRelSeq:      10,
		issues: []*fakeRetargetGQLIssue{
			{
				ID:         "iss-190",
				Identifier: "SHL-190",
				Title:      "Prep",
				URL:        "https://linear.app/shllai/issue/SHL-190",
				State:      "Done",
				Repo:       "grid",
				ExecMode:   "code",
				UpdatedAt:  t0,
			},
			{
				ID:          "iss-191",
				Identifier:  "SHL-191",
				Title:       "3-layer DAG",
				Description: "Spec https://example.com/spec",
				URL:         "https://linear.app/shllai/issue/SHL-191",
				State:       "In Progress",
				MilestoneID: "ms-1",
				Milestone:   "M1",
				Repo:        "grid",
				ExecMode:    "fab",
				UpdatedAt:   t0,
				Comments: []linear.Comment{
					{ID: "cm-0", Body: "## Result\nDraft work ready.", CreatedAt: t0, UpdatedAt: t0},
					{ID: "cm-1", Body: "Notes https://example.com/notes", CreatedAt: t0, UpdatedAt: t0},
				},
			},
			{
				ID:         "iss-195",
				Identifier: "SHL-195",
				Title:      "Downstream wave",
				URL:        "https://linear.app/shllai/issue/SHL-195",
				State:      "Todo",
				Repo:       "grid",
				ExecMode:   "code",
				UpdatedAt:  t0,
			},
		},
		relations: []fakeRetargetGQLRel{
			{ID: "rel-190-191", Type: "blocks", SourceID: "iss-190", TargetID: "iss-191"},
			{ID: "rel-191-195", Type: "blocks", SourceID: "iss-191", TargetID: "iss-195"},
		},
	}
}

func (f *fakeRetargetGQLState) issueByRef(ref string) *fakeRetargetGQLIssue {
	for _, iss := range f.issues {
		if iss.ID == ref || iss.Identifier == ref {
			return iss
		}
	}
	return nil
}

func (f *fakeRetargetGQLState) rawIssue(iss *fakeRetargetGQLIssue) map[string]any {
	stateType := map[string]string{
		"Backlog":     "backlog",
		"Todo":        "unstarted",
		"In Progress": "started",
		"Done":        "completed",
		"Canceled":    "canceled",
	}[iss.State]
	if stateType == "" {
		stateType = "unstarted"
	}
	var ms any
	if iss.MilestoneID != "" {
		ms = map[string]any{"id": iss.MilestoneID, "name": iss.Milestone}
	}
	var parent any
	if iss.ParentID != "" {
		parent = map[string]any{"id": iss.ParentID, "identifier": iss.ParentKey}
	}
	var labels []any
	if iss.ExecMode != "" {
		labels = append(labels, map[string]any{"id": "lbl-exec-" + iss.ExecMode, "name": iss.ExecMode, "parent": map[string]any{"name": "exec"}})
	}
	if iss.Repo != "" {
		labels = append(labels, map[string]any{"id": "lbl-repo-" + iss.Repo, "name": iss.Repo, "parent": map[string]any{"name": "repo"}})
	}
	var rels, inv []any
	for _, rel := range f.relations {
		if rel.SourceID == iss.ID {
			if tgt := f.issueByRef(rel.TargetID); tgt != nil {
				rels = append(rels, map[string]any{
					"id":           rel.ID,
					"type":         rel.Type,
					"relatedIssue": map[string]any{"id": tgt.ID, "identifier": tgt.Identifier},
				})
			}
		}
		if rel.TargetID == iss.ID {
			if src := f.issueByRef(rel.SourceID); src != nil {
				inv = append(inv, map[string]any{
					"id":    rel.ID,
					"type":  rel.Type,
					"issue": map[string]any{"id": src.ID, "identifier": src.Identifier},
				})
			}
		}
	}
	var comments []any
	for _, cm := range iss.Comments {
		comments = append(comments, map[string]any{
			"id":        cm.ID,
			"body":      cm.Body,
			"createdAt": cm.CreatedAt,
			"updatedAt": cm.UpdatedAt,
		})
	}
	return map[string]any{
		"id":               iss.ID,
		"identifier":       iss.Identifier,
		"title":            iss.Title,
		"description":      iss.Description,
		"url":              iss.URL,
		"updatedAt":        iss.UpdatedAt,
		"team":             map[string]any{"id": "team-1", "key": "SHL", "name": "Shll"},
		"project":          map[string]any{"id": "proj-1", "slugId": planSlug, "name": "Grid Pages"},
		"state":            map[string]any{"id": "st-" + iss.State, "name": iss.State, "type": stateType},
		"projectMilestone": ms,
		"parent":           parent,
		"children":         nodes(),
		"labels":           nodes(labels...),
		"relations":        nodes(rels...),
		"inverseRelations": nodes(inv...),
		"comments":         nodes(comments...),
	}
}

func (f *fakeRetargetGQLState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	if f.forbidMutation != "" && strings.Contains(req.Query, f.forbidMutation) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errors": []any{map[string]any{
				"message":    "Permission denied",
				"extensions": map[string]any{"code": "FORBIDDEN"},
			}},
		})
		return
	}

	str := func(k string) string { v, _ := req.Variables[k].(string); return v }
	input, _ := req.Variables["input"].(map[string]any)

	projObj := map[string]any{
		"id": "proj-1", "name": "Grid Pages", "slugId": planSlug, "state": f.projectState,
		"url":     "https://linear.app/shllai/project/grid-pages-" + planSlug,
		"content": f.projectContent, "updatedAt": f.clock,
		"teams":             nodes(map[string]any{"id": "team-1", "key": "SHL", "name": "Shll"}),
		"projectMilestones": nodes(map[string]any{"id": "ms-1", "name": "M1", "sortOrder": 1}),
	}

	var data any
	switch {
	case strings.Contains(req.Query, "bySlug: projects"):
		data = map[string]any{"bySlug": nodes(projObj)}
	case strings.Contains(req.Query, "project(id: $id)"):
		data = map[string]any{"project": projObj}
	case strings.Contains(req.Query, "projectStatuses("):
		statuses := []any{
			map[string]any{"id": "ps-planned", "name": "Planned", "type": "planned"},
			map[string]any{"id": "ps-started", "name": "In Progress", "type": "started"},
			map[string]any{"id": "ps-done", "name": "Completed", "type": "completed"},
			map[string]any{"id": "ps-cancel", "name": "Canceled", "type": "canceled"},
		}
		if f.hasPausedStatus {
			statuses = append(statuses, map[string]any{"id": "ps-paused", "name": "Paused", "type": "paused"})
		}
		data = map[string]any{"projectStatuses": nodes(statuses...)}
	case strings.Contains(req.Query, "issues(filter:"):
		var raw []any
		for _, iss := range f.issues {
			raw = append(raw, f.rawIssue(iss))
		}
		p := nodes(raw...)
		p["pageInfo"] = map[string]any{"hasNextPage": false, "endCursor": ""}
		data = map[string]any{"issues": p}
	case strings.Contains(req.Query, "issue(id: $id)"):
		iss := f.issueByRef(str("id"))
		if iss == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": "Entity not found"}}})
			return
		}
		data = map[string]any{"issue": f.rawIssue(iss)}
	case strings.Contains(req.Query, "team(id: $id)"):
		data = map[string]any{"team": map[string]any{
			"id": "team-1", "key": "SHL",
			"states": nodes(
				map[string]any{"id": "st-Backlog", "name": "Backlog", "type": "backlog"},
				map[string]any{"id": "st-Todo", "name": "Todo", "type": "unstarted"},
				map[string]any{"id": "st-In Progress", "name": "In Progress", "type": "started"},
				map[string]any{"id": "st-Done", "name": "Done", "type": "completed"},
				map[string]any{"id": "st-Canceled", "name": "Canceled", "type": "canceled"},
			),
			"labels": nodes(
				map[string]any{"id": "lbl-exec-fab", "name": "fab", "parent": map[string]any{"name": "exec"}},
				map[string]any{"id": "lbl-exec-code", "name": "code", "parent": map[string]any{"name": "exec"}},
				map[string]any{"id": "lbl-repo-grid", "name": "grid", "parent": map[string]any{"name": "repo"}},
			),
		}}
	case strings.Contains(req.Query, "projectUpdate("):
		if stID, ok := input["statusId"].(string); ok {
			f.projectState = strings.TrimPrefix(stID, "ps-")
			f.writes = append(f.writes, "project_status:"+f.projectState)
		}
		if content, ok := input["content"].(string); ok {
			f.projectContent = content
			f.writes = append(f.writes, "project_content")
		}
		f.clock = f.clock.Add(time.Second)
		data = map[string]any{"projectUpdate": map[string]any{"success": true}}
	case strings.Contains(req.Query, "issueCreate("):
		key := fmt.Sprintf("SHL-%d", f.nextSeq)
		f.nextSeq++
		title, _ := input["title"].(string)
		desc, _ := input["description"].(string)
		stID, _ := input["stateId"].(string)
		stName := cmpStr(strings.TrimPrefix(stID, "st-"), "Backlog")
		created := &fakeRetargetGQLIssue{
			ID:          "iss-" + key,
			Identifier:  key,
			Title:       title,
			Description: desc,
			URL:         "https://linear.app/shllai/issue/" + key,
			State:       stName,
			Repo:        "grid",
			ExecMode:    "code",
			UpdatedAt:   f.clock,
		}
		f.issues = append(f.issues, created)
		f.clock = f.clock.Add(time.Second)
		f.writes = append(f.writes, "create_issue:"+key)
		data = map[string]any{"issueCreate": map[string]any{"success": true, "issue": f.rawIssue(created)}}
	case strings.Contains(req.Query, "issueUpdate("):
		iss := f.issueByRef(str("id"))
		if iss == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": "Entity not found"}}})
			return
		}
		if stID, ok := input["stateId"].(string); ok && stID != "" {
			iss.State = strings.TrimPrefix(stID, "st-")
			f.writes = append(f.writes, "state:"+iss.Identifier+"->"+iss.State)
		}
		if msID, ok := input["projectMilestoneId"].(string); ok {
			iss.MilestoneID = msID
			iss.Milestone = "M1"
			f.writes = append(f.writes, "milestone:"+iss.Identifier+"->"+msID)
		}
		f.clock = f.clock.Add(time.Second)
		iss.UpdatedAt = f.clock
		data = map[string]any{"issueUpdate": map[string]any{"success": true, "issue": f.rawIssue(iss)}}
	case strings.Contains(req.Query, "commentCreate("):
		issID, _ := input["issueId"].(string)
		body, _ := input["body"].(string)
		iss := f.issueByRef(issID)
		f.clock = f.clock.Add(time.Second)
		cm := linear.Comment{
			ID:        fmt.Sprintf("cm-%d", len(iss.Comments)+1),
			Body:      body,
			CreatedAt: f.clock,
			UpdatedAt: f.clock,
		}
		iss.Comments = append(iss.Comments, cm)
		f.writes = append(f.writes, "comment:"+iss.Identifier)
		data = map[string]any{"commentCreate": map[string]any{"success": true, "comment": map[string]any{
			"id": cm.ID, "body": cm.Body, "createdAt": cm.CreatedAt, "updatedAt": cm.UpdatedAt,
		}}}
	case strings.Contains(req.Query, "issueRelationCreate("):
		srcID, _ := input["issueId"].(string)
		dstID, _ := input["relatedIssueId"].(string)
		rType, _ := input["type"].(string)
		relID := fmt.Sprintf("rel-%d", f.nextRelSeq)
		f.nextRelSeq++
		f.relations = append(f.relations, fakeRetargetGQLRel{ID: relID, Type: rType, SourceID: srcID, TargetID: dstID})
		f.writes = append(f.writes, "rel_create:"+rType)
		data = map[string]any{"issueRelationCreate": map[string]any{"success": true, "issueRelation": map[string]any{"id": relID}}}
	case strings.Contains(req.Query, "issueRelationDelete("):
		delID := str("id")
		f.relations = slices.DeleteFunc(f.relations, func(r fakeRetargetGQLRel) bool { return r.ID == delID })
		f.writes = append(f.writes, "rel_delete:"+delID)
		data = map[string]any{"issueRelationDelete": map[string]any{"success": true}}
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": "unexpected query: " + req.Query}}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func doGridV2JSON(t *testing.T, handler http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderAPIVersion, "2")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func initDirtyGitWorktree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	if out, err := exec.Command("git", "init", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, string(out))
	}
	wt := filepath.Join(root, "wt")
	if out, err := exec.Command("git", "clone", remote, wt).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v\n%s", err, string(out))
	}
	runGitCmd := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", wt}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGitCmd("checkout", "-b", "main")
	_ = os.WriteFile(filepath.Join(wt, "app.go"), []byte("package main\n"), 0o600)
	runGitCmd("add", "app.go")
	runGitCmd("commit", "-m", "init")
	runGitCmd("push", "-u", "origin", "main")
	runGitCmd("checkout", "-b", "feat/shl-191")
	_ = os.WriteFile(filepath.Join(wt, "app.go"), []byte("package main\n// committed\n"), 0o600)
	runGitCmd("add", "app.go")
	runGitCmd("commit", "-m", "local work")
	_ = os.WriteFile(filepath.Join(wt, "app.go"), []byte("package main\n// dirty\n"), 0o600)
	_ = os.WriteFile(filepath.Join(wt, "untracked.txt"), []byte("temp\n"), 0o600)
	return wt
}

func TestPlanPauseAndRetargetAPI(t *testing.T) {
	rig := newGridPlanRig(t)
	gql := newFakeRetargetGQLState()
	gqlSrv := httptest.NewServer(gql)
	t.Cleanup(gqlSrv.Close)

	rig.srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient("lin_api_test_key", linear.WithEndpoint(gqlSrv.URL))
	})

	wtPath := initDirtyGitWorktree(t)
	prURL := "https://github.com/shllai/grid/pull/99"
	prs := prstatus.NewCollector(0)
	prs.Seed(map[string]prstatus.PRStatus{
		prURL: {Number: 99, URL: prURL, State: "open", Checks: "pending"},
	}, nil)
	rig.srv.plans.prs = prs
	rig.srv.plans.operatorAttempts = func() ([]operator.Attempt, error) {
		return []operator.Attempt{
			{
				ID:        "plan-" + planSlug + "-shl-191",
				Workspace: rig.hostID,
				IssueKey:  "SHL-191",
				Worktree:  wtPath,
				Branch:    "feat/shl-191",
				PR:        &operator.AttemptPR{Number: 99, RepoNWO: "shllai/grid"},
			},
		}, nil
	}

	// Bind plan so wake-on-resume has a bound workspace.
	code, _ := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"`+rig.hostID+`"}`)
	if code != http.StatusOK {
		t.Fatalf("bind status = %d", code)
	}

	sock := dialGridPlanSocket(t, rig)

	// 1. Pause dispatch via POST /api/plans/{id}/pause (and replay op_id).
	opPause := "op_01MB7EJD84FMNVSV117C66N810"
	code, pauseOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/pause", `{"paused":true,"op_id":"`+opPause+`"}`)
	if code != http.StatusOK || pauseOut["paused"] != true || pauseOut["project_state"] != "paused" {
		t.Fatalf("pause failed: %d %v", code, pauseOut)
	}
	sock.expect(planSlug)

	code, replayOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/pause", `{"paused":true,"op_id":"`+opPause+`"}`)
	if code != http.StatusOK || replayOut["idempotent_replay"] != true {
		t.Fatalf("pause op_id replay failed: %d %v", code, replayOut)
	}

	// Resume wakes bound workspace.
	code, resumeOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/pause", `{"paused":false}`)
	if code != http.StatusOK || resumeOut["paused"] != false || resumeOut["project_state"] != "started" {
		t.Fatalf("resume failed: %d %v", code, resumeOut)
	}
	woke := resumeOut["woke"].([]any)
	if len(woke) == 0 {
		t.Fatalf("expected wake on resume, got %v", resumeOut)
	}

	// 2. Retarget preview reports dirty/unpushed git worktree, PR, and downstream blockers.
	code, prevOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/retarget/preview", `{"issue_keys":["SHL-191"],"keep_later_waves_backlog":true}`)
	if code != http.StatusOK {
		t.Fatalf("preview failed: %d %v", code, prevOut)
	}
	affected := prevOut["affected_issues"].([]any)
	if len(affected) != 1 {
		t.Fatalf("affected = %v", affected)
	}
	a0 := affected[0].(map[string]any)
	wt := a0["worktree"].(map[string]any)
	if wt["exists"] != true || wt["dirty"] != true || wt["modified_count"] != float64(1) || wt["untracked_count"] != float64(1) || wt["unpushed_commits"] != float64(1) {
		t.Errorf("unexpected worktree preview: %v", wt)
	}
	if a0["recommended_strategy"] != "replace_issue" {
		t.Errorf("recommended_strategy = %v, want replace_issue", a0["recommended_strategy"])
	}
	downs := prevOut["downstream_blockers"].([]any)
	if len(downs) != 1 || downs[0].(map[string]any)["identifier"] != "SHL-195" || downs[0].(map[string]any)["would_move_to_backlog"] != true {
		t.Errorf("unexpected downstream_blockers: %v", downs)
	}

	// 3. Stale expected_updated_at on retarget apply returns 409 stale_issue.
	code, staleOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/retarget", `{
		"pause_dispatch": true,
		"keep_later_waves_backlog": true,
		"targets": [{"issue_key":"SHL-191","strategy":"keep_issue","expected_updated_at":"2026-01-01T00:00:00Z"}]
	}`)
	if code != http.StatusConflict || staleOut["code"] != "stale_issue" {
		t.Fatalf("expected 409 stale_issue, got %d %v", code, staleOut)
	}

	// 4. Permission error returns 403 linear_permission_denied.
	gql.mu.Lock()
	gql.forbidMutation = "projectUpdate"
	gql.mu.Unlock()
	code, permOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/pause", `{"paused":true}`)
	if code != http.StatusForbidden || permOut["code"] != "linear_permission_denied" {
		t.Fatalf("expected 403 linear_permission_denied, got %d %v", code, permOut)
	}
	gql.mu.Lock()
	gql.forbidMutation = ""
	gql.mu.Unlock()

	// 5. Apply replace_issue with op_id idempotency.
	opRetarget := "op_01MB7EJD84FMNVSV117C66N820"
	applyBody := `{
		"op_id": "` + opRetarget + `",
		"pause_dispatch": true,
		"keep_later_waves_backlog": true,
		"targets": [{
			"issue_key": "SHL-191",
			"strategy": "replace_issue",
			"replacement_title": "Scoped 3-layer DAG",
			"replacement_mode": "code",
			"reason": "Identity changed"
		}]
	}`
	code, applyOut := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/retarget", applyBody)
	if code != http.StatusOK || applyOut["paused"] != true {
		t.Fatalf("retarget apply failed: %d %v", code, applyOut)
	}
	outcomes := applyOut["outcomes"].([]any)
	if len(outcomes) != 1 || outcomes[0].(map[string]any)["replacement_key"] != "SHL-250" {
		t.Fatalf("unexpected outcomes: %v", outcomes)
	}
	if got := asJSON(t, applyOut["deferred_to_backlog"]); got != `["SHL-195"]` {
		t.Errorf("deferred_to_backlog = %s, want [\"SHL-195\"]", got)
	}

	// Op replay does not create a duplicate SHL-251.
	code, replayRetarget := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/retarget", applyBody)
	if code != http.StatusOK || replayRetarget["idempotent_replay"] != true {
		t.Fatalf("retarget op_id replay failed: %d %v", code, replayRetarget)
	}
	gql.mu.Lock()
	count251 := 0
	for _, iss := range gql.issues {
		if iss.Identifier == "SHL-251" {
			count251++
		}
	}
	gql.mu.Unlock()
	if count251 != 0 {
		t.Fatalf("idempotent replay must not create SHL-251")
	}

	// Verify GET /api/plans/{id} exposes superseded_by on SHL-191 and paused project state.
	code, detailOut := doGridV2JSON(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	if code != http.StatusOK {
		t.Fatalf("GET plan failed: %d %v", code, detailOut)
	}
	proj := detailOut["project"].(map[string]any)
	if proj["paused"] != true || proj["state"] != "paused" {
		t.Errorf("project = %v", proj)
	}
	sup191 := detailIssue(t, detailOut, "SHL-191")
	if sup191["superseded_by"] != "SHL-250" || sup191["canonical_state"] != "Canceled" {
		t.Errorf("SHL-191 after retarget = %v", sup191)
	}

	// 6. Concurrent singleflight followers with same op_id receive structured 409 stale_issue (not 502).
	var gqlMu sync.Mutex
	gateCh := make(chan struct{})
	gateActive := false
	gqlSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gqlMu.Lock()
		wait := gateActive
		gqlMu.Unlock()
		if wait {
			<-gateCh
		}
		gql.ServeHTTP(w, r)
	}))
	t.Cleanup(gqlSrv2.Close)
	rig.srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient("lin_api_test_key", linear.WithEndpoint(gqlSrv2.URL))
	})

	gqlMu.Lock()
	gateActive = true
	gqlMu.Unlock()

	staleOp := "op_01MB7EJD84FMNVSV117C66N830"
	staleBody := `{
		"op_id": "` + staleOp + `",
		"pause_dispatch": true,
		"targets": [{"issue_key":"SHL-195","strategy":"keep_issue","expected_updated_at":"2026-01-01T00:00:00Z"}]
	}`
	var wg sync.WaitGroup
	codes := make([]int, 2)
	errCodes := make([]any, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, out := doGridV2JSON(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/retarget", staleBody)
			codes[idx] = c
			errCodes[idx] = out["code"]
		}(i)
	}
	time.Sleep(40 * time.Millisecond)
	gqlMu.Lock()
	gateActive = false
	gqlMu.Unlock()
	close(gateCh)
	wg.Wait()
	for i := range 2 {
		if codes[i] != http.StatusConflict || errCodes[i] != "stale_issue" {
			t.Errorf("caller %d got status=%d code=%v, want 409 stale_issue", i, codes[i], errCodes[i])
		}
	}
}
