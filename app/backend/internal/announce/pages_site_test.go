package announce

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWritePagesSiteMovesReleaseAndPreservesLegacyURLs(t *testing.T) {
	linkSource := filepath.Join(t.TempDir(), "link.sh")
	wantScript := []byte("#!/bin/sh\nmain() {\n  printf 'ok %s\\n' \"$1\"\n}\nmain \"$@\"\n")
	if err := os.WriteFile(linkSource, wantScript, 0o755); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "_site")
	err := WritePagesSite(output, PagesSiteOptions{
		Source:         fixturePosts(),
		PostSite:       PostSiteOptions{Released: "10.1.0"},
		LinkScriptPath: linkSource,
	}, fixtureTime)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Root / is reserved for Grid (not the What's New archive).
	rootHTML := siteFile(t, output, "index.html")
	if !strings.Contains(rootHTML, "<title>Grid</title>") || !strings.Contains(rootHTML, `href="release/"`) {
		t.Errorf("reserved root page unexpected:\n%s", rootHTML)
	}
	if strings.Contains(rootHTML, `id="post-list"`) {
		t.Error("root / must be reserved for Grid and not serve the What's New archive")
	}

	// 2. Exact static bytes at /link.
	gotScript, err := os.ReadFile(filepath.Join(output, "link"))
	if err != nil {
		t.Fatalf("read /link: %v", err)
	}
	if !bytes.Equal(gotScript, wantScript) {
		t.Errorf("/link bytes differ from source script:\ngot:  %q\nwant: %q", gotScript, wantScript)
	}

	// 3. Canonical /release/ archive, feed, shared assets, and posts.
	golden := siteFile(t, "testdata", "posts.golden.json")
	if got := siteFile(t, output, "release/index.json"); got != golden {
		t.Errorf("/release/index.json differs from golden:\n%s", got)
	}
	archiveHTML := siteFile(t, output, "release/index.html")
	if !strings.Contains(archiveHTML, `href="3.26-b/"`) || !strings.Contains(archiveHTML, `through v10.1.0`) {
		t.Errorf("/release/index.html unexpected:\n%s", archiveHTML)
	}
	if got := siteFile(t, output, "release/_shared/banner.css"); !strings.Contains(got, "CanvasText") {
		t.Errorf("/release/_shared/banner.css = %q", got)
	}
	if got := siteFile(t, output, "release/3.26/thumb.webp"); got != "thumbnail" {
		t.Errorf("/release/3.26/thumb.webp = %q", got)
	}

	// 4. Legacy root URLs remain readable for already-installed clients.
	if got := siteFile(t, output, "index.json"); got != golden {
		t.Errorf("legacy /index.json differs from /release/index.json:\n%s", got)
	}
	for _, rel := range []string{
		"_shared/banner.css",
		"_shared/banner.js",
		"3.26/index.html",
		"3.26/thumb.webp",
		"3.26-b/index.html",
		"3.9/index.html",
		"10.1/index.html",
		"welcome/index.html",
	} {
		want := siteFile(t, output, filepath.Join("release", rel))
		got := siteFile(t, output, rel)
		if got != want {
			t.Errorf("legacy /%s differs from /release/%s", rel, rel)
		}
	}

	// Unreleased posts and templates must never leak into either /release/ or /.
	for _, forbidden := range []string{"12.0", "release/12.0", "_templates", "release/_templates"} {
		if _, err := os.Stat(filepath.Join(output, forbidden)); !os.IsNotExist(err) {
			t.Errorf("%s should not be published: %v", forbidden, err)
		}
	}
}

func TestWritePagesSiteLinkIndependentOfNotes(t *testing.T) {
	linkSource := filepath.Join(t.TempDir(), "link.sh")
	wantScript := []byte("#!/bin/sh\necho standalone\n")
	if err := os.WriteFile(linkSource, wantScript, 0o755); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "_site")
	err := WritePagesSite(output, PagesSiteOptions{
		Source:         nil, // note generation omitted (e.g. no stable release yet)
		LinkScriptPath: linkSource,
	}, fixtureTime)
	if err != nil {
		t.Fatal(err)
	}

	if root := siteFile(t, output, "index.html"); !strings.Contains(root, "<title>Grid</title>") {
		t.Errorf("reserved root page missing: %s", root)
	}
	gotScript, err := os.ReadFile(filepath.Join(output, "link"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotScript, wantScript) {
		t.Errorf("/link bytes = %q, want %q", gotScript, wantScript)
	}
	for _, absent := range []string{"release", "index.json", "_shared", "welcome"} {
		if _, err := os.Stat(filepath.Join(output, absent)); !os.IsNotExist(err) {
			t.Errorf("%s should be absent when notes are skipped: %v", absent, err)
		}
	}
}

func TestWritePagesSiteOmitsLinkWhenUnstaged(t *testing.T) {
	output := filepath.Join(t.TempDir(), "_site")
	err := WritePagesSite(output, PagesSiteOptions{
		Source:   fixturePosts(),
		PostSite: PostSiteOptions{Released: "10.1.0"},
	}, fixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(output, "link")); !os.IsNotExist(err) {
		t.Errorf("/link should be absent when LinkScriptPath is empty: %v", err)
	}
	if _, err := os.Stat(filepath.Join(output, "release", "index.json")); err != nil {
		t.Errorf("/release/index.json missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(output, "index.json")); err != nil {
		t.Errorf("legacy /index.json missing: %v", err)
	}
}

func TestWritePagesSiteRejectsInvalidLinkScript(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.sh")
	html := filepath.Join(dir, "html.sh")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(html, []byte("<html>not a script</html>\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"missing", filepath.Join(dir, "missing.sh"), "stat link script"},
		{"directory", dir, "must be a regular file"},
		{"empty", empty, "must not be empty"},
		{"non-sh", html, "must start with #!/bin/sh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "_site")
			err := WritePagesSite(out, PagesSiteOptions{LinkScriptPath: tc.path}, fixtureTime)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
				t.Errorf("output directory was created on error: %v", statErr)
			}
		})
	}
}
