package serverruntime

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"grid/internal/riff"
)

func TestBuildWtCreateEnv_StripsLeakedHostInitForNonFabRepo(t *testing.T) {
	base := []string{"PATH=/usr/bin", "WORKTREE_INIT_SCRIPT=fab sync", "HOME=/tmp/home"}

	t.Run("strips leaked host WORKTREE_INIT_SCRIPT when repo has no fab and no .envrc", func(t *testing.T) {
		repo := t.TempDir()
		env := BuildWtCreateEnv(base, repo, false)
		for _, kv := range env {
			if strings.HasPrefix(kv, "WORKTREE_INIT_SCRIPT=") {
				t.Fatalf("expected WORKTREE_INIT_SCRIPT to be stripped, got %q", kv)
			}
		}
		if !slices.Contains(env, "GIT_CONFIG_COUNT=1") {
			t.Fatalf("expected git config env vars, got %v", env)
		}
	})

	t.Run("keeps WORKTREE_INIT_SCRIPT when repo has fab/", func(t *testing.T) {
		repo := t.TempDir()
		env := BuildWtCreateEnv(base, repo, true)
		if !slices.Contains(env, "WORKTREE_INIT_SCRIPT=fab sync") {
			t.Fatalf("expected WORKTREE_INIT_SCRIPT preserved for fab repo, got %v", env)
		}
	})

	t.Run("strips host WORKTREE_INIT_SCRIPT invoking fab even when non-fab repo defines its own non-fab .envrc script", func(t *testing.T) {
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, ".envrc"), []byte("export WORKTREE_INIT_SCRIPT=\"pnpm install\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := BuildWtCreateEnv(base, repo, false)
		for _, kv := range env {
			if strings.HasPrefix(kv, "WORKTREE_INIT_SCRIPT=") {
				t.Fatalf("expected fab-invoking host WORKTREE_INIT_SCRIPT to be stripped, got %q", kv)
			}
		}
	})

	t.Run("keeps non-fab host WORKTREE_INIT_SCRIPT when non-fab repo defines its own .envrc script", func(t *testing.T) {
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, ".envrc"), []byte("export WORKTREE_INIT_SCRIPT=\"pnpm install\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		nonFabBase := []string{"PATH=/usr/bin", "WORKTREE_INIT_SCRIPT=pnpm install", "HOME=/tmp/home"}
		env := BuildWtCreateEnv(nonFabBase, repo, false)
		if !slices.Contains(env, "WORKTREE_INIT_SCRIPT=pnpm install") {
			t.Fatalf("expected non-fab WORKTREE_INIT_SCRIPT preserved, got %v", env)
		}
	})
}

func TestDecodeWtCreateResult_Exit7KeptWorktreeAndSuccess(t *testing.T) {
	t.Run("decodes exit 7 wt init failed receipt into *riff.WtCreateError with Kept", func(t *testing.T) {
		stdout := `{"ok":false,"result":{"path":"/tmp/wt/shl-1","name":"shl-1","init":"fab sync"},"error":{"code":7,"message":"wt init failed: exit 1"}}`
		_, err := decodeWtCreateResult(stdout, "", errors.New("exit status 7"))
		var wtErr *riff.WtCreateError
		if !errors.As(err, &wtErr) {
			t.Fatalf("expected *riff.WtCreateError, got %T: %v", err, err)
		}
		if wtErr.Code != 7 || wtErr.KeptPath() != "/tmp/wt/shl-1" || wtErr.Kept.Name != "shl-1" {
			t.Fatalf("unexpected WtCreateError: %+v (Kept=%+v)", wtErr, wtErr.Kept)
		}
	})

	t.Run("decodes standard ok=true receipt", func(t *testing.T) {
		stdout := `{"ok":true,"result":{"path":"/tmp/wt/shl-2","branch":"feat-2","base_sha":"abc123"}}`
		got, err := decodeWtCreateResult(stdout, "", nil)
		if err != nil {
			t.Fatalf("decodeWtCreateResult: %v", err)
		}
		if got.Path != "/tmp/wt/shl-2" || got.Branch != "feat-2" || got.BaseSHA != "abc123" {
			t.Fatalf("got = %+v", got)
		}
	})
}
