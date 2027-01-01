package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/daemon/autostart"
	"grid/internal/hosts"
	"grid/internal/tailnet"
)

func withHostsStores(t *testing.T, selfHealth hosts.HealthInfo, selfOK bool) string {
	t.Helper()
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts.yaml")

	origHosts := hostsPathFn
	origSelf := selfHealthFn
	hostsPathFn = func() (string, error) { return hostsPath, nil }
	selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
		return selfHealth, selfOK
	}
	t.Cleanup(func() {
		hostsPathFn = origHosts
		selfHealthFn = origSelf
	})
	return hostsPath
}

func execHosts(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errBuf bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), errBuf.String(), err
}

func TestHostsCommandSurface(t *testing.T) {
	want := map[string]bool{
		"add":              true,
		"default":          true,
		"link":             true,
		"list":             true,
		"remove":           true,
		"check":            true,
		"update-url":       true,
		"replace-identity": true,
	}
	var got []string
	for _, c := range newHostsCmd().Commands() {
		got = append(got, c.Name())
		if !want[c.Name()] {
			t.Errorf("unexpected hosts subcommand %q", c.Name())
		}
		if c.Hidden {
			t.Errorf("hosts %s must be visible", c.Name())
		}
	}
	if len(got) != len(want) {
		t.Errorf("hosts subcommands = %v, want %v", got, want)
	}

	doc := buildDump(newRootCmd(), displayVersion())
	if _, hasRemote := childByName(doc.Root, "remote"); hasRemote {
		t.Error("help-dump must omit retired remote command")
	}
	if _, hasTsnet := childByName(doc.Root, "tsnet"); hasTsnet {
		t.Error("help-dump must not expose a tsnet alias")
	}
	hostsNode, ok := childByName(doc.Root, "hosts")
	if !ok {
		t.Fatal("help-dump omits hosts")
	}
	for sub := range want {
		if _, ok := childByName(hostsNode, sub); !ok {
			t.Errorf("help-dump omits hosts %s", sub)
		}
	}

	if _, _, err := execHosts(t, "hosts", "bootstrap", "user@box"); err == nil || exitCode(err) != exitUsage || !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("retired hosts bootstrap err = %v (exit %d), want exit 2 unknown command", err, exitCode(err))
	}
}

func TestHostsAdd_ProbedAndIdempotent(t *testing.T) {
	const peerID = "host_222222222222"
	const imposterID = "host_999999999999"
	curID := peerID

	origHTTP := hostsHTTPClientFn
	hostsHTTPClientFn = func() *http.Client {
		return &http.Client{
			Transport: cliRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "hk-loom2.tail1234.ts.net", "alias-loom2.example.com":
					body, _ := json.Marshal(map[string]any{
						"status":        "ok",
						"host_id":       curID,
						"hostname":      "loom2.tail1234.ts.net",
						"instanceName":  "Loom 2",
						"instanceColor": "teal-2",
						"canonicalUrl":  "https://hk-loom2.tail1234.ts.net",
						"version":       "v4.0.0",
					})
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
				case "dup-id.tail1234.ts.net":
					body, _ := json.Marshal(map[string]any{
						"status":   "ok",
						"host_id":  peerID,
						"hostname": "dup",
					})
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
				default:
					return nil, errors.New("unreachable")
				}
			}),
		}
	}
	t.Cleanup(func() { hostsHTTPClientFn = origHTTP })

	hostsPath := withHostsStores(t, hosts.HealthInfo{HostID: "host_111111111111", CanonicalURL: "https://hk-loom1.tail1234.ts.net"}, true)

	// Adding via alias probes both alias and canonical URL, confirms same host_id, and stores canonical origin once.
	stdout, _, err := execHosts(t, "hosts", "add", "https://alias-loom2.example.com/api/health", "--json")
	if err != nil {
		t.Fatalf("hosts add --json error = %v", err)
	}
	assertEnvelopeResult(t, stdout, map[string]any{
		"hostId":        peerID,
		"name":          "Loom 2",
		"instanceColor": "teal-2",
		"url":           "https://hk-loom2.tail1234.ts.net",
		"transport":     "tailnet",
		"verified":      true,
		"probed":        true,
		"existing":      false,
	})

	// Idempotent re-add succeeds with existing=true.
	stdout2, _, err := execHosts(t, "hosts", "add", "hk-loom2.tail1234.ts.net", "--json")
	if err != nil {
		t.Fatalf("hosts re-add error = %v", err)
	}
	assertEnvelopeResult(t, stdout2, map[string]any{
		"hostId":        peerID,
		"name":          "Loom 2",
		"instanceColor": "teal-2",
		"url":           "https://hk-loom2.tail1234.ts.net",
		"transport":     "tailnet",
		"verified":      true,
		"probed":        true,
		"existing":      true,
	})

	// Same host_id at a different URL fails with collision.
	if _, _, err := execHosts(t, "hosts", "add", "https://dup-id.tail1234.ts.net"); err == nil || exitCode(err) != 1 {
		t.Errorf("host_id collision err = %v, want exit 1", err)
	}

	// Identity mismatch on re-add fails closed without modifying hosts.yaml.
	curID = imposterID
	if _, _, err := execHosts(t, "hosts", "add", "https://hk-loom2.tail1234.ts.net"); err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "identity mismatch") {
		t.Errorf("identity mismatch err = %v, want exit 1 mismatch error", err)
	}

	f, err := hosts.Load(hostsPath)
	if err != nil || len(f.Hosts) != 1 || f.Hosts[0].HostID != peerID || f.Cache[peerID].Name != "Loom 2" {
		t.Errorf("persisted hosts = %+v, err=%v", f, err)
	}
}

