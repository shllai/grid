package gridclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/gridv2"
	"grid/internal/hosts"
)

func TestResolveTarget_PrecedenceAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	hPath := filepath.Join(dir, "hosts.yaml")
	const (
		idA = "host_111111111111"
		idB = "host_222222222222"
		idC = "host_333333333333"
	)
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: idA,
		Hosts: []hosts.Host{
			{URL: "https://vm-a.tail1234.ts.net", HostID: idA},
			{URL: "https://vm-b.tail1234.ts.net", HostID: idB},
			{URL: "https://vm-c.tail1234.ts.net", HostID: idC},
			{URL: "https://offline.tail1234.ts.net"},
		},
		Cache: map[string]hosts.CacheEntry{
			idA: {Name: "Build", InstanceColor: "blue-3"},
			idB: {Name: "Stage", InstanceColor: "teal-2"},
			idC: {Name: "Build", InstanceColor: "green-2"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Explicit --host overrides default_host (by unambiguous label, host_id, and URL).
	tgt, err := ResolveTarget(ResolveOptions{
		HostFlag:        "Stage",
		HostFlagChanged: true,
		HostsPath:       hPath,
		LocalOrigin:     "http://127.0.0.1:6133",
	})
	if err != nil || tgt.Source != TargetSourceFlag || tgt.HostID != idB || tgt.Origin != "https://vm-b.tail1234.ts.net" {
		t.Fatalf("flag override = (%+v, %v)", tgt, err)
	}

	tgt, err = ResolveTarget(ResolveOptions{
		HostFlag:        idC,
		HostFlagChanged: true,
		HostsPath:       hPath,
		LocalOrigin:     "http://127.0.0.1:6133",
	})
	if err != nil || tgt.Source != TargetSourceFlag || tgt.HostID != idC || tgt.Origin != "https://vm-c.tail1234.ts.net" {
		t.Fatalf("flag by host_id = (%+v, %v)", tgt, err)
	}

	// 1b. Ambiguous duplicate label ("Build" matches idA and idC) fails closed!
	var ce *ClientError
	_, err = ResolveTarget(ResolveOptions{
		HostFlag:        "Build",
		HostFlagChanged: true,
		HostsPath:       hPath,
		LocalOrigin:     "http://127.0.0.1:6133",
	})
	if !errors.As(err, &ce) || ce.Kind != ErrKindUsage || !strings.Contains(ce.Error(), idA) || !strings.Contains(ce.Error(), idC) {
		t.Fatalf("ambiguous label err = %v, want usage error listing both host_ids", err)
	}

	// 1c. Unverified host label fails closed.
	_, err = ResolveTarget(ResolveOptions{
		HostFlag:        "offline",
		HostFlagChanged: true,
		HostsPath:       hPath,
		LocalOrigin:     "http://127.0.0.1:6133",
	})
	if !errors.As(err, &ce) || ce.Kind != ErrKindPrecondition {
		t.Fatalf("unverified label err = %v, want ErrKindPrecondition", err)
	}

	// 1d. Remote HTTP URL on --host is rejected; loopback HTTP is allowed.
	_, err = ResolveTarget(ResolveOptions{
		HostFlag:        "http://10.0.0.2:6133",
		HostFlagChanged: true,
		HostsPath:       hPath,
	})
	if !errors.As(err, &ce) || ce.CLIExitCode() != 2 {
		t.Fatalf("remote HTTP err = %v, want exit 2", err)
	}
	tgt, err = ResolveTarget(ResolveOptions{
		HostFlag:        "http://127.0.0.1:6133",
		HostFlagChanged: true,
		HostsPath:       hPath,
	})
	if err != nil || tgt.Origin != "http://127.0.0.1:6133" {
		t.Fatalf("loopback HTTP = (%+v, %v)", tgt, err)
	}

	// 2. No --host uses verified default_host.
	tgt, err = ResolveTarget(ResolveOptions{
		HostsPath:   hPath,
		LocalOrigin: "http://127.0.0.1:6133",
	})
	if err != nil || tgt.Source != TargetSourceDefault || tgt.HostID != idA || tgt.Origin != "https://vm-a.tail1234.ts.net" {
		t.Fatalf("default_host = (%+v, %v)", tgt, err)
	}

	// 3. Clearing default_host restores local targeting (discovering localhost separately).
	if _, _, err := hosts.ClearDefaultHost(hPath); err != nil {
		t.Fatal(err)
	}
	tgt, err = ResolveTarget(ResolveOptions{
		HostsPath:   hPath,
		LocalOrigin: "http://127.0.0.1:6133",
	})
	if err != nil || tgt.Source != TargetSourceLocal || tgt.Origin != "http://127.0.0.1:6133" {
		t.Fatalf("local target = (%+v, %v)", tgt, err)
	}

	// 4. Dangling default_host fails closed with clear remedy and never falls back to local.
	const ghostID = "host_999999999999"
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: ghostID,
		Hosts:       []hosts.Host{{URL: "https://vm-b.tail1234.ts.net", HostID: idB}},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = ResolveTarget(ResolveOptions{
		HostsPath:   hPath,
		LocalOrigin: "http://127.0.0.1:6133",
	})
	if !errors.As(err, &ce) || ce.Kind != ErrKindPrecondition || !strings.Contains(ce.Error(), ghostID) || !strings.Contains(ce.Error(), "grid hosts default --clear") {
		t.Fatalf("dangling default err = %v", err)
	}

	// 4b. Unresolved legacy v1 default_host fails closed without retargeting to local!
	if err := os.WriteFile(hPath, []byte("version: 1\ndefault_host: vm-prod\nhosts:\n  - name: vm-prod\n    url: https://vm-prod.tail1234.ts.net\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = ResolveTarget(ResolveOptions{
		HostsPath:   hPath,
		LocalOrigin: "http://127.0.0.1:6133",
	})
	if !errors.As(err, &ce) || ce.Kind != ErrKindPrecondition || !strings.Contains(ce.Error(), "vm-prod") {
		t.Fatalf("legacy default err = %v, want ErrKindPrecondition without fallback to local", err)
	}

	// 5. Credential-bearing URL on --host fails usage before request and redacts credentials.
	_, err = ResolveTarget(ResolveOptions{
		HostFlag:        "https://alice:super-secret-pw@vm-b.tail1234.ts.net/api",
		HostFlagChanged: true,
		HostsPath:       hPath,
	})
	if !errors.As(err, &ce) || ce.CLIExitCode() != 2 {
		t.Fatalf("credential URL err = %v", err)
	}
	if strings.Contains(ce.Error(), "super-secret-pw") || strings.Contains(ce.Error(), "alice") ||
		strings.Contains(ce.Target.Origin, "super-secret-pw") || strings.Contains(ce.Target.Origin, "alice") {
		t.Fatalf("credential URL leaked password/user: err=%q origin=%q", ce.Error(), ce.Target.Origin)
	}
	if !strings.Contains(ce.Error(), "REDACTED@vm-b.tail1234.ts.net") {
		t.Fatalf("expected redacted origin in error: %q", ce.Error())
	}
}

func TestClient_IdentityMismatchFailsClosedBeforeMutation(t *testing.T) {
	var mutateHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"host_id":  "host_222222222222",
				"hostname": "imposter",
				"api":      gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		mutateHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := New(Options{
		Target: Target{
			Source: TargetSourceDefault,
			HostID: "host_111111111111",
			Name:   "Build",
			Origin: srv.URL,
		},
	})
	_, err := c.GetWorkspace(t.Context())
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindIdentityMismatch || mutateHits.Load() != 0 {
		t.Fatalf("GetWorkspace(identity mismatch) = err=%v hits=%d, want ErrKindIdentityMismatch with 0 hits", err, mutateHits.Load())
	}
	if !strings.Contains(ce.Error(), "host_111111111111") || !strings.Contains(ce.Error(), "host_222222222222") {
		t.Errorf("error missing expected/actual host_ids: %s", ce.Error())
	}
}

func TestClient_APIV2NegotiationAnd426FailClosed(t *testing.T) {
	// 1. Compatible API v2 server sends X-Grid-Api-Version: 2.
	var gotVersionHeader string
	var hits atomic.Int32
	v2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"hostname": "vm-v2",
				"api":      gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		gotVersionHeader = r.Header.Get(HeaderAPIVersion)
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(gridv2.ReconciledWorkspace{
			StoreState: gridv2.StoreOK,
			Workspace: &gridv2.WorkspaceDoc{
				SchemaVersion: gridv2.SchemaVersionCurrent,
				HostID:        "host_y8m4k2qx7n3p",
				Rev:           1,
			},
		})
	}))
	defer v2Srv.Close()

	cV2 := New(Options{Target: Target{Source: TargetSourceFlag, Name: "vm-v2", Origin: v2Srv.URL}})
	ws, err := cV2.GetWorkspace(t.Context())
	if err != nil {
		t.Fatalf("GetWorkspace against v2 server failed: %v", err)
	}
	if gotVersionHeader != "2" || hits.Load() != 1 || ws.Workspace.HostID != "host_y8m4k2qx7n3p" {
		t.Fatalf("gotVersionHeader=%q hits=%d ws=%+v", gotVersionHeader, hits.Load(), ws)
	}

	// 2. Legacy v1 server (or server omitting api block) is rejected fail-closed BEFORE mutation.
	v1Hits := atomic.Int32{}
	v1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    map[string]any{"current": 1, "min": 1, "max": 1, "header": HeaderAPIVersion},
			})
			return
		}
		v1Hits.Add(1)
	}))
	defer v1Srv.Close()

	cIncompat := New(Options{Target: Target{Source: TargetSourceDefault, Name: "legacy-vm", Origin: v1Srv.URL}})
	_, err = cIncompat.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "W",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	})
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindIncompatible || v1Hits.Load() != 0 || !strings.Contains(ce.Error(), "legacy-vm") {
		t.Fatalf("expected incompatible fail-closed before mutation, err=%v hits=%d", err, v1Hits.Load())
	}

	// 3. HTTP 426 Upgrade Required (incompatible schema) is mapped to ErrKindIncompatible.
	srv426 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(gridv2.APIError{
			Code:  gridv2.ErrCodeIncompatibleSchemaVersion,
			Error: "incompatible schema_version 2",
		})
	}))
	defer srv426.Close()

	c426 := New(Options{Target: Target{Source: TargetSourceFlag, Name: "s426", Origin: srv426.URL}})
	_, err = c426.GetWorkspace(t.Context())
	if !errors.As(err, &ce) || ce.Kind != ErrKindIncompatible || ce.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("expected ErrKindIncompatible on 426, got %v", err)
	}
	if !strings.Contains(ce.Remedy, "grid doctor") {
		t.Errorf("schema 426 remedy = %q, want a pointer to grid doctor", ce.Remedy)
	}
}

