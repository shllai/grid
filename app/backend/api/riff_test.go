package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/testutil"
	"grid/internal/tmux"
)

var testAgentPresets = []riff.GigPreset{
	{Name: "claude", Source: "built-in"},
	{Name: "codex-review", Source: "built-in"},
}

// stubAgentPresets puts a fake gig on PATH whose `preset ls` lists the table
// (or fails when err is set), and returns a reader of the directories gig was
// run in.
func stubAgentPresets(t *testing.T, presets []riff.GigPreset, err error) func() []string {
	t.Helper()
	names := make([]string, 0, len(presets))
	for _, p := range presets {
		names = append(names, p.Name)
	}
	g := testutil.GigStub{PresetLs: testutil.GigPresets(names...)}
	if err != nil {
		g = testutil.GigStub{PresetLsExit: 1}
	}
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	log := testutil.WriteGig(t, dir, g)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		var out []string
		for _, c := range testutil.ReadGigCalls(t, log) {
			if len(c.Argv) >= 2 && c.Argv[0] == "preset" && c.Argv[1] == "ls" {
				out = append(out, c.Cwd)
			}
		}
		return out
	}
}

// gitRepoDir creates a temp dir containing a .git marker so config.FindGitRoot
// treats it as a git repository root.
func gitRepoDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// windowsWithActivePaneCwd builds a one-window, one-active-pane ListWindows
// fixture with the given cwd on both WorktreePath and the active pane.
func windowsWithActivePaneCwd(cwd string) []tmux.WindowInfo {
	return []tmux.WindowInfo{
		{
			Index:          0,
			WindowID:       "@0",
			Name:           "main",
			WorktreePath:   cwd,
			IsActiveWindow: true,
			Panes: []tmux.PaneInfo{
				{PaneID: "%0", PaneIndex: 0, IsActive: true, Cwd: cwd},
			},
		},
	}
}

// --- GET /api/riff/presets ---

func getRiffPresets(t *testing.T, ops *mockTmuxOps, session string) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv(settings.ConfigDirEnv, t.TempDir())
	router := newTestRouter(&mockSessionFetcher{}, ops)
	req := httptest.NewRequest(http.MethodGet, "/api/riff/presets?server=work&session="+session, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func stubLoadRiffPresets(t *testing.T, presets []settings.RiffPreset) {
	t.Helper()
	orig := loadRiffPresets
	loadRiffPresets = func() []settings.RiffPreset { return presets }
	t.Cleanup(func() { loadRiffPresets = orig })
}

func TestRiffPresetsSuccess(t *testing.T) {
	repo := gitRepoDir(t)
	stubLoadRiffPresets(t, append(append([]settings.RiffPreset{}, settings.BuiltinRiffPresets...),
		settings.RiffPreset{Name: "review", Skill: "/code-review high"}))
	ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(repo)}

	rec := getRiffPresets(t, ops, "mysess")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &keys); err != nil {
		t.Fatalf("unmarshal keys: %v", err)
	}
	if _, ok := keys["riff_presets"]; !ok {
		t.Errorf("response keys = %v, want riff_presets", keys)
	}
	if _, ok := keys["presets"]; ok {
		t.Errorf("response carries a legacy presets key: %s", rec.Body.String())
	}
	var got struct {
		Presets []riffPresetSummary `json:"riff_presets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wantNames := []string{"discuss", "incognito", "blank", "review"}
	if len(got.Presets) != len(wantNames) {
		t.Fatalf("presets = %v, want %d", got.Presets, len(wantNames))
	}
	for i, want := range wantNames {
		if got.Presets[i].Name != want {
			t.Errorf("presets[%d].Name = %q, want %q (canonical order, additions last)", i, got.Presets[i].Name, want)
		}
		if got.Presets[i].Layout != "" || got.Presets[i].PaneCount != 1 {
			t.Errorf("presets[%d] = %+v, want layout \"\" and paneCount 1", i, got.Presets[i])
		}
	}
}

func stubGig(t *testing.T, g testutil.GigStub) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	testutil.WriteGig(t, dir, g)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

const gigRoleLsShipped = `{"schema":1,"result":[{"name":"session","source":"shipped"},{"name":"worker","source":"shipped"},{"name":"review","source":"shipped"},{"name":"fast","source":"shipped"}]}`

func TestRiffPresetsRoles(t *testing.T) {
	repo := gitRepoDir(t)
	stubGig(t, testutil.GigStub{RoleLs: gigRoleLsShipped})
	ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(repo)}
	rec := getRiffPresets(t, ops, "mysess")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Roles []string `json:"roles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if want := []string{"session", "worker", "review", "fast"}; !reflect.DeepEqual(got.Roles, want) {
		t.Errorf("roles = %v, want %v", got.Roles, want)
	}
	if strings.Contains(rec.Body.String(), `"tiers"`) {
		t.Errorf("body still carries the retired tiers field: %s", rec.Body.String())
	}
}