func TestHostsAdd_OfflineNoProbeSelfAndUsage(t *testing.T) {
	origHTTP := hostsHTTPClientFn
	hostsHTTPClientFn = func() *http.Client {
		return &http.Client{
			Transport: cliRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			}),
		}
	}
	t.Cleanup(func() { hostsHTTPClientFn = origHTTP })

	pointConfigAt(t, "http://127.0.0.1:6123")
	hostsPath := withHostsStores(t, hosts.HealthInfo{CanonicalURL: "https://hk-loom1.tail1234.ts.net"}, true)

	// Invalid / remote HTTP / loopback / credentials URL -> exit 2.
	for _, bad := range []string{
		"ssh://bad",
		"http://10.0.0.12:6133",
		"http://localhost:6123",
		"https://127.0.0.1:6123",
		"https://user:pass@box.tail1234.ts.net",
	} {
		if _, _, err := execHosts(t, "hosts", "add", bad, "--no-probe"); exitCode(err) != exitUsage {
			t.Errorf("hosts add %q exit = %d, want %d (err=%v)", bad, exitCode(err), exitUsage, err)
		}
	}
	// Unreachable without --offline/--no-probe -> exit 1 with hint.
	if _, _, err := execHosts(t, "hosts", "add", "https://offline.tail1234.ts.net"); err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "--no-probe") {
		t.Errorf("offline without flag err = %v, want exit 1 with hint", err)
	}
	// Self-dedupe via canonicalUrl -> exit 1.
	if _, _, err := execHosts(t, "hosts", "add", "https://hk-loom1.tail1234.ts.net", "--no-probe"); err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "itself") {
		t.Errorf("self canonical err = %v, want exit 1", err)
	}

	// Offline with --offline emits stderr warning and saves unverified entry.
	stdout, stderr, err := execHosts(t, "hosts", "add", "offline-box.tail1234.ts.net", "--offline")
	if err != nil {
		t.Fatalf("offline --offline error = %v", err)
	}
	if !strings.Contains(stdout, "(unverified)") || !strings.Contains(stdout, "https://offline-box.tail1234.ts.net") || !strings.Contains(stderr, "Warning:") {
		t.Errorf("offline output stdout=%q stderr=%q", stdout, stderr)
	}

	// --no-probe --quiet drops warnings while keeping data lines.
	stdoutQ, stderrQ, err := execHosts(t, "hosts", "add", "https://offline-box.tail1234.ts.net", "--no-probe", "--quiet")
	if err != nil {
		t.Fatalf("offline --quiet error = %v", err)
	}
	if !strings.Contains(stdoutQ, "https://offline-box.tail1234.ts.net") || stderrQ != "" {
		t.Errorf("quiet output stdout=%q stderr=%q", stdoutQ, stderrQ)
	}

	loaded, err := hosts.Load(hostsPath)
	if err != nil || len(loaded.Hosts) != 1 || loaded.Hosts[0].HostID != "" {
		t.Errorf("loaded = %+v, err=%v", loaded, err)
	}
}

