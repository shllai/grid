package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gridstore"
	"grid/internal/linear"
	"grid/internal/mcp"
	"grid/internal/settings"
)

type planTestRig struct {
	gql      *httptest.Server
	apiTS    *httptest.Server
	srv      *api.Server
	store    *gridstore.Store
	muxMgr   *gridstore.MuxManager
	svc      *gridstore.Service
	gridDir  string
	stateDir string
	keyPath  string
}

var activePlanRig *planTestRig

func seedGridWorkspace(t *testing.T, st *gridstore.Store, slug string) {
	t.Helper()
	if _, err := st.ResolveWorkspaceID(slug); err == nil {
		return
	}
	host, err := st.ReadHost()
	if err != nil {
		t.Fatalf("ReadHost: %v", err)
	}
	wsID := gridstore.NewWorkspaceID()
	doc := gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		Rev:           1,
		UpdatedAt:     time.Now().UTC(),
		ID:            wsID,
		Slug:          slug,
		Name:          slug,
		MuxID:         wsID,
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}
	if _, _, _, err := st.CreateWorkspace(doc, host.Rev, gridstore.OpSpec{}); err != nil {
		t.Fatalf("CreateWorkspace(%s): %v", slug, err)
	}
}

func testGridBinding(t *testing.T, slug string) string {
	t.Helper()
	if activePlanRig == nil {
		t.Fatal("activePlanRig is nil")
	}
	got, err := activePlanRig.store.GetPlanProject(slug)
	if err != nil {
		t.Fatalf("GetPlanProject(%s): %v", slug, err)
	}
	return got
}

func setGridOriginEnv(t *testing.T, rawURL string) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse URL %q: %v", rawURL, err)
	}
	t.Setenv("GRID_HOST", u.Hostname())
	t.Setenv("GRID_PORT", u.Port())
}

func setupPlanTestSeams(t *testing.T, handler http.HandlerFunc) (keyPath string, bindings map[string]string) {
	t.Helper()
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	cfgDir := filepath.Join(dir, "config")
	gridDir := filepath.Join(stateDir, "grid", "grid")
	keyPath = filepath.Join(dir, "linear-key")
	bindings = map[string]string{}

	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv(settings.ConfigDirEnv, cfgDir)
	t.Setenv("GRID_CONFIG_DIR", cfgDir)

	store := gridstore.NewStore(gridDir)
	seedGridWorkspace(t, store, "work-ws")
	muxDir, err := os.MkdirTemp("", "pl-mux-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(muxDir)
		_ = store.Close()
	})
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{})

	origKeyPath := planKeyPathFn
	origOAuthPath := planOAuthPathFn
	origEndpoint := planEndpoint
	origAuthURL := planOAuthAuthorizeURL
	origTokenURL := planOAuthTokenURL
	origOpenBrowser := planOpenBrowserFn
	origClientIDSetting := planOAuthClientIDSettingFn
	origRedirectURISetting := planOAuthRedirectURISettingFn
	origHostsPath := hostsPathFn
	origRig := activePlanRig

	gql := httptest.NewServer(handler)

	planKeyPathFn = func() (string, error) { return keyPath, nil }
	planOAuthPathFn = func() (string, error) { return filepath.Join(dir, "linear-oauth.json"), nil }
	planOAuthClientIDSettingFn = func() string { return "" }
	planOAuthRedirectURISettingFn = func() string { return "" }
	planOpenBrowserFn = func(context.Context, string) error { return nil }
	planEndpoint = gql.URL
	hostsPathFn = func() (string, error) { return filepath.Join(cfgDir, "hosts.yaml"), nil }

	router, srv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"mac-mini",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	srv.SetGridService(svc)
	accStore, err := planAccountStore()
	if err != nil {
		t.Fatal(err)
	}
	srv.SetLinearAccountStore(accStore)
	srv.SetLinearEndpoints(gql.URL, planOAuthAuthorizeURL, planOAuthTokenURL)

	apiTS := httptest.NewServer(router)
	setGridOriginEnv(t, apiTS.URL)

	rig := &planTestRig{
		gql:      gql,
		apiTS:    apiTS,
		srv:      srv,
		store:    store,
		muxMgr:   muxMgr,
		svc:      svc,
		gridDir:  gridDir,
		stateDir: stateDir,
		keyPath:  keyPath,
	}
	activePlanRig = rig

	t.Cleanup(func() {
		apiTS.Close()
		gql.Close()
		planKeyPathFn = origKeyPath
		planOAuthPathFn = origOAuthPath
		planEndpoint = origEndpoint
		planOAuthAuthorizeURL = origAuthURL
		planOAuthTokenURL = origTokenURL
		planOpenBrowserFn = origOpenBrowser
		planOAuthClientIDSettingFn = origClientIDSetting
		planOAuthRedirectURISettingFn = origRedirectURISetting
		hostsPathFn = origHostsPath
		activePlanRig = origRig
	})

	return keyPath, bindings
}

func runPlanCLI(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	if stdin != "" {
		root.SetIn(strings.NewReader(stdin))
	}
	root.SetArgs(append([]string{"plan"}, args...))
	err := root.Execute()
	return out.String(), err
}

func TestPlanAuth_SetStatusClearAndNeverLeaksKey(t *testing.T) {
	setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"viewer":{"id":"u1","name":"Sahil","email":"sahil@shll.ai"}}}`))
	})

	secret := "lin_api_super_secret_token_999"
	out, err := runPlanCLI(t, secret+"\n", "auth", "set", "-", "--json")
	if err != nil {
		t.Fatalf("auth set failed: %v (%s)", err, out)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("auth set leaked secret into stdout: %s", out)
	}

	out, err = runPlanCLI(t, "", "auth", "status", "--verify", "--json")
	if err != nil {
		t.Fatalf("auth status --verify failed: %v (%s)", err, out)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("auth status leaked secret into stdout: %s", out)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Configured bool   `json:"configured"`
			Source     string `json:"source"`
			Viewer     struct {
				Name string `json:"name"`
			} `json:"viewer"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if !env.OK || !env.Result.Configured || env.Result.Source != "file" || env.Result.Viewer.Name != "Sahil" {
		t.Fatalf("unexpected auth status: %+v", env)
	}

	out, err = runPlanCLI(t, "", "auth", "clear", "--json")
	if err != nil {
		t.Fatalf("auth clear failed: %v (%s)", err, out)
	}
}

