package linear

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestClient_GetProjectGraph_PaginatedAndComplexitySafe(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "lin_api_test_123456" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		queries = append(queries, req.Query)

		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "bySlug:"):
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"proj-1","name":"Plan Machine","slugId":"573761b6c268","state":"started",
				"content":"## Policy\n* **authority:** ` + "`build`" + `\n* **default_repo:** ` + "`hexokit`" + `",
				"url":"https://linear.app/shllai/project/plan-to-plan-573761b6c268",
				"updatedAt":"2026-12-25T20:00:00Z",
				"teams":{"nodes":[{"id":"team-1","key":"SHL","name":"Shll"}]}
			}]}}}`))
		case strings.Contains(req.Query, "issues(filter:"):
			if req.Variables["after"] == nil {
				_, _ = w.Write([]byte(`{"data":{"issues":{
					"nodes":[{
						"id":"iss-1","identifier":"SHL-1","title":"Research","url":"https://linear.app/shllai/issue/SHL-1",
						"updatedAt":"2026-12-25T20:00:00Z",
						"team":{"id":"team-1","key":"SHL"},
						"state":{"id":"st-done","name":"Done","type":"completed"},
						"children":{"nodes":[]},
						"labels":{"nodes":[{"name":"research","parent":{"name":"kind"}}]},
						"relations":{"nodes":[{"id":"rel-1","type":"blocks","relatedIssue":{"id":"iss-2","identifier":"SHL-2"}}]},
						"inverseRelations":{"nodes":[]},
						"comments":{"nodes":[{"id":"cm-1","body":"## Result\nWebGL wins.","createdAt":"2026-12-25T20:00:00Z","updatedAt":"2026-12-25T20:00:00Z"}]}
					}],
					"pageInfo":{"hasNextPage":true,"endCursor":"cursor-1"}
				}}}`))
			} else {
				_, _ = w.Write([]byte(`{"data":{"issues":{
					"nodes":[{
						"id":"iss-2","identifier":"SHL-2","title":"Build viewport","url":"https://linear.app/shllai/issue/SHL-2",
						"updatedAt":"2026-12-25T20:05:00Z",
						"team":{"id":"team-1","key":"SHL"},
						"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
						"children":{"nodes":[]},
						"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}},{"name":"hexokit","parent":{"name":"repo"}}]},
						"relations":{"nodes":[]},
						"inverseRelations":{"nodes":[{"id":"rel-1","type":"blocks","issue":{"id":"iss-1","identifier":"SHL-1"}}]},
						"comments":{"nodes":[]}
					}],
					"pageInfo":{"hasNextPage":false,"endCursor":""}
				}}}`))
			}
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	g, err := c.GetProjectGraph(context.Background(), "https://linear.app/shllai/project/plan-to-plan-573761b6c268/overview")
	if err != nil {
		t.Fatalf("GetProjectGraph: %v", err)
	}
	if len(g.Issues) != 2 {
		t.Fatalf("expected 2 paginated issues, got %d", len(g.Issues))
	}
	if g.Issues[0].Result == nil || !strings.Contains(g.Issues[0].Result.Body, "WebGL wins") {
		t.Fatalf("expected extracted ## Result on SHL-1, got %+v", g.Issues[0].Result)
	}
	if g.Issues[1].CanonicalState != StateReady || g.Issues[1].Repo != "hexokit" {
		t.Fatalf("expected Todo->Ready and repo=hexokit on SHL-2, got %+v", g.Issues[1])
	}
	// Verify frontier computes SHL-2 as AI_READY immediately.
	f := ComputeFrontier(g)
	if len(f.AIFrontier) != 1 || f.AIFrontier[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected SHL-2 in AIFrontier, got %+v", f.AIFrontier)
	}
	if len(queries) != 3 {
		t.Fatalf("expected 3 queries (1 project + 2 issue pages), got %d", len(queries))
	}
}

func TestClient_EnsureTeamSchema_CreatesMissingOnly(t *testing.T) {
	createdStates := 0
	createdLabels := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "team(id:"):
			_, _ = w.Write([]byte(`{"data":{"team":{
				"id":"t1","key":"ENG",
				"states":{"nodes":[
					{"id":"s-b","name":"Backlog","type":"backlog"},
					{"id":"s-t","name":"Todo","type":"unstarted"},
					{"id":"s-p","name":"In Progress","type":"started"},
					{"id":"s-d","name":"Done","type":"completed"},
					{"id":"s-c","name":"Canceled","type":"canceled"},
					{"id":"s-u","name":"Duplicate","type":"canceled"}
				]},
				"labels":{"nodes":[{"id":"g1","name":"kind","isGroup":true},{"id":"l1","name":"build","isGroup":false,"parent":{"id":"g1","name":"kind"}}]}
			}}}`))
		case strings.Contains(req.Query, "workflowStateCreate"):
			createdStates++
			_, _ = w.Write([]byte(`{"data":{"workflowStateCreate":{"success":true}}}`))
		case strings.Contains(req.Query, "issueLabelCreate"):
			createdLabels++
			_, _ = w.Write([]byte(`{"data":{"issueLabelCreate":{"success":true,"issueLabel":{"id":"new-lbl"}}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	res, err := c.EnsureTeamSchema(context.Background(), "t1")
	if err != nil {
		t.Fatalf("EnsureTeamSchema: %v", err)
	}
	if createdStates != 0 || len(res.CreatedStates) != 0 {
		t.Fatalf("expected 0 workflowStateCreate calls on default team, got createdStates=%d res=%+v", createdStates, res)
	}
	// kind: build already existed; research, prototype, decision, gate created = 4.
	// exec: group + 5 child labels (fab, code, agent, operator, human) created = 6.
	// Total created = 10.
	if createdLabels != 10 || len(res.CreatedLabels) != 10 {
		t.Fatalf("expected 10 created labels (4 kind + 6 exec), got %d (%+v)", createdLabels, res.CreatedLabels)
	}
	if !strings.Contains(strings.Join(res.CreatedLabels, ","), "exec:operator") {
		t.Fatalf("expected exec:operator in CreatedLabels, got %+v", res.CreatedLabels)
	}
}

func TestClient_GetProjectRevision_NewestOfProjectIssueComment(t *testing.T) {
	var query string
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		query = req.Query
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, tc := range []struct{ name, project, issue, comment, want string }{
		{"issue newest", "2026-12-25T10:00:00Z", "2026-12-25T12:00:00Z", "2026-12-25T11:00:00Z", "2026-12-25T12:00:00Z"},
		{"comment newest", "2026-12-25T10:00:00Z", "2026-12-25T11:00:00Z", "2026-12-25T13:00:00Z", "2026-12-25T13:00:00Z"},
		{"project newest", "2026-12-25T14:00:00Z", "2026-12-25T11:00:00Z", "2026-12-25T13:00:00Z", "2026-12-25T14:00:00Z"},
	} {
		body = `{"data":{"project":{"updatedAt":"` + tc.project + `"},` +
			`"issues":{"nodes":[{"updatedAt":"` + tc.issue + `"}]},` +
			`"comments":{"nodes":[{"updatedAt":"` + tc.comment + `"}]}}}`
		got, err := c.GetProjectRevision(context.Background(), "proj-1")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got.Format(time.RFC3339) != tc.want {
			t.Errorf("%s: revision = %s, want %s", tc.name, got.Format(time.RFC3339), tc.want)
		}
	}
	// Issues stay a top-level connection (query complexity).
	if !strings.Contains(query, "issues(filter:") || strings.Contains(query, "project(id: $id) { updatedAt issues") {
		t.Errorf("unexpected probe shape: %s", query)
	}
}

// A proxy's error page reaches logs and responses, so only its start is kept,
// with the key redacted even where the cut would split it.
func TestClient_NonJSONErrorBodyIsTruncated(t *testing.T) {
	const key = "lin_api_test_123456"
	page := strings.Repeat("x", maxErrorBodyBytes-5) + key + strings.Repeat("é", 4000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	c, err := NewClient(key, WithEndpoint(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = c.Viewer(context.Background())
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "linear HTTP 502: xxx") || len(msg) > maxErrorBodyBytes+40 || !utf8.ValidString(msg) {
		t.Errorf("error of %d bytes: %s", len(msg), msg)
	}
	if strings.Contains(msg, "lin_a") {
		t.Errorf("part of the key survived: %s", msg)
	}
}

func TestClient_UpdateProjectStatus_ResolvesAndCaches(t *testing.T) {
	statusQueries := 0
	var updates []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "projectStatuses("):
			statusQueries++
			_, _ = w.Write([]byte(`{"data":{"projectStatuses":{"nodes":[
				{"id":"ps-backlog","name":"Backlog","type":"backlog"},
				{"id":"ps-custom-started","name":"Testing","type":"started"},
				{"id":"ps-started","name":"In Progress","type":"started"},
				{"id":"ps-completed","name":"Completed","type":"completed"},
				{"id":"ps-canceled","name":"Canceled","type":"canceled"}
			]}}}`))
		case strings.Contains(req.Query, "projectUpdate("):
			updates = append(updates, req.Variables)
			_, _ = w.Write([]byte(`{"data":{"projectUpdate":{"success":true}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	c, err := NewClient(
		"lin_api_test_123456",
		WithEndpoint(srv.URL),
		WithProjectStatusesTTL(5*time.Minute),
		WithClientClock(func() time.Time { return now }),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// First update fetches projectStatuses and prefers canonical "In Progress" over custom "Testing".
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusStarted); err != nil {
		t.Fatalf("UpdateProjectStatus(started): %v", err)
	}
	// Second update within TTL reuses cached projectStatuses (zero extra query).
	now = now.Add(2 * time.Minute)
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusCompleted); err != nil {
		t.Fatalf("UpdateProjectStatus(completed): %v", err)
	}
	if statusQueries != 1 {
		t.Fatalf("projectStatuses queries = %d, want 1 (cached)", statusQueries)
	}
	if len(updates) != 2 {
		t.Fatalf("projectUpdate calls = %d, want 2", len(updates))
	}
	in0 := updates[0]["input"].(map[string]any)
	in1 := updates[1]["input"].(map[string]any)
	if updates[0]["id"] != "proj-1" || in0["statusId"] != "ps-started" {
		t.Errorf("first projectUpdate = %+v, want id=proj-1 statusId=ps-started", updates[0])
	}
	if updates[1]["id"] != "proj-1" || in1["statusId"] != "ps-completed" {
		t.Errorf("second projectUpdate = %+v, want id=proj-1 statusId=ps-completed", updates[1])
	}

	// Advancing past TTL triggers a fresh projectStatuses query.
	now = now.Add(4 * time.Minute)
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusStarted); err != nil {
		t.Fatalf("UpdateProjectStatus after TTL: %v", err)
	}
	if statusQueries != 2 {
		t.Fatalf("projectStatuses queries after TTL = %d, want 2", statusQueries)
	}
}

func TestClient_UpdateProjectStatus_ErrorsAndFallbackName(t *testing.T) {
	updateSuccess := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "projectStatuses("):
			_, _ = w.Write([]byte(`{"data":{"projectStatuses":{"nodes":[
				{"id":"ps-custom","name":"Executing","type":"started"}
			]}}}`))
		case strings.Contains(req.Query, "projectUpdate("):
			if updateSuccess {
				_, _ = w.Write([]byte(`{"data":{"projectUpdate":{"success":true}}}`))
			} else {
				_, _ = w.Write([]byte(`{"data":{"projectUpdate":{"success":false}}}`))
			}
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// Falls back to first matching status when canonical name isn't present.
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusStarted); err != nil {
		t.Fatalf("fallback started status failed: %v", err)
	}
	// Missing status type in workspace returns descriptive error.
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusCompleted); err == nil || !strings.Contains(err.Error(), "completed") {
		t.Fatalf("expected missing completed status error, got %v", err)
	}
	// Invalid status type fails before hitting network.
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusType("bogus")); err == nil {
		t.Fatal("expected invalid status type error")
	}
	// Empty projectID fails validation.
	if err := c.UpdateProjectStatus(context.Background(), "   ", ProjectStatusStarted); err == nil {
		t.Fatal("expected empty projectID error")
	}
	// projectUpdate returning success=false fails.
	updateSuccess = false
	if err := c.UpdateProjectStatus(context.Background(), "proj-1", ProjectStatusStarted); err == nil || !strings.Contains(err.Error(), "success=false") {
		t.Fatalf("expected success=false error, got %v", err)
	}
}

func TestClient_GetProject_PrefersStatusTypeOverLegacyState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "bySlug:"):
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"proj-1","name":"Custom","slugId":"abc123def456",
				"state":"executing",
				"status":{"id":"ps-1","name":"Executing","type":"started"},
				"url":"https://linear.app/shllai/project/custom-abc123def456",
				"updatedAt":"2026-12-27T10:00:00Z",
				"teams":{"nodes":[{"id":"team-1","key":"SHL","name":"Shll"}]}
			}]}}}`))
		case strings.Contains(req.Query, "projects(first:"):
			_, _ = w.Write([]byte(`{"data":{"projects":{"nodes":[{
				"id":"proj-1","name":"Custom","slugId":"abc123def456",
				"state":"executing",
				"status":{"id":"ps-1","name":"Executing","type":"started"},
				"url":"https://linear.app/shllai/project/custom-abc123def456",
				"updatedAt":"2026-12-27T10:00:00Z"
			}]}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	proj, err := c.GetProject(context.Background(), "abc123def456")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if proj.State != string(ProjectStatusStarted) {
		t.Errorf("GetProject State = %q, want %q", proj.State, ProjectStatusStarted)
	}
	list, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(list) != 1 || list[0].State != string(ProjectStatusStarted) {
		t.Errorf("ListProjects = %+v, want State=%q", list, ProjectStatusStarted)
	}
}

func TestClient_GetProjectRevisions_BatchesAliasedQueryAndChunks(t *testing.T) {
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Minute)
	t2 := t0.Add(5 * time.Minute)

	var reqCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !strings.Contains(body.Query, "p0_project:") {
			// Single-ID path delegates to GetProjectRevision.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"project":  map[string]any{"updatedAt": t0},
					"issues":   map[string]any{"nodes": []any{}},
					"comments": map[string]any{"nodes": []any{}},
				},
			})
			return
		}
		data := map[string]any{}
		for i := 0; ; i++ {
			idKey := fmt.Sprintf("id%d", i)
			rawID, ok := body.Variables[idKey]
			if !ok {
				break
			}
			id, _ := rawID.(string)
			pTime, iTime, cTime := t0, t0, t0
			if id == "proj-2" {
				iTime = t1
			}
			if id == "proj-4" {
				cTime = t2
			}
			data[fmt.Sprintf("p%d_project", i)] = map[string]any{"updatedAt": pTime}
			data[fmt.Sprintf("p%d_issues", i)] = map[string]any{"nodes": []any{map[string]any{"updatedAt": iTime}}}
			data[fmt.Sprintf("p%d_comments", i)] = map[string]any{"nodes": []any{map[string]any{"updatedAt": cTime}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatal(err)
	}

	// 0 IDs -> 0 HTTP requests.
	revs, err := c.GetProjectRevisions(context.Background(), nil)
	if err != nil || len(revs) != 0 || reqCount != 0 {
		t.Fatalf("0 IDs: revs=%v err=%v reqCount=%d", revs, err, reqCount)
	}

	// 1 ID -> delegates to single GetProjectRevision.
	revs, err = c.GetProjectRevisions(context.Background(), []string{"proj-0"})
	if err != nil || !revs["proj-0"].Equal(t0) || reqCount != 1 {
		t.Fatalf("1 ID: revs=%v err=%v reqCount=%d", revs, err, reqCount)
	}

	// 5 IDs (with duplicate) -> exactly 1 batched HTTP request.
	reqCount = 0
	revs, err = c.GetProjectRevisions(context.Background(), []string{"proj-0", "proj-1", "proj-2", "proj-3", "proj-4", "proj-2"})
	if err != nil {
		t.Fatalf("5 IDs: %v", err)
	}
	if reqCount != 1 {
		t.Fatalf("5 IDs sent %d HTTP requests, want 1", reqCount)
	}
	if !revs["proj-0"].Equal(t0) || !revs["proj-2"].Equal(t1) || !revs["proj-4"].Equal(t2) {
		t.Fatalf("unexpected batched revisions: %v", revs)
	}

	// 18 IDs -> 2 chunked HTTP requests (15 + 3).
	reqCount = 0
	var many []string
	for i := 0; i < 18; i++ {
		many = append(many, fmt.Sprintf("p-%02d", i))
	}
	revs, err = c.GetProjectRevisions(context.Background(), many)
	if err != nil || len(revs) != 18 || reqCount != 2 {
		t.Fatalf("18 IDs: len=%d err=%v reqCount=%d, want len=18 reqCount=2", len(revs), err, reqCount)
	}
}

func TestClient_Viewer_FetchesOrganization(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotQuery = req.Query
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"viewer":{
			"id":"user-1","name":"Sahil","email":"sahil@shll.ai",
			"organization":{"id":"org-1","urlKey":"ShllAI","name":"shll.ai"}
		}}}`))
	}))
	defer srv.Close()

	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.Viewer(context.Background())
	if err != nil {
		t.Fatalf("Viewer: %v", err)
	}
	if !strings.Contains(gotQuery, "organization") || !strings.Contains(gotQuery, "urlKey") {
		t.Errorf("Viewer query missing organization { id urlKey name }: %s", gotQuery)
	}
	if v.ID != "user-1" || v.Email != "sahil@shll.ai" {
		t.Errorf("unexpected viewer: %+v", v)
	}
	if v.Organization == nil || v.Organization.ID != "org-1" || v.Organization.URLKey != "shllai" || v.Organization.Name != "shll.ai" {
		t.Fatalf("unexpected organization: %+v", v.Organization)
	}
}

