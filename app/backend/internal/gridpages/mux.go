package gridpages

import (
	"context"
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
	"grid/internal/gmux"
	"grid/internal/gridv2"
)

// MuxEngine is the narrow host gmuxd supervision boundary used by Service.
// *MuxManager satisfies MuxEngine directly.
type MuxEngine interface {
	EnsureRunning(ctx context.Context) (*gmux.Client, error)
	DialExisting(ctx context.Context) (*gmux.Client, error)
	IsSocketPresent() bool
	SocketPath() (string, error)
	StateDir() (string, error)
}

func readMuxPIDFile(stateDir string) int {
	if stateDir == "" {
		return 0
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "gmuxd.pid"))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func readMuxMetaFile(stateDir string) *MuxMeta {
	if stateDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "gmuxd.meta.json"))
	if err != nil {
		return nil
	}
	var meta MuxMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil
	}
	return &meta
}

// ViewerLookup provides active /ws/grid/terminals viewer summaries keyed by public tab_<12>.
type ViewerLookup interface {
	ViewersFor(tabID string) []gridv2.ViewerSummary
}

type agentStateDisk struct {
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

func (d agentStateDisk) toPublic() gridv2.AgentStateSidecar {
	return gridv2.AgentStateSidecar{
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

func resolveAgentStateDir(baseDir string) (string, error) {
	if baseDir != "" {
		return baseDir, nil
	}
	return apphome.AgentStateDir()
}

// ReadAgentState reads one ephemeral agent-state sidecar (<dir>/<terminal_id>.json).
// Missing or corrupt sidecars degrade silently to (nil, nil) per Constitution §X.
func ReadAgentState(baseDir string, terminalID uint64) (*gridv2.AgentStateSidecar, error) {
	if terminalID == 0 {
		return nil, nil
	}
	root, err := resolveAgentStateDir(baseDir)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, strconv.FormatUint(terminalID, 10)+".json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var disk agentStateDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return nil, nil
	}
	sc := disk.toPublic()
	return &sc, nil
}

// ReadAllAgentStates reads all readable agent-state sidecars keyed by private terminal_id.
func ReadAllAgentStates(baseDir string) map[uint64]gridv2.AgentStateSidecar {
	out := make(map[uint64]gridv2.AgentStateSidecar)
	root, err := resolveAgentStateDir(baseDir)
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
		var disk agentStateDisk
		if err := json.Unmarshal(data, &disk); err != nil {
			continue
		}
		out[tid] = disk.toPublic()
	}
	return out
}

// WriteAgentState atomically writes an ephemeral agent-state sidecar for terminalID.
func WriteAgentState(baseDir string, terminalID, incarnation uint64, sc gridv2.AgentStateSidecar) error {
	if terminalID == 0 {
		return fmt.Errorf("%w: terminal_id must be non-zero", ErrValidation)
	}
	root, err := resolveAgentStateDir(baseDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, dirMode); err != nil {
		return err
	}
	updatedAt := sc.UpdatedAt
	if updatedAt == 0 {
		updatedAt = time.Now().Unix()
	}
	disk := agentStateDisk{
		TerminalID:   terminalID,
		Incarnation:  incarnation,
		PID:          sc.PID,
		State:        sc.State,
		StateAt:      sc.StateAt,
		AgentSession: sc.AgentSession,
		AgentResult:  sc.AgentResult,
		AgentTurn:    sc.AgentTurn,
		ContextUsage: sc.ContextUsage,
		StepStart:    sc.StepStart,
		UpdatedAt:    updatedAt,
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	return fsatomic.WriteFile(filepath.Join(root, strconv.FormatUint(terminalID, 10)+".json"), data, fileMode)
}

// UpdateAgentState reads any existing sidecar for terminalID, applies fn, and
// atomically writes the updated sidecar back to disk.
func UpdateAgentState(baseDir string, terminalID, incarnation uint64, fn func(sc *gridv2.AgentStateSidecar)) error {
	if terminalID == 0 {
		return fmt.Errorf("%w: terminal_id must be non-zero", ErrValidation)
	}
	cur, err := ReadAgentState(baseDir, terminalID)
	if err != nil {
		return err
	}
	var sc gridv2.AgentStateSidecar
	if cur != nil {
		sc = *cur
	}
	if fn != nil {
		fn(&sc)
	}
	return WriteAgentState(baseDir, terminalID, incarnation, sc)
}

// RemoveAgentState removes an ephemeral agent-state sidecar best-effort.
func RemoveAgentState(baseDir string, terminalID uint64) {
	if terminalID == 0 {
		return
	}
	root, err := resolveAgentStateDir(baseDir)
	if err != nil {
		return
	}
	_ = os.Remove(filepath.Join(root, strconv.FormatUint(terminalID, 10)+".json"))
}
