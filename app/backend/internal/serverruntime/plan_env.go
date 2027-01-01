package serverruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"grid/internal/autopilot"
	"grid/internal/fabconfig"
	"grid/internal/fabstatus"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/stdioexec"
	"grid/internal/tmux"
	"grid/internal/validate"
)

// GridPlanEnvOptions configures BuildGridPlanMachineEnv using a singleton *gridpages.Service.
type GridPlanEnvOptions struct {
	Service      *gridpages.Service
	PlanBindings *planbindings.Service
	Workspace    string
	PlanKey      operator.PlanKey
	StatePath    string
	DryRun       bool
	Origin       string
	Linear       planmachine.LinearClient
	Run          autopilot.Runner
	ResolveArgv  func(ctx context.Context, pane riff.PaneSpec, preset string, worktree string) ([]string, error)
	Notify       func(ctx context.Context, title, body, link string)
	Wake         func(ctx context.Context, reason string)
	Dedupe       *planmachine.NotifyDedupe
	MergeMode    string
	SelfHost     string
	IsSelfHost   func(owner string) bool
}

// BuildGridPlanMachineEnv constructs a Grid-backed planmachine.Env backed by the
// server's singleton *gridpages.Service and *planbindings.Service.
func BuildGridPlanMachineEnv(ctx context.Context, opts GridPlanEnvOptions) (planmachine.Env, error) {
	if opts.Service == nil {
		return planmachine.Env{}, errors.New("serverruntime: non-nil gridpages.Service is required")
	}
	wsSlug := strings.TrimSpace(opts.Workspace)
	if wsSlug == "" {
		if hid, err := opts.Service.HostID(ctx); err == nil {
			wsSlug = hid
		}
	}
	if wsSlug == "" {
		return planmachine.Env{}, errors.New("serverruntime: grid plan machine requires a host workspace")
	}
	if !opts.PlanKey.Valid() {
		return planmachine.Env{}, fmt.Errorf("serverruntime: grid plan machine requires a valid PlanKey (got %q:%q)", opts.PlanKey.Org, opts.PlanKey.Project)
	}
	if opts.StatePath == "" {
		statePath, err := operator.HostStatePath()
		if err != nil {
			return planmachine.Env{}, fmt.Errorf("resolve operator state path: %w", err)
		}
		opts.StatePath = statePath
	}
	if opts.Run == nil {
		opts.Run = autopilot.ExecRunner{}
	}
	mergeMode := opts.MergeMode
	if mergeMode == "" {
		mergeMode = settings.Load().OperatorMergeMode
	}

	svc := opts.Service
	apEnv := NewGridAutopilotEnv(GridAutopilotEnvOptions{
		Service:     svc,
		Workspace:   wsSlug,
		PlanKey:     opts.PlanKey,
		StatePath:   opts.StatePath,
		DryRun:      opts.DryRun,
		Origin:      opts.Origin,
		Run:         opts.Run,
		ResolveArgv: opts.ResolveArgv,
		Notify: func(nCtx context.Context, title, body string) {
			if opts.Notify != nil {
				opts.Notify(nCtx, title, body, "")
			}
		},
	})

	selfHost := opts.SelfHost
	isSelfHost := opts.IsSelfHost
	if selfHost == "" || isSelfHost == nil {
		id := ResolveHostIdentity(opts.Origin)
		if selfHost == "" {
			selfHost = id.OwnerHostName()
		}
		if isSelfHost == nil {
			isSelfHost = id.MatchesOwnerHost
		}
	}

	return planmachine.Env{
		Linear:     opts.Linear,
		PlanKey:    opts.PlanKey,
		Workspace:  wsSlug,
		GridMode:   true,
		SelfHost:   selfHost,
		IsSelfHost: isSelfHost,
		ResolveRepo: func(rCtx context.Context, repoLabel, defaultRepo string) (string, error) {
			hopClient := hop.NewClient()
			return planmachine.ResolveRepoRoot(rCtx, planmachine.RepoSources{
				ListRepos:       hopClient.List,
				CloneRepo:       hopClient.Clone,
				Host:            selfHost,
				DryRun:          opts.DryRun,
				StrictRepoMatch: true,
				OperatorRoot: func(oCtx context.Context, _ string) (string, error) {
					if opts.PlanBindings != nil {
						if root, rerr := ResolvePlanOperatorRoot(oCtx, opts.PlanBindings, opts.PlanKey); rerr == nil && root != "" {
							return root, nil
						}
					}
					doc, err := svc.Store().ReadWorkspace(oCtx)
					if err != nil {
						return "", err
					}
					return doc.OperatorRoot, nil
				},
			}, wsSlug, repoLabel, defaultRepo)
		},
		HasFab: fabconfig.IsFabProject,
		QueueSnapshot: func(_ context.Context) ([]autopilot.QueueSnapshotItem, error) {
			return autopilot.SnapshotPlanQueue(opts.StatePath, opts.PlanKey)
		},
		Enqueue: func(eCtx context.Context, entries []autopilot.Entry, mode string) error {
			qOpts := autopilot.QueueOptions{
				Mode:    mode,
				ModeSet: mode != "",
			}
			if grp := ResolvePlanQueueGroup(entries); grp != "" {
				qOpts.Group = grp
				qOpts.GroupSet = true
			}
			_, err := autopilot.Enqueue(eCtx, apEnv, entries, qOpts, mergeMode)
			return err
		},
		StepAutopilot: func(sCtx context.Context) error {
			_, err := autopilot.Step(sCtx, apEnv)
			return err
		},
		LivePanes: func(pCtx context.Context) (map[string]operator.PaneInfo, error) {
			return GridSnapshotPanes(pCtx, svc)
		},
		PlanTabs: func(tCtx context.Context) ([]tmux.PlanIssueWindow, error) {
			if opts.PlanBindings == nil {
				return nil, nil
			}
			return ListPlanIssueWindowsFromBindings(tCtx, opts.PlanBindings, wsSlug, opts.PlanKey)
		},
		StampTab: func(sCtx context.Context, tabID, issueKey string) error {
			if opts.PlanBindings == nil {
				return nil
			}
			return StampPlanIssueTabWithCAS(sCtx, opts.PlanBindings, opts.PlanKey, tabID, issueKey, "worker")
		},
		TabURL: func(_ context.Context, tabID string) string {
			if gridv2.ValidateTabID(tabID) == nil {
				if addr, err := gridv2.FormatTabAddress(opts.Origin, tabID); err == nil {
					return addr.Display()
				}
				return tabID
			}
			return ""
		},
		PR: planmachine.GHPRProbe{},
		PlanOperator: func(oCtx context.Context, pk operator.PlanKey) (planmachine.PlanOperatorSnapshot, error) {
			if opts.PlanBindings == nil {
				return planmachine.PlanOperatorSnapshot{}, nil
			}
			b, ok, err := opts.PlanBindings.GetBinding(oCtx, pk.String())
			if err != nil || !ok || strings.TrimSpace(b.OperatorTabID) == "" {
				return planmachine.PlanOperatorSnapshot{}, err
			}
			snap := planmachine.PlanOperatorSnapshot{TabID: strings.TrimSpace(b.OperatorTabID)}
			if rt, rerr := svc.ReconcileTab(oCtx, snap.TabID); rerr == nil {
				if rt.Kind == gridv2.TabTerminal && rt.Terminal != nil {
					if rt.Terminal.Agent != nil {
						snap.Busy = rt.Terminal.Agent.State == "active" || rt.Terminal.Agent.State == "waiting"
					} else {
						snap.Busy = rt.Terminal.ActiveWork
					}
				}
			}
			return snap, nil
		},
		CheckDead: func(dCtx context.Context, itemID string) error {
			return autopilot.CheckDead(dCtx, apEnv, itemID)
		},
		DropDead: func(dCtx context.Context, itemID string) (autopilot.Leftover, error) {
			return autopilot.RemoveDead(dCtx, apEnv, itemID)
		},
		CheckRetryable: func(dCtx context.Context, itemID string) error {
			return autopilot.CheckRetryable(dCtx, apEnv, itemID)
		},
		DropRetryable: func(dCtx context.Context, itemID string) (autopilot.Leftover, error) {
			return autopilot.RemoveRetryable(dCtx, apEnv, itemID)
		},
		RecordLaunchError: func(rCtx context.Context, itemID, repo, dispatchedBase string, attErr operator.AttemptError) {
			_ = autopilot.RecordLaunchError(rCtx, apEnv, itemID, repo, dispatchedBase, attErr)
		},
		Notify: opts.Notify,
		Dedupe: opts.Dedupe,
		Wake: func(_ context.Context, reason string) {
			if opts.Wake != nil {
				opts.Wake(ctx, reason)
			}
		},
	}, nil
}

