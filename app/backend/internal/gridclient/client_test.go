package gridclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/gridstore"
	"grid/internal/hosts"
)

func TestResolveTarget_PrecedenceAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	hPath := filepath.Join(dir, "hosts.yaml")
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: "vm-a",
		Hosts: []hosts.Host{
			{Name: "vm-a", URL: "https://vm-a.tail1234.ts.net"},
			{Name: "vm-b", URL: "http://10.0.0.2:6133"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Explicit --host overrides default_host.
	tgt, err := ResolveTarget(ResolveOptions{
		HostFlag:        "vm-b",
		HostFlagChanged: true,
		HostsPath:       hPath,
		LocalOrigin:     "http://127.0.0.1:6133",
	})
	if err != nil || tgt.Source != TargetSourceFlag || tgt.Name != "vm-b" || tgt.Origin != "http://10.0.0.2:6133" {
		t.Fatalf("flag override = (%+v, %v)", tgt, err)
	}

	// 2. No --host uses default_host.
	tgt, err = ResolveTarget(ResolveOptions{
		HostsPath:   hPath,
		LocalOrigin: "http://127.0.0.1:6133",
	})
	if err != nil || tgt.Source != TargetSourceDefault || tgt.Name != "vm-a" || tgt.Origin != "https://vm-a.tail1234.ts.net" {
		t.Fatalf("default_host = (%+v, %v)", tgt, err)
	}

	// 3. Clearing default_host restores local targeting.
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
	if err := hosts.Save(hPath, hosts.File{
		DefaultHost: "ghost",
		Hosts:       []hosts.Host{{Name: "vm-b", URL: "http://10.0.0.2:6133"}},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = ResolveTarget(ResolveOptions{
		HostsPath:   hPath,
		LocalOrigin: "http://127.0.0.1:6133",
	})
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindPrecondition || !strings.Contains(ce.Error(), "ghost") || !strings.Contains(ce.Error(), "grid hosts default --clear") {
		t.Fatalf("dangling default err = %v", err)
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

func TestClient_APINegotiationCompatibleOlderServerAnd426FailClosed(t *testing.T) {
	// 1. Compatible older server omitting api block on /api/health.
	var gotVersionHeader string
	var mutHits atomic.Int32
	olderSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"hostname": "old-vm",
			})
			return
		}
		gotVersionHeader = r.Header.Get(HeaderAPIVersion)
		mutHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"store_state": "ok",
			"host":        map[string]any{"id": "host_1"},
			"workspaces":  []any{},
		})
	}))
	defer olderSrv.Close()

	clientNewer := New(Options{
		Target:       Target{Source: TargetSourceFlag, Name: "old-vm", Origin: olderSrv.URL},
		ClientAPIMin: 1,
		ClientAPIMax: 2,
	})
	if _, err := clientNewer.GetHost(t.Context()); err != nil {
		t.Fatalf("newer client against legacy server failed: %v", err)
	}
	if gotVersionHeader != "1" || mutHits.Load() != 1 {
		t.Fatalf("gotVersionHeader=%q mutHits=%d", gotVersionHeader, mutHits.Load())
	}

	// 2. Incompatible server advertising [3, 4] fails closed BEFORE mutation.
	incompatHits := atomic.Int32{}
	futureSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    map[string]any{"current": 4, "min": 3, "max": 4, "header": HeaderAPIVersion},
			})
			return
		}
		incompatHits.Add(1)
	}))
	defer futureSrv.Close()

	clientIncompat := New(Options{
		Target:       Target{Source: TargetSourceDefault, Name: "future-vm", Origin: futureSrv.URL},
		ClientAPIMin: 1,
		ClientAPIMax: 2,
	})
	_, err := clientIncompat.CreateWorkspace(t.Context(), gridstore.CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "ws1",
		Name:        "WS1",
	})
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindIncompatible || incompatHits.Load() != 0 || !strings.Contains(ce.Error(), "future-vm") {
		t.Fatalf("expected incompatible fail-closed before mutation, err=%v hits=%d", err, incompatHits.Load())
	}

	// 3. HTTP 426 Upgrade Required from server is mapped to ErrKindIncompatible.
	srv426 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    map[string]any{"current": 1, "min": 1, "max": 1, "header": HeaderAPIVersion},
			})
			return
		}
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "incompatible schema_version 99",
			"code":  "incompatible_schema_version",
		})
	}))
	defer srv426.Close()

	c426 := New(Options{Target: Target{Source: TargetSourceFlag, Name: "s426", Origin: srv426.URL}})
	_, err = c426.ImportTmux(t.Context(), ImportTmuxRequest{Server: "demo"})
	if !errors.As(err, &ce) || ce.Kind != ErrKindIncompatible || ce.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("expected ErrKindIncompatible on 426, got %v", err)
	}
}

