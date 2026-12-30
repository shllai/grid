package gridstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"grid/internal/apphome"
	"grid/internal/cron"
	"grid/internal/filelock"
	"grid/internal/operator"
)

const defaultPreflightHTTPTimeout = 2 * time.Second

// WriterPreflightStatus is the closed-set outcome of EvaluateWriterPreflight.
type WriterPreflightStatus string

const (
	WriterPreflightClean              WriterPreflightStatus = "clean"
	WriterPreflightUpgradeReady       WriterPreflightStatus = "upgrade_ready"
	WriterPreflightObsoleteWriters    WriterPreflightStatus = "obsolete_writers_detected"
	WriterPreflightIncompatibleSchema WriterPreflightStatus = "incompatible_schema"
)

// String returns the canonical wire string.
func (s WriterPreflightStatus) String() string {
	//exhaustive:enforce
	switch s {
	case WriterPreflightClean:
		return "clean"
	case WriterPreflightUpgradeReady:
		return "upgrade_ready"
	case WriterPreflightObsoleteWriters:
		return "obsolete_writers_detected"
	case WriterPreflightIncompatibleSchema:
		return "incompatible_schema"
	}
	return string(s)
}

// ParseWriterPreflightStatus parses a canonical WriterPreflightStatus string.
func ParseWriterPreflightStatus(s string) (WriterPreflightStatus, error) {
	switch s {
	case string(WriterPreflightClean):
		return WriterPreflightClean, nil
	case string(WriterPreflightUpgradeReady):
		return WriterPreflightUpgradeReady, nil
	case string(WriterPreflightObsoleteWriters):
		return WriterPreflightObsoleteWriters, nil
	case string(WriterPreflightIncompatibleSchema):
		return WriterPreflightIncompatibleSchema, nil
	default:
		return "", fmt.Errorf("%w: unknown writer preflight status %q", ErrInvalidEnum, s)
	}
}

// ObsoleteWriterKind is the closed-set classification for preflight findings.
type ObsoleteWriterKind string

const (
	ObsoleteWriterServer         ObsoleteWriterKind = "obsolete_server"
	ObsoleteWriterSchemaV1       ObsoleteWriterKind = "schema_v1_unmigrated"
	ObsoleteWriterLegacyCronLoop ObsoleteWriterKind = "legacy_cron_operator_loop"
	ObsoleteWriterForeignLock    ObsoleteWriterKind = "foreign_state_lock"
	ObsoleteWriterStaleLockOwner ObsoleteWriterKind = "stale_lock_owner"
)

// String returns the canonical wire string.
func (k ObsoleteWriterKind) String() string {
	//exhaustive:enforce
	switch k {
	case ObsoleteWriterServer:
		return "obsolete_server"
	case ObsoleteWriterSchemaV1:
		return "schema_v1_unmigrated"
	case ObsoleteWriterLegacyCronLoop:
		return "legacy_cron_operator_loop"
	case ObsoleteWriterForeignLock:
		return "foreign_state_lock"
	case ObsoleteWriterStaleLockOwner:
		return "stale_lock_owner"
	}
	return string(k)
}

// ParseObsoleteWriterKind parses a canonical ObsoleteWriterKind string.
func ParseObsoleteWriterKind(s string) (ObsoleteWriterKind, error) {
	switch s {
	case string(ObsoleteWriterServer):
		return ObsoleteWriterServer, nil
	case string(ObsoleteWriterSchemaV1):
		return ObsoleteWriterSchemaV1, nil
	case string(ObsoleteWriterLegacyCronLoop):
		return ObsoleteWriterLegacyCronLoop, nil
	case string(ObsoleteWriterForeignLock):
		return ObsoleteWriterForeignLock, nil
	case string(ObsoleteWriterStaleLockOwner):
		return ObsoleteWriterStaleLockOwner, nil
	default:
		return "", fmt.Errorf("%w: unknown obsolete writer kind %q", ErrInvalidEnum, s)
	}
}

