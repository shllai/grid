package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"grid/internal/hosts"
	"grid/internal/settings"
	"grid/internal/tailnet"
)

func newTestHostsServer(t *testing.T) (http.Handler, *Server, string) {
	t.Helper()
	isolateSettings(t)
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts.yaml")

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	_, s := NewTestRouterAndServer(logger, nil, nil, "loom1")
	s.hostsPathFn = func() (string, error) { return hostsPath, nil }
	s.SetVersion("v3.25.0", "boot-1", false, 1000, 6123)
	return s.buildRouter(), s, hostsPath
}

func doJSONPost(router http.Handler, path string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set(HeaderAPIVersion, "2")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestHostsListEndpoint(t *testing.T) {
	_, s, hostsPath := newTestHostsServer(t)
	name := "Loom 1"
	if err := settings.SetInstanceName(&name); err != nil {
		t.Fatal(err)
	}
	s.SetTailnet(&mockTailnetController{
		status: tailnet.Status{
			State:        tailnet.StateReady,
			Enabled:      true,
			CanonicalURL: "https://hk-loom1.tail1234.ts.net",
		},
	})
	router := s.buildRouter()

	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://hk-loom2.tail1234.ts.net", HostID: "host_222222222222"},
		},
		Cache: map[string]hosts.CacheEntry{
			"host_222222222222": {Name: "loom2", InstanceColor: "teal-2"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hosts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got hostsListResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Self.Hostname != "loom1" || got.Self.InstanceName != "Loom 1" ||
		got.Self.CanonicalURL != "https://hk-loom1.tail1234.ts.net" ||
		got.Self.Version != "v3.25.0" || got.Self.OS != runtime.GOOS {
		t.Errorf("self = %+v", got.Self)
	}
	if len(got.Hosts) != 1 {
		t.Fatalf("hosts len = %d, want 1: %+v", len(got.Hosts), got.Hosts)
	}
	if got.Hosts[0].Name != "loom2" || got.Hosts[0].Transport != hosts.TransportTailnet {
		t.Errorf("hosts[0] = %+v", got.Hosts[0])
	}
}

func TestHostsListEndpoint_EmptyReturnsNonNullArray(t *testing.T) {
	router, _, _ := newTestHostsServer(t)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hosts", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"hosts":[]`)) {
		t.Fatalf("empty GET /api/hosts = %d %s, want []", rec.Code, rec.Body.String())
	}
}

func TestHostsAddEndpoint(t *testing.T) {
	const peerHostID = "host_222222222222"
	const imposterHostID = "host_999999999999"

	t.Run("probed add, idempotent re-add, identity mismatch, and host_id collision", func(t *testing.T) {
		_, s, hostsPath := newTestHostsServer(t)
		currentPeerID := peerHostID
		s.hostsHTTPClient = &http.Client{
			Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "hk-loom2.tail1234.ts.net", "alias-loom2.example.com":
					body, _ := json.Marshal(map[string]any{
						"status":        "ok",
						"host_id":       currentPeerID,
						"hostname":      "loom2.tail1234.ts.net",
						"instanceName":  "Loom 2",
						"instanceColor": "teal-2",
						"canonicalUrl":  "https://hk-loom2.tail1234.ts.net",
						"version":       "v4.0.0",
					})
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader(body)),
					}, nil
				case "other-same-id.tail1234.ts.net":
					body, _ := json.Marshal(map[string]any{
						"status":       "ok",
						"host_id":      peerHostID,
						"hostname":     "other",
						"instanceName": "Other",
					})
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader(body)),
					}, nil
				default:
					return nil, errors.New("unreachable")
				}
			}),
		}
		router := s.buildRouter()

		// Verified add via alias adopts canonical HTTPS URL after verifying same host_id.
		rec := doJSONPost(router, "/api/hosts/add", `{"url":"https://alias-loom2.example.com/extra"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("add status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp hostsAddResponse
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Probed || resp.Existing || !resp.Host.Verified || resp.Host.HostID != peerHostID || resp.Host.Name != "Loom 2" || resp.Host.URL != "https://hk-loom2.tail1234.ts.net" {
			t.Errorf("add resp = %+v", resp)
		}

		// Idempotent re-add with matching URL and same host_id.
		rec2 := doJSONPost(router, "/api/hosts/add", `{"url":"https://hk-loom2.tail1234.ts.net"}`)
		if rec2.Code != http.StatusOK {
			t.Fatalf("re-add status = %d, body = %s", rec2.Code, rec2.Body.String())
		}
		var resp2 hostsAddResponse
		if err := json.NewDecoder(rec2.Body).Decode(&resp2); err != nil {
			t.Fatal(err)
		}
		if !resp2.Existing || resp2.Host.HostID != peerHostID {
			t.Errorf("re-add resp = %+v, want existing=true", resp2)
		}

		// Same host_id at a different URL -> 409 host_id collision.
		recIDDup := doJSONPost(router, "/api/hosts/add", `{"url":"https://other-same-id.tail1234.ts.net"}`)
		if recIDDup.Code != http.StatusConflict {
			t.Errorf("host_id collision status = %d, want 409 (body=%s)", recIDDup.Code, recIDDup.Body.String())
		}

		// Identity mismatch at existing URL -> 409, never silently replaced.
		currentPeerID = imposterHostID
		recMismatch := doJSONPost(router, "/api/hosts/add", `{"url":"https://hk-loom2.tail1234.ts.net"}`)
		if recMismatch.Code != http.StatusConflict {
			t.Errorf("identity mismatch status = %d, want 409 (body=%s)", recMismatch.Code, recMismatch.Body.String())
		}

		loaded, err := hosts.Load(hostsPath)
		if err != nil || len(loaded.Hosts) != 1 || loaded.Hosts[0].HostID != peerHostID {
			t.Errorf("persisted hosts = %+v, err=%v", loaded.Hosts, err)
		}
	})

	t.Run("validation, offline, noProbe, remote HTTP rejection, and self-dedupe", func(t *testing.T) {
		_, s, hostsPath := newTestHostsServer(t)
		s.hostsHTTPClient = &http.Client{
			Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			}),
		}
		s.SetTailnet(&mockTailnetController{
			status: tailnet.Status{
				State:        tailnet.StateReady,
				Enabled:      true,
				CanonicalURL: "https://hk-loom1.tail1234.ts.net",
			},
		})
		s.listenPort = 6123
		router := s.buildRouter()

		for _, tc := range []struct {
			name string
			body string
			want int
		}{
			{"malformed json", "{", http.StatusBadRequest},
			{"invalid url", `{"url":"ssh://box"}`, http.StatusBadRequest},
			{"remote http rejected", `{"url":"http://10.0.0.12:6133","noProbe":true}`, http.StatusBadRequest},
			{"loopback http rejected", `{"url":"http://127.0.0.1:6123","noProbe":true}`, http.StatusBadRequest},
			{"credentials rejected", `{"url":"https://user:pass@box.tail1234.ts.net","noProbe":true}`, http.StatusBadRequest},
			{"offline without offline flag", `{"url":"https://offline.tail1234.ts.net"}`, http.StatusBadGateway},
			{"self by canonical", `{"url":"https://hk-loom1.tail1234.ts.net","noProbe":true}`, http.StatusConflict},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := doJSONPost(router, "/api/hosts/add", tc.body)
				if rec.Code != tc.want {
					t.Errorf("%s: status = %d, want %d (body: %s)", tc.name, rec.Code, tc.want, rec.Body.String())
				}
			})
		}

		// Offline add with noProbe saves unverified entry without needing a name.
		rec := doJSONPost(router, "/api/hosts/add", `{"url":"offline-box.tail1234.ts.net","noProbe":true}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("offline noProbe status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp hostsAddResponse
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		if resp.Probed || resp.Host.Verified || resp.Host.HostID != "" || resp.Host.URL != "https://offline-box.tail1234.ts.net" {
			t.Errorf("offline resp = %+v", resp)
		}

		loaded, err := hosts.Load(hostsPath)
		if err != nil || len(loaded.Hosts) != 1 || loaded.Hosts[0].HostID != "" || loaded.Hosts[0].URL != "https://offline-box.tail1234.ts.net" {
			t.Errorf("persisted hosts = %+v, err=%v", loaded.Hosts, err)
		}
	})
}

