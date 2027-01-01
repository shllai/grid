package operator

import (
	"fmt"
	"strings"
	"time"

	"grid/internal/gridv2"
)

const (
	// EscalationTabClosed is the escalation key recorded when a live worker
	// terminal Tab closes before its Attempt completes.
	EscalationTabClosed = "tab_closed"
)

// ReconcileTabCloseOptions supplies post-close role metadata from the SQLite
// Tab/Page close commit so worker and Operator reconciliation stay cleanly
// decoupled.
type ReconcileTabCloseOptions struct {
	ClearedHostOperator     bool
	ClearedOperatorPlanKeys []string
	Now                     func() time.Time
}

// TabCloseReconcileResult summarizes the worker attempts and Operator claims
// reconciled in operator/state.yaml when a Grid terminal Tab closes.
type TabCloseReconcileResult struct {
	TabID                   string   `json:"tab_id"`
	ReconciledWorkers       []string `json:"reconciled_workers,omitempty"`
	ReleasedOperatorClaims  []string `json:"released_operator_claims,omitempty"`
	ClearedHostOperator     bool     `json:"cleared_host_operator,omitempty"`
	ClearedOperatorPlanKeys []string `json:"cleared_operator_plan_keys,omitempty"`
}

// ReconcileTabClose reconciles interrupted worker attempts and released
// Operator claims in operator/state.yaml after a Grid Tab closes.
//
// Invariants:
//   - Worker reconciliation and Operator claim reconciliation are tracked
//     separately.
//   - Interrupted worker attempts clear live bindings (TabID, Pane, PanePID,
//     Spawning), stamp Interrupted/InterruptedAt, record an escalation +
//     interruption note, and NEVER set DoneAt or mark work succeeded.
//   - Operator claims held by the closed Tab release OperatorTabID so a new
//     Operator can take over, without marking claimed work succeeded.
func ReconcileTabClose(statePath, tabID string, opts ReconcileTabCloseOptions) (TabCloseReconcileResult, error) {
	tabID = strings.TrimSpace(tabID)
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return TabCloseReconcileResult{}, invalidf("reconcile tab close: %v", err)
	}
	res := TabCloseReconcileResult{
		TabID:                   tabID,
		ClearedHostOperator:     opts.ClearedHostOperator,
		ClearedOperatorPlanKeys: append([]string(nil), opts.ClearedOperatorPlanKeys...),
	}
	if strings.TrimSpace(statePath) == "" {
		return res, nil
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = clock
	}
	nowStr := nowFn().UTC().Format(time.RFC3339)

	err := Mutate(statePath, func(st *State) error {
		mutated := false
		for i := range st.Attempts {
			a := &st.Attempts[i]
			if a.IsDone() {
				continue
			}

			// 1. Worker Tab close reconciliation (never sets DoneAt).
			if a.TabID == tabID || a.Pane == tabID {
				a.TabID = ""
				a.Pane = ""
				a.PanePID = 0
				a.Spawning = ""
				a.SpawningWorktree = ""
				a.SpawningBranch = ""
				a.Interrupted = true
				a.InterruptedAt = nowStr
				a.UpdatedAt = nowStr
				if a.Escalated == nil {
					a.Escalated = map[string]interface{}{}
				}
				a.Escalated[EscalationTabClosed] = nowStr
				appendCappedNote(&a.Notes, Note{
					At:   nowStr,
					By:   ByRun,
					Text: fmt.Sprintf("worker tab %s closed before completion", tabID),
				})
				res.ReconciledWorkers = append(res.ReconciledWorkers, a.ID)
				mutated = true
			}

			// 2. Operator claim reconciliation (separate from worker close).
			if a.OperatorTabID == tabID {
				a.OperatorTabID = ""
				a.ClaimReleasedAt = nowStr
				a.ClaimReleasedReason = ClaimReleaseTabClosed
				a.UpdatedAt = nowStr
				appendCappedNote(&a.Notes, Note{
					At:   nowStr,
					By:   ByRun,
					Text: fmt.Sprintf("operator tab %s closed; released operator claim", tabID),
				})
				res.ReleasedOperatorClaims = append(res.ReleasedOperatorClaims, a.ID)
				mutated = true
			}
		}
		if !mutated {
			return errNoWrite
		}
		return nil
	})
	if err != nil {
		return TabCloseReconcileResult{}, err
	}
	return res, nil
}

func appendCappedNote(notes *[]Note, n Note) {
	*notes = append(*notes, n)
	if len(*notes) > NoteCap {
		*notes = (*notes)[len(*notes)-NoteCap:]
	}
}