func TestProjectSummary_HasLabel(t *testing.T) {
	p := ProjectSummary{Labels: []string{" Roadmap ", "Plan"}}
	if !p.HasLabel("plan") || !p.HasLabel("PLAN") || !p.HasLabel("roadmap") {
		t.Fatalf("expected case-insensitive label matches on %+v", p.Labels)
	}
	if p.HasLabel("") || p.HasLabel("   ") || p.HasLabel("missing") {
		t.Fatalf("unexpected positive HasLabel match on %+v", p.Labels)
	}
}

func TestClient_ListProjectsAndByLabel(t *testing.T) {
	var queries []gqlRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		queries = append(queries, req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "eqIgnoreCase: $label"):
			_, _ = w.Write([]byte(`{"data":{"projects":{"nodes":[
				{"id":"p-old","name":"Old Plan","slugId":"aaaa1111aaaa","state":"started","url":"https://linear.app/shllai/project/old-aaaa1111aaaa","updatedAt":"2026-12-28T10:00:00Z","labels":{"nodes":[{"name":"Plan"}]}},
				{"id":"p-new","name":"New Plan","slugId":"bbbb2222bbbb","state":"planned","url":"https://linear.app/shllai/project/new-bbbb2222bbbb","updatedAt":"2026-12-29T10:00:00Z","labels":{"nodes":[{"name":"plan"},{"name":"q1"}]}}
			]}}}`))
		case strings.Contains(req.Query, "projects(first: 50)"):
			_, _ = w.Write([]byte(`{"data":{"projects":{"nodes":[
				{"id":"p-unlabeled","name":"Company Ops","slugId":"cccc3333cccc","state":"started","url":"https://linear.app/shllai/project/ops-cccc3333cccc","updatedAt":"2026-12-29T12:00:00Z","labels":{"nodes":[{"name":"ops"}]}},
				{"id":"p-labeled","name":"Grid Plan","slugId":"dddd4444dddd","state":"started","url":"https://linear.app/shllai/project/gd-dddd4444dddd","updatedAt":"2026-12-29T08:00:00Z","labels":{"nodes":[{"name":"plan"}]}}
			]}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatal(err)
	}

	all, err := c.ListProjects(context.Background())
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(all) != 2 || all[0].SlugID != "cccc3333cccc" || !all[1].HasLabel("plan") || all[0].HasLabel("plan") {
		t.Fatalf("unexpected ListProjects output: %+v", all)
	}

	labeled, err := c.ListProjectsByLabel(context.Background(), "plan")
	if err != nil {
		t.Fatalf("ListProjectsByLabel: %v", err)
	}
	if len(labeled) != 2 || labeled[0].SlugID != "bbbb2222bbbb" || labeled[1].SlugID != "aaaa1111aaaa" {
		t.Fatalf("expected sorted labeled projects, got %+v", labeled)
	}
	if !labeled[0].HasLabel("plan") || !labeled[1].HasLabel("plan") {
		t.Fatalf("expected Labels populated on labeled results: %+v", labeled)
	}
	if queries[1].Variables["label"] != "plan" {
		t.Fatalf("expected parameterized $label variable, got %+v", queries[1].Variables)
	}
	if _, err := c.ListProjectsByLabel(context.Background(), "   "); err == nil {
		t.Fatal("expected error for empty label")
	}
}

func TestClient_ProjectLabels_AddRemovePreserveExisting(t *testing.T) {
	projectLabels := []ProjectLabel{
		{ID: "pl-road", Name: "roadmap", Color: "#64748b"},
		{ID: "pl-q1", Name: "q1", Color: "#0ea5e9"},
	}
	projLabelIDs := []string{"pl-road", "pl-q1"}
	var updates [][]string
	var createdLabels []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "bySlug:"):
			var nodes []ProjectLabel
			for _, id := range projLabelIDs {
				for _, pl := range projectLabels {
					if pl.ID == id {
						nodes = append(nodes, pl)
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"bySlug": map[string]any{
						"nodes": []any{map[string]any{
							"id": "proj-1", "name": "Roadmap Plan", "slugId": "573761b6c268", "state": "started",
							"url": "https://linear.app/shllai/project/p-573761b6c268", "updatedAt": "2026-12-30T10:00:00Z",
							"teams":  map[string]any{"nodes": []any{}},
							"labels": map[string]any{"nodes": nodes},
						}},
					},
				},
			})
		case strings.Contains(req.Query, "projectLabels("):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"projectLabels": map[string]any{"nodes": projectLabels}},
			})
		case strings.Contains(req.Query, "projectLabelCreate("):
			inp := req.Variables["input"].(map[string]any)
			name, _ := inp["name"].(string)
			color, _ := inp["color"].(string)
			createdLabels = append(createdLabels, name)
			newLbl := ProjectLabel{ID: "pl-plan", Name: name, Color: color}
			projectLabels = append(projectLabels, newLbl)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"projectLabelCreate": map[string]any{"success": true, "projectLabel": newLbl},
				},
			})
		case strings.Contains(req.Query, "projectUpdate("):
			inp := req.Variables["input"].(map[string]any)
			rawIDs := inp["labelIds"].([]any)
			ids := make([]string, 0, len(rawIDs))
			for _, raw := range rawIDs {
				ids = append(ids, raw.(string))
			}
			projLabelIDs = ids
			updates = append(updates, ids)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projectUpdate": map[string]any{"success": true}}})
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	ctx := context.Background()

	// 1. AddProjectLabel creates workspace `plan` label and appends pl-plan while keeping pl-road & pl-q1.
	proj, changed, err := c.AddProjectLabel(ctx, "573761b6c268", PlanProjectLabel, PlanProjectLabelColor)
	if err != nil || !changed || proj.SlugID != "573761b6c268" {
		t.Fatalf("AddProjectLabel: proj=%+v changed=%v err=%v", proj, changed, err)
	}
	if len(createdLabels) != 1 || createdLabels[0] != PlanProjectLabel {
		t.Fatalf("createdLabels = %v", createdLabels)
	}
	if len(updates) != 1 || strings.Join(updates[0], ",") != "pl-road,pl-q1,pl-plan" {
		t.Fatalf("expected preserved labels + plan, got updates=%v", updates)
	}

	// 2. Repeat AddProjectLabel is a no-op (changed=false, no mutation).
	_, changed, err = c.AddProjectLabel(ctx, "573761b6c268", "PLAN", PlanProjectLabelColor)
	if err != nil || changed || len(updates) != 1 {
		t.Fatalf("repeat AddProjectLabel: changed=%v err=%v updates=%v", changed, err, updates)
	}

	// 3. RemoveProjectLabel removes only pl-plan, preserving pl-road & pl-q1.
	_, changed, err = c.RemoveProjectLabel(ctx, "573761b6c268", PlanProjectLabel)
	if err != nil || !changed {
		t.Fatalf("RemoveProjectLabel: changed=%v err=%v", changed, err)
	}
	if len(updates) != 2 || strings.Join(updates[1], ",") != "pl-road,pl-q1" {
		t.Fatalf("expected preserved labels after remove, got updates=%v", updates)
	}

	// 4. Repeat RemoveProjectLabel is a no-op (changed=false, no mutation).
	_, changed, err = c.RemoveProjectLabel(ctx, "573761b6c268", PlanProjectLabel)
	if err != nil || changed || len(updates) != 2 {
		t.Fatalf("repeat RemoveProjectLabel: changed=%v err=%v updates=%v", changed, err, updates)
	}
}

func TestClient_EnsurePlanSchema_ProvisionsProjectLabel(t *testing.T) {
	hasProjectLabel := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "team(id:"):
			_, _ = w.Write([]byte(`{"data":{"team":{
				"id":"t1","key":"ENG",
				"states":{"nodes":[
					{"id":"s0","name":"Backlog","type":"backlog"},
					{"id":"s1","name":"Todo","type":"unstarted"},
					{"id":"s2","name":"In Progress","type":"started"},
					{"id":"s3","name":"Done","type":"completed"},
					{"id":"s4","name":"Canceled","type":"canceled"},
					{"id":"s-u","name":"Duplicate","type":"canceled"}
				]},
				"labels":{"nodes":[
					{"id":"g1","name":"kind","isGroup":true},
					{"id":"l1","name":"build","parent":{"id":"g1","name":"kind"}},
					{"id":"l2","name":"research","parent":{"id":"g1","name":"kind"}},
					{"id":"l3","name":"prototype","parent":{"id":"g1","name":"kind"}},
					{"id":"l4","name":"decision","parent":{"id":"g1","name":"kind"}},
					{"id":"l5","name":"gate","parent":{"id":"g1","name":"kind"}},
					{"id":"g2","name":"exec","isGroup":true},
					{"id":"e1","name":"fab","parent":{"id":"g2","name":"exec"}},
					{"id":"e2","name":"code","parent":{"id":"g2","name":"exec"}},
					{"id":"e3","name":"agent","parent":{"id":"g2","name":"exec"}},
					{"id":"e4","name":"operator","parent":{"id":"g2","name":"exec"}},
					{"id":"e5","name":"human","parent":{"id":"g2","name":"exec"}}
				]}
			}}}`))
		case strings.Contains(req.Query, "projectLabels("):
			if hasProjectLabel {
				_, _ = w.Write([]byte(`{"data":{"projectLabels":{"nodes":[{"id":"pl-1","name":"plan","color":"#22c55e"}]}}}`))
			} else {
				_, _ = w.Write([]byte(`{"data":{"projectLabels":{"nodes":[]}}}`))
			}
		case strings.Contains(req.Query, "projectLabelCreate("):
			hasProjectLabel = true
			_, _ = w.Write([]byte(`{"data":{"projectLabelCreate":{"success":true,"projectLabel":{"id":"pl-1","name":"plan","color":"#22c55e"}}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	res1, err := c.EnsurePlanSchema(context.Background(), "t1")
	if err != nil {
		t.Fatalf("EnsurePlanSchema (create): %v", err)
	}
	if !strings.Contains(strings.Join(res1.CreatedLabels, ","), "project:plan") {
		t.Fatalf("expected project:plan in CreatedLabels, got %+v", res1)
	}

	res2, err := c.EnsurePlanSchema(context.Background(), "t1")
	if err != nil {
		t.Fatalf("EnsurePlanSchema (exists): %v", err)
	}
	if !strings.Contains(strings.Join(res2.ExistedLabels, ","), "project:plan") {
		t.Fatalf("expected project:plan in ExistedLabels, got %+v", res2)
	}
}

func TestTeamSchema_FindStateID_DefaultAndTypeFallback(t *testing.T) {
	fresh := TeamSchema{
		States: []WorkflowState{
			{ID: "st-b", Name: "Backlog", Type: "backlog"},
			{ID: "st-t", Name: "Todo", Type: "unstarted"},
			{ID: "st-p", Name: "In Progress", Type: "started"},
			{ID: "st-d", Name: "Done", Type: "completed"},
			{ID: "st-c", Name: "Canceled", Type: "canceled"},
			{ID: "st-u", Name: "Duplicate", Type: "canceled"},
		},
	}
	for _, tc := range []struct {
		query string
		want  string
		ok    bool
	}{
		{"Backlog", "st-b", true},
		{"Ready", "st-t", true},
		{"todo", "st-t", true},
		{"In Progress", "st-p", true},
		{"Done", "st-d", true},
		{"Canceled", "st-c", true},
		{"Cancelled", "st-c", true},
		{"In Review", "", false},
		{"Needs Input", "", false},
	} {
		got, ok := fresh.FindStateID(tc.query)
		if got != tc.want || ok != tc.ok {
			t.Errorf("fresh.FindStateID(%q) = (%q, %v), want (%q, %v)", tc.query, got, ok, tc.want, tc.ok)
		}
	}

	// Renamed built-in states fall back by WorkflowState.Type while excluding
	// specialized states (Needs Input, In Review, Duplicate).
	custom := TeamSchema{
		States: []WorkflowState{
			{ID: "st-ni", Name: "Needs Input", Type: "unstarted"},
			{ID: "st-q", Name: "Up Next", Type: "unstarted"},
			{ID: "st-ir", Name: "In Review", Type: "started"},
			{ID: "st-w", Name: "Working", Type: "started"},
			{ID: "st-dup", Name: "Duplicate", Type: "canceled"},
			{ID: "st-wont", Name: "Wontfix", Type: "canceled"},
			{ID: "st-ship", Name: "Shipped", Type: "completed"},
		},
	}
	for _, tc := range []struct {
		query string
		want  string
		ok    bool
	}{
		{"Ready", "st-q", true},
		{"In Progress", "st-w", true},
		{"Canceled", "st-wont", true},
		{"Done", "st-ship", true},
		{"In Review", "st-ir", true},
		{"Needs Input", "st-ni", true},
		{"Backlog", "", false},
	} {
		got, ok := custom.FindStateID(tc.query)
		if got != tc.want || ok != tc.ok {
			t.Errorf("custom.FindStateID(%q) = (%q, %v), want (%q, %v)", tc.query, got, ok, tc.want, tc.ok)
		}
	}

	// Never fall back by type into specialized states if the built-in state is missing.
	onlySpecialized := TeamSchema{
		States: []WorkflowState{
			{ID: "st-ni", Name: "Needs Input", Type: "unstarted"},
			{ID: "st-ir", Name: "In Review", Type: "started"},
			{ID: "st-dup", Name: "Duplicate", Type: "canceled"},
		},
	}
	for _, query := range []string{"Ready", "In Progress", "Canceled"} {
		if got, ok := onlySpecialized.FindStateID(query); ok || got != "" {
			t.Errorf("onlySpecialized.FindStateID(%q) = (%q, %v), want empty/false", query, got, ok)
		}
	}
}

func TestClient_GetProjectGraph_MilestonesAndRelatedRelations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "bySlug:"):
			if !strings.Contains(req.Query, "projectMilestones(first: 50)") {
				t.Fatalf("expected projectMilestones in GetProjectGraph lookup query: %s", req.Query)
			}
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"proj-1","name":"Grid Pages","slugId":"112233445566","state":"started",
				"url":"https://linear.app/shllai/project/grid-pages-112233445566",
				"updatedAt":"2026-12-31T10:00:00Z",
				"teams":{"nodes":[{"id":"team-1","key":"SHL","name":"Shll"}]},
				"projectMilestones":{"nodes":[
					{"id":"ms-2","name":"Wave 2","description":"Polish","targetDate":"2027-01-15","sortOrder":2.0},
					{"id":"ms-1","name":"Wave 1","description":"Foundation","targetDate":"2027-01-05","sortOrder":1.0}
				]}
			}]}}}`))
		case strings.Contains(req.Query, "issues(filter:"):
			_, _ = w.Write([]byte(`{"data":{"issues":{
				"nodes":[
					{
						"id":"iss-1","identifier":"SHL-1","title":"Schema","url":"https://linear.app/shllai/issue/SHL-1",
						"updatedAt":"2026-12-31T10:00:00Z",
						"team":{"id":"team-1","key":"SHL"},
						"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
						"projectMilestone":{"id":"ms-1","name":"Wave 1"},
						"children":{"nodes":[]},
						"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}}]},
						"relations":{"nodes":[
							{"id":"rel-b","type":"blocks","relatedIssue":{"id":"iss-2","identifier":"SHL-2"}},
							{"id":"rel-r1","type":"related","relatedIssue":{"id":"iss-3","identifier":"SHL-3"}}
						]},
						"inverseRelations":{"nodes":[
							{"id":"rel-r2","type":"related","issue":{"id":"iss-4","identifier":"SHL-4"}},
							{"id":"rel-r1-dup","type":"related","issue":{"id":"iss-3","identifier":"SHL-3"}}
						]},
						"comments":{"nodes":[]}
					},
					{
						"id":"iss-2","identifier":"SHL-2","title":"UI","url":"https://linear.app/shllai/issue/SHL-2",
						"updatedAt":"2026-12-31T10:01:00Z",
						"team":{"id":"team-1","key":"SHL"},
						"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
						"projectMilestone":{"id":"ms-2","name":"Wave 2"},
						"children":{"nodes":[]},
						"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}}]},
						"relations":{"nodes":[]},
						"inverseRelations":{"nodes":[{"id":"rel-b","type":"blocks","issue":{"id":"iss-1","identifier":"SHL-1"}}]},
						"comments":{"nodes":[]}
					},
					{
						"id":"iss-3","identifier":"SHL-3","title":"Context note","url":"https://linear.app/shllai/issue/SHL-3",
						"updatedAt":"2026-12-31T10:02:00Z",
						"team":{"id":"team-1","key":"SHL"},
						"state":{"id":"st-backlog","name":"Backlog","type":"backlog"},
						"children":{"nodes":[]},
						"labels":{"nodes":[{"name":"research","parent":{"name":"kind"}}]},
						"relations":{"nodes":[]},
						"inverseRelations":{"nodes":[]},
						"comments":{"nodes":[]}
					},
					{
						"id":"iss-4","identifier":"SHL-4","title":"Old attempt","url":"https://linear.app/shllai/issue/SHL-4",
						"updatedAt":"2026-12-31T10:03:00Z",
						"team":{"id":"team-1","key":"SHL"},
						"state":{"id":"st-canceled","name":"Canceled","type":"canceled"},
						"children":{"nodes":[]},
						"labels":{"nodes":[{"name":"research","parent":{"name":"kind"}}]},
						"relations":{"nodes":[]},
						"inverseRelations":{"nodes":[]},
						"comments":{"nodes":[]}
					}
				],
				"pageInfo":{"hasNextPage":false,"endCursor":""}
			}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	g, err := c.GetProjectGraph(context.Background(), "112233445566")
	if err != nil {
		t.Fatalf("GetProjectGraph: %v", err)
	}
	if len(g.Milestones) != 2 || g.Milestones[0].ID != "ms-1" || g.Milestones[1].ID != "ms-2" {
		t.Fatalf("milestones order/fields wrong: %+v", g.Milestones)
	}
	if g.Milestones[0].Description != "Foundation" || g.Milestones[0].TargetDate != "2027-01-05" || g.Milestones[0].SortOrder != 1.0 {
		t.Fatalf("milestone metadata wrong: %+v", g.Milestones[0])
	}
	shl1 := g.Issues[0]
	if shl1.MilestoneID != "ms-1" || shl1.MilestoneName != "Wave 1" {
		t.Fatalf("SHL-1 milestone = (%q, %q)", shl1.MilestoneID, shl1.MilestoneName)
	}
	if strings.Join(shl1.Blocks, ",") != "SHL-2" || len(shl1.BlockedBy) != 0 {
		t.Fatalf("SHL-1 blocks/blocked_by = %v / %v", shl1.Blocks, shl1.BlockedBy)
	}
	if strings.Join(shl1.Related, ",") != "SHL-3,SHL-4" {
		t.Fatalf("SHL-1 related = %v, want [SHL-3 SHL-4]", shl1.Related)
	}
	if len(shl1.RelatedRelationIDs) != 3 {
		t.Fatalf("expected 3 RelatedRelationIDs recorded, got %+v", shl1.RelatedRelationIDs)
	}

	// Verify related links to Backlog/Canceled never block SHL-1 or inflate UnlockCount.
	f := ComputeFrontier(g)
	if len(f.AIFrontier) != 1 || f.AIFrontier[0].Issue.Identifier != "SHL-1" || f.AIFrontier[0].UnlockCount != 1 {
		t.Fatalf("expected SHL-1 ready with unlock_count=1, got %+v", f.AIFrontier)
	}
}

func TestClient_GetIssue_MilestoneAndRelated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(req.Query, "projectMilestone { id name }") {
			t.Fatalf("GetIssue missing projectMilestone selection: %s", req.Query)
		}
		_, _ = w.Write([]byte(`{"data":{"issue":{
			"id":"iss-1","identifier":"SHL-1","title":"Schema","url":"https://linear.app/shllai/issue/SHL-1",
			"updatedAt":"2026-12-31T10:00:00Z",
			"team":{"id":"team-1","key":"SHL"},
			"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
			"projectMilestone":{"id":"ms-1","name":"Wave 1"},
			"children":{"nodes":[]},
			"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}}]},
			"relations":{"nodes":[{"id":"r1","type":"related","relatedIssue":{"id":"iss-2","identifier":"SHL-2"}}]},
			"inverseRelations":{"nodes":[{"id":"r2","type":"Related","issue":{"id":"iss-3","identifier":"SHL-3"}}]},
			"comments":{"nodes":[]}
		}}}`))
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	iss, err := c.GetIssue(context.Background(), "SHL-1")
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if iss.MilestoneID != "ms-1" || iss.MilestoneName != "Wave 1" {
		t.Fatalf("milestone = (%q, %q)", iss.MilestoneID, iss.MilestoneName)
	}
	if strings.Join(iss.Related, ",") != "SHL-2,SHL-3" {
		t.Fatalf("related = %v, want [SHL-2 SHL-3]", iss.Related)
	}
}

