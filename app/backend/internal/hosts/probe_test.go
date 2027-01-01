package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testHostIDAlpha = "host_111111111111"
	testHostIDBeta  = "host_222222222222"
	testHostIDGamma = "host_333333333333"
)

func TestProbe_SuccessAndNormalization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "ok",
			"host_id":       testHostIDAlpha,
			"hostname":      "loom2.local",
			"instanceName":  "Loom 2",
			"instanceColor": "teal-2",
			"canonicalUrl":  "HTTPS://HK-LOOM2.tail1234.ts.net:443/extra",
			"version":       "v3.25.0",
			"os":            "linux",
			"tunnel":        6123,
			"serverMode":    "headless",
			"api": map[string]any{
				"current": 2,
				"min":     2,
				"max":     2,
				"header":  "X-Grid-Api-Version",
			},
			"host": map[string]any{
				"id":            testHostIDAlpha,
				"hostname":      "loom2.local",
				"os":            "linux",
				"arch":          "amd64",
				"instanceName":  "Loom 2",
				"instanceColor": "teal-2",
			},
		})
	}))
	defer srv.Close()

	info, _, err := Probe(t.Context(), srv.Client(), srv.URL+"/ignored/path")
	if err != nil {
		t.Fatalf("Probe() error = %v", err)
	}
	id, err := info.VerifiedHostID()
	if err != nil || id != testHostIDAlpha {
		t.Fatalf("VerifiedHostID() = (%q, %v), want %q", id, err, testHostIDAlpha)
	}
	if info.DisplayName() != "Loom 2" || info.DisplayColor() != "teal-2" {
		t.Errorf("Display = (%q, %q), want (Loom 2, teal-2)", info.DisplayName(), info.DisplayColor())
	}
	if info.CanonicalURL != "https://hk-loom2.tail1234.ts.net" {
		t.Errorf("CanonicalURL = %q, want normalized origin", info.CanonicalURL)
	}
}

