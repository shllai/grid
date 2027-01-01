package autopilot

import (
	"fmt"
	"strings"

	"grid/internal/operator"
)

// Closed-set execution contract types live in internal/operator so Attempt owns
// them directly without import cycles; autopilot re-exports them as aliases.
type (
	UpstreamResultSnapshot = operator.UpstreamResultSnapshot
	RunnerKind             = operator.RunnerKind
	DeliverableKind        = operator.DeliverableKind
	StackStrategy          = operator.StackStrategy
	LaunchErrorPhase       = operator.LaunchErrorPhase
	AttemptError           = operator.AttemptError
)

const (
	RunnerFab                      = operator.RunnerFab
	RunnerPlain                    = operator.RunnerPlain
	DeliverablePR                  = operator.DeliverablePR
	DeliverableResult              = operator.DeliverableResult
	StackStrategyNone              = operator.StackStrategyNone
	StackStrategyStacked           = operator.StackStrategyStacked
	StackStrategyCherryPick        = operator.StackStrategyCherryPick
	LaunchErrorPhasePreflight      = operator.LaunchErrorPhasePreflight
	LaunchErrorPhaseWorktreeCreate = operator.LaunchErrorPhaseWorktreeCreate
	LaunchErrorPhaseWorktreeInit   = operator.LaunchErrorPhaseWorktreeInit
	LaunchErrorPhaseSpawn          = operator.LaunchErrorPhaseSpawn
	LaunchErrorPhaseRetry          = operator.LaunchErrorPhaseRetry
)

var (
	ParseRunnerKind       = operator.ParseRunnerKind
	ParseDeliverableKind  = operator.ParseDeliverableKind
	ParseStackStrategy    = operator.ParseStackStrategy
	ParseLaunchErrorPhase = operator.ParseLaunchErrorPhase
	cloneUpstreamResults  = operator.CloneUpstreamResults
)

// QueueSnapshotItem is a read-only summary of one Attempt exposed to
// orchestrators such as internal/planmachine.
type QueueSnapshotItem struct {
	ID                  string
	Workspace           string
	PlanKey             operator.PlanKey
	IssueKey            string
	Repo                string
	Base                string
	DispatchedBase      string
	Branch              string
	Worktree            string
	SpawningWorktree    string
	SpawningBranch      string
	FailedWorktree      string
	ReuseWorktree       string
	ReuseBranch         string
	Pane                string
	Session             string
	Stage               string
	Plain               bool
	Runner              RunnerKind
	Deliverable         DeliverableKind
	NeedsCodeFrom       []string
	StackStrategy       StackStrategy
	AutoMerge           *bool
	Respawned           bool
	Done                bool
	EscalatedKeys       []string
	LaunchError         *operator.AttemptError
	RetryError          *operator.AttemptError
	PR                  *operator.AttemptPR
	PRTracked           string
	UpstreamResults     map[string]UpstreamResultSnapshot
	ExecutionMode       string
	AttemptSeq          int
	DispatchedAt        string
	OperatorTabID       string
	ClaimedAt           string
	ClaimReleasedAt     string
	ClaimReleasedReason string
	ReportStatus        operator.OperatorReportStatus
	ReportEvidence      string
	ReportMissingChecks []string
	ReportedAt          string
	ReportAttemptSeq    int
	AddedAt             string
}

// SnapshotQueue reads state.yaml read-only and returns Attempt summaries,
// optionally filtered to workspace[0] when non-empty.
func SnapshotQueue(statePath string, workspace ...string) ([]QueueSnapshotItem, error) {
	wsFilter := ""
	if len(workspace) > 0 {
		wsFilter = workspace[0]
	}
	return snapshotQueueFiltered(statePath, func(a operator.Attempt) bool {
		return wsFilter == "" || a.Workspace == wsFilter
	})
}

