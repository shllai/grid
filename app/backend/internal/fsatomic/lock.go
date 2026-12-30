package fsatomic

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrLockTimeout means another process held the lock past the wait limit.
var ErrLockTimeout = errors.New("file lock is busy")

type dirLockOwner struct {
	PID   int    `json:"pid"`
	TS    int64  `json:"ts"`
	Token string `json:"token"`
}

func newLockToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%d-%d-%s", os.Getpid(), time.Now().UnixNano(), hex.EncodeToString(b[:]))
}

func isDirLockStale(dirPath string, staleTTL time.Duration) bool {
	if staleTTL <= 0 {
		return false
	}
	ownerPath := filepath.Join(dirPath, "owner.json")
	if raw, err := os.ReadFile(ownerPath); err == nil {
		var owner dirLockOwner
		if json.Unmarshal(raw, &owner) == nil && owner.TS > 0 {
			age := time.Since(time.UnixMilli(owner.TS))
			return age >= staleTTL
		}
	}
	info, err := os.Stat(dirPath)
	if err != nil {
		return false
	}
	return time.Since(info.ModTime()) >= staleTTL
}

// AcquireDirLock takes an exclusive cross-process directory lock via atomic
// os.Mkdir, storing owner metadata ({pid, ts, token}) inside dirPath so stale
// locks left by crashed writers can be safely reaped without deleting a new
// holder's lock. Compatible with Desktop Shell's hosts-yaml.ts .wlock protocol.
func AcquireDirLock(dirPath string, wait, poll, staleTTL time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		err := os.Mkdir(dirPath, 0o700)
		if err == nil {
			token := newLockToken()
			owner := dirLockOwner{
				PID:   os.Getpid(),
				TS:    time.Now().UnixMilli(),
				Token: token,
			}
			if data, mErr := json.Marshal(owner); mErr == nil {
				_ = os.WriteFile(filepath.Join(dirPath, "owner.json"), data, 0o600)
			}
			return func() {
				ownerPath := filepath.Join(dirPath, "owner.json")
				if raw, rErr := os.ReadFile(ownerPath); rErr == nil {
					var cur dirLockOwner
					if json.Unmarshal(raw, &cur) == nil && cur.Token != "" && cur.Token != token {
						return
					}
				}
				relPath := fmt.Sprintf("%s.rel-%s", dirPath, token)
				if rErr := os.Rename(dirPath, relPath); rErr == nil {
					_ = os.RemoveAll(relPath)
					return
				}
				_ = os.RemoveAll(dirPath)
			}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("dir lock %s: %w", dirPath, err)
		}
		if isDirLockStale(dirPath, staleTTL) {
			reapPath := fmt.Sprintf("%s.reap-%s", dirPath, newLockToken())
			if rErr := os.Rename(dirPath, reapPath); rErr == nil {
				_ = os.RemoveAll(reapPath)
				continue
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("%w: %s", ErrLockTimeout, dirPath)
		}
		time.Sleep(min(remaining, poll))
	}
}

// AcquireLock takes an exclusive flock on a persistent sidecar. The caller
// must release it after the operation and leave the sidecar in place so all
// writers continue to lock the same inode.
func AcquireLock(path string, wait, poll time.Duration) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	deadline := time.Now().Add(wait)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = f.Close()
			return nil, fmt.Errorf("%w: %s: %w", ErrLockTimeout, path, err)
		}
		time.Sleep(min(remaining, poll))
	}
}
