package operator

import (
	"fmt"
	"strings"
	"time"

	"grid/internal/gridv2"
)

const (
	// ClaimReleaseTakeover records that an Operator claim was released when
	// Plan Operator ownership transferred to another Tab or was cleared.
	ClaimReleaseTakeover = "takeover"
	// ClaimReleaseTabClosed records that an Operator claim was released when
	// its holding Operator Tab closed.
	ClaimReleaseTabClosed = "tab_closed"
)

// OperatorTakeoverReconcileResult summarizes the active Operator claims
// released in operator/state.yaml when a Plan Operator binding changes or clears.
type OperatorTakeoverReconcileResult struct {
	PlanKey               PlanKey  `json:"plan_key"`
	PreviousOperatorTabID string   `json:"previous_operator_tab_id"`
	NewOperatorTabID      string   `json:"new_operator_tab_id,omitempty"`
	ReleasedClaims        []string `json:"released_claims,omitempty"`
}

// ReconcileOperatorTakeover releases active non-done Operator claims held by
// previousTabID for planKey when Plan Operator ownership changes to newTabID
// (or clears when newTabID is "").
//
// Invariants:
//   - Clears OperatorTabID and stamps ClaimReleasedAt + ClaimReleasedReason="takeover".
//   - Preserves AttemptSeq so late reports from the demoted Tab fail closed.
//   - Never sets DoneAt or touches sibling plans or live worker Tab bindings.
func ReconcileOperatorTakeover(statePath string, planKey PlanKey, previousTabID, newTabID string, now func() time.Time) (OperatorTakeoverReconcileResult, error) {
	if !planKey.Valid() {
		return OperatorTakeoverReconcileResult{}, invalidf("reconcile operator takeover: invalid plan key %q:%q", planKey.Org, planKey.Project)
	}
	previousTabID = strings.TrimSpace(previousTabID)
	newTabID = strings.TrimSpace(newTabID)
	res := OperatorTakeoverReconcileResult{
		PlanKey:               planKey,
		PreviousOperatorTabID: previousTabID,
		NewOperatorTabID:      newTabID,
	}
	if previousTabID == "" {
		return res, nil
	}
	if err := gridv2.ValidateTabID(previousTabID); err != nil {
		return OperatorTakeoverReconcileResult{}, invalidf("reconcile operator takeover previous tab: %v", err)
	}
	if newTabID != "" {
		if err := gridv2.ValidateTabID(newTabID); err != nil {
			return OperatorTakeoverReconcileResult{}, invalidf("reconcile operator takeover new tab: %v", err)
		}
	}
	if previousTabID == newTabID || strings.TrimSpace(statePath) == "" {
		return res, nil
	}

	nowFn := now
	if nowFn == nil {
		nowFn = clock
	}
	nowStr := nowFn().UTC().Format(time.RFC3339)

	err := Mutate(statePath, func(st *State) error {
		mutated := false
		for i := range st.Attempts {
			a := &st.Attempts[i]
			if a.IsDone() || a.PlanKey != planKey || a.OperatorTabID != previousTabID {
				continue
			}
			a.OperatorTabID = ""
			a.ClaimReleasedAt = nowStr
			a.ClaimReleasedReason = ClaimReleaseTakeover
			a.UpdatedAt = nowStr
			msg := fmt.Sprintf("plan operator cleared (%s); released operator claim", previousTabID)
			if newTabID != "" {
				msg = fmt.Sprintf("plan operator takeover (%s -> %s); released operator claim", previousTabID, newTabID)
			}
			appendCappedNote(&a.Notes, Note{
				At:   nowStr,
				By:   ByRun,
				Text: msg,
			})
			res.ReleasedClaims = append(res.ReleasedClaims, a.ID)
			mutated = true
		}
		if !mutated {
			return errNoWrite
		}
		return nil
	})
	if err != nil {
		return OperatorTakeoverReconcileResult{}, err
	}
	return res, nil
}
