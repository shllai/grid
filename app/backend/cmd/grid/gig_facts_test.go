package main

import (
	"context"
	"strings"
	"testing"

	"grid/internal/gigfacts"
	"grid/internal/gigfacts/gigfactstest"
	"grid/internal/gigsettings"
	"grid/internal/inject"
	"grid/internal/proctree"
	"grid/internal/promptscan"
	"grid/internal/testutil"
)

// TestFactsAvailabilityThroughTheLoader: startup with no gig and no seed must
// leave the engines in the no-facts state (the OpenCode layout finds no
// composer), while a successfully loaded OpenCode-only set — one CLI, zero
// glyphs — still enables the layout parsers.
func TestFactsAvailabilityThroughTheLoader(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	// A fresh store per invocation: the package-global store survives across
	// -count runs, and a leftover OpenCode load from a previous run would be
	// re-applied by the failed startup below. Restore the daemon's store and
	// the fixture engine facts when done.
	origStore := gigFactsStore
	gigFactsStore = gigfacts.NewStore()
	t.Cleanup(func() {
		gigFactsStore = origStore
		facts, err := gigfacts.Parse(gigfactstest.ClisFullT(t))
		if err != nil {
			t.Fatal(err)
		}
		applyGigFacts(facts)
	})
	openCode := "┃\n┃ draft\n┃\n┃ Build · Model\n╹▀▀"

	// No gig and no seed: the daemon startup path holds the zero facts value
	// and must not mark facts available.
	t.Setenv("PATH", "")
	startGigFacts(context.Background())
	if got := promptscan.ScanComposerAtCursor(openCode, 0, 1); got.Found {
		t.Fatalf("startup with no gig and no seed found a composer: %+v", got)
	}
	if got := inject.CountOccurrences("[Pastedtext#1+2lines]", "zz", true, false); got != 0 {
		t.Errorf("chip counted with no facts: %d", got)
	}

	// A loaded OpenCode-only set (no composer glyph) runs the layout parsers.
	testutil.GigOnPath(t, testutil.GigStub{CLIsFull: testutil.GigResult([]map[string]any{{
		"name": "opencode", "installed": true,
		"process": map[string]any{"binary": "opencode"},
	}})})
	startGigFacts(context.Background())
	if got := promptscan.ScanComposerAtCursor(openCode, 0, 1); !got.Found || got.Text != "draft" {
		t.Fatalf("OpenCode-only facts did not parse the layout: %+v", got)
	}
	if got := promptscan.ScanComposerAtCursor("❯ typed\n", 0, 0); got.Found {
		t.Fatalf("glyph composer found with glyphless facts: %+v", got)
	}
}

func TestLoadGigFactsAppliesToEngines(t *testing.T) {
	// Clear the sets first so this proves the apply, not the TestMain install.
	proctree.SetAgentCommNames(map[string]bool{})
	promptscan.SetComposerGlyphs(nil)
	inject.SetScreenPatterns(nil, nil, nil, nil)
	t.Cleanup(func() {
		facts, err := gigfacts.Parse(gigfactstest.ClisFullT(t))
		if err != nil {
			t.Fatal(err)
		}
		applyGigFacts(facts)
	})

	if err := loadGigFacts(context.Background(), "test"); err != nil {
		t.Fatalf("loadGigFacts: %v", err)
	}
	if !proctree.IsAgentName("claude-code") {
		t.Error("process names were not applied")
	}
	if !promptscan.ScanComposerAtCursor("❯ typed\n", 0, 0).Found {
		t.Error("composer glyphs were not applied")
	}
	if got := inject.CountOccurrences("[Pastedtext#1+2lines]", "x", true, false); got == 0 {
		t.Error("paste-chip patterns were not applied")
	}
}

// stubNoGig makes every facts load report a missing gig.
func stubNoGig(t *testing.T) {
	t.Helper()
	orig := gigFactsLoadFn
	gigFactsLoadFn = func(context.Context) (gigfacts.Facts, error) {
		return gigfacts.Facts{}, gigsettings.ErrNotInstalled
	}
	t.Cleanup(func() { gigFactsLoadFn = orig })
}

func TestFactsDependentVerbStopsWithoutGig(t *testing.T) {
	stubNoGig(t)
	err := loadGigFacts(t.Context(), "grid operator fleet")
	if err == nil {
		t.Fatal("loadGigFacts succeeded with no gig")
	}
	const want = "gig is required for grid operator fleet: install it with shll install gig (https://shll.ai/install)"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want the install hint %q", err, want)
	}
	if got := exitCode(err); got == 0 {
		t.Errorf("exit code = %d, want non-zero", got)
	}
}
