package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"grid/internal/apphome"
	"grid/internal/config"
	"grid/internal/gitinfo"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/riff"
	"grid/internal/validate"
)

// operatorStartMainRootFn collapses a pane/tab cwd to its main-worktree root
// ("" when not inside a repository — the cwd is then used verbatim).
var operatorStartMainRootFn = gitinfo.MainWorktreeRoot

// operatorStartResolveAgentFn resolves the orchestrator launcher via gig.
var operatorStartResolveAgentFn = riff.ResolveAgentOr

// operatorStartSpawnFn is the spawn/bind seam for POST /api/operator/start so
// handler tests can stub terminal creation without a live gmuxd.
var operatorStartSpawnFn = defaultOperatorStartSpawn

type operatorStartBody struct {
	Window string `json:"window"`
	TabID  string `json:"tab_id"`
	Dir    string `json:"dir"`
}

func parseOperatorStartBody(w http.ResponseWriter, r *http.Request) (operatorStartBody, bool) {
	var body operatorStartBody
	if r.Body == nil {
		return body, true
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return body, true
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return body, false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body: unexpected data after the JSON value")
		return body, false
	}
	body.TabID = strings.TrimSpace(body.TabID)
	body.Window = strings.TrimSpace(body.Window)
	if body.TabID != "" {
		if err := gridv2.ValidateTabID(body.TabID); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return body, false
		}
	}
	if body.Window != "" && gridv2.ValidateTabID(body.Window) != nil {
		if errMsg := validate.ValidateWindowID(body.Window, "Window ID"); errMsg != "" {
			writeError(w, http.StatusBadRequest, errMsg)
			return body, false
		}
	}
	if body.Dir != "" {
		resolved, errMsg := resolveWorkingDir(body.Dir)
		if errMsg != "" {
			writeError(w, http.StatusBadRequest, errMsg)
			return body, false
		}
		if !validOperatorStartDir(resolved) {
			writeError(w, http.StatusBadRequest, "Working directory does not exist or is not a directory")
			return body, false
		}
		body.Dir = resolved
	}
	return body, true
}

