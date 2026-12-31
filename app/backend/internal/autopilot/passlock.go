package autopilot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"grid/internal/operator"
	"grid/internal/validate"
)

const (
	passLockPrefix     = "pass-"
	passPlanLockPrefix = "pass-plan."
	passLockSuffix     = ".lock"
)

// passLockPath resolves <dir>/pass-plan.<org>_<project>.lock for plan-scoped
// execution or <dir>/pass-<ws>.lock for non-plan workspace execution beside
// state.yaml. Because ValidateServerName forbids '.', plan and workspace pass
// locks are strictly disjoint and concurrent plans on one host never block
// each other.
func passLockPath(statePath, server string, plan operator.PlanKey) (string, error) {
	if !plan.IsZero() {
		if !plan.Valid() {
			return "", operatorInvalid("invalid plan key %q:%q", plan.Org, plan.Project)
		}
		return filepath.Join(filepath.Dir(statePath), passPlanLockPrefix+plan.FileToken()+passLockSuffix), nil
	}
	ws := operator.ServerLabel(server)
	if msg := validate.ValidateServerName(ws); msg != "" {
		return "", operatorInvalid("invalid server name %q: %s", ws, msg)
	}
	return filepath.Join(filepath.Dir(statePath), passLockPrefix+ws+passLockSuffix), nil
}

// acquirePassLock takes the plan's or workspace's exclusive, non-blocking pass lock.
func acquirePassLock(statePath, server string, plan operator.PlanKey) (release func(), busy bool, err error) {
	path, err := passLockPath(statePath, server, plan)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, fmt.Errorf("cannot create %s: %w", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("cannot open pass lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("cannot lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, false, nil
}

func passLocked(env Env, fn func() (*StepResult, error)) (*StepResult, error) {
	if env.DryRun {
		return fn()
	}
	release, busy, err := acquirePassLock(env.StatePath, env.Server, env.PlanKey)
	if err != nil {
		return newResult(false), err
	}
	if busy {
		res := newResult(false)
		res.Busy = true
		return res, nil
	}
	defer release()
	return fn()
}
