package gridclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/gridv2"
	"grid/internal/hosts"
	"grid/internal/tailnet"
)

type stubTailnetDialer struct {
	mu      sync.RWMutex
	canDial bool
	status  tailnet.Status
	dialFn  func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (d *stubTailnetDialer) CanDial() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.canDial
}

func (d *stubTailnetDialer) Status() tailnet.Status {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.status
}

func (d *stubTailnetDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.RLock()
	fn := d.dialFn
	can := d.canDial
	d.mu.RUnlock()
	if !can {
		return nil, tailnet.ErrNotReady
	}
	if fn == nil {
		return nil, errors.New("stub dialer unconfigured")
	}
	return fn(ctx, network, addr)
}

func generateTestTLSConfig(t *testing.T, dnsNames ...string) (serverTLS *tls.Config, clientTLS *tls.Config) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "grid-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	serverCert := tls.Certificate{
		Certificate: [][]byte{leafDER, caDER},
		PrivateKey:  leafKey,
	}
	return &tls.Config{
			Certificates: []tls.Certificate{serverCert},
			MinVersion:   tls.VersionTLS12,
		}, &tls.Config{
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		}
}

func TestClient_PrivateTransportRoutingAndLocalVsPeerDiagnostics(t *testing.T) {
	const remoteFQDN = "vm-remote.tail1234.ts.net"
	const remoteOrigin = "https://" + remoteFQDN
	const remoteHostID = "host_777777777777"

	srvTLS, cliTLS := generateTestTLSConfig(t, remoteFQDN)

	var remoteMode atomic.Int32 // 0=ok, 1=403, 2=426, 3=wrong_host_id
	remoteSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch remoteMode.Load() {
		case 1:
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": "forbidden: tailscale access restricted to node owner",
			})
			return
		case 2:
			if r.URL.Path == gridv2.PathHealth {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status":   "ok",
					"host_id":  remoteHostID,
					"hostname": "vm-remote",
					"api":      map[string]any{"current": 1, "min": 1, "max": 1, "header": HeaderAPIVersion},
				})
				return
			}
		}
		if r.URL.Path == gridv2.PathHealth {
			id := remoteHostID
			if remoteMode.Load() == 3 {
				id = "host_999999999999"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"host_id":  id,
				"hostname": "vm-remote",
				"api":      gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(gridv2.ReconciledWorkspace{
			StoreState: gridv2.StoreOK,
			Workspace: &gridv2.WorkspaceDoc{
				SchemaVersion: gridv2.SchemaVersionCurrent,
				HostID:        remoteHostID,
				Rev:           7,
				Name:          "Remote VM",
			},
		})
	}))
	remoteSrv.TLS = srvTLS
	remoteSrv.StartTLS()
	defer remoteSrv.Close()
	remoteAddr := remoteSrv.Listener.Addr().String()

	// Independent non-tailnet HTTPS host (must work with local gridd absent).
	indepSrvTLS, indepCliTLS := generateTestTLSConfig(t, "localhost")
	indepSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == gridv2.PathHealth {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"host_id":  "host_888888888888",
				"hostname": "indep",
				"api":      gridv2.CurrentAPIVersionInfo(),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(gridv2.ReconciledWorkspace{
			StoreState: gridv2.StoreOK,
			Workspace: &gridv2.WorkspaceDoc{
				SchemaVersion: gridv2.SchemaVersionCurrent,
				HostID:        "host_888888888888",
				Rev:           3,
				Name:          "Independent HTTPS",
			},
		})
	}))
	indepSrv.TLS = indepSrvTLS
	indepSrv.StartTLS()
	defer indepSrv.Close()

	dir := t.TempDir()
	descPath := filepath.Join(dir, "tailnet-transport.json")
	hostsPath := filepath.Join(dir, "hosts.yaml")
	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{{URL: remoteOrigin, HostID: remoteHostID}},
	}); err != nil {
		t.Fatal(err)
	}

	var dialCalls atomic.Int32
	var dialFail atomic.Bool
	dialer := &stubTailnetDialer{
		canDial: true,
		status:  tailnet.Status{State: tailnet.StateReady, Enabled: true, CanReachHosts: true},
		dialFn: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialCalls.Add(1)
			if dialFail.Load() {
				return nil, errors.New("tailnet peer unreachable: no route")
			}
			if addr != remoteFQDN+":443" {
				return nil, errors.New("unexpected authority: " + addr)
			}
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, remoteAddr)
		},
	}

	policy := tailnet.NewDestinationPolicy(tailnet.DestinationPolicyOptions{
		HostsPath: hostsPath,
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tsSrv := tailnet.NewTransportServer(tailnet.TransportServerOptions{
		Dialer:         dialer,
		Policy:         policy,
		DescriptorPath: descPath,
		Logger:         logger,
	})
	if _, err := tsSrv.Start(); err != nil {
		t.Fatalf("TransportServer.Start: %v", err)
	}
	defer func() { _ = tsSrv.Close(context.Background()) }()

	tc := tailnet.NewTransportClient(tailnet.TransportClientOptions{DescriptorPath: descPath})

	t.Run("routes *.ts.net through private transport with real end-to-end TLS", func(t *testing.T) {
		c := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-remote", Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		ws, err := c.GetWorkspace(context.Background())
		if err != nil {
			t.Fatalf("GetWorkspace over private transport: %v", err)
		}
		if ws.Workspace == nil || ws.Workspace.HostID != remoteHostID || ws.Workspace.Rev != 7 {
			t.Fatalf("unexpected workspace: %+v", ws)
		}
		if dialCalls.Load() == 0 {
			t.Fatal("expected tailnet dialer to be invoked through private transport")
		}
	})

	t.Run("peer TLS failure is distinguished from local gridd failure", func(t *testing.T) {
		// Client with empty RootCAs rejects the self-signed test CA.
		cBadTLS := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-remote", Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12},
		})
		_, err := cBadTLS.GetWorkspace(context.Background())
		var ce *ClientError
		if !errors.As(err, &ce) || ce.ServerCode != "tls_error" || !strings.Contains(ce.Error(), "TLS verification failed") {
			t.Fatalf("bad TLS err = %v, want tls_error", err)
		}
	})

	t.Run("peer denied (403), incompatible (v1), identity mismatch, and peer unreachable are distinct", func(t *testing.T) {
		// 403 denied
		remoteMode.Store(1)
		cDenied := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-remote", Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err := cDenied.GetWorkspace(context.Background())
		var ce *ClientError
		if !errors.As(err, &ce) || ce.Kind != ErrKindUnauthorized || ce.StatusCode != http.StatusForbidden || !strings.Contains(ce.Remedy, "access denied by peer") {
			t.Fatalf("403 err = %v, want ErrKindUnauthorized with peer denial remedy", err)
		}

		// Incompatible peer (v1)
		remoteMode.Store(2)
		cIncompat := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-remote", Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err = cIncompat.GetWorkspace(context.Background())
		if !errors.As(err, &ce) || ce.Kind != ErrKindIncompatible {
			t.Fatalf("incompatible peer err = %v, want ErrKindIncompatible", err)
		}

		// Identity mismatch
		remoteMode.Store(3)
		cMismatch := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-remote", Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err = cMismatch.GetWorkspace(context.Background())
		if !errors.As(err, &ce) || ce.Kind != ErrKindIdentityMismatch || !strings.Contains(ce.Remedy, "grid hosts replace-identity") {
			t.Fatalf("mismatch err = %v, want ErrKindIdentityMismatch", err)
		}

		// Peer unreachable over tailnet (local gridd is running, peer did not answer)
		remoteMode.Store(0)
		dialFail.Store(true)
		cPeerDown := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-remote", Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err = cPeerDown.GetWorkspace(context.Background())
		dialFail.Store(false)
		if !errors.As(err, &ce) || ce.Kind != ErrKindUnreachable || !strings.Contains(ce.Error(), "local gridd is running") || !strings.Contains(ce.Error(), "remote peer") {
			t.Fatalf("peer unreachable err = %v, want clear remote-peer-unreachable diagnostic", err)
		}
	})

	t.Run("unapproved destination, local tailscale disabled, local tailscale not ready", func(t *testing.T) {
		// Unregistered tailnet destination -> destination_not_approved
		cUnreg := New(Options{
			Target:          Target{Source: TargetSourceFlag, Origin: "https://unregistered.tail1234.ts.net"},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err := cUnreg.GetWorkspace(context.Background())
		var ce *ClientError
		if !errors.As(err, &ce) || ce.ServerCode != string(tailnet.TransportErrDestinationNotAllowed) || !strings.Contains(ce.Remedy, "grid hosts add") {
			t.Fatalf("unapproved err = %v, want destination_not_approved with grid hosts add", err)
		}

		// Local Tailscale disabled
		dialer.mu.Lock()
		dialer.canDial = false
		dialer.status = tailnet.Status{State: tailnet.StateOff, Enabled: false}
		dialer.mu.Unlock()
		cDisabled := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err = cDisabled.GetWorkspace(context.Background())
		if !errors.As(err, &ce) || ce.ServerCode != string(tailnet.TransportErrTailnetDisabled) || !strings.Contains(ce.Remedy, "grid tailscale on") {
			t.Fatalf("tailnet disabled err = %v, want tailnet_disabled with grid tailscale on", err)
		}

		// Local Tailscale enabled but waiting for login/cert
		dialer.mu.Lock()
		dialer.status = tailnet.Status{State: tailnet.StateNeedsLogin, Enabled: true}
		dialer.mu.Unlock()
		cNotReady := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Origin: remoteOrigin},
			TransportClient: tc,
			TLSClientConfig: cliTLS,
		})
		_, err = cNotReady.GetWorkspace(context.Background())
		if !errors.As(err, &ce) || ce.ServerCode != string(tailnet.TransportErrTailnetNotReady) || !strings.Contains(ce.Remedy, "grid tailscale status") {
			t.Fatalf("tailnet not ready err = %v, want tailnet_not_ready with grid tailscale status", err)
		}
	})

	t.Run("local gridd missing vs stopped, while independent HTTPS still works directly", func(t *testing.T) {
		missingDesc := filepath.Join(t.TempDir(), "absent-transport.json")
		tcMissing := tailnet.NewTransportClient(tailnet.TransportClientOptions{DescriptorPath: missingDesc})

		origInstalled := GriddInstalledFn
		t.Cleanup(func() { GriddInstalledFn = origInstalled })

		// 1. gridd NOT installed -> explains how to install, start, and enroll.
		GriddInstalledFn = func() bool { return false }
		cNoInstall := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Origin: remoteOrigin},
			TransportClient: tcMissing,
			TLSClientConfig: cliTLS,
		})
		_, err := cNoInstall.GetWorkspace(context.Background())
		var ce *ClientError
		if !errors.As(err, &ce) || ce.Kind != ErrKindPrecondition || !strings.Contains(ce.Error(), "not installed") ||
			!strings.Contains(ce.Remedy, "shll install gridd") || !strings.Contains(ce.Remedy, "grid tailscale on") {
			t.Fatalf("gridd missing err = %v, want install+start+enroll diagnostic", err)
		}

		// 2. gridd installed but stopped -> explains how to start supervised gridd.
		GriddInstalledFn = func() bool { return true }
		cStopped := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Origin: remoteOrigin},
			TransportClient: tcMissing,
			TLSClientConfig: cliTLS,
		})
		_, err = cStopped.GetWorkspace(context.Background())
		if !errors.As(err, &ce) || ce.Kind != ErrKindPrecondition || !strings.Contains(ce.Error(), "not running") ||
			!strings.Contains(ce.Remedy, "grid daemon supervise on --now") {
			t.Fatalf("gridd stopped err = %v, want supervise start diagnostic", err)
		}

		// 3. Independent non-tailnet HTTPS host works directly with local gridd completely absent!
		cIndep := New(Options{
			Target:          Target{Source: TargetSourceFlag, HostID: "host_888888888888", Origin: indepSrv.URL},
			TransportClient: tcMissing,
			TLSClientConfig: indepCliTLS,
		})
		ws, err := cIndep.GetWorkspace(context.Background())
		if err != nil {
			t.Fatalf("independent HTTPS failed without local gridd: %v", err)
		}
		if ws.Workspace == nil || ws.Workspace.HostID != "host_888888888888" {
			t.Fatalf("unexpected independent workspace: %+v", ws)
		}
	})
}

