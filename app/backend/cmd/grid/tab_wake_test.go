package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func pointOriginAt(t *testing.T, host string, port int) {
	t.Helper()
	t.Setenv("GRID_HOST", host)
	t.Setenv("GRID_PORT", strconv.Itoa(port))
}

func TestWakeTabHub_PostsNameToWakeEndpoint(t *testing.T) {
	type wakeReq struct {
		path string
		body map[string]string
	}
	got := make(chan wakeReq, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		_ = json.Unmarshal(raw, &body)
		got <- wakeReq{path: r.URL.Path, body: body}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(ts.Close)

	addr := ts.Listener.Addr().(*net.TCPAddr)
	pointOriginAt(t, "127.0.0.1", addr.Port)

	wakeTabHub(context.Background(), "srv-x")

	select {
	case req := <-got:
		if req.path != "/api/servers/wake" {
			t.Errorf("path = %q, want /api/servers/wake", req.path)
		}
		if req.body["name"] != "srv-x" {
			t.Errorf("body name = %q, want srv-x", req.body["name"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wake POST never arrived")
	}
}

func TestWakeTabHub_FailSilentModes(t *testing.T) {
	t.Run("non-2xx response", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		t.Cleanup(ts.Close)
		pointOriginAt(t, "127.0.0.1", ts.Listener.Addr().(*net.TCPAddr).Port)
		wakeTabHub(context.Background(), "srv-500")
	})

	t.Run("hung daemon bounded by tabWakeTimeout", func(t *testing.T) {
		origTimeout := tabWakeTimeout
		tabWakeTimeout = 50 * time.Millisecond
		t.Cleanup(func() { tabWakeTimeout = origTimeout })

		release := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			<-release
		}))
		t.Cleanup(ts.Close)
		t.Cleanup(func() { close(release) })
		pointOriginAt(t, "127.0.0.1", ts.Listener.Addr().(*net.TCPAddr).Port)

		start := time.Now()
		wakeTabHub(context.Background(), "srv-hung")
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("wakeTabHub took %v against a hung daemon, want bounded at ~50ms", elapsed)
		}
	})

	t.Run("down daemon", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		pointOriginAt(t, "127.0.0.1", port)
		wakeTabHub(context.Background(), "srv-down")
	})
}
