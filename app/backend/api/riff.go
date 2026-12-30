package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"grid/internal/config"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/tmux"
	"grid/internal/validate"
)

// riffRepoRootTimeout bounds the ListWindows call used to derive a session's
// repo root.
const riffRepoRootTimeout = 5 * time.Second

// riffSpawnTimeout bounds a full worktree → window → agent spawn (used by
// plans_chart.go).
const riffSpawnTimeout = 90 * time.Second

// deriveRepoRoot resolves the git repo root for a target session by inspecting
// a window's active-pane cwd.
func deriveRepoRoot(ctx context.Context, ops TmuxOps, server, session, windowID string) (string, string, error) {
	windows, err := ops.ListWindows(ctx, session, server)
	if err != nil {
		return "", "", err
	}
	if len(windows) == 0 {
		return "", "", nil
	}

	win := windows[0]
	matched := false
	if windowID != "" {
		for _, w := range windows {
			if w.WindowID == windowID {
				win = w
				matched = true
				break
			}
		}
	}
	if !matched {
		for _, w := range windows {
			if w.IsActiveWindow {
				win = w
				break
			}
		}
	}

	cwd := windowCwd(win)
	if cwd == "" {
		return "", "", nil
	}
	return config.FindGitRoot(cwd), cwd, nil
}

// windowCwd picks a window's working directory: the active pane's cwd, else
// the first pane's, else the window's worktree path.
func windowCwd(win tmux.WindowInfo) string {
	cwd := win.WorktreePath
	if len(win.Panes) > 0 {
		if first := win.Panes[0].Cwd; first != "" {
			cwd = first
		}
		for _, p := range win.Panes {
			if p.IsActive {
				if p.Cwd != "" {
					cwd = p.Cwd
				}
				break
			}
		}
	}
	return cwd
}

// checkPresetMembership validates a non-empty preset name against gig's list
// run in dir. It returns an HTTP status and message on rejection (400 for an
// unknown name), or (0, "") when the name is acceptable or gig cannot list.
func (s *Server) checkPresetMembership(ctx context.Context, name, dir string) (int, string) {
	if err := riff.CheckPickedPreset(ctx, name, dir); err != nil {
		return http.StatusBadRequest, err.Error()
	}
	return 0, ""
}

// loadRiffPresets is the preset-source seam for the presets endpoint
// (production: the settings-backed merged view) — tests inject a fixed table
// without touching the config root.
var loadRiffPresets = settings.LoadRiffPresets

// handleRiffPresets lists the riff presets offered for a session's repo.
//
//	GET /api/riff/presets?server=<name>&session=<name>
func (s *Server) handleRiffPresets(w http.ResponseWriter, r *http.Request) {
	server := serverFromRequest(r)
	session := r.URL.Query().Get("session")
	if errMsg := validate.ValidateName(session, "Session name"); errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), riffRepoRootTimeout)
	repoRoot, cwd, err := deriveRepoRoot(ctx, s.tmux, server, session, "")
	cancel()
	if err != nil {
		writeError(w, http.StatusBadRequest, riffSessionReadErrorMsg(session, err))
		return
	}
	if repoRoot == "" {
		writeError(w, http.StatusBadRequest, riffNonRepoMsg(session, cwd, "no riff presets available."))
		return
	}

	merged := loadRiffPresets()
	presets := make([]riffPresetSummary, 0, len(merged))
	for _, p := range merged {
		presets = append(presets, riffPresetSummary{
			Name:      p.Name,
			Layout:    "",
			PaneCount: 1,
		})
	}
	roles := riff.ListRoles(r.Context(), repoRoot)
	resp := map[string]any{"riff_presets": presets, "roles": roles}
	s.addAgentPresetFields(r.Context(), resp, server, session, repoRoot)
	writeJSON(w, http.StatusOK, resp)
}

// addAgentPresetFields adds gig's preset list and inherited pick to the
// response. Option read failures degrade to "unset".
func (s *Server) addAgentPresetFields(ctx context.Context, resp map[string]any, server, session, repoRoot string) {
	if presets, err := riff.ListPresets(ctx, repoRoot); err == nil {
		resp["agent_presets"] = presets
	}
	sessionOpt, _ := s.tmux.GetSessionAgentPreset(ctx, server, session)
	serverOpt, _ := s.tmux.GetServerAgentPreset(ctx, server)
	if name, from := riff.PickAgentPreset("", sessionOpt, serverOpt); name != "" {
		resp["agent_preset_inherited"] = map[string]string{"name": name, "from": from}
	}
}

type riffPresetSummary struct {
	Name      string `json:"name"`
	Layout    string `json:"layout"`
	PaneCount int    `json:"paneCount"`
}

func riffNonRepoMsg(session, cwd, suffix string) string {
	if cwd == "" {
		return fmt.Sprintf("Session %q has no active pane to derive a working directory from — %s", session, suffix)
	}
	return fmt.Sprintf("The session's working directory %q is not inside a git repository — %s", cwd, suffix)
}

func riffSessionReadErrorMsg(session string, err error) string {
	return fmt.Sprintf("Could not read session %q (does it exist?): %v", session, err)
}

// riffStatusForError maps an engine error to an HTTP status (used by plans_chart.go).
func riffStatusForError(err error) int {
	var ece *riff.ExitCodeError
	if errors.As(err, &ece) && ece.Code == riff.ExitValidation {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}