func TestPlanBindShowFrontierAndResult(t *testing.T) {
	var lastComment string
	projectContent := "## Policy\n* **authority:** `build`\n* **default_repo:** `hexokit`"
	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		q, _ := body["query"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "bySlug:"):
			contentJSON, _ := json.Marshal(projectContent)
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"p1","name":"Plan Machine","slugId":"573761b6c268","state":"started",
				"content":` + string(contentJSON) + `,
				"url":"https://linear.app/shllai/project/plan-to-plan-573761b6c268",
				"updatedAt":"2026-12-25T20:00:00Z",
				"teams":{"nodes":[{"id":"t1","key":"SHL","name":"Shll"}]},
				"labels":{"nodes":[{"id":"pl-plan","name":"plan"}]}
			}]}}}`))
		case strings.Contains(q, "projectUpdate"):
			vars, _ := body["variables"].(map[string]any)
			in, _ := vars["input"].(map[string]any)
			if c, ok := in["content"].(string); ok {
				projectContent = c
			}
			_, _ = w.Write([]byte(`{"data":{"projectUpdate":{"success":true}}}`))
		case strings.Contains(q, "issues(filter:"):
			_, _ = w.Write([]byte(`{"data":{"issues":{"nodes":[
				{
					"id":"i1","identifier":"SHL-6","title":"Client + CLI","url":"https://linear.app/shllai/issue/SHL-6",
					"updatedAt":"2026-12-25T20:00:00Z","team":{"id":"t1","key":"SHL"},
					"state":{"id":"s-ready","name":"Ready","type":"unstarted"},
					"children":{"nodes":[]},
					"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}},{"name":"hexokit","parent":{"name":"repo"}}]},
					"relations":{"nodes":[{"id":"r1","type":"blocks","relatedIssue":{"id":"i2","identifier":"SHL-10"}}]},
					"inverseRelations":{"nodes":[]},"comments":{"nodes":[]}
				},
				{
					"id":"i2","identifier":"SHL-10","title":"Tick loop","url":"https://linear.app/shllai/issue/SHL-10",
					"updatedAt":"2026-12-25T20:00:00Z","team":{"id":"t1","key":"SHL"},
					"state":{"id":"s-ready","name":"Ready","type":"unstarted"},
					"children":{"nodes":[]},
					"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}},{"name":"hexokit","parent":{"name":"repo"}}]},
					"relations":{"nodes":[]},
					"inverseRelations":{"nodes":[{"id":"r1","type":"blocks","issue":{"id":"i1","identifier":"SHL-6"}}]},
					"comments":{"nodes":[]}
				}
			],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}`))
		case strings.Contains(q, "issue(id:"):
			_, _ = w.Write([]byte(`{"data":{"issue":{
				"id":"i1","identifier":"SHL-6","title":"Client + CLI","url":"https://linear.app/shllai/issue/SHL-6",
				"updatedAt":"2026-12-25T20:00:00Z","team":{"id":"t1","key":"SHL"},
				"state":{"id":"s-ready","name":"Ready","type":"unstarted"},
				"children":{"nodes":[]},
				"labels":{"nodes":[{"name":"build","parent":{"name":"kind"}}]},
				"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},"comments":{"nodes":[]}
			}}}`))
		case strings.Contains(q, "commentCreate"):
			vars, _ := body["variables"].(map[string]any)
			in, _ := vars["input"].(map[string]any)
			lastComment, _ = in["body"].(string)
			_, _ = w.Write([]byte(`{"data":{"commentCreate":{"success":true,"comment":{"id":"cm-9","body":"## Result\n\nShipped.","createdAt":"2026-12-25T21:00:00Z","updatedAt":"2026-12-25T21:00:00Z"}}}}`))
		default:
			t.Fatalf("unexpected query: %s", q)
		}
	})
	if err := linear.WriteKey(keyPath, "lin_api_file_key_123456"); err != nil {
		t.Fatal(err)
	}

	if out, err := runPlanCLI(t, "", "bind", "https://linear.app/shllai/project/plan-to-plan-573761b6c268/overview"); err != nil {
		t.Fatalf("bind failed: %v (%s)", err, out)
	}
	if got := testGridBinding(t, "work-ws"); got != "573761b6c268" {
		t.Fatalf("expected work-ws bound to 573761b6c268, got %q", got)
	}

	out, err := runPlanCLI(t, "", "frontier", "--json")
	if err != nil {
		t.Fatalf("frontier failed: %v (%s)", err, out)
	}
	var fEnv struct {
		OK     bool `json:"ok"`
		Result struct {
			ProjectSlug string `json:"project_slug"`
			AIFrontier  []struct {
				UnlockCount int                `json:"unlock_count"`
				Explanation linear.Explanation `json:"explanation"`
				Issue       struct {
					Identifier string `json:"identifier"`
				} `json:"issue"`
			} `json:"ai_frontier"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &fEnv); err != nil {
		t.Fatalf("unmarshal frontier: %v\n%s", err, out)
	}
	if !fEnv.OK || fEnv.Result.ProjectSlug != "573761b6c268" || len(fEnv.Result.AIFrontier) != 1 || fEnv.Result.AIFrontier[0].Issue.Identifier != "SHL-6" || fEnv.Result.AIFrontier[0].UnlockCount != 1 {
		t.Fatalf("unexpected frontier result: %+v", fEnv)
	}
	if fEnv.Result.AIFrontier[0].Explanation.Why == "" || fEnv.Result.AIFrontier[0].Explanation.NextToRun == "" {
		t.Fatalf("frontier --json missing explanation: %+v", fEnv.Result.AIFrontier[0])
	}

	showOut, err := runPlanCLI(t, "", "show")
	if err != nil {
		t.Fatalf("show failed: %v (%s)", err, showOut)
	}
	if !strings.Contains(showOut, "(next:") || !strings.Contains(showOut, "unblocked build ready for dispatch") || !strings.Contains(showOut, "owner_host=mac-mini") {
		t.Fatalf("show output missing explanation or owner_host:\n%s", showOut)
	}

	frontierOut, err := runPlanCLI(t, "", "frontier")
	if err != nil {
		t.Fatalf("frontier human failed: %v (%s)", err, frontierOut)
	}
	if !strings.Contains(frontierOut, "(next:") || !strings.Contains(frontierOut, "unblocked build ready for dispatch") {
		t.Fatalf("frontier output missing explanation:\n%s", frontierOut)
	}

	if out, err := runPlanCLI(t, "Shipped client + CLI.\n", "result", "SHL-6", "-"); err != nil {
		t.Fatalf("result failed: %v (%s)", err, out)
	}
	if !strings.HasPrefix(lastComment, "## Result\n") || !strings.Contains(lastComment, "Shipped client + CLI.") {
		t.Fatalf("unexpected comment body: %q", lastComment)
	}

	if out, err := runPlanCLI(t, "", "unbind"); err != nil {
		t.Fatalf("unbind failed: %v (%s)", err, out)
	}
	if got := testGridBinding(t, "work-ws"); got != "" {
		t.Fatalf("expected work-ws unbound, still %q", got)
	}
	if pol := linear.ParseProjectPolicy(projectContent); pol.OwnerHost != "" {
		t.Fatalf("expected owner_host cleared on unbind, got %q", pol.OwnerHost)
	}
}