func TestHostsList_DirectHostsAndEmpty(t *testing.T) {
	hostsPath := withHostsStores(t, hosts.HealthInfo{}, false)

	// Empty store.
	stdout, _, err := execHosts(t, "hosts", "list")
	if err != nil || !strings.Contains(stdout, "No hosts registered") {
		t.Fatalf("empty list = (%q, %v)", stdout, err)
	}
	stdoutJSON, _, err := execHosts(t, "hosts", "list", "--json")
	if err != nil {
		t.Fatalf("empty list --json = %v", err)
	}
	assertEnvelopeResult(t, stdoutJSON, map[string]any{"hosts": []any{}})

	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://hk-loom2.tail1234.ts.net", HostID: "host_222222222222"},
		},
		Cache: map[string]hosts.CacheEntry{
			"host_222222222222": {Name: "Loom 2", InstanceColor: "teal-2"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	table, _, err := execHosts(t, "hosts", "list")
	if err != nil {
		t.Fatalf("list error = %v", err)
	}
	for _, want := range []string{"HOST_ID", "NAME", "STATUS", "TRANSPORT", "URL", "host_222222222222", "Loom 2", "verified", "tailnet"} {
		if !strings.Contains(table, want) {
			t.Errorf("list table missing %q:\n%s", want, table)
		}
	}

	js, _, err := execHosts(t, "hosts", "list", "--json")
	if err != nil {
		t.Fatalf("list --json error = %v", err)
	}
	if strings.Contains(js, `"source"`) || strings.Contains(js, `"target"`) {
		t.Errorf("list --json should drop legacy source/target fields: %s", js)
	}
}

func TestHostsRemove(t *testing.T) {
	hostsPath := withHostsStores(t, hosts.HealthInfo{}, false)
	if err := hosts.Save(hostsPath, hosts.File{
		DefaultHost: "host_111111111111",
		Hosts: []hosts.Host{
			{URL: "https://east.tail1234.ts.net", HostID: "host_111111111111"},
			{URL: "https://west.tail1234.ts.net", HostID: "host_222222222222"},
		},
		Cache: map[string]hosts.CacheEntry{
			"host_111111111111": {Name: "Build"},
			"host_222222222222": {Name: "Build"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Unknown host gives grid hosts list hint.
	_, _, err := execHosts(t, "hosts", "remove", "ghost")
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "grid hosts list") {
		t.Errorf("remove ghost err = %v, want grid hosts list hint", err)
	}
	outGhostJSON, _, err := execHosts(t, "hosts", "remove", "ghost", "--json")
	if err == nil || exitCode(err) != 1 {
		t.Fatalf("remove ghost --json err = %v", err)
	}
	if doc := parseFailureEnvelope(t, outGhostJSON); doc.Hint != "grid hosts list" {
		t.Errorf("remove ghost json error = %+v", doc)
	}

	// Ambiguous duplicate label is rejected with exit 2!
	if _, _, err := execHosts(t, "hosts", "remove", "Build"); exitCode(err) != exitUsage {
		t.Errorf("remove ambiguous Build exit = %d, want %d (err=%v)", exitCode(err), exitUsage, err)
	}

	// Remove by host_id succeeds and clears default_host.
	out, _, err := execHosts(t, "hosts", "remove", "host_111111111111", "--json")
	if err != nil {
		t.Fatalf("remove host_111111111111 error = %v", err)
	}
	assertEnvelopeResult(t, out, map[string]any{
		"hostId":         "host_111111111111",
		"name":           "Build",
		"url":            "https://east.tail1234.ts.net",
		"removed":        true,
		"clearedDefault": true,
	})
}

func TestHostsCheck(t *testing.T) {
	hostsPath := withHostsStores(t, hosts.HealthInfo{}, false)

	// Empty store -> exit 0.
	if out, _, err := execHosts(t, "hosts", "check"); err != nil || !strings.Contains(out, "No hosts registered") {
		t.Fatalf("empty check = (%q, %v)", out, err)
	}

	const idLoom2 = "host_222222222222"
	origHTTP := hostsHTTPClientFn
	hostsHTTPClientFn = func() *http.Client {
		return &http.Client{
			Transport: cliRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "hk-loom2.tail1234.ts.net" {
					body := `{"status":"ok","host_id":"` + idLoom2 + `","hostname":"loom2","version":"v4.0.0","canonicalUrl":"https://corp.example.com"}`
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				return nil, errors.New("connection refused")
			}),
		}
	}
	t.Cleanup(func() { hostsHTTPClientFn = origHTTP })

	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://hk-loom2.tail1234.ts.net", HostID: idLoom2},
			{URL: "https://deadbox.tail1234.ts.net"},
		},
		Cache: map[string]hosts.CacheEntry{
			idLoom2: {Name: "loom2"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Single reachable host with drift exits 0.
	outOK, _, err := execHosts(t, "hosts", "check", "loom2")
	if err != nil {
		t.Fatalf("check loom2 error = %v", err)
	}
	if !strings.Contains(outOK, "reachable") || !strings.Contains(outOK, "v4.0.0") || !strings.Contains(outOK, "yes -> https://corp.example.com") {
		t.Errorf("check loom2 table:\n%s", outOK)
	}

	// All hosts with one unreachable -> exits 1 and emits verdict-bearing JSON envelope.
	outJSON, _, err := execHosts(t, "hosts", "check", "--json")
	if exitCode(err) != 1 {
		t.Fatalf("check all --json exit = %d, want 1 (err=%v)", exitCode(err), err)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Reachable   int                 `json:"reachable"`
			Unreachable int                 `json:"unreachable"`
			Results     []hosts.CheckResult `json:"results"`
		} `json:"result"`
		Error envelopeError `json:"error"`
	}
	if jerr := json.Unmarshal([]byte(outJSON), &env); jerr != nil {
		t.Fatalf("unmarshal verdict envelope: %v (%s)", jerr, outJSON)
	}
	if env.OK || env.Result.Reachable != 1 || env.Result.Unreachable != 1 || len(env.Result.Results) != 2 || env.Error.Code != "operational" {
		t.Errorf("verdict envelope = %+v", env)
	}

	// Unknown name -> exit 2 usage error.
	if _, _, err := execHosts(t, "hosts", "check", "ghost"); exitCode(err) != exitUsage {
		t.Errorf("check unknown exit = %d, want %d", exitCode(err), exitUsage)
	}
}

type cliRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cliRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHostsCheck_AutoSwitchAndQuietChatter(t *testing.T) {
	const idLoom2 = "host_222222222222"
	hostsPath := withHostsStores(t, hosts.HealthInfo{}, false)
	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://loom2.tail1234.ts.net", HostID: idLoom2},
		},
	}); err != nil {
		t.Fatal(err)
	}

	origHTTP := hostsHTTPClientFn
	hostsHTTPClientFn = func() *http.Client {
		return &http.Client{
			Transport: cliRoundTripFunc(func(r *http.Request) (*http.Response, error) {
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
	}
	t.Cleanup(func() { hostsHTTPClientFn = origHTTP })

	// First run: auto-switches in place after verifying same host_id.
	stdout, stderr, err := execHosts(t, "hosts", "check")
	if err != nil {
		t.Fatalf("hosts check error = %v", err)
	}
	if !strings.Contains(stdout, "updated") || !strings.Contains(stdout, "https://hk-loom2.tail1234.ts.net") {
		t.Errorf("stdout missing updated URL:\n%s", stdout)
	}
	if !strings.Contains(stderr, idLoom2+": updated url -> https://hk-loom2.tail1234.ts.net (was https://loom2.tail1234.ts.net)") {
		t.Errorf("stderr missing chatter:\n%s", stderr)
	}

	// Reset and verify --quiet suppresses chatter while still persisting.
	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://loom2.tail1234.ts.net", HostID: idLoom2},
		},
	}); err != nil {
		t.Fatal(err)
	}
	stdoutQ, stderrQ, err := execHosts(t, "hosts", "check", "--quiet")
	if err != nil {
		t.Fatalf("hosts check --quiet error = %v", err)
	}
	if stderrQ != "" || !strings.Contains(stdoutQ, "https://hk-loom2.tail1234.ts.net") {
		t.Errorf("quiet output stdout=%q stderr=%q", stdoutQ, stderrQ)
	}

	// Reset and verify --json emits autoSwitched + previousUrl.
	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{
			{URL: "https://loom2.tail1234.ts.net", HostID: idLoom2},
		},
	}); err != nil {
		t.Fatal(err)
	}
	stdoutJ, _, err := execHosts(t, "hosts", "check", "--json")
	if err != nil {
		t.Fatalf("hosts check --json error = %v", err)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Results []hosts.CheckResult `json:"results"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdoutJ), &env); err != nil {
		t.Fatalf("unmarshal json: %v (%s)", err, stdoutJ)
	}
	if !env.OK || len(env.Result.Results) != 1 || !env.Result.Results[0].AutoSwitched ||
		env.Result.Results[0].PreviousURL != "https://loom2.tail1234.ts.net" ||
		env.Result.Results[0].URL != "https://hk-loom2.tail1234.ts.net" {
		t.Errorf("json envelope = %+v", env)
	}
}

func TestHostsUpdateURLAndReplaceIdentityCLI(t *testing.T) {
	const (
		idOld      = "host_111111111111"
		idReplaced = "host_222222222222"
	)
	hostsPath := withHostsStores(t, hosts.HealthInfo{}, false)
	if err := hosts.Save(hostsPath, hosts.File{
		DefaultHost: idOld,
		Hosts:       []hosts.Host{{URL: "https://old.tail1234.ts.net", HostID: idOld}},
		Cache:       map[string]hosts.CacheEntry{idOld: {Name: "Build", InstanceColor: "blue-3"}},
	}); err != nil {
		t.Fatal(err)
	}

	origHTTP := hostsHTTPClientFn
	hostsHTTPClientFn = func() *http.Client {
		return &http.Client{
			Transport: cliRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "new-same.tail1234.ts.net":
					body := `{"status":"ok","host_id":"` + idOld + `","hostname":"build","instanceName":"Build","instanceColor":"blue-3"}`
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				case "new-other.tail1234.ts.net":
					body := `{"status":"ok","host_id":"` + idReplaced + `","hostname":"other","instanceName":"Other"}`
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				case "old.tail1234.ts.net":
					body := `{"status":"ok","host_id":"` + idReplaced + `","hostname":"rebuilt","instanceName":"Rebuilt","instanceColor":"green-2"}`
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				default:
					return nil, errors.New("unreachable")
				}
			}),
		}
	}
	t.Cleanup(func() { hostsHTTPClientFn = origHTTP })

	// Reject explicit URL change when target reports a different host_id.
	if _, _, err := execHosts(t, "hosts", "update-url", idOld, "https://new-other.tail1234.ts.net"); err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("update-url mismatch err = %v, want identity mismatch", err)
	}

	// Accept explicit URL change when target reports exact same host_id.
	outUpd, _, err := execHosts(t, "hosts", "update-url", idOld, "https://new-same.tail1234.ts.net", "--json")
	if err != nil {
		t.Fatalf("update-url same host err = %v", err)
	}
	assertEnvelopeResult(t, outUpd, map[string]any{
		"hostId":        idOld,
		"name":          "Build",
		"instanceColor": "blue-3",
		"previousUrl":   "https://old.tail1234.ts.net",
		"url":           "https://new-same.tail1234.ts.net",
		"transport":     "tailnet",
	})

	// Explicit identity replacement after check detects mismatch: clears default_host!
	if err := hosts.Save(hostsPath, hosts.File{
		DefaultHost: idOld,
		Hosts:       []hosts.Host{{URL: "https://old.tail1234.ts.net", HostID: idOld}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execHosts(t, "hosts", "check"); exitCode(err) != 1 {
		t.Fatalf("check with identity mismatch exit = %d, want 1", exitCode(err))
	}
	outRep, _, err := execHosts(t, "hosts", "replace-identity", "https://old.tail1234.ts.net", "--confirm", idReplaced, "--json")
	if err != nil {
		t.Fatalf("replace-identity err = %v", err)
	}
	assertEnvelopeResult(t, outRep, map[string]any{
		"url":            "https://old.tail1234.ts.net",
		"previousHostId": idOld,
		"hostId":         idReplaced,
		"name":           "Rebuilt",
		"instanceColor":  "green-2",
		"clearedDefault": true,
	})
}

func TestHostsLink_FlowDaemonAutoStartTailscalePollingQuietJSONAndUsage(t *testing.T) {
	origAuto := hostsLinkAutostartFn
	hostsLinkAutostartFn = func(context.Context) error { return nil }
	t.Cleanup(func() { hostsLinkAutostartFn = origAuto })

	t.Run("invalid args exit 2 before daemon start or HTTP calls", func(t *testing.T) {
		daemonCalls := 0
		origStart := hostsLinkDaemonStartFn
		hostsLinkDaemonStartFn = func(context.Context, string) error {
			daemonCalls++
			return nil
		}
		t.Cleanup(func() { hostsLinkDaemonStartFn = origStart })

		withHostsStores(t, hosts.HealthInfo{}, false)

		for _, args := range [][]string{
			{"hosts", "link", "ssh://bad"},
			{"hosts", "link", "https://hk-peer.tail1234.ts.net", "--name", "-bad"},
			{"hosts", "link", "https://hk-peer.tail1234.ts.net", "--timeout", "0s"},
		} {
			if _, _, err := execHosts(t, args...); exitCode(err) != exitUsage {
				t.Errorf("%v exit = %d, want %d", args, exitCode(err), exitUsage)
			}
		}
		if daemonCalls != 0 {
			t.Errorf("daemonCalls = %d, want 0", daemonCalls)
		}
	})

	t.Run("auto-starts daemon, enables Tailscale, polls to ready, and links", func(t *testing.T) {
		var statusSeq []tailnet.Status
		statusIdx := 0
		settingsEnabled := false
		var linkPayload struct {
			PeerURL string `json:"peerUrl"`
			Name    string `json:"name"`
			OneWay  bool   `json:"oneWay"`
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
				idx := statusIdx
				if idx >= len(statusSeq) {
					idx = len(statusSeq) - 1
				}
				statusIdx++
				_ = json.NewEncoder(w).Encode(statusSeq[idx])
			case r.Method == http.MethodPost && r.URL.Path == "/api/settings":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if v, ok := body["tailscale.enabled"].(bool); ok && v {
					settingsEnabled = true
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			case r.Method == http.MethodPost && r.URL.Path == "/api/hosts/link":
				_ = json.NewDecoder(r.Body).Decode(&linkPayload)
				_ = json.NewEncoder(w).Encode(hostsLinkJSONResult{
					SelfURL:  "https://hk-newbox.tail1234.ts.net",
					SelfName: "newbox",
					PeerURL:  linkPayload.PeerURL,
					PeerName: "loom2",
					Mutual:   !linkPayload.OneWay,
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		statusSeq = []tailnet.Status{
			{State: tailnet.StateOff, Enabled: false},
			{State: tailnet.StateNeedsLogin, Enabled: true, AuthURL: "https://login.tailscale.com/a/link123"},
			{State: tailnet.StateNeedsLogin, Enabled: true, AuthURL: "https://login.tailscale.com/a/link123"},
			{State: tailnet.StateWaitingCert, Enabled: true},
			{State: tailnet.StateReady, Enabled: true, URL: "https://hk-newbox.tail1234.ts.net", CanonicalURL: "https://hk-newbox.tail1234.ts.net"},
		}

		origOrigin := tailscaleOriginFn
		origPoll := tailscalePollInterval
		origSelf := selfHealthFn
		origStart := hostsLinkDaemonStartFn
		tailscaleOriginFn = func(context.Context) string { return srv.URL }
		tailscalePollInterval = 5 * time.Millisecond
		daemonRunning := false
		startCalls := 0
		selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
			return hosts.HealthInfo{}, daemonRunning
		}
		hostsLinkDaemonStartFn = func(_ context.Context, origin string) error {
			startCalls++
			if origin != srv.URL {
				return fmt.Errorf("unexpected origin %q", origin)
			}
			daemonRunning = true
			return nil
		}
		t.Cleanup(func() {
			tailscaleOriginFn = origOrigin
			tailscalePollInterval = origPoll
			selfHealthFn = origSelf
			hostsLinkDaemonStartFn = origStart
		})

		stdout, stderr, err := execHosts(t, "hosts", "link", "https://hk-loom2.tail1234.ts.net/extra")
		if err != nil {
			t.Fatalf("hosts link error = %v (stderr=%q)", err, stderr)
		}
		if startCalls != 1 || !settingsEnabled {
			t.Errorf("startCalls=%d settingsEnabled=%v, want 1 and true", startCalls, settingsEnabled)
		}
		if linkPayload.PeerURL != "https://hk-loom2.tail1234.ts.net" || linkPayload.OneWay {
			t.Errorf("linkPayload = %+v", linkPayload)
		}
		if stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("stdout = %q, want bare self canonical URL", stdout)
		}
		if strings.Count(stderr, "https://login.tailscale.com/a/link123") != 1 {
			t.Errorf("expected login URL streamed once to stderr, got:\n%s", stderr)
		}
		if !strings.Contains(stderr, "Waiting for HTTPS certificate") || !strings.Contains(stderr, "Linked https://hk-newbox.tail1234.ts.net") {
			t.Errorf("stderr missing expected progress:\n%s", stderr)
		}
	})

	t.Run("already ready skips settings enable and honors -q and --json", func(t *testing.T) {
		settingsCalls := 0
		var gotReq struct {
			PeerURL string `json:"peerUrl"`
			Name    string `json:"name"`
			OneWay  bool   `json:"oneWay"`
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
				_ = json.NewEncoder(w).Encode(tailnet.Status{
					State:        tailnet.StateReady,
					Enabled:      true,
					URL:          "https://hk-newbox.tail1234.ts.net",
					CanonicalURL: "https://hk-newbox.tail1234.ts.net",
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/settings":
				settingsCalls++
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			case r.Method == http.MethodPost && r.URL.Path == "/api/hosts/link":
				_ = json.NewDecoder(r.Body).Decode(&gotReq)
				_ = json.NewEncoder(w).Encode(hostsLinkJSONResult{
					SelfURL:  "https://hk-newbox.tail1234.ts.net",
					SelfName: gotReq.Name,
					PeerURL:  gotReq.PeerURL,
					Mutual:   !gotReq.OneWay,
				})
			}
		}))
		defer srv.Close()

		origOrigin := tailscaleOriginFn
		origSelf := selfHealthFn
		tailscaleOriginFn = func(context.Context) string { return srv.URL }
		selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
			return hosts.HealthInfo{Status: "ok"}, true
		}
		t.Cleanup(func() {
			tailscaleOriginFn = origOrigin
			selfHealthFn = origSelf
		})

		stdoutQ, stderrQ, err := execHosts(t, "hosts", "link", "https://hk-loom2.tail1234.ts.net", "-q")
		if err != nil {
			t.Fatalf("hosts link -q error = %v", err)
		}
		if stdoutQ != "https://hk-newbox.tail1234.ts.net\n" || stderrQ != "" {
			t.Errorf("-q stdout=%q stderr=%q", stdoutQ, stderrQ)
		}
		if settingsCalls != 0 {
			t.Errorf("settingsCalls = %d, want 0 when already ready", settingsCalls)
		}

		stdoutJ, _, err := execHosts(t, "hosts", "link", "https://hk-loom2.tail1234.ts.net", "--name", "custom-box", "--one-way", "--json")
		if err != nil {
			t.Fatalf("hosts link --json error = %v", err)
		}
		if gotReq.Name != "custom-box" || !gotReq.OneWay {
			t.Errorf("gotReq = %+v", gotReq)
		}
		assertEnvelopeResult(t, stdoutJ, map[string]any{
			"selfUrl":         "https://hk-newbox.tail1234.ts.net",
			"selfName":        "custom-box",
			"peerUrl":         "https://hk-loom2.tail1234.ts.net",
			"linked":          true,
			"mutual":          false,
			"existingOnPeer":  false,
			"existingLocally": false,
		})
	})

	t.Run("already enabled without canonicalUrl skips redundant settings POST and polls to ready", func(t *testing.T) {
		settingsCalls := 0
		statusCalls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
				statusCalls++
				if statusCalls <= 2 {
					_ = json.NewEncoder(w).Encode(tailnet.Status{
						State:   tailnet.StateWaitingCert,
						Enabled: true,
					})
					return
				}
				_ = json.NewEncoder(w).Encode(tailnet.Status{
					State:        tailnet.StateReady,
					Enabled:      true,
					URL:          "https://hk-newbox.tail1234.ts.net",
					CanonicalURL: "https://hk-newbox.tail1234.ts.net",
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/settings":
				settingsCalls++
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			case r.Method == http.MethodPost && r.URL.Path == "/api/hosts/link":
				_ = json.NewEncoder(w).Encode(hostsLinkJSONResult{
					SelfURL:  "https://hk-newbox.tail1234.ts.net",
					SelfName: "newbox",
					PeerURL:  "https://hk-loom2.tail1234.ts.net",
					Mutual:   true,
				})
			}
		}))
		defer srv.Close()

		origOrigin := tailscaleOriginFn
		origPoll := tailscalePollInterval
		origSelf := selfHealthFn
		tailscaleOriginFn = func(context.Context) string { return srv.URL }
		tailscalePollInterval = 5 * time.Millisecond
		selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
			return hosts.HealthInfo{Status: "ok"}, true
		}
		t.Cleanup(func() {
			tailscaleOriginFn = origOrigin
			tailscalePollInterval = origPoll
			selfHealthFn = origSelf
		})

		stdout, stderr, err := execHosts(t, "hosts", "link", "https://hk-loom2.tail1234.ts.net")
		if err != nil {
			t.Fatalf("hosts link error = %v (stderr=%q)", err, stderr)
		}
		if settingsCalls != 0 {
			t.Errorf("settingsCalls = %d, want 0 when tailscale already enabled", settingsCalls)
		}
		if strings.Contains(stderr, "Enabling built-in Tailscale") {
			t.Errorf("stderr unexpectedly logged enabling message:\n%s", stderr)
		}
		if stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("stdout = %q, want self canonical URL", stdout)
		}
	})

	t.Run("accepts scheme-less *.ts.net peer hostname and rejects bare non-ts.net", func(t *testing.T) {
		var gotPeerURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
				_ = json.NewEncoder(w).Encode(tailnet.Status{
					State:        tailnet.StateReady,
					Enabled:      true,
					URL:          "https://hk-newbox.tail1234.ts.net",
					CanonicalURL: "https://hk-newbox.tail1234.ts.net",
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/hosts/link":
				var body struct {
					PeerURL string `json:"peerUrl"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				gotPeerURL = body.PeerURL
				_ = json.NewEncoder(w).Encode(hostsLinkJSONResult{
					SelfURL:  "https://hk-newbox.tail1234.ts.net",
					SelfName: "newbox",
					PeerURL:  body.PeerURL,
					PeerName: "loom2",
					Mutual:   true,
				})
			}
		}))
		defer srv.Close()

		origOrigin := tailscaleOriginFn
		origSelf := selfHealthFn
		tailscaleOriginFn = func(context.Context) string { return srv.URL }
		selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
			return hosts.HealthInfo{Status: "ok"}, true
		}
		t.Cleanup(func() {
			tailscaleOriginFn = origOrigin
			selfHealthFn = origSelf
		})

		stdout, stderr, err := execHosts(t, "hosts", "link", "HK-Loom2.tail1234.ts.net")
		if err != nil {
			t.Fatalf("hosts link bare ts.net error = %v (stderr=%q)", err, stderr)
		}
		if gotPeerURL != "https://hk-loom2.tail1234.ts.net" {
			t.Errorf("forwarded peerUrl = %q, want https://hk-loom2.tail1234.ts.net", gotPeerURL)
		}
		if stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("stdout = %q, want self canonical URL", stdout)
		}

		_, _, badErr := execHosts(t, "hosts", "link", "example.com")
		if exitCode(badErr) != exitUsage {
			t.Errorf("bare non-ts.net exit = %d (err=%v), want %d", exitCode(badErr), badErr, exitUsage)
		}
	})
}

