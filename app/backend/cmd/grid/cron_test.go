package main

import (
	"bytes"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/api"
	"grid/internal/gridpages"
	"grid/internal/settings"

	"github.com/spf13/cobra"
)

var activeCronSrv *api.Server

// runCronCmd drives `grid cron <args...>` through the real cobra Execute() seam
// so flag parsing and exit classification run exactly as in production.
func runCronCmd(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := newRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"cron"}, args...))
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

// stubCronDir redirects XDG_STATE_HOME / cron dir to a temp dir and starts an
// isolated api.Server for gridclient-backed cron CLI tests.
func stubCronDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	stateHome := filepath.Join(root, "state")
	cfgDir := filepath.Join(root, "config")
	dir := filepath.Join(stateHome, "grid", "cron")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv(settings.ConfigDirEnv, cfgDir)
	t.Setenv("GRID_CONFIG_DIR", cfgDir)

	store := gridpages.NewIntegratedStore(filepath.Join(stateHome, "grid", "grid"), gridpages.StoreOptions{})
	svc := gridpages.NewService(store, nil, gridpages.ServiceOptions{})

	router, srv := api.NewTestRouterAndServerWithOptions(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		"cron-test-host",
		api.RouterOptions{ServerMode: api.ServerModeHeadless},
	)
	srv.SetGridService(svc)
	srv.SetCronDirFn(func() (string, error) { return dir, nil })
	srv.SetNowFn(func() time.Time { return cronNowFn() })
	ts := httptest.NewServer(router)
	setGridOriginEnv(t, ts.URL)

	orig := cronDirFn
	origHosts := hostsPathFn
	prevCronSrv := activeCronSrv
	cronDirFn = func() (string, error) { return dir, nil }
	hostsPathFn = func() (string, error) { return filepath.Join(cfgDir, "hosts.yaml"), nil }
	activeCronSrv = srv
	t.Cleanup(func() {
		ts.Close()
		_ = store.Close()
		cronDirFn = orig
		hostsPathFn = origHosts
		activeCronSrv = prevCronSrv
	})
	return dir
}

// stubCronTMUX is retained as a no-op helper for legacy cron test fixtures.
func stubCronTMUX(t *testing.T) {
	t.Helper()
}

// TestCronServerResolution pins the -L > default precedence.
func TestCronServerResolution(t *testing.T) {
	newCronLeaf := func(serverFlag string) *cobra.Command {
		root := newRootCmd()
		leaf := findSubcmd(t, root, "cron", "list")
		if serverFlag != "" {
			if err := leaf.ParseFlags([]string{"-L", serverFlag}); err != nil {
				t.Fatal(err)
			}
		}
		return leaf
	}

	if got := cronServer(newCronLeaf("")); got != "default" {
		t.Errorf("cronServer() = %q, want %q", got, "default")
	}

	if got := cronServer(newCronLeaf("other")); got != "other" {
		t.Errorf("cronServer() = %q, want -L to win", got)
	}
}

// TestCronSlugValidation: the resolved name must pass cron.ValidSlug before
// any path is built — a crafted -L value errors instead of reaching the state dir.
func TestCronSlugValidation(t *testing.T) {
	newCronLeaf := func(serverFlag string) *cobra.Command {
		root := newRootCmd()
		leaf := findSubcmd(t, root, "cron", "list")
		if serverFlag != "" {
			if err := leaf.ParseFlags([]string{"-L", serverFlag}); err != nil {
				t.Fatal(err)
			}
		}
		return leaf
	}

	if _, err := cronSlug(newCronLeaf("../escape")); err == nil || !strings.Contains(err.Error(), "invalid server slug") {
		t.Errorf("cronSlug() error = %v, want an invalid-slug error", err)
	}
	if _, err := cronSlug(newCronLeaf("bad.name")); err == nil {
		t.Error("cronSlug() = nil error for a slug with a dot, want invalid")
	}
	if slug, err := cronSlug(newCronLeaf("work_1-a")); err != nil || slug != "work_1-a" {
		t.Errorf("cronSlug() = %q, %v, want work_1-a, nil", slug, err)
	}
}

// TestCronFamilyRegistered: the root gains exactly one cron row, and the
// family lists its seven verbs with the shared -L flag inherited.
func TestCronFamilyRegistered(t *testing.T) {
	found := false
	count := 0
	for _, c := range newRootCmd().Commands() {
		if c.Name() == "cron" {
			count++
			for _, sub := range c.Commands() {
				switch sub.Name() {
				case "add", "edit", "list", "rm", "mute", "pin", "tick":
				default:
					t.Errorf("unexpected cron subcommand %q", sub.Name())
				}
				if sub.Flag("server") == nil {
					t.Errorf("cron %s does not inherit the -L/--server flag", sub.Name())
				}
			}
			if len(c.Commands()) != 7 {
				t.Errorf("cron has %d subcommands, want exactly 7 (add, edit, list, rm, mute, pin, tick)", len(c.Commands()))
			}
			found = true
		}
	}
	if !found {
		t.Fatal("cron command not registered on root")
	}
	if count != 1 {
		t.Errorf("cron registered %d times on root, want 1", count)
	}
}

// TestCronTickRejectsServerFlag: tick sweeps every live server, so an
// explicitly-set inherited -L is a usage error (exit 2) naming the flag.
func TestCronTickRejectsServerFlag(t *testing.T) {
	stubCronDir(t)
	_, _, err := runCronCmd(t, "-L", "work", "tick")
	if err == nil {
		t.Fatal("tick -L work: err = nil, want a usage error")
	}
	if code := exitCode(err); code != exitUsage {
		t.Errorf("tick -L work: exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(err.Error(), "--server") {
		t.Errorf("err = %v, want the rejection naming --server", err)
	}
}

func TestCronTargetServerHelp(t *testing.T) {
	stdout, _, err := runCronCmd(t, "add", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--target-server ops", "{server} is the target's server"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("add help missing %q", want)
		}
	}
	if !strings.Contains(newCronCmd().Long, "{server} is the server the target lives on") {
		t.Errorf("family help missing the target server meaning of {server}")
	}
}