// GridAutopilotEnvOptions configures NewGridAutopilotEnv.
type GridAutopilotEnvOptions struct {
	Service        *gridpages.Service
	Workspace      string
	PlanKey        operator.PlanKey
	StatePath      string
	DryRun         bool
	Origin         string
	Run            autopilot.Runner
	ResolveArgv    func(ctx context.Context, pane riff.PaneSpec, preset string, worktree string) ([]string, error)
	Notify         func(ctx context.Context, title, body string)
	ReportPlanDone func(ctx context.Context, ev autopilot.PlanDone) error
}

// NewGridAutopilotEnv builds an autopilot.Env wired to the server's singleton
// *gridpages.Service.
func NewGridAutopilotEnv(opts GridAutopilotEnvOptions) autopilot.Env {
	run := opts.Run
	if run == nil {
		run = autopilot.ExecRunner{}
	}
	svc := opts.Service
	wsSlug := strings.TrimSpace(opts.Workspace)
	return autopilot.Env{
		Server:      wsSlug,
		PlanKey:     opts.PlanKey,
		StatePath:   opts.StatePath,
		GridService: svc,
		Run:         run,
		Spawn: GridPlanSpawner{
			Service:     svc,
			PlanKey:     opts.PlanKey,
			Run:         run,
			Origin:      opts.Origin,
			ResolveArgv: opts.ResolveArgv,
		},
		Panes: GridAutopilotPanes{
			Service: svc,
		},
		HostPaneCwds: func(hCtx context.Context) ([]string, error) {
			if svc == nil {
				return nil, errors.New("serverruntime: gridpages.Service unavailable")
			}
			return svc.SnapshotHostPaneCwds(hCtx)
		},
		Session: func(_ context.Context, repo string) (string, error) {
			if grp := PlanRepoGroup(repo); grp != "" {
				return grp, nil
			}
			return wsSlug, nil
		},
		DryRun:         opts.DryRun,
		Notify:         opts.Notify,
		ReportPlanDone: opts.ReportPlanDone,
	}
}