func TestClient_LocalGriddRestartRecoveryWithReceipts(t *testing.T) {
	const remoteFQDN = "vm-restart.tail1234.ts.net"
	const remoteOrigin = "https://" + remoteFQDN
	const remoteHostID = "host_555555555555"

	srvTLS, cliTLS := generateTestTLSConfig(t, remoteFQDN)

	var (
		createPosts atomic.Int32
		sendPosts   atomic.Int32
		opLookups   atomic.Int32
		committedCh = make(chan struct{}, 1)
		sendHoldCh  = make(chan struct{}, 1)
		stopRemote  = make(chan struct{})
	)

	remoteSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == gridv2.PathHealth:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "ok",
				"host_id":  remoteHostID,
				"hostname": "vm-restart",
				"api":      gridv2.CurrentAPIVersionInfo(),
			})
		case r.Method == http.MethodPost && r.URL.Path == gridv2.PathPages:
			createPosts.Add(1)
			// Commit the op on the remote server, then stall response until local gridd restarts
			// and severs the active CONNECT tunnel!
			select {
			case committedCh <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stopRemote:
			}
		case strings.HasPrefix(r.URL.Path, "/api/grid/ops/"):
			opLookups.Add(1)
			opID := strings.TrimPrefix(r.URL.Path, "/api/grid/ops/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"op_id":  opID,
				"status": gridv2.OpStatusCommitted,
				"result": gridv2.CreatePageResp{
					Workspace: gridv2.WorkspaceDoc{
						SchemaVersion: gridv2.SchemaVersionCurrent,
						HostID:        remoteHostID,
						Rev:           42,
					},
					Page: gridv2.Page{ID: "pg_restart12345", Title: "Survived Restart"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == gridv2.PathTerminalsSend:
			sendPosts.Add(1)
			select {
			case sendHoldCh <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stopRemote:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	remoteSrv.TLS = srvTLS
	remoteSrv.StartTLS()
	defer func() {
		close(stopRemote)
		remoteSrv.Close()
	}()
	remoteAddr := remoteSrv.Listener.Addr().String()

	dir := t.TempDir()
	descPath := filepath.Join(dir, "tailnet-transport.json")
	hostsPath := filepath.Join(dir, "hosts.yaml")
	if err := hosts.Save(hostsPath, hosts.File{
		Hosts: []hosts.Host{{URL: remoteOrigin, HostID: remoteHostID}},
	}); err != nil {
		t.Fatal(err)
	}

	startTransport := func() (*tailnet.TransportServer, tailnet.TransportDescriptor) {
		t.Helper()
		dialer := &stubTailnetDialer{
			canDial: true,
			status:  tailnet.Status{State: tailnet.StateReady, Enabled: true, CanReachHosts: true},
			dialFn: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, remoteAddr)
			},
		}
		policy := tailnet.NewDestinationPolicy(tailnet.DestinationPolicyOptions{HostsPath: hostsPath})
		srv := tailnet.NewTransportServer(tailnet.TransportServerOptions{
			Dialer:         dialer,
			Policy:         policy,
			DescriptorPath: descPath,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		desc, err := srv.Start()
		if err != nil {
			t.Fatalf("TransportServer.Start: %v", err)
		}
		return srv, desc
	}

	tsBoot1, desc1 := startTransport()
	var tsBoot2 *tailnet.TransportServer
	var desc2 tailnet.TransportDescriptor
	defer func() {
		_ = tsBoot1.Close(context.Background())
		if tsBoot2 != nil {
			_ = tsBoot2.Close(context.Background())
		}
	}()

	tc := tailnet.NewTransportClient(tailnet.TransportClientOptions{DescriptorPath: descPath})
	client := New(Options{
		Target:          Target{Source: TargetSourceFlag, HostID: remoteHostID, Name: "vm-restart", Origin: remoteOrigin},
		TransportClient: tc,
		TLSClientConfig: cliTLS,
		ReconcileWindow: 5 * time.Second,
	})
	if _, err := client.EnsureCompatible(context.Background()); err != nil {
		t.Fatalf("EnsureCompatible: %v", err)
	}

	// Simulate local gridd restarting mid-flight right after remote commits CreatePage:
	// Close boot 1 (severs active CONNECT tunnel + deletes descriptor), wait briefly,
	// then start boot 2 on a brand-new port with a rotated per-boot token.
	restarted := make(chan struct{})
	go func() {
		<-committedCh
		_ = tsBoot1.Close(context.Background())
		time.Sleep(150 * time.Millisecond)
		tsBoot2, desc2 = startTransport()
		close(restarted)
	}()

	res, err := client.CreatePage(context.Background(), gridv2.CreatePageReq{
		ExpectedRev: 41,
		OpID:        "op_restart_rec_1",
		Title:       "Survived Restart",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Docs", Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"}},
	})
	<-restarted
	if err != nil {
		t.Fatalf("CreatePage across local gridd restart failed: %v", err)
	}
	if !res.IdempotentReplay || res.Page.ID != "pg_restart12345" || res.Workspace.Rev != 42 {
		t.Fatalf("unexpected reconciled CreatePageResp: %+v", res)
	}
	if createPosts.Load() != 1 {
		t.Fatalf("remote CreatePage POST count = %d, want 1 (zero duplicate execution)", createPosts.Load())
	}
	if opLookups.Load() == 0 {
		t.Fatal("expected GET /api/grid/ops/{opId} receipt reconciliation after restart")
	}
	if desc1.Address == desc2.Address || desc1.Token == desc2.Token {
		t.Fatalf("expected rotated address & token across local gridd restart: boot1=(%s) boot2=(%s)", desc1.Address, desc2.Address)
	}

	// Terminal send interrupted by local gridd restart MUST NEVER replay.
	go func() {
		<-sendHoldCh
		_ = tsBoot2.Close(context.Background())
	}()
	_, err = client.SendTerminal(context.Background(), SendRequest{TabID: "tab_7kf3m9x2qp4d", Text: "echo hi"})
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindAmbiguousTimeout || sendPosts.Load() != 1 {
		t.Fatalf("SendTerminal across restart = err:%v posts:%d, want ErrKindAmbiguousTimeout with 1 POST", err, sendPosts.Load())
	}
}
