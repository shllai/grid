package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"grid/api"
	"grid/internal/settings"
	"grid/internal/tailnet"

	"github.com/spf13/cobra"
)

func execTailscale(t *testing.T, stdin io.Reader, args ...string) (string, string, error) {
	t.Helper()
	root := &cobra.Command{Use: "hexokit", SilenceUsage: true, SilenceErrors: true}
	var q bool
	root.PersistentFlags().BoolVarP(&q, "quiet", "q", false, "")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return preRunError{usageError(err)}
	})
	root.AddCommand(newTailscaleCmd())

	var outBuf, errBuf bytes.Buffer
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	if stdin != nil {
		root.SetIn(stdin)
	}
	root.SetArgs(append([]string{"tailscale"}, args...))
	err := root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func stubTailscaleServer(t *testing.T, handler http.Handler) {
	t.Helper()
	srv := httptest.NewServer(handler)
	origClient := tailscaleHTTPClient
	origOrigin := tailscaleOriginFn
	origPoll := tailscalePollInterval
	tailscaleHTTPClient = srv.Client()
	tailscaleOriginFn = func(context.Context) string { return srv.URL }
	tailscalePollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		srv.Close()
		tailscaleHTTPClient = origClient
		tailscaleOriginFn = origOrigin
		tailscalePollInterval = origPoll
	})
}

func TestTailscaleOnProgressionAndCertGatedReadiness(t *testing.T) {
	var gotPatch map[string]any
	var pollCount atomic.Int32

	states := []tailnet.Status{
		{State: tailnet.StateStarting, Enabled: true, DesiredHostname: "grid-loom2"},
		{State: tailnet.StateNeedsLogin, Enabled: true, AuthURL: "https://login.tailscale.com/a/abc123"},
		{State: tailnet.StateNeedsLogin, Enabled: true, AuthURL: "https://login.tailscale.com/a/abc123"}, // duplicate suppressed
		{State: tailnet.StateWaitingCert, Enabled: true, FQDN: "grid-loom2.tail1234.ts.net"},
		{
			State:            tailnet.StateReady,
			Enabled:          true,
			DesiredHostname:  "grid-loom2",
			AssignedHostname: "grid-loom2-1",
			HostnameSuffixed: true,
			FQDN:             "grid-loom2-1.tail1234.ts.net",
			URL:              "https://grid-loom2-1.tail1234.ts.net",
			CanonicalURL:     "https://grid-loom2-1.tail1234.ts.net",
		},
	}

	stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/settings":
			if err := json.NewDecoder(r.Body).Decode(&gotPatch); err != nil {
				t.Errorf("decode settings patch: %v", err)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
			idx := int(pollCount.Add(1)) - 1
			if idx >= len(states) {
				idx = len(states) - 1
			}
			_ = json.NewEncoder(w).Encode(states[idx])
		default:
			http.NotFound(w, r)
		}
	}))

	stdout, stderr, err := execTailscale(t, nil, "on", "--hostname", "grid-loom2", "--allow-tailnet-members", "--control-url", "https://hs.example.com")
	if err != nil {
		t.Fatalf("tailscale on err = %v (stderr=%q)", err, stderr)
	}
	if stdout != "https://grid-loom2-1.tail1234.ts.net\n" {
		t.Errorf("stdout = %q, want canonical URL only", stdout)
	}
	if strings.Count(stderr, "https://login.tailscale.com/a/abc123") != 1 {
		t.Errorf("auth URL should be printed once on stderr, got: %q", stderr)
	}
	if !strings.Contains(stderr, "Waiting for HTTPS certificate...") {
		t.Errorf("stderr missing waiting-cert progress: %q", stderr)
	}
	if !strings.Contains(stderr, "grid-loom2-1") {
		t.Errorf("stderr missing hostname suffix note: %q", stderr)
	}
	if gotPatch["tailscale.enabled"] != true ||
		gotPatch["tailscale.hostname"] != "grid-loom2" ||
		gotPatch["tailscale.allow_tailnet_members"] != true ||
		gotPatch["tailscale.control_url"] != "https://hs.example.com" {
		t.Errorf("settings patch = %#v", gotPatch)
	}
}

