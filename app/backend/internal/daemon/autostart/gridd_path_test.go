package autostart

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestResolveGriddPath_PrefersStableSibling(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	libexecDir := filepath.Join(dir, "libexec", "grid", "1.0.0")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libexecDir, 0o755); err != nil {
		t.Fatal(err)
	}

	realGridd := filepath.Join(libexecDir, "gridd")
	if err := os.WriteFile(realGridd, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stableGrid := filepath.Join(binDir, "grid")
	stableGridd := filepath.Join(binDir, "gridd")
	if err := os.Symlink(realGridd, stableGridd); err != nil {
		t.Fatal(err)
	}

	pathOther := filepath.Join(t.TempDir(), "gridd")
	if err := os.WriteFile(pathOther, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := resolveGriddPath(
		func() (string, error) { return stableGrid, nil },
		func(string) (string, error) { return pathOther, nil },
		systemdIsExecutable,
	)
	if err != nil {
		t.Fatalf("resolveGriddPath() error = %v", err)
	}
	if got != stableGridd {
		t.Errorf("resolveGriddPath() = %q, want stable sibling %q", got, stableGridd)
	}
}

func TestResolveGriddPath_SkipsNonExecutableSiblingAndFallsBackToPATH(t *testing.T) {
	binDir := t.TempDir()
	stableGrid := filepath.Join(binDir, "grid")
	nonExecSibling := filepath.Join(binDir, "gridd")
	if err := os.WriteFile(nonExecSibling, []byte("not-exec"), 0o644); err != nil {
		t.Fatal(err)
	}

	pathDir := t.TempDir()
	pathGridd := filepath.Join(pathDir, "gridd")
	if err := os.WriteFile(pathGridd, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := resolveGriddPath(
		func() (string, error) { return stableGrid, nil },
		func(name string) (string, error) {
			if name != "gridd" {
				return "", exec.ErrNotFound
			}
			return pathGridd, nil
		},
		systemdIsExecutable,
	)
	if err != nil {
		t.Fatalf("resolveGriddPath() error = %v", err)
	}
	if got != pathGridd {
		t.Errorf("resolveGriddPath() = %q, want PATH fallback %q", got, pathGridd)
	}
}

func TestResolveGriddPath_ErrorsWhenMissingEverywhere(t *testing.T) {
	_, err := resolveGriddPath(
		func() (string, error) { return filepath.Join(t.TempDir(), "grid"), nil },
		func(string) (string, error) { return "", exec.ErrNotFound },
		systemdIsExecutable,
	)
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("err = %v, want exec.ErrNotFound", err)
	}
}
