package main

import (
	"errors"
	"testing"

	"grid/internal/serverruntime"
	"grid/internal/snapshot"
)

func TestBuildHostOperatorLoopFillsLoopWhenResolvable(t *testing.T) {
	rt := serverruntime.New(serverruntime.Options{
		ResolveSelf: func() (string, error) { return "/opt/rk", nil },
	})
	hl, ok := rt.BuildHostOperatorLoop(snapshot.NewStore(t.TempDir()))
	if !ok || hl == nil {
		t.Fatalf("BuildHostOperatorLoop = (%v, %v), want non-nil true", hl, ok)
	}
}

func TestBuildHostOperatorLoopDisabledWhenBinaryUnresolvable(t *testing.T) {
	rt := serverruntime.New(serverruntime.Options{
		ResolveSelf: func() (string, error) { return "", errors.New("no executable") },
	})
	hl, ok := rt.BuildHostOperatorLoop(nil)
	if ok || hl != nil {
		t.Fatalf("BuildHostOperatorLoop = (%v, %v), want nil false", hl, ok)
	}
}