func TestClient_RiffTimeoutReconciliationAndSendNeverReplay(t *testing.T) {
	var riffPosts atomic.Int32
	var sendPosts atomic.Int32
	var opLookups atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.URL.Path == "/api/grid/riff":
			riffPosts.Add(1)
			// Simulate slow server exceeding client request timeout while server commits.
			time.Sleep(150 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(RiffResponse{
				Results: nil,
			})
		case strings.HasPrefix(r.URL.Path, "/api/grid/ops/"):
			n := opLookups.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"op_id":  "op_test1",
					"status": "in_flight",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"op_id":  "op_test1",
				"status": "committed",
				"result": map[string]any{
					"op_id":             "op_test1",
					"idempotent_replay": true,
					"results": []map[string]any{{
						"workspace_id":   "ws_01",
						"workspace_slug": "hexokit",
						"tab_id":         "tab_01",
					}},
				},
			})
		case r.URL.Path == "/api/grid/terminals/send":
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

	// Pre-negotiate health so timeout budget goes cleanly to POST.
	if _, err := client.EnsureCompatible(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 1. Riff times out on POST -> reconciles in_flight -> committed via GET /api/grid/ops/{opId} with ZERO second POST!
	resp, err := client.Riff(t.Context(), RiffRequest{
		OpID:      "op_test1",
		Workspace: "hexokit",
	})
	if err != nil {
		t.Fatalf("Riff reconciliation err = %v", err)
	}
	if riffPosts.Load() != 1 || opLookups.Load() < 2 || len(resp.Results) != 1 || resp.Results[0].TabID != "tab_01" {
		t.Fatalf("riffPosts=%d opLookups=%d resp=%+v", riffPosts.Load(), opLookups.Load(), resp)
	}

	// 2. SendTerminal times out -> NEVER retries, returns ErrKindAmbiguousTimeout with warning.
	_, err = client.SendTerminal(t.Context(), SendRequest{Target: "sfc_1", Text: "hello"})
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindAmbiguousTimeout || sendPosts.Load() != 1 {
		t.Fatalf("expected ErrKindAmbiguousTimeout with 1 send POST, got err=%v sendPosts=%d", err, sendPosts.Load())
	}
	if !strings.Contains(ce.Error(), "NOT replayed") {
		t.Fatalf("expected NOT replayed warning in error: %v", ce)
	}
}

