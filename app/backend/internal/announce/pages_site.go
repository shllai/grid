package announce

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// ReleaseBasePath is the canonical subdirectory for What's New on Grid Pages.
	ReleaseBasePath = "release"
	// LinkScriptOutputName is the extensionless static file served at /link.
	LinkScriptOutputName = "link"
)

//go:embed root.html
var gridPagesRootHTML []byte

// PagesSiteOptions configures a Grid Pages build:
//   - /                          reserved Grid root page (index.html)
//   - /release/                  canonical archive, feed, _shared/, and posts (when Source != nil)
//   - /index.json, /_shared/, /<post-id>/  legacy client mirrors (when Source != nil)
//   - /link                      exact static bytes of LinkScriptPath (when non-empty)
type PagesSiteOptions struct {
	// Source holds the docs/whats-new tree. When nil, note generation is skipped
	// completely while / and optional /link are still emitted.
	Source fs.FS
	// PostSite configures which posts are published when Source != nil.
	PostSite PostSiteOptions
	// LinkScriptPath, when non-empty, stages exact raw bytes of this POSIX sh
	// script at /link independently of note generation.
	LinkScriptPath string
}

// WritePagesSite builds the complete Grid Pages root atomically before
// replacing the empty destination directory.
func WritePagesSite(destination string, options PagesSiteOptions, generatedAt time.Time) error {
	var (
		released    [3]int
		hasReleased bool
		tree        postTree
		err         error
	)
	if options.Source != nil {
		released, hasReleased, err = releasedVersion(options.PostSite)
		if err != nil {
			return err
		}
		tree, err = readPostTree(options.Source)
		if err != nil {
			return err
		}
	}

	var linkBytes []byte
	if strings.TrimSpace(options.LinkScriptPath) != "" {
		linkBytes, err = readLinkScriptBytes(options.LinkScriptPath)
		if err != nil {
			return err
		}
	}

	info, err := os.Lstat(destination)
	if err == nil && !info.IsDir() {
		return fmt.Errorf("output path %s must be a directory", destination)
	}
	exists := err == nil
	if !exists && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	destination = filepath.Clean(destination)
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".grid-pages-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	// 1. Reserve / for Grid.
	if err := os.WriteFile(filepath.Join(stage, postPage), gridPagesRootHTML, 0o644); err != nil {
		return err
	}

	// 2. Build /release/ and mirror legacy feed, shared assets, and posts at /.
	if options.Source != nil {
		releaseDir := filepath.Join(stage, ReleaseBasePath)
		if err := os.MkdirAll(releaseDir, 0o755); err != nil {
			return err
		}
		if err := buildPostSite(tree, options.Source, releaseDir, options.PostSite.Upcoming, released, hasReleased, generatedAt); err != nil {
			return err
		}
		if err := mirrorLegacyReleaseURLs(releaseDir, stage); err != nil {
			return err
		}
	}

	// 3. Stage exact static bytes at /link independently of note generation.
	if len(linkBytes) > 0 {
		if err := os.WriteFile(filepath.Join(stage, LinkScriptOutputName), linkBytes, 0o644); err != nil {
			return err
		}
	}

	if exists {
		if err := os.Remove(destination); err != nil {
			return fmt.Errorf("output directory %s must be empty: %w", destination, err)
		}
	}
	return os.Rename(stage, destination)
}

func readLinkScriptBytes(scriptPath string) ([]byte, error) {
	info, err := os.Stat(scriptPath)
	if err != nil {
		return nil, fmt.Errorf("stat link script %s: %w", scriptPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("link script %s must be a regular file", scriptPath)
	}
	data, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, fmt.Errorf("read link script %s: %w", scriptPath, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("link script %s must not be empty", scriptPath)
	}
	if !bytes.HasPrefix(data, []byte("#!/bin/sh\n")) {
		return nil, fmt.Errorf("link script %s must start with #!/bin/sh", scriptPath)
	}
	return data, nil
}

// mirrorLegacyReleaseURLs copies /release/index.json, /release/_shared/, and
// every published post folder into the site root so previously installed
// clients fetching https://grid.hexokit.com/{index.json,_shared/,<id>/} stay
// readable while / stays reserved for Grid (index.html is never overwritten).
func mirrorLegacyReleaseURLs(releaseDir, siteRoot string) error {
	entries, err := os.ReadDir(releaseDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == postPage {
			// Reserve /index.html for Grid; the archive lives at /release/.
			continue
		}
		if name == ReleaseBasePath || name == LinkScriptOutputName {
			return fmt.Errorf("release entry %q collides with reserved Grid Pages path", name)
		}
		src := filepath.Join(releaseDir, name)
		dst := filepath.Join(siteRoot, name)
		if entry.IsDir() {
			if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