func TestTailscaleOnBarePreservesExistingOptionalKeys(t *testing.T) {
	var gotPatch map[string]any
	stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/settings":
			_ = json.NewDecoder(r.Body).Decode(&gotPatch)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
			_ = json.NewEncoder(w).Encode(tailnet.Status{
				State:   tailnet.StateReady,
				Enabled: true,
				URL:     "https://grid-box.tail1234.ts.net",
			})
		}
	}))

	stdout, stderr, err := execTailscale(t, nil, "on", "-q")
	if err != nil {
		t.Fatalf("tailscale on -q err = %v", err)
	}
	if stdout != "https://grid-box.tail1234.ts.net\n" {
		t.Errorf("stdout = %q", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty under -q", stderr)
	}
	if len(gotPatch) != 1 || gotPatch["tailscale.enabled"] != true {
		t.Errorf("bare 'on' must only patch tailscale.enabled, got %#v", gotPatch)
	}
}

func TestTailscaleOnAuthKeyFileAndStdinNeverLeaksSecret(t *testing.T) {
	cases := []struct {
		name      string
		useStdin  bool
		keyInput  string
		wantKey   string
	}{
		{name: "stdin", useStdin: true, keyInput: "  tskey-auth-from-stdin  \n", wantKey: "tskey-auth-from-stdin"},
		{name: "file", useStdin: false, keyInput: "tskey-auth-from-file\n", wantKey: "tskey-auth-from-file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotLogin struct {
				AuthKey string `json:"authKey"`
			}
			stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/settings":
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				case r.Method == http.MethodPost && r.URL.Path == "/api/tailscale/login":
					_ = json.NewDecoder(r.Body).Decode(&gotLogin)
					_ = json.NewEncoder(w).Encode(tailnet.Status{State: tailnet.StateStarting, Enabled: true})
				case r.Method == http.MethodGet && r.URL.Path == "/api/tailscale/status":
					_ = json.NewEncoder(w).Encode(tailnet.Status{State: tailnet.StateStarting, Enabled: true})
				}
			}))

			flagVal := "-"
			var stdin io.Reader
			if tc.useStdin {
				stdin = strings.NewReader(tc.keyInput)
			} else {
				p := filepath.Join(t.TempDir(), "key")
				if err := os.WriteFile(p, []byte(tc.keyInput), 0o600); err != nil {
					t.Fatal(err)
				}
				flagVal = p
			}

			stdout, stderr, err := execTailscale(t, stdin, "on", "--auth-key-file", flagVal, "--no-wait", "--json")
			if err != nil {
				t.Fatalf("tailscale on err = %v", err)
			}
			if gotLogin.AuthKey != tc.wantKey {
				t.Errorf("login authKey = %q, want %q", gotLogin.AuthKey, tc.wantKey)
			}
			if strings.Contains(stdout, tc.wantKey) || strings.Contains(stderr, tc.wantKey) {
				t.Errorf("auth key leaked to output (stdout=%q stderr=%q)", stdout, stderr)
			}
			var env struct {
				OK     bool           `json:"ok"`
				Result tailnet.Status `json:"result"`
			}
			if err := json.Unmarshal([]byte(stdout), &env); err != nil || !env.OK || env.Result.State != tailnet.StateStarting {
				t.Errorf("unexpected --json envelope: %s (err=%v)", stdout, err)
			}
		})
	}
}