func TestHostsRemoveEndpoint(t *testing.T) {
	router, _, hostsPath := newTestHostsServer(t)
	if err := hosts.Save(hostsPath, hosts.File{
		DefaultHost: "host_222222222222",
		Hosts: []hosts.Host{
			{URL: "https://hk-loom2.tail1234.ts.net", HostID: "host_222222222222"},
		},
		Cache: map[string]hosts.CacheEntry{
			"host_222222222222": {Name: "loom2"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if rec := doJSONPost(router, "/api/hosts/remove", "{"); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed status = %d, want 400", rec.Code)
	}
	if rec := doJSONPost(router, "/api/hosts/remove", `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("empty selector status = %d, want 400", rec.Code)
	}
	if rec := doJSONPost(router, "/api/hosts/remove", `{"name":"ghost"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown status = %d, want 404", rec.Code)
	}

	rec := doJSONPost(router, "/api/hosts/remove", `{"name":"loom2"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove status = %d, body = %s", rec.Code, rec.Body.String())
	}
	loaded, err := hosts.Load(hostsPath)
	if err != nil || len(loaded.Hosts) != 0 || loaded.DefaultHost != "" || len(loaded.Cache) != 0 {
		t.Errorf("hosts after remove = %+v, err=%v", loaded, err)
	}
}

func TestHostsCheckEndpoint(t *testing.T) {
	_, s, hostsPath := newTestHostsServer(t)
	const idLoom2 = "host_222222222222"
	s.hostsHTTPClient = &http.Client{
		Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "hk-loom2.tail1234.ts.net" {
				body := `{"status":"ok","host_id":"` + idLoom2 + `","hostname":"loom2","version":"v4.0.0","canonicalUrl":"https://corp-new.example.com"}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			}
			return nil, errors.New("unexpected")
		}),
	}
	router := s.buildRouter()

	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://hk-loom2.tail1234.ts.net", HostID: idLoom2},
		},
		Cache: map[string]hosts.CacheEntry{
			idLoom2: {Name: "loom2"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Empty body checks all hosts.
	rec := doJSONPost(router, "/api/hosts/check", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("check all status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Results []hosts.CheckResult `json:"results"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 1 || !got.Results[0].Reachable || !got.Results[0].Verified || !got.Results[0].Drift || got.Results[0].Version != "v4.0.0" {
		t.Errorf("check all results = %+v", got.Results)
	}

	// Unknown named host -> 404.
	if rec404 := doJSONPost(router, "/api/hosts/check", `{"name":"ghost"}`); rec404.Code != http.StatusNotFound {
		t.Errorf("unknown name status = %d, want 404", rec404.Code)
	}
	// Malformed JSON -> 400.
	if rec400 := doJSONPost(router, "/api/hosts/check", "{"); rec400.Code != http.StatusBadRequest {
		t.Errorf("malformed status = %d, want 400", rec400.Code)
	}
}

type apiRoundTripFunc func(*http.Request) (*http.Response, error)

func (f apiRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHostsCheckEndpoint_AutoSwitch(t *testing.T) {
	_, s, hostsPath := newTestHostsServer(t)
	const idLoom2 = "host_222222222222"
	s.hostsHTTPClient = &http.Client{
		Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body string
			switch r.URL.Host {
			case "loom2.tail1234.ts.net":
				body = `{"status":"ok","host_id":"` + idLoom2 + `","hostname":"loom2","version":"v4.0.0","canonicalUrl":"https://hk-loom2.tail1234.ts.net"}`
			case "hk-loom2.tail1234.ts.net":
				body = `{"status":"ok","host_id":"` + idLoom2 + `","hostname":"hk-loom2","version":"v4.0.0","canonicalUrl":"https://hk-loom2.tail1234.ts.net"}`
			default:
				return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}
	router := s.buildRouter()

	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://loom2.tail1234.ts.net", HostID: idLoom2},
		},
	}); err != nil {
		t.Fatal(err)
	}

	rec := doJSONPost(router, "/api/hosts/check", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Results []hosts.CheckResult `json:"results"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 1 || !got.Results[0].AutoSwitched || got.Results[0].Drift ||
		got.Results[0].URL != "https://hk-loom2.tail1234.ts.net" ||
		got.Results[0].PreviousURL != "https://loom2.tail1234.ts.net" {
		t.Errorf("check auto-switch results = %+v", got.Results)
	}
	loaded, err := hosts.Load(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Hosts[0].URL != "https://hk-loom2.tail1234.ts.net" {
		t.Errorf("persisted URL = %q", loaded.Hosts[0].URL)
	}
}

func TestHostsUpdateURLEndpoint(t *testing.T) {
	const (
		idCorp     = "host_111111111111"
		idOther    = "host_222222222222"
		idImposter = "host_999999999999"
	)

	_, s, hostsPath := newTestHostsServer(t)
	s.SetTailnet(&mockTailnetController{
		status: tailnet.Status{
			State:        tailnet.StateReady,
			Enabled:      true,
			CanonicalURL: "https://hk-self.tail1234.ts.net",
		},
	})
	s.listenPort = 6123
	s.hostsHTTPClient = &http.Client{
		Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "corp-new.example.com":
				body := `{"status":"ok","host_id":"` + idCorp + `","hostname":"corp","instanceName":"Corp","instanceColor":"blue-3"}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			case "imposter.example.com":
				body := `{"status":"ok","host_id":"` + idImposter + `","hostname":"imposter"}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			case "other.tail1234.ts.net":
				body := `{"status":"ok","host_id":"` + idCorp + `","hostname":"corp"}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			case "self-alias.example.com":
				body := `{"status":"ok","host_id":"` + idCorp + `","hostname":"self","canonicalUrl":"https://hk-self.tail1234.ts.net"}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			default:
				return nil, errors.New("unreachable")
			}
		}),
	}
	router := s.buildRouter()

	if err := hosts.Save(hostsPath, hosts.File{
		DefaultHost: idCorp,
		Hosts: []hosts.Host{
			{URL: "https://rk.company.com", HostID: idCorp},
			{URL: "https://other.tail1234.ts.net", HostID: idOther},
		},
		Cache: map[string]hosts.CacheEntry{
			idCorp:  {Name: "Corp"},
			idOther: {Name: "Other"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 400 invalid inputs (malformed, remote HTTP, loopback).
	for _, body := range []string{"{", `{"url":"https://a.ts.net"}`, `{"hostId":"` + idCorp + `","url":"http://10.0.0.5:6133"}`, `{"hostId":"` + idCorp + `","url":"ssh://bad"}`} {
		if rec := doJSONPost(router, "/api/hosts/update-url", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s -> %d, want 400", body, rec.Code)
		}
	}
	// 404 unknown host.
	if rec := doJSONPost(router, "/api/hosts/update-url", `{"name":"ghost","url":"https://corp-new.example.com"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown -> %d, want 404", rec.Code)
	}
	// 502 unreachable target without mutating disk.
	if rec := doJSONPost(router, "/api/hosts/update-url", `{"hostId":"`+idCorp+`","url":"https://dead.example.com"}`); rec.Code != http.StatusBadGateway {
		t.Errorf("unreachable -> %d, want 502", rec.Code)
	}
	// 409 identity mismatch!
	if rec := doJSONPost(router, "/api/hosts/update-url", `{"hostId":"`+idCorp+`","url":"https://imposter.example.com"}`); rec.Code != http.StatusConflict {
		t.Errorf("identity mismatch -> %d, want 409", rec.Code)
	}
	// 409 self target.
	if rec := doJSONPost(router, "/api/hosts/update-url", `{"hostId":"`+idCorp+`","url":"https://self-alias.example.com"}`); rec.Code != http.StatusConflict {
		t.Errorf("self -> %d, want 409", rec.Code)
	}
	// 409 URL collision with another entry.
	if rec := doJSONPost(router, "/api/hosts/update-url", `{"hostId":"`+idCorp+`","url":"https://other.tail1234.ts.net"}`); rec.Code != http.StatusConflict {
		t.Errorf("collision -> %d, want 409", rec.Code)
	}

	// 200 OK updates url in place preserving host_id, default_host, and order.
	rec := doJSONPost(router, "/api/hosts/update-url", `{"hostId":"`+idCorp+`","url":"https://corp-new.example.com/extra"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid update -> %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Host hostListEntry `json:"host"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.Host.HostID != idCorp || resp.Host.URL != "https://corp-new.example.com" || resp.Host.Name != "Corp" {
		t.Errorf("updated host = %+v", resp.Host)
	}
	loaded, err := hosts.Load(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DefaultHost != idCorp || loaded.Hosts[0].URL != "https://corp-new.example.com" || loaded.Hosts[1].HostID != idOther {
		t.Errorf("persisted hosts = %+v", loaded)
	}
}

func TestHostsConnectSSHRouteRemoved(t *testing.T) {
	router, _, _ := newTestHostsServer(t)
	rec := doJSONPost(router, "/api/hosts/connect-ssh", `{"target":"user@box"}`)
	// chi's SPA catch-all (r.Get("/*")) yields 405 on unregistered POST paths;
	// either 404 or 405 proves the /api/hosts/connect-ssh route is gone.
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/hosts/connect-ssh status = %d, want 404 or 405", rec.Code)
	}
}

func TestHostsClient_RoutesTsnetAndRespectsTestSeam(t *testing.T) {
	t.Run("returns s.hostsHTTPClient directly when injected", func(t *testing.T) {
		_, s, _ := newTestHostsServer(t)
		custom := &http.Client{}
		s.hostsHTTPClient = custom
		if got := s.hostsClient(); got != custom {
			t.Fatal("hostsClient() did not return injected s.hostsHTTPClient")
		}
	})

	t.Run("routes *.ts.net strictly via tailnet.DialContext with no system dial fallback", func(t *testing.T) {
		tsTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("via-tsnet"))
		}))
		defer tsTarget.Close()
		tsAddr := strings.TrimPrefix(tsTarget.URL, "http://")

		directTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("direct"))
		}))
		defer directTarget.Close()

		var dialed []string
		tc := &mockTailnetController{
			canDial: true,
			dialFn: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialed = append(dialed, addr)
				return (&net.Dialer{}).DialContext(ctx, network, tsAddr)
			},
		}
		_, s, _ := newTestHostsServer(t)
		s.SetTailnet(tc)

		client := s.hostsClient()

		// 1. *.ts.net routes through tailnet.DialContext.
		resp, err := client.Get("http://hk-peer.tail1234.ts.net/test")
		if err != nil {
			t.Fatalf("*.ts.net GET err = %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "via-tsnet" {
			t.Errorf("*.ts.net body = %q, want via-tsnet", string(body))
		}
		if len(dialed) != 1 || dialed[0] != "hk-peer.tail1234.ts.net:80" {
			t.Errorf("dialed = %v, want [hk-peer.tail1234.ts.net:80]", dialed)
		}

		// 2. Non-.ts.net (127.0.0.1) uses standard net.Dialer.
		resp2, err := client.Get(directTarget.URL)
		if err != nil {
			t.Fatalf("direct GET err = %v", err)
		}
		body2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if string(body2) != "direct" || len(dialed) != 1 {
			t.Errorf("direct body=%q dialed=%v", string(body2), dialed)
		}

		// 3. Bare ts.net is excluded from tsnet routing.
		if isTsnetDialHost("ts.net:443") {
			t.Error("bare ts.net:443 must not match isTsnetDialHost")
		}
		if !isTsnetDialHost("HK-Peer.Tail1234.TS.NET:443") {
			t.Error("case-insensitive *.ts.net:443 must match isTsnetDialHost")
		}

		// 4. Redirects are refused.
		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, directTarget.URL, http.StatusFound)
		}))
		defer redir.Close()
		respRedir, err := client.Get(redir.URL)
		if err != nil {
			t.Fatalf("redirect GET err = %v", err)
		}
		_ = respRedir.Body.Close()
		if respRedir.StatusCode != http.StatusFound {
			t.Errorf("redirect status = %d, want 302 (no follow)", respRedir.StatusCode)
		}

		// 5. When CanDial() becomes false, *.ts.net MUST fail closed with ErrNotReady (no system dial fallback).
		tc.canDial = false
		tc.dialFn = nil
		_, err = client.Get("http://nonexistent.invalid.ts.net/")
		if !errors.Is(err, tailnet.ErrNotReady) {
			t.Errorf("*.ts.net when CanDial=false err = %v, want errors.Is(_, tailnet.ErrNotReady)", err)
		}

		// 6. When tailnet is nil, *.ts.net MUST fail closed with ErrDisabled (no system dial fallback).
		_, sNoTS, _ := newTestHostsServer(t)
		_, err = sNoTS.hostsClient().Get("http://nonexistent.invalid.ts.net/")
		if !errors.Is(err, tailnet.ErrDisabled) {
			t.Errorf("*.ts.net when tailnet nil err = %v, want errors.Is(_, tailnet.ErrDisabled)", err)
		}
	})
}

