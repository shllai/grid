package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/tailnet"
)

func TestTailscaleTransportControlEndpointsAndSecurity(t *testing.T) {
	isolateSettings(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	remoteTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "host": r.Host})
	}))
	defer remoteTarget.Close()
	remoteAddr := remoteTarget.Listener.Addr().String()

	tc := &mockTailnetController{
		status: tailnet.Status{
			State:           tailnet.StateReady,
			Enabled:         true,
			CanReachHosts:   true,
			CanReceiveLinks: true,
			FQDN:            "grid-local.tail1234.ts.net",
			Tailnet:         "tail1234.ts.net",
			URL:             "https://grid-local.tail1234.ts.net",
			CanonicalURL:    "https://grid-local.tail1234.ts.net",
		},
		canDial: true,
		dialFn: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != "candidate.tail1234.ts.net:443" {
				return nil, errors.New("unexpected dial addr: " + addr)
			}
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, remoteAddr)
		},
	}

	router, srv := NewTestRouterAndServer(logger, &mockSessionFetcher{}, &mockTmuxOps{}, "mac-local")
	srv.SetTailnet(tc)

	httpSrv := httptest.NewServer(router)
	defer httpSrv.Close()

	descPath := filepath.Join(t.TempDir(), "tailnet-transport.json")
	policy := tailnet.NewDestinationPolicy(tailnet.DestinationPolicyOptions{
		TailnetSuffix: func() string { return tc.Status().Tailnet },
	})
	tsSrv := tailnet.NewTransportServer(tailnet.TransportServerOptions{
		Dialer:         tc,
		Policy:         policy,
		DescriptorPath: descPath,
		DaemonOrigin:   httpSrv.URL,
		Logger:         logger,
	})
	desc, err := tsSrv.Start()
	if err != nil {
		t.Fatalf("TransportServer.Start: %v", err)
	}
	defer func() { _ = tsSrv.Close(context.Background()) }()
	srv.SetTailnetTransport(tsSrv)

	t.Run("GET /api/tailscale/transport/status returns non-secret diagnostics", func(t *testing.T) {
		resp, err := http.Get(httpSrv.URL + "/api/tailscale/transport/status")
		if err != nil {
			t.Fatalf("GET transport status: %v", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d (%s)", resp.StatusCode, string(raw))
		}
		if bytes.Contains(raw, []byte(desc.Token)) {
			t.Fatal("transport status leaked secret token")
		}
		var st tailnet.TransportServerStatus
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		if !st.Available || !st.Ready || !st.CanReachHosts || !st.CanReceiveLinks || st.Protocol != tailnet.TransportProtocolHTTPConnect {
			t.Fatalf("unexpected transport status: %+v", st)
		}
	})

	t.Run("POST /api/tailscale/transport/approve enforces v2 header, local loopback, non-tsnet, non-browser, and token", func(t *testing.T) {
		body := `{"origin":"https://candidate.tail1234.ts.net","purpose":"health_verify"}`

		// 1. Missing X-Grid-Api-Version -> 426.
		reqNoVer := httptest.NewRequest(http.MethodPost, "/api/tailscale/transport/approve", bytes.NewBufferString(body))
		reqNoVer.RemoteAddr = "127.0.0.1:50000"
		reqNoVer.Header.Set(tailnet.TransportTokenHeader, desc.Token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, reqNoVer)
		if rec.Code != http.StatusUpgradeRequired {
			t.Errorf("missing api version status = %d, want 426", rec.Code)
		}

		// 2. Remote IP caller -> 403.
		reqRemote := httptest.NewRequest(http.MethodPost, "/api/tailscale/transport/approve", bytes.NewBufferString(body))
		reqRemote.RemoteAddr = "100.64.0.9:50000"
		reqRemote.Header.Set(HeaderAPIVersion, "2")
		reqRemote.Header.Set(tailnet.TransportTokenHeader, desc.Token)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, reqRemote)
		if rec.Code != http.StatusForbidden {
			t.Errorf("remote caller status = %d, want 403", rec.Code)
		}

		// 3. Browser Origin / Sec-Fetch-Site / X-Forwarded-For -> 403.
		for _, hdr := range [][2]string{
			{"Origin", "https://evil.example.com"},
			{"Sec-Fetch-Site", "same-site"},
			{"X-Forwarded-For", "127.0.0.1"},
		} {
			reqHdr := httptest.NewRequest(http.MethodPost, "/api/tailscale/transport/approve", bytes.NewBufferString(body))
			reqHdr.RemoteAddr = "127.0.0.1:50000"
			reqHdr.Header.Set(HeaderAPIVersion, "2")
			reqHdr.Header.Set(tailnet.TransportTokenHeader, desc.Token)
			reqHdr.Header.Set(hdr[0], hdr[1])
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, reqHdr)
			if rec.Code != http.StatusForbidden {
				t.Errorf("header %s=%s status = %d, want 403", hdr[0], hdr[1], rec.Code)
			}
		}

		// 4. Request arriving via tsnet WhoIsMiddleware (even with loopback addr) -> 403.
		mw := tailnet.WhoIsMiddleware(
			func(context.Context, string) (*tailnet.CallerIdentity, error) {
				return &tailnet.CallerIdentity{UserID: 1, LoginName: "alice@example.com"}, nil
			},
			func() tailnet.SelfIdentity { return tailnet.SelfIdentity{UserID: 1} },
			func() bool { return false },
			logger,
			router,
		)
		reqTsnet := httptest.NewRequest(http.MethodPost, "/api/tailscale/transport/approve", bytes.NewBufferString(body))
		reqTsnet.RemoteAddr = "127.0.0.1:50000"
		reqTsnet.Header.Set(HeaderAPIVersion, "2")
		reqTsnet.Header.Set(tailnet.TransportTokenHeader, desc.Token)
		rec = httptest.NewRecorder()
		mw.ServeHTTP(rec, reqTsnet)
		if rec.Code != http.StatusForbidden {
			t.Errorf("tsnet caller status = %d, want 403", rec.Code)
		}

		// 5. Missing or wrong X-Grid-Transport-Token -> 401.
		reqBadTok := httptest.NewRequest(http.MethodPost, "/api/tailscale/transport/approve", bytes.NewBufferString(body))
		reqBadTok.RemoteAddr = "127.0.0.1:50000"
		reqBadTok.Header.Set(HeaderAPIVersion, "2")
		reqBadTok.Header.Set(tailnet.TransportTokenHeader, "wrong-token")
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, reqBadTok)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("wrong transport token status = %d, want 401", rec.Code)
		}

		// 6. Non-tailnet arbitrary origin rejected -> 400.
		reqArb := httptest.NewRequest(http.MethodPost, "/api/tailscale/transport/approve", bytes.NewBufferString(`{"origin":"https://google.com"}`))
		reqArb.RemoteAddr = "127.0.0.1:50000"
		reqArb.Header.Set(HeaderAPIVersion, "2")
		reqArb.Header.Set(tailnet.TransportTokenHeader, desc.Token)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, reqArb)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("arbitrary non-tailnet origin status = %d, want 400", rec.Code)
		}
	})

	t.Run("TransportClient.ApproveDestination unlocks initial verification then revoke re-blocks", func(t *testing.T) {
		client := tailnet.NewTransportClient(tailnet.TransportClientOptions{
			DescriptorPath: descPath,
		})

		// Before approval: candidate fails closed with destination_not_approved.
		_, err := client.DialContext(context.Background(), "tcp", "candidate.tail1234.ts.net:443")
		var dErr *tailnet.TransportDialError
		if !errors.As(err, &dErr) || dErr.Code != tailnet.TransportErrDestinationNotAllowed {
			t.Fatalf("pre-approve dial err = %v, want destination_not_approved", err)
		}

		// Explicit initial health verification approval via v2 API.
		grant, err := client.ApproveDestination(context.Background(), "https://candidate.tail1234.ts.net", tailnet.ApprovalPurposeHealthVerify)
		if err != nil {
			t.Fatalf("ApproveDestination: %v", err)
		}
		if grant.Authority != "candidate.tail1234.ts.net:443" {
			t.Fatalf("grant = %+v", grant)
		}

		// Dial succeeds after explicit approval.
		conn, err := client.DialContext(context.Background(), "tcp", "candidate.tail1234.ts.net:443")
		if err != nil {
			t.Fatalf("post-approve DialContext: %v", err)
		}
		_ = conn.Close()

		// Revoke grant via v2 API -> subsequent dial fails closed again.
		revReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/tailscale/transport/revoke", bytes.NewBufferString(`{"origin":"https://candidate.tail1234.ts.net"}`))
		revReq.Header.Set("Content-Type", "application/json")
		revReq.Header.Set(HeaderAPIVersion, "2")
		revReq.Header.Set(tailnet.TransportTokenHeader, desc.Token)
		revResp, err := http.DefaultClient.Do(revReq)
		if err != nil || revResp.StatusCode != http.StatusOK {
			t.Fatalf("revoke failed: resp=%v err=%v", revResp, err)
		}
		_ = revResp.Body.Close()

		_, err = client.DialContext(context.Background(), "tcp", "candidate.tail1234.ts.net:443")
		if !errors.As(err, &dErr) || dErr.Code != tailnet.TransportErrDestinationNotAllowed {
			t.Fatalf("post-revoke dial err = %v, want destination_not_approved", err)
		}

		// Unused import guard for tls & os (confirm descriptor permissions).
		_ = tls.VersionTLS12
		if fi, err := os.Stat(descPath); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("descriptor permissions = %v (err=%v), want 0600", fi, err)
		}
	})
}
