package gridclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPlanOperatorCronClientMethodsAuthNegotiationAndErrors(t *testing.T) {
	var seenAuth, seenVer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"api":    map[string]any{"current": 2, "min": 2, "max": 2, "header": HeaderAPIVersion},
				"capabilities": map[string]any{
					"gridStore":  true,
					"soleWriter": true,
				},
			})
			return
		}
		seenAuth = r.Header.Get("Authorization")
		seenVer = r.Header.Get(HeaderAPIVersion)

		switch r.URL.Path {
		case "/api/plans/unbind":
			_ = json.NewEncoder(w).Encode(PlanUnbindResponse{Workspace: "ws-a", Previous: "proj-1", OwnerCleared: true})
		case "/api/plans/proj-1/tick":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_slug": "proj-1", "workspace": "ws-a", "changed": true})
		case "/api/operator/autopilot/step":
			_ = json.NewEncoder(w).Encode(map[string]any{"actions": []any{}, "escalations": []any{}})
		case "/api/operator/track/rm":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "no tracked item x", "code": "not_found"})
		case "/api/cron/tick":
			_ = json.NewEncoder(w).Encode(CronTickResponse{Servers: 1, Fires: 2})
		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "bad request"})
		}
	}))
	defer srv.Close()

	c := New(Options{
		Target:   Target{Source: TargetSourceFlag, Name: "remote-1", Origin: srv.URL},
		APIToken: "secret-tok",
	})

	unbindRes, err := c.UnbindPlan(context.Background(), "ws-a", "my-org")
	if err != nil || !unbindRes.OwnerCleared || unbindRes.Previous != "proj-1" {
		t.Fatalf("UnbindPlan = (%+v, %v)", unbindRes, err)
	}
	if seenAuth != "Bearer secret-tok" || seenVer != "2" {
		t.Fatalf("auth/ver headers = (%q, %q)", seenAuth, seenVer)
	}

	tickRes, err := c.TickPlan(context.Background(), "proj-1", PlanTickRequest{Workspace: "ws-a"}, "")
	if err != nil || !tickRes.Changed {
		t.Fatalf("TickPlan = (%+v, %v)", tickRes, err)
	}

	apRes, err := c.AutopilotStep(context.Background(), "ws-a", false)
	if err != nil || apRes == nil {
		t.Fatalf("AutopilotStep = (%+v, %v)", apRes, err)
	}

	cronRes, err := c.CronTick(context.Background())
	if err != nil || cronRes.Servers != 1 || cronRes.Fires != 2 {
		t.Fatalf("CronTick = (%+v, %v)", cronRes, err)
	}

	// Host+remedy error mapping on 404.
	_, err = c.OperatorTrackRemove(context.Background(), "x")
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindNotFound || ce.CLIExitCode() != 1 || !strings.Contains(ce.Error(), "remote-1") {
		t.Fatalf("expected not_found ClientError naming host, got %v", err)
	}

	// 400 maps to ErrKindValidation (exit code 2).
	_, err = c.OperatorWake(context.Background(), "bad", "manual")
	if !errors.As(err, &ce) || ce.Kind != ErrKindValidation || ce.CLIExitCode() != 2 {
		t.Fatalf("expected validation ClientError (exit 2), got %v", err)
	}
}

func TestClientDeadlinesAndUnreachableHostError(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":       "ok",
				"api":          map[string]any{"current": 2, "min": 2, "max": 2, "header": HeaderAPIVersion},
				"capabilities": map[string]any{"gridStore": true},
			})
			return
		}
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()

	c := New(Options{
		Target:         Target{Source: TargetSourceDefault, Name: "box-1", Origin: slow.URL},
		RequestTimeout: 40 * time.Millisecond,
	})
	// First negotiate health (fast), then hit timeout on CronTick.
	if _, err := c.EnsureCompatible(context.Background()); err != nil {
		t.Fatalf("EnsureCompatible: %v", err)
	}
	_, err := c.CronTick(context.Background())
	var ce *ClientError
	if !errors.As(err, &ce) || ce.Kind != ErrKindTimeout || !strings.Contains(ce.Error(), "box-1") {
		t.Fatalf("expected timeout ClientError naming box-1, got %v", err)
	}

	// Unreachable host fails closed with host + remedy.
	down := New(Options{Target: Target{Source: TargetSourceLocal, Origin: "http://127.0.0.1:1"}})
	_, err = down.TickPlan(context.Background(), "", PlanTickRequest{Workspace: "ws-a"}, "")
	if !errors.As(err, &ce) || ce.Kind != ErrKindUnreachable || !strings.Contains(ce.Error(), "127.0.0.1:1") || ce.Remedy == "" {
		t.Fatalf("expected unreachable ClientError with host+remedy, got %v", err)
	}
}