func TestClient_RiffTimeoutReconciliationAndSendNeverReplay(t *testing.T) {
	var riffPosts atomic.Int32
	var sendPosts atomic.Int32
	var opLookups atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == gridv2.PathHealth:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    gridv2.CurrentAPIVersionInfo(),
			})
		case r.URL.Path == "/api/grid/riff":
			riffPosts.Add(1)
			time.Sleep(150 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(RiffResponse{})
		case strings.HasPrefix(r.URL.Path, "/api/grid/ops/"):
			n := opLookups.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(gridv2.OpLookupResp{
					OpID:   "op_test1",
					Status: gridv2.OpStatusInFlight,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"op_id":  "op_test1",
				"status": gridv2.OpStatusCommitted,
				"result": map[string]any{
					"op_id":             "op_test1",
					"idempotent_replay": true,
					"results": []map[string]any{{
						"host_id": "host_y8m4k2qx7n3p",
						"page_id": "pg_3mx8k4qp9w2d",
						"tab_id":  "tab_7kf3m9x2qp4d",
						"tabs":    []string{"tab_7kf3m9x2qp4d"},
						"url":     "tab_7kf3m9x2qp4d",
					}},
				},
			})
		case r.URL.Path == gridv2.PathTerminalsSend:
			sendPosts.Add(1)
			time.Sleep(150 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{"report": "delivered"})
		}
	}))
	defer srv.Close()

	client := New(Options{
		Target:         Target{Source: TargetSourceFlag, Name: "slow-vm", Origin: srv.URL},
		RequestTimeout: 50 * time.Millisecond,
	})
	if _, err := client.EnsureCompatible(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 1. Riff times out -> reconciles in_flight -> committed via GET /api/grid/ops/{opId} with ZERO second POST.
	resp, err := client.Riff(t.Context(), RiffRequest{OpID: "op_test1"})
	if err != nil {
		t.Fatalf("Riff reconciliation err = %v", err)
	}
	if riffPosts.Load() != 1 || opLookups.Load() < 2 || len(resp.Results) != 1 || resp.Results[0].TabID != "tab_7kf3m9x2qp4d" {
		t.Fatalf("riffPosts=%d opLookups=%d resp=%+v", riffPosts.Load(), opLookups.Load(), resp)
	}

	// 2. SendTerminal times out -> NEVER retries, returns ErrKindAmbiguousTimeout.
	_, err = client.SendTerminal(t.Context(), SendRequest{TabID: "tab_7kf3m9x2qp4d", Text: "hello"})
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindAmbiguousTimeout || sendPosts.Load() != 1 {
		t.Fatalf("expected ErrKindAmbiguousTimeout with 1 send POST, got err=%v sendPosts=%d", err, sendPosts.Load())
	}
	if !strings.Contains(ce.Error(), "never auto-replayed") {
		t.Fatalf("expected never auto-replayed warning in error: %v", ce)
	}
}

