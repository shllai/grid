package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/riff"
)

func doGridJSON(t *testing.T, router http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(HeaderAPIVersion, "2")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func initTestRepoForAPIRiff(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "init")
	return dir
}

func TestGridRiff_SingleflightIdempotencyAndOpLookup(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	muxDir, err := os.MkdirTemp("", "api-grid-riff-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })

	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "RiffWS"})
	t.Cleanup(func() { _ = store.Close() })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })

	router, srv := NewTestRouterWithRiffAndServer(slog.New(slog.NewTextHandler(io.Discard, nil)), &mockSessionFetcher{}, &mockTmuxOps{}, nil, "test-host")
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{})
	srv.SetGridService(svc)

	repo := initTestRepoForAPIRiff(t)
	wtPath := t.TempDir()

	var spawnCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	srv.riffGridSpawnFn = func(ctx context.Context, opts riff.GridOptions) (riff.GridResult, error) {
		n := spawnCalls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		opts.WtCreateFn = func(context.Context, riff.GridOptions) (string, string, error) {
			return wtPath, "feat/singleflight", nil
		}
		return riff.SpawnGrid(ctx, opts)
	}

	opID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"op_id":     opID,
		"repo_root": repo,
		"panes":     []map[string]any{{"kind": "cmd", "value": "sleep 30"}},
	}

	// Unknown op initially.
	unk := doGridJSON(t, router, http.MethodGet, "/api/grid/ops/"+opID, nil)
	if unk.Code != http.StatusOK {
		t.Fatalf("GET ops unknown = %d: %s", unk.Code, unk.Body.String())
	}
	var unkBody struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(unk.Body.Bytes(), &unkBody)
	if unkBody.Status != "unknown" {
		t.Fatalf("expected unknown status, got %s", unk.Body.String())
	}

	// Launch first request (blocks in SpawnGrid) and a concurrent retry with same op_id.
	var wg sync.WaitGroup
	wg.Add(2)
	var rec1, rec2 *http.Response
	var body1, body2 []byte

	go func() {
		defer wg.Done()
		r := doGridJSON(t, router, http.MethodPost, "/api/grid/riff", payload)
		body1 = r.Body.Bytes()
		rec1 = r.Result()
	}()

	<-started

	// While in-flight, GET /api/grid/ops/{opId} reports in_flight.
	inf := doGridJSON(t, router, http.MethodGet, "/api/grid/ops/"+opID, nil)
	var infBody struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(inf.Body.Bytes(), &infBody)
	if inf.Code != http.StatusOK || infBody.Status != "in_flight" {
		t.Fatalf("expected in_flight status while running, got %d: %s", inf.Code, inf.Body.String())
	}

	// Concurrent second POST with different payload must fail 409 idempotency_conflict.
	conflictPayload := map[string]any{
		"op_id":     opID,
		"repo_root": repo,
		"panes":     []map[string]any{{"kind": "cmd", "value": "echo different"}},
	}
	confRec := doGridJSON(t, router, http.MethodPost, "/api/grid/riff", conflictPayload)
	if confRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 idempotency_conflict while in-flight, got %d: %s", confRec.Code, confRec.Body.String())
	}

	// Concurrent second POST with matching payload waits for first and replays receipt.
	go func() {
		defer wg.Done()
		r := doGridJSON(t, router, http.MethodPost, "/api/grid/riff", payload)
		body2 = r.Body.Bytes()
		rec2 = r.Result()
	}()

	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	if rec1.StatusCode != http.StatusOK || rec2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for both calls: rec1=%d (%s) rec2=%d (%s)", rec1.StatusCode, string(body1), rec2.StatusCode, string(body2))
	}
	if spawnCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 SpawnGrid call, got %d", spawnCalls.Load())
	}

	var resp1, resp2 gridRiffResp
	_ = json.Unmarshal(body1, &resp1)
	_ = json.Unmarshal(body2, &resp2)
	if resp1.IdempotentReplay || !resp2.IdempotentReplay {
		t.Fatalf("unexpected replay flags: resp1=%v resp2=%v", resp1.IdempotentReplay, resp2.IdempotentReplay)
	}
	if resp1.Results[0].TabID != resp2.Results[0].TabID {
		t.Fatalf("tab mismatch: %s vs %s", resp1.Results[0].TabID, resp2.Results[0].TabID)
	}

	// Post-commit retry also replays without spawning a second worker.
	rec3 := doGridJSON(t, router, http.MethodPost, "/api/grid/riff", payload)
	if rec3.Code != http.StatusOK || spawnCalls.Load() != 1 {
		t.Fatalf("post-commit replay = %d, spawnCalls=%d", rec3.Code, spawnCalls.Load())
	}

	// GET /api/grid/ops/{opId} reports committed with the receipt.
	comm := doGridJSON(t, router, http.MethodGet, "/api/grid/ops/"+opID, nil)
	var commBody struct {
		Status string       `json:"status"`
		Result gridRiffResp `json:"result"`
	}
	if err := json.Unmarshal(comm.Body.Bytes(), &commBody); err != nil {
		t.Fatal(err)
	}
	if commBody.Status != "committed" || len(commBody.Result.Results) != 1 || commBody.Result.Results[0].TabID != resp1.Results[0].TabID {
		t.Fatalf("unexpected committed lookup: %s", comm.Body.String())
	}

	// Host Workspace has exactly ONE Tab.
	docNow, err := store.ReadWorkspace(context.Background())
	if err != nil || len(docNow.Tabs) != 1 {
		t.Fatalf("expected 1 tab in host workspace, got %v (err=%v)", docNow.Tabs, err)
	}
}
