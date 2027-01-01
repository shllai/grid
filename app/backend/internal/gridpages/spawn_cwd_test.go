package gridpages

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"grid/internal/gridv2"
)

func TestResolveSpawnCwd_PrecedenceAndValidation(t *testing.T) {
	base := t.TempDir()
	reqDir := filepath.Join(base, "requested")
	srcDir := filepath.Join(base, "source")
	wsDir := filepath.Join(base, "workspace")
	homeDir := filepath.Join(base, "home")
	homeSubDir := filepath.Join(homeDir, "sub")
	for _, d := range []string{reqDir, srcDir, wsDir, homeDir, homeSubDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	deletedDir := filepath.Join(base, "deleted")
	if err := os.MkdirAll(deletedDir, 0o755); err != nil {
		t.Fatalf("MkdirAll deleted: %v", err)
	}
	if err := os.Remove(deletedDir); err != nil {
		t.Fatalf("Remove deleted: %v", err)
	}

	regFile := filepath.Join(base, "not-a-dir.txt")
	if err := os.WriteFile(regFile, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	validHome := func() (string, error) { return homeDir, nil }
	missingHome := func() (string, error) { return deletedDir, nil }
	fileHome := func() (string, error) { return regFile, nil }
	errHome := func() (string, error) { return "", errors.New("no home") }

	tests := []struct {
		name         string
		requested    string
		source       string
		workspace    string
		homeFn       func() (string, error)
		want         string
		wantErr      bool
	}{
		{
			name:      "step 1: explicit requested wins over all",
			requested: reqDir,
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      reqDir,
		},
		{
			name:      "step 1: explicit root path preserved",
			requested: "/",
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      "/",
		},
		{
			name:      "step 1: tilde subdir expanded",
			requested: "~/sub",
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      homeSubDir,
		},
		{
			name:      "step 1 deleted falls through to step 2 source",
			requested: deletedDir,
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      srcDir,
		},
		{
			name:      "step 1 regular file falls through to step 2 source",
			requested: regFile,
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      srcDir,
		},
		{
			name:      "step 1 relative path falls through to step 2 source",
			requested: "relative/path",
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      srcDir,
		},
		{
			name:      "step 2: source wins over workspace and home",
			requested: "",
			source:    srcDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      srcDir,
		},
		{
			name:      "step 2 deleted falls through to step 3 workspace",
			requested: "",
			source:    deletedDir,
			workspace: wsDir,
			homeFn:    validHome,
			want:      wsDir,
		},
		{
			name:      "step 2 regular file falls through to step 3 workspace",
			requested: "",
			source:    regFile,
			workspace: wsDir,
			homeFn:    validHome,
			want:      wsDir,
		},
		{
			name:      "step 3: workspace default_cwd wins over home",
			requested: "",
			source:    "",
			workspace: wsDir,
			homeFn:    validHome,
			want:      wsDir,
		},
		{
			name:      "step 3: workspace tilde subdir expanded",
			requested: "",
			source:    "",
			workspace: "~/sub",
			homeFn:    validHome,
			want:      homeSubDir,
		},
		{
			name:      "step 3 deleted falls through to step 4 home",
			requested: "",
			source:    "",
			workspace: deletedDir,
			homeFn:    validHome,
			want:      homeDir,
		},
		{
			name:      "step 3 regular file falls through to step 4 home",
			requested: "",
			source:    "",
			workspace: regFile,
			homeFn:    validHome,
			want:      homeDir,
		},
		{
			name:      "step 4: fresh install falls back to home",
			requested: "",
			source:    "",
			workspace: "",
			homeFn:    validHome,
			want:      homeDir,
		},
		{
			name:      "all invalid with missing home fails closed",
			requested: deletedDir,
			source:    regFile,
			workspace: deletedDir,
			homeFn:    missingHome,
			wantErr:   true,
		},
		{
			name:      "all empty with regular-file home fails closed",
			requested: "",
			source:    "",
			workspace: "",
			homeFn:    fileHome,
			wantErr:   true,
		},
		{
			name:      "all empty with home error fails closed",
			requested: "",
			source:    "",
			workspace: "",
			homeFn:    errHome,
			wantErr:   true,
		},
		{
			name:      "tilde with home error does not match relative path and fails closed",
			requested: "~",
			source:    "",
			workspace: "",
			homeFn:    errHome,
			wantErr:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var sp *gridv2.TerminalSpawnSpec
			if tc.requested != "" {
				sp = &gridv2.TerminalSpawnSpec{Cwd: tc.requested}
			}
			_, cwdPtr, _, err := buildSpawnParams(sp, tc.source, tc.workspace, tc.homeFn)
			if tc.wantErr {
				if !errors.Is(err, ErrValidation) {
					t.Fatalf("expected ErrValidation, got cwd=%v err=%v", cwdPtr, err)
				}
				if cwdPtr != nil {
					t.Fatalf("expected nil cwdPtr on error, got %q", *cwdPtr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cwdPtr == nil {
				t.Fatal("expected non-nil cwdPtr")
			}
			if *cwdPtr != tc.want {
				t.Fatalf("cwd = %q, want %q", *cwdPtr, tc.want)
			}
		})
	}
}

func TestSourceTabIDForCreateTab(t *testing.T) {
	doc := gridv2.WorkspaceDoc{
		SelectedPageID: "pg_aaaaaaaaaaaa",
		Pages: map[string]gridv2.Page{
			"pg_aaaaaaaaaaaa": {
				ID:            "pg_aaaaaaaaaaaa",
				FocusedPaneID: "pane_right",
				FocusedTabID:  "tab_bbbbbbbbbbbb",
				Layout: &gridv2.LayoutNode{
					Type: gridv2.LayoutSplit,
					Dir:  gridv2.SplitHorizontal,
					Children: []*gridv2.LayoutNode{
						{
							Type:        gridv2.LayoutPane,
							ID:          "pane_left",
							ActiveTabID: "tab_aaaaaaaaaaaa",
							TabIDs:      []string{"tab_aaaaaaaaaaaa"},
						},
						{
							Type:        gridv2.LayoutPane,
							ID:          "pane_right",
							ActiveTabID: "tab_bbbbbbbbbbbb",
							TabIDs:      []string{"tab_bbbbbbbbbbbb"},
						},
					},
				},
			},
		},
	}

	if got := sourceTabIDForCreateTab(doc, gridv2.TabPlacement{Mode: gridv2.PlacementSolo}); got != "" {
		t.Fatalf("PlacementSolo source = %q, want empty", got)
	}
	if got := sourceTabIDForCreateTab(doc, gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: "tab_aaaaaaaaaaaa"}); got != "tab_aaaaaaaaaaaa" {
		t.Fatalf("PlacementTabPane source = %q, want tab_aaaaaaaaaaaa", got)
	}
	if got := sourceTabIDForCreateTab(doc, gridv2.TabPlacement{Mode: gridv2.PlacementFocused, PageID: "pg_aaaaaaaaaaaa"}); got != "tab_bbbbbbbbbbbb" {
		t.Fatalf("PlacementFocused explicit page source = %q, want tab_bbbbbbbbbbbb", got)
	}
	if got := sourceTabIDForCreateTab(doc, gridv2.TabPlacement{Mode: gridv2.PlacementFocused}); got != "tab_bbbbbbbbbbbb" {
		t.Fatalf("PlacementFocused selected page source = %q, want tab_bbbbbbbbbbbb", got)
	}
	if got := sourceTabIDForCreateTab(doc, gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: "pg_aaaaaaaaaaaa"}); got != "tab_aaaaaaaaaaaa" {
		t.Fatalf("PlacementTopLeft source = %q, want tab_aaaaaaaaaaaa", got)
	}
}
