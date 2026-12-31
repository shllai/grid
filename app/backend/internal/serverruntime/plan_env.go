package serverruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"grid/internal/autopilot"
	"grid/internal/fabconfig"
	"grid/internal/fabstatus"
	"grid/internal/gridstore"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/riff"
	"grid/internal/settings"
	"grid/internal/stdioexec"
	"grid/internal/tabaddr"
	"grid/internal/tmux"
	"grid/internal/validate"
)

// GridPlanEnvOptions configures BuildGridPlanMachineEnv using a singleton *gridstore.Service.
type GridPlanEnvOptions struct {
	Service      *gridstore.Service
	PlanBindings *planbindings.Service
	Workspace    string
	PlanKey      operator.PlanKey
	StatePath   string
	DryRun      bool
	Origin      string
	Linear      planmachine.LinearClient
	Run         autopilot.Runner
	ResolveArgv func(ctx context.Context, pane riff.PaneSpec, preset string, worktree string) ([]string, error)
	Notify      func(ctx context.Context, title, body, link string)
	Wake        func(ctx context.Context, reason string)
	Dedupe      *planmachine.NotifyDedupe
	MergeMode   string
	SelfHost    string
	IsSelfHost  func(owner string) bool
}

// BuildGridPlanMachineEnv constructs a Grid-backed planmachine.Env backed by the
// server's singleton *gridstore.Service.
func BuildGridPlanMachineEnv(ctx context.Context, opts GridPlanEnvOptions) (planmachine.Env, error) {
	if opts.Service == nil {
		return planmachine.Env{}, errors.New("serverruntime: non-nil gridstore.Service is required")
	}
	wsSlug := strings.TrimSpace(opts.Workspace)
	if wsSlug == "" {
		return planmachine.Env{}, errors.New("serverruntime: grid plan machine requires a workspace")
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
			return planmachine.ResolveRepoRoot(rCtx, planmachine.RepoSources{
				ListRepos: hop.NewClient().List,
				OperatorRoot: func(oCtx context.Context, ws string) (string, error) {
					if opts.PlanBindings != nil {
						if root, rerr := ResolvePlanOperatorRoot(oCtx, opts.PlanBindings, opts.PlanKey); rerr == nil && root != "" {
							return root, nil
						}
					}
					return svc.Store().GetOperatorRoot(ws)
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
			return GridSnapshotPanes(pCtx, svc, wsSlug)
		},
		PlanTabs: func(tCtx context.Context) ([]tmux.PlanIssueWindow, error) {
			if opts.PlanBindings != nil {
				return ListPlanIssueWindowsFromBindings(tCtx, opts.PlanBindings, wsSlug, opts.PlanKey)
			}
			tabs, err := svc.Store().ListPlanIssueTabs(wsSlug)
			if err != nil {
				return nil, err
			}
			out := make([]tmux.PlanIssueWindow, 0, len(tabs))
			for _, t := range tabs {
				if _, belongsOther := operator.PlanWorktreeMatches(t.TabTitle, opts.PlanKey); belongsOther {
					continue
				}
				out = append(out, tmux.PlanIssueWindow{
					WindowID: t.TabID,
					Session:  t.WorkspaceSlug,
					Name:     t.TabTitle,
					IssueKey: t.IssueKey,
				})
			}
			return out, nil
		},
		StampTab: func(sCtx context.Context, surfaceOrTabID, issueKey string) error {
			if opts.PlanBindings != nil && gridv2.ValidateTabID(surfaceOrTabID) == nil {
				return StampPlanIssueTabWithCAS(sCtx, opts.PlanBindings, opts.PlanKey, surfaceOrTabID, issueKey, "worker")
			}
			return svc.Store().SetTabPlanIssue(wsSlug, surfaceOrTabID, issueKey)
		},
		TabURL: func(_ context.Context, surfaceID string) string {
			if gridv2.ValidateTabID(surfaceID) == nil {
				if addr, err := gridv2.FormatTabAddress(opts.Origin, surfaceID); err == nil {
					return addr.Display()
				}
				return surfaceID
			}
			wsID, err := svc.Store().ResolveWorkspaceID(wsSlug)
			if err != nil {
				return ""
			}
			doc, err := svc.Store().ReadWorkspace(wsID)
			if err != nil {
				return ""
			}
			var tabID string
			for _, tid := range doc.TabOrder {
				tab := doc.Tabs[tid]
				if gridstore.FindSurfaceStack(tab.Layout, surfaceID) != nil {
					tabID = tid
					break
				}
			}
			if tabID == "" {
				if gridstore.ValidateTabID(surfaceID) == nil {
					tabID = surfaceID
					surfaceID = ""
				} else {
					return ""
				}
			}
			if strings.TrimSpace(opts.Origin) != "" {
				if full, ferr := tabaddr.FormatCanonicalGridURL(opts.Origin, doc.Slug, tabID, surfaceID); ferr == nil {
					return full
				}
			}
			rel := "/workspace/" + doc.Slug + "/" + tabID
			if surfaceID != "" {
				rel += "#" + surfaceID
			}
			return rel
		},
		PR: planmachine.GHPRProbe{},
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
	Service        *gridstore.Service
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
// *gridstore.Service.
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
			Workspace:   wsSlug,
			Run:         run,
			Origin:      opts.Origin,
			ResolveArgv: opts.ResolveArgv,
		},
		Panes: GridAutopilotPanes{
			Service:   svc,
			Workspace: wsSlug,
		},
		HostPaneCwds: func(hCtx context.Context) ([]string, error) {
			if svc == nil {
				return nil, errors.New("serverruntime: gridstore.Service unavailable")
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

// GridSnapshotPanes snapshots live Grid terminal surfaces for wsSlug using svc.
func GridSnapshotPanes(ctx context.Context, svc *gridstore.Service, wsSlug string) (map[string]operator.PaneInfo, error) {
	if svc == nil {
		return nil, errors.New("serverruntime: gridstore.Service is required")
	}
	raw, err := svc.SnapshotWorkspacePanes(ctx, wsSlug)
	if err != nil {
		return nil, err
	}
	memo := fabstatus.NewMemo()
	out := make(map[string]operator.PaneInfo, len(raw))
	for sfcID, wp := range raw {
		if wp.Dead {
			continue
		}
		fab := memo.Derive(wp.Cwd)
		out[sfcID] = operator.PaneInfo{
			PaneID:          sfcID,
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

// GridAutopilotPanes implements autopilot.Panes backed by *gridstore.Service.
type GridAutopilotPanes struct {
	Service   *gridstore.Service
	Workspace string
}

// Snapshot returns live Grid surfaces keyed by surface_id.
func (p GridAutopilotPanes) Snapshot(ctx context.Context) (map[string]operator.PaneInfo, error) {
	return GridSnapshotPanes(ctx, p.Service, p.Workspace)
}

// PID returns the live shell PID for paneID (surface_id).
func (p GridAutopilotPanes) PID(ctx context.Context, paneID string) (int, error) {
	if p.Service == nil {
		return 0, errors.New("serverruntime: gridstore.Service is required")
	}
	raw, err := p.Service.SnapshotWorkspacePanes(ctx, p.Workspace)
	if err != nil {
		return 0, err
	}
	wp, ok := raw[paneID]
	if !ok || wp.Dead {
		return 0, fmt.Errorf("grid surface %s not live", paneID)
	}
	if wp.PID <= 0 {
		return 0, fmt.Errorf("grid surface %s has no pid", paneID)
	}
	return wp.PID, nil
}

// GridPlanSpawner implements autopilot.Spawner over the singleton *gridstore.Service.
type GridPlanSpawner struct {
	Service     *gridstore.Service
	Workspace   string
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
		var out string
		var err error
		runner := s.runOrDefault()
		if _, isExec := runner.(autopilot.ExecRunner); isExec {
			res, rerr := stdioexec.DefaultPool.Run(ctx, stdioexec.Call{
				Binary:  "wt",
				Args:    argv[1:],
				Dir:     req.Repo,
				Timeout: riff.WtTimeout,
				Env: append(os.Environ(),
					"GIT_CONFIG_COUNT=1",
					"GIT_CONFIG_KEY_0=branch.autoSetupMerge",
					"GIT_CONFIG_VALUE_0=false",
				),
			})
			out = string(res.Stdout)
			if rerr != nil {
				err = fmt.Errorf("%s: %w", strings.TrimSpace(string(res.Stderr)), rerr)
			}
		} else {
			out, err = runner.Run(ctx, req.Repo, argv...)
		}
		if err != nil {
			return autopilot.SpawnResult{}, fmt.Errorf("wt create: %w", err)
		}
		var envReceipt struct {
			OK     bool `json:"ok"`
			Result *struct {
				Path    string `json:"path"`
				Branch  string `json:"branch"`
				BaseSHA string `json:"base_sha"`
			} `json:"result"`
			Path    string `json:"path"`
			Branch  string `json:"branch"`
			BaseSHA string `json:"base_sha"`
		}
		if uerr := json.Unmarshal([]byte(strings.TrimSpace(out)), &envReceipt); uerr != nil {
			return autopilot.SpawnResult{}, fmt.Errorf("parse wt create receipt: %w (out=%q)", uerr, out)
		}
		if envReceipt.Result != nil && envReceipt.Result.Path != "" {
			worktreePath = envReceipt.Result.Path
			branch = envReceipt.Result.Branch
			baseSHA = envReceipt.Result.BaseSHA
		} else if envReceipt.Path != "" {
			worktreePath = envReceipt.Path
			branch = envReceipt.Branch
			baseSHA = envReceipt.BaseSHA
		}
		if worktreePath == "" {
			return autopilot.SpawnResult{}, fmt.Errorf("wt create receipt missing path (out=%q)", out)
		}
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

	res, err := riff.SpawnGrid(ctx, riff.GridOptions{
		Store:            s.Service.Store(),
		Mux:              s.Service.Mux(),
		OpID:             req.OpID,
		Workspace:        s.Workspace,
		Group:            req.Session,
		RepoRoot:         req.Repo,
		ExistingWorktree: worktreePath,
		TabTitle:         req.WorktreeName,
		Task:             req.Prompt,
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
	var sfcID string
	if len(res.SurfaceIDs) > 0 {
		sfcID = res.SurfaceIDs[0]
	}
	spawnRes := autopilot.SpawnResult{
		PaneID:       sfcID,
		Session:      req.Session,
		WindowID:     res.TabID,
		WorktreePath: worktreePath,
		Branch:       branch,
		BaseSHA:      baseSHA,
	}
	if req.Opened != nil {
		if oerr := req.Opened(spawnRes); oerr != nil {
			if wsDoc, rerr := s.Service.Store().ReadWorkspace(res.WorkspaceID); rerr == nil {
				_, _, cerr := s.Service.CloseTab(context.Background(), res.WorkspaceID, res.TabID, gridstore.CloseReq{
					ExpectedRev: wsDoc.Rev,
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
