package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/hosts"
	"grid/internal/mcpclient"
)

type testHostSeed struct {
	Name   string
	URL    string
	HostID string
	Color  string
}

type testRewriteRoundTripper struct {
	routes map[string]*url.URL
	base   http.RoundTripper
}

func (rt *testRewriteRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if dst, ok := rt.routes[strings.ToLower(clone.URL.Host)]; ok {
		clone.URL.Scheme = dst.Scheme
		clone.URL.Host = dst.Host
		clone.Host = dst.Host
	}
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

// routeTestHTTPS maps remote https:// origins (e.g. "https://vm-a.tail1234.ts.net")
// to local httptest server URLs across gridHTTPClientFn and hostsHTTPClientFn.
func routeTestHTTPS(t *testing.T, mapping map[string]string) {
	t.Helper()
	routes := make(map[string]*url.URL, len(mapping))
	for remote, local := range mapping {
		ru, err := url.Parse(remote)
		if err != nil {
			t.Fatalf("parse remote %q: %v", remote, err)
		}
		lu, err := url.Parse(local)
		if err != nil {
			t.Fatalf("parse local %q: %v", local, err)
		}
		routes[strings.ToLower(ru.Host)] = lu
	}
	client := &http.Client{
		Transport: &testRewriteRoundTripper{routes: routes},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	origGrid := gridHTTPClientFn
	origHosts := hostsHTTPClientFn
	gridHTTPClientFn = func() *http.Client { return client }
	hostsHTTPClientFn = func() *http.Client { return client }
	t.Cleanup(func() {
		gridHTTPClientFn = origGrid
		hostsHTTPClientFn = origHosts
	})
}

func useMCPHosts(t *testing.T, entries ...testHostSeed) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hosts.yaml")
	if len(entries) > 0 {
		hf := hosts.File{
			Version: hosts.StoreVersion,
			Hosts:   make([]hosts.Host, 0, len(entries)),
			Cache:   make(map[string]hosts.CacheEntry, len(entries)),
		}
		routes := make(map[string]string)
		for i, e := range entries {
			id := e.HostID
			if id == "" {
				id = fmt.Sprintf("host_%012d", i+1)
			}
			remoteURL := e.URL
			if strings.HasPrefix(remoteURL, "http://127.0.0.1:") || strings.HasPrefix(remoteURL, "http://localhost:") {
				slug := strings.ToLower(strings.TrimSpace(e.Name))
				if slug == "" {
					slug = fmt.Sprintf("peer-%d", i+1)
				}
				remoteURL = fmt.Sprintf("https://%s.tail1234.ts.net", slug)
				routes[remoteURL] = e.URL
			}
			hf.Hosts = append(hf.Hosts, hosts.Host{URL: remoteURL, HostID: id})
			if e.Name != "" || e.Color != "" {
				hf.Cache[id] = hosts.CacheEntry{Name: e.Name, InstanceColor: e.Color}
			}
		}
		if len(routes) > 0 {
			routeTestHTTPS(t, routes)
		}
		if err := hosts.Save(path, hf); err != nil {
			t.Fatal(err)
		}
	}
	original := hostsPathFn
	hostsPathFn = func() (string, error) { return path, nil }
	t.Cleanup(func() { hostsPathFn = original })
}

func TestResolveMCPHost(t *testing.T) {
	useMCPHosts(t,
		testHostSeed{Name: "loom2", URL: "https://hk-loom2.tail1234.ts.net", HostID: "host_111111111111"},
		testHostSeed{Name: "shared", URL: "https://direct.tail1234.ts.net", HostID: "host_222222222222"},
	)
	pointConfigAt(t, "http://127.0.0.1:6124")
	tests := []struct {
		raw  string
		want mcpHost
	}{
		{"loom2", mcpHost{endpoint: "https://hk-loom2.tail1234.ts.net/mcp", hostID: "host_111111111111", kind: mcpHostDirect, hostName: "loom2"}},
		{"host_111111111111", mcpHost{endpoint: "https://hk-loom2.tail1234.ts.net/mcp", hostID: "host_111111111111", kind: mcpHostDirect, hostName: "loom2"}},
		{"shared", mcpHost{endpoint: "https://direct.tail1234.ts.net/mcp", hostID: "host_222222222222", kind: mcpHostDirect, hostName: "shared"}},
		{"http://127.0.0.1:6133", mcpHost{endpoint: "http://127.0.0.1:6133/mcp", kind: mcpHostURL}},
		{"http://127.0.0.1:6133/?a=b", mcpHost{endpoint: "http://127.0.0.1:6133/mcp?a=b", kind: mcpHostURL}},
		{"https://box.ts.net/custom/mcp", mcpHost{endpoint: "https://box.ts.net/custom/mcp", kind: mcpHostURL}},
		{"hk-loom2.tail1234.ts.net", mcpHost{endpoint: "https://hk-loom2.tail1234.ts.net/mcp", hostID: "host_111111111111", kind: mcpHostURL, hostName: "loom2"}},
		{"", mcpHost{endpoint: "http://127.0.0.1:6124/mcp", kind: mcpHostLocal}},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			host, err := resolveMCPHost(t.Context(), tt.raw, tt.raw != "")
			if err != nil || host != tt.want {
				t.Errorf("resolveMCPHost(%q) = %+v, %v; want %+v", tt.raw, host, err, tt.want)
			}
		})
	}
}

