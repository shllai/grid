package codebridge

import (
	"os"
	"path/filepath"
	"testing"

	"grid/build"
)

func TestOlderThan(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"3.18.1", "3.19.0", true},
		{"3.19.0", "3.18.1", false},
		{"3.19.0", "3.19.0", false},  // equal is not older
		{"3.9.0", "3.19.0", true},    // numeric, not lexicographic
		{"0.0.0-dev", "0.0.1", true}, // non-numeric tail degrades to digits
		{"3.19.0-dev", "3.19.0", false},
		{"0.0.0-dev", "0.0.0-dev", false},
		{"3.19", "3.19.0", false}, // missing component counts as 0
		{"3.19", "3.19.1", true},
		{"v3.18.0", "3.19.0", true}, // leading v ignored
		{"4.0.0", "3.19.0", false},
	}
	for _, c := range cases {
		if got := OlderThan(c.a, c.b); got != c.want {
			t.Errorf("OlderThan(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// TestEmbeddedMatchesEmbedDir: Embedded() reports ok=false exactly when the
// embedded codebridge dir holds no VSIX (dev build), and a consistent
// payload/version when it does (release build) — absence is a state, never an
// error.
func TestEmbeddedMatchesEmbedDir(t *testing.T) {
	entries, err := build.CodeBridge.ReadDir("codebridge")
	if err != nil {
		t.Fatalf("read embedded codebridge dir: %v", err)
	}
	hasVsix := false
	for _, e := range entries {
		if e.Name() == "grid-code-bridge.vsix" {
			hasVsix = true
		}
	}
	vsix, version, ok := Embedded()
	if ok != hasVsix {
		t.Errorf("Embedded() ok = %v, want %v (embed dir has VSIX: %v)", ok, hasVsix, hasVsix)
	}
	if HasAssets() != hasVsix {
		t.Errorf("HasAssets() = %v, want %v", HasAssets(), hasVsix)
	}
	if ok && (len(vsix) == 0 || version == "") {
		t.Errorf("Embedded() ok with empty payload/version (%d bytes, %q)", len(vsix), version)
	}
}

func TestEmbeddedSiblingArchiveLookup(t *testing.T) {
	origExe := executablePathFn
	t.Cleanup(func() { executablePathFn = origExe })

	t.Run("flat archive sibling <exe-dir>/code-bridge", func(t *testing.T) {
		root := t.TempDir()
		exe := filepath.Join(root, "gridd")
		if err := os.WriteFile(exe, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		cbDir := filepath.Join(root, "code-bridge")
		if err := os.MkdirAll(cbDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cbDir, vsixFilename), []byte("vsix-archive"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cbDir, versionFilename), []byte("1.2.3\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		executablePathFn = func() (string, error) { return exe, nil }
		if !HasAssets() {
			t.Fatal("HasAssets() = false, want true")
		}
		data, ver, ok := Embedded()
		if !ok || ver != "1.2.3" || string(data) != "vsix-archive" {
			t.Fatalf("Embedded() = (%q, %q, %v), want (vsix-archive, 1.2.3, true)", data, ver, ok)
		}
	})

	t.Run("FHS sibling <exe-dir>/../share/grid/code-bridge via symlink", func(t *testing.T) {
		root := t.TempDir()
		binDir := filepath.Join(root, "libexec", "bin")
		shareDir := filepath.Join(root, "libexec", "share", "grid", "code-bridge")
		symDir := filepath.Join(root, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(symDir, 0o755); err != nil {
			t.Fatal(err)
		}
		realExe := filepath.Join(binDir, "gridd")
		if err := os.WriteFile(realExe, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		symExe := filepath.Join(symDir, "gridd")
		if err := os.Symlink(realExe, symExe); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, vsixFilename), []byte("vsix-fhs"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, versionFilename), []byte("2.0.0"), 0o644); err != nil {
			t.Fatal(err)
		}

		executablePathFn = func() (string, error) { return symExe, nil }
		if !HasAssets() {
			t.Fatal("HasAssets() = false, want true")
		}
		data, ver, ok := Embedded()
		if !ok || ver != "2.0.0" || string(data) != "vsix-fhs" {
			t.Fatalf("Embedded() = (%q, %q, %v), want (vsix-fhs, 2.0.0, true)", data, ver, ok)
		}
	})

	t.Run("ignores zero-byte sibling VSIX", func(t *testing.T) {
		root := t.TempDir()
		exe := filepath.Join(root, "gridd")
		cbDir := filepath.Join(root, "code-bridge")
		if err := os.MkdirAll(cbDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cbDir, vsixFilename), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cbDir, versionFilename), []byte("1.2.3"), 0o644); err != nil {
			t.Fatal(err)
		}

		executablePathFn = func() (string, error) { return exe, nil }
		_, _, ok := Embedded()
		if HasAssets() != ok {
			t.Errorf("HasAssets() = %v, want %v (matching Embedded())", HasAssets(), ok)
		}
	})

	t.Run("degrades to ok=false when sibling absent and no embedded VSIX", func(t *testing.T) {
		root := t.TempDir()
		exe := filepath.Join(root, "gridd")
		executablePathFn = func() (string, error) { return exe, nil }
		entries, err := build.CodeBridge.ReadDir("codebridge")
		if err != nil {
			t.Fatal(err)
		}
		hasEmbedded := false
		for _, e := range entries {
			if e.Name() == vsixFilename {
				hasEmbedded = true
			}
		}
		_, _, ok := Embedded()
		if ok != hasEmbedded || HasAssets() != hasEmbedded {
			t.Errorf("Embedded/HasAssets = %v/%v, want %v", ok, HasAssets(), hasEmbedded)
		}
	})
}
