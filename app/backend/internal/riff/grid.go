package riff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/shellq"
	"grid/internal/validate"
)

// GridOptions configures a Grid Pages `grid riff` terminal spawn.
type GridOptions struct {
	Service            *gridpages.Service
	Store              *gridpages.Store
	Mux                gridpages.MuxEngine
	OpID               string // optional idempotency op_id persisted in state.db idempotency table
	PageID             string // optional explicit target pg_<12>
	Solo               bool   // force creating a new solo Page even for 1-pane spawns
	Group              string // --session/--group -> Tab.Tags
	RepoRoot           string
	Where              string // "worktree" (default) or "checkout"
	ExistingWorktree   string
	WorktreeName       string
	WorktreeBase       string
	WorktreeBranch     string
	CheckoutBranch     string
	WorktreeFetch      bool
	WorktreeNoUpstream bool
	TabTitle           string
	Task               string
	PlanKey            string
	PlanIssue          string
	Owner              string
	Marker             string
	Note               string
	Origin             string
	AgentPreset        string
	Approval           ApprovalMode
	EffectiveSpec      EffectiveSpec
	CommandArgv        [][]string // optional per-pane argv overrides (tests / direct callers)
	WtCreateFn         func(ctx context.Context, opts GridOptions) (worktreePath, branch string, err error)
	ResolveArgvFn      func(ctx context.Context, pane PaneSpec, preset string, worktree string) ([]string, error)
}

// GridResult reports the created public Grid Pages identifiers (no private
// engine IDs or legacy workspace/surface/resource IDs).
type GridResult struct {
	HostID       string   `json:"host_id"`
	PageID       string   `json:"page_id"`
	TabID        string   `json:"tab_id"`
	TabIDs       []string `json:"tabs"`
	URL          string   `json:"url"`
	WorktreePath string   `json:"worktree"`
	Branch       string   `json:"branch"`
}