func TestHostsMutationsEmitHostsEvent(t *testing.T) {
	const idLoom2 = "host_222222222222"
	_, s, _ := newTestHostsServer(t)
	s.hostsHTTPClient = &http.Client{
		Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "hk-loom2.tail1234.ts.net":
				body := `{"status":"ok","host_id":"` + idLoom2 + `","hostname":"loom2","canonicalUrl":"https://hk-loom2.tail1234.ts.net"}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			case "hk-loom2-v2.tail1234.ts.net":
				body := `{"status":"ok","host_id":"` + idLoom2 + `","hostname":"loom2","canonicalUrl":"https://hk-loom2-v2.tail1234.ts.net"}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			default:
				return nil, errors.New("unexpected")
			}
		}),
	}
	s.initSSEHub()
	conn := newTestStateConn(s.sseHub, "hosts-mut-c", 16)
	s.sseHub.replayGlobalSlots(conn)
	t.Cleanup(func() { s.sseHub.dropStateConn(conn) })
	_ = drainFrames(conn.ch)
	router := s.buildRouter()

	countHostsEvents := func() []uint64 {
		var gens []uint64
		for _, f := range decodeEnvelopes(drainFrames(conn.ch)) {
			if rawStr(f, "op") == "event" && rawStr(f, "kind") == kindGlobal && rawStr(f, "type") == "hosts" {
				var p struct {
					Gen uint64 `json:"gen"`
				}
				if err := json.Unmarshal(f["data"], &p); err == nil {
					gens = append(gens, p.Gen)
				}
			}
		}
		return gens
	}

	// Add -> emits gen 1.
	if rec := doJSONPost(router, "/api/hosts/add", `{"url":"https://hk-loom2.tail1234.ts.net"}`); rec.Code != http.StatusOK {
		t.Fatalf("add -> %d %s", rec.Code, rec.Body.String())
	}
	if gens := countHostsEvents(); len(gens) != 1 || gens[0] != 1 {
		t.Fatalf("after add gens = %v, want [1]", gens)
	}

	// No-op idempotent re-add -> emits nothing.
	if rec := doJSONPost(router, "/api/hosts/add", `{"url":"https://hk-loom2.tail1234.ts.net"}`); rec.Code != http.StatusOK {
		t.Fatalf("re-add -> %d", rec.Code)
	}
	if gens := countHostsEvents(); len(gens) != 0 {
		t.Fatalf("no-op re-add emitted %v, want none", gens)
	}

	// Update URL -> emits gen 2.
	if rec := doJSONPost(router, "/api/hosts/update-url", `{"hostId":"`+idLoom2+`","url":"https://hk-loom2-v2.tail1234.ts.net"}`); rec.Code != http.StatusOK {
		t.Fatalf("update-url -> %d %s", rec.Code, rec.Body.String())
	}
	if gens := countHostsEvents(); len(gens) != 1 || gens[0] != 2 {
		t.Fatalf("after update-url gens = %v, want [2]", gens)
	}

	// Remove -> emits gen 3.
	if rec := doJSONPost(router, "/api/hosts/remove", `{"hostId":"`+idLoom2+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("remove -> %d", rec.Code)
	}
	if gens := countHostsEvents(); len(gens) != 1 || gens[0] != 3 {
		t.Fatalf("after remove gens = %v, want [3]", gens)
	}
}