func TestClient_IdempotentPostReconciliationV2(t *testing.T) {
	wsDoc := gridv2.WorkspaceDoc{
		SchemaVersion: gridv2.SchemaVersionCurrent,
		HostID:        "host_y8m4k2qx7n3p",
		Rev:           12,
		Name:          "Alpha Updated",
	}
	sourcePageID := "pg_2kx7m3pn8v4q"
	pageDoc := gridv2.Page{ID: "pg_3mx8k4qp9w2d", Title: "Release"}
	tabDoc := gridv2.Tab{ID: "tab_7kf3m9x2qp4d", PageID: pageDoc.ID, Kind: gridv2.TabWebview, Title: "Docs"}

	receipts := map[string]any{
		"op_update_ws": gridv2.WorkspaceMutationResp{Workspace: wsDoc},
		"op_create_pg": gridv2.PageMutationResp{Workspace: wsDoc, Page: pageDoc},
		"op_move_tab": gridv2.MoveTabResp{
			Workspace:         wsDoc,
			SourcePageID:      sourcePageID,
			SourcePageRemoved: true,
			TargetPageID:      pageDoc.ID,
			Tab:               tabDoc,
		},
		"op_close_tab": gridv2.CloseTabResp{Workspace: wsDoc, ClosedTabID: tabDoc.ID},
		"op_empty":     nil,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/grid/ops/") {
			opID := strings.TrimPrefix(r.URL.Path, "/api/grid/ops/")
			res, ok := receipts[opID]
			if !ok {
				_ = json.NewEncoder(w).Encode(gridv2.OpLookupResp{OpID: opID, Status: gridv2.OpStatusUnknown})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"op_id":  opID,
				"status": gridv2.OpStatusCommitted,
				"result": res,
			})
			return
		}
		time.Sleep(150 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()

	client := New(Options{
		Target:         Target{Source: TargetSourceFlag, Name: "slow-vm", Origin: srv.URL},
		RequestTimeout: 40 * time.Millisecond,
	})
	if _, err := client.EnsureCompatible(t.Context()); err != nil {
		t.Fatal(err)
	}

	newName := "Alpha Updated"
	upd, err := client.UpdateWorkspace(t.Context(), gridv2.UpdateWorkspaceReq{
		ExpectedRev: 11,
		OpID:        "op_update_ws",
		Name:        &newName,
	})
	if err != nil || !upd.IdempotentReplay || upd.Workspace.Rev != 12 || upd.Workspace.Name != "Alpha Updated" {
		t.Fatalf("UpdateWorkspace reconciled = (%+v, %v)", upd, err)
	}

	pg, err := client.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: 11,
		OpID:        "op_create_pg",
		Title:       "Release",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Docs", Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"}},
	})
	if err != nil || !pg.IdempotentReplay || pg.Page.ID != pageDoc.ID {
		t.Fatalf("CreatePage reconciled = (%+v, %v)", pg, err)
	}

	mv, err := client.MoveTab(t.Context(), tabDoc.ID, gridv2.MoveTabReq{
		ExpectedRev: 11,
		OpID:        "op_move_tab",
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage},
	})
	if err != nil || !mv.IdempotentReplay || mv.Tab.ID != tabDoc.ID || mv.SourcePageID != sourcePageID || !mv.SourcePageRemoved || mv.TargetPageID != pageDoc.ID {
		t.Fatalf("MoveTab reconciled = (%+v, %v)", mv, err)
	}

	cls, err := client.CloseTab(t.Context(), tabDoc.ID, gridv2.CloseTabReq{
		ExpectedRev: 11,
		OpID:        "op_close_tab",
	})
	if err != nil || !cls.IdempotentReplay || cls.ClosedTabID != tabDoc.ID {
		t.Fatalf("CloseTab reconciled = (%+v, %v)", cls, err)
	}

	if _, err := client.UpdateWorkspace(t.Context(), gridv2.UpdateWorkspaceReq{
		ExpectedRev: 11,
		OpID:        "op_empty",
	}); err == nil {
		t.Fatal("expected error on empty committed receipt, got nil")
	}
}

