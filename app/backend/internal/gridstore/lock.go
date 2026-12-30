package gridstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"grid/internal/apphome"
)

const (
	// WriterLockVersion is the on-disk JSON schema version for server.lock.
	WriterLockVersion = 1
	// WriterLockFileName is the exclusive server writer lock filename inside GridDir.
	WriterLockFileName = "server.lock"
)

// ErrWriterLockHeld indicates another Grid server already holds server.lock.
var ErrWriterLockHeld = errors.New("gridstore: server writer lock held")

// WriterLockOwner describes the server process holding <gridDir>/server.lock.
type WriterLockOwner struct {
	LockVersion int    `json:"lock_version"`
	PID         int    `json:"pid"`
	HostID      string `json:"host_id,omitempty"`
	ServerMode  string `json:"server_mode,omitempty"`
	Version     string `json:"version,omitempty"`
	BindAddr    string `json:"bind_addr,omitempty"`
	StartedAt   string `json:"started_at"`
}

// WriterLockError is returned by AcquireWriterLock when server.lock is held by
// another active server process.
type WriterLockError struct {
	Path  string
	Owner *WriterLockOwner
	Err   error
}

func (e *WriterLockError) Error() string {
	if e.Owner != nil && e.Owner.PID > 0 {
		parts := []string{fmt.Sprintf("pid=%d", e.Owner.PID)}
		if e.Owner.ServerMode != "" {
			parts = append(parts, fmt.Sprintf("mode=%s", e.Owner.ServerMode))
		}
		if e.Owner.BindAddr != "" {
			parts = append(parts, fmt.Sprintf("bind=%s", e.Owner.BindAddr))
		}
		if e.Owner.StartedAt != "" {
			parts = append(parts, fmt.Sprintf("started_at=%s", e.Owner.StartedAt))
		}
		return fmt.Sprintf("gridstore: exclusive server lock %s held by active Grid server (%s)", e.Path, strings.Join(parts, ", "))
	}
	return fmt.Sprintf("gridstore: exclusive server lock %s held by another Grid server", e.Path)
}

func (e *WriterLockError) Unwrap() error {
	if e.Err != nil {
		return e.Err
	}
	return ErrWriterLockHeld
}

// WriterLockStatus reports the non-mutating probe state of <gridDir>/server.lock.
type WriterLockStatus struct {
	Path   string           `json:"path"`
	Exists bool             `json:"exists"`
	Held   bool             `json:"held"`
	Owner  *WriterLockOwner `json:"owner,omitempty"`
}

// WriterLock represents an exclusively held <gridDir>/server.lock OS flock.
type WriterLock struct {
	mu    sync.Mutex
	path  string
	f     *os.File
	owner WriterLockOwner
}

// AcquireDefaultWriterLock acquires <apphome.GridDir()>/server.lock.
func AcquireDefaultWriterLock(owner WriterLockOwner) (*WriterLock, error) {
	dir, err := apphome.GridDir()
	if err != nil {
		return nil, fmt.Errorf("gridstore: resolve GridDir: %w", err)
	}
	return AcquireWriterLock(dir, owner)
}

// AcquireWriterLock takes a non-blocking exclusive OS flock on <gridDir>/server.lock
// (mode 0600) and atomically writes the owner JSON metadata while holding the lock.
func AcquireWriterLock(gridDir string, owner WriterLockOwner) (*WriterLock, error) {
	if strings.TrimSpace(gridDir) == "" {
		return nil, errors.New("gridstore: empty gridDir for writer lock")
	}
	if err := os.MkdirAll(gridDir, dirMode); err != nil {
		return nil, fmt.Errorf("gridstore: mkdir %s: %w", gridDir, err)
	}
	lockPath := filepath.Join(gridDir, WriterLockFileName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, fmt.Errorf("gridstore: open writer lock %s: %w", lockPath, err)
	}
	_ = os.Chmod(lockPath, fileMode)

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, &WriterLockError{
				Path:  lockPath,
				Owner: readWriterLockOwnerWithRetry(lockPath),
				Err:   ErrWriterLockHeld,
			}
		}
		return nil, fmt.Errorf("gridstore: flock %s: %w", lockPath, err)
	}

	normalized := normalizeWriterLockOwner(owner, WriterLockOwner{})
	if err := writeWriterLockFile(f, normalized); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("gridstore: write writer lock %s: %w", lockPath, err)
	}

	return &WriterLock{
		path:  lockPath,
		f:     f,
		owner: normalized,
	}, nil
}