// GridSnapshotPanes snapshots live Grid terminal Tabs on the host Workspace using svc.
func GridSnapshotPanes(ctx context.Context, svc *gridpages.Service) (map[string]operator.PaneInfo, error) {
	if svc == nil {
		return nil, errors.New("serverruntime: gridpages.Service is required")
	}
	raw, err := svc.SnapshotTerminalPanes(ctx)
	if err != nil {
		return nil, err
	}
	memo := fabstatus.NewMemo()
	out := make(map[string]operator.PaneInfo, len(raw))
	for tabID, wp := range raw {
		if wp.Dead {
			continue
		}
		fab := memo.Derive(wp.Cwd)
		out[tabID] = operator.PaneInfo{
			PaneID:          tabID,
			WindowID:        wp.TabID,
			Cwd:             wp.Cwd,
			Command:         wp.Command,
			AgentState:      wp.AgentState,
			AgentStateEpoch: wp.StateAt,
			Change:          fab.Change,
			Stage:           fab.Stage,
			DisplayState:    fab.DisplayState,
		}
	}
	return out, nil
}

// GridAutopilotPanes implements autopilot.Panes backed by *gridpages.Service.
type GridAutopilotPanes struct {
	Service *gridpages.Service
}

// Snapshot returns live Grid terminal Tabs keyed by tab_<12>.
func (p GridAutopilotPanes) Snapshot(ctx context.Context) (map[string]operator.PaneInfo, error) {
	return GridSnapshotPanes(ctx, p.Service)
}

