package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func findSubcmd(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	cmd, _, err := root.Find(path)
	if err != nil || cmd == nil {
		t.Fatalf("Find(%v): cmd=%v err=%v", path, cmd, err)
	}
	return cmd
}

func hmChildEnv(home, stateHome string, extra ...string) []string {
	scrub := map[string]bool{
		"HOME": true, "XDG_STATE_HOME": true, "XDG_CONFIG_HOME": true,
		"TMUX": true, "TMUX_PANE": true, "TMUX_TMPDIR": true,
		"GRID_HOST": true, "GRID_PORT": true, "GRID_CONFIG_DIR": true, "GRID_TMUX_CONF": true,
		"GRID_SERVER_ALLOWLIST": true, "GRID_DAEMON_LOG": true, "LOG_LEVEL": true,
	}
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); scrub[k] {
			continue
		}
		env = append(env, kv)
	}
	return withFixtureGigPath(append(append(env, "HOME="+home, "XDG_STATE_HOME="+stateHome), extra...))
}

func hmRun(t *testing.T, bin string, env []string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("%s %s failed: %v\nstderr: %s", bin, strings.Join(args, " "), err, stderr)
	}
	return string(out)
}