func TestResolveMCPHostUsageErrors(t *testing.T) {
	useMCPHosts(t,
		testHostSeed{Name: "Build", URL: "https://east.tail1234.ts.net", HostID: "host_111111111111"},
		testHostSeed{Name: "Build", URL: "https://west.tail1234.ts.net", HostID: "host_222222222222"},
	)
	for _, raw := range []string{
		"",
		"ssh://box",
		"http:///mcp",
		"https://:6133",
		"http://user:password@box",
		"http://10.0.0.12:6133",
		"http://box.tail1234.ts.net",
		"Build", // ambiguous duplicate label
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := resolveMCPHost(t.Context(), raw, true)
			if exitCode(err) != exitUsage {
				t.Fatalf("resolveMCPHost(%q) = %v, want usage error", raw, err)
			}
		})
	}
}

func TestMCPUnknownHostExamples(t *testing.T) {
	useMCPHosts(t,
		testHostSeed{Name: "c", URL: "https://c.tail1234.ts.net", HostID: "host_333333333333"},
		testHostSeed{Name: "a", URL: "https://a.tail1234.ts.net", HostID: "host_111111111111"},
		testHostSeed{Name: "b", URL: "https://b.tail1234.ts.net", HostID: "host_222222222222"},
	)
	for _, raw := range []string{"nope", "box:6133", "user@box", "with spaces"} {
		t.Run(raw, func(t *testing.T) {
			host, err := resolveMCPHost(t.Context(), raw, true)
			if exitCode(err) != exitUsage {
				t.Fatalf("resolveMCPHost(%q) = %v, want usage error", raw, err)
			}
			doc := mcpHostError(host, err)
			if !strings.Contains(doc.Message, "registered hosts:") || doc.Hint != "grid hosts list" {
				t.Fatalf("unknown host diagnostic = %+v", doc)
			}
		})
	}
}

func TestResolveMCPHostEmptyStore(t *testing.T) {
	useMCPHosts(t)
	_, err := resolveMCPHost(t.Context(), "nope", true)
	if exitCode(err) != exitUsage || !strings.Contains(err.Error(), "no hosts are registered") {
		t.Fatalf("resolveMCPHost = %v, want usage error describing the empty store", err)
	}
}

func TestMCPClientErrorDocs(t *testing.T) {
	const endpoint = "https://box.tail1234.ts.net/mcp"
	cause := errors.New("test cause")
	directHost := mcpHost{kind: mcpHostDirect, hostName: "loom2", endpoint: endpoint}
	urlHost := mcpHost{kind: mcpHostURL, endpoint: endpoint}
	tests := []struct {
		host mcpHost
		err  error
		want envelopeError
	}{
		{directHost, &mcpclient.UnreachableError{Endpoint: endpoint, Err: cause}, envelopeError{
			Code: "operational", Message: "mcp: no answer from " + endpoint + " (test cause)",
			Hint: "check that the host is online and reachable (grid hosts check loom2)", Reason: "unreachable",
		}},
		{urlHost, &mcpclient.UnreachableError{Endpoint: endpoint, Err: cause}, envelopeError{
			Code: "operational", Message: "mcp: no answer from " + endpoint + " (test cause)",
			Hint: "check the address, and that gridd/grid serve is running there (grid url --mcp on that machine prints its endpoint)", Reason: "unreachable",
		}},
		{directHost, &mcpclient.TimeoutError{Endpoint: endpoint, Tool: "status", After: mcpclient.CallTimeout, Err: cause}, envelopeError{
			Code: "operational", Message: "mcp: status on " + endpoint + " did not answer within 50s", Reason: "timeout",
		}},
		{directHost, &mcpclient.TimeoutError{Endpoint: endpoint, After: mcpclient.ListTimeout, Err: cause}, envelopeError{
			Code: "operational", Message: "mcp: tools/list on " + endpoint + " did not answer within 15s", Reason: "timeout",
		}},
		{directHost, &mcpclient.ProtocolError{Endpoint: endpoint, Err: cause}, envelopeError{
			Code: "operational", Message: "mcp: " + endpoint + " did not answer as an MCP server: test cause",
			Hint: "grid url --mcp on that machine prints its endpoint",
		}},
		{directHost, &mcpclient.UnknownToolError{Endpoint: endpoint, Message: `unknown tool "nope"`, Err: cause}, envelopeError{
			Code: "usage", Message: `unknown tool "nope"`, Hint: "grid mcp tools",
		}},
	}
	for _, tt := range tests {
		if got := mcpClientError(tt.host, "", tt.err); got != tt.want {
			t.Errorf("%T maps to %+v, want %+v", tt.err, got, tt.want)
		}
	}
}