// PID returns the live shell PID for paneID (tab_<12>).
func (p GridAutopilotPanes) PID(ctx context.Context, paneID string) (int, error) {
	if p.Service == nil {
		return 0, errors.New("serverruntime: gridpages.Service is required")
	}
	raw, err := p.Service.SnapshotTerminalPanes(ctx)
	if err != nil {
		return 0, err
	}
	wp, ok := raw[paneID]
	if !ok || wp.Dead {
		return 0, fmt.Errorf("grid tab %s not live", paneID)
	}
	if wp.PID <= 0 {
		return 0, fmt.Errorf("grid tab %s has no pid", paneID)
	}
	return wp.PID, nil
}

// GridPlanSpawner implements autopilot.Spawner over the singleton *gridpages.Service.
type GridPlanSpawner struct {
	Service     *gridpages.Service
	PlanKey     operator.PlanKey
	Run         autopilot.Runner
	Origin      string
	ResolveArgv func(ctx context.Context, pane riff.PaneSpec, preset string, worktree string) ([]string, error)
}

// Spawn creates or reuses a git worktree, runs req.Prepare, spawns a Grid tab
// via riff.SpawnGrid (passing req.OpID for idempotency), and runs req.Opened.
func (s GridPlanSpawner) Spawn(ctx context.Context, req autopilot.SpawnRequest) (autopilot.SpawnResult, error) {
	if s.Service == nil {
		return autopilot.SpawnResult{}, errors.New("serverruntime: GridPlanSpawner requires non-nil Service")
	}
	worktreePath := req.ExistingWorktree
	branch := ""
	baseSHA := ""
	createdNewWorktree := false

	cleanupNewWorktree := func() {
		if !createdNewWorktree || worktreePath == "" {
			return
		}
		if s.runOrDefault() != nil {
			_, _ = s.runOrDefault().Run(context.Background(), req.Repo, "wt", "delete", worktreePath)
		}
	}

	if worktreePath == "" {
		argv := []string{"wt", "create"}
		if req.WorktreeName != "" {
			argv = append(argv, "--name", req.WorktreeName)
		}
		switch {
		case req.CheckoutBranch != "":
			argv = append(argv, "--checkout", req.CheckoutBranch)
		case req.BaseRef != "":
			argv = append(argv, "--base", req.BaseRef, "--fetch")
		}
		argv = append(argv, "--json", "--non-interactive", "--open", "skip")
		if req.NewBranch != "" && req.CheckoutBranch == "" {
			argv = append(argv, req.NewBranch)
		}
		var (
			out    string
			stderr string
			err    error
		)
		runner := s.runOrDefault()
		if _, isExec := runner.(autopilot.ExecRunner); isExec {
			hasFab := fabconfig.IsFabProject(req.Repo)
			res, rerr := stdioexec.DefaultPool.Run(ctx, stdioexec.Call{
				Binary:  "wt",
				Args:    argv[1:],
				Dir:     req.Repo,
				Timeout: riff.WtTimeout,
				Env:     BuildWtCreateEnv(os.Environ(), req.Repo, hasFab),
			})
			out = string(res.Stdout)
			stderr = string(res.Stderr)
			err = rerr
		} else {
			out, err = runner.Run(ctx, req.Repo, argv...)
		}
		envReceipt, decErr := decodeWtCreateResult(out, stderr, err)
		if decErr != nil {
			var wtErr *riff.WtCreateError
			if errors.As(decErr, &wtErr) {
				return autopilot.SpawnResult{}, decErr
			}
			return autopilot.SpawnResult{}, fmt.Errorf("wt create: %w", decErr)
		}
		if envReceipt.Path == "" {
			return autopilot.SpawnResult{}, fmt.Errorf("wt create receipt missing path (out=%q)", out)
		}
		worktreePath = envReceipt.Path
		branch = envReceipt.Branch
		baseSHA = envReceipt.BaseSHA
		createdNewWorktree = true
		if req.Prepare != nil {
			if perr := req.Prepare(ctx, worktreePath); perr != nil {
				cleanupNewWorktree()
				return autopilot.SpawnResult{}, fmt.Errorf("prepare worktree: %w", perr)
			}
		}
		if req.WorktreeCreated != nil {
			if werr := req.WorktreeCreated(worktreePath, branch); werr != nil {
				cleanupNewWorktree()
				return autopilot.SpawnResult{}, fmt.Errorf("record spawning worktree: %w", werr)
			}
		}
	}

	for _, b := range []string{branch, req.NewBranch, req.CheckoutBranch} {
		if b != "" && b != "HEAD" {
			branch = b
			break
		}
	}
	if branch == "" && s.runOrDefault() != nil {
		if out, err := s.runOrDefault().Run(ctx, worktreePath, "git", "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
			b := strings.TrimSpace(out)
			if b != "" && b != "HEAD" {
				branch = b
			}
		}
	}
	if branch == "" {
		cleanupNewWorktree()
		return autopilot.SpawnResult{}, fmt.Errorf("could not determine branch for worktree %s", worktreePath)
	}

	planKeyStr := ""
	if s.PlanKey.Valid() {
		planKeyStr = s.PlanKey.String()
	}
	res, err := riff.SpawnGrid(ctx, riff.GridOptions{
		Service:          s.Service,
		OpID:             req.OpID,
		Group:            req.Session,
		RepoRoot:         req.Repo,
		ExistingWorktree: worktreePath,
		TabTitle:         req.WorktreeName,
		Task:             req.Prompt,
		PlanKey:          planKeyStr,
		Owner:            "operator",
		Marker:           "auto",
		Note:             req.Note,
		Origin:           s.Origin,
		ResolveArgvFn:    s.ResolveArgv,
		EffectiveSpec: riff.EffectiveSpec{
			Panes: []riff.PaneSpec{{Kind: riff.PaneKindSkill, Value: req.Prompt}},
		},
	})
	if err != nil {
		cleanupNewWorktree()
		return autopilot.SpawnResult{}, err
	}
	spawnRes := autopilot.SpawnResult{
		PaneID:       res.TabID,
		Session:      req.Session,
		WindowID:     res.TabID,
		WorktreePath: worktreePath,
		Branch:       branch,
		BaseSHA:      baseSHA,
	}
	if req.Opened != nil {
		if oerr := req.Opened(spawnRes); oerr != nil {
			if wsDoc, rerr := s.Service.Store().ReadWorkspace(context.Background()); rerr == nil {
				_, cerr := s.Service.CloseTab(context.Background(), res.TabID, gridv2.CloseTabReq{
					ExpectedRev:       wsDoc.Rev,
					ConfirmActiveWork: true,
				})
				if cerr != nil {
					cleanupNewWorktree()
					return autopilot.SpawnResult{}, errors.Join(oerr, cerr)
				}
			}
			cleanupNewWorktree()
			return autopilot.SpawnResult{}, oerr
		}
	}
	return spawnRes, nil
}

