package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"grid/api"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hosts"
)

func TestTabURL_GridV2ExplicitTabAndCanonicalURL(t *testing.T) {
	tsWithOrigin, _, svcWithOrigin, _, _ := startTestGridAPIServer(t)
	wsDoc, err := svcWithOrigin.Store().ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	created, err := svcWithOrigin.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/docs"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tabOriginID := created.Tab.ID

	// Second server with NO registered HTTPS origin (should emit bare tab_<12>).
	noOriginStore := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "local-only",
	})
	t.Cleanup(func() { _ = noOriginStore.Close() })
	noOriginRouter, noOriginSrv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"local-only",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	noOriginSvc := gridpages.NewService(noOriginStore, nil, gridpages.ServiceOptions{})
	t.Cleanup(func() { _ = noOriginSvc.Close() })
	noOriginSrv.SetGridService(noOriginSvc)
	tsNoOrigin := httptest.NewServer(noOriginRouter)
	t.Cleanup(tsNoOrigin.Close)

	noWsDoc, err := noOriginStore.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	noOriginCreated, err := noOriginSvc.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: noWsDoc.Rev,
		Title:       "Local",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Notes",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/notes"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tabNoOriginID := noOriginCreated.Tab.ID

	noOriginHostID, err := noOriginSvc.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	withOriginHostID, err := svcWithOrigin.HostID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	routeTestHTTPS(t, map[string]string{
		"https://local-only.example.org": tsNoOrigin.URL,
		"https://grid.example.org":       tsWithOrigin.URL,
	})

	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)
	if err := hosts.Save(filepath.Join(configDir, "hosts.yaml"), hosts.File{
		DefaultHost: noOriginHostID,
		Hosts: []hosts.Host{
			{URL: "https://local-only.example.org", HostID: noOriginHostID},
			{URL: "https://grid.example.org", HostID: withOriginHostID},
		},
		Cache: map[string]hosts.CacheEntry{
			noOriginHostID:   {Name: "local-only"},
			withOriginHostID: {Name: "prod"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Bare tab_<12> on host with registered HTTPS origin emits https://<fqdn>/<tab_id>.
	out, _, err := runRootArgs(t, "tab", "url", tabOriginID, "--host", "prod")
	if err != nil || out != "https://grid.example.org/"+tabOriginID+"\n" {
		t.Fatalf("tab url %s --host prod = %q (err=%v)", tabOriginID, out, err)
	}

	// 2. --short emits bare tab_<12>, --json emits structured Grid v2 metadata.
	out, _, err = runRootArgs(t, "tab", "url", tabOriginID, "--host", "prod", "--short")
	if err != nil || out != tabOriginID+"\n" {
		t.Fatalf("tab url --short = %q (err=%v)", out, err)
	}
	out, _, err = runRootArgs(t, "tab", "url", tabOriginID, "--host", "prod", "--json")
	if err != nil {
		t.Fatalf("tab url --json err = %v", err)
	}
	var env struct {
		OK     bool         `json:"ok"`
		Result tabURLResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.OK {
		t.Fatalf("tab url --json = %q (%v)", out, err)
	}
	if env.Result.URL != "https://grid.example.org/"+tabOriginID || env.Result.Short != tabOriginID ||
		!env.Result.Canonical || env.Result.HostID != withOriginHostID || env.Result.TabID != tabOriginID {
		t.Fatalf("unexpected tab url --json result: %+v", env.Result)
	}

	// 3. Canonical URL resolves directly against prod even with default_host=local-only.
	out, _, err = runRootArgs(t, "tab", "url", "https://grid.example.org/"+tabOriginID)
	if err != nil || out != "https://grid.example.org/"+tabOriginID+"\n" {
		t.Fatalf("tab url canonical = %q (err=%v)", out, err)
	}

	// 4. Canonical URL conflicting with explicit --host is rejected (exit 2).
	_, _, err = runRootArgs(t, "tab", "url", "https://grid.example.org/"+tabOriginID, "--host", "local-only")
	if err == nil || exitCode(err) != exitUsage {
		t.Fatalf("conflicting canonical URL + --host: err=%v exit=%d, want exit 2", err, exitCode(err))
	}

	// 5. Bare tab_<12> on host without HTTPS origin emits bare tab_<12>.
	out, _, err = runRootArgs(t, "tab", "url", tabNoOriginID)
	if err != nil || out != tabNoOriginID+"\n" {
		t.Fatalf("tab url local-only = %q (err=%v)", out, err)
	}

	// 6. Legacy tmux, grid://, ws_*, /_grid/, and unregistered canonical URLs are rejected.
	for _, bad := range []string{
		"@5",
		"%3",
		"=main:work",
		"web/2",
		"peer/work/@3",
		"ws_legacy123456",
		"grid://open?url=https%3A%2F%2Fgrid.example.org%2F" + tabOriginID,
		"https://unknown.example.org/" + tabOriginID,
		"https://grid.example.org/_grid/" + tabOriginID,
	} {
		if _, _, berr := runRootArgs(t, "tab", "url", bad); berr == nil {
			t.Fatalf("expected failure for tab url %q", bad)
		}
	}
}

func TestTabURL_OfflineVerifiedCaller(t *testing.T) {
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	t.Setenv("GRID_HOST", "127.0.0.1")
	t.Setenv("GRID_PORT", "1")

	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "loom2",
		CanonicalOrigin: "https://hk-loom2.tail1234.ts.net",
	})
	t.Cleanup(func() { _ = store.Close() })
	wsDoc, err := store.ReadWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreatePage(t.Context(), gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "dev",
			Terminal: &gridv2.TerminalTabSpec{},
		},
	}, gridpages.TerminalBinding{TerminalID: 1001, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	tabID := created.Tab.ID

	sockPath := filepath.Join(t.TempDir(), "gmux.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	origEnv, origSock, origStore := callerGmuxEnvFn, callerGmuxSocketPathFn, callerGridStoreFn
	callerGmuxEnvFn = func() (string, string) { return "1001", sockPath }
	callerGmuxSocketPathFn = func() (string, error) { return sockPath, nil }
	callerGridStoreFn = func() (*gridpages.Store, error) { return store, nil }
	t.Cleanup(func() {
		callerGmuxEnvFn = origEnv
		callerGmuxSocketPathFn = origSock
		callerGridStoreFn = origStore
	})

	stdout, _, err := runTargetCmd(t, "", "tab", "url")
	if err != nil || stdout != "https://hk-loom2.tail1234.ts.net/"+tabID+"\n" {
		t.Fatalf("grid tab url = %q, %v", stdout, err)
	}

	stdout, _, err = runTargetCmd(t, "", "tab", "url", "--short")
	if err != nil || stdout != tabID+"\n" {
		t.Fatalf("grid tab url --short = %q, %v", stdout, err)
	}

	// Closing the socket listener makes it stale: offline tab url must refuse with exit 2.
	_ = ln.Close()
	if _, _, err := runTargetCmd(t, "", "tab", "url"); err == nil || exitCode(err) != exitUsage {
		t.Fatalf("stale socket offline tab url: err=%v exit=%d, want exit 2", err, exitCode(err))
	}
}