// ObsoleteWriterFinding describes one detected obsolete writer, unmigrated
// store, or orphaned lock condition along with an actionable remedy.
type ObsoleteWriterFinding struct {
	Kind   ObsoleteWriterKind `json:"kind"`
	Target string             `json:"target"`
	Detail string             `json:"detail"`
	Remedy string             `json:"remedy"`
}

// WriterPreflightReport summarizes sole-writer readiness and obsolete writers.
type WriterPreflightReport struct {
	Status                 WriterPreflightStatus   `json:"status"`
	SchemaVersion          int                     `json:"schema_version"`
	SupportedSchemaVersion int                     `json:"supported_schema_version"`
	SoleWriterActive       bool                    `json:"sole_writer_active"`
	LockOwner              *WriterLockOwner        `json:"lock_owner,omitempty"`
	Findings               []ObsoleteWriterFinding `json:"findings"`
}

// HealthProbeOutcome summarizes the /api/health sole-writer capability probe.
type HealthProbeOutcome struct {
	Reachable  bool
	SoleWriter bool
	Version    string
	ServerMode string
}

// WriterPreflightOptions configures EvaluateWriterPreflight.
type WriterPreflightOptions struct {
	GridDir          string
	OperatorStateDir string
	CronDir          string
	HealthURL        string
	HTTPClient       *http.Client
	ProbeHealthFn    func(ctx context.Context) (HealthProbeOutcome, error)
}