func TestClient_MoveTabDecodesMoveTabResp(t *testing.T) {
	const (
		hostID = "host_y8m4k2qx7n3p"
		srcPG  = "pg_2kx7m3pn8v4q"
		dstPG  = "pg_3mx8k4qp9w2d"
		tabID  = "tab_7kf3m9x2qp4d"
	)

	cases := []struct {
		name              string
		opID              string
		sourcePageRemoved bool
		idempotentReplay  bool
		rev               int64
	}{
		{name: "source_preserved", opID: "op_preserve", sourcePageRemoved: false, idempotentReplay: false, rev: 5},
		{name: "source_removed", opID: "op_remove", sourcePageRemoved: true, idempotentReplay: false, rev: 6},
		{name: "idempotent_replay", opID: "op_replay", sourcePageRemoved: true, idempotentReplay: true, rev: 6},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		if r.URL.Path != gridv2.TabMovePath(tabID) {
			http.NotFound(w, r)
			return
		}
		var req gridv2.MoveTabReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, tc := range cases {
			if req.OpID == tc.opID {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"workspace": map[string]any{
						"schema_version": gridv2.SchemaVersionCurrent,
						"host_id":        hostID,
						"rev":            tc.rev,
					},
					"source_page_id":      srcPG,
					"source_page_removed": tc.sourcePageRemoved,
					"target_page_id":      dstPG,
					"tab": map[string]any{
						"id":      tabID,
						"page_id": dstPG,
						"kind":    gridv2.TabWebview,
						"title":   "Docs",
					},
					"selection": map[string]any{
						"selected_page_id": dstPG,
						"focused_tab_id":   tabID,
						"visible_tab_ids":  []string{tabID},
					},
					"idempotent_replay": tc.idempotentReplay,
				})
				return
			}
		}
		http.Error(w, "unknown op_id", http.StatusBadRequest)
	}))
	defer srv.Close()

	client := New(Options{
		Target: Target{Source: TargetSourceFlag, Name: "test-host", Origin: srv.URL},
	})
	if _, err := client.EnsureCompatible(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := client.MoveTab(t.Context(), tabID, gridv2.MoveTabReq{
				ExpectedRev: tc.rev - 1,
				OpID:        tc.opID,
				Target:      gridv2.TabMoveTarget{Mode: gridv2.MovePageTopLeft, TargetPageID: dstPG},
			})
			if err != nil {
				t.Fatalf("MoveTab(%s): %v", tc.name, err)
			}
			if got.SourcePageID != srcPG {
				t.Fatalf("SourcePageID = %q, want %q", got.SourcePageID, srcPG)
			}
			if got.SourcePageRemoved != tc.sourcePageRemoved {
				t.Fatalf("SourcePageRemoved = %v, want %v", got.SourcePageRemoved, tc.sourcePageRemoved)
			}
			if got.TargetPageID != dstPG {
				t.Fatalf("TargetPageID = %q, want %q", got.TargetPageID, dstPG)
			}
			if got.Tab.ID != tabID || got.Tab.PageID != dstPG {
				t.Fatalf("Tab = %+v, want id=%s page_id=%s", got.Tab, tabID, dstPG)
			}
			if got.Workspace.Rev != tc.rev {
				t.Fatalf("Workspace.Rev = %d, want %d", got.Workspace.Rev, tc.rev)
			}
			if got.Selection.SelectedPageID != dstPG || got.Selection.FocusedTabID != tabID {
				t.Fatalf("Selection = %+v, want selected_page_id=%s focused_tab_id=%s", got.Selection, dstPG, tabID)
			}
			if got.IdempotentReplay != tc.idempotentReplay {
				t.Fatalf("IdempotentReplay = %v, want %v", got.IdempotentReplay, tc.idempotentReplay)
			}
		})
	}
}

