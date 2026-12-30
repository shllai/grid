package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"grid/internal/hop"
)

// HopOps defines the hop CLI seam used by /api/hop/* handlers.
type HopOps interface {
	List(ctx context.Context) (hop.ListResult, error)
	ListWithOptions(ctx context.Context, opts hop.ListOptions) (hop.ListResult, error)
	ScanWithOptions(ctx context.Context, opts hop.ScanOptions) (hop.ScanResult, error)
	Add(ctx context.Context, dir, group string) (hop.ScanResult, error)
	Clone(ctx context.Context, name string) (hop.CloneResult, error)
	CloneURL(ctx context.Context, rawURL, group, overrideName string) (hop.CloneResult, error)
	Remove(ctx context.Context, name string) (hop.ListResult, error)
	FindBinary() (string, error)
}

func (s *Server) hopOps() HopOps {
	if s.hop != nil {
		return s.hop
	}
	return hop.NewClient()
}

// handleHopRepos serves GET /api/hop/repos[?trees=1].
// `missing` and `unconfigured` are normal 200 responses.
func (s *Server) handleHopRepos(w http.ResponseWriter, r *http.Request) {
	treesParam := strings.TrimSpace(r.URL.Query().Get("trees"))
	trees := treesParam == "1" || strings.EqualFold(treesParam, "true")

	var (
		res hop.ListResult
		err error
	)
	if trees {
		res, err = s.hopOps().ListWithOptions(r.Context(), hop.ListOptions{Trees: true})
	} else {
		res, err = s.hopOps().List(r.Context())
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if res.Repos == nil {
		res.Repos = []hop.Repo{}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleHopScan serves POST /api/hop/scan.
// Body: {"dir"?: "~/code", "depth"?: 3, "group"?: "<group>", "dryRun"?: false}
func (s *Server) handleHopScan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dir    string `json:"dir"`
		Depth  int    `json:"depth"`
		Group  string `json:"group"`
		DryRun bool   `json:"dryRun"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Dir) == "" {
		body.Dir = "~/code"
	}
	if body.Depth < 0 || body.Depth > 5 {
		writeError(w, http.StatusBadRequest, "depth must be between 1 and 5")
		return
	}
	body.Group = strings.TrimSpace(body.Group)
	if body.Group != "" {
		if err := hop.ValidateGroupName(body.Group); err != nil {
			writeHopError(w, err)
			return
		}
	}

	res, err := s.hopOps().ScanWithOptions(r.Context(), hop.ScanOptions{
		Dir:    body.Dir,
		Depth:  body.Depth,
		Group:  body.Group,
		DryRun: body.DryRun,
	})
	if err != nil {
		writeHopError(w, err)
		return
	}
	if res.Repos == nil {
		res.Repos = []hop.Repo{}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleHopAdd serves POST /api/hop/add.
// Body: {"dir": "<path>", "group"?: "<group>"}
func (s *Server) handleHopAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dir   string `json:"dir"`
		Group string `json:"group"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Dir) == "" {
		writeError(w, http.StatusBadRequest, "dir is required")
		return
	}

	res, err := s.hopOps().Add(r.Context(), body.Dir, body.Group)
	if err != nil {
		writeHopError(w, err)
		return
	}
	if res.Repos == nil {
		res.Repos = []hop.Repo{}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleHopClone serves POST /api/hop/clone.
// Body: {"name": "<repo-name>"} OR {"url": "<git-url>", "group"?: "<group>", "overrideName"?: "<name>"}
func (s *Server) handleHopClone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string `json:"name"`
		URL          string `json:"url"`
		Group        string `json:"group"`
		OverrideName string `json:"overrideName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	hasName := strings.TrimSpace(body.Name) != ""
	hasURL := strings.TrimSpace(body.URL) != ""
	if hasName && hasURL {
		writeError(w, http.StatusBadRequest, "name and url are mutually exclusive")
		return
	}
	if !hasName && !hasURL {
		writeError(w, http.StatusBadRequest, "name or url is required")
		return
	}

	var (
		res hop.CloneResult
		err error
	)
	if hasURL {
		rawURL := strings.TrimSpace(body.URL)
		group := strings.TrimSpace(body.Group)
		overrideName := strings.TrimSpace(body.OverrideName)
		if err := hop.ValidateCloneURL(rawURL); err != nil {
			writeHopError(w, err)
			return
		}
		if group != "" {
			if err := hop.ValidateGroupName(group); err != nil {
				writeHopError(w, err)
				return
			}
		}
		if overrideName != "" {
			if err := hop.ValidateOverrideName(overrideName); err != nil {
				writeHopError(w, err)
				return
			}
		}
		res, err = s.hopOps().CloneURL(r.Context(), rawURL, group, overrideName)
	} else {
		res, err = s.hopOps().Clone(r.Context(), body.Name)
	}
	if err != nil {
		writeHopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleHopRm serves POST /api/hop/rm.
// Body: {"name": "<repo-name>"}
func (s *Server) handleHopRm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	res, err := s.hopOps().Remove(r.Context(), body.Name)
	if err != nil {
		writeHopError(w, err)
		return
	}
	if res.Repos == nil {
		res.Repos = []hop.Repo{}
	}
	writeJSON(w, http.StatusOK, res)
}

func writeHopError(w http.ResponseWriter, err error) {
	if errors.Is(err, hop.ErrInvalidInput) || errors.Is(err, hop.ErrHopMissing) || errors.Is(err, hop.ErrRepoNotFound) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}
