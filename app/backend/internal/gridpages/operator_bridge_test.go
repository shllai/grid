package gridpages

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/gridv2"
)

func TestSpawnOperatorTab_IdempotentReplayAcrossRevAndTimeChange(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	tmp := t.TempDir()
	store := NewIntegratedStore(filepath.Join(tmp, "grid"), StoreOptions{DefaultName: "op-bridge"})
	t.Cleanup(func() { _ = store.Close() })

	muxDir, err := os.MkdirTemp("", "op-bridge-mux-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })

	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	svc := NewService(store, muxMgr, ServiceOptions{
		Now: func() time.Time { return now },
	})

	opID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	spec := OperatorTabSpec{
		OpID:      opID,
		Title:     "shl-1-worker",
		Cwd:       tmp,
		Argv:      []string{"/bin/sh", "-c", "sleep 30"},
		PlanKey:   "shllai:abc123def456",
		PlanIssue: "SHL-1",
		Note:      "plan:shllai:abc123def456:SHL-1 · spawned",
	}

	first, err := svc.SpawnOperatorTab(context.Background(), spec)
	if err != nil {
		t.Fatalf("first SpawnOperatorTab: %v", err)
	}
	if first.TabID == "" {
		t.Fatal("expected non-empty TabID")
	}

	// Advance both wall-clock time (note.At) and workspace doc.Rev before retrying
	// with the exact same op_id (simulating a dropped launch response + later retry).
	now = now.Add(45 * time.Second)
	doc, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: doc.Rev,
		Title:       "Unrelated Page",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Web",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.com"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	replayed, err := svc.SpawnOperatorTab(context.Background(), spec)
	if err != nil {
		t.Fatalf("replayed SpawnOperatorTab failed: %v", err)
	}
	if replayed != first {
		t.Fatalf("replayed = %+v, want %+v", replayed, first)
	}

	wsAfter, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	opTabs := 0
	for _, tab := range wsAfter.Tabs {
		if tab.Owner == "operator" {
			opTabs++
		}
	}
	if opTabs != 1 {
		t.Fatalf("expected exactly 1 operator tab after replay, got %d", opTabs)
	}
}