func (s GridPlanSpawner) runOrDefault() autopilot.Runner {
	if s.Run != nil {
		return s.Run
	}
	return autopilot.ExecRunner{}
}

// BuildWtCreateEnv prepares the subprocess environment for `wt create`.
// When target repo is non-Fab and does not define WORKTREE_INIT_SCRIPT in its
// own .envrc, any inherited host-env WORKTREE_INIT_SCRIPT is stripped so a
// daemon-inherited direnv setting (e.g. "fab sync") cannot fail wt init (SHL-134).
func BuildWtCreateEnv(baseEnv []string, repoPath string, hasFab bool) []string {
	stripHostInit := false
	if !hasFab {
		_, repoDefinesInit := planmachine.ResolveRepoWorktreeInitScript(repoPath)
		stripHostInit = !repoDefinesInit
	}
	out := make([]string, 0, len(baseEnv)+3)
	for _, kv := range baseEnv {
		if stripHostInit && strings.HasPrefix(kv, "WORKTREE_INIT_SCRIPT=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=branch.autoSetupMerge",
		"GIT_CONFIG_VALUE_0=false",
	)
	return out
}

type wtCreateParsed struct {
	Path    string
	Branch  string
	BaseSHA string
}

func decodeWtCreateResult(out, stderr string, runErr error) (wtCreateParsed, error) {
	trimmed := bytes.TrimSpace([]byte(out))
	var receipt struct {
		OK     *bool `json:"ok"`
		Result *struct {
			Path    string  `json:"path"`
			Name    string  `json:"name"`
			Branch  *string `json:"branch"`
			BaseSHA *string `json:"base_sha"`
			Init    string  `json:"init"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Path    string `json:"path"`
		Branch  string `json:"branch"`
		BaseSHA string `json:"base_sha"`
	}
	if len(trimmed) == 0 {
		if runErr != nil {
			if msg := strings.TrimSpace(stderr); msg != "" {
				return wtCreateParsed{}, fmt.Errorf("%s: %w", msg, runErr)
			}
			return wtCreateParsed{}, runErr
		}
		return wtCreateParsed{}, errors.New("parse wt create receipt: empty stdout")
	}
	if uerr := json.Unmarshal(trimmed, &receipt); uerr != nil {
		if runErr != nil {
			if msg := strings.TrimSpace(stderr); msg != "" {
				return wtCreateParsed{}, fmt.Errorf("%s: %w", msg, runErr)
			}
			return wtCreateParsed{}, runErr
		}
		return wtCreateParsed{}, fmt.Errorf("parse wt create receipt: %w (out=%q)", uerr, out)
	}

	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}

	// Support both standard wt receipt (`ok: true, result: {...}`) and flat
	// test/legacy receipt (`path`, `branch`, `base_sha` without `ok` wrapper).
	isFailure := receipt.Error != nil || runErr != nil
	if receipt.OK != nil {
		if !*receipt.OK {
			isFailure = true
		}
	} else if receipt.Path == "" && receipt.Result == nil {
		isFailure = true
	}
	if isFailure {
		code := wtCreateExitCode(runErr)
		msg := ""
		if receipt.Error != nil {
			if receipt.Error.Code != 0 {
				code = receipt.Error.Code
			}
			msg = receipt.Error.Message
		}
		if msg == "" {
			if strings.TrimSpace(stderr) != "" {
				msg = strings.TrimSpace(stderr)
			} else if runErr != nil {
				msg = runErr.Error()
			} else {
				msg = "wt create failed"
			}
		}
		werr := &riff.WtCreateError{
			Code:    code,
			Message: msg,
		}
		if receipt.Result != nil && receipt.Result.Path != "" {
			werr.Kept = &riff.KeptWorktree{
				Path: receipt.Result.Path,
				Name: receipt.Result.Name,
				Init: receipt.Result.Init,
			}
		} else if receipt.Path != "" {
			werr.Kept = &riff.KeptWorktree{
				Path: receipt.Path,
			}
		}
		return wtCreateParsed{}, werr
	}

	if receipt.Result != nil && receipt.Result.Path != "" {
		return wtCreateParsed{
			Path:    receipt.Result.Path,
			Branch:  deref(receipt.Result.Branch),
			BaseSHA: deref(receipt.Result.BaseSHA),
		}, nil
	}
	return wtCreateParsed{
		Path:    receipt.Path,
		Branch:  receipt.Branch,
		BaseSHA: receipt.BaseSHA,
	}, nil
}

func wtCreateExitCode(err error) int {
	var sErr *stdioexec.ExitError
	if errors.As(err, &sErr) {
		return sErr.ExitCode
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return riff.ExitSubprocess
}

// ResolvePlanQueueGroup derives the group tag from the first entry's repo basename.
func ResolvePlanQueueGroup(entries []autopilot.Entry) string {
	if len(entries) == 0 {
		return ""
	}
	return PlanRepoGroup(entries[0].Repo)
}

// PlanRepoGroup validates and returns the repo basename as a group tag.
func PlanRepoGroup(repo string) string {
	base := filepath.Base(strings.TrimSpace(repo))
	if base != "" && base != "." && base != "/" && validate.ValidateNewName(base, "group") == "" {
		return base
	}
	return ""
}