func TestHostsLink_AutostartBestEffort(t *testing.T) {
	newLinkServer := func(t *testing.T, linkCalled *int) *httptest.Server {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
				_ = json.NewEncoder(w).Encode(tailnet.Status{
					State:        tailnet.StateReady,
					Enabled:      true,
					URL:          "https://hk-newbox.tail1234.ts.net",
					CanonicalURL: "https://hk-newbox.tail1234.ts.net",
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/hosts/link":
				*linkCalled++
				_ = json.NewEncoder(w).Encode(hostsLinkJSONResult{
					SelfURL:  "https://hk-newbox.tail1234.ts.net",
					SelfName: "newbox",
					PeerURL:  "https://hk-loom2.tail1234.ts.net",
					PeerName: "loom2",
					Mutual:   true,
				})
			default:
				http.NotFound(w, r)
			}
		}))
		origOrigin := tailscaleOriginFn
		origSelf := selfHealthFn
		tailscaleOriginFn = func(context.Context) string { return srv.URL }
		selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
			return hosts.HealthInfo{Status: "ok"}, true
		}
		t.Cleanup(func() {
			srv.Close()
			tailscaleOriginFn = origOrigin
			selfHealthFn = origSelf
		})
		return srv
	}

	t.Run("skips Install when OS supervision already registered", func(t *testing.T) {
		var linkCalled int
		newLinkServer(t, &linkCalled)
		fs := &fakeSupervisor{
			status: autostart.SuperviseStatus{
				Platform:   "linux",
				Registered: true,
				Enabled:    true,
			},
		}
		withFakeSupervisor(t, fs)

		stdout, stderr, err := execHosts(t, "hosts", "link", "hk-loom2.tail1234.ts.net")
		if err != nil {
			t.Fatalf("hosts link err = %v (stderr=%q)", err, stderr)
		}
		if len(fs.installOpts) != 0 {
			t.Errorf("Install called %d times, want 0 when already registered", len(fs.installOpts))
		}
		if linkCalled != 1 || stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("linkCalled=%d stdout=%q", linkCalled, stdout)
		}
		if strings.Contains(stderr, "supervision") {
			t.Errorf("unexpected supervision note on stderr: %q", stderr)
		}
	})

	t.Run("enables OS supervision when unregistered", func(t *testing.T) {
		var linkCalled int
		newLinkServer(t, &linkCalled)
		fs := &fakeSupervisor{
			status: autostart.SuperviseStatus{Platform: "linux", Registered: false},
			result: autostart.SuperviseResult{Changed: true},
		}
		withFakeSupervisor(t, fs)

		stdout, stderr, err := execHosts(t, "hosts", "link", "hk-loom2.tail1234.ts.net")
		if err != nil {
			t.Fatalf("hosts link err = %v (stderr=%q)", err, stderr)
		}
		if len(fs.installOpts) != 1 || fs.installOpts[0].Now {
			t.Errorf("installOpts = %+v, want single Install{Now: false}", fs.installOpts)
		}
		if linkCalled != 1 || stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("linkCalled=%d stdout=%q", linkCalled, stdout)
		}
		if strings.Contains(stderr, "Note: could not enable OS supervision") {
			t.Errorf("unexpected supervision warning: %q", stderr)
		}
	})

	t.Run("warns without failing when supervisor backend fails", func(t *testing.T) {
		var linkCalled int
		newLinkServer(t, &linkCalled)
		origBackend := superviseBackendFn
		superviseBackendFn = func() (autostart.SupervisorBackend, error) {
			return nil, errors.New("systemd user bus unavailable")
		}
		t.Cleanup(func() { superviseBackendFn = origBackend })

		stdout, stderr, err := execHosts(t, "hosts", "link", "hk-loom2.tail1234.ts.net")
		if err != nil {
			t.Fatalf("hosts link err = %v, want nil despite supervision failure", err)
		}
		if linkCalled != 1 || stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("linkCalled=%d stdout=%q", linkCalled, stdout)
		}
		if !strings.Contains(stderr, "Note: could not enable OS supervision for gridd (systemd user bus unavailable); run 'grid daemon supervise on' manually if needed.") {
			t.Errorf("stderr missing non-fatal supervision warning:\n%s", stderr)
		}

		// --quiet suppresses the non-fatal note while still linking.
		stdoutQ, stderrQ, err := execHosts(t, "hosts", "link", "hk-loom2.tail1234.ts.net", "--quiet")
		if err != nil {
			t.Fatalf("hosts link --quiet err = %v", err)
		}
		if linkCalled != 2 || stdoutQ != "https://hk-newbox.tail1234.ts.net\n" || stderrQ != "" {
			t.Errorf("quiet linkCalled=%d stdout=%q stderr=%q", linkCalled, stdoutQ, stderrQ)
		}
	})
}

