package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"grid/internal/gridv2"
)

const (
	gridDesktopDownloadURL = "https://github.com/shllai/grid/releases/latest"
)

type tabHandoffPageData struct {
	TabID        string
	CanonicalURL string
	LaunchHref   template.URL
	DownloadURL  string
	Nonce        string
}

var tabHandoffTemplate = template.Must(template.New("tab-handoff").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Open Tab in Grid</title>
  <style nonce="{{.Nonce}}">
    :root {
      color-scheme: dark light;
      --bg: #0c0e12;
      --panel: #151922;
      --border: #2a3140;
      --fg: #e6ebf2;
      --muted: #9aa6b8;
      --accent: #3ecf8e;
      --accent-fg: #071911;
    }
    @media (prefers-color-scheme: light) {
      :root {
        --bg: #f6f8fb;
        --panel: #ffffff;
        --border: #d5dce6;
        --fg: #111827;
        --muted: #4b5563;
        --accent: #0f9f6e;
        --accent-fg: #ffffff;
      }
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: grid;
      place-items: center;
      padding: 24px;
      background: var(--bg);
      color: var(--fg);
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    main {
      width: 100%;
      max-width: 540px;
      background: var(--panel);
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 24px;
    }
    h1 {
      margin: 0 0 10px;
      font-size: 18px;
      line-height: 1.3;
    }
    p {
      margin: 0 0 16px;
      font-size: 13px;
      line-height: 1.5;
      color: var(--muted);
    }
    .address {
      margin: 0 0 20px;
      padding: 10px 12px;
      border: 1px solid var(--border);
      border-radius: 6px;
      background: var(--bg);
      font-size: 12px;
      word-break: break-all;
      color: var(--fg);
    }
    .actions {
      display: flex;
      flex-wrap: wrap;
      gap: 10px;
      margin-bottom: 14px;
    }
    .btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      padding: 10px 14px;
      border-radius: 6px;
      border: 1px solid var(--border);
      font-size: 13px;
      font-weight: 600;
      text-decoration: none;
      cursor: pointer;
    }
    .btn-primary {
      background: var(--accent);
      border-color: var(--accent);
      color: var(--accent-fg);
    }
    .btn-secondary {
      background: transparent;
      color: var(--fg);
    }
    .note {
      margin: 0;
      font-size: 12px;
      color: var(--muted);
    }
  </style>
</head>
<body>
  <main data-testid="tab-handoff-page">
    <h1>Open Tab in Grid.app</h1>
    <p>This Grid host runs headlessly. Open this Tab link in Grid.app on your device.</p>
    <div class="address" data-testid="tab-handoff-canonical-url">{{.CanonicalURL}}</div>
    <div class="actions">
      <a id="open-in-grid" class="btn btn-primary" data-testid="tab-handoff-open" href="{{.LaunchHref}}">Open in Grid</a>
      <a id="download-grid" class="btn btn-secondary" data-testid="tab-handoff-download" href="{{.DownloadURL}}" rel="noopener noreferrer">Download Grid</a>
    </div>
    <p class="note" id="handoff-status" data-testid="tab-handoff-status">If Grid.app did not open automatically, use Open in Grid or Download Grid above.</p>
  </main>
  <script nonce="{{.Nonce}}">
    (function () {
      var link = document.getElementById("open-in-grid");
      if (!link) return;
      window.setTimeout(function () {
        try {
          link.click();
        } catch (_err) {
          // Keep Open in Grid and Download Grid visible and clickable when blocked.
        }
      }, 25);
    })();
  </script>
</body>
</html>
`))

func generateHandoffCSPNonce() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "grid-handoff-nonce"
	}
	return base64.RawStdEncoding.EncodeToString(buf[:])
}

func writeTabHandoffSecurityHeaders(w http.ResponseWriter, nonce string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	csp := "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; connect-src 'none'; img-src 'none'"
	if nonce != "" {
		csp = "default-src 'none'; style-src 'nonce-" + nonce + "'; script-src 'nonce-" + nonce + "'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; connect-src 'none'; img-src 'none'"
	}
	w.Header().Set("Content-Security-Policy", csp)
}

func (s *Server) trustedTabHandoffOrigin(ctx context.Context) string {
	if raw := s.CanonicalOrigin(); raw != "" {
		if norm, err := gridv2.ValidateHTTPSFQDNOrigin(raw); err == nil {
			return norm
		}
	}
	// Once origin lifecycle management is active on this server, s.CanonicalOrigin()
	// is the sole trusted authority (state.db is kept strictly in sync and never
	// overrides an active clear/disable with a stale persisted value).
	if s.isOriginLifecycleManaged() {
		return ""
	}
	sv := s.getGridService()
	if sv != nil && sv.Store() != nil {
		if doc, err := sv.Store().ReadWorkspace(ctx); err == nil && doc.CanonicalOrigin != "" {
			if norm, err := gridv2.ValidateHTTPSFQDNOrigin(doc.CanonicalOrigin); err == nil {
				return norm
			}
		}
	}
	return ""
}

func (s *Server) handleTabHandoff(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawPath != "" && r.URL.RawPath != r.URL.Path {
		writeErrorCode(w, http.StatusNotFound, "headless_server", "headless server: browser UI is not served by gridd")
		return
	}
	if !gridv2.IsCanonicalTabPath(r.URL.Path) {
		writeErrorCode(w, http.StatusNotFound, "headless_server", "headless server: browser UI is not served by gridd")
		return
	}
	if r.URL.RawQuery != "" || strings.Contains(r.RequestURI, "?") {
		writeErrorCode(w, http.StatusBadRequest, "invalid_request", "query parameters are not permitted on canonical tab URLs")
		return
	}

	tabID := r.URL.Path[1:]
	if err := gridv2.ValidateTabID(tabID); err != nil {
		writeErrorCode(w, http.StatusNotFound, "headless_server", "headless server: browser UI is not served by gridd")
		return
	}

	trustedOrigin := s.trustedTabHandoffOrigin(r.Context())
	if trustedOrigin == "" {
		writeTabHandoffSecurityHeaders(w, "")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Tab Link Unavailable</title></head><body><main><h1>Canonical HTTPS Origin Not Configured</h1><p>This Grid host does not have a registered HTTPS FQDN origin.</p></main></body></html>\n"))
		return
	}

	addr, err := gridv2.FormatTabAddress(trustedOrigin, tabID)
	if err != nil || addr.CanonicalURL == "" {
		writeErrorCode(w, http.StatusNotFound, "headless_server", "headless server: browser UI is not served by gridd")
		return
	}

	// Build the handoff target strictly from the server's trusted registered
	// origin and validated Tab ID (never Host, X-Forwarded-Host, or query).
	launchHref := "grid://open?url=" + url.QueryEscape(addr.CanonicalURL)
	nonce := generateHandoffCSPNonce()

	var body bytes.Buffer
	err = tabHandoffTemplate.Execute(&body, tabHandoffPageData{
		TabID:        tabID,
		CanonicalURL: addr.CanonicalURL,
		LaunchHref:   template.URL(launchHref), // #nosec G203 -- constructed strictly from ValidateHTTPSFQDNOrigin + ValidateTabID + url.QueryEscape
		DownloadURL:  gridDesktopDownloadURL,
		Nonce:        nonce,
	})
	if err != nil {
		writeErrorCode(w, http.StatusInternalServerError, "internal_error", "failed to render tab handoff page")
		return
	}

	writeTabHandoffSecurityHeaders(w, nonce)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body.Bytes())
	}
}