// ProbeWriterLock inspects <gridDir>/server.lock without creating directories or
// mutating lock contents.
func ProbeWriterLock(gridDir string) (WriterLockStatus, error) {
	lockPath := filepath.Join(gridDir, WriterLockFileName)
	info, err := os.Lstat(lockPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WriterLockStatus{Path: lockPath}, nil
		}
		return WriterLockStatus{}, fmt.Errorf("gridstore: stat writer lock %s: %w", lockPath, err)
	}
	if info.IsDir() {
		return WriterLockStatus{}, fmt.Errorf("gridstore: writer lock %s is a directory", lockPath)
	}

	f, err := os.OpenFile(lockPath, os.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WriterLockStatus{Path: lockPath}, nil
		}
		return WriterLockStatus{}, fmt.Errorf("gridstore: open writer lock %s: %w", lockPath, err)
	}
	defer func() { _ = f.Close() }()

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return WriterLockStatus{
				Path:   lockPath,
				Exists: true,
				Held:   true,
				Owner:  readWriterLockOwnerWithRetry(lockPath),
			}, nil
		}
		return WriterLockStatus{}, fmt.Errorf("gridstore: probe flock %s: %w", lockPath, err)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)

	return WriterLockStatus{
		Path:   lockPath,
		Exists: true,
		Held:   false,
		Owner:  readWriterLockOwner(lockPath),
	}, nil
}

// Path returns the server.lock file path.
func (l *WriterLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Owner returns a copy of the current owner metadata.
func (l *WriterLock) Owner() WriterLockOwner {
	if l == nil {
		return WriterLockOwner{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.owner
}

// UpdateOwner updates the metadata stored inside the currently held server.lock.
func (l *WriterLock) UpdateOwner(owner WriterLockOwner) error {
	if l == nil {
		return errors.New("gridstore: nil writer lock")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return errors.New("gridstore: writer lock is closed")
	}
	normalized := normalizeWriterLockOwner(owner, l.owner)
	if err := writeWriterLockFile(l.f, normalized); err != nil {
		return err
	}
	l.owner = normalized
	return nil
}

// Release truncates owner metadata while still holding LOCK_EX, unlocks, and
// closes the file descriptor without unlinking the inode.
func (l *WriterLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	// Clear owner metadata before releasing LOCK_EX so a clean shutdown is
	// distinguishable from a crashed stale owner without unlinking the flock inode.
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_ = f.Sync()
	unlockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	closeErr := f.Close()
	return errors.Join(unlockErr, closeErr)
}

func normalizeWriterLockOwner(owner, prev WriterLockOwner) WriterLockOwner {
	if owner.LockVersion == 0 {
		if prev.LockVersion != 0 {
			owner.LockVersion = prev.LockVersion
		} else {
			owner.LockVersion = WriterLockVersion
		}
	}
	if owner.PID == 0 {
		if prev.PID != 0 {
			owner.PID = prev.PID
		} else {
			owner.PID = os.Getpid()
		}
	}
	if owner.HostID == "" {
		owner.HostID = prev.HostID
	}
	if owner.ServerMode == "" {
		owner.ServerMode = prev.ServerMode
	}
	if owner.Version == "" {
		owner.Version = prev.Version
	}
	if owner.BindAddr == "" {
		owner.BindAddr = prev.BindAddr
	}
	if owner.StartedAt == "" {
		if prev.StartedAt != "" {
			owner.StartedAt = prev.StartedAt
		} else {
			owner.StartedAt = time.Now().UTC().Format(time.RFC3339)
		}
	}
	return owner
}

func writeWriterLockFile(f *os.File, owner WriterLockOwner) error {
	payload, err := json.MarshalIndent(owner, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	if _, err := f.Write(payload); err != nil {
		return err
	}
	return f.Sync()
}

func readWriterLockOwnerWithRetry(path string) *WriterLockOwner {
	for i := 0; i < 6; i++ {
		if owner := readWriterLockOwner(path); owner != nil {
			return owner
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func readWriterLockOwner(path string) *WriterLockOwner {
	raw, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var owner WriterLockOwner
	if err := json.Unmarshal(raw, &owner); err != nil {
		return nil
	}
	return &owner
}
