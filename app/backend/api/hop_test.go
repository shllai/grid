package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"grid/internal/hop"
)

type mockHopOps struct {
	listRes        hop.ListResult
	listErr        error
	listTreesRes   hop.ListResult
	listTreesErr   error
	scanRes        hop.ScanResult
	scanErr        error
	addRes         hop.ScanResult
	addErr         error
	cloneRes       hop.CloneResult
	cloneErr       error
	cloneURLRes    hop.CloneResult
	cloneURLErr    error
	rmRes          hop.ListResult
	rmErr          error
	findBinaryPath string
	findBinaryErr  error

	listTreesCalled  bool
	scanCalled       bool
	scanOpts         hop.ScanOptions
	addCalled        bool
	addDir           string
	addGroup         string
	cloneCalled      bool
	cloneName        string
	cloneURLCalled   bool
	cloneURLRaw      string
	cloneURLGroup    string
	cloneURLOverride string
	rmCalled         bool
	rmName           string
}

func (m *mockHopOps) List(context.Context) (hop.ListResult, error) {
	return m.listRes, m.listErr
}

func (m *mockHopOps) ListWithOptions(_ context.Context, opts hop.ListOptions) (hop.ListResult, error) {
	if opts.Trees {
		m.listTreesCalled = true
		if m.listTreesRes.Status != "" || m.listTreesErr != nil {
			return m.listTreesRes, m.listTreesErr
		}
	}
	return m.listRes, m.listErr
}

func (m *mockHopOps) ScanWithOptions(_ context.Context, opts hop.ScanOptions) (hop.ScanResult, error) {
	m.scanCalled = true
	m.scanOpts = opts
	return m.scanRes, m.scanErr
}

func (m *mockHopOps) Add(_ context.Context, dir, group string) (hop.ScanResult, error) {
	m.addCalled = true
	m.addDir = dir
	m.addGroup = group
	return m.addRes, m.addErr
}

func (m *mockHopOps) Clone(_ context.Context, name string) (hop.CloneResult, error) {
	m.cloneCalled = true
	m.cloneName = name
	return m.cloneRes, m.cloneErr
}

func (m *mockHopOps) CloneURL(_ context.Context, rawURL, group, overrideName string) (hop.CloneResult, error) {
	m.cloneURLCalled = true
	m.cloneURLRaw = rawURL
	m.cloneURLGroup = group
	m.cloneURLOverride = overrideName
	return m.cloneURLRes, m.cloneURLErr
}

func (m *mockHopOps) Remove(_ context.Context, name string) (hop.ListResult, error) {
	m.rmCalled = true
	m.rmName = name
	return m.rmRes, m.rmErr
}

func (m *mockHopOps) FindBinary() (string, error) {
	if m.findBinaryErr != nil {
		return "", m.findBinaryErr
	}
	if m.findBinaryPath != "" {
		return m.findBinaryPath, nil
	}
	return "/usr/local/bin/hop", nil
}

func newHopTestRouter(ops HopOps) http.Handler {
	return NewTestRouterWithHop(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		&mockSessionFetcher{},
		&mockTmuxOps{},
		ops,
		"test-host",
	)
}

func TestHopRepos_StatesAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		listRes    hop.ListResult
		listErr    error
		wantStatus int
		wantState  hop.Status
	}{
		{
			name:       "missing returns 200",
			listRes:    hop.ListResult{Status: hop.StatusMissing, Repos: []hop.Repo{}},
			wantStatus: http.StatusOK,
			wantState:  hop.StatusMissing,
		},
		{
			name:       "unconfigured returns 200",
			listRes:    hop.ListResult{Status: hop.StatusUnconfigured, ConfigPath: "/u/.config/hop/hop.yaml", Repos: []hop.Repo{}},
			wantStatus: http.StatusOK,
			wantState:  hop.StatusUnconfigured,
		},
		{
			name: "ready returns 200",
			listRes: hop.ListResult{
				Status: hop.StatusReady,
				Repos:  []hop.Repo{{Name: "hexokit", Path: "/u/code/sahil87/hexokit", Group: "sahil87", Cloned: true}},
			},
			wantStatus: http.StatusOK,
			wantState:  hop.StatusReady,
		},
		{
			name:       "execution failure returns 500",
			listErr:    errors.New("boom"),
			wantStatus: http.StatusInternalServerError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := newHopTestRouter(&mockHopOps{listRes: tc.listRes, listErr: tc.listErr})
			rec := httptest.NewRecorder()
			req := newV2TestRequest(http.MethodGet, "/api/hop/repos", nil)
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				var got hop.ListResult
				if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
					t.Fatal(err)
				}
				if got.Status != tc.wantState {
					t.Errorf("status = %q, want %q", got.Status, tc.wantState)
				}
				if got.Repos == nil {
					t.Error("repos should never be null")
				}
			}
		})
	}
}

