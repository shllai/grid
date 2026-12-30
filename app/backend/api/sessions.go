package api

import (
	"net/http"

	"grid/internal/validate"
)

func (s *Server) handleSessionsList(w http.ResponseWriter, r *http.Request) {
	result, err := s.sessions.FetchSessions(r.Context(), serverFromRequest(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// resolveWorkingDir validates a user-supplied working directory and expands
// its leading "~" to $HOME. An empty cwd means "unset" and resolves to "" with
// no error. Returns the resolved path, or "" and a 400-ready message.
func resolveWorkingDir(cwd string) (string, string) {
	if cwd == "" {
		return "", ""
	}
	if errMsg := validate.ValidatePath(cwd, "Working directory"); errMsg != "" {
		return "", errMsg
	}
	return validate.ExpandTilde(cwd)
}
