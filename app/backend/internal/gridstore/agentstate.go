package gridstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"grid/internal/apphome"
	"grid/internal/fsatomic"
)

// AgentStateSidecar holds Constitution X ephemeral agent-hook telemetry for a
// single gmuxd terminal at $XDG_STATE_HOME/grid/agent-state/<terminal_id>.json.
// TerminalID and Incarnation are omitted from public API JSON serialization.
type AgentStateSidecar struct {
	TerminalID   uint64 `json:"-"`
	Incarnation  uint64 `json:"-"`
	PID          int    `json:"pid,omitempty"`
	State        string `json:"state,omitempty"`
	StateAt      int64  `json:"state_at,omitempty"`
	AgentSession string `json:"agent_session,omitempty"`
	AgentResult  string `json:"agent_result,omitempty"`
	AgentTurn    string `json:"agent_turn,omitempty"`
	ContextUsage string `json:"context_usage,omitempty"`
	StepStart    string `json:"step_start,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

// agentStateSidecarDisk persists private terminal_id/incarnation in the
// local sidecar file while keeping AgentStateSidecar's public JSON free of them.
type agentStateSidecarDisk struct {
	TerminalID   uint64 `json:"terminal_id"`
	Incarnation  uint64 `json:"incarnation,omitempty"`
	PID          int    `json:"pid,omitempty"`
	State        string `json:"state,omitempty"`
	StateAt      int64  `json:"state_at,omitempty"`
	AgentSession string `json:"agent_session,omitempty"`
	AgentResult  string `json:"agent_result,omitempty"`
	AgentTurn    string `json:"agent_turn,omitempty"`
	ContextUsage string `json:"context_usage,omitempty"`
	StepStart    string `json:"step_start,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

func (sc AgentStateSidecar) toDisk() agentStateSidecarDisk {
	return agentStateSidecarDisk{
		TerminalID:   sc.TerminalID,
		Incarnation:  sc.Incarnation,
		PID:          sc.PID,
		State:        sc.State,
		StateAt:      sc.StateAt,
		AgentSession: sc.AgentSession,
		AgentResult:  sc.AgentResult,
		AgentTurn:    sc.AgentTurn,
		ContextUsage: sc.ContextUsage,
		StepStart:    sc.StepStart,
		UpdatedAt:    sc.UpdatedAt,
	}
}

func (d agentStateSidecarDisk) toPublic() AgentStateSidecar {
	return AgentStateSidecar{
		TerminalID:   d.TerminalID,
		Incarnation:  d.Incarnation,
		PID:          d.PID,
		State:        d.State,
		StateAt:      d.StateAt,
		AgentSession: d.AgentSession,
		AgentResult:  d.AgentResult,
		AgentTurn:    d.AgentTurn,
		ContextUsage: d.ContextUsage,
		StepStart:    d.StepStart,
		UpdatedAt:    d.UpdatedAt,
	}
}

func resolveAgentStateBase(baseDir string) (string, error) {
	if baseDir != "" {
		return baseDir, nil
	}
	return apphome.AgentStateDir()
}

// AgentStatePath validates terminalID and returns the sidecar path
// (<baseDir>/<terminal_id>.json).
func AgentStatePath(baseDir string, terminalID uint64) (string, error) {
	if terminalID == 0 {
		return "", fmt.Errorf("%w: terminal_id must be non-zero", ErrValidation)
	}
	root, err := resolveAgentStateBase(baseDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, strconv.FormatUint(terminalID, 10)+".json"), nil
}

// ReadAgentState reads one sidecar, returning (nil, nil) when missing or corrupt
// (ephemeral telemetry degrades silently per Constitution §X).
func ReadAgentState(baseDir string, terminalID uint64) (*AgentStateSidecar, error) {
	path, err := AgentStatePath(baseDir, terminalID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var disk agentStateSidecarDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return nil, nil
	}
	sc := disk.toPublic()
	if sc.TerminalID == 0 {
		sc.TerminalID = terminalID
	}
	return &sc, nil
}

// ReadAllAgentStates returns all readable sidecars keyed by terminal_id.
func ReadAllAgentStates(baseDir string) map[uint64]AgentStateSidecar {
	out := make(map[uint64]AgentStateSidecar)
	root, err := resolveAgentStateBase(baseDir)
	if err != nil {
		return out
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), ".json")
		tid, err := strconv.ParseUint(stem, 10, 64)
		if err != nil || tid == 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, e.Name()))
		if err != nil {
			continue
		}
		var disk agentStateSidecarDisk
		if err := json.Unmarshal(data, &disk); err != nil {
			continue
		}
		sc := disk.toPublic()
		if sc.TerminalID == 0 {
			sc.TerminalID = tid
		}
		out[tid] = sc
	}
	return out
}

// WriteAgentState atomically writes an AgentStateSidecar.
func WriteAgentState(baseDir string, sc AgentStateSidecar) error {
	path, err := AgentStatePath(baseDir, sc.TerminalID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	if sc.UpdatedAt == 0 {
		sc.UpdatedAt = time.Now().Unix()
	}
	data, err := json.MarshalIndent(sc.toDisk(), "", "  ")
	if err != nil {
		return err
	}
	return fsatomic.WriteFile(path, data, fileMode)
}

// UpdateAgentState performs a locked read-modify-write on a sidecar file.
func UpdateAgentState(baseDir string, terminalID uint64, fn func(*AgentStateSidecar)) error {
	path, err := AgentStatePath(baseDir, terminalID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	unlock, err := fsatomic.AcquireLock(path+".lock", 2*time.Second, 10*time.Millisecond)
	if err != nil {
		return err
	}
	defer unlock()

	cur, err := ReadAgentState(baseDir, terminalID)
	if err != nil {
		return err
	}
	var next AgentStateSidecar
	if cur != nil {
		next = *cur
	}
	next.TerminalID = terminalID
	fn(&next)
	next.UpdatedAt = time.Now().Unix()
	data, err := json.MarshalIndent(next.toDisk(), "", "  ")
	if err != nil {
		return err
	}
	return fsatomic.WriteFile(path, data, fileMode)
}
