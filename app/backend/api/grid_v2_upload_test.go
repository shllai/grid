package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func setupGridV2UploadEnv(t *testing.T, terminalCwd string) (*gridpages.Service, *httptest.Server, string, string) {
	t.Helper()
	xdgState := filepath.Join(t.TempDir(), "xdg-state")
	t.Setenv("XDG_STATE_HOME", xdgState)

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "upload-host"})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	t.Cleanup(func() { _ = svc.Close() })

	doc, err := st.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}

	termResp, err := st.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: doc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Shell",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: terminalCwd},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage terminal: %v", err)
	}

	webResp, err := st.CreateTab(context.Background(), gridv2.CreateTabReq{
		ExpectedRev: termResp.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: termResp.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.com"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreateTab webview: %v", err)
	}

	srv := httptest.NewServer(NewGridV2Handler(svc, GridV2HandlerOptions{}))
	t.Cleanup(srv.Close)

	return svc, srv, termResp.Tab.ID, webResp.Tab.ID
}

func postGridV2Upload(t *testing.T, url, apiVersion, fileName string, content []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if fileName != "" {
		part, err := writer.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, url, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if apiVersion != "" {
		req.Header.Set(gridv2.HeaderAPIVersion, apiVersion)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func TestGridV2Upload_WritesToStateDirWith0700AndZeroRepoMutation(t *testing.T) {
	// Simulate a git repository as the terminal's cwd with an existing .gitignore.
	repoDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitignorePath := filepath.Join(repoDir, ".gitignore")
	originalGitignore := "node_modules/\ndist/\n"
	if err := os.WriteFile(gitignorePath, []byte(originalGitignore), 0o644); err != nil {
		t.Fatal(err)
	}

	_, srv, termTabID, _ := setupGridV2UploadEnv(t, repoDir)
	expectedUploadsDir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "grid", "uploads")

	payload := []byte("hello-grid-v2-attachment")
	resp, raw := postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "2", "screenshot.png", payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, string(raw))
	}

	var result struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !result.OK {
		t.Fatalf("ok = false, want true")
	}

	// Verify file lives directly inside $XDG_STATE_HOME/grid/uploads/<timestamp>-<sanitized-filename>
	if filepath.Dir(result.Path) != expectedUploadsDir {
		t.Fatalf("upload dir = %q, want %q", filepath.Dir(result.Path), expectedUploadsDir)
	}
	base := filepath.Base(result.Path)
	if !regexp.MustCompile(`^\d{12}-screenshot\.png$`).MatchString(base) {
		t.Fatalf("filename = %q, want <12-digit-timestamp>-screenshot.png", base)
	}

	// Verify directory permissions are 0700 and file permissions are 0600
	dirInfo, err := os.Stat(expectedUploadsDir)
	if err != nil {
		t.Fatalf("stat uploads dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("uploads dir perm = %04o, want 0700", perm)
	}
	fileInfo, err := os.Stat(result.Path)
	if err != nil {
		t.Fatalf("stat uploaded file: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("uploaded file perm = %04o, want 0600", perm)
	}

	// Verify contents match byte-for-byte
	gotBytes, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("uploaded content = %q, want %q", gotBytes, payload)
	}

	// Verify zero repo mutation: no .uploads/ directory and .gitignore untouched
	if _, err := os.Stat(filepath.Join(repoDir, ".uploads")); !os.IsNotExist(err) {
		t.Fatalf("repo .uploads/ must never be created (stat err = %v)", err)
	}
	afterGitignore, err := os.ReadFile(gitignorePath)
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	if string(afterGitignore) != originalGitignore {
		t.Fatalf(".gitignore mutated: got %q, want %q", string(afterGitignore), originalGitignore)
	}
}

func TestGridV2Upload_WorksOutsideGitRepoAndHandlesDuplicateNames(t *testing.T) {
	plainDir := t.TempDir()
	_, srv, termTabID, _ := setupGridV2UploadEnv(t, plainDir)
	expectedUploadsDir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "grid", "uploads")

	resp1, raw1 := postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "2", "note.txt", []byte("first"))
	resp2, raw2 := postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "2", "note.txt", []byte("second"))
	if resp1.StatusCode != http.StatusOK || resp2.StatusCode != http.StatusOK {
		t.Fatalf("statuses = %d/%d, want 200/200", resp1.StatusCode, resp2.StatusCode)
	}

	var r1, r2 struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
	}
	_ = json.Unmarshal(raw1, &r1)
	_ = json.Unmarshal(raw2, &r2)

	if filepath.Dir(r1.Path) != expectedUploadsDir || filepath.Dir(r2.Path) != expectedUploadsDir {
		t.Fatalf("paths %q and %q must both be in %q", r1.Path, r2.Path, expectedUploadsDir)
	}
	if r1.Path == r2.Path {
		t.Fatalf("duplicate upload overwrote same path %q", r1.Path)
	}
	b1, _ := os.ReadFile(r1.Path)
	b2, _ := os.ReadFile(r2.Path)
	if string(b1) != "first" || string(b2) != "second" {
		t.Fatalf("contents = %q / %q, want first / second", string(b1), string(b2))
	}
	if _, err := os.Stat(filepath.Join(plainDir, ".uploads")); !os.IsNotExist(err) {
		t.Fatalf("plain dir .uploads/ must never be created")
	}
	if _, err := os.Stat(filepath.Join(plainDir, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("plain dir .gitignore must never be created")
	}
}