// EvaluateWriterPreflight performs a side-effect-free inspection of state.db,
// server.lock, local /api/health, cron entries, and operator/cron locks.
func EvaluateWriterPreflight(ctx context.Context, opts WriterPreflightOptions) WriterPreflightReport {
	if ctx == nil {
		ctx = context.Background()
	}
	report := WriterPreflightReport{
		SupportedSchemaVersion: SchemaVersionCurrent,
		Findings:               []ObsoleteWriterFinding{},
	}

	gridDir := strings.TrimSpace(opts.GridDir)
	if gridDir == "" {
		if resolved, err := apphome.GridDir(); err == nil {
			gridDir = resolved
		}
	}
	stateRoot := ""
	if gridDir != "" {
		stateRoot = filepath.Dir(gridDir)
	} else if resolved, err := apphome.StateDir(); err == nil {
		stateRoot = resolved
	}

	opDir := strings.TrimSpace(opts.OperatorStateDir)
	if opDir == "" && stateRoot != "" {
		opDir = filepath.Join(stateRoot, "operator")
	}
	cronDir := strings.TrimSpace(opts.CronDir)
	if cronDir == "" && stateRoot != "" {
		cronDir = filepath.Join(stateRoot, "cron")
	}

	// 1. Probe state.db read-only.
	var (
		hasDB          bool
		soleWriterMeta bool
		incompatible   bool
	)
	if gridDir != "" {
		ro := OpenReadOnlyStore(gridDir)
		meta, err := ro.ReadMetaInfo()
		_ = ro.Close()
		switch {
		case err == nil:
			hasDB = true
			report.SchemaVersion = meta.SchemaVersion
			soleWriterMeta = meta.SoleWriter
			if meta.SchemaVersion > SchemaVersionCurrent {
				incompatible = true
			} else if meta.SchemaVersion > 0 && meta.SchemaVersion < SchemaVersionCurrent {
				report.Findings = append(report.Findings, ObsoleteWriterFinding{
					Kind:   ObsoleteWriterSchemaV1,
					Target: ro.DBPath(),
					Detail: fmt.Sprintf("state.db is at schema_version %d (pre-sole-writer)", meta.SchemaVersion),
					Remedy: "Start v2 gridd or grid serve to upgrade state.db to schema_version 2 and fence out Schema v1 writers.",
				})
			}
		case errors.Is(err, ErrNotFound):
			// No state.db yet: upgrade_ready unless obsolete writers are active.
		default:
			report.Findings = append(report.Findings, ObsoleteWriterFinding{
				Kind:   ObsoleteWriterSchemaV1,
				Target: ro.DBPath(),
				Detail: fmt.Sprintf("failed to inspect state.db read-only: %v", err),
				Remedy: "Inspect state.db permissions/integrity before starting the server.",
			})
		}
	}

	// 2. Probe <gridDir>/server.lock non-mutatingly.
	var lockStatus WriterLockStatus
	if gridDir != "" {
		if st, err := ProbeWriterLock(gridDir); err == nil {
			lockStatus = st
			report.SoleWriterActive = st.Held
			report.LockOwner = st.Owner
			if !st.Held && st.Owner != nil {
				report.Findings = append(report.Findings, ObsoleteWriterFinding{
					Kind:   ObsoleteWriterStaleLockOwner,
					Target: st.Path,
					Detail: fmt.Sprintf("server.lock holds stale metadata for pid=%d (lock is not held)", st.Owner.PID),
					Remedy: "Start gridd or grid serve to reclaim and overwrite server.lock.",
				})
			}
		}
	}

	hasObsoleteWriter := false

	// 3. Probe local /api/health when configured.
	healthTarget := strings.TrimSpace(opts.HealthURL)
	if opts.ProbeHealthFn != nil {
		if res, err := opts.ProbeHealthFn(ctx); err == nil && res.Reachable && !res.SoleWriter {
			hasObsoleteWriter = true
			target := healthTarget
			if target == "" {
				target = "local /api/health"
			}
			report.Findings = append(report.Findings, ObsoleteWriterFinding{
				Kind:   ObsoleteWriterServer,
				Target: target,
				Detail: "running Grid server does not advertise capabilities.soleWriter=true",
				Remedy: "Stop the older server (`grid daemon stop` / `grid serve --stop`) and start v2 gridd or grid serve.",
			})
		}
	} else if healthTarget != "" {
		if res, err := probeLocalHealth(ctx, healthTarget, opts.HTTPClient); err == nil && res.Reachable && !res.SoleWriter {
			hasObsoleteWriter = true
			report.Findings = append(report.Findings, ObsoleteWriterFinding{
				Kind:   ObsoleteWriterServer,
				Target: healthTarget,
				Detail: "running Grid server does not advertise capabilities.soleWriter=true",
				Remedy: "Stop the older server (`grid daemon stop` / `grid serve --stop`) and start v2 gridd or grid serve.",
			})
		}
	}

	// 4. Scan cron/*.yaml for deprecated `run: operator-loop` entries.
	if cronDir != "" {
		for _, f := range scanLegacyCronLoopEntries(cronDir) {
			hasObsoleteWriter = true
			report.Findings = append(report.Findings, f)
		}
	}

	// 5. Detect foreign locks held while server.lock is NOT held.
	if !lockStatus.Held {
		for _, f := range scanForeignStateLocks(opDir, cronDir) {
			hasObsoleteWriter = true
			report.Findings = append(report.Findings, f)
		}
	}

	switch {
	case incompatible:
		report.Status = WriterPreflightIncompatibleSchema
	case hasObsoleteWriter:
		report.Status = WriterPreflightObsoleteWriters
	case !hasDB || report.SchemaVersion < SchemaVersionCurrent || !soleWriterMeta:
		report.Status = WriterPreflightUpgradeReady
	default:
		report.Status = WriterPreflightClean
	}

	return report
}

