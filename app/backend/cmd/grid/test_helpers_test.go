package main

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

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