func TestHopScan(t *testing.T) {
	t.Run("defaults dir to ~/code", func(t *testing.T) {
		ops := &mockHopOps{
			scanRes: hop.ScanResult{
				ListResult: hop.ListResult{Status: hop.StatusReady, Repos: []hop.Repo{{Name: "hexokit"}}},
				Output:     "registered 1",
			},
		}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/scan", strings.NewReader(`{}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !ops.scanCalled || ops.scanOpts.Dir != "~/code" {
			t.Errorf("scanCalled=%v scanDir=%q, want ~/code", ops.scanCalled, ops.scanOpts.Dir)
		}
	})

	t.Run("passes group and dryRun flags", func(t *testing.T) {
		ops := &mockHopOps{
			scanRes: hop.ScanResult{
				ListResult: hop.ListResult{Status: hop.StatusUnconfigured, Repos: []hop.Repo{}},
				Output:     "+ would add acme/rocket",
				DryRun:     true,
			},
		}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/scan", strings.NewReader(`{"dir":"~/work","depth":2,"group":"work","dryRun":true}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if ops.scanOpts.Group != "work" || !ops.scanOpts.DryRun || ops.scanOpts.Depth != 2 {
			t.Errorf("scanOpts = %+v", ops.scanOpts)
		}
		var got hop.ScanResult
		if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if !got.DryRun || got.Output != "+ would add acme/rocket" {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("invalid JSON, depth, or group returns 400", func(t *testing.T) {
		ops := &mockHopOps{}
		router := newHopTestRouter(ops)

		for _, body := range []string{"{", `{"dir":"~/code","depth":-1}`, `{"dir":"~/code","depth":6}`, `{"dir":"~/code","group":"../bad"}`} {
			rec := httptest.NewRecorder()
			req := newV2TestRequest(http.MethodPost, "/api/hop/scan", strings.NewReader(body))
			req.Header.Set(HeaderAPIVersion, "2")
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("body %s status = %d, want 400", body, rec.Code)
			}
		}
		if ops.scanCalled {
			t.Fatal("Scan called despite invalid request")
		}
	})

	t.Run("hop validation or missing errors map to 400", func(t *testing.T) {
		for _, err := range []error{hop.ErrInvalidInput, hop.ErrHopMissing} {
			ops := &mockHopOps{scanErr: err}
			router := newHopTestRouter(ops)
			rec := httptest.NewRecorder()
			req := newV2TestRequest(http.MethodPost, "/api/hop/scan", strings.NewReader(`{"dir":"~/missing"}`))
			req.Header.Set(HeaderAPIVersion, "2")
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("err %v status = %d, want 400", err, rec.Code)
			}
		}
	})
}

func TestHopAdd(t *testing.T) {
	t.Run("valid request succeeds", func(t *testing.T) {
		ops := &mockHopOps{
			addRes: hop.ScanResult{
				ListResult: hop.ListResult{Status: hop.StatusReady, Repos: []hop.Repo{{Name: "proj", Group: "tools"}}},
				Output:     "added proj",
			},
		}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/add", strings.NewReader(`{"dir":"~/code/proj","group":"tools"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !ops.addCalled || ops.addDir != "~/code/proj" || ops.addGroup != "tools" {
			t.Errorf("addCalled=%v dir=%q group=%q", ops.addCalled, ops.addDir, ops.addGroup)
		}
	})

	t.Run("empty dir or invalid JSON returns 400", func(t *testing.T) {
		ops := &mockHopOps{}
		router := newHopTestRouter(ops)
		for _, body := range []string{"", "{", `{"dir":""}`} {
			rec := httptest.NewRecorder()
			req := newV2TestRequest(http.MethodPost, "/api/hop/add", strings.NewReader(body))
			req.Header.Set(HeaderAPIVersion, "2")
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("body %q status = %d, want 400", body, rec.Code)
			}
		}
		if ops.addCalled {
			t.Fatal("Add called despite invalid input")
		}
	})
}