func TestHostsLink_NoAccessFallbackCompletion(t *testing.T) {
	newLinkMock := func(t *testing.T, handler http.HandlerFunc) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
				_ = json.NewEncoder(w).Encode(tailnet.Status{
					State:        tailnet.StateReady,
					Enabled:      true,
					URL:          "https://hk-newbox.tail1234.ts.net",
					CanonicalURL: "https://hk-newbox.tail1234.ts.net",
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/hosts/link":
				handler(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
		origOrigin := tailscaleOriginFn
		origSelf := selfHealthFn
		tailscaleOriginFn = func(context.Context) string { return srv.URL }
		selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
			return hosts.HealthInfo{Status: "ok"}, true
		}
		withFakeSupervisor(t, &fakeSupervisor{
			status: autostart.SuperviseStatus{Platform: "linux", Registered: true, Enabled: true},
		})
		t.Cleanup(func() {
			srv.Close()
			tailscaleOriginFn = origOrigin
			selfHealthFn = origSelf
		})
	}

	t.Run("peer_unreachable completes with exit 0, stdout URL, no-access note, fallback command, quiet, and JSON", func(t *testing.T) {
		newLinkMock(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":           "could not reach https://hk-macbook-pro.tail1234.ts.net/api/hosts/add (context deadline exceeded)",
				"code":            string(hosts.LinkFailurePeerUnreachable),
				"hint":            "This host may not have Tailscale ACL access to https://hk-macbook-pro.tail1234.ts.net.",
				"selfUrl":         "https://hk-newbox.tail1234.ts.net",
				"peerUrl":         "https://hk-macbook-pro.tail1234.ts.net",
				"fallbackCommand": "grid hosts add https://hk-newbox.tail1234.ts.net",
			})
		})

		stdout, stderr, err := execHosts(t, "hosts", "link", "hk-macbook-pro.tail1234.ts.net")
		if err != nil {
			t.Fatalf("expected exit 0 on peer_unreachable, got err=%v stderr=%q", err, stderr)
		}
		if stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("stdout = %q, want bare selfUrl", stdout)
		}
		for _, want := range []string{
			"✓ Grid is ready on this host (https://hk-newbox.tail1234.ts.net).",
			"no access",
			"Finish linking from the other machine:",
			"grid hosts add https://hk-newbox.tail1234.ts.net",
		} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr)
			}
		}

		// --quiet drops stderr chatter while keeping bare selfUrl on stdout.
		stdoutQ, stderrQ, err := execHosts(t, "hosts", "link", "hk-macbook-pro.tail1234.ts.net", "--quiet")
		if err != nil {
			t.Fatalf("expected exit 0 with --quiet, got err=%v", err)
		}
		if stdoutQ != "https://hk-newbox.tail1234.ts.net\n" || stderrQ != "" {
			t.Errorf("quiet stdout=%q stderr=%q", stdoutQ, stderrQ)
		}

		// --json returns ok: true with linked: false and fallback metadata.
		stdoutJ, stderrJ, err := execHosts(t, "hosts", "link", "hk-macbook-pro.tail1234.ts.net", "--json")
		if err != nil {
			t.Fatalf("expected exit 0 with --json, got err=%v stderr=%q", err, stderrJ)
		}
		var env struct {
			OK     bool                `json:"ok"`
			Result hostsLinkJSONResult `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdoutJ), &env); err != nil {
			t.Fatalf("decode json envelope: %v\nraw: %s", err, stdoutJ)
		}
		if !env.OK || env.Result.Linked || env.Result.Code != hosts.LinkFailurePeerUnreachable ||
			env.Result.SelfURL != "https://hk-newbox.tail1234.ts.net" ||
			env.Result.PeerURL != "https://hk-macbook-pro.tail1234.ts.net" ||
			env.Result.FallbackCommand != "grid hosts add https://hk-newbox.tail1234.ts.net" ||
			env.Result.Warning == "" {
			t.Errorf("unexpected JSON envelope: %+v", env)
		}
	})

	t.Run("peer_forbidden completes with exit 0, surfaces peer reason, and derives fallbackCommand when omitted", func(t *testing.T) {
		newLinkMock(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "forbidden: tailscale access restricted to node owner — Caller is a tagged Tailscale device.",
				"code":    string(hosts.LinkFailurePeerForbidden),
				"selfUrl": "https://hk-newbox.tail1234.ts.net",
				"peerUrl": "https://hk-macbook-pro.tail1234.ts.net",
			})
		})

		stdout, stderr, err := execHosts(t, "hosts", "link", "hk-macbook-pro.tail1234.ts.net", "--name", "ws-05")
		if err != nil {
			t.Fatalf("expected exit 0 on peer_forbidden, got err=%v stderr=%q", err, stderr)
		}
		if stdout != "https://hk-newbox.tail1234.ts.net\n" {
			t.Errorf("stdout = %q, want bare selfUrl", stdout)
		}
		for _, want := range []string{
			"✓ Grid is ready on this host (https://hk-newbox.tail1234.ts.net).",
			"access was denied by the peer",
			"Caller is a tagged Tailscale device.",
			"grid hosts add https://hk-newbox.tail1234.ts.net",
		} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr)
			}
		}
	})

	t.Run("200 OK JSON envelope sets linked: true", func(t *testing.T) {
		newLinkMock(t, func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"selfUrl":  "https://hk-newbox.tail1234.ts.net",
				"selfName": "newbox",
				"peerUrl":  "https://hk-loom2.tail1234.ts.net",
				"peerName": "loom2",
				"mutual":   true,
			})
		})
		stdoutJ, _, err := execHosts(t, "hosts", "link", "hk-loom2.tail1234.ts.net", "--json")
		if err != nil {
			t.Fatalf("hosts link --json err = %v", err)
		}
		var env struct {
			OK     bool                `json:"ok"`
			Result hostsLinkJSONResult `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdoutJ), &env); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		if !env.OK || !env.Result.Linked || !env.Result.Mutual {
			t.Errorf("unexpected 200 JSON envelope: %+v", env)
		}
	})

	t.Run("409, generic 502, unknown code, and missing selfUrl still fail with exit 1", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			body   map[string]string
		}{
			{"conflict 409", http.StatusConflict, map[string]string{"error": `a host named "ws" already exists`}},
			{"generic 502", http.StatusBadGateway, map[string]string{"error": "peer returned HTTP 500"}},
			{"unknown code 502", http.StatusBadGateway, map[string]string{"error": "boom", "code": "weird", "selfUrl": "https://hk-newbox.tail1234.ts.net"}},
			{"missing selfUrl 502", http.StatusBadGateway, map[string]string{"error": "boom", "code": string(hosts.LinkFailurePeerUnreachable)}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				newLinkMock(t, func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(tc.body)
				})
				_, stderr, err := execHosts(t, "hosts", "link", "hk-loom2.tail1234.ts.net")
				if err == nil {
					t.Fatalf("expected error for %s, got nil (stderr=%q)", tc.name, stderr)
				}
				if strings.Contains(stderr, "Finish linking from the other machine") {
					t.Errorf("unexpected fallback message for %s:\n%s", tc.name, stderr)
				}
			})
		}
	})
}