func TestTailscaleOnErrorAndTimeoutAndLockApproval(t *testing.T) {
	t.Run("state error returns enveloped failure", func(t *testing.T) {
		stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/settings" {
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(tailnet.Status{
				State:   tailnet.StateError,
				Enabled: true,
				Error:   "HTTPS certs not enabled",
				Hint:    "Enable MagicDNS and HTTPS in Tailscale Admin",
				DocsURL: "https://login.tailscale.com/admin/dns",
			})
		}))

		stdout, _, err := execTailscale(t, nil, "on", "--json")
		if err == nil || exitCode(err) != 1 {
			t.Fatalf("err = %v (exit=%d), want exit 1", err, exitCode(err))
		}
		if !strings.Contains(err.Error(), "HTTPS certs not enabled") || !strings.Contains(err.Error(), "login.tailscale.com/admin/dns") {
			t.Errorf("error missing hint/docs: %v", err)
		}
		var env struct {
			OK     bool           `json:"ok"`
			Result tailnet.Status `json:"result"`
			Error  *envelopeError `json:"error"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || env.OK || env.Result.State != tailnet.StateError || env.Error == nil {
			t.Errorf("unexpected error envelope: %s (err=%v)", stdout, err)
		}
	})

	t.Run("timeout surfaces lock command", func(t *testing.T) {
		stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/settings" {
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(tailnet.Status{
				State:       tailnet.StateTailnetLock,
				Enabled:     true,
				LockCommand: "tailscale lock sign nodekey:abc",
			})
		}))

		_, stderr, err := execTailscale(t, nil, "on", "--timeout", "25ms")
		if err == nil || exitCode(err) != 1 {
			t.Fatalf("err = %v (exit=%d), want exit 1", err, exitCode(err))
		}
		if !strings.Contains(err.Error(), "tailscale lock sign nodekey:abc") {
			t.Errorf("timeout error missing lock command: %v", err)
		}
		if !strings.Contains(stderr, "tailscale lock sign nodekey:abc") {
			t.Errorf("stderr missing lock command: %q", stderr)
		}
	})
}

func TestTailscaleOffLogoutStatusRename(t *testing.T) {
	var called []string
	var renameBody map[string]string
	stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = append(called, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/settings":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/tailscale/status":
			_ = json.NewEncoder(w).Encode(tailnet.Status{
				State:            tailnet.StateReady,
				Enabled:          true,
				CanReachHosts:    true,
				CanReceiveLinks:  true,
				DesiredHostname:  "grid-loom2",
				AssignedHostname: "grid-loom2",
				FQDN:             "grid-loom2.tail1234.ts.net",
				URL:              "https://grid-loom2.tail1234.ts.net",
				CanonicalURL:     "https://grid-loom2.tail1234.ts.net",
				Account:          "alice@example.com",
				Tailnet:          "tail1234.ts.net",
			})
		case "/api/tailscale/logout":
			_ = json.NewEncoder(w).Encode(tailnet.Status{State: tailnet.StateOff, Enabled: false})
		case "/api/tailscale/rename":
			_ = json.NewDecoder(r.Body).Decode(&renameBody)
			_ = json.NewEncoder(w).Encode(tailnet.Status{
				State:            tailnet.StateReady,
				Enabled:          true,
				DesiredHostname:  renameBody["hostname"],
				AssignedHostname: renameBody["hostname"],
				URL:              "https://" + renameBody["hostname"] + ".tail1234.ts.net",
			})
		}
	}))

	// status human
	stdout, _, err := execTailscale(t, nil, "status")
	if err != nil {
		t.Fatalf("status err = %v", err)
	}
	for _, want := range []string{"State:       ready", "URL:         https://grid-loom2.tail1234.ts.net", "Account:     alice@example.com", "Access:      owner only", "Reach hosts: yes", "Links:       yes"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status stdout missing %q:\n%s", want, stdout)
		}
	}

	// off
	stdout, _, err = execTailscale(t, nil, "off")
	if err != nil || !strings.Contains(stdout, "Tailscale is off") {
		t.Fatalf("off stdout=%q err=%v", stdout, err)
	}

	// logout --json
	stdout, _, err = execTailscale(t, nil, "logout", "--json")
	if err != nil {
		t.Fatalf("logout --json err = %v", err)
	}
	var logoutEnv struct {
		OK     bool           `json:"ok"`
		Result tailnet.Status `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &logoutEnv); err != nil || !logoutEnv.OK || logoutEnv.Result.Enabled {
		t.Errorf("logout envelope = %s (err=%v)", stdout, err)
	}

	// rename
	stdout, _, err = execTailscale(t, nil, "rename", "grid-newbox")
	if err != nil || renameBody["hostname"] != "grid-newbox" || !strings.Contains(stdout, "grid-newbox") {
		t.Fatalf("rename stdout=%q body=%v err=%v", stdout, renameBody, err)
	}
}

