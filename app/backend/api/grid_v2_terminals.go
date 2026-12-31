package api

import (
	"net/http"

	"grid/internal/gridpages"
)

// GET /api/grid/terminals
func (h *GridV2Handler) handleListTerminals(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	terms, err := sv.ListReconciledTerminals(r.Context())
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, map[string]any{
		"terminals": terms,
	})
}

// POST /api/grid/terminals/capture
func (h *GridV2Handler) handleCaptureTerminal(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridpages.CaptureTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.CaptureTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/terminals/send
func (h *GridV2Handler) handleSendTerminal(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridpages.SendTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.SendTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/terminals/await
func (h *GridV2Handler) handleAwaitTerminal(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridpages.AwaitTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.AwaitTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/terminals/kill
func (h *GridV2Handler) handleKillTerminal(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}
	var req gridpages.KillTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := sv.KillTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}