func TestHopClone(t *testing.T) {
	t.Run("unknown repo returns 400 without spawning clone", func(t *testing.T) {
		ops := &mockHopOps{cloneErr: hop.ErrRepoNotFound}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/clone", strings.NewReader(`{"name":"git@evil/repo"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("empty name returns 400 before calling ops", func(t *testing.T) {
		ops := &mockHopOps{}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/clone", strings.NewReader(`{"name":"  "}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if ops.cloneCalled {
			t.Fatal("Clone called on empty name")
		}
	})

	t.Run("known repo returns 200", func(t *testing.T) {
		ops := &mockHopOps{
			cloneRes: hop.CloneResult{
				OK:   true,
				Repo: hop.Repo{Name: "planner", Path: "/u/code/sahil87/planner", Group: "sahil87", Cloned: true},
			},
		}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/clone", strings.NewReader(`{"name":"planner"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var got hop.CloneResult
		if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if !got.OK || !got.Repo.Cloned || got.Repo.Name != "planner" {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("ad-hoc url clones with optional group and overrideName", func(t *testing.T) {
		ops := &mockHopOps{
			cloneURLRes: hop.CloneResult{
				OK:   true,
				Repo: hop.Repo{Name: "rocket-cli", Path: "/u/code/acme/rocket-cli", URL: "git@github.com:acme/rocket.git", Group: "work", Cloned: true},
			},
		}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		req := newV2TestRequest(http.MethodPost, "/api/hop/clone", strings.NewReader(`{"url":"git@github.com:acme/rocket.git","group":"work","overrideName":"rocket-cli"}`))
		req.Header.Set(HeaderAPIVersion, "2")
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !ops.cloneURLCalled || ops.cloneURLRaw != "git@github.com:acme/rocket.git" || ops.cloneURLGroup != "work" || ops.cloneURLOverride != "rocket-cli" {
			t.Errorf("unexpected CloneURL args: called=%v url=%q group=%q override=%q", ops.cloneURLCalled, ops.cloneURLRaw, ops.cloneURLGroup, ops.cloneURLOverride)
		}
	})

	t.Run("rejects unsafe url or mutually exclusive name+url", func(t *testing.T) {
		ops := &mockHopOps{}
		router := newHopTestRouter(ops)
		for _, body := range []string{
			`{"name":"a","url":"https://github.com/a/b.git"}`,
			`{"url":"--upload-pack=sh"}`,
			`{"url":"file:///etc/passwd"}`,
			`{"url":"ext::sh -c id"}`,
			`{"url":"https://github.com/a/b.git","group":"BadGroup"}`,
		} {
			rec := httptest.NewRecorder()
			req := newV2TestRequest(http.MethodPost, "/api/hop/clone", strings.NewReader(body))
			req.Header.Set(HeaderAPIVersion, "2")
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("body %s status = %d, want 400", body, rec.Code)
			}
		}
		if ops.cloneURLCalled || ops.cloneCalled {
			t.Fatal("clone invoked on rejected request")
		}
	})
}

func TestHopRepos_TreesQueryParam(t *testing.T) {
	ops := &mockHopOps{
		listRes: hop.ListResult{Status: hop.StatusReady, Repos: []hop.Repo{{Name: "hexokit"}}},
		listTreesRes: hop.ListResult{
			Status: hop.StatusReady,
			Repos: []hop.Repo{{
				Name:      "hexokit",
				Worktrees: []hop.Worktree{{Name: "main", Path: "/u/code/hexokit"}},
			}},
		},
	}
	router := newHopTestRouter(ops)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, newV2TestRequest(http.MethodGet, "/api/hop/repos", nil))
	if rec.Code != http.StatusOK || ops.listTreesCalled {
		t.Fatalf("default /api/hop/repos called trees=%v status=%d", ops.listTreesCalled, rec.Code)
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, newV2TestRequest(http.MethodGet, "/api/hop/repos?trees=1", nil))
	if rec.Code != http.StatusOK || !ops.listTreesCalled {
		t.Fatalf("/api/hop/repos?trees=1 called trees=%v status=%d", ops.listTreesCalled, rec.Code)
	}
	var got hop.ListResult
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got.Repos) != 1 || len(got.Repos[0].Worktrees) != 1 {
		t.Errorf("got = %+v, want 1 worktree", got)
	}
}

func TestHopRm(t *testing.T) {
	t.Run("removes registered repo", func(t *testing.T) {
		ops := &mockHopOps{
			rmRes: hop.ListResult{Status: hop.StatusReady, Repos: []hop.Repo{{Name: "hexokit"}}},
		}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, newV2TestRequest(http.MethodPost, "/api/hop/rm", strings.NewReader(`{"name":"outbox"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !ops.rmCalled || ops.rmName != "outbox" {
			t.Errorf("rmCalled=%v rmName=%q", ops.rmCalled, ops.rmName)
		}
	})

	t.Run("empty name or missing repo returns 400", func(t *testing.T) {
		ops := &mockHopOps{rmErr: hop.ErrRepoNotFound}
		router := newHopTestRouter(ops)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, newV2TestRequest(http.MethodPost, "/api/hop/rm", strings.NewReader(`{"name":""}`)))
		if rec.Code != http.StatusBadRequest || ops.rmCalled {
			t.Fatalf("empty name status=%d rmCalled=%v", rec.Code, ops.rmCalled)
		}

		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, newV2TestRequest(http.MethodPost, "/api/hop/rm", strings.NewReader(`{"name":"ghost"}`)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown repo status=%d, want 400", rec.Code)
		}
	})
}