func TestGridV2Upload_FilenameSanitization(t *testing.T) {
	_, srv, termTabID, _ := setupGridV2UploadEnv(t, t.TempDir())
	expectedUploadsDir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "grid", "uploads")

	cases := []struct {
		name      string
		rawName   string
		wantMatch string
	}{
		{"traversal", "../../../etc/passwd", `^\d{12}-passwd$`},
		{"windows_sep", `..\..\secret\file.txt`, `^\d{12}-secret-file\.txt$`},
		{"dots_only", "...", `^\d{12}-upload$`},
		{"nested_dots", "..foo..bar.log", `^\d{12}-foobar\.log$`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, raw := postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "2", tc.rawName, []byte("ok"))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, string(raw))
			}
			var res struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(raw, &res); err != nil {
				t.Fatal(err)
			}
			if filepath.Dir(res.Path) != expectedUploadsDir {
				t.Fatalf("path %q escaped %q", res.Path, expectedUploadsDir)
			}
			base := filepath.Base(res.Path)
			if !regexp.MustCompile(tc.wantMatch).MatchString(base) {
				t.Fatalf("sanitized base = %q, want match %s", base, tc.wantMatch)
			}
		})
	}
}

func TestGridV2Upload_ValidationAndVersionGuard(t *testing.T) {
	svc, srv, termTabID, webTabID := setupGridV2UploadEnv(t, t.TempDir())

	// Missing X-Grid-Api-Version -> 426
	resp, _ := postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "", "a.txt", []byte("x"))
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("missing version header: status = %d, want 426", resp.StatusCode)
	}

	// Wrong X-Grid-Api-Version -> 426
	resp, _ = postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "1", "a.txt", []byte("x"))
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("v1 header: status = %d, want 426", resp.StatusCode)
	}

	// Invalid Tab ID / internal pane_ ID -> 400
	resp, raw := postGridV2Upload(t, srv.URL+gridv2.TabUploadPath("pane_01ARZ3NDEKTSV4RRFFQ69G5FAV"), "2", "a.txt", []byte("x"))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("pane id: status = %d, want 400, body = %s", resp.StatusCode, string(raw))
	}

	// Missing Tab ID -> 404
	resp, raw = postGridV2Upload(t, srv.URL+gridv2.TabUploadPath("tab_zzzzzzzzzzzz"), "2", "a.txt", []byte("x"))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing tab: status = %d, want 404, body = %s", resp.StatusCode, string(raw))
	}

	// Non-terminal Tab (webview) -> 400
	resp, raw = postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(webTabID), "2", "a.txt", []byte("x"))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("webview tab: status = %d, want 400, body = %s", resp.StatusCode, string(raw))
	}

	// Missing file field -> 400
	resp, raw = postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "2", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing file: status = %d, want 400, body = %s", resp.StatusCode, string(raw))
	}

	// Closed/retired terminal Tab -> 404 with retired: true
	doc, err := svc.Store().ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().CloseTab(context.Background(), termTabID, gridv2.CloseTabReq{
		ExpectedRev:       doc.Rev,
		ConfirmActiveWork: true,
	}); err != nil {
		t.Fatalf("CloseTab: %v", err)
	}
	resp, raw = postGridV2Upload(t, srv.URL+gridv2.TabUploadPath(termTabID), "2", "a.txt", []byte("x"))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("retired tab: status = %d, want 404, body = %s", resp.StatusCode, string(raw))
	}
	var apiErr gridv2.APIError
	if err := json.Unmarshal(raw, &apiErr); err != nil {
		t.Fatal(err)
	}
	if !apiErr.Retired {
		t.Fatalf("expected retired=true for closed tab, got %+v", apiErr)
	}
}