func TestHostsDefault_StandaloneSetInspectClearAndDangling(t *testing.T) {
	// Standalone machine: empty PATH (no tmux/gmux/wt), no local server, isolated GRID_CONFIG_DIR.
	configDir := t.TempDir()
	t.Setenv("GRID_CONFIG_DIR", configDir)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TMUX", "")

	origSelf := selfHealthFn
	selfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) {
		return hosts.HealthInfo{}, false
	}
	t.Cleanup(func() { selfHealthFn = origSelf })

	// 1. Inspect when unset -> local mode.
	out, _, err := execHosts(t, "hosts", "default")
	if err != nil || !strings.Contains(out, "No default host configured") {
		t.Fatalf("unset inspect = (%q, %v)", out, err)
	}
	outJSON, _, err := execHosts(t, "hosts", "default", "--json")
	if err != nil {
		t.Fatalf("unset inspect --json err = %v", err)
	}
	assertEnvelopeResult(t, outJSON, map[string]any{
		"defaultHost": "",
		"mode":        "local",
		"dangling":    false,
	})

	// 2. Setting unknown host exits 2.
	_, _, err = execHosts(t, "hosts", "default", "missing")
	if exitCode(err) != exitUsage {
		t.Fatalf("unknown default err = %v (exit %d), want exit 2", err, exitCode(err))
	}

	// 3. Combining <host> and --clear exits 2.
	if _, _, err := execHosts(t, "hosts", "default", "vm1", "--clear"); exitCode(err) != exitUsage {
		t.Fatalf("name + --clear exit = %d, want 2", exitCode(err))
	}

	// 4. Register host offline with --no-probe -> unverified cannot be set as default!
	if _, _, err := execHosts(t, "hosts", "add", "https://vm1.tail1234.ts.net", "--no-probe"); err != nil {
		t.Fatalf("standalone offline add err = %v", err)
	}
	if _, _, err := execHosts(t, "hosts", "default", "https://vm1.tail1234.ts.net"); exitCode(err) != exitUsage {
		t.Fatalf("setting unverified default exit = %d, want 2 (err=%v)", exitCode(err), err)
	}

	// Verify host and set default by verified host_id (or unambiguous label).
	const idVM1 = "host_y8m4k2qx7n3p"
	yamlPath := filepath.Join(configDir, hosts.FileName)
	if _, _, err := hosts.UpsertVerified(yamlPath, "https://vm1.tail1234.ts.net", idVM1, hosts.CacheEntry{Name: "VM 1", InstanceColor: "blue-3"}); err != nil {
		t.Fatal(err)
	}
	setOut, _, err := execHosts(t, "hosts", "default", idVM1, "--json")
	if err != nil {
		t.Fatalf("default set err = %v", err)
	}
	assertEnvelopeResult(t, setOut, map[string]any{
		"defaultHost": idVM1,
		"hostId":      idVM1,
		"name":        "VM 1",
		"url":         "https://vm1.tail1234.ts.net",
		"transport":   "tailnet",
		"mode":        "remote",
	})

	// 5. Inspect set default.
	inspOut, _, err := execHosts(t, "hosts", "default")
	if err != nil || !strings.Contains(inspOut, idVM1) || !strings.Contains(inspOut, "https://vm1.tail1234.ts.net") {
		t.Fatalf("inspect set = (%q, %v)", inspOut, err)
	}

	// 6. List shows default marker.
	listOut, _, err := execHosts(t, "hosts", "list")
	if err != nil || !strings.Contains(listOut, idVM1+" *") {
		t.Fatalf("list with default = (%q, %v)", listOut, err)
	}

	// 7. Removing default host clears default_host and notifies stderr.
	_, rmErr, err := execHosts(t, "hosts", "remove", idVM1)
	if err != nil || !strings.Contains(rmErr, "Cleared default_host") {
		t.Fatalf("remove default stderr = %q, err = %v", rmErr, err)
	}
	inspAfterRm, _, err := execHosts(t, "hosts", "default")
	if err != nil || !strings.Contains(inspAfterRm, "No default host configured") {
		t.Fatalf("inspect after remove = (%q, %v)", inspAfterRm, err)
	}

	// 8. Hand-edited dangling default_host is inspectable and clearable.
	const ghostID = "host_999999999999"
	if err := hosts.Save(yamlPath, hosts.File{
		DefaultHost: ghostID,
		Hosts:       []hosts.Host{{URL: "https://vm2.tail1234.ts.net", HostID: "host_222222222222"}},
	}); err != nil {
		t.Fatal(err)
	}
	dangOut, dangErr, err := execHosts(t, "hosts", "default")
	if err != nil || !strings.Contains(dangErr, "Warning:") || !strings.Contains(dangOut, ghostID+" (missing from hosts.yaml)") {
		t.Fatalf("dangling inspect = (%q, %q, %v)", dangOut, dangErr, err)
	}
	clrOut, _, err := execHosts(t, "hosts", "default", "--clear", "--json")
	if err != nil {
		t.Fatalf("dangling clear err = %v", err)
	}
	assertEnvelopeResult(t, clrOut, map[string]any{
		"defaultHost": "",
		"mode":        "local",
		"cleared":     true,
	})

	// 9. Idempotent --clear when already unset.
	clrAgain, _, err := execHosts(t, "hosts", "default", "--clear", "--json")
	if err != nil {
		t.Fatalf("idempotent clear err = %v", err)
	}
	assertEnvelopeResult(t, clrAgain, map[string]any{
		"defaultHost": "",
		"mode":        "local",
		"cleared":     false,
	})
}