func TestProbe_DropsInvalidCanonicalURLAndRefusesRedirectsAndBadResponses(t *testing.T) {
	t.Run("drops invalid canonicalUrl", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":       "ok",
				"hostname":     "loom2",
				"canonicalUrl": "https://user:pass@evil.ts.net",
			})
		}))
		defer srv.Close()

		info, _, err := Probe(t.Context(), srv.Client(), srv.URL)
		if err != nil {
			t.Fatalf("Probe() error = %v", err)
		}
		if info.CanonicalURL != "" {
			t.Errorf("CanonicalURL = %q, want cleared invalid value", info.CanonicalURL)
		}
	})

	t.Run("refuses redirects", func(t *testing.T) {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"ok","hostname":"target"}`))
		}))
		defer target.Close()

		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/api/health", http.StatusFound)
		}))
		defer redir.Close()

		if _, _, err := Probe(t.Context(), redir.Client(), redir.URL); err == nil {
			t.Error("Probe() followed redirect, want error")
		}
	})

	t.Run("rejects non-ok status and non-200 HTTP", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"degraded"}`))
		}))
		defer srv.Close()
		if _, _, err := Probe(t.Context(), srv.Client(), srv.URL); err == nil {
			t.Error("Probe(degraded) = nil error, want error")
		}

		srv503 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv503.Close()
		if _, _, err := Probe(t.Context(), srv503.Client(), srv503.URL); err == nil {
			t.Error("Probe(503) = nil error, want error")
		}
	})

	t.Run("enforces 64 KiB body cap", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"ok","hostname":"` + strings.Repeat("a", maxProbeBodyBytes+100) + `"}`))
		}))
		defer srv.Close()
		if _, _, err := Probe(t.Context(), srv.Client(), srv.URL); err == nil || !strings.Contains(err.Error(), "exceeded") {
			t.Errorf("Probe(oversized) error = %v, want size-cap error", err)
		}
	})

	t.Run("respects caller context cancellation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer srv.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, _, err := Probe(ctx, srv.Client(), srv.URL); err == nil {
			t.Error("Probe(canceled) = nil error, want timeout error")
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(b))),
	}
}

func TestProbeAndVerifyCanonical(t *testing.T) {
	t.Run("adopts advertised canonical HTTPS origin only after confirming same host_id", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "alias.example.com":
					return jsonResponse(http.StatusOK, map[string]any{
						"status":       "ok",
						"host_id":      testHostIDAlpha,
						"hostname":     "build",
						"instanceName": "Build",
						"canonicalUrl": "https://grid-build.tail1234.ts.net",
					}), nil
				case "grid-build.tail1234.ts.net":
					return jsonResponse(http.StatusOK, map[string]any{
						"status":        "ok",
						"host_id":       testHostIDAlpha,
						"hostname":      "build",
						"instanceName":  "Build",
						"instanceColor": "blue-3",
						"canonicalUrl":  "https://grid-build.tail1234.ts.net",
					}), nil
				default:
					return nil, errors.New("unexpected host")
				}
			}),
		}

		res, err := ProbeAndVerifyCanonical(t.Context(), client, "https://alias.example.com")
		if err != nil {
			t.Fatalf("ProbeAndVerifyCanonical() error = %v", err)
		}
		if res.Origin != "https://grid-build.tail1234.ts.net" || !res.AdoptedCanon || res.HostID != testHostIDAlpha || res.Cache.InstanceColor != "blue-3" {
			t.Errorf("res = %+v", res)
		}
	})

	t.Run("rejects advertised canonical origin reporting a different host_id", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "alias.example.com":
					return jsonResponse(http.StatusOK, map[string]any{
						"status":       "ok",
						"host_id":      testHostIDAlpha,
						"hostname":     "build",
						"canonicalUrl": "https://other.tail1234.ts.net",
					}), nil
				case "other.tail1234.ts.net":
					return jsonResponse(http.StatusOK, map[string]any{
						"status":   "ok",
						"host_id":  testHostIDBeta,
						"hostname": "other",
					}), nil
				default:
					return nil, errors.New("unexpected host")
				}
			}),
		}

		if _, err := ProbeAndVerifyCanonical(t.Context(), client, "https://alias.example.com"); !errors.Is(err, ErrIdentityMismatch) {
			t.Fatalf("err = %v, want ErrIdentityMismatch", err)
		}
	})
}

func TestVerifyAndUpdateURL(t *testing.T) {
	t.Run("accepts explicit URL change only when new URL reports exact same host_id", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "hosts.yaml")
		if err := Save(path, File{
			Version:     StoreVersion,
			DefaultHost: testHostIDAlpha,
			Hosts: []Host{
				{URL: "https://old.tail1234.ts.net", HostID: testHostIDAlpha},
				{URL: "https://stage.tail1234.ts.net", HostID: testHostIDBeta},
			},
			Cache: map[string]CacheEntry{
				testHostIDAlpha: {Name: "Build", InstanceColor: "blue-3"},
			},
		}); err != nil {
			t.Fatalf("Save: %v", err)
		}

		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "new.tail1234.ts.net":
					return jsonResponse(http.StatusOK, map[string]any{
						"status":        "ok",
						"host_id":       testHostIDAlpha,
						"hostname":      "build-new",
						"instanceName":  "Build Renamed",
						"instanceColor": "",
					}), nil
				case "imposter.tail1234.ts.net":
					return jsonResponse(http.StatusOK, map[string]any{
						"status":   "ok",
						"host_id":  testHostIDGamma,
						"hostname": "imposter",
					}), nil
				default:
					return nil, errors.New("unreachable")
				}
			}),
		}

		// Reject imposter reporting different host_id; disk stays untouched.
		beforeBytes, _ := os.ReadFile(path)
		_, _, err := VerifyAndUpdateURL(t.Context(), client, path, Host{URL: "https://old.tail1234.ts.net", HostID: testHostIDAlpha}, "https://imposter.tail1234.ts.net", "", "", nil)
		if !errors.Is(err, ErrIdentityMismatch) {
			t.Fatalf("VerifyAndUpdateURL(imposter) err = %v, want ErrIdentityMismatch", err)
		}
		afterBad, _ := os.ReadFile(path)
		if string(afterBad) != string(beforeBytes) {
			t.Fatalf("imposter URL change mutated hosts.yaml")
		}

		// Reject remote HTTP.
		if _, _, err := VerifyAndUpdateURL(t.Context(), client, path, Host{URL: "https://old.tail1234.ts.net", HostID: testHostIDAlpha}, "http://10.0.0.5:6133", "", "", nil); err == nil {
			t.Fatal("VerifyAndUpdateURL(remote http) succeeded, want error")
		}

		// Accept same host_id; preserves order, default_host, and clears removed instance_color in cache.
		updated, cache, err := VerifyAndUpdateURL(t.Context(), client, path, Host{URL: "https://old.tail1234.ts.net", HostID: testHostIDAlpha}, "https://new.tail1234.ts.net", "", "", nil)
		if err != nil {
			t.Fatalf("VerifyAndUpdateURL(same host) err = %v", err)
		}
		if updated.URL != "https://new.tail1234.ts.net" || updated.HostID != testHostIDAlpha || cache.Name != "Build Renamed" || cache.InstanceColor != "" {
			t.Errorf("updated=%+v cache=%+v", updated, cache)
		}
		loaded, _ := Load(path)
		if loaded.DefaultHost != testHostIDAlpha || loaded.Hosts[0].URL != "https://new.tail1234.ts.net" || loaded.Hosts[1].URL != "https://stage.tail1234.ts.net" {
			t.Errorf("loaded = %+v", loaded)
		}
		if loaded.Cache[testHostIDAlpha].InstanceColor != "" || loaded.Cache[testHostIDAlpha].Name != "Build Renamed" {
			t.Errorf("cache = %+v, want cleared color and updated name", loaded.Cache[testHostIDAlpha])
		}
	})
}

func TestCheckAll_OrderConcurrencyAndIdentityMismatch(t *testing.T) {
	if got := CheckAll(t.Context(), nil, nil, 0); len(got) != 0 || got == nil {
		t.Fatalf("CheckAll(empty) = %#v, want non-nil empty slice", got)
	}

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	track := func() func() {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		return func() { inFlight.Add(-1) }
	}

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			defer track()()
			switch r.URL.Host {
			case "a.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":       "ok",
					"host_id":      testHostIDAlpha,
					"hostname":     "a",
					"version":      "v4.0.0",
					"canonicalUrl": "https://a-new.tail1234.ts.net",
				}), nil
			case "b.tail1234.ts.net":
				return nil, errors.New("connection refused")
			case "c.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":   "ok",
					"host_id":  testHostIDGamma, // mismatch: expected Beta!
					"hostname": "imposter",
				}), nil
			default:
				return nil, errors.New("unexpected")
			}
		}),
	}

	targets := []CheckTarget{
		{HostID: testHostIDAlpha, Name: "a", URL: "https://a.tail1234.ts.net"},
		{HostID: "", Name: "b", URL: "https://b.tail1234.ts.net"},
		{HostID: testHostIDBeta, Name: "c", URL: "https://c.tail1234.ts.net"},
	}

	results := CheckAll(t.Context(), client, targets, 2)
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}
	if maxInFlight.Load() > 2 {
		t.Errorf("max concurrency = %d, want <= 2", maxInFlight.Load())
	}
	if !results[0].Reachable || !results[0].Verified || !results[0].Drift || results[0].IdentityMismatch {
		t.Errorf("results[0] = %+v", results[0])
	}
	if results[1].Reachable || results[1].Error == "" {
		t.Errorf("results[1] = %+v", results[1])
	}
	if !results[2].Reachable || !results[2].IdentityMismatch || results[2].Verified || results[2].ActualHostID != testHostIDGamma {
		t.Errorf("results[2] = %+v, want IdentityMismatch", results[2])
	}
}

func TestCheckAndRefresh_VerifiesOfflineRefreshesCacheBlocksMismatchAndGatesAutoSwitch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.yaml")
	if err := Save(path, File{
		Version: StoreVersion,
		Hosts: []Host{
			{URL: "https://offline.tail1234.ts.net"},                                 // unverified -> gets verified
			{URL: "https://loom-old.tail1234.ts.net", HostID: testHostIDAlpha},       // drifts to loom-new (same ID -> auto-switches)
			{URL: "https://hijack.tail1234.ts.net", HostID: testHostIDBeta},          // reports Gamma -> identity mismatch, never touched
			{URL: "https://drift-bad-id.tail1234.ts.net", HostID: testHostIDGamma},   // canonical reports different ID -> NO auto-switch
		},
		Cache: map[string]CacheEntry{
			testHostIDAlpha: {Name: "Stale Name", InstanceColor: "red-2"},
			testHostIDBeta:  {Name: "Beta", InstanceColor: "blue-3"},
		},
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	const hostOfflineID = "host_444444444444"
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "offline.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":        "ok",
					"host_id":       hostOfflineID,
					"hostname":      "offline-vm",
					"instanceName":  "Offline VM",
					"instanceColor": "green-2",
				}), nil
			case "loom-old.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":        "ok",
					"host_id":       testHostIDAlpha,
					"hostname":      "loom-new",
					"instanceName":  "Loom Fresh",
					"instanceColor": "",
					"canonicalUrl":  "https://loom-new.tail1234.ts.net",
				}), nil
			case "loom-new.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":        "ok",
					"host_id":       testHostIDAlpha,
					"hostname":      "loom-new",
					"instanceName":  "Loom Fresh",
					"instanceColor": "",
					"canonicalUrl":  "https://loom-new.tail1234.ts.net",
				}), nil
			case "hijack.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":       "ok",
					"host_id":      "host_999999999999",
					"hostname":     "hijacker",
					"instanceName": "Evil",
				}), nil
			case "drift-bad-id.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":       "ok",
					"host_id":      testHostIDGamma,
					"hostname":     "gamma",
					"canonicalUrl": "https://other-host.tail1234.ts.net",
				}), nil
			case "other-host.tail1234.ts.net":
				return jsonResponse(http.StatusOK, map[string]any{
					"status":   "ok",
					"host_id":  "host_888888888888",
					"hostname": "other",
				}), nil
			default:
				return nil, errors.New("unexpected host " + r.URL.Host)
			}
		}),
	}

	hf, _ := Load(path)
	var targets []CheckTarget
	for _, h := range hf.Hosts {
		targets = append(targets, CheckTarget{HostID: h.HostID, Name: hf.DisplayName(h), URL: h.URL})
	}

	results := CheckAndRefresh(t.Context(), client, path, targets, 4)

	// 0: offline verified
	if !results[0].Verified || results[0].HostID != hostOfflineID {
		t.Errorf("results[0] = %+v, want verified %s", results[0], hostOfflineID)
	}
	// 1: loom auto-switched & cleared color
	if !results[1].AutoSwitched || results[1].URL != "https://loom-new.tail1234.ts.net" || results[1].PreviousURL != "https://loom-old.tail1234.ts.net" || results[1].Drift {
		t.Errorf("results[1] = %+v, want auto-switched to loom-new", results[1])
	}
	// 2: hijack flagged IdentityMismatch
	if !results[2].IdentityMismatch || results[2].Verified {
		t.Errorf("results[2] = %+v, want IdentityMismatch", results[2])
	}
	// 3: canonical pointing at different host_id NOT auto-switched
	if results[3].AutoSwitched || !results[3].Drift || results[3].URL != "https://drift-bad-id.tail1234.ts.net" {
		t.Errorf("results[3] = %+v, want no auto-switch when canonical reports different host_id", results[3])
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load after CheckAndRefresh: %v", err)
	}
	if loaded.Hosts[0].HostID != hostOfflineID || loaded.Cache[hostOfflineID].Name != "Offline VM" {
		t.Errorf("offline entry not verified/cached: host=%+v cache=%+v", loaded.Hosts[0], loaded.Cache[hostOfflineID])
	}
	if loaded.Hosts[1].URL != "https://loom-new.tail1234.ts.net" || loaded.Cache[testHostIDAlpha].Name != "Loom Fresh" || loaded.Cache[testHostIDAlpha].InstanceColor != "" {
		t.Errorf("loom entry not updated/color-cleared: host=%+v cache=%+v", loaded.Hosts[1], loaded.Cache[testHostIDAlpha])
	}
	if loaded.Hosts[2].HostID != testHostIDBeta || loaded.Cache[testHostIDBeta].Name != "Beta" {
		t.Errorf("hijacked entry was silently modified: host=%+v cache=%+v", loaded.Hosts[2], loaded.Cache[testHostIDBeta])
	}
	if loaded.Hosts[3].URL != "https://drift-bad-id.tail1234.ts.net" {
		t.Errorf("bad-id canonical drift silently modified URL: %+v", loaded.Hosts[3])
	}
}