func TestPlanBindUnbindOwnerHostFencingAndFailClosed(t *testing.T) {
	projectContent := "## Policy\n- **authority:** `build`\n- **owner_host:** `aws-01`\n"
	updates := 0
	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		q, _ := body["query"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "bySlug:"):
			contentJSON, _ := json.Marshal(projectContent)
			_, _ = w.Write([]byte(`{"data":{"bySlug":{"nodes":[{
				"id":"p1","name":"Plan Machine","slugId":"573761b6c268","state":"started",
				"content":` + string(contentJSON) + `,
				"url":"https://linear.app/shllai/project/plan-to-plan-573761b6c268",
				"updatedAt":"2026-12-25T20:00:00Z",
				"teams":{"nodes":[{"id":"t1","key":"SHL","name":"Shll"}]},
				"labels":{"nodes":[{"id":"pl-plan","name":"plan"}]}
			}]}}}`))
		case strings.Contains(q, "projectUpdate"):
			updates++
			vars, _ := body["variables"].(map[string]any)
			in, _ := vars["input"].(map[string]any)
			if c, ok := in["content"].(string); ok {
				projectContent = c
			}
			_, _ = w.Write([]byte(`{"data":{"projectUpdate":{"success":true}}}`))
		default:
			t.Fatalf("unexpected query: %s", q)
		}
	})
	if err := linear.WriteKey(keyPath, "lin_api_file_key_123456"); err != nil {
		t.Fatal(err)
	}

	// 1. Foreign owner without --takeover -> refused 409, zero writes.
	if _, err := runPlanCLI(t, "", "bind", "573761b6c268"); err == nil || !strings.Contains(err.Error(), "aws-01") || !strings.Contains(err.Error(), "takeover") {
		t.Fatalf("expected foreign-owner refusal, got err=%v", err)
	}
	if updates != 0 || testGridBinding(t, "work-ws") != "" {
		t.Fatalf("foreign refusal mutated state: updates=%d binding=%q", updates, testGridBinding(t, "work-ws"))
	}

	// 2. Foreign owner with --takeover -> transfers ownership and binds workspace.
	out, err := runPlanCLI(t, "", "bind", "573761b6c268", "--takeover", "--json")
	if err != nil {
		t.Fatalf("bind --takeover failed: %v (%s)", err, out)
	}
	if updates != 1 || linear.ParseProjectPolicy(projectContent).OwnerHost != "mac-mini" || testGridBinding(t, "work-ws") != "573761b6c268" {
		t.Fatalf("takeover state mismatch: updates=%d owner=%q binding=%q", updates, linear.ParseProjectPolicy(projectContent).OwnerHost, testGridBinding(t, "work-ws"))
	}
	if !strings.Contains(out, `"previous_owner": "aws-01"`) || !strings.Contains(out, `"takeover": true`) {
		t.Fatalf("unexpected takeover receipt:\n%s", out)
	}

	// 3. Second local workspace bound to same plan: unbinding one keeps owner_host.
	seedGridWorkspace(t, activePlanRig.store, "second-ws")
	if out, err := runPlanCLI(t, "", "bind", "573761b6c268", "-L", "second-ws", "--json"); err != nil {
		t.Fatalf("already-self bind second-ws failed: %v (%s)", err, out)
	}
	if updates != 1 {
		t.Fatalf("already-self bind should not issue a redundant projectUpdate: updates=%d", updates)
	}
	if out, err := runPlanCLI(t, "", "unbind", "-L", "second-ws", "--json"); err != nil {
		t.Fatalf("unbind second-ws failed: %v (%s)", err, out)
	} else if !strings.Contains(out, `"owner_host_cleared": false`) {
		t.Fatalf("expected owner_host_cleared=false while sibling bound:\n%s", out)
	}
	if linear.ParseProjectPolicy(projectContent).OwnerHost != "mac-mini" {
		t.Fatalf("owner_host dropped while sibling workspace still bound")
	}

	// 4. Unbinding when another host took over never clobbers foreign owner_host.
	projectContent = linear.UpdateProjectPolicy(projectContent, linear.PolicyPatch{OwnerHost: strPtr("aws-02")})
	if out, err := runPlanCLI(t, "", "unbind", "-L", "work-ws", "--json"); err != nil {
		t.Fatalf("unbind work-ws failed: %v (%s)", err, out)
	} else if !strings.Contains(out, `"owner_host_cleared": false`) {
		t.Fatalf("expected owner_host_cleared=false for foreign owner:\n%s", out)
	}
	if linear.ParseProjectPolicy(projectContent).OwnerHost != "aws-02" {
		t.Fatalf("foreign owner_host was clobbered: %q", linear.ParseProjectPolicy(projectContent).OwnerHost)
	}

	// 5. Fail-closed when server is unreachable (zero fallback writes).
	activePlanRig.apiTS.Close()
	if _, err := runPlanCLI(t, "", "bind", "573761b6c268", "-L", "work-ws"); err == nil || exitCode(err) != 1 {
		t.Fatalf("expected unreachable bind exit 1, got %v", err)
	}
	if testGridBinding(t, "work-ws") != "" {
		t.Fatalf("unreachable bind mutated state.db")
	}
}

