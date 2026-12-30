package operator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"grid/internal/apphome"
	"grid/internal/filelock"
	"grid/internal/fsatomic"
	"grid/internal/tmux"

	"gopkg.in/yaml.v3"
)

const (
	// dirMode / fileMode are the state dir and file permission classes
	// (notes can carry agent output).
	dirMode  = 0o700
	fileMode = 0o600

	// DefaultServer is the label of tmux's default server.
	DefaultServer = "default"

	// HostStateFileName is the single host-level operator state file name.
	HostStateFileName = "state.yaml"

	stateSubdir = "operator"
	lockSuffix  = ".lock"

	keyVersion               = "version"
	keyMigratedLegacy        = "migrated_legacy"
	keyAttempts              = "attempts"
	keyWatches               = "watches"
	keyBranchMap             = "branch_map"
	keyLastCheck             = "last_check_at"
	keyWorkspaceLastCheck    = "workspace_last_check_at"
	keyWorkspaceMissingSince = "workspace_missing_since"
	keyPlanDone              = "plan_done"
)

// lockTimeout bounds how long a writer waits for the sidecar lock before
// failing with ErrBusy; a var so tests can shrink it.
var lockTimeout = 5 * time.Second

// ErrBusy is returned when the state file's lock stays held past lockTimeout.
var ErrBusy = errors.New("operator state file busy")

// errNoWrite is returned by a Mutate callback that decided nothing changed:
// the lock is released and no file is written.
var errNoWrite = errors.New("operator: no change to write")

// clock is the single timestamp source for every state mutation; tests
// replace it.
var clock = time.Now

// socketPathFn is the tmux socket-path query seam (retained for legacy adopt).
var socketPathFn = tmux.SocketPath

func nowRFC3339() string {
	return clock().UTC().Format(time.RFC3339)
}

// ServerLabel is the server's display label: the empty server is `default`.
func ServerLabel(server string) string {
	if server == "" {
		return DefaultServer
	}
	return server
}

// HostStatePath resolves <state home>/operator/state.yaml — the single
// host-level durable store for all operator attempts and watches.
func HostStatePath() (string, error) {
	root, err := apphome.StateDir()
	if err != nil {
		return "", fmt.Errorf("resolving operator state path: %w", err)
	}
	return filepath.Join(root, stateSubdir, HostStateFileName), nil
}

// ServerSocketPath returns the named tmux server's socket path, or "" when it
// cannot be queried (retained for `xk operator adopt`).
func ServerSocketPath(ctx context.Context, server string) string {
	p, err := socketPathFn(ctx, server)
	if err != nil {
		return ""
	}
	return p
}

// Load reads the state file tolerantly and without locking: a missing file is
// an empty state, an unparsable file is a hard error naming the path.
// fsatomic writes guarantee a reader sees the old or the complete new file.
func Load(path string) (*State, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return newState(), nil
		}
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	data := map[string]interface{}{}
	if len(raw) > 0 {
		if err := yaml.Unmarshal(raw, &data); err != nil {
			return nil, fmt.Errorf("cannot parse %s: %w", path, err)
		}
	}
	return stateFromMap(path, data)
}

func newState() *State {
	return &State{
		Version:               StateVersion,
		Attempts:              []Attempt{},
		Watches:               []Watch{},
		BranchMap:             map[string]BranchMapEntry{},
		WorkspaceLastCheckAt:  map[string]string{},
		WorkspaceMissingSince: map[string]string{},
		PlanDone:              map[string]string{},
		extra:                 map[string]interface{}{},
	}
}

func isOwnedTopKey(k string) bool {
	switch k {
	case keyVersion, keyMigratedLegacy, keyAttempts, keyWatches, keyBranchMap,
		keyLastCheck, keyWorkspaceLastCheck, keyWorkspaceMissingSince, keyPlanDone:
		return true
	}
	return false
}

func stateFromMap(path string, data map[string]interface{}) (*State, error) {
	st := newState()
	for k, v := range data {
		if !isOwnedTopKey(k) {
			st.extra[k] = v
		}
	}
	if err := decodeSection(data, keyVersion, &st.Version); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st.Version == 0 {
		st.Version = StateVersion
	}
	if err := decodeSection(data, keyMigratedLegacy, &st.MigratedLegacy); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyAttempts, &st.Attempts); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyWatches, &st.Watches); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyBranchMap, &st.BranchMap); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyLastCheck, &st.LastCheckAt); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyWorkspaceLastCheck, &st.WorkspaceLastCheckAt); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyWorkspaceMissingSince, &st.WorkspaceMissingSince); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decodeSection(data, keyPlanDone, &st.PlanDone); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	normalizeState(st)
	return st, nil
}