func validOperatorStartDir(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

func resolveOperatorStartDir(ctx context.Context, body operatorStartBody, rec gridv2.ReconciledWorkspace) (string, string, error) {
	if body.Dir != "" {
		return body.Dir, "explicit", nil
	}
	if body.Window != "" && gridv2.ValidateTabID(body.Window) == nil {
		if rt, ok := rec.Tabs[body.Window]; ok && rt.Terminal != nil && rt.Terminal.Cwd != "" {
			dir := rt.Terminal.Cwd
			if root := operatorStartMainRootFn(ctx, dir); root != "" {
				dir = root
			}
			if validOperatorStartDir(dir) {
				return dir, "tab", nil
			}
		}
	}
	if rec.Workspace != nil {
		if root := strings.TrimSpace(rec.Workspace.OperatorRoot); root != "" && validOperatorStartDir(root) {
			return root, "workspace", nil
		}
		if cwd := strings.TrimSpace(rec.Workspace.DefaultCwd); cwd != "" && validOperatorStartDir(cwd) {
			return cwd, "workspace", nil
		}
	}
	stateDir, err := apphome.StateDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(stateDir, "operator", "chat")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	return dir, "state", nil
}

func defaultOperatorStartSpawn(ctx context.Context, sv *gridpages.Service, dir string, ws *gridv2.WorkspaceDoc) (gridpages.OperatorTabResult, error) {
	var argv []string
	root := config.FindGitRoot(dir)
	if root == "" {
		root = dir
	}
	preset := ""
	if ws != nil {
		preset = ws.AgentPreset
	}
	if agent, err := operatorStartResolveAgentFn(ctx, root, riff.RoleOrchestrator, riff.DefaultRole, preset); err == nil && strings.TrimSpace(agent.Launcher) != "" {
		argv = []string{"/bin/sh", "-c", riff.SkillPaneCommand(agent.Launcher, riff.StartPromptNone, "")}
	}
	focus := true
	return sv.SpawnOperatorTab(ctx, gridpages.OperatorTabSpec{
		Title: "Host Operator",
		Cwd:   dir,
		Argv:  argv,
		Focus: &focus,
	})
}

// handleOperatorStart serves POST /api/operator/start — resolves or spawns a
// visible Grid Pages terminal Tab on the host Workspace and binds it as
// host_operator_tab_id (retiring the hidden rk-daemon/_rk-operator tmux singleton).
//
// POST /api/operator/start -> 202 {"tab_id","page_id","host_id",...} | 400 | 409 {code:operator_exists,tab_id,host_id} | 500/503
func (s *Server) handleOperatorStart(w http.ResponseWriter, r *http.Request) {
	body, ok := parseOperatorStartBody(w, r)
	if !ok {
		return
	}

	sv := s.requireGridService(w)
	if sv == nil {
		return
	}

	rec, err := sv.ReconcileWorkspace(r.Context())
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	if rec.Workspace == nil {
		writeError(w, http.StatusInternalServerError, "workspace unavailable")
		return
	}

	if rec.Workspace.HostOperatorTabID != "" {
		writeHostOperatorExists(w, rec.Workspace.HostID, rec.Workspace.HostOperatorTabID)
		return
	}

	var tabID, pageID, canonicalURL, dir, dirRung string
	hostID := rec.Workspace.HostID

	if body.TabID != "" {
		tab, exists := rec.Workspace.Tabs[body.TabID]
		if !exists {
			retired, _ := sv.Store().IsIDRetired(r.Context(), gridv2.PublicIDTab, body.TabID)
			writeGridV2Error(w, &gridpages.NotFoundError{Kind: gridv2.PublicIDTab, ID: body.TabID, Retired: retired})
			return
		}
		if tab.Kind != gridv2.TabTerminal {
			writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
				Code:  gridv2.ErrCodeInvalidRequest,
				Error: "host operator tab must be kind terminal",
				TabID: body.TabID,
			})
			return
		}
		tabID = tab.ID
		pageID = tab.PageID
		canonicalURL = tab.CanonicalURL
	} else {
		var derr error
		dir, dirRung, derr = resolveOperatorStartDir(r.Context(), body, rec)
		if derr != nil {
			writeError(w, http.StatusInternalServerError, derr.Error())
			return
		}
		spawned, serr := operatorStartSpawnFn(r.Context(), sv, dir, rec.Workspace)
		if serr != nil {
			writeGridV2Error(w, serr)
			return
		}
		tabID = spawned.TabID
		pageID = spawned.PageID
		canonicalURL = spawned.CanonicalURL
		if spawned.HostID != "" {
			hostID = spawned.HostID
		}
	}

	// Bind as host_operator_tab_id with bounded CAS retry.
	var bound bool
	for range 5 {
		ws, rerr := sv.Store().ReadWorkspace(r.Context())
		if rerr != nil {
			writeGridV2Error(w, rerr)
			return
		}
		if ws.HostOperatorTabID != "" {
			if body.TabID == "" && tabID != "" {
				// Another caller bound a Host Operator while we spawned; close our orphan tab best-effort.
				_, _ = sv.CloseTab(context.Background(), tabID, gridv2.CloseTabReq{
					ExpectedRev:       ws.Rev,
					ConfirmActiveWork: true,
				})
			}
			writeHostOperatorExists(w, ws.HostID, ws.HostOperatorTabID)
			return
		}
		empty := ""
		_, serr := sv.SetHostOperator(r.Context(), gridv2.SetHostOperatorReq{
			ExpectedRev:           ws.Rev,
			OperatorTabID:         tabID,
			ExpectedOperatorTabID: &empty,
		})
		if serr == nil {
			bound = true
			break
		}
		if !errors.Is(serr, gridpages.ErrRevConflict) {
			writeGridV2Error(w, serr)
			return
		}
	}
	if !bound {
		writeError(w, http.StatusConflict, "workspace revision conflict assigning host operator")
		return
	}

	s.initSSEHub()
	s.wakeAllSSE()
	s.notifyHostWake()

	resp := map[string]any{
		"tab_id":   tabID,
		"page_id":  pageID,
		"host_id":  hostID,
		"windowId": tabID,
		"server":   hostID,
		"created":  body.TabID == "",
	}
	if canonicalURL != "" {
		resp["canonical_url"] = canonicalURL
	}
	if dir != "" {
		resp["dir"] = dir
		resp["dir_rung"] = dirRung
	}
	writeJSON(w, http.StatusAccepted, resp)
}

func writeHostOperatorExists(w http.ResponseWriter, hostID, tabID string) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error":    "operator already present",
		"code":     "operator_exists",
		"tab_id":   tabID,
		"host_id":  hostID,
		"windowId": tabID,
		"server":   hostID,
	})
}
