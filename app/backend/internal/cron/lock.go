package cron

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"grid/internal/filelock"
)

// lock.go — tick serialization (R14) and continuous server process ownership:
// non-blocking flock on cron/.lock (tick lock) and the cron/ directory inode
// (entry-mutation lock).

// ErrTickHeld is the sentinel returned when another invoker holds the tick
// lock. Callers treat it as a clean, quiet no-op.
var ErrTickHeld = errors.New("cron: tick lock held by another invoker")

type processOwnerEntry struct {
	tickMu    sync.Mutex
	entriesMu sync.Mutex
	tickFile  *os.File
	dirFile   *os.File
	released  bool
}

var (
	processOwnersMu sync.Mutex
	processOwners   = map[string]*processOwnerEntry{}
)

func canonicalDir(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(dir)
}

func lookupProcessOwner(dir string) *processOwnerEntry {
	key := canonicalDir(dir)
	processOwnersMu.Lock()
	defer processOwnersMu.Unlock()
	return processOwners[key]
}

// AcquireProcessOwner acquires and holds the OS flocks on both <cronDir>/.lock
// and the <cronDir> directory inode for the server's lifetime while serializing
// in-process server ticks and entry mutations via Go mutexes. External processes
// attempting `cron tick` fail with ErrTickHeld and external entry writers fail
// with ErrEntriesBusy until release is called.
func AcquireProcessOwner(cronDir string) (release func(), err error) {
	if err := EnsureDir(cronDir); err != nil {
		return nil, err
	}
	tickPath := LockPath(cronDir)
	tickF, err := os.OpenFile(tickPath, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, fmt.Errorf("cron: open tick lock %s: %w", tickPath, err)
	}
	_ = os.Chmod(tickPath, fileMode)
	if err := syscall.Flock(int(tickF.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = tickF.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrTickHeld
		}
		return nil, fmt.Errorf("cron: flock tick lock %s: %w", tickPath, err)
	}

	dirF, err := os.Open(cronDir)
	if err != nil {
		_ = syscall.Flock(int(tickF.Fd()), syscall.LOCK_UN)
		_ = tickF.Close()
		return nil, fmt.Errorf("cron: open dir lock %s: %w", cronDir, err)
	}
	if err := filelock.TryExclusive(dirF); err != nil {
		_ = dirF.Close()
		_ = syscall.Flock(int(tickF.Fd()), syscall.LOCK_UN)
		_ = tickF.Close()
		if errors.Is(err, filelock.ErrBusy) {
			return nil, ErrEntriesBusy
		}
		return nil, fmt.Errorf("cron: flock dir lock %s: %w", cronDir, err)
	}

	key := canonicalDir(cronDir)
	entry := &processOwnerEntry{tickFile: tickF, dirFile: dirF}
	processOwnersMu.Lock()
	if _, exists := processOwners[key]; exists {
		processOwnersMu.Unlock()
		_ = syscall.Flock(int(dirF.Fd()), syscall.LOCK_UN)
		_ = dirF.Close()
		_ = syscall.Flock(int(tickF.Fd()), syscall.LOCK_UN)
		_ = tickF.Close()
		return nil, ErrTickHeld
	}
	processOwners[key] = entry
	processOwnersMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			entry.tickMu.Lock()
			entry.entriesMu.Lock()
			entry.released = true
			processOwnersMu.Lock()
			if cur, ok := processOwners[key]; ok && cur == entry {
				delete(processOwners, key)
			}
			processOwnersMu.Unlock()
			_ = syscall.Flock(int(entry.dirFile.Fd()), syscall.LOCK_UN)
			_ = entry.dirFile.Close()
			entry.dirFile = nil
			_ = syscall.Flock(int(entry.tickFile.Fd()), syscall.LOCK_UN)
			_ = entry.tickFile.Close()
			entry.tickFile = nil
			entry.entriesMu.Unlock()
			entry.tickMu.Unlock()
		})
	}, nil
}

// ProbeLocks non-mutatingly checks whether <cronDir>/.lock or the <cronDir>
// directory inode are currently held by OS flocks.
func ProbeLocks(cronDir string) (tickHeld, entriesHeld bool, err error) {
	info, statErr := os.Lstat(cronDir)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return false, false, nil
		}
		return false, false, statErr
	}
	if !info.IsDir() {
		return false, false, fmt.Errorf("cron: %s is not a directory", cronDir)
	}

	tickPath := LockPath(cronDir)
	if _, lerr := os.Lstat(tickPath); lerr == nil {
		tf, oerr := os.OpenFile(tickPath, os.O_RDONLY, 0)
		if oerr != nil && !errors.Is(oerr, os.ErrNotExist) {
			return false, false, oerr
		}
		if tf != nil {
			err := syscall.Flock(int(tf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if errors.Is(err, syscall.EWOULDBLOCK) {
				tickHeld = true
			} else if err == nil {
				_ = syscall.Flock(int(tf.Fd()), syscall.LOCK_UN)
			} else {
				_ = tf.Close()
				return false, false, err
			}
			_ = tf.Close()
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return false, false, lerr
	}

	df, derr := os.Open(cronDir)
	if derr != nil {
		if errors.Is(derr, os.ErrNotExist) {
			return tickHeld, false, nil
		}
		return tickHeld, false, derr
	}
	if ferr := filelock.TryExclusive(df); errors.Is(ferr, filelock.ErrBusy) {
		entriesHeld = true
	} else if ferr == nil {
		_ = syscall.Flock(int(df.Fd()), syscall.LOCK_UN)
	} else {
		_ = df.Close()
		return tickHeld, false, ferr
	}
	_ = df.Close()

	return tickHeld, entriesHeld, nil
}

func acquireLockForDir(dir string) (release func(), err error) {
	if owner := lookupProcessOwner(dir); owner != nil {
		owner.tickMu.Lock()
		if !owner.released {
			return owner.tickMu.Unlock, nil
		}
		owner.tickMu.Unlock()
	}
	return acquireLock(LockPath(dir))
}

// acquireLock takes the non-blocking exclusive flock on path. The returned
// release func unlocks and closes. The parent dir must exist.
func acquireLock(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrTickHeld
		}
		return nil, err
	}
	return func() {
		// Closing f drops the flock regardless, so an unlock failure changes nothing.
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