// SpawnGrid creates a worktree via wt create (or uses RepoRoot in "checkout" mode),
// lazily starts the single host gmuxd, and spawns N terminal Tabs on the host
// Workspace (using top-left placement on a target Page for single-pane launches,
// or a Page with split Panes for multi-pane launches).
func SpawnGrid(ctx context.Context, opts GridOptions) (GridResult, error) {
	if opts.Where != "" && opts.Where != whereWorktree && opts.Where != whereCheckout {
		return GridResult{}, ValidationErr("grid riff: invalid where %q (want %q or %q)", opts.Where, whereWorktree, whereCheckout)
	}
	planIssue := strings.TrimSpace(opts.PlanIssue)
	if planIssue != "" {
		if msg := validate.ValidateIssueKey(planIssue); msg != "" {
			return GridResult{}, ValidationErr("grid riff: %s", msg)
		}
	}
	planKey := strings.TrimSpace(opts.PlanKey)
	if planKey != "" {
		if err := gridv2.ValidatePlanKey(planKey); err != nil {
			return GridResult{}, ValidationErr("grid riff: %s", err.Error())
		}
	}
	group := strings.TrimSpace(opts.Group)
	if group != "" {
		if err := gridv2.ValidateTag(group); err != nil {
			return GridResult{}, ValidationErr("grid riff: %s", err.Error())
		}
	}
	pageID := strings.TrimSpace(opts.PageID)
	if pageID != "" {
		if err := gridv2.ValidatePageID(pageID); err != nil {
			return GridResult{}, ValidationErr("grid riff: %s", err.Error())
		}
	}

	svc := opts.Service
	store := opts.Store
	if svc != nil && store == nil {
		store = svc.Store()
	}
	if store == nil {
		return GridResult{}, ValidationErr("grid riff: Store or Service is required")
	}
	if svc == nil {
		muxMgr := opts.Mux
		if muxMgr == nil {
			muxMgr = gridpages.NewDefaultMuxManager()
		}
		svc = gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{})
	}

	if opts.OpID != "" {
		if err := gridv2.ValidateOpID(opts.OpID); err != nil {
			return GridResult{}, ValidationErr("grid riff: %s", err.Error())
		}
	}

	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		return GridResult{}, err
	}

	opSpec := gridpages.OpSpec{
		OpID: opts.OpID,
	}
	if opSpec.OpID != "" {
		opSpec.Digest = gridSpawnOpDigest(wsDoc.HostID, opts)
		if prevBytes, found, cerr := store.CheckOpReplay(ctx, opSpec); cerr != nil {
			return GridResult{}, cerr
		} else if found {
			var replayed GridResult
			if uerr := json.Unmarshal(prevBytes, &replayed); uerr == nil && replayed.TabID != "" {
				return replayed, nil
			}
		}
	}

	panes := append([]PaneSpec(nil), opts.EffectiveSpec.Panes...)
	if opts.Task != "" {
		if len(panes) == 0 {
			panes = []PaneSpec{{Kind: PaneKindSkill, Value: opts.Task}}
		} else if panes[0].Kind == PaneKindSkill && panes[0].Value == "" {
			panes[0].Value = opts.Task
		}
	}
	if len(panes) == 0 {
		panes = []PaneSpec{{Kind: PaneKindCmd}}
	}

	var (
		worktreePath       string
		branch             string
		createdNewWorktree bool
	)
	switch {
	case opts.ExistingWorktree != "":
		worktreePath = opts.ExistingWorktree
		branch = readGitBranch(ctx, worktreePath)
	case opts.Where == whereCheckout:
		worktreePath = strings.TrimSpace(opts.RepoRoot)
		if worktreePath == "" {
			worktreePath = strings.TrimSpace(wsDoc.DefaultCwd)
		}
		if worktreePath == "" {
			return GridResult{}, ValidationErr("grid riff: repo root is empty in checkout mode")
		}
		branch = readGitBranch(ctx, worktreePath)
	default:
		wtFn := opts.WtCreateFn
		if wtFn == nil {
			wtFn = defaultGridWtCreate
			createdNewWorktree = true
		}
		worktreePath, branch, err = wtFn(ctx, opts)
		if err != nil {
			return GridResult{}, err
		}
	}

	cleanupWorktree := func() {
		if createdNewWorktree && worktreePath != "" {
			_ = rollbackWorktree(EffectiveSpec{RepoRoot: opts.RepoRoot}, worktreePath)
		}
	}

	effectivePreset, _ := gridpages.ResolveGridPreset(opts.AgentPreset, wsDoc.AgentPreset, "", wsDoc.Name)

	argvs := make([][]string, len(panes))
	for i, p := range panes {
		if i < len(opts.CommandArgv) && len(opts.CommandArgv[i]) > 0 {
			argvs[i] = append([]string(nil), opts.CommandArgv[i]...)
			continue
		}
		if opts.ResolveArgvFn != nil {
			argv, rerr := opts.ResolveArgvFn(ctx, p, effectivePreset, worktreePath)
			if rerr != nil {
				cleanupWorktree()
				return GridResult{}, rerr
			}
			argvs[i] = argv
			continue
		}
		argv, rerr := defaultGridPaneArgv(ctx, p, effectivePreset, opts.Approval, worktreePath)
		if rerr != nil {
			cleanupWorktree()
			return GridResult{}, rerr
		}
		argvs[i] = argv
	}

	tabTitle := strings.TrimSpace(opts.TabTitle)
	if tabTitle == "" && planIssue != "" {
		tabTitle = planIssue
	}
	if tabTitle == "" {
		tabTitle = filepath.Base(worktreePath)
	}
	if tabTitle == "" {
		tabTitle = "riff"
	}

	var tags []string
	if group != "" {
		tags = []string{group}
	}

	var tabNote *gridv2.TabNote
	if note := strings.TrimSpace(opts.Note); note != "" {
		tabNote = &gridv2.TabNote{
			Text: note,
			At:   time.Now().Unix(),
		}
	}

	// Determine placement for the primary (first) Tab:
	// - Explicit PageID -> top_left on that Page.
	// - Single pane and !Solo and an existing Page exists -> top_left on selected/first Page.
	// - Multi-pane without explicit PageID, or Solo, or empty host -> new solo Page.
	targetPageID := pageID
	if targetPageID == "" && !opts.Solo && len(panes) == 1 {
		if wsDoc.SelectedPageID != "" {
			if _, ok := wsDoc.Pages[wsDoc.SelectedPageID]; ok {
				targetPageID = wsDoc.SelectedPageID
			}
		}
		if targetPageID == "" && len(wsDoc.PageOrder) > 0 {
			targetPageID = wsDoc.PageOrder[0]
		}
	}

	var createdTabIDs []string
	cleanupCreatedTabs := func() {
		for i := len(createdTabIDs) - 1; i >= 0; i-- {
			doc, rerr := store.ReadWorkspace(context.Background())
			if rerr != nil {
				break
			}
			_, _ = svc.CloseTab(context.Background(), createdTabIDs[i], gridv2.CloseTabReq{
				ExpectedRev:       doc.Rev,
				ConfirmActiveWork: true,
			})
		}
		cleanupWorktree()
	}

	makeSpec := func(idx int) gridv2.NewTabSpec {
		title := tabTitle
		if len(argvs) > 1 {
			title = fmt.Sprintf("%s-%d", tabTitle, idx+1)
		}
		issue := ""
		if idx == 0 {
			issue = planIssue
		}
		return gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: title,
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  worktreePath,
					Argv: append([]string(nil), argvs[idx]...),
					Cols: 120,
					Rows: 36,
				},
			},
			Tags:        tags,
			Marker:      opts.Marker,
			Note:        tabNote,
			Owner:       opts.Owner,
			AgentPreset: opts.AgentPreset,
			PlanKey:     planKey,
			PlanIssue:   issue,
		}
	}

	// Create first Tab (top-left on targetPageID, or new solo Page).
	var (
		firstResp gridv2.TabMutationResp
		curRev    int64
	)
	for range 5 {
		doc, rerr := store.ReadWorkspace(ctx)
		if rerr != nil {
			cleanupWorktree()
			return GridResult{}, rerr
		}
		placement := gridv2.TabPlacement{Mode: gridv2.PlacementSolo}
		if targetPageID != "" {
			placement = gridv2.TabPlacement{
				Mode:   gridv2.PlacementTopLeft,
				PageID: targetPageID,
			}
		}
		firstResp, err = svc.CreateTab(ctx, gridv2.CreateTabReq{
			ExpectedRev: doc.Rev,
			Placement:   placement,
			Tab:         makeSpec(0),
		})
		if err == nil {
			curRev = firstResp.Workspace.Rev
			break
		}
		var rc *gridpages.RevConflictError
		if errors.As(err, &rc) {
			continue
		}
		cleanupWorktree()
		return GridResult{}, err
	}
	if err != nil {
		cleanupWorktree()
		return GridResult{}, err
	}

	createdTabIDs = append(createdTabIDs, firstResp.Tab.ID)
	finalPageID := firstResp.Page.ID

	// Split remaining panes into sibling Panes on the same Page.
	layoutName := opts.EffectiveSpec.Layout
	if layoutName == "" || layoutName == "auto" {
		layoutName = autoLayout(len(argvs))
	}
	for i := 1; i < len(argvs); i++ {
		dir := splitDirForRiffPane(layoutName, i)
		anchorTabID := createdTabIDs[len(createdTabIDs)-1]
		if layoutName == "main-vertical" && i > 1 {
			dir = gridv2.SplitVertical
		} else if layoutName == "main-horizontal" && i > 1 {
			dir = gridv2.SplitHorizontal
		}
		var splitResp gridv2.TabMutationResp
		for range 5 {
			splitResp, err = svc.SplitTab(ctx, anchorTabID, gridv2.SplitTabReq{
				ExpectedRev: curRev,
				Dir:         dir,
				Side:        gridv2.SplitAfter,
				Tab:         makeSpec(i),
			})
			if err == nil {
				curRev = splitResp.Workspace.Rev
				break
			}
			var rc *gridpages.RevConflictError
			if errors.As(err, &rc) {
				doc, rerr := store.ReadWorkspace(ctx)
				if rerr != nil {
					cleanupCreatedTabs()
					return GridResult{}, rerr
				}
				curRev = doc.Rev
				continue
			}
			cleanupCreatedTabs()
			return GridResult{}, err
		}
		if err != nil {
			cleanupCreatedTabs()
			return GridResult{}, err
		}
		createdTabIDs = append(createdTabIDs, splitResp.Tab.ID)
	}

	origin := strings.TrimSpace(opts.Origin)
	if origin == "" {
		origin = firstResp.Workspace.CanonicalOrigin
	}
	resURL := formatGridResultURL(origin, firstResp.Tab.ID)
	gridRes := GridResult{
		HostID:       firstResp.Workspace.HostID,
		PageID:       finalPageID,
		TabID:        firstResp.Tab.ID,
		TabIDs:       createdTabIDs,
		URL:          resURL,
		WorktreePath: worktreePath,
		Branch:       branch,
	}

	if opSpec.OpID != "" {
		if resBytes, merr := json.Marshal(gridRes); merr == nil {
			_ = store.RecordExternalOp(ctx, opSpec, resBytes)
		}
	}

	return gridRes, nil
}

