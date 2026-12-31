package api

import (
	"net/http"

	"grid/internal/gridpages"
)

// GET /api/grid/terminals
func (h *GridV2Handler) handleListTerminals(w http.ResponseWriter, r *http.Request) {
	if !h.requireService(w) {
		return
	}
	terms, err := h.svc.ListReconciledTerminals(r.Context())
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
	if !h.requireService(w) {
		return
	}
	var req gridpages.CaptureTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := h.svc.CaptureTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/terminals/send
func (h *GridV2Handler) handleSendTerminal(w http.ResponseWriter, r *http.Request) {
	if !h.requireService(w) {
		return
	}
	var req gridpages.SendTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := h.svc.SendTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/terminals/await
func (h *GridV2Handler) handleAwaitTerminal(w http.ResponseWriter, r *http.Request) {
	if !h.requireService(w) {
		return
	}
	var req gridpages.AwaitTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := h.svc.AwaitTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}

// POST /api/grid/terminals/kill
func (h *GridV2Handler) handleKillTerminal(w http.ResponseWriter, r *http.Request) {
	if !h.requireService(w) {
		return
	}
	var req gridpages.KillTerminalReq
	if !decodeGridV2Body(w, r, &req) {
		return
	}
	resp, err := h.svc.KillTerminal(r.Context(), req)
	if err != nil {
		writeGridV2Error(w, err)
		return
	}
	writeGridV2JSON(w, http.StatusOK, resp)
}