func TestPlanCLI_MCPToolChildIsolation(t *testing.T) {
	setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
	})
	root := newRootCmd()
	root.SetContext(mcp.WithToolChild(context.Background()))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"plan", "list", "--host", "http://127.0.0.1:9999"})
	err := root.Execute()
	if err == nil || exitCode(err) != exitUsage || !strings.Contains(err.Error(), "MCP tool call") {
		t.Fatalf("expected usage error rejecting --host inside MCP tool child, got %v", err)
	}
}

func TestLinearDoctorCheck_AlwaysOK(t *testing.T) {
	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {})
	// Setting LINEAR_API_KEY env var alone is ignored and stays unconfigured.
	t.Setenv("LINEAR_API_KEY", "lin_api_env_ignored_123456")
	c := linearDoctorCheck()
	if !c.OK || !strings.Contains(c.Note, "not configured") {
		t.Fatalf("unexpected unconfigured doctor row: %+v", c)
	}

	if err := linear.WriteKey(keyPath, "lin_api_file_1234567890"); err != nil {
		t.Fatal(err)
	}
	c = linearDoctorCheck()
	if !c.OK || !strings.Contains(c.Note, "configured via file") {
		t.Fatalf("unexpected file doctor row: %+v", c)
	}
}

func TestPlanAuthCLI_OAuthPKCELoginStatusVerifyAndClear(t *testing.T) {
	var seenAuthHeader string
	setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		seenAuthHeader = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"viewer": map[string]any{"id": "u1", "name": "Enterprise User", "email": "ent@example.com"},
			},
		})
	})
	t.Setenv(linear.EnvOAuthClientID, "")
	t.Setenv(linear.EnvOAuthRedirectURI, "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")

	// 1. Default login uses built-in public PKCE app + shll.ai copy-paste callback; empty stdin fails cleanly without writing files.
	if _, err := runPlanCLI(t, "", "auth", "login", "--no-browser"); err == nil || !strings.Contains(err.Error(), "no callback URL") {
		t.Fatalf("expected empty stdin callback error, got %v", err)
	}
	// Invalid redirect_uri fails with usage error.
	if _, err := runPlanCLI(t, "", "auth", "login", "--redirect-uri", "http://evil.example/cb", "--no-browser"); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Fatalf("expected non-loopback http redirect_uri rejection, got %v", err)
	}

	const (
		accessSecret  = "lin_oauth_access_secret_abcdef"
		refreshSecret = "lin_oauth_refresh_secret_zyxwvu"
	)
	var seenClientID, seenRedirectURI string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		seenClientID = r.Form.Get("client_id")
		seenRedirectURI = r.Form.Get("redirect_uri")
		if r.Form.Get("code") != "code-99" || r.Form.Get("code_verifier") == "" {
			http.Error(w, "bad token exchange", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  accessSecret,
			"refresh_token": refreshSecret,
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "read write",
		})
	}))
	defer tokenSrv.Close()

	planOAuthAuthorizeURL = "https://linear.test/oauth/authorize"
	planOAuthTokenURL = tokenSrv.URL

	// 2a. Default copy-paste login over SSH skips browser launch and uses DefaultOAuthClientID + DefaultOAuthRedirectURI.
	t.Setenv("SSH_CONNECTION", "10.0.0.1 50000 10.0.0.2 22")
	browserOpened := false
	planOpenBrowserFn = func(context.Context, string) error {
		browserOpened = true
		return nil
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pr.Close()
		_ = pw.Close()
	})
	var manualOut bytes.Buffer
	manualCmd := newRootCmd()
	manualCmd.SetOut(&manualOut)
	manualCmd.SetErr(&manualOut)
	manualCmd.SetIn(pr)
	manualCmd.SetArgs([]string{"plan", "auth", "login"})
	go func() {
		_, _ = pw.WriteString("code-99\n")
	}()
	if err := manualCmd.Execute(); err != nil {
		t.Fatalf("default manual auth login failed: %v\n%s", err, manualOut.String())
	}
	if browserOpened {
		t.Fatalf("expected SSH_CONNECTION to suppress browser launch")
	}
	if seenClientID != linear.DefaultOAuthClientID || seenRedirectURI != linear.DefaultOAuthRedirectURI {
		t.Fatalf("default login used client_id=%q redirect_uri=%q, want (%q, %q)", seenClientID, seenRedirectURI, linear.DefaultOAuthClientID, linear.DefaultOAuthRedirectURI)
	}
	t.Setenv("SSH_CONNECTION", "")

	// 2b. Org-private custom client_id + explicit loopback redirect_uri keeps loopback listener working.
	planOAuthClientIDSettingFn = func() string { return "org-linear-app" }
	planOpenBrowserFn = func(_ context.Context, rawURL string) error {
		u, err := url.Parse(rawURL)
		if err != nil {
			return err
		}
		cb := u.Query().Get("redirect_uri") + "?code=code-99&state=" + url.QueryEscape(u.Query().Get("state"))
		go func() {
			resp, err := http.Get(cb)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}

	loginOut, err := runPlanCLI(t, "", "auth", "login", "--redirect-uri", "http://127.0.0.1:0/callback", "--json")
	if err != nil {
		t.Fatalf("auth login failed: %v\n%s", err, loginOut)
	}
	if seenClientID != "org-linear-app" {
		t.Fatalf("custom client_id = %q, want org-linear-app", seenClientID)
	}
	if _, err := runPlanCLI(t, "", "auth", "login", "--port", "0", "--redirect-uri", "http://127.0.0.1:0/callback", "--json"); err != nil {
		t.Fatalf("explicit loopback redirect_uri failed: %v", err)
	}
	if strings.Contains(loginOut, accessSecret) || strings.Contains(loginOut, refreshSecret) {
		t.Fatalf("auth login leaked secret: %s", loginOut)
	}
	if !strings.Contains(loginOut, `"source": "oauth"`) || !strings.Contains(loginOut, `"auth_kind": "bearer"`) {
		t.Fatalf("unexpected auth login json: %s", loginOut)
	}

	oauthPath, _ := planOAuthPathFn()
	info, err := os.Stat(oauthPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("oauth file stat = (%v, %v), want mode 0600", info, err)
	}

	statusOut, err := runPlanCLI(t, "", "auth", "status", "--verify", "--json")
	if err != nil {
		t.Fatalf("auth status --verify failed: %v\n%s", err, statusOut)
	}
	if seenAuthHeader != "Bearer "+accessSecret {
		t.Fatalf("GraphQL Authorization = %q, want Bearer token", seenAuthHeader)
	}
	if strings.Contains(statusOut, accessSecret) || strings.Contains(statusOut, refreshSecret) {
		t.Fatalf("auth status leaked secret: %s", statusOut)
	}
	if !strings.Contains(statusOut, `"ent@example.com"`) || !strings.Contains(statusOut, `"has_refresh_token": true`) {
		t.Fatalf("unexpected auth status json: %s", statusOut)
	}

	doc := linearDoctorCheck()
	if !doc.OK || !strings.Contains(doc.Note, "configured via oauth") {
		t.Fatalf("doctor row for oauth = %+v", doc)
	}

	keyPath, _ := planKeyPathFn()
	_ = linear.WriteKey(keyPath, "lin_api_old_key_1234567890")
	clearOut, err := runPlanCLI(t, "", "auth", "clear", "--json")
	if err != nil {
		t.Fatalf("auth clear failed: %v\n%s", err, clearOut)
	}
	if !strings.Contains(clearOut, `"configured": false`) || !strings.Contains(clearOut, `"source": "none"`) {
		t.Fatalf("unexpected clear output: %s", clearOut)
	}
	if _, err := os.Stat(oauthPath); !os.IsNotExist(err) {
		t.Errorf("oauth file still exists after clear")
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Errorf("key file still exists after clear")
	}
}