func TestClient_PlanningPrimitives_ProjectsMilestonesAndRelations(t *testing.T) {
	var seenRelationTypes []string
	var milestoneUpdates []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "projectStatuses("):
			_, _ = w.Write([]byte(`{"data":{"projectStatuses":{"nodes":[
				{"id":"ps-planned","name":"Planned","type":"planned"},
				{"id":"ps-started","name":"In Progress","type":"started"}
			]}}}`))
		case strings.Contains(req.Query, "projectCreate("):
			inp := req.Variables["input"].(map[string]any)
			if inp["name"] != "Grid Q1" || inp["statusId"] != "ps-planned" {
				t.Fatalf("unexpected projectCreate input: %+v", inp)
			}
			_, _ = w.Write([]byte(`{"data":{"projectCreate":{"success":true,"project":{
				"id":"proj-new","name":"Grid Q1","slugId":"aa11bb22cc33","state":"planned",
				"status":{"id":"ps-planned","name":"Planned","type":"planned"},
				"description":"Short desc",
				"content":"## Policy\n- **authority:** ` + "`deliver`" + `\n",
				"url":"https://linear.app/shllai/project/grid-q1-aa11bb22cc33",
				"updatedAt":"2026-12-31T10:00:00Z",
				"teams":{"nodes":[{"id":"team-1","key":"SHL","name":"Shll"}]},
				"labels":{"nodes":[{"id":"pl-plan","name":"plan","color":"#22c55e"}]}
			}}}}`))
		case strings.Contains(req.Query, "bySlug:"):
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"proj-new","name":"Grid Q1","slugId":"aa11bb22cc33","state":"planned",
				"url":"https://linear.app/shllai/project/grid-q1-aa11bb22cc33",
				"updatedAt":"2026-12-31T10:00:00Z",
				"teams":{"nodes":[{"id":"team-1","key":"SHL","name":"Shll"}]},
				"projectMilestones":{"nodes":[
					{"id":"ms-2","name":"Wave 2","sortOrder":2},
					{"id":"ms-1","name":"Wave 1","description":"Core","targetDate":"2027-01-15","sortOrder":1}
				]}
			}]}}}`))
		case strings.Contains(req.Query, "projectMilestoneCreate("):
			inp := req.Variables["input"].(map[string]any)
			if inp["projectId"] != "proj-new" || inp["name"] != "Wave 1" || inp["targetDate"] != "2027-01-15" {
				t.Fatalf("unexpected projectMilestoneCreate input: %+v", inp)
			}
			_, _ = w.Write([]byte(`{"data":{"projectMilestoneCreate":{"success":true,"projectMilestone":{
				"id":"ms-1","name":"Wave 1","description":"Core","targetDate":"2027-01-15","sortOrder":1
			}}}}`))
		case strings.Contains(req.Query, "issueUpdate("):
			inp := req.Variables["input"].(map[string]any)
			milestoneUpdates = append(milestoneUpdates, inp["projectMilestoneId"])
			var msBlock string
			if inp["projectMilestoneId"] != nil {
				msBlock = `"projectMilestone":{"id":"ms-1","name":"Wave 1"},`
			}
			_, _ = w.Write([]byte(`{"data":{"issueUpdate":{"success":true,"issue":{
				"id":"iss-1","identifier":"SHL-1","title":"Build","url":"https://linear.app/shllai/issue/SHL-1",
				"updatedAt":"2026-12-31T10:00:00Z",
				"team":{"id":"team-1","key":"SHL","name":"Shll"},
				"project":{"id":"proj-new","slugId":"aa11bb22cc33","name":"Grid Q1"},
				` + msBlock + `
				"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
				"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}}]}
			}}}}`))
		case strings.Contains(req.Query, "issueRelationCreate("):
			inp := req.Variables["input"].(map[string]any)
			relType, _ := inp["type"].(string)
			seenRelationTypes = append(seenRelationTypes, relType)
			_, _ = w.Write([]byte(`{"data":{"issueRelationCreate":{"success":true,"issueRelation":{"id":"rel-` + relType + `"}}}}`))
		case strings.Contains(req.Query, "issue(id:"):
			_, _ = w.Write([]byte(`{"data":{"issue":{
				"id":"iss-2","identifier":"SHL-2","title":"Dup","url":"https://linear.app/shllai/issue/SHL-2",
				"updatedAt":"2026-12-31T10:00:00Z",
				"team":{"id":"team-1","key":"SHL","name":"Shll"},
				"project":{"id":"proj-new","slugId":"aa11bb22cc33","name":"Grid Q1"},
				"state":{"id":"st-canceled","name":"Canceled","type":"canceled"},
				"children":{"nodes":[]},
				"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}}]},
				"relations":{"nodes":[
					{"id":"rel-dup","type":"duplicate","relatedIssue":{"id":"iss-1","identifier":"SHL-1"}},
					{"id":"rel-blk","type":"blocks","relatedIssue":{"id":"iss-3","identifier":"SHL-3"}},
					{"id":"rel-rel","type":"related","relatedIssue":{"id":"iss-4","identifier":"SHL-4"}}
				]},
				"inverseRelations":{"nodes":[]},
				"comments":{"nodes":[]}
			}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	ctx := context.Background()

	statusID, err := c.ResolveProjectStatusID(ctx, ProjectStatusPlanned)
	if err != nil || statusID != "ps-planned" {
		t.Fatalf("ResolveProjectStatusID = (%q, %v)", statusID, err)
	}
	proj, err := c.CreateProject(ctx, CreateProjectInput{
		Name:        "Grid Q1",
		TeamIDs:     []string{"team-1"},
		Description: "Short desc",
		Content:     "## Policy\n- **authority:** `deliver`\n",
		StatusID:    statusID,
		LabelIDs:    []string{"pl-plan"},
	})
	if err != nil || proj.SlugID != "aa11bb22cc33" || proj.Policy.Authority != AuthorityDeliver {
		t.Fatalf("CreateProject = (%+v, %v)", proj, err)
	}

	gotProj, milestones, err := c.ListProjectMilestones(ctx, "aa11bb22cc33")
	if err != nil || gotProj.ID != "proj-new" || len(milestones) != 2 || milestones[0].ID != "ms-1" {
		t.Fatalf("ListProjectMilestones = (%+v, %+v, %v)", gotProj, milestones, err)
	}

	order := 1.0
	ms, err := c.CreateProjectMilestone(ctx, CreateProjectMilestoneInput{
		ProjectID:   "proj-new",
		Name:        "Wave 1",
		Description: "Core",
		TargetDate:  "2027-01-15",
		SortOrder:   &order,
	})
	if err != nil || ms.ID != "ms-1" || ms.TargetDate != "2027-01-15" {
		t.Fatalf("CreateProjectMilestone = (%+v, %v)", ms, err)
	}

	msID := "ms-1"
	assigned, err := c.UpdateIssueMilestone(ctx, "iss-1", &msID)
	if err != nil || assigned.MilestoneID != "ms-1" || assigned.TeamName != "Shll" || assigned.ProjectSlug != "aa11bb22cc33" || assigned.ProjectName != "Grid Q1" {
		t.Fatalf("UpdateIssueMilestone(assign) = (%+v, %v)", assigned, err)
	}
	cleared, err := c.UpdateIssueMilestone(ctx, "iss-1", nil)
	if err != nil || cleared.MilestoneID != "" {
		t.Fatalf("UpdateIssueMilestone(clear) = (%+v, %v)", cleared, err)
	}
	if len(milestoneUpdates) != 2 || milestoneUpdates[0] != "ms-1" || milestoneUpdates[1] != nil {
		t.Fatalf("milestoneUpdates = %+v, want [ms-1 <nil>]", milestoneUpdates)
	}

	relID, err := c.CreateRelatedRelation(ctx, "iss-1", "iss-2")
	if err != nil || relID != "rel-related" {
		t.Fatalf("CreateRelatedRelation = (%q, %v)", relID, err)
	}
	dupID, err := c.CreateDuplicateRelation(ctx, "iss-2", "iss-1")
	if err != nil || dupID != "rel-duplicate" {
		t.Fatalf("CreateDuplicateRelation = (%q, %v)", dupID, err)
	}
	if strings.Join(seenRelationTypes, ",") != "related,duplicate" {
		t.Fatalf("seenRelationTypes = %v", seenRelationTypes)
	}

	iss, err := c.GetIssue(ctx, "SHL-2")
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if iss.TeamName != "Shll" || iss.ProjectSlug != "aa11bb22cc33" || iss.ProjectName != "Grid Q1" {
		t.Fatalf("issue target context fields = %+v", iss)
	}
	if len(iss.DuplicateRelationIDs) != 1 || iss.DuplicateRelationIDs[0].TargetKey != "SHL-1" {
		t.Fatalf("DuplicateRelationIDs = %+v", iss.DuplicateRelationIDs)
	}
	if strings.Join(iss.Blocks, ",") != "SHL-3" || strings.Join(iss.Related, ",") != "SHL-4" {
		t.Fatalf("blocks/related isolation broken: blocks=%v related=%v", iss.Blocks, iss.Related)
	}
}

func TestClient_ExecLabelsAndUpdateIssueLabels(t *testing.T) {
	var updatedLabelIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "issue(id:"):
			_, _ = w.Write([]byte(`{"data":{"issue":{
				"id":"iss-9","identifier":"SHL-9","title":"Exec labeled","url":"https://linear.app/shllai/issue/SHL-9",
				"updatedAt":"2026-12-31T10:00:00Z",
				"team":{"id":"team-1","key":"SHL"},
				"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
				"children":{"nodes":[]},
				"labels":{"nodes":[
					{"id":"lbl-exec-op","name":"operator","parent":{"name":"exec"}},
					{"id":"lbl-mode-ma","name":"merge-auto","parent":{"name":"mode"}}
				]},
				"relations":{"nodes":[]},
				"inverseRelations":{"nodes":[]},
				"comments":{"nodes":[]}
			}}}`))
		case strings.Contains(req.Query, "issueUpdate("):
			inp := req.Variables["input"].(map[string]any)
			for _, raw := range inp["labelIds"].([]any) {
				updatedLabelIDs = append(updatedLabelIDs, raw.(string))
			}
			_, _ = w.Write([]byte(`{"data":{"issueUpdate":{"success":true,"issue":{
				"id":"iss-9","identifier":"SHL-9","title":"Exec labeled","url":"https://linear.app/shllai/issue/SHL-9",
				"updatedAt":"2026-12-31T10:05:00Z",
				"team":{"id":"team-1","key":"SHL"},
				"state":{"id":"st-todo","name":"Todo","type":"unstarted"},
				"labels":{"nodes":[{"id":"lbl-exec-code","name":"code","parent":{"name":"exec"}}]}
			}}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, _ := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	iss, err := c.GetIssue(context.Background(), "SHL-9")
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if iss.ExecutionMode != ExecutionModeOperator || iss.Mode != MergeModeMergeAuto {
		t.Fatalf("parsed ExecutionMode=%q Mode=%q, want operator/merge-auto", iss.ExecutionMode, iss.Mode)
	}
	if strings.Join(iss.LabelIDs, ",") != "lbl-exec-op,lbl-mode-ma" {
		t.Fatalf("LabelIDs = %v", iss.LabelIDs)
	}
	updated, err := c.UpdateIssueLabels(context.Background(), iss.ID, []string{"lbl-exec-code"})
	if err != nil || updated.ExecutionMode != ExecutionModeCode {
		t.Fatalf("UpdateIssueLabels = (%+v, %v)", updated, err)
	}
	if strings.Join(updatedLabelIDs, ",") != "lbl-exec-code" {
		t.Fatalf("sent labelIds = %v", updatedLabelIDs)
	}
}

func TestClient_PermissionErrorDetection(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		body       string
		wantCode   string
	}{
		{
			name:       "http 403 non-json",
			statusCode: http.StatusForbidden,
			body:       "Forbidden by workspace policy lin_api_secret_token",
		},
		{
			name:       "http 403 empty graphql errors",
			statusCode: http.StatusForbidden,
			body:       `{"data":null}`,
		},
		{
			name:       "graphql FORBIDDEN extension code",
			statusCode: http.StatusOK,
			body:       `{"errors":[{"message":"You do not have access to this team","extensions":{"code":"FORBIDDEN"}}]}`,
			wantCode:   "FORBIDDEN",
		},
		{
			name:       "graphql PERMISSION_DENIED extension code",
			statusCode: http.StatusOK,
			body:       `{"errors":[{"message":"Insufficient permissions","extensions":{"code":"PERMISSION_DENIED"}}]}`,
			wantCode:   "PERMISSION_DENIED",
		},
		{
			name:       "graphql AUTHENTICATION_ERROR extension code",
			statusCode: http.StatusOK,
			body:       `{"errors":[{"message":"Token lacks write scope","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`,
			wantCode:   "AUTHENTICATION_ERROR",
		},
		{
			name:       "graphql permission message without extension code",
			statusCode: http.StatusOK,
			body:       `{"errors":[{"message":"User does not have permission to update issue"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c, err := NewClient("lin_api_secret_token", WithEndpoint(srv.URL))
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			_, err = c.Viewer(context.Background())
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var permErr *PermissionError
			if !errors.As(err, &permErr) {
				t.Fatalf("expected *PermissionError, got %T (%v)", err, err)
			}
			if !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected errors.Is(err, ErrPermissionDenied), got %v", err)
			}
			if tc.wantCode != "" && permErr.Code != tc.wantCode {
				t.Errorf("permErr.Code = %q, want %q", permErr.Code, tc.wantCode)
			}
			if strings.Contains(err.Error(), "lin_api_secret_token") {
				t.Errorf("secret leaked in error: %s", err.Error())
			}
		})
	}
}

func TestClient_IssueTimestamps_CreatedStartedCompletedAndNullStarted(t *testing.T) {
	var seenQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		seenQueries = append(seenQueries, req.Query)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "bySlug:"):
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"proj-1","name":"Timing Plan","slugId":"573761b6c268","state":"started",
				"url":"https://linear.app/shllai/project/timing-573761b6c268",
				"updatedAt":"2026-12-30T12:00:00Z",
				"teams":{"nodes":[{"id":"team-1","key":"SHL","name":"Shll"}]}
			}]}}}`))
		case strings.Contains(req.Query, "issues(filter:"):
			_, _ = w.Write([]byte(`{"data":{"issues":{
				"nodes":[
					{
						"id":"iss-1","identifier":"SHL-1","title":"Completed normally","url":"https://linear.app/shllai/issue/SHL-1",
						"createdAt":"2026-12-30T10:00:00Z",
						"startedAt":"2026-12-30T10:15:00Z",
						"completedAt":"2026-12-30T10:38:00Z",
						"updatedAt":"2026-12-30T10:38:00Z",
						"state":{"id":"st-done","name":"Done","type":"completed"},
						"children":{"nodes":[]},"labels":{"nodes":[]},"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},"comments":{"nodes":[]}
					},
					{
						"id":"iss-2","identifier":"SHL-2","title":"Instant done","url":"https://linear.app/shllai/issue/SHL-2",
						"createdAt":"2026-12-30T09:00:00Z",
						"startedAt":null,
						"completedAt":"2026-12-30T11:00:00Z",
						"updatedAt":"2026-12-30T11:00:00Z",
						"state":{"id":"st-done","name":"Done","type":"completed"},
						"children":{"nodes":[]},"labels":{"nodes":[]},"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},"comments":{"nodes":[]}
					},
					{
						"id":"iss-3","identifier":"SHL-3","title":"Active issue","url":"https://linear.app/shllai/issue/SHL-3",
						"createdAt":"2026-12-30T11:00:00Z",
						"startedAt":"2026-12-30T11:46:00Z",
						"completedAt":null,
						"updatedAt":"2026-12-30T11:50:00Z",
						"state":{"id":"st-prog","name":"In Progress","type":"started"},
						"children":{"nodes":[]},"labels":{"nodes":[]},"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},"comments":{"nodes":[]}
					}
				],
				"pageInfo":{"hasNextPage":false,"endCursor":""}
			}}}`))
		case strings.Contains(req.Query, "issue(id:"):
			_, _ = w.Write([]byte(`{"data":{"issue":{
				"id":"iss-2","identifier":"SHL-2","title":"Instant done","url":"https://linear.app/shllai/issue/SHL-2",
				"createdAt":"2026-12-30T09:00:00Z",
				"startedAt":null,
				"completedAt":"2026-12-30T11:00:00Z",
				"updatedAt":"2026-12-30T11:00:00Z",
				"state":{"id":"st-done","name":"Done","type":"completed"},
				"children":{"nodes":[]},"labels":{"nodes":[]},"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},"comments":{"nodes":[]}
			}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	c, err := NewClient("lin_api_test_123456", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	g, err := c.GetProjectGraph(context.Background(), "573761b6c268")
	if err != nil {
		t.Fatalf("GetProjectGraph: %v", err)
	}
	if len(g.Issues) != 3 {
		t.Fatalf("got %d issues, want 3", len(g.Issues))
	}

	// Verify GraphQL query asks for createdAt, startedAt, completedAt.
	foundIssuesQuery := false
	for _, q := range seenQueries {
		if strings.Contains(q, "issues(filter:") {
			foundIssuesQuery = true
			for _, field := range []string{"createdAt", "startedAt", "completedAt"} {
				if !strings.Contains(q, field) {
					t.Errorf("fetchProjectIssuesPage query missing %q", field)
				}
			}
		}
	}
	if !foundIssuesQuery {
		t.Fatal("expected issues(filter:) query")
	}

	wantCreated1 := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	wantStarted1 := time.Date(2026, 12, 30, 10, 15, 0, 0, time.UTC)
	wantCompleted1 := time.Date(2026, 12, 30, 10, 38, 0, 0, time.UTC)
	if !g.Issues[0].CreatedAt.Equal(wantCreated1) {
		t.Errorf("SHL-1 CreatedAt = %v, want %v", g.Issues[0].CreatedAt, wantCreated1)
	}
	if g.Issues[0].StartedAt == nil || !g.Issues[0].StartedAt.Equal(wantStarted1) {
		t.Errorf("SHL-1 StartedAt = %v, want %v", g.Issues[0].StartedAt, wantStarted1)
	}
	if g.Issues[0].CompletedAt == nil || !g.Issues[0].CompletedAt.Equal(wantCompleted1) {
		t.Errorf("SHL-1 CompletedAt = %v, want %v", g.Issues[0].CompletedAt, wantCompleted1)
	}

	// Instant-Done issue: StartedAt must remain nil.
	if g.Issues[1].StartedAt != nil {
		t.Errorf("SHL-2 StartedAt = %v, want nil", g.Issues[1].StartedAt)
	}
	if g.Issues[1].CompletedAt == nil || !g.Issues[1].CompletedAt.Equal(time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("SHL-2 CompletedAt = %v, want 2026-12-30T11:00:00Z", g.Issues[1].CompletedAt)
	}

	// Active issue: CompletedAt must remain nil.
	if g.Issues[2].StartedAt == nil || !g.Issues[2].StartedAt.Equal(time.Date(2026, 12, 30, 11, 46, 0, 0, time.UTC)) {
		t.Errorf("SHL-3 StartedAt = %v, want 2026-12-30T11:46:00Z", g.Issues[2].StartedAt)
	}
	if g.Issues[2].CompletedAt != nil {
		t.Errorf("SHL-3 CompletedAt = %v, want nil", g.Issues[2].CompletedAt)
	}

	// Single-issue GetIssue also requests and parses timestamps cleanly.
	iss2, err := c.GetIssue(context.Background(), "SHL-2")
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if !iss2.CreatedAt.Equal(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("GetIssue SHL-2 CreatedAt = %v, want 2026-12-30T09:00:00Z", iss2.CreatedAt)
	}
	if iss2.StartedAt != nil {
		t.Errorf("GetIssue SHL-2 StartedAt = %v, want nil", iss2.StartedAt)
	}
	if iss2.CompletedAt == nil || !iss2.CompletedAt.Equal(time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("GetIssue SHL-2 CompletedAt = %v, want 2026-12-30T11:00:00Z", iss2.CompletedAt)
	}
}
