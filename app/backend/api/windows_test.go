package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"grid/internal/sessions"
	"grid/internal/tmux"
)

// TestDecodeWindowID verifies percent-decoded {windowId} extraction and
// validation across retained window-scoped endpoints.
func TestDecodeWindowID(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantCode int
		wantPane string
	}{
		{"percent-encoded at", "%402", http.StatusOK, "%5"},
		{"bare number rejected", "2", http.StatusBadRequest, ""},
		{"non-window id rejected", "abc", http.StatusBadRequest, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := &mockTmuxOps{}
			sf := &mockSessionFetcher{
				result: []sessions.ProjectSession{{
					Name: "s",
					Windows: []tmux.WindowInfo{{
						WindowID: "@2",
						Panes:    []tmux.PaneInfo{{PaneID: "%5", IsActive: true}},
					}},
				}},
			}
			router := newTestRouter(sf, ops)
			req := httptest.NewRequest(
				http.MethodPost,
				"/api/windows/"+tc.raw+"/send",
				strings.NewReader(`{"mode":"enter"}`),
			)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantCode == http.StatusOK {
				if ops.sendEnterPaneID != tc.wantPane {
					t.Errorf("sendEnterPaneID = %q, want %q", ops.sendEnterPaneID, tc.wantPane)
				}
			} else if ops.sendEnterCalled {
				t.Error("SendEnterToPane must NOT be called when decode/validate fails")
			}
		})
	}
}