func TestPlanMultiAccountCLI_AuthListRoutingAndQualifiedBindings(t *testing.T) {
	t.Setenv(linear.EnvOAuthClientID, "")
	t.Setenv(linear.EnvOAuthRedirectURI, "")

	const (
		shlAccess  = "lin_oauth_shllai_cli_access_111"
		shlRefresh = "lin_oauth_shllai_cli_refresh_222"
		acmKey     = "lin_api_acme_cli_secret_333"
		offlineKey = "lin_api_offline_cli_secret_444"
	)

	setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		var org string
		switch auth {
		case "Bearer " + shlAccess:
			org = "shllai"
		case acmKey:
			org = "acme"
		default:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "viewer"):
			if org == "shllai" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"viewer": map[string]any{"id": "u-s", "name": "Sahil", "email": "sahil@shll.ai",
						"organization": map[string]any{"id": "org-s", "urlKey": "shllai", "name": "shll.ai"}},
				}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"viewer": map[string]any{"id": "u-a", "name": "Dev", "email": "dev@acme.com",
						"organization": map[string]any{"id": "org-a", "urlKey": "acme", "name": "Acme Corp"}},
				}})
			}
		case strings.Contains(req.Query, "bySlug:"):
			ref, _ := req.Variables["ref"].(string)
			if org == "acme" && ref == "a1b2c3d4e5f6" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bySlug": map[string]any{"nodes": []any{
					map[string]any{"id": "p-acm", "name": "Acme Plan", "slugId": "a1b2c3d4e5f6", "state": "started", "url": "https://linear.app/acme/project/launch-a1b2c3d4e5f6", "content": "", "updatedAt": "2026-12-29T12:00:00Z", "teams": map[string]any{"nodes": []any{}}, "labels": map[string]any{"nodes": []any{map[string]any{"id": "pl-a", "name": "plan"}}}},
				}}}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bySlug": map[string]any{"nodes": []any{}}}})
			}
		case strings.Contains(req.Query, "projects(first:"):
			if org == "shllai" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projects": map[string]any{"nodes": []any{
					map[string]any{"id": "p-shl", "name": "Shll Plan", "slugId": "573761b6c268", "state": "started", "url": "https://linear.app/shllai/project/p-573761b6c268", "updatedAt": "2026-12-29T10:00:00Z", "labels": map[string]any{"nodes": []any{map[string]any{"name": "plan"}}}},
				}}}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projects": map[string]any{"nodes": []any{
					map[string]any{"id": "p-acm", "name": "Acme Plan", "slugId": "a1b2c3d4e5f6", "state": "started", "url": "https://linear.app/acme/project/p-a1b2c3d4e5f6", "updatedAt": "2026-12-29T12:00:00Z", "labels": map[string]any{"nodes": []any{map[string]any{"name": "plan"}}}},
				}}}})
			}
		case strings.Contains(req.Query, "teams(first:"):
			if org == "shllai" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"teams": map[string]any{"nodes": []any{
					map[string]any{"id": "t-shl", "key": "SHL", "name": "Shll"},
					map[string]any{"id": "t-eng-s", "key": "ENG", "name": "Eng"},
				}}}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"teams": map[string]any{"nodes": []any{
					map[string]any{"id": "t-acm", "key": "ACM", "name": "Acme"},
					map[string]any{"id": "t-eng-a", "key": "ENG", "name": "Eng"},
				}}}})
			}
		case strings.Contains(req.Query, "issues(filter:"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issues": map[string]any{
				"nodes": []any{}, "pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
			}}})
		case strings.Contains(req.Query, "projectUpdate"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projectUpdate": map[string]any{"success": true}}})
		case strings.Contains(req.Query, "issue(id:"):
			id, _ := req.Variables["id"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issue": map[string]any{
				"id": "iss-" + id, "identifier": id, "title": "Issue in " + org, "url": "https://linear.app/" + org + "/issue/" + id,
				"updatedAt": "2026-12-29T12:00:00Z", "team": map[string]any{"id": "t1", "key": strings.Split(id, "-")[0]},
				"state": map[string]any{"id": "s1", "name": "Todo", "type": "unstarted"},
			}}})
		default:
			t.Fatalf("unexpected query for %s: %s", org, req.Query)
		}
	})

	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  shlAccess,
			"refresh_token": shlRefresh,
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer tokenSrv.Close()
	planOAuthTokenURL = tokenSrv.URL
	planOAuthClientIDSettingFn = func() string { return "cli-client-id" }
	activePlanRig.srv.SetLinearEndpoints(activePlanRig.gql.URL, planOAuthAuthorizeURL, tokenSrv.URL)
	planOpenBrowserFn = func(_ context.Context, rawURL string) error {
		u, _ := url.Parse(rawURL)
		cb := u.Query().Get("redirect_uri") + "?code=c1&state=" + url.QueryEscape(u.Query().Get("state"))
		go func() {
			if resp, err := http.Get(cb); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}

	loginOut, err := runPlanCLI(t, "c1\n", "auth", "login", "--no-browser", "--json")
	if err != nil {
		t.Fatalf("auth login shllai: %v\n%s", err, loginOut)
	}
	for _, sec := range []string{shlAccess, shlRefresh} {
		if strings.Contains(loginOut, sec) {
			t.Fatalf("auth login leaked secret %q", sec)
		}
	}

	setOut, err := runPlanCLI(t, acmKey, "auth", "set", "-", "--verify", "--json")
	if err != nil {
		t.Fatalf("auth set --verify acme: %v\n%s", err, setOut)
	}
	if strings.Contains(setOut, acmKey) || !strings.Contains(setOut, `"org_slug": "acme"`) {
		t.Fatalf("unexpected auth set --verify output: %s", setOut)
	}

	stAll, err := runPlanCLI(t, "", "auth", "status", "--json")
	if err != nil {
		t.Fatalf("auth status: %v", err)
	}
	if !strings.Contains(stAll, `"shllai"`) || !strings.Contains(stAll, `"acme"`) {
		t.Fatalf("auth status missing orgs: %s", stAll)
	}
	stAcm, err := runPlanCLI(t, "", "auth", "status", "--account", "acme", "--json")
	if err != nil || strings.Contains(stAcm, `"shllai"`) || !strings.Contains(stAcm, `"acme"`) {
		t.Fatalf("auth status --account acme = (%q, %v)", stAcm, err)
	}

	listTable, err := runPlanCLI(t, "", "list")
	if err != nil {
		t.Fatalf("plan list table: %v", err)
	}
	if !strings.Contains(listTable, "ORG") || !strings.Contains(listTable, "shllai") || !strings.Contains(listTable, "acme") {
		t.Fatalf("plan list table missing org column/rows:\n%s", listTable)
	}
	listJSON, err := runPlanCLI(t, "", "list", "--json")
	if err != nil || !strings.Contains(listJSON, `"org_slug": "shllai"`) || !strings.Contains(listJSON, `"org_slug": "acme"`) {
		t.Fatalf("plan list --json = (%s, %v)", listJSON, err)
	}

	bindOut, err := runPlanCLI(t, "", "bind", "https://linear.app/acme/project/launch-a1b2c3d4e5f6", "--json")
	if err != nil {
		t.Fatalf("plan bind: %v\n%s", err, bindOut)
	}
	if got := testGridBinding(t, "work-ws"); got != "acme:a1b2c3d4e5f6" {
		t.Fatalf("expected qualified binding acme:a1b2c3d4e5f6, got %q", got)
	}

	issOut, err := runPlanCLI(t, "", "issue", "show", "ACM-42", "--json")
	if err != nil || !strings.Contains(issOut, "Issue in acme") {
		t.Fatalf("issue show ACM-42 = (%s, %v)", issOut, err)
	}
	if _, err := runPlanCLI(t, "", "issue", "show", "ENG-7", "--json"); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Fatalf("expected teamKey collision error for ENG-7, got %v", err)
	}
	issDisambig, err := runPlanCLI(t, "", "issue", "show", "ENG-7", "--account", "shllai", "--json")
	if err != nil || !strings.Contains(issDisambig, "Issue in shllai") {
		t.Fatalf("issue show ENG-7 --account shllai = (%s, %v)", issDisambig, err)
	}

	if _, err := runPlanCLI(t, "", "auth", "clear", "--account", "acme", "--json"); err != nil {
		t.Fatalf("auth clear --account acme: %v", err)
	}
	stAfter, err := runPlanCLI(t, "", "auth", "status", "--json")
	if err != nil || !strings.Contains(stAfter, `"shllai"`) || strings.Contains(stAfter, `"acme"`) {
		t.Fatalf("expected only shllai after clearing acme: %s (err=%v)", stAfter, err)
	}

	if _, err := runPlanCLI(t, offlineKey, "auth", "set", "-", "--json"); err != nil {
		t.Fatalf("offline bare auth set: %v", err)
	}
	keyPath, _ := planKeyPathFn()
	rawKey, err := os.ReadFile(keyPath)
	if err != nil || strings.TrimSpace(string(rawKey)) != offlineKey {
		t.Fatalf("offline linear-key = (%q, %v)", string(rawKey), err)
	}
}