func TestClient_RespawnTabsBatch(t *testing.T) {
	const (
		hostID = "host_y8m4k2qx7n3p"
		tabA   = "tab_7kf3m9x2qp4d"
		tabB   = "tab_4vn8p2w6ry9z"
	)

	var seenMethod, seenPath, seenVersion string
	var seenReq gridv2.RespawnTabsBatchReq

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		seenMethod = r.Method
		seenPath = r.URL.Path
		seenVersion = r.Header.Get(HeaderAPIVersion)
		if err := json.NewDecoder(r.Body).Decode(&seenReq); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(gridv2.RespawnTabsBatchResp{
			Workspace: gridv2.WorkspaceDoc{
				SchemaVersion: gridv2.SchemaVersionCurrent,
				HostID:        hostID,
				Rev:           8,
			},
			Selection: gridv2.WorkspaceSelection{VisibleTabIDs: []string{tabA}},
			Results: []gridv2.RespawnTabBatchResult{
				{
					TabID:  tabA,
					Status: gridv2.BatchRespawnRespawned,
					Cwd:    "/tmp/repo",
					ResumedAgent: &gridv2.ResumableAgent{
						Agent:      "claude",
						SessionID:  "abc123",
						SessionRef: "claude:abc123",
					},
				},
				{
					TabID:  tabB,
					Status: gridv2.BatchRespawnSkipped,
					Reason: "terminal is already live",
				},
			},
		})
	}))
	defer srv.Close()

	client := New(Options{
		Target: Target{Source: TargetSourceFlag, Name: "test-host", Origin: srv.URL},
	})
	resp, err := client.RespawnTabsBatch(t.Context(), gridv2.RespawnTabsBatchReq{
		ExpectedRev:  7,
		OpID:         "op_client_batch_1",
		TabIDs:       []string{tabA, tabB},
		ResumeAgents: true,
	})
	if err != nil {
		t.Fatalf("RespawnTabsBatch: %v", err)
	}
	if seenMethod != http.MethodPost || seenPath != gridv2.PathTabsRespawnBatch || seenVersion != "2" {
		t.Fatalf("request = (%s %s v=%s), want (POST %s v=2)", seenMethod, seenPath, seenVersion, gridv2.PathTabsRespawnBatch)
	}
	if !seenReq.ResumeAgents || len(seenReq.TabIDs) != 2 || seenReq.TabIDs[0] != tabA || seenReq.OpID != "op_client_batch_1" {
		t.Fatalf("seenReq = %+v", seenReq)
	}
	if resp.Workspace.Rev != 8 || len(resp.Results) != 2 || resp.Results[0].ResumedAgent == nil ||
		resp.Results[0].ResumedAgent.SessionRef != "claude:abc123" || resp.Results[1].Status != gridv2.BatchRespawnSkipped {
		t.Fatalf("unexpected resp = %+v", resp)
	}
}