func normalizeState(st *State) {
	if st.Version == 0 {
		st.Version = StateVersion
	}
	if st.Attempts == nil {
		st.Attempts = []Attempt{}
	}
	if st.Watches == nil {
		st.Watches = []Watch{}
	}
	if st.BranchMap == nil {
		st.BranchMap = map[string]BranchMapEntry{}
	}
	if st.WorkspaceLastCheckAt == nil {
		st.WorkspaceLastCheckAt = map[string]string{}
	}
	if st.WorkspaceMissingSince == nil {
		st.WorkspaceMissingSince = map[string]string{}
	}
	if st.PlanDone == nil {
		st.PlanDone = map[string]string{}
	}
	for i := range st.Attempts {
		normalizeAttempt(&st.Attempts[i])
	}
	for i := range st.Watches {
		normalizeWatch(&st.Watches[i])
	}
}

// decodeSection re-decodes an owned top-level section into its typed form,
// dropping any in-section drift. A missing/null section leaves out unchanged.
func decodeSection(data map[string]interface{}, key string, out interface{}) error {
	raw, ok := data[key]
	if !ok || raw == nil {
		return nil
	}
	b, err := yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("cannot decode %s section: %w", key, err)
	}
	if err := yaml.Unmarshal(b, out); err != nil {
		return fmt.Errorf("cannot decode %s section: %w", key, err)
	}
	return nil
}

func normalizeAttempt(a *Attempt) {
	if a.Escalated == nil {
		a.Escalated = map[string]interface{}{}
	}
	if a.PR != nil && a.PR.Last == nil {
		a.PR.Last = map[string]interface{}{}
	}
}

func normalizeWatch(w *Watch) {
	if w.Scope == nil {
		w.Scope = map[string]interface{}{}
	}
	if w.Last == nil {
		w.Last = map[string]interface{}{}
	}
}

// marshal renders the state: unknown top-level keys verbatim, the owned
// sections from the typed fields.
func (s *State) marshal() ([]byte, error) {
	out := make(map[string]interface{}, len(s.extra)+9)
	for k, v := range s.extra {
		out[k] = v
	}
	out[keyVersion] = StateVersion
	if s.MigratedLegacy {
		out[keyMigratedLegacy] = true
	}
	attempts := s.Attempts
	if attempts == nil {
		attempts = []Attempt{}
	}
	watches := s.Watches
	if watches == nil {
		watches = []Watch{}
	}
	bm := s.BranchMap
	if bm == nil {
		bm = map[string]BranchMapEntry{}
	}
	out[keyAttempts] = attempts
	out[keyWatches] = watches
	out[keyBranchMap] = bm
	if s.LastCheckAt != "" {
		out[keyLastCheck] = s.LastCheckAt
	}
	if len(s.WorkspaceLastCheckAt) > 0 {
		out[keyWorkspaceLastCheck] = s.WorkspaceLastCheckAt
	}
	if len(s.WorkspaceMissingSince) > 0 {
		out[keyWorkspaceMissingSince] = s.WorkspaceMissingSince
	}
	if len(s.PlanDone) > 0 {
		out[keyPlanDone] = s.PlanDone
	}
	return yaml.Marshal(out)
}

// Mutate is the read-modify-write skeleton every writer runs: take the
// sidecar lock, re-read the file (external writes win), run one-time legacy
// migration when targeting state.yaml before migrated_legacy is set, apply fn
// to the typed state, write atomically, release. An fn error or errNoWrite
// writes nothing; success is returned only after the rename. The lock is held
// on the sidecar, never the data file, because fsatomic replaces the data file
// by rename.
func Mutate(path string, fn func(*State) error) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return fmt.Errorf("cannot create %s: %w", filepath.Dir(path), err)
	}
	// If the current process owns the continuous state.yaml.lock OS flock,
	// serialize in-process mutations on the owner's Go mutex instead of
	// re-flocking from a second file description.
	if owner := lookupProcessOwner(path); owner != nil {
		owner.mu.Lock()
		released := owner.released
		if !released {
			defer owner.mu.Unlock()
			return mutateLocked(path, fn)
		}
		owner.mu.Unlock()
	}

	release, err := acquireLock(path + lockSuffix)
	if err != nil {
		return err
	}
	defer release()
	return mutateLocked(path, fn)
}