func TestPlanList_LabelFilteringAndAllFlag(t *testing.T) {
	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		q, _ := body["query"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "eqIgnoreCase: $label"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projects": map[string]any{"nodes": []any{
				map[string]any{
					"id": "p-labeled", "name": "Labeled Plan", "slugId": "aaaa1111aaaa", "state": "started",
					"url": "https://linear.app/shllai/project/labeled-aaaa1111aaaa", "updatedAt": "2026-12-30T12:00:00Z",
					"labels": map[string]any{"nodes": []any{map[string]any{"name": "plan"}}},
				},
			}}}})
		case strings.Contains(q, "projects(first: 50)"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projects": map[string]any{"nodes": []any{
				map[string]any{
					"id": "p-labeled", "name": "Labeled Plan", "slugId": "aaaa1111aaaa", "state": "started",
					"url": "https://linear.app/shllai/project/labeled-aaaa1111aaaa", "updatedAt": "2026-12-30T12:00:00Z",
					"labels": map[string]any{"nodes": []any{map[string]any{"name": "plan"}}},
				},
				map[string]any{
					"id": "p-bound-unlabeled", "name": "Bound Unlabeled", "slugId": "bbbb2222bbbb", "state": "started",
					"url": "https://linear.app/shllai/project/bound-bbbb2222bbbb", "updatedAt": "2026-12-30T11:00:00Z",
					"labels": map[string]any{"nodes": []any{}},
				},
				map[string]any{
					"id": "p-other-1", "name": "Company Ops", "slugId": "cccc3333cccc", "state": "started",
					"url": "https://linear.app/shllai/project/ops-cccc3333cccc", "updatedAt": "2026-12-30T10:00:00Z",
					"labels": map[string]any{"nodes": []any{map[string]any{"name": "ops"}}},
				},
				map[string]any{
					"id": "p-other-2", "name": "Marketing Launch", "slugId": "dddd4444dddd", "state": "planned",
					"url": "https://linear.app/shllai/project/mkt-dddd4444dddd", "updatedAt": "2026-12-30T09:00:00Z",
					"labels": map[string]any{"nodes": []any{}},
				},
			}}}})
		case strings.Contains(q, "bySlug:"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bySlug": map[string]any{"nodes": []any{
				map[string]any{
					"id": "p-bound-unlabeled", "name": "Bound Unlabeled", "slugId": "bbbb2222bbbb", "state": "started",
					"url": "https://linear.app/shllai/project/bound-bbbb2222bbbb", "updatedAt": "2026-12-30T11:00:00Z",
					"teams":  map[string]any{"nodes": []any{}},
					"labels": map[string]any{"nodes": []any{}},
				},
			}}}})
		case strings.Contains(q, "issues(filter:"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issues": map[string]any{
				"nodes": []any{}, "pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
			}}})
		default:
			t.Fatalf("unexpected query: %s", q)
		}
	})
	if err := linear.WriteKey(keyPath, "lin_api_file_key_123456"); err != nil {
		t.Fatal(err)
	}
	if err := activePlanRig.store.SetPlanProject("work-ws", "bbbb2222bbbb"); err != nil {
		t.Fatal(err)
	}

	// Default `grid plan list --json`: returns only bound + `plan`-labeled projects (2 rows).
	out, err := runPlanCLI(t, "", "list", "--json")
	if err != nil {
		t.Fatalf("plan list --json: %v\n%s", err, out)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result []struct {
			SlugID          string   `json:"slug_id"`
			Linked          bool     `json:"linked"`
			BoundWorkspaces []string `json:"bound_workspaces"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal list: %v\n%s", err, out)
	}
	if !env.OK || len(env.Result) != 2 {
		t.Fatalf("expected 2 filtered projects, got %+v", env)
	}
	if env.Result[0].SlugID != "bbbb2222bbbb" || env.Result[0].Linked || len(env.Result[0].BoundWorkspaces) != 1 {
		t.Fatalf("expected bound unlabeled row first, got %+v", env.Result[0])
	}
	if env.Result[1].SlugID != "aaaa1111aaaa" || !env.Result[1].Linked {
		t.Fatalf("expected labeled unbound row second, got %+v", env.Result[1])
	}

	// `grid plan list --all --json`: returns all 4 projects with accurate `linked` flags.
	outAll, err := runPlanCLI(t, "", "list", "--all", "--json")
	if err != nil {
		t.Fatalf("plan list --all --json: %v\n%s", err, outAll)
	}
	env.Result = nil
	if err := json.Unmarshal([]byte(outAll), &env); err != nil {
		t.Fatalf("unmarshal list --all: %v\n%s", err, outAll)
	}
	if len(env.Result) != 4 || !env.Result[0].Linked || env.Result[1].Linked || env.Result[2].Linked || env.Result[3].Linked {
		t.Fatalf("expected 4 rows with linked=[true,false,false,false], got %+v", env.Result)
	}

	// `grid plan list --all` human table includes LINKED column.
	tableOut, err := runPlanCLI(t, "", "list", "--all")
	if err != nil {
		t.Fatalf("plan list --all: %v\n%s", err, tableOut)
	}
	if !strings.Contains(tableOut, "LINKED") || !strings.Contains(tableOut, "yes") || !strings.Contains(tableOut, "Company Ops") {
		t.Fatalf("expected LINKED column and unlabeled rows in --all table:\n%s", tableOut)
	}
}

func TestPlanLinkAndUnlink_DaemonFirstAndDirectFallback(t *testing.T) {
	projLabels := []linear.ProjectLabel{{ID: "pl-road", Name: "roadmap"}}
	wsLabels := []linear.ProjectLabel{{ID: "pl-road", Name: "roadmap"}}
	var linearMutCalls int

	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		q, _ := body["query"].(string)
		vars, _ := body["variables"].(map[string]any)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "bySlug:"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bySlug": map[string]any{"nodes": []any{
				map[string]any{
					"id": "p1", "name": "Alpha Plan", "slugId": "111122223333", "state": "started",
					"url": "https://linear.app/shllai/project/alpha-111122223333", "updatedAt": "2026-12-30T10:00:00Z",
					"teams":  map[string]any{"nodes": []any{}},
					"labels": map[string]any{"nodes": projLabels},
				},
			}}}})
		case strings.Contains(q, "projectLabels("):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projectLabels": map[string]any{"nodes": wsLabels}}})
		case strings.Contains(q, "projectLabelCreate("):
			lbl := linear.ProjectLabel{ID: "pl-plan", Name: "plan", Color: "#22c55e"}
			wsLabels = append(wsLabels, lbl)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projectLabelCreate": map[string]any{"success": true, "projectLabel": lbl}}})
		case strings.Contains(q, "projectUpdate("):
			linearMutCalls++
			inp := vars["input"].(map[string]any)
			rawIDs := inp["labelIds"].([]any)
			var next []linear.ProjectLabel
			for _, raw := range rawIDs {
				id := raw.(string)
				for _, wl := range wsLabels {
					if wl.ID == id {
						next = append(next, wl)
					}
				}
			}
			projLabels = next
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"projectUpdate": map[string]any{"success": true}}})
		default:
			t.Fatalf("unexpected query: %s", q)
		}
	})
	if err := linear.WriteKey(keyPath, "lin_api_file_key_123456"); err != nil {
		t.Fatal(err)
	}

	// 1. Daemon-first path uses daemon HTTP route (via activePlanRig.apiTS).
	out, err := runPlanCLI(t, "", "link", "111122223333", "--json")
	if err != nil {
		t.Fatalf("daemon link: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"linked": true`) || !strings.Contains(out, `"changed": true`) || strings.Contains(out, `"direct": true`) {
		t.Fatalf("unexpected daemon link output:\n%s", out)
	}
	if len(projLabels) != 2 || projLabels[0].Name != "roadmap" || projLabels[1].Name != "plan" {
		t.Fatalf("expected roadmap preserved + plan added: %+v", projLabels)
	}

	out, err = runPlanCLI(t, "", "unlink", "111122223333", "--json")
	if err != nil {
		t.Fatalf("daemon unlink: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"linked": false`) || !strings.Contains(out, `"changed": true`) || len(projLabels) != 1 {
		t.Fatalf("unexpected daemon unlink output: %s labels=%+v", out, projLabels)
	}

	// 2. Direct fallback when daemon is unreachable.
	activePlanRig.apiTS.Close()
	beforeCalls := linearMutCalls
	out, err = runPlanCLI(t, "", "link", "111122223333", "--json")
	if err != nil || !strings.Contains(out, `"direct": true`) || !strings.Contains(out, `"linked": true`) {
		t.Fatalf("direct fallback link: err=%v out=%s", err, out)
	}
	out, err = runPlanCLI(t, "", "unlink", "111122223333", "--json")
	if err != nil || !strings.Contains(out, `"direct": true`) || !strings.Contains(out, `"linked": false`) {
		t.Fatalf("direct fallback unlink: err=%v out=%s", err, out)
	}
	if linearMutCalls != beforeCalls+2 {
		t.Fatalf("expected 2 direct Linear mutations, got %d -> %d", beforeCalls, linearMutCalls)
	}
}

func TestPlanBind_BestEffortAutoLabelFailureIsNonFatal(t *testing.T) {
	keyPath, _ := setupPlanTestSeams(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		q, _ := body["query"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "bySlug:"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bySlug": map[string]any{"nodes": []any{
				map[string]any{
					"id": "p1", "name": "Plan Machine", "slugId": "573761b6c268", "state": "started",
					"content": "## Policy\n- **owner_host:** `mac-mini`\n",
					"url":     "https://linear.app/shllai/project/p-573761b6c268", "updatedAt": "2026-12-30T10:00:00Z",
					"teams": map[string]any{"nodes": []any{}}, "labels": map[string]any{"nodes": []any{}},
				},
			}}}})
		case strings.Contains(q, "projectLabels("):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("insufficient scope"))
		default:
			t.Fatalf("unexpected query: %s", q)
		}
	})
	if err := linear.WriteKey(keyPath, "lin_api_file_key_123456"); err != nil {
		t.Fatal(err)
	}

	out, err := runPlanCLI(t, "", "bind", "573761b6c268")
	if err != nil {
		t.Fatalf("bind should succeed even if auto-label fails: %v\n%s", err, out)
	}
	if got := testGridBinding(t, "work-ws"); got != "573761b6c268" {
		t.Fatalf("unexpected bind binding: %q", got)
	}
}

