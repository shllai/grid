package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/tmux"

	"github.com/spf13/cobra"
)

func makeTempUnixSocket(t *testing.T) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "gmux.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %s: %v", sockPath, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return sockPath
}

func stubCallerContext(t *testing.T, termID, envSock, expectedSock, gridDir string) {
	t.Helper()
	origEnv := callerGmuxEnvFn
	origSock := callerGmuxSocketPathFn
	origStore := callerGridStoreFn
	callerGmuxEnvFn = func() (string, string) { return termID, envSock }
	callerGmuxSocketPathFn = func() (string, error) { return expectedSock, nil }
	callerGridStoreFn = func() (*gridpages.Store, error) {
		if gridDir == "" {
			return nil, os.ErrNotExist
		}
		return gridpages.OpenReadOnlyStore(gridDir, gridpages.StoreOptions{}), nil
	}
	t.Cleanup(func() {
		callerGmuxEnvFn = origEnv
		callerGmuxSocketPathFn = origSock
		callerGridStoreFn = origStore
	})
}

func writeStub(t *testing.T, dir, name, content string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatalf("writeStub %s: %v", p, err)
	}
	return p
}

func setOriginalTMUX(t *testing.T, val string) {
	t.Helper()
	orig := tmux.OriginalTMUX
	tmux.OriginalTMUX = val
	t.Cleanup(func() { tmux.OriginalTMUX = orig })
}

func runRootArgs(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	root := newRootCmd()
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	root.SetArgs(args)
	err := root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func findSubcmd(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	cmd, _, err := root.Find(path)
	if err != nil || cmd == nil {
		t.Fatalf("Find(%v): cmd=%v err=%v", path, cmd, err)
	}
	return cmd
}