func TestClient_IdempotentPostReconciliation_BareHostWorkspaceAndTwoWorkspaceReceipts(t *testing.T) {
	wsID := gridstore.NewWorkspaceID()
	wsID2 := gridstore.NewWorkspaceID()
	tabID := gridstore.NewTabID()
	sfcID := gridstore.NewSurfaceID()
	stkID := gridstore.NewStackID()

	bareHost := gridstore.HostDoc{
		SchemaVersion:  1,
		Rev:            7,
		WorkspaceOrder: []string{wsID, wsID2},
		Workspaces: map[string]gridstore.WorkspaceSummary{
			wsID:  {ID: wsID, Slug: "alpha", Name: "Alpha", MuxID: wsID},
			wsID2: {ID: wsID2, Slug: "beta", Name: "Beta", MuxID: wsID2},
		},
	}
	bareWS := gridstore.WorkspaceDoc{
		SchemaVersion: 1,
		Rev:           12,
		ID:            wsID,
		Slug:          "alpha",
		Name:          "Alpha Updated",
		MuxID:         wsID,
		TabOrder:      []string{tabID},
		Tabs: map[string]gridstore.Tab{
			tabID: {
				ID:             tabID,
				Title:          "main",
				FocusedStackID: stkID,
				Layout: &gridstore.LayoutNode{
					Type:            gridstore.LayoutStack,
					ID:              stkID,
					ActiveSurfaceID: sfcID,
					SurfaceIDs:      []string{sfcID},
				},
			},
		},
		Surfaces:  map[string]gridstore.Surface{},
		Resources: map[string]gridstore.Resource{},
	}
	twoWS := map[string]any{
		"src": bareWS,
		"dst": gridstore.WorkspaceDoc{
			SchemaVersion: 1,
			Rev:           4,
			ID:            wsID2,
			Slug:          "beta",
			Name:          "Beta",
			MuxID:         wsID2,
		},
	}

	receipts := map[string]any{
		"op_reorder_ws": bareHost,
		"op_delete_ws":  bareHost,
		"op_update_ws":  bareWS,
		"op_layout":     bareWS,
		"op_close_tab":  bareWS,
		"op_move_intra": bareWS,
		"op_move_cross": twoWS,
		"op_empty":      nil,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/grid/ops/") {
			opID := strings.TrimPrefix(r.URL.Path, "/api/grid/ops/")
			res, ok := receipts[opID]
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"op_id": opID, "status": "unknown"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"op_id":  opID,
				"status": "committed",
				"result": res,
			})
			return
		}
		// Simulate ambiguous timeout on all POSTs.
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

	// ReorderWorkspaces -> bare HostDoc
	reord, err := client.ReorderWorkspaces(t.Context(), gridstore.ReorderWorkspacesReq{
		ExpectedRev:    6,
		OpID:           "op_reorder_ws",
		WorkspaceOrder: []string{wsID, wsID2},
	})
	if err != nil || !reord.IdempotentReplay || reord.Host.Rev != 7 || len(reord.Host.WorkspaceOrder) != 2 {
		t.Fatalf("ReorderWorkspaces reconciled = (%+v, %v)", reord, err)
	}

	// DeleteWorkspace -> bare HostDoc
	del, err := client.DeleteWorkspace(t.Context(), wsID2, gridstore.DeleteWorkspaceReq{
		ExpectedRev: 6,
		OpID:        "op_delete_ws",
	})
	if err != nil || !del.IdempotentReplay || del.Host.Rev != 7 {
		t.Fatalf("DeleteWorkspace reconciled = (%+v, %v)", del, err)
	}

	// UpdateWorkspace -> bare WorkspaceDoc
	newName := "Alpha Updated"
	upd, err := client.UpdateWorkspace(t.Context(), wsID, gridstore.UpdateWorkspaceReq{
		ExpectedRev: 11,
		OpID:        "op_update_ws",
		Name:        &newName,
	})
	if err != nil || !upd.IdempotentReplay || upd.Workspace.ID != wsID || upd.Workspace.Rev != 12 || upd.Workspace.Name != "Alpha Updated" {
		t.Fatalf("UpdateWorkspace reconciled = (%+v, %v)", upd, err)
	}

	// UpdateLayout -> bare WorkspaceDoc
	lay, err := client.UpdateLayout(t.Context(), wsID, gridstore.UpdateLayoutReq{
		ExpectedRev: 11,
		OpID:        "op_layout",
		TabID:       tabID,
		Action:      gridstore.LayoutActionFocusStack,
		StackID:     stkID,
	})
	if err != nil || !lay.IdempotentReplay || lay.Workspace.ID != wsID || lay.Workspace.Rev != 12 {
		t.Fatalf("UpdateLayout reconciled = (%+v, %v)", lay, err)
	}

	// CloseTab -> bare WorkspaceDoc
	cls, err := client.CloseTab(t.Context(), wsID, tabID, gridstore.CloseReq{
		ExpectedRev: 11,
		OpID:        "op_close_tab",
	})
	if err != nil || !cls.IdempotentReplay || cls.Workspace.ID != wsID || cls.Workspace.Rev != 12 {
		t.Fatalf("CloseTab reconciled = (%+v, %v)", cls, err)
	}

	// MoveSurface (intra-workspace bare WorkspaceDoc)
	mv1, err := client.MoveSurface(t.Context(), wsID, gridstore.MoveSurfaceReq{
		ExpectedRev: 11,
		OpID:        "op_move_intra",
		SurfaceID:   sfcID,
		TargetTabID: tabID,
	})
	if err != nil || !mv1.IdempotentReplay || mv1.Workspace.ID != wsID || mv1.Workspace.Rev != 12 {
		t.Fatalf("MoveSurface(intra) reconciled = (%+v, %v)", mv1, err)
	}

	// MoveSurface (cross-workspace {src, dst})
	mv2, err := client.MoveSurface(t.Context(), wsID, gridstore.MoveSurfaceReq{
		ExpectedRev: 11,
		OpID:        "op_move_cross",
		SurfaceID:   sfcID,
		TargetTabID: tabID,
	})
	if err != nil || !mv2.IdempotentReplay || mv2.Workspace.ID != wsID || mv2.Workspace.Rev != 12 {
		t.Fatalf("MoveSurface(cross) reconciled = (%+v, %v)", mv2, err)
	}

	// Empty committed receipt must fail explicitly rather than returning zeroed struct.
	if _, err := client.UpdateWorkspace(t.Context(), wsID, gridstore.UpdateWorkspaceReq{
		ExpectedRev: 11,
		OpID:        "op_empty",
	}); err == nil {
		t.Fatal("expected error on empty committed receipt, got nil")
	}
}
