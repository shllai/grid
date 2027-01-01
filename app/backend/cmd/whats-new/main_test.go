package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const cliPost = `<!doctype html>
<html><head>
<title>%s</title>
<meta name="description" content="A teaser">
<meta name="robots" content="noindex">
<link rel="stylesheet" href="../_shared/banner.css">
<script src="../_shared/banner.js" defer></script>
</head><body>Release notes</body></html>`

// cliSource writes a source tree whose release posts straddle 3.29 so a
// public build and an upcoming build differ.
func cliSource(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(name, data string) {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("_shared/banner.css", "body { color: CanvasText; }")
	write("_shared/banner.js", "'use strict';")
	write("3.29/index.html", fmt.Sprintf(cliPost, "Release 3.29"))
	write("3.30/index.html", fmt.Sprintf(cliPost, "Release 3.30"))
	write("welcome/index.html", fmt.Sprintf(cliPost, "Welcome"))
	write("_templates/demo/index.html", fmt.Sprintf(cliPost, "Template"))
	return root
}

func TestRunBuilds(t *testing.T) {
	source := cliSource(t)

	public := filepath.Join(t.TempDir(), "_site")
	if err := run([]string{"--source", source, "--output", public, "--released-through", "v3.29.0"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if ids := cliFeedIDs(t, filepath.Join(public, "release")); !slices.Equal(ids, []string{"3.29", "welcome"}) {
		t.Errorf("public /release/ feed = %v, want [3.29 welcome]", ids)
	}
	if ids := cliFeedIDs(t, public); !slices.Equal(ids, []string{"3.29", "welcome"}) {
		t.Errorf("legacy / feed = %v, want [3.29 welcome]", ids)
	}
	if _, err := os.Stat(filepath.Join(public, "link")); !os.IsNotExist(err) {
		t.Errorf("public build without --link-script should not create /link: %v", err)
	}

	upcoming := filepath.Join(t.TempDir(), "_site")
	if err := run([]string{"--source", source, "--output", upcoming, "--upcoming"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if ids := cliFeedIDs(t, filepath.Join(upcoming, "release")); !slices.Equal(ids, []string{"3.30", "3.29", "0.0-template1", "welcome"}) {
		t.Errorf("upcoming /release/ feed = %v, want [3.30 3.29 0.0-template1 welcome]", ids)
	}
}

func TestRunSkipNotesAndLinkScript(t *testing.T) {
	linkScript := filepath.Join(t.TempDir(), "link.sh")
	wantBytes := []byte("#!/bin/sh\necho staged-link\n")
	if err := os.WriteFile(linkScript, wantBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "_site")
	if err := run([]string{"--output", output, "--skip-notes", "--link-script", linkScript}, io.Discard); err != nil {
		t.Fatal(err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(output, "link"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Errorf("/link = %q, want %q", gotBytes, wantBytes)
	}
	if _, err := os.Stat(filepath.Join(output, "release")); !os.IsNotExist(err) {
		t.Errorf("/release should not exist with --skip-notes: %v", err)
	}
}

func TestPreviewHandlerServesPagesContract(t *testing.T) {
	source := cliSource(t)
	linkScript := filepath.Join(t.TempDir(), "link.sh")
	wantBytes := []byte("#!/bin/sh\nmain() { printf 'ok\\n'; }\nmain \"$@\"\n")
	if err := os.WriteFile(linkScript, wantBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "_site")
	if err := run([]string{
		"--source", source,
		"--output", output,
		"--released-through", "v3.29.0",
		"--link-script", linkScript,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(newPreviewHandler(output))
	defer srv.Close()

	get := func(path string) (*http.Response, []byte) {
		t.Helper()
		resp, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return resp, body
	}

	// Reserved root /
	resp, body := get("/")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<title>Grid</title>") {
		t.Fatalf("GET / = %d, body=%q", resp.StatusCode, string(body))
	}

	// Exact static script bytes at /link
	resp, body = get("/link")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /link = %d, want 200", resp.StatusCode)
	}
	if !bytes.Equal(body, wantBytes) {
		t.Fatalf("GET /link bytes mismatch:\ngot:  %q\nwant: %q", body, wantBytes)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("GET /link Content-Type = %q, want text/plain*", ct)
	}

	// New /release/ archive, feed, shared assets, and posts
	for _, path := range []string{"/release/", "/release/index.json", "/release/3.29/", "/release/welcome/", "/release/_shared/banner.css"} {
		resp, _ = get(path)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, resp.StatusCode)
		}
	}

	// Legacy client URLs
	for _, path := range []string{"/index.json", "/3.29/", "/welcome/", "/_shared/banner.css"} {
		resp, _ = get(path)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, resp.StatusCode)
		}
	}
}

func TestRunCheckPost(t *testing.T) {
	source := cliSource(t)
	for _, tc := range []struct {
		minor string
		want  string
	}{
		{"3.29", "present"},
		{"3.31", "missing"},
	} {
		var stdout bytes.Buffer
		if err := run([]string{"--source", source, "--check-post", tc.minor}, &stdout); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(stdout.String()); got != tc.want {
			t.Errorf("--check-post %s = %q, want %q", tc.minor, got, tc.want)
		}
	}
	if err := run([]string{"--source", source, "--check-post", "3.29-foo"}, io.Discard); err == nil {
		t.Error("expected --check-post to reject a non-minor ID")
	}
}

func TestRunRequiresReleasedThrough(t *testing.T) {
	source := cliSource(t)

	missing := filepath.Join(t.TempDir(), "_site")
	err := run([]string{"--source", source, "--output", missing}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--released-through is required") {
		t.Fatalf("error = %v, want the released-through requirement", err)
	}
	if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
		t.Errorf("output was created without a released version: %v", statErr)
	}

	invalid := filepath.Join(t.TempDir(), "_site")
	err = run([]string{"--source", source, "--output", invalid, "--released-through", "latest"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "must be MAJOR.MINOR.PATCH") {
		t.Fatalf("error = %v, want an invalid released version", err)
	}
	if _, statErr := os.Stat(invalid); !os.IsNotExist(statErr) {
		t.Errorf("output was created for an invalid released version: %v", statErr)
	}
}

// TestMainUsageErrors proves the executable keeps the flag package's usage
// contract: an unknown flag and an unexpected positional argument each exit 2,
// print their diagnostic once, and print usage.
func TestMainUsageErrors(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not available — skipping the executable boundary test")
	}
	bin := filepath.Join(t.TempDir(), "whats-new")
	buildCtx, cancelBuild := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancelBuild()
	if out, err := exec.CommandContext(buildCtx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, string(out))
	}

	const usageLine = "Usage of whats-new:"
	tests := []struct {
		name string
		args []string
	}{
		{"unknown flag", []string{"--nope"}},
		{"unexpected argument", []string{"extra"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(context.Background(), bin, tc.args...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("exit = %v, want code 2 (stderr: %s)", err, stderr.String())
			}
			if got := strings.Count(stderr.String(), usageLine); got != 1 {
				t.Errorf("stderr prints usage %d times, want once:\n%s", got, stderr.String())
			}
		})
	}

	t.Run("unknown flag diagnostic once", func(t *testing.T) {
		cmd := exec.CommandContext(context.Background(), bin, "--nope")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		_ = cmd.Run()
		if got := strings.Count(stderr.String(), "flag provided but not defined: -nope"); got != 1 {
			t.Errorf("diagnostic printed %d times, want once:\n%s", got, stderr.String())
		}
	})
}

func cliFeedIDs(t *testing.T, output string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(output, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var feed struct {
		Posts []struct {
			ID string `json:"id"`
		} `json:"posts"`
	}
	if err := json.Unmarshal(data, &feed); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(feed.Posts))
	for _, post := range feed.Posts {
		ids = append(ids, post.ID)
	}
	return ids
}