func TestHostsLinkEndpoint(t *testing.T) {
	doLinkReq := func(router http.Handler, remoteAddr, xff, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/hosts/link", strings.NewReader(body))
		req.Header.Set(HeaderAPIVersion, "2")
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("security, validation, missing canonical, and self-link gates", func(t *testing.T) {
		_, s, _ := newTestHostsServer(t)
		outboundCalls := 0
		s.hostsHTTPClient = &http.Client{
			Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				outboundCalls++
				return nil, errors.New("should not dial")
			}),
		}
		router := s.buildRouter()

		// Non-loopback and X-Forwarded-For -> 403 before any outbound call.
		for _, tc := range []struct {
			name, addr, xff string
		}{
			{"remote tsnet addr", "100.64.0.9:51234", ""},
			{"forwarded header", "127.0.0.1:51234", "100.64.0.9"},
		} {
			rec := doLinkReq(router, tc.addr, tc.xff, `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
			if rec.Code != http.StatusForbidden || outboundCalls != 0 {
				t.Errorf("%s: status=%d outbound=%d, want 403 and 0", tc.name, rec.Code, outboundCalls)
			}
		}

		// Validation gates -> 400.
		for _, body := range []string{"{", `{"peerUrl":"ssh://bad"}`, `{"peerUrl":"example.com"}`, `{"peerUrl":"hk-a.tail1234.ts.net/path"}`, `{"peerUrl":"https://hk-a.tail1234.ts.net","name":"-bad"}`} {
			if rec := doLinkReq(router, "127.0.0.1:51234", "", body); rec.Code != http.StatusBadRequest {
				t.Errorf("invalid body %s -> %d, want 400", body, rec.Code)
			}
		}

		// Missing local canonicalUrl -> 409 with grid tailscale on hint.
		recNoCanon := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if recNoCanon.Code != http.StatusConflict || !strings.Contains(recNoCanon.Body.String(), "grid tailscale on") {
			t.Errorf("missing canonical -> %d %s", recNoCanon.Code, recNoCanon.Body.String())
		}

		// Self-link -> 409.
		s.SetTailnet(&mockTailnetController{
			status: tailnet.Status{State: tailnet.StateReady, Enabled: true, CanonicalURL: "https://hk-self.tail1234.ts.net"},
		})
		s.listenPort = 6123
		router = s.buildRouter()
		if rec := doLinkReq(router, "[::1]:51234", "", `{"peerUrl":"https://hk-self.tail1234.ts.net"}`); rec.Code != http.StatusConflict {
			t.Errorf("self canonical -> %d, want 409", rec.Code)
		}
		if rec := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"http://127.0.0.1:6123"}`); rec.Code != http.StatusConflict {
			t.Errorf("self loopback -> %d, want 409", rec.Code)
		}
		if outboundCalls != 0 {
			t.Errorf("outboundCalls = %d, want 0", outboundCalls)
		}
	})

	t.Run("bidirectional link, idempotency, one-way, and error mappings", func(t *testing.T) {
		_, s, hostsPath := newTestHostsServer(t)
		s.initSSEHub()
		conn := newTestStateConn(s.sseHub, "link-c", 16)
		s.sseHub.replayGlobalSlots(conn)
		t.Cleanup(func() { s.sseHub.dropStateConn(conn) })
		_ = drainFrames(conn.ch)

		s.SetTailnet(&mockTailnetController{
			status: tailnet.Status{State: tailnet.StateReady, Enabled: true, CanonicalURL: "https://hk-b.tail1234.ts.net"},
		})

		var peerCalls []string
		peerExisting := false
		peerStatus := http.StatusOK
		peerErrMsg := ""
		peerErrHint := ""
		s.hostsHTTPClient = &http.Client{
			Transport: apiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				peerCalls = append(peerCalls, r.Method+" "+r.URL.String())
				if r.URL.Host == "unreachable.tail1234.ts.net" {
					return nil, errors.New("dial timeout")
				}
				if r.URL.Path == "/api/hosts/add" {
					if peerStatus != http.StatusOK {
						payload := map[string]string{"error": peerErrMsg}
						if peerErrHint != "" {
							payload["hint"] = peerErrHint
						}
						b, _ := json.Marshal(payload)
						return &http.Response{
							StatusCode: peerStatus,
							Body:       io.NopCloser(bytes.NewReader(b)),
						}, nil
					}
					var reqBody hostsAddRequest
					_ = json.NewDecoder(r.Body).Decode(&reqBody)
					if reqBody.URL != "https://hk-b.tail1234.ts.net" {
						t.Errorf("peer /api/hosts/add URL = %q, want https://hk-b.tail1234.ts.net", reqBody.URL)
					}
					selfName := reqBody.Name
					if selfName == "" {
						selfName = "b"
					}
					respBody, _ := json.Marshal(hostsAddResponse{
						Host:     hostListEntry{HostID: "host_bbbbbbbbbbbb", Name: selfName, URL: reqBody.URL, Transport: hosts.TransportTailnet, Verified: true},
						Probed:   true,
						Existing: peerExisting,
					})
					peerExisting = true
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader(respBody)),
					}, nil
				}
				if r.URL.Path == "/api/health" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"status":"ok","host_id":"host_aaaaaaaaaaaa","hostname":"hk-a.tail1234.ts.net","instanceName":"Loom A","canonicalUrl":"https://hk-a.tail1234.ts.net","api":{"current":2,"min":2,"max":2,"header":"X-Grid-Api-Version"}}`)),
					}, nil
				}
				return nil, fmt.Errorf("unexpected URL %s", r.URL.String())
			}),
		}
		router := s.buildRouter()

		// 1. Bidirectional link -> 200, writes hosts.yaml, emits event: hosts.
		rec := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("link -> %d %s", rec.Code, rec.Body.String())
		}
		var res hostsLinkResponse
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatal(err)
		}
		if res.SelfURL != "https://hk-b.tail1234.ts.net" || res.SelfName != "b" ||
			res.PeerURL != "https://hk-a.tail1234.ts.net" || res.PeerName != "Loom A" ||
			!res.Mutual || res.ExistingOnPeer || res.ExistingLocally {
			t.Errorf("link res = %+v", res)
		}
		loaded, err := hosts.Load(hostsPath)
		if err != nil || len(loaded.Hosts) != 1 || loaded.Hosts[0].HostID != "host_aaaaaaaaaaaa" {
			t.Errorf("hosts.yaml = %+v, err=%v", loaded.Hosts, err)
		}
		sawHostsEvent := false
		for _, f := range decodeEnvelopes(drainFrames(conn.ch)) {
			if rawStr(f, "type") == "hosts" {
				sawHostsEvent = true
			}
		}
		if !sawHostsEvent {
			t.Error("expected event: hosts after bidirectional link")
		}

		// 2. Idempotent re-link.
		rec2 := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if rec2.Code != http.StatusOK {
			t.Fatalf("re-link -> %d %s", rec2.Code, rec2.Body.String())
		}
		var res2 hostsLinkResponse
		_ = json.NewDecoder(rec2.Body).Decode(&res2)
		if !res2.ExistingOnPeer || !res2.ExistingLocally || !res2.Mutual {
			t.Errorf("re-link res = %+v, want existingOnPeer & existingLocally & mutual", res2)
		}

		// 3. --one-way skips local hosts.yaml mutation.
		if err := hosts.Save(hostsPath, hosts.File{}); err != nil {
			t.Fatal(err)
		}
		recOneWay := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net","name":"custom-b","oneWay":true}`)
		if recOneWay.Code != http.StatusOK {
			t.Fatalf("one-way -> %d %s", recOneWay.Code, recOneWay.Body.String())
		}
		var resOW hostsLinkResponse
		_ = json.NewDecoder(recOneWay.Body).Decode(&resOW)
		if resOW.Mutual || resOW.SelfName != "custom-b" || resOW.PeerName != "" {
			t.Errorf("one-way res = %+v", resOW)
		}
		loadedOW, _ := hosts.Load(hostsPath)
		if len(loadedOW.Hosts) != 0 {
			t.Errorf("one-way mutated local hosts.yaml: %+v", loadedOW.Hosts)
		}

		// 4. Non-fatal local registration failure (host_id collision) returns 200 with warning.
		if err := hosts.Save(hostsPath, hosts.File{
			Hosts: []hosts.Host{{URL: "https://other.tail1234.ts.net", HostID: "host_aaaaaaaaaaaa"}},
		}); err != nil {
			t.Fatal(err)
		}
		recWarn := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if recWarn.Code != http.StatusOK {
			t.Fatalf("local collision -> %d %s, want 200 with warning", recWarn.Code, recWarn.Body.String())
		}
		var resWarn hostsLinkResponse
		_ = json.NewDecoder(recWarn.Body).Decode(&resWarn)
		if resWarn.Mutual || resWarn.Warning == "" || !strings.Contains(resWarn.Warning, "local registration failed") {
			t.Errorf("local collision res = %+v", resWarn)
		}

		// 5. Scheme-less *.ts.net peerUrl normalizes to https://.
		recBare := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"HK-A.tail1234.ts.net","oneWay":true}`)
		if recBare.Code != http.StatusOK {
			t.Fatalf("bare ts.net link -> %d %s", recBare.Code, recBare.Body.String())
		}
		var resBare hostsLinkResponse
		_ = json.NewDecoder(recBare.Body).Decode(&resBare)
		if resBare.PeerURL != "https://hk-a.tail1234.ts.net" {
			t.Errorf("bare ts.net PeerURL = %q, want https://hk-a.tail1234.ts.net", resBare.PeerURL)
		}

		// 6. Peer 409/400 conflicts, peer 403 structured fallback, peer 500 generic 502, and unreachable structured 502.
		peerStatus = http.StatusConflict
		peerErrMsg = `a host named "b" already exists`
		rec409 := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if rec409.Code != http.StatusConflict {
			t.Errorf("peer 409 -> %d, want 409", rec409.Code)
		}
		var doc409 map[string]any
		_ = json.Unmarshal(rec409.Body.Bytes(), &doc409)
		if _, hasCode := doc409["code"]; hasCode {
			t.Errorf("peer 409 unexpectedly included code: %v", doc409)
		}

		peerStatus = http.StatusBadRequest
		peerErrMsg = "invalid host name"
		rec400 := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if rec400.Code != http.StatusBadRequest {
			t.Errorf("peer 400 -> %d, want 400", rec400.Code)
		}
		var doc400 map[string]any
		_ = json.Unmarshal(rec400.Body.Bytes(), &doc400)
		if _, hasCode := doc400["code"]; hasCode {
			t.Errorf("peer 400 unexpectedly included code: %v", doc400)
		}

		peerStatus = http.StatusForbidden
		peerErrMsg = "forbidden: tailscale access restricted to node owner"
		peerErrHint = "Caller is a tagged Tailscale device."
		rec403 := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"hk-a.tail1234.ts.net","name":"box-b"}`)
		if rec403.Code != http.StatusBadGateway || !strings.Contains(rec403.Body.String(), peerErrHint) {
			t.Errorf("peer 403 with hint -> %d %s, want 502 with hint", rec403.Code, rec403.Body.String())
		}
		var doc403 hostsLinkErrorResponse
		if err := json.Unmarshal(rec403.Body.Bytes(), &doc403); err != nil {
			t.Fatalf("decode 403 response: %v", err)
		}
		if doc403.Code != hosts.LinkFailurePeerForbidden ||
			doc403.SelfURL != "https://hk-b.tail1234.ts.net" ||
			doc403.PeerURL != "https://hk-a.tail1234.ts.net" ||
			doc403.FallbackCommand != "grid hosts add https://hk-b.tail1234.ts.net" ||
			doc403.Hint == "" ||
			!strings.Contains(doc403.Error, peerErrMsg) ||
			!strings.Contains(doc403.Error, peerErrHint) {
			t.Errorf("peer 403 structured body = %+v", doc403)
		}

		peerStatus = http.StatusInternalServerError
		peerErrMsg = "internal failure"
		peerErrHint = ""
		rec500 := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://hk-a.tail1234.ts.net"}`)
		if rec500.Code != http.StatusBadGateway {
			t.Errorf("peer 500 -> %d, want 502", rec500.Code)
		}
		var doc500 map[string]any
		_ = json.Unmarshal(rec500.Body.Bytes(), &doc500)
		if _, hasCode := doc500["code"]; hasCode {
			t.Errorf("peer 500 unexpectedly included code: %v", doc500)
		}

		peerStatus = http.StatusOK
		peerErrHint = ""
		rec502 := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://unreachable.tail1234.ts.net"}`)
		if rec502.Code != http.StatusBadGateway {
			t.Errorf("unreachable peer -> %d, want 502", rec502.Code)
		}
		var doc502 hostsLinkErrorResponse
		if err := json.Unmarshal(rec502.Body.Bytes(), &doc502); err != nil {
			t.Fatalf("decode unreachable response: %v", err)
		}
		if doc502.Code != hosts.LinkFailurePeerUnreachable ||
			doc502.SelfURL != "https://hk-b.tail1234.ts.net" ||
			doc502.PeerURL != "https://unreachable.tail1234.ts.net" ||
			doc502.FallbackCommand != "grid hosts add https://hk-b.tail1234.ts.net" ||
			doc502.Hint == "" ||
			!strings.Contains(doc502.Error, "could not reach") {
			t.Errorf("unreachable peer structured body = %+v", doc502)
		}

		rec502Named := doLinkReq(router, "127.0.0.1:51234", "", `{"peerUrl":"https://unreachable.tail1234.ts.net","name":"ws-05"}`)
		var doc502Named hostsLinkErrorResponse
		if err := json.Unmarshal(rec502Named.Body.Bytes(), &doc502Named); err != nil {
			t.Fatalf("decode unreachable named response: %v", err)
		}
		if doc502Named.FallbackCommand != "grid hosts add https://hk-b.tail1234.ts.net" {
			t.Errorf("unreachable named fallbackCommand = %q", doc502Named.FallbackCommand)
		}
	})
}