func TestTailscaleValidationAndOfflineHandling(t *testing.T) {
	httpCalled := false
	stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalled = true
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))

	usageCases := [][]string{
		{"on", "--hostname", "Bad.Host"},
		{"on", "--control-url", "ftp://not-http"},
		{"on", "--timeout", "0s"},
		{"on", "--auth-key-file", "   "},
		{"rename", "Bad.Host"},
		{"rename"},
		{"off", "extra-arg"},
	}
	for _, args := range usageCases {
		_, _, err := execTailscale(t, nil, args...)
		if err == nil || exitCode(err) != exitUsage {
			t.Errorf("args %v: err=%v exit=%d, want exit 2", args, err, exitCode(err))
		}
	}
	_, _, err := execTailscale(t, strings.NewReader("   \n"), "on", "--auth-key-file", "-")
	if err == nil || exitCode(err) != exitUsage {
		t.Errorf("empty stdin key: err=%v exit=%d, want exit 2", err, exitCode(err))
	}
	if httpCalled {
		t.Error("client-side validation failure must not issue HTTP requests")
	}

	// Unreachable daemon: mutating verb fails with 'rk daemon start'; status degrades exit 0.
	origOrigin := tailscaleOriginFn
	origSettings := tailscaleSettingsLoadFn
	origHost := tailscaleOSHostnameFn
	tailscaleOriginFn = func(context.Context) string { return "http://127.0.0.1:1" }
	tailscaleSettingsLoadFn = func() settings.Settings {
		return settings.Settings{TailscaleEnabled: true}
	}
	tailscaleOSHostnameFn = func() (string, error) { return "loom2.local", nil }
	t.Cleanup(func() {
		tailscaleOriginFn = origOrigin
		tailscaleSettingsLoadFn = origSettings
		tailscaleOSHostnameFn = origHost
	})

	_, _, err = execTailscale(t, nil, "off")
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "grid daemon start") {
		t.Errorf("offline off: err=%v exit=%d, want exit 1 with 'grid daemon start'", err, exitCode(err))
	}

	stdout, _, err := execTailscale(t, nil, "status", "--json")
	if err != nil {
		t.Fatalf("offline status --json err = %v, want nil (graceful degrade)", err)
	}
	var env struct {
		OK     bool           `json:"ok"`
		Result tailnet.Status `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil || !env.OK {
		t.Fatalf("offline status envelope = %s (err=%v)", stdout, err)
	}
	if env.Result.DesiredHostname != "grid-loom2" || !strings.Contains(env.Result.Hint, "grid daemon start") {
		t.Errorf("offline status result = %+v", env.Result)
	}
}

func TestTailscaleOn_QRPromptTTYGating(t *testing.T) {
	newServer := func() {
		var calls atomic.Int32
		stubTailscaleServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/settings" {
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			if calls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(tailnet.Status{
					State:   tailnet.StateNeedsLogin,
					Enabled: true,
					AuthURL: "https://login.tailscale.com/a/qrtest123",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(tailnet.Status{
				State:        tailnet.StateReady,
				Enabled:      true,
				URL:          "https://grid-qr.tail1234.ts.net",
				CanonicalURL: "https://grid-qr.tail1234.ts.net",
			})
		}))
	}

	t.Run("TTY emits URL and QR code", func(t *testing.T) {
		newServer()
		origTTY := isStderrTTYFn
		isStderrTTYFn = func(io.Writer) bool { return true }
		t.Cleanup(func() { isStderrTTYFn = origTTY })

		stdout, stderr, err := execTailscale(t, nil, "on")
		if err != nil {
			t.Fatalf("tailscale on err = %v", err)
		}
		if stdout != "https://grid-qr.tail1234.ts.net\n" {
			t.Errorf("stdout = %q", stdout)
		}
		if !strings.Contains(stderr, "https://login.tailscale.com/a/qrtest123") {
			t.Errorf("stderr missing auth URL: %q", stderr)
		}
		if !strings.ContainsAny(stderr, "█▀▄") {
			t.Errorf("TTY stderr missing UTF-8 QR blocks: %q", stderr)
		}
	})

	t.Run("non-TTY emits URL without QR code", func(t *testing.T) {
		newServer()
		origTTY := isStderrTTYFn
		isStderrTTYFn = func(io.Writer) bool { return false }
		t.Cleanup(func() { isStderrTTYFn = origTTY })

		_, stderr, err := execTailscale(t, nil, "on")
		if err != nil {
			t.Fatalf("tailscale on err = %v", err)
		}
		if !strings.Contains(stderr, "https://login.tailscale.com/a/qrtest123") {
			t.Errorf("stderr missing auth URL: %q", stderr)
		}
		if strings.ContainsAny(stderr, "█▀▄") {
			t.Errorf("non-TTY stderr must not emit QR blocks: %q", stderr)
		}
	})

	t.Run("quiet suppresses URL and QR code even on TTY", func(t *testing.T) {
		newServer()
		origTTY := isStderrTTYFn
		isStderrTTYFn = func(io.Writer) bool { return true }
		t.Cleanup(func() { isStderrTTYFn = origTTY })

		stdout, stderr, err := execTailscale(t, nil, "on", "--quiet")
		if err != nil {
			t.Fatalf("tailscale on --quiet err = %v", err)
		}
		if stdout != "https://grid-qr.tail1234.ts.net\n" {
			t.Errorf("stdout = %q", stdout)
		}
		if stderr != "" {
			t.Errorf("quiet stderr = %q, want empty", stderr)
		}
	})

	t.Run("defaultIsStderrTTY rejects /dev/null", func(t *testing.T) {
		devNull, err := os.Open(os.DevNull)
		if err != nil {
			t.Skip("cannot open /dev/null")
		}
		defer devNull.Close()
		if defaultIsStderrTTY(devNull) {
			t.Error("defaultIsStderrTTY(/dev/null) = true, want false")
		}
	})
}

func TestTailscaleAndWhoamiAgainstRealAPIV2Router(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv(settings.ConfigDirEnv, cfgDir)
	t.Setenv("XDG_STATE_HOME", stateDir)

	fb := newFakeServeBackend()
	fb.snap = tailnet.BackendSnapshot{
		BackendState: "Running",
		FQDN:         "grid-real.tail1234.ts.net.",
		Tailnet:      "tail1234.ts.net",
		CertDomains:  []string{"grid-real.tail1234.ts.net"},
		SelfUserID:   1,
		Account:      "owner@example.com",
	}

	router, srv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"real-box",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	mgr := tailnet.NewManager(tailnet.ManagerOptions{
		StateDir:   filepath.Join(stateDir, "grid", "tsnet"),
		OSHostname: "real-box",
		ListenPort: 6133,
		Router:     router,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewBackend: func(tailnet.BackendOptions) tailnet.Backend { return fb },
	})
	defer func() { _ = mgr.Close(context.Background()) }()
	mgr.OnStatusChange(srv.SetTailscaleStatus)
	srv.SetTailnet(mgr)
	mgr.Start(context.Background(), tailnet.Config{Enabled: false})

	httpSrv := httptest.NewServer(router)
	defer httpSrv.Close()

	origTSClient := tailscaleHTTPClient
	origTSOrigin := tailscaleOriginFn
	origTSPoll := tailscalePollInterval
	origWhoClient := whoamiHTTPClient
	origWhoOrigin := whoamiOriginFn
	tailscaleHTTPClient = httpSrv.Client()
	tailscaleOriginFn = func(context.Context) string { return httpSrv.URL }
	tailscalePollInterval = 5 * time.Millisecond
	whoamiHTTPClient = httpSrv.Client()
	whoamiOriginFn = func(context.Context) string { return httpSrv.URL }
	t.Cleanup(func() {
		tailscaleHTTPClient = origTSClient
		tailscaleOriginFn = origTSOrigin
		tailscalePollInterval = origTSPoll
		whoamiHTTPClient = origWhoClient
		whoamiOriginFn = origWhoOrigin
	})

	// 1. Inspection via `grid whoami` before enabling MUST leave stdout empty and MUST NOT enroll!
	wOut, wErr, err := execWhoami(t)
	if err != nil {
		t.Fatalf("whoami before enable err = %v", err)
	}
	if wOut != "" || !strings.Contains(wErr, "grid tailscale on") {
		t.Fatalf("whoami before enable stdout=%q stderr=%q", wOut, wErr)
	}
	if mgr.Status().Enabled || mgr.Status().State != tailnet.StateOff {
		t.Fatalf("whoami must never enroll: manager status = %+v", mgr.Status())
	}

	// 2. `grid tailscale on` exercises real API v2 POST /api/settings (X-Grid-Api-Version: 2) and waits for ready.
	onOut, onErr, err := execTailscale(t, nil, "on", "--hostname", "grid-real", "--timeout", "5s")
	if err != nil {
		t.Fatalf("grid tailscale on against real v2 router failed: %v (stderr=%q)", err, onErr)
	}
	if onOut != "https://grid-real.tail1234.ts.net\n" {
		t.Fatalf("tailscale on stdout = %q", onOut)
	}

	// 3. `grid whoami` now reports the active tsnet canonical URL.
	wOut2, _, err := execWhoami(t, "-q")
	if err != nil || wOut2 != "https://grid-real.tail1234.ts.net\n" {
		t.Fatalf("whoami after enable = (%q, %v)", wOut2, err)
	}

	// 4. `grid tailscale rename` exercises real API v2 POST /api/tailscale/rename.
	renOut, _, err := execTailscale(t, nil, "rename", "grid-renamed")
	if err != nil || !strings.Contains(renOut, "grid-renamed") {
		t.Fatalf("tailscale rename = (%q, %v)", renOut, err)
	}

	// 5. `grid tailscale off` exercises real API v2 POST /api/settings.
	offOut, _, err := execTailscale(t, nil, "off")
	if err != nil || !strings.Contains(offOut, "Tailscale is off") {
		t.Fatalf("tailscale off = (%q, %v)", offOut, err)
	}

	// 6. `grid tailscale logout` exercises real API v2 POST /api/tailscale/logout.
	outOut, _, err := execTailscale(t, nil, "logout")
	if err != nil || !strings.Contains(outOut, "Signed out") {
		t.Fatalf("tailscale logout = (%q, %v)", outOut, err)
	}
}
