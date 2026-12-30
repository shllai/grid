package api

import (
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"grid/internal/validate"
)

// decodeWindowID percent-decodes (url.PathUnescape) the {windowId} path param
// and validates it via validate.ValidateWindowID, returning (id, true) on
// success and ("", false) on either failure. The REST handlers reach it via
// parseWindowID; the terminals mux (api/terminals_ws.go) validates its `open`
// op's already-JSON-decoded windowId through the SAME validate.ValidateWindowID
// call, so the two entry points share one validator and cannot drift (the drift
// that caused bug #205). The mux path needs no percent-decode — its windowId
// arrives decoded in a JSON control frame, not a URL path segment.
//
// chi v5's URLParam returns the path param as it appears in the matched route:
// for '@' encoded as '%40', URLParam returns the encoded form, so an explicit
// PathUnescape is required. (RawPath is set by net/http only when the decoded
// path differs from the raw path; this decode does not depend on whether the
// server set RawPath.)
func decodeWindowID(r *http.Request) (string, bool) {
	id, err := url.PathUnescape(chi.URLParam(r, "windowId"))
	if err != nil {
		return "", false
	}
	if validate.ValidateWindowID(id, "Window ID") != "" {
		return "", false
	}
	return id, true
}

// parseWindowID extracts and validates the tmux window ID from the URL.
// Returns (id, true) on success, ("", false) when the {windowId} path parameter
// is missing or malformed (handlers respond 400 in that case). It delegates the
// decode+validate to the shared decodeWindowID helper.
func parseWindowID(r *http.Request) (string, bool) {
	return decodeWindowID(r)
}
