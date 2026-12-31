package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/gridstore"
	"grid/internal/operator"
)

type stubRunner struct{ repoDir string }

func (s stubRunner) Run(_ context.Context, _ string, argv ...string) (string, error) {
	if len(argv) >= 3 && argv[0] == "git" && argv[1] == "rev-parse" && argv[2] == "--show-toplevel" {
		return s.repoDir + "\n", nil
	}
	return "", nil
}

type stubPanes struct{}

func (stubPanes) Snapshot(context.Context) (map[string]operator.PaneInfo, error) {
	return map[string]operator.PaneInfo{}, nil
}
func (stubPanes) PID(context.Context, string) (int, error) { return 0, nil }

func TestOperatorAndAutopilotHTTPRoutes(t *testing.T) {
	tmp := t.TempDir()
	statePath := filepath.Join(tmp, "operator", "state.yaml")

	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initGit := exec.Command("git", "init", "-b", "main", repoDir)
	if out, err := initGit.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	gridDir := filepath.Join(tmp, "grid")
	store := gridstore.NewStore(gridDir)
	t.Cleanup(func() { _ = store.Close() })
	wsID := gridstore.NewWorkspaceID()
	_, _, _, err := store.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		Rev:           1,
		UpdatedAt:     time.Now().UTC(),
		ID:            wsID,
		Slug:          "ws-op",
		Name:          "Op",
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{})
	if err != nil {
		t.Fatal(err)
	}
	svc := gridstore.NewService(store, nil, gridstore.ServiceOptions{})

	router, srv := NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		&mockSessionFetcher{},
		&mockTmuxOps{},
		"op-host",
		RouterOptions{ServerMode: ServerModeHeadless},
	)
	srv.SetGridService(svc)
	srv.operatorStatePathFn = func(context.Context, string) (string, error) { return statePath, nil }
	srv.autopilotEnvFn = func(_ context.Context, workspace string, dry bool) (autopilot.Env, error) {
		return autopilot.Env{
			Server:    workspace,
			StatePath: statePath,
			Run:       stubRunner{repoDir: repoDir},
			Panes:     stubPanes{},
			DryRun:    dry,
		}, nil
	}

	// 1. Autopilot queue (paused entry so no spawn runs), status, pause, resume, step --dry-run, stop, rm.
	const planAttemptID = "plan:shllai:proj-op:SHL-10"
	qBody, _ := json.Marshal(map[string]any{
		"workspace": "ws-op",
		"mode":      "merge-auto",
		"entries": []map[string]any{{
			"id":     planAttemptID,
			"repo":   repoDir,
			"task":   "do something",
			"plain":  true,
			"paused": true,
		}},
	})
	qRec := doPlanReq(t, router, http.MethodPost, "/api/operator/autopilot/queue", string(qBody))
	if qRec.Code != http.StatusOK {
		t.Fatalf("autopilot queue = %d: %s", qRec.Code, qRec.Body.String())
	}

	stRec := doPlanReq(t, router, http.MethodGet, "/api/operator/autopilot/status?workspace=ws-op", "")
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), planAttemptID) {
		t.Fatalf("autopilot status = %d: %s", stRec.Code, stRec.Body.String())
	}

	// Invalid queue entry returns 400.
	badQ := doPlanReq(t, router, http.MethodPost, "/api/operator/autopilot/queue", `{"workspace":"ws-op","entries":[{"id":"x","repo":"relative/path"}]}`)
	if badQ.Code != http.StatusBadRequest {
		t.Fatalf("bad autopilot queue = %d, want 400: %s", badQ.Code, badQ.Body.String())
	}

	// Step dry-run & rm.
	stepRec := doPlanReq(t, router, http.MethodPost, "/api/operator/autopilot/step", `{"workspace":"ws-op","dry_run":true}`)
	if stepRec.Code != http.StatusOK {
		t.Fatalf("autopilot step dry-run = %d: %s", stepRec.Code, stepRec.Body.String())
	}
	stopRec := doPlanReq(t, router, http.MethodPost, "/api/operator/autopilot/stop", `{"workspace":"ws-op"}`)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("autopilot stop = %d: %s", stopRec.Code, stopRec.Body.String())
	}
	rmRec := doPlanReq(t, router, http.MethodPost, "/api/operator/autopilot/rm", `{"workspace":"ws-op","id":"`+planAttemptID+`"}`)
	if rmRec.Code != http.StatusOK {
		t.Fatalf("autopilot rm = %d: %s", rmRec.Code, rmRec.Body.String())
	}

	// 2. Operator track CRUD + note + pause/resume + observe + check + brief + adopt.
	addRec := doPlanReq(t, router, http.MethodPost, "/api/operator/track/add", `{"id":"watch-1","kind":"note","text":"initial note"}`)
	if addRec.Code != http.StatusOK {
		t.Fatalf("track add = %d: %s", addRec.Code, addRec.Body.String())
	}
	noteRec := doPlanReq(t, router, http.MethodPost, "/api/operator/track/note", `{"id":"watch-1","by":"chat","text":"follow-up"}`)
	if noteRec.Code != http.StatusOK {
		t.Fatalf("track note = %d: %s", noteRec.Code, noteRec.Body.String())
	}
	updRec := doPlanReq(t, router, http.MethodPost, "/api/operator/track/update", `{"id":"watch-1","scope":{"memo":{"why":"test"}}}`)
	if updRec.Code != http.StatusOK {
		t.Fatalf("track update = %d: %s", updRec.Code, updRec.Body.String())
	}
	pauseRec := doPlanReq(t, router, http.MethodPost, "/api/operator/track/pause", `{"id":"watch-1"}`)
	if pauseRec.Code != http.StatusOK {
		t.Fatalf("track pause = %d: %s", pauseRec.Code, pauseRec.Body.String())
	}
	resumeRec := doPlanReq(t, router, http.MethodPost, "/api/operator/track/resume", `{"id":"watch-1"}`)
	if resumeRec.Code != http.StatusOK {
		t.Fatalf("track resume = %d: %s", resumeRec.Code, resumeRec.Body.String())
	}
	listRec := doPlanReq(t, router, http.MethodGet, "/api/operator/track", "")
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "watch-1") {
		t.Fatalf("track list = %d: %s", listRec.Code, listRec.Body.String())
	}
	showRec := doPlanReq(t, router, http.MethodGet, "/api/operator/track?id=watch-1", "")
	if showRec.Code != http.StatusOK || !strings.Contains(showRec.Body.String(), "follow-up") {
		t.Fatalf("track show = %d: %s", showRec.Code, showRec.Body.String())
	}
	chkRec := doPlanReq(t, router, http.MethodPost, "/api/operator/check", `{}`)
	if chkRec.Code != http.StatusOK {
		t.Fatalf("operator check = %d: %s", chkRec.Code, chkRec.Body.String())
	}
	briefRec := doPlanReq(t, router, http.MethodPost, "/api/operator/brief", `{"changed":[{"id":"watch-1","reasons":["note"]}]}`)
	if briefRec.Code != http.StatusOK || !strings.Contains(briefRec.Body.String(), "watch-1") {
		t.Fatalf("operator brief = %d: %s", briefRec.Code, briefRec.Body.String())
	}
	adoptRec := doPlanReq(t, router, http.MethodPost, "/api/operator/adopt", `{"workspace":"ws-op","source":"`+filepath.Join(tmp, "missing-fab.yaml")+`"}`)
	if adoptRec.Code != http.StatusOK || !strings.Contains(adoptRec.Body.String(), `"no_source":true`) {
		t.Fatalf("operator adopt = %d: %s", adoptRec.Code, adoptRec.Body.String())
	}
	trmRec := doPlanReq(t, router, http.MethodPost, "/api/operator/track/rm", `{"id":"watch-1"}`)
	if trmRec.Code != http.StatusOK {
		t.Fatalf("track rm = %d: %s", trmRec.Code, trmRec.Body.String())
	}
}
