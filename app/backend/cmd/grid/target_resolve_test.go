package main

import (
	"context"
	"testing"

	"grid/internal/hosts"
	"grid/internal/settings"
)

func stubLocalSelfIdentity(
	t *testing.T,
	localOrigin string,
	health hosts.HealthInfo,
	healthOK bool,
	osHostname string,
	storedInstance string,
) {
	t.Helper()
	origOrigin := targetResolveOriginFn
	origHealth := targetSelfHealthFn
	origOSHost := targetOSHostnameFn
	origSettings := targetSettingsLoadFn

	targetResolveOriginFn = func(context.Context) string { return localOrigin }
	targetSelfHealthFn = func(context.Context, string) (hosts.HealthInfo, bool) { return health, healthOK }
	targetOSHostnameFn = func() (string, error) { return osHostname, nil }
	targetSettingsLoadFn = func() settings.Settings { return settings.Settings{InstanceName: storedInstance} }

	t.Cleanup(func() {
		targetResolveOriginFn = origOrigin
		targetSelfHealthFn = origHealth
		targetOSHostnameFn = origOSHost
		targetSettingsLoadFn = origSettings
	})
}

func runTargetCmd(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	return captureRootCmd(t, stdin, args...)
}

func TestResolveLocalHostIdentity(t *testing.T) {
	stubLocalSelfIdentity(t, "http://127.0.0.1:6124", hosts.HealthInfo{
		Status:       "ok",
		Hostname:     "loom2.local",
		InstanceName: "loom2",
		CanonicalURL: "https://hk-loom2.tail1234.ts.net",
	}, true, "loom2.local", "")

	id := resolveLocalHostIdentity(t.Context())
	if id.canonicalURL != "https://hk-loom2.tail1234.ts.net" {
		t.Fatalf("canonicalURL = %q", id.canonicalURL)
	}
	if id.displayName != "loom2" || id.ownerHostName() != "loom2" {
		t.Fatalf("displayName=%q ownerHostName=%q", id.displayName, id.ownerHostName())
	}
	if !id.matchesName("loom2") || !id.matchesName("hk-loom2") {
		t.Fatalf("expected self name match, got %v", id.selfNames)
	}
}