func TestPlanOAuthRedirectURIPrecedence(t *testing.T) {
	origSetting := planOAuthRedirectURISettingFn
	t.Cleanup(func() { planOAuthRedirectURISettingFn = origSetting })
	t.Setenv(linear.EnvOAuthRedirectURI, "")
	planOAuthRedirectURISettingFn = func() string { return "" }

	// 1. Default -> DefaultOAuthRedirectURI (manual copy-paste).
	uri, loop, err := resolveLinearOAuthRedirectURI("", 0)
	if err != nil || uri != linear.DefaultOAuthRedirectURI || loop {
		t.Fatalf("default = (%q, %v, %v)", uri, loop, err)
	}

	// 2. linear.oauth_redirect_uri setting overrides default.
	planOAuthRedirectURISettingFn = func() string { return "https://cfg.example.com/linear/cb" }
	uri, loop, err = resolveLinearOAuthRedirectURI("", 0)
	if err != nil || uri != "https://cfg.example.com/linear/cb" || loop {
		t.Fatalf("setting = (%q, %v, %v)", uri, loop, err)
	}

	// 3. LINEAR_OAUTH_REDIRECT_URI env overrides setting.
	t.Setenv(linear.EnvOAuthRedirectURI, "https://env.example.com/linear/cb")
	uri, loop, err = resolveLinearOAuthRedirectURI("", 0)
	if err != nil || uri != "https://env.example.com/linear/cb" || loop {
		t.Fatalf("env = (%q, %v, %v)", uri, loop, err)
	}

	// 4. --port > 0 opts into loopback listener, overriding env/setting.
	uri, loop, err = resolveLinearOAuthRedirectURI("", 18765)
	if err != nil || uri != "" || !loop {
		t.Fatalf("port opt-in = (%q, %v, %v)", uri, loop, err)
	}

	// 5. Explicit --redirect-uri overrides --port (both https and loopback http).
	uri, loop, err = resolveLinearOAuthRedirectURI("https://flag.example.com/cb", 18765)
	if err != nil || uri != "https://flag.example.com/cb" || loop {
		t.Fatalf("https flag = (%q, %v, %v)", uri, loop, err)
	}
	uri, loop, err = resolveLinearOAuthRedirectURI("http://127.0.0.1:19999/cb", 0)
	if err != nil || uri != "http://127.0.0.1:19999/cb" || !loop {
		t.Fatalf("loopback flag = (%q, %v, %v)", uri, loop, err)
	}
}