func mutateLocked(path string, fn func(*State) error) error {
	st, err := Load(path)
	if err != nil {
		return err
	}
	if filepath.Base(path) == HostStateFileName && !st.MigratedLegacy {
		if _, _, mErr := migrateLegacyIfPresentLocked(path, st); mErr != nil {
			return mErr
		}
		st.MigratedLegacy = true
	}
	if err := fn(st); err != nil {
		if errors.Is(err, errNoWrite) {
			return nil
		}
		return err
	}
	out, err := st.marshal()
	if err != nil {
		return fmt.Errorf("cannot marshal %s: %w", path, err)
	}
	if err := fsatomic.WriteFile(path, out, fileMode); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}

type processOwnerEntry struct {
	mu       sync.Mutex
	f        *os.File
	released bool
}

var (
	processOwnersMu sync.Mutex
	processOwners   = map[string]*processOwnerEntry{}
)

func canonicalStatePath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(path)
}

func lookupProcessOwner(path string) *processOwnerEntry {
	key := canonicalStatePath(path)
	processOwnersMu.Lock()
	defer processOwnersMu.Unlock()
	return processOwners[key]
}

// AcquireProcessOwner acquires and holds the OS flock on <statePath>.lock for
// the server's lifetime while routing in-process Mutate calls for statePath
// through an in-process mutex. External processes attempting to lock
// state.yaml.lock fail with ErrBusy until release is called.
func AcquireProcessOwner(statePath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(statePath), dirMode); err != nil {
		return nil, fmt.Errorf("cannot create %s: %w", filepath.Dir(statePath), err)
	}
	lockPath := statePath + lockSuffix
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, fmt.Errorf("cannot open lock %s: %w", lockPath, err)
	}
	_ = os.Chmod(lockPath, fileMode)
	if err := filelock.TryExclusive(f); err != nil {
		_ = f.Close()
		if errors.Is(err, filelock.ErrBusy) {
			return nil, fmt.Errorf("%w: %s held by another process", ErrBusy, lockPath)
		}
		return nil, fmt.Errorf("cannot lock %s: %w", lockPath, err)
	}

	key := canonicalStatePath(statePath)
	entry := &processOwnerEntry{f: f}
	processOwnersMu.Lock()
	if _, exists := processOwners[key]; exists {
		processOwnersMu.Unlock()
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s already owned in-process", ErrBusy, lockPath)
	}
	processOwners[key] = entry
	processOwnersMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Lock()
			entry.released = true
			processOwnersMu.Lock()
			if cur, ok := processOwners[key]; ok && cur == entry {
				delete(processOwners, key)
			}
			processOwnersMu.Unlock()
			_ = syscall.Flock(int(entry.f.Fd()), syscall.LOCK_UN)
			_ = entry.f.Close()
			entry.f = nil
			entry.mu.Unlock()
		})
	}, nil
}

// ProbeStateLock non-mutatingly checks whether <statePath>.lock exists and is
// currently locked via OS flock.
func ProbeStateLock(statePath string) (held bool, err error) {
	lockPath := statePath + lockSuffix
	info, statErr := os.Lstat(lockPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return false, nil
		}
		return false, statErr
	}
	if info.IsDir() {
		return false, fmt.Errorf("operator state lock %s is a directory", lockPath)
	}
	f, err := os.OpenFile(lockPath, os.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = f.Close() }()
	if err := filelock.TryExclusive(f); err != nil {
		if errors.Is(err, filelock.ErrBusy) {
			return true, nil
		}
		return false, err
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false, nil
}

// acquireLock takes the exclusive flock on the sidecar, polling non-blocking
// until lockTimeout. The returned release func unlocks and closes.
func acquireLock(lockPath string) (release func(), err error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, fmt.Errorf("cannot open lock %s: %w", lockPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	if err := filelock.Exclusive(ctx, f); err != nil {
		_ = f.Close()
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: %s held past %s", ErrBusy, lockPath, lockTimeout)
		}
		return nil, fmt.Errorf("cannot lock %s: %w", lockPath, err)
	}
	return func() { _ = f.Close() }, nil
}