func splitDirForRiffPane(layoutName string, idx int) gridv2.SplitDir {
	switch layoutName {
	case "even-vertical", "main-horizontal":
		return gridv2.SplitVertical
	case "even-horizontal", "main-vertical":
		return gridv2.SplitHorizontal
	default:
		if idx%2 == 1 {
			return gridv2.SplitHorizontal
		}
		return gridv2.SplitVertical
	}
}

func gridSpawnOpDigest(hostID string, opts GridOptions) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s|%s",
		hostID,
		strings.TrimSpace(opts.PageID),
		strings.TrimSpace(opts.PlanIssue),
		strings.TrimSpace(opts.WorktreeName),
		strings.TrimSpace(opts.RepoRoot),
		strings.TrimSpace(opts.Group),
		strings.TrimSpace(opts.Where),
		strings.TrimSpace(opts.Owner),
	)
	return hex.EncodeToString(h.Sum(nil))
}

func formatGridResultURL(origin, tabID string) string {
	if addr, err := gridv2.FormatTabAddress(origin, tabID); err == nil {
		return addr.Display()
	}
	return tabID
}

func defaultGridWtCreate(ctx context.Context, opts GridOptions) (string, string, error) {
	spec := opts.EffectiveSpec
	spec.Where = whereWorktree
	spec.WorktreeName = opts.WorktreeName
	spec.WorktreeBase = opts.WorktreeBase
	spec.WorktreeBranch = opts.WorktreeBranch
	spec.CheckoutBranch = opts.CheckoutBranch
	spec.WorktreeFetch = opts.WorktreeFetch
	spec.WorktreeNoUpstream = opts.WorktreeNoUpstream
	args := buildWtCreateArgs(spec, spec.Passthrough)

	wctx, cancel := context.WithTimeout(ctx, WtTimeout)
	defer cancel()
	cmd := exec.CommandContext(wctx, "wt", args...)
	cmd.Dir = opts.RepoRoot
	if opts.WorktreeNoUpstream {
		cmd.Env = append(os.Environ(), noUpstreamEnv...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("wt create: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var envelope struct {
		OK     *bool  `json:"ok"`
		Path   string `json:"path"`
		Branch string `json:"branch"`
		Result *struct {
			Path   string `json:"path"`
			Branch string `json:"branch"`
		} `json:"result"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		return "", "", fmt.Errorf("parse wt create output: %w (%s)", err, stdout.String())
	}
	wtPath, wtBranch := envelope.Path, envelope.Branch
	if envelope.Result != nil && envelope.Result.Path != "" {
		wtPath, wtBranch = envelope.Result.Path, envelope.Result.Branch
	}
	if wtPath == "" {
		return "", "", fmt.Errorf("parse wt create output: missing path (%s)", stdout.String())
	}
	return wtPath, wtBranch, nil
}

func defaultGridPaneArgv(ctx context.Context, pane PaneSpec, preset string, approval ApprovalMode, worktree string) ([]string, error) {
	if pane.Kind == PaneKindCmd {
		if strings.TrimSpace(pane.Value) == "" {
			sh := os.Getenv("SHELL")
			if sh == "" {
				sh = "/bin/sh"
			}
			return []string{sh}, nil
		}
		return []string{"/bin/sh", "-c", pane.Value}, nil
	}
	agent, err := ResolveAgentWithApproval(ctx, worktree, DefaultRole, preset, approval)
	if err != nil {
		return nil, err
	}
	cmdLine := agent.Launcher
	if pane.Value != "" {
		rendered := RenderSkillRef(agent.SkillPrefix, pane.Value)
		if agent.StartPrompt.IsFlag() {
			cmdLine = fmt.Sprintf("%s %s %s", agent.Launcher, string(agent.StartPrompt), shellq.Quote(rendered))
		} else {
			cmdLine = fmt.Sprintf("%s %s", agent.Launcher, shellq.Quote(rendered))
		}
	}
	return []string{"/bin/sh", "-c", cmdLine}, nil
}

func readGitBranch(ctx context.Context, dir string) string {
	gctx, cancel := context.WithTimeout(ctx, TmuxTimeout)
	defer cancel()
	out, err := exec.CommandContext(gctx, "git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	b := strings.TrimSpace(string(out))
	if b == "HEAD" {
		return ""
	}
	return b
}