func probeLocalHealth(ctx context.Context, rawURL string, client *http.Client) (HealthProbeOutcome, error) {
	healthURL := strings.TrimRight(rawURL, "/")
	if !strings.HasSuffix(healthURL, "/api/health") {
		healthURL += "/api/health"
	}
	if client == nil {
		client = &http.Client{Timeout: defaultPreflightHTTPTimeout}
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultPreflightHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, healthURL, nil)
	if err != nil {
		return HealthProbeOutcome{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return HealthProbeOutcome{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return HealthProbeOutcome{}, fmt.Errorf("unexpected health status %d", resp.StatusCode)
	}
	var payload struct {
		Version      string `json:"version"`
		ServerMode   string `json:"serverMode"`
		Capabilities struct {
			SoleWriter bool `json:"soleWriter"`
		} `json:"capabilities"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return HealthProbeOutcome{}, err
	}
	return HealthProbeOutcome{
		Reachable:  true,
		SoleWriter: payload.Capabilities.SoleWriter,
		Version:    payload.Version,
		ServerMode: payload.ServerMode,
	}, nil
}

func scanLegacyCronLoopEntries(cronDir string) []ObsoleteWriterFinding {
	fis, err := os.ReadDir(cronDir)
	if err != nil {
		return nil
	}
	var findings []ObsoleteWriterFinding
	for _, fi := range fis {
		name := fi.Name()
		if fi.IsDir() || !strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".cursor.yaml") {
			continue
		}
		path := filepath.Join(cronDir, name)
		entries, _ := cron.LoadEntries(path)
		for _, e := range entries {
			if !e.IsLoop() {
				continue
			}
			findings = append(findings, ObsoleteWriterFinding{
				Kind:   ObsoleteWriterLegacyCronLoop,
				Target: path,
				Detail: fmt.Sprintf("deprecated cron entry %q (run=%s) present in %s", e.ID, cron.RunOperatorLoop, name),
				Remedy: "Start v2 gridd or grid serve (or remove the legacy operator-loop entry from cron YAML).",
			})
		}
	}
	return findings
}

func scanForeignStateLocks(opDir, cronDir string) []ObsoleteWriterFinding {
	var findings []ObsoleteWriterFinding

	if opDir != "" {
		statePath := filepath.Join(opDir, operator.HostStateFileName)
		if held, err := operator.ProbeStateLock(statePath); err == nil && held {
			findings = append(findings, ObsoleteWriterFinding{
				Kind:   ObsoleteWriterForeignLock,
				Target: statePath + ".lock",
				Detail: "operator state lock is held while no sole-writer server owns server.lock",
				Remedy: "Wait for or terminate the non-server operator writer before starting gridd or grid serve.",
			})
		}

		if fis, err := os.ReadDir(opDir); err == nil {
			var names []string
			for _, fi := range fis {
				if !fi.IsDir() && strings.HasPrefix(fi.Name(), "pass-") && strings.HasSuffix(fi.Name(), ".lock") {
					names = append(names, fi.Name())
				}
			}
			sort.Strings(names)
			for _, name := range names {
				lockPath := filepath.Join(opDir, name)
				if probeReadOnlyLockHeld(lockPath) {
					findings = append(findings, ObsoleteWriterFinding{
						Kind:   ObsoleteWriterForeignLock,
						Target: lockPath,
						Detail: fmt.Sprintf("autopilot pass lock %s is held outside server.lock ownership", name),
						Remedy: "Terminate the external autopilot writer before starting gridd or grid serve.",
					})
				}
			}
		}
	}

	if cronDir != "" {
		tickHeld, entriesHeld, err := cron.ProbeLocks(cronDir)
		if err == nil {
			if tickHeld {
				findings = append(findings, ObsoleteWriterFinding{
					Kind:   ObsoleteWriterForeignLock,
					Target: cron.LockPath(cronDir),
					Detail: "cron tick lock is held while no sole-writer server owns server.lock",
					Remedy: "Terminate the external cron tick writer before starting gridd or grid serve.",
				})
			}
			if entriesHeld {
				findings = append(findings, ObsoleteWriterFinding{
					Kind:   ObsoleteWriterForeignLock,
					Target: cronDir,
					Detail: "cron entries directory lock is held while no sole-writer server owns server.lock",
					Remedy: "Terminate the external cron writer before starting gridd or grid serve.",
				})
			}
		}
	}

	return findings
}

func probeReadOnlyLockHeld(lockPath string) bool {
	f, err := os.OpenFile(lockPath, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if err := filelock.TryExclusive(f); err != nil {
		return errors.Is(err, filelock.ErrBusy)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