func TestRiffPresetsRolesEmptyWithoutGig(t *testing.T) {
	cases := map[string]func(t *testing.T){
		"gig absent": func(t *testing.T) { t.Setenv("PATH", t.TempDir()) },
		"gig fails":  func(t *testing.T) { stubGig(t, testutil.GigStub{RoleLsExit: 1}) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			repo := gitRepoDir(t)
			setup(t)
			ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(repo)}
			rec := getRiffPresets(t, ops, "mysess")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"roles":[]`) {
				t.Errorf("body should carry roles:[]; got %s", rec.Body.String())
			}
		})
	}
}

func TestRiffPresetsBuiltinsOnly(t *testing.T) {
	repo := gitRepoDir(t)
	ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(repo)}
	rec := getRiffPresets(t, ops, "mysess")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Presets []riffPresetSummary `json:"riff_presets"`
		Roles   []string            `json:"roles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wantNames := []string{"discuss", "incognito", "blank"}
	if len(got.Presets) != len(wantNames) {
		t.Fatalf("presets = %v, want the 3 built-ins", got.Presets)
	}
	for i, want := range wantNames {
		if got.Presets[i].Name != want {
			t.Errorf("presets[%d].Name = %q, want %q", i, got.Presets[i].Name, want)
		}
	}
	if got.Roles == nil {
		t.Error("roles should be [] (non-nil), not null, when gig lists none")
	}
}

func TestRiffPresetsNonRepoCwd(t *testing.T) {
	nonRepo := t.TempDir()
	ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(nonRepo)}
	rec := getRiffPresets(t, ops, "mysess")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), nonRepo) {
		t.Errorf("400 body should name the non-repo cwd %q; got %s", nonRepo, rec.Body.String())
	}
}

func TestRiffPresetsAgentPresetFields(t *testing.T) {
	t.Run("includes agent_presets and group inherited pick", func(t *testing.T) {
		repo := gitRepoDir(t)
		dirs := stubAgentPresets(t, testAgentPresets, nil)
		ops := &mockTmuxOps{
			listWindowsResult:  windowsWithActivePaneCwd(repo),
			agentPresetOptions: map[string]string{"session:work/mysess": "codex-review", "server:work": "claude"},
		}
		rec := getRiffPresets(t, ops, "mysess")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
		}
		var got struct {
			Presets   []riff.GigPreset  `json:"agent_presets"`
			Inherited map[string]string `json:"agent_preset_inherited"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Presets) != 2 || got.Presets[1].Name != "codex-review" {
			t.Errorf("agent_presets = %+v, want claude and codex-review", got.Presets)
		}
		if got.Inherited["name"] != "codex-review" || got.Inherited["from"] != "group" {
			t.Errorf("agent_preset_inherited = %+v, want group codex-review", got.Inherited)
		}
		if len(dirs()) != 1 || dirs()[0] != repo {
			t.Errorf("agent_presets read in %v, want %q", dirs(), repo)
		}
	})

	t.Run("falls back to workspace inherited pick", func(t *testing.T) {
		repo := gitRepoDir(t)
		stubAgentPresets(t, testAgentPresets, nil)
		ops := &mockTmuxOps{
			listWindowsResult:  windowsWithActivePaneCwd(repo),
			agentPresetOptions: map[string]string{"server:work": "claude"},
		}
		rec := getRiffPresets(t, ops, "mysess")
		var got struct {
			Inherited map[string]string `json:"agent_preset_inherited"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if got.Inherited["name"] != "claude" || got.Inherited["from"] != "workspace" {
			t.Errorf("agent_preset_inherited = %+v, want workspace claude", got.Inherited)
		}
	})

	t.Run("omits agent_presets when gig cannot list", func(t *testing.T) {
		repo := gitRepoDir(t)
		stubAgentPresets(t, nil, errors.New("gig preset ls failed"))
		ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(repo)}
		rec := getRiffPresets(t, ops, "mysess")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"agent_presets"`) {
			t.Fatalf("status %d body %s, want 200 without agent_presets", rec.Code, rec.Body.String())
		}
	})

	t.Run("omits agent_preset_inherited when neither option is set", func(t *testing.T) {
		repo := gitRepoDir(t)
		stubAgentPresets(t, testAgentPresets, nil)
		ops := &mockTmuxOps{listWindowsResult: windowsWithActivePaneCwd(repo)}
		rec := getRiffPresets(t, ops, "mysess")
		if strings.Contains(rec.Body.String(), `"agent_preset_inherited"`) {
			t.Fatalf("body %s unexpectedly carries agent_preset_inherited", rec.Body.String())
		}
	})
}