// SnapshotPlanQueue reads state.yaml read-only and returns Attempt summaries
// strictly belonging to plan.
func SnapshotPlanQueue(statePath string, plan operator.PlanKey) ([]QueueSnapshotItem, error) {
	if !plan.Valid() {
		return nil, operatorInvalid("invalid plan key %q:%q", plan.Org, plan.Project)
	}
	return snapshotQueueFiltered(statePath, func(a operator.Attempt) bool {
		return a.PlanKey == plan
	})
}

func snapshotQueueFiltered(statePath string, keep func(operator.Attempt) bool) ([]QueueSnapshotItem, error) {
	st, err := operator.Load(statePath)
	if err != nil {
		return nil, err
	}
	out := make([]QueueSnapshotItem, 0, len(st.Attempts))
	for _, a := range st.Attempts {
		if !keep(a) {
			continue
		}
		out = append(out, QueueSnapshotItemFromAttempt(st, a))
	}
	return out, nil
}

// QueueSnapshotItemFromAttempt converts a durable operator.Attempt into a
// read-only QueueSnapshotItem summary (st may be nil when branch lookup is not needed).
func QueueSnapshotItemFromAttempt(st *operator.State, a operator.Attempt) QueueSnapshotItem {
	keys := make([]string, 0, len(a.Escalated))
	for k := range a.Escalated {
		keys = append(keys, k)
	}
	prTracked := ""
	if a.PR != nil {
		if a.PR.Terminal != "" {
			prTracked = a.PR.Terminal
		} else if a.PR.Number > 0 {
			prTracked = fmt.Sprintf("pr-%d", a.PR.Number)
		}
	}
	branch := a.Branch
	if st != nil {
		branch = itemBranch(st, a)
	}
	return QueueSnapshotItem{
		ID:                  a.ID,
		Workspace:           a.Workspace,
		PlanKey:             a.PlanKey,
		IssueKey:            a.IssueKey,
		Repo:                a.Repo,
		Base:                a.Base,
		DispatchedBase:      a.DispatchedBase,
		Branch:              branch,
		Worktree:            a.Worktree,
		SpawningWorktree:    a.SpawningWorktree,
		SpawningBranch:      a.SpawningBranch,
		FailedWorktree:      a.FailedWorktree,
		ReuseWorktree:       a.ReuseWorktree,
		ReuseBranch:         a.ReuseBranch,
		Pane:                a.Pane,
		Session:             a.Session,
		Stage:               a.Stage,
		Plain:               a.Plain,
		Runner:              a.Runner,
		Deliverable:         a.Deliverable,
		NeedsCodeFrom:       append([]string(nil), a.NeedsCodeFrom...),
		StackStrategy:       a.StackStrategy,
		AutoMerge:           boolPtrCopy(a.AutoMerge),
		Respawned:           a.Respawned,
		Done:                a.DoneAt != nil && strings.TrimSpace(*a.DoneAt) != "",
		EscalatedKeys:       keys,
		LaunchError:         operator.CloneAttemptError(a.LaunchError),
		RetryError:          operator.CloneAttemptError(a.RetryError),
		PR:                  a.PR,
		PRTracked:           prTracked,
		UpstreamResults:     cloneUpstreamResults(a.UpstreamResults),
		ExecutionMode:       a.ExecutionMode,
		AttemptSeq:          a.AttemptSeq,
		DispatchedAt:        a.DispatchedAt,
		OperatorTabID:       a.OperatorTabID,
		ClaimedAt:           a.ClaimedAt,
		ClaimReleasedAt:     a.ClaimReleasedAt,
		ClaimReleasedReason: a.ClaimReleasedReason,
		ReportStatus:        a.ReportStatus,
		ReportEvidence:      a.ReportEvidence,
		ReportMissingChecks: append([]string(nil), a.ReportMissingChecks...),
		ReportedAt:          a.ReportedAt,
		ReportAttemptSeq:    a.ReportAttemptSeq,
		AddedAt:             a.AddedAt,
	}
}