type repeatByteReader byte

func (b repeatByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

func TestGridV2Upload_Enforces50MBSizeLimit(t *testing.T) {
	_, srv, termTabID, _ := setupGridV2UploadEnv(t, t.TempDir())
	expectedUploadsDir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "grid", "uploads")

	// Build a streaming multipart body strictly larger than 50 MB using
	// io.MultiReader so we exercise the exact production uploadMaxBytes cap
	// without allocating 50 MB in RAM or blocking on pipes.
	const boundary = "gridv2testboundary50mb"
	prefix := "--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"oversized.bin\"\r\n" +
		"Content-Type: application/octet-stream\r\n\r\n"
	suffix := "\r\n--" + boundary + "--\r\n"

	body := io.MultiReader(
		strings.NewReader(prefix),
		io.LimitReader(repeatByteReader('A'), uploadMaxBytes+1),
		strings.NewReader(suffix),
	)

	req, err := http.NewRequest(http.MethodPost, srv.URL+gridv2.TabUploadPath(termTabID), body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(gridv2.HeaderAPIVersion, "2")
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("oversized upload request error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413, body = %s", resp.StatusCode, string(raw))
	}
	if !strings.Contains(string(raw), "50MB") {
		t.Fatalf("error body = %q, want mention of 50MB limit", string(raw))
	}

	// Ensure no file was left behind in the uploads directory.
	if entries, err := os.ReadDir(expectedUploadsDir); err == nil && len(entries) > 0 {
		t.Fatalf("expected no files written on 413, found %d", len(entries))
	}
}

func TestGridV2Upload_MountedOnServerRouter(t *testing.T) {
	xdgState := filepath.Join(t.TempDir(), "xdg-state")
	t.Setenv("XDG_STATE_HOME", xdgState)

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "router-host"})
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{})
	defer func() { _ = svc.Close() }()

	doc, err := st.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	termResp, err := st.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: doc.Rev,
		Title:       "Main",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Main",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: t.TempDir()},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}

	router, s := NewTestRouterAndServer(slog.New(slog.NewTextHandler(io.Discard, nil)), &mockSessionFetcher{}, &mockTmuxOps{}, "router-host")
	s.SetGridService(svc)
	ts := httptest.NewServer(router)
	defer ts.Close()

	resp, raw := postGridV2Upload(t, ts.URL+gridv2.TabUploadPath(termResp.Tab.ID), "2", "via-router.txt", []byte("router-ok"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, string(raw))
	}
	var out struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || !strings.HasPrefix(out.Path, filepath.Join(xdgState, "grid", "uploads")) {
		t.Fatalf("unexpected router upload response: %+v", out)
	}
}
