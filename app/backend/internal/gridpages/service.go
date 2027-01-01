package gridpages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridv2"
	"grid/internal/promptscan"
)

const (
	defaultTermCols uint16 = 120
	defaultTermRows uint16 = 36
	serviceTimeout         = 10 * time.Second
	awaitPollInterval      = 100 * time.Millisecond
	awaitMaxTimeoutSec     = 300
)

// TabCloseHook runs after a non-replay terminal Tab or Page close commits
// atomically in SQLite (used to reconcile operator/state.yaml and broadcast
// plan/workspace state changes). Non-terminal Tabs (such as plan views) never
// trigger worker/operator reconciliation.
type TabCloseHook func(ctx context.Context, closedTabID string, cleanup gridv2.TabBindingCleanupResult)

// ServiceOptions configures optional collaborators for Service.
type ServiceOptions struct {
	AgentStateDir string
	Viewers       ViewerLookup
	TabCloseHook  TabCloseHook
	Now           func() time.Time
	// UserHomeDir optionally overrides os.UserHomeDir for isolated testing.
	UserHomeDir func() (string, error)
	// CanResumeCLI optionally overrides the gig-backed resumable CLI predicate for isolated testing.
	CanResumeCLI func(cli string) bool
	// LookPath optionally overrides exec.LookPath (e.g. gig lookup) for isolated testing.
	LookPath func(file string) (string, error)
}

// Service coordinates durable schema v3 Store transactions, lazy single-host
// gmuxd terminal lifecycle, live reconciliation, and terminal I/O operations.
type Service struct {
	store          *Store
	mux            MuxEngine
	agentStateDir  string
	viewers        ViewerLookup
	tabCloseMu     sync.RWMutex
	tabCloseHook   TabCloseHook
	now            func() time.Time
	userHomeDir    func() (string, error)
	canResumeCLIFn func(cli string) bool
	lookPath       func(file string) (string, error)

	inFlightMu sync.Mutex
	inFlight   map[string]int
}

// NewService constructs an isolated Grid Pages lifecycle Service.
func NewService(store *Store, mux MuxEngine, opts ServiceOptions) *Service {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	homeFn := opts.UserHomeDir
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	return &Service{
		store:          store,
		mux:            mux,
		agentStateDir:  opts.AgentStateDir,
		viewers:        opts.Viewers,
		tabCloseHook:   opts.TabCloseHook,
		now:            nowFn,
		userHomeDir:    homeFn,
		canResumeCLIFn: opts.CanResumeCLI,
		lookPath:       opts.LookPath,
		inFlight:       make(map[string]int),
	}
}

// SetTabCloseHook wires or replaces the post-close reconciliation callback.
func (sv *Service) SetTabCloseHook(hook TabCloseHook) {
	if sv == nil {
		return
	}
	sv.tabCloseMu.Lock()
	sv.tabCloseHook = hook
	sv.tabCloseMu.Unlock()
}

func (sv *Service) fireTabCloseHook(ctx context.Context, tabID string, cleanup gridv2.TabBindingCleanupResult) {
	if sv == nil {
		return
	}
	sv.tabCloseMu.RLock()
	hook := sv.tabCloseHook
	sv.tabCloseMu.RUnlock()
	if hook != nil {
		hook(ctx, tabID, cleanup)
	}
}

// Store returns the underlying schema v3 Store.
func (sv *Service) Store() *Store { return sv.store }

// Mux returns the configured host MuxEngine.
func (sv *Service) Mux() MuxEngine { return sv.mux }

// AgentStateDir returns the configured agent-state sidecar directory override.
func (sv *Service) AgentStateDir() string { return sv.agentStateDir }

// HostID returns the stable host_<12> identifier from state.db.
func (sv *Service) HostID(ctx context.Context) (string, error) {
	if sv == nil || sv.store == nil {
		return "", errors.New("gridpages: store not initialized")
	}
	return sv.store.HostID(ctx)
}

// Close checkpoints and closes the underlying SQLite Store without stopping
// the independent host gmuxd engine (Constitution §II & §VI).
func (sv *Service) Close() error {
	if sv == nil || sv.store == nil {
		return nil
	}
	return sv.store.Close()
}

// TrackInFlightOp marks opID as in-flight until the returned cleanup function
// runs so GET /api/grid/ops/{opId} reports status="in_flight" for multi-step
// server operations such as POST /api/grid/riff.
func (sv *Service) TrackInFlightOp(opID string) func() {
	return sv.trackInFlight(opID)
}

func (sv *Service) trackInFlight(opID string) func() {
	if opID == "" {
		return func() {}
	}
	sv.inFlightMu.Lock()
	sv.inFlight[opID]++
	sv.inFlightMu.Unlock()
	return func() {
		sv.inFlightMu.Lock()
		sv.inFlight[opID]--
		if sv.inFlight[opID] <= 0 {
			delete(sv.inFlight, opID)
		}
		sv.inFlightMu.Unlock()
	}
}

func (sv *Service) isOpInFlight(opID string) bool {
	if opID == "" {
		return false
	}
	sv.inFlightMu.Lock()
	n := sv.inFlight[opID]
	sv.inFlightMu.Unlock()
	return n > 0
}

// LookupOp reports the durable or in-flight status of an idempotent op_id.
func (sv *Service) LookupOp(ctx context.Context, opID string) (gridv2.OpLookupResp, error) {
	resp, err := sv.store.LookupCommittedOp(ctx, opID)
	if err != nil {
		return gridv2.OpLookupResp{}, err
	}
	if resp.Status == gridv2.OpStatusUnknown && sv.isOpInFlight(opID) {
		resp.Status = gridv2.OpStatusInFlight
	}
	return resp, nil
}

// ResolveTarget resolves a bare tab_<12> or canonical HTTPS URL on this host.
func (sv *Service) ResolveTarget(ctx context.Context, target string) (gridv2.ResolvedTab, error) {
	resolved, err := sv.store.ResolveTarget(ctx, target)
	if err != nil {
		return gridv2.ResolvedTab{}, err
	}
	if strings.TrimSpace(resolved.Title) == "" {
		if rt, rerr := sv.ReconcileTab(ctx, resolved.TabID); rerr == nil {
			resolved.Title = rt.Title
		} else {
			resolved.Title = gridv2.ResolveTabDisplayTitle(gridv2.Tab{
				ID:     resolved.TabID,
				PageID: resolved.PageID,
				Kind:   resolved.Kind,
			}, nil)
		}
	}
	return resolved, nil
}

// UpdateWorkspace updates host Workspace metadata with CAS and op_id.
func (sv *Service) UpdateWorkspace(ctx context.Context, req gridv2.UpdateWorkspaceReq) (gridv2.WorkspaceMutationResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.UpdateWorkspace(ctx, req)
}

// Select updates host-scoped Page/Tab selection with CAS and op_id.
func (sv *Service) Select(ctx context.Context, req gridv2.SelectReq) (gridv2.WorkspaceMutationResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.Select(ctx, req)
}

// SetHostOperator assigns or clears the Host Operator terminal Tab with CAS and op_id.
func (sv *Service) SetHostOperator(ctx context.Context, req gridv2.SetHostOperatorReq) (gridv2.SetHostOperatorResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.SetHostOperator(ctx, req)
}

// ReorderPages reorders workspace.page_order with CAS and op_id.
func (sv *Service) ReorderPages(ctx context.Context, req gridv2.ReorderPagesReq) (gridv2.WorkspaceMutationResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.ReorderPages(ctx, req)
}

// UpdatePage updates Page metadata with CAS and op_id.
func (sv *Service) UpdatePage(ctx context.Context, pageID string, req gridv2.UpdatePageReq) (gridv2.PageMutationResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.UpdatePage(ctx, pageID, req)
}

// SetSplitWeights updates split weights by child-index path with CAS and op_id.
func (sv *Service) SetSplitWeights(ctx context.Context, pageID string, req gridv2.SetSplitWeightsReq) (gridv2.PageMutationResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.SetSplitWeights(ctx, pageID, req)
}

// UpdateTab updates mutable Tab metadata and kind-specific fields with CAS and op_id.
func (sv *Service) UpdateTab(ctx context.Context, tabID string, req gridv2.UpdateTabReq) (gridv2.TabMutationResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.UpdateTab(ctx, tabID, req)
}

// MoveTab atomically moves a Tab within the same host Workspace.
// Cross-host moves are rejected with 422 cross_host_move_forbidden.
// Moves change layout only and never touch gmuxd.
func (sv *Service) MoveTab(ctx context.Context, tabID string, req gridv2.MoveTabReq) (gridv2.MoveTabResp, error) {
	done := sv.trackInFlight(req.OpID)
	defer done()
	return sv.store.MoveTab(ctx, tabID, req)
}

// CreatePage creates a new solo Page with one initial Tab.
// Non-terminal initial Tabs never spawn gmuxd. Terminal initial Tabs use a
// two-phase lifecycle: replay check -> preflight CAS -> spawn PTY -> ACID commit
// (with best-effort PTY cleanup on commit failure or concurrent replay).
func (sv *Service) CreatePage(ctx context.Context, req gridv2.CreatePageReq) (gridv2.CreatePageResp, error) {
	if err := gridv2.ValidateNewTabSpec(req.Tab); err != nil {
		return gridv2.CreatePageResp{}, err
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.CreatePageResp{}, err
		}
	}

	if req.Tab.Kind != gridv2.TabTerminal {
		done := sv.trackInFlight(req.OpID)
		defer done()
		return sv.store.CreatePage(ctx, req, TerminalBinding{})
	}

	digest, err := DigestOperation("page.create", "", req)
	if err != nil {
		return gridv2.CreatePageResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.CreatePageResp{}, rerr
	} else if replayed {
		var resp gridv2.CreatePageResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.CreatePageResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	if err := sv.store.preflightCheckRev(ctx, req.ExpectedRev); err != nil {
		return gridv2.CreatePageResp{}, err
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.CreatePageResp{}, err
	}

	spawned, err := sv.spawnTerminal(ctx, doc, "", req.Tab.Terminal)
	if err != nil {
		return gridv2.CreatePageResp{}, err
	}

	resp, err := sv.store.CreatePage(ctx, req, spawned)
	if err != nil {
		sv.closeTerminalBestEffort(spawned)
		return gridv2.CreatePageResp{}, err
	}
	if resp.IdempotentReplay {
		sv.closeTerminalBestEffort(spawned)
		return resp, nil
	}
	sv.labelTerminalBestEffort(ctx, spawned, resp.Workspace.HostID, resp.Tab.ID)
	return resp, nil
}

// CreateTab creates a new Tab using Placement (solo, top_left, focused, tab_pane).
// Non-terminal Tabs never spawn gmuxd; terminal Tabs use two-phase creation
// with rollback cleanup on commit failure or concurrent idempotent replay.
func (sv *Service) CreateTab(ctx context.Context, req gridv2.CreateTabReq) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidatePlacement(req.Placement); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if err := gridv2.ValidateNewTabSpec(req.Tab); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.TabMutationResp{}, err
		}
	}

	if req.Tab.Kind != gridv2.TabTerminal {
		done := sv.trackInFlight(req.OpID)
		defer done()
		return sv.store.CreateTab(ctx, req, TerminalBinding{})
	}

	digest, err := DigestOperation("tab.create", "", req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.TabMutationResp{}, rerr
	} else if replayed {
		var resp gridv2.TabMutationResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.TabMutationResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	if err := sv.store.preflightCheckCreateTab(ctx, req); err != nil {
		return gridv2.TabMutationResp{}, err
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}

	sourceTabID := sourceTabIDForCreateTab(doc, req.Placement)
	spawned, err := sv.spawnTerminal(ctx, doc, sourceTabID, req.Tab.Terminal)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}

	resp, err := sv.store.CreateTab(ctx, req, spawned)
	if err != nil {
		sv.closeTerminalBestEffort(spawned)
		return gridv2.TabMutationResp{}, err
	}
	if resp.IdempotentReplay {
		sv.closeTerminalBestEffort(spawned)
		return resp, nil
	}
	sv.labelTerminalBestEffort(ctx, spawned, resp.Workspace.HostID, resp.Tab.ID)
	return resp, nil
}

// SplitTab splits the Pane containing anchorTabID with a newly created Tab.
func (sv *Service) SplitTab(ctx context.Context, anchorTabID string, req gridv2.SplitTabReq) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidateTabID(anchorTabID); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if _, err := gridv2.ParseSplitDir(string(req.Dir)); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if req.Side != "" {
		if _, err := gridv2.ParseSplitSide(string(req.Side)); err != nil {
			return gridv2.TabMutationResp{}, err
		}
	}
	if err := gridv2.ValidateNewTabSpec(req.Tab); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.TabMutationResp{}, err
		}
	}

	if req.Tab.Kind != gridv2.TabTerminal {
		done := sv.trackInFlight(req.OpID)
		defer done()
		return sv.store.SplitTab(ctx, anchorTabID, req, TerminalBinding{})
	}

	digest, err := DigestOperation("tab.split", anchorTabID, req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.TabMutationResp{}, rerr
	} else if replayed {
		var resp gridv2.TabMutationResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.TabMutationResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	if err := sv.store.preflightCheckSplitTab(ctx, anchorTabID, req.ExpectedRev); err != nil {
		return gridv2.TabMutationResp{}, err
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}

	spawned, err := sv.spawnTerminal(ctx, doc, anchorTabID, req.Tab.Terminal)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}

	resp, err := sv.store.SplitTab(ctx, anchorTabID, req, spawned)
	if err != nil {
		sv.closeTerminalBestEffort(spawned)
		return gridv2.TabMutationResp{}, err
	}
	if resp.IdempotentReplay {
		sv.closeTerminalBestEffort(spawned)
		return resp, nil
	}
	sv.labelTerminalBestEffort(ctx, spawned, resp.Workspace.HostID, resp.Tab.ID)
	return resp, nil
}

// CloseTab explicitly closes tabID (never detaches):
//  1. Checks idempotency replay before active-work guard or CAS.
//  2. Enforces active-work confirmation for running terminal Tabs unless confirm_active_work=true.
//  3. Atomically invokes TabBindingCleaner, deletes the Tab (and empty Page), and retires IDs.
//  4. Terminates ONLY the closed Tab's terminal on host gmuxd (siblings & gmuxd survive).
func (sv *Service) CloseTab(ctx context.Context, tabID string, req gridv2.CloseTabReq) (gridv2.CloseTabResp, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.CloseTabResp{}, err
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.CloseTabResp{}, err
		}
	}

	digest, err := DigestOperation("tab.close", tabID, req)
	if err != nil {
		return gridv2.CloseTabResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.CloseTabResp{}, rerr
	} else if replayed {
		var resp gridv2.CloseTabResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.CloseTabResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	if !req.ConfirmActiveWork {
		rt, rerr := sv.ReconcileTab(ctx, tabID)
		if rerr != nil {
			// Let Store return canonical 404/retired or CAS error if needed;
			// only fail early on NotFound if we didn't want to mask CAS? Wait:
			// if Tab doesn't exist, check CAS vs 404 consistently via Store.
			if !isExpectedNotFound(rerr) {
				return gridv2.CloseTabResp{}, rerr
			}
		} else if rt.Kind == gridv2.TabTerminal && rt.Terminal != nil && rt.Terminal.ActiveWork {
			return gridv2.CloseTabResp{}, &ActiveWorkConfirmationError{TabID: tabID}
		}
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	resp, closedBinding, err := sv.store.CloseTab(ctx, tabID, req)
	if err != nil {
		return gridv2.CloseTabResp{}, err
	}
	if !resp.IdempotentReplay {
		if closedBinding.TerminalID != 0 {
			sv.closeTerminalBestEffort(closedBinding)
			RemoveAgentState(sv.agentStateDir, closedBinding.TerminalID)
		}
		if closedBinding.Kind == gridv2.TabTerminal {
			sv.fireTabCloseHook(ctx, tabID, resp.BindingCleanup)
		}
	}
	return resp, nil
}

// ClosePage explicitly closes pageID and all of its Tabs (never detaches):
//  1. Checks idempotency replay before active-work guard or CAS.
//  2. Enforces active-work confirmation if any terminal Tab on pageID has active work.
//  3. Atomically invokes TabBindingCleaner for every Tab, deletes the Page & Tabs, and retires all IDs.
//  4. Terminates ONLY the closed Page's terminals on host gmuxd (sibling Pages & gmuxd survive).
func (sv *Service) ClosePage(ctx context.Context, pageID string, req gridv2.ClosePageReq) (gridv2.ClosePageResp, error) {
	if err := gridv2.ValidatePageID(pageID); err != nil {
		return gridv2.ClosePageResp{}, err
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.ClosePageResp{}, err
		}
	}

	digest, err := DigestOperation("page.close", pageID, req)
	if err != nil {
		return gridv2.ClosePageResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.ClosePageResp{}, rerr
	} else if replayed {
		var resp gridv2.ClosePageResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.ClosePageResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	if !req.ConfirmActiveWork {
		rec, rerr := sv.ReconcileWorkspace(ctx)
		if rerr != nil {
			return gridv2.ClosePageResp{}, rerr
		}
		if rec.Workspace != nil {
			if pg, ok := rec.Workspace.Pages[pageID]; ok {
				for _, tid := range gridv2.AllTabIDs(pg.Layout) {
					if rt, tok := rec.Tabs[tid]; tok && rt.Kind == gridv2.TabTerminal && rt.Terminal != nil && rt.Terminal.ActiveWork {
						return gridv2.ClosePageResp{}, &ActiveWorkConfirmationError{TabID: tid}
					}
				}
			}
		}
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	resp, closedBindings, err := sv.store.ClosePage(ctx, pageID, req)
	if err != nil {
		return gridv2.ClosePageResp{}, err
	}
	if !resp.IdempotentReplay && len(closedBindings) > 0 {
		sv.closeTerminalsBestEffort(closedBindings)
		for _, b := range closedBindings {
			if b.TerminalID != 0 {
				RemoveAgentState(sv.agentStateDir, b.TerminalID)
			}
			if b.Kind == gridv2.TabTerminal {
				var perTabCleanup gridv2.TabBindingCleanupResult
				if b.BindingCleanup != nil {
					perTabCleanup = *b.BindingCleanup
				}
				sv.fireTabCloseHook(ctx, b.TabID, perTabCleanup)
			}
		}
	}
	return resp, nil
}

// RespawnTab explicitly respawns a lost or exited terminal Tab while keeping
// its tab_<12> ID, Page/Pane placement, and plan/operator associations.
func (sv *Service) RespawnTab(ctx context.Context, tabID string, req gridv2.RespawnTabReq) (gridv2.TabMutationResp, error) {
	if err := gridv2.ValidateTabID(tabID); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.TabMutationResp{}, err
		}
	}

	digest, err := DigestOperation("tab.respawn", tabID, req)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.TabMutationResp{}, rerr
	} else if replayed {
		var resp gridv2.TabMutationResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.TabMutationResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}
	if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
		return gridv2.TabMutationResp{}, err
	}
	tab, ok := doc.Tabs[tabID]
	if !ok {
		retired, _ := sv.store.IsIDRetired(ctx, gridv2.PublicIDTab, tabID)
		return gridv2.TabMutationResp{}, &NotFoundError{Kind: gridv2.PublicIDTab, ID: tabID, Retired: retired}
	}
	if tab.Kind != gridv2.TabTerminal {
		return gridv2.TabMutationResp{}, fmt.Errorf("%w: cannot respawn non-terminal tab %s (kind=%s)", ErrValidation, tabID, tab.Kind)
	}
	curBinding, _, err := sv.store.ReadTabTerminalBinding(ctx, tabID)
	if err != nil {
		return gridv2.TabMutationResp{}, err
	}

	if sv.mux == nil {
		return gridv2.TabMutationResp{}, &EngineUnavailableError{Err: errors.New("gmux manager not configured")}
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	preManifest := sv.readPreRespawnManifest()

	rpcCtx, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()
	client, err := sv.mux.EnsureRunning(rpcCtx)
	if err != nil {
		return gridv2.TabMutationResp{}, &EngineUnavailableError{Err: err}
	}
	defer func() { _ = client.Close() }()

	spawnSpec := cloneTerminalSpec(tab.Terminal)
	if spawnSpec == nil {
		spawnSpec = &gridv2.TerminalTabSpec{}
	}
	if spawnSpec.Spawn == nil {
		spawnSpec.Spawn = &gridv2.TerminalSpawnSpec{}
	}
	if req.Cols > 0 {
		spawnSpec.Spawn.Cols = req.Cols
	}
	if req.Rows > 0 {
		spawnSpec.Spawn.Rows = req.Rows
	}

	var (
		newBinding   TerminalBinding
		createdFresh bool
	)

	// Try RespawnTerminal when the existing terminal_id is known to gmuxd (exited/restorable).
	respawnedInPlace := false
	liveCwd := sv.describeTerminalCwd(rpcCtx, client, curBinding, false)
	manifestCwd := preManifest[curBinding.TerminalID].Cwd
	resolvedCwd, berr := resolveRespawnCwd(liveCwd, manifestCwd, spawnSpec.Spawn.Cwd, doc.DefaultCwd, sv.homeDirFn())
	if berr != nil {
		return gridv2.TabMutationResp{}, berr
	}
	var argv []string
	if len(spawnSpec.Spawn.Argv) > 0 {
		argv = append([]string(nil), spawnSpec.Spawn.Argv...)
	}
	envVars := buildSpawnEnvVars(spawnSpec.Spawn)

	if curBinding.TerminalID != 0 {
		if terms, lerr := client.ListTerminals(rpcCtx); lerr == nil {
			for _, tm := range terms {
				if tm.Ref.TerminalID != curBinding.TerminalID {
					continue
				}
				if tm.State.Kind == gmux.TerminalStateExited || tm.State.Kind == gmux.TerminalStateRestorable {
					RemoveAgentState(sv.agentStateDir, curBinding.TerminalID)
					info, rerr := client.RespawnTerminal(rpcCtx, gmux.TerminalRespawnMsg{
						Ref:  tm.Ref,
						Argv: argv,
						Cwd:  &resolvedCwd,
						Env:  envVars,
					})
					if rerr != nil {
						return gridv2.TabMutationResp{}, &EngineUnavailableError{Err: rerr}
					}
					newBinding = TerminalBinding{
						TabID:           tabID,
						TerminalID:      info.Ref.TerminalID,
						LastIncarnation: info.Ref.Incarnation,
					}
					respawnedInPlace = true
				}
				break
			}
		}
	}

	if !respawnedInPlace {
		cols, rows := resolveDims(spawnSpec.Spawn)
		info, cerr := client.CreateTerminal(rpcCtx, gmux.TerminalCreateMsg{
			Cols: cols,
			Rows: rows,
			Argv: argv,
			Cwd:  &resolvedCwd,
			Env:  envVars,
		})
		if cerr != nil {
			return gridv2.TabMutationResp{}, &EngineUnavailableError{Err: cerr}
		}
		newBinding = TerminalBinding{
			TabID:           tabID,
			TerminalID:      info.Ref.TerminalID,
			LastIncarnation: info.Ref.Incarnation,
		}
		createdFresh = true
	}

	resp, err := sv.store.CommitTabRespawn(ctx, tabID, req, newBinding)
	if err != nil {
		if createdFresh {
			sv.closeTerminalBestEffort(newBinding)
		}
		return gridv2.TabMutationResp{}, err
	}
	if resp.IdempotentReplay && createdFresh {
		sv.closeTerminalBestEffort(newBinding)
		return resp, nil
	}
	if !resp.IdempotentReplay {
		if curBinding.TerminalID != 0 && curBinding.TerminalID != newBinding.TerminalID {
			RemoveAgentState(sv.agentStateDir, curBinding.TerminalID)
		}
		sv.labelTerminalBestEffort(ctx, newBinding, resp.Workspace.HostID, resp.Tab.ID)
	}
	return resp, nil
}

// --- Terminal I/O Operations (addressed strictly by public tab_<12>) ---

// CaptureTerminalReq captures screen + optional scrollback text for a terminal Tab.
type CaptureTerminalReq struct {
	TabID    string `json:"tab_id,omitempty"`
	Target   string `json:"target,omitempty"`
	Lines    int    `json:"lines,omitempty"`
	Classify bool   `json:"classify,omitempty"`
}

// CaptureQuestions mirrors promptscan classification output.
type CaptureQuestions struct {
	Indicator   string  `json:"indicator"`
	Reason      *string `json:"reason"`
	Snippet     string  `json:"snippet,omitempty"`
	Input       string  `json:"input,omitempty"`
	Highlighted int     `json:"highlighted,omitempty"`
}

// CaptureTerminalResp is returned by POST /api/grid/terminals/capture (zero private IDs).
type CaptureTerminalResp struct {
	TabID        string                `json:"tab_id"`
	PageID       string                `json:"page_id"`
	CanonicalURL string                `json:"canonical_url,omitempty"`
	Lines        int                   `json:"lines"`
	Content      string                `json:"content"`
	Cwd          string                `json:"cwd,omitempty"`
	Agent        *gridv2.AgentStateSidecar `json:"agent,omitempty"`
	Questions    *CaptureQuestions     `json:"questions,omitempty"`
}

// SendTerminalReq delivers text, raw paste, or key tokens to a terminal Tab.
type SendTerminalReq struct {
	TabID   string   `json:"tab_id,omitempty"`
	Target  string   `json:"target,omitempty"`
	Text    string   `json:"text,omitempty"`
	Keys    []string `json:"keys,omitempty"`
	Raw     bool     `json:"raw,omitempty"`
	NoEnter bool     `json:"no_enter,omitempty"`
	Answer  bool     `json:"answer,omitempty"`
	Force   bool     `json:"force,omitempty"`
}

// SendTerminalResp is returned by POST /api/grid/terminals/send (zero private IDs).
type SendTerminalResp struct {
	Report       string `json:"report"`
	TabID        string `json:"tab_id"`
	PageID       string `json:"page_id"`
	CanonicalURL string `json:"canonical_url,omitempty"`
	Enter        bool   `json:"enter"`
}

// AwaitTerminalReq waits for a terminal Tab's agent state or file condition.
type AwaitTerminalReq struct {
	TabID       string `json:"tab_id,omitempty"`
	Target      string `json:"target,omitempty"`
	Until       string `json:"until,omitempty"`
	AfterActive bool   `json:"after_active,omitempty"`
	File        string `json:"file,omitempty"`
	Timeout     int    `json:"timeout,omitempty"`
}

// AwaitTerminalResp is returned by POST /api/grid/terminals/await (zero private IDs).
type AwaitTerminalResp struct {
	Report       string `json:"report"`
	TabID        string `json:"tab_id"`
	PageID       string `json:"page_id"`
	CanonicalURL string `json:"canonical_url,omitempty"`
	ElapsedMs    int64  `json:"elapsed_ms"`
}

// KillTerminalReq terminates the live PTY of a terminal Tab (without removing the Tab).
type KillTerminalReq struct {
	TabID             string `json:"tab_id,omitempty"`
	Target            string `json:"target,omitempty"`
	Force             bool   `json:"force,omitempty"`
	ConfirmActiveWork bool   `json:"confirm_active_work,omitempty"`
}

// KillTerminalResp is returned by POST /api/grid/terminals/kill (zero private IDs).
type KillTerminalResp struct {
	Report       string `json:"report"`
	TabID        string `json:"tab_id"`
	PageID       string `json:"page_id"`
	CanonicalURL string `json:"canonical_url,omitempty"`
}

func resolvePublicTerminalTabID(tabID, target string) (string, error) {
	tabID = strings.TrimSpace(tabID)
	target = strings.TrimSpace(target)
	if tabID == "" && target == "" {
		return "", fmt.Errorf("%w: tab_id is required", ErrValidation)
	}
	if tabID != "" && target != "" && tabID != target {
		return "", fmt.Errorf("%w: tab_id %q does not match target %q", ErrValidation, tabID, target)
	}
	id := tabID
	if id == "" {
		id = target
	}
	if err := gridv2.ValidateTabID(id); err != nil {
		return "", err
	}
	return id, nil
}

func (sv *Service) dialVerifiedTerminalTab(
	ctx context.Context,
	tabID string,
	opts gmux.DialOptions,
) (gridv2.Tab, TerminalBinding, *gmux.Client, gmux.TerminalInfo, error) {
	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, err
	}
	tab, ok := doc.Tabs[tabID]
	if !ok {
		retired, _ := sv.store.IsIDRetired(ctx, gridv2.PublicIDTab, tabID)
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &NotFoundError{
			Kind:    gridv2.PublicIDTab,
			ID:      tabID,
			Retired: retired,
		}
	}
	if tab.Kind != gridv2.TabTerminal {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, fmt.Errorf("%w: tab %s is %s, not terminal", ErrValidation, tabID, tab.Kind)
	}
	binding, _, err := sv.store.ReadTabTerminalBinding(ctx, tabID)
	if err != nil {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, err
	}
	if binding.TerminalID == 0 {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &StaleTargetError{
			TabID:  tabID,
			Reason: fmt.Sprintf("terminal tab %s has no active terminal binding", tabID),
		}
	}
	if sv.mux == nil {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &EngineUnavailableError{Err: errors.New("gmux manager unavailable")}
	}
	if !sv.mux.IsSocketPresent() {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &StaleTargetError{
			TabID:  tabID,
			Reason: fmt.Sprintf("terminal engine is not running for tab %s", tabID),
		}
	}
	if opts.Capabilities == 0 && !opts.AllowEmptyCapabilities {
		opts.Capabilities = gmux.CapAllV1
	}
	if opts.ClientName == "" {
		opts.ClientName = "gridpages-terminal"
	}
	sockPath, err := sv.mux.SocketPath()
	if err != nil {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &EngineUnavailableError{Err: err}
	}
	client, err := gmux.Dial(ctx, sockPath, opts)
	if err != nil {
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &StaleTargetError{
			TabID:  tabID,
			Reason: fmt.Sprintf("dial terminal engine for %s: %v", tabID, err),
		}
	}
	list, err := client.ListTerminals(ctx)
	if err != nil {
		_ = client.Close()
		return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &EngineUnavailableError{Err: err}
	}
	for _, info := range list {
		if info.Ref.TerminalID != binding.TerminalID {
			continue
		}
		if info.State.Kind != gmux.TerminalStateRunning {
			_ = client.Close()
			return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &StaleTargetError{
				TabID:  tabID,
				Reason: fmt.Sprintf("terminal tab %s is %s (not running)", tabID, info.State.Kind),
			}
		}
		if binding.LastIncarnation > 0 && info.Ref.Incarnation != binding.LastIncarnation {
			_ = client.Close()
			return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &StaleTargetError{TabID: tabID}
		}
		return tab, binding, client, info, nil
	}
	_ = client.Close()
	return gridv2.Tab{}, TerminalBinding{}, nil, gmux.TerminalInfo{}, &StaleTargetError{
		TabID:  tabID,
		Reason: fmt.Sprintf("terminal tab %s is no longer active", tabID),
	}
}

// CaptureTerminal captures text from a live terminal Tab addressed strictly by tab_<12>.
func (sv *Service) CaptureTerminal(ctx context.Context, req CaptureTerminalReq) (CaptureTerminalResp, error) {
	tabID, err := resolvePublicTerminalTabID(req.TabID, req.Target)
	if err != nil {
		return CaptureTerminalResp{}, err
	}
	linesLimit := req.Lines
	if linesLimit == 0 {
		linesLimit = 100
	}
	if linesLimit < 1 {
		return CaptureTerminalResp{}, fmt.Errorf("%w: lines must be >= 1", ErrValidation)
	}

	rpcCtx, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()

	snapCh := make(chan gmux.GridSnapshotMsg, 4)
	tab, binding, client, info, err := sv.dialVerifiedTerminalTab(rpcCtx, tabID, gmux.DialOptions{
		OnGridSnapshot: func(msg gmux.GridSnapshotMsg, _ []byte) {
			select {
			case snapCh <- msg:
			default:
			}
		},
	})
	if err != nil {
		return CaptureTerminalResp{}, err
	}
	defer func() { _ = client.Close() }()

	if _, err := client.Subscribe(rpcCtx, gmux.SubscribeMsg{
		TerminalID: info.Ref.TerminalID,
		Priority:   gmux.PriorityLow,
		Flags:      gmux.SubscribeRequestInitialSnapshot,
	}); err != nil {
		return CaptureTerminalResp{}, &EngineUnavailableError{Err: err}
	}

	var snap gmux.GridSnapshotMsg
	select {
	case snap = <-snapCh:
	case <-rpcCtx.Done():
		return CaptureTerminalResp{}, &EngineUnavailableError{Err: rpcCtx.Err()}
	}

	var lines []string
	if linesLimit > int(snap.Rows) && client.NegotiatedCapabilities().Contains(gmux.CapScrollback) {
		need := linesLimit - int(snap.Rows)
		if page, _, perr := client.GetScrollback(rpcCtx, info.Ref, gmux.ScrollbackAnchor{
			Kind:   gmux.ScrollbackAnchorOffsetFromBottom,
			Offset: 0,
		}, uint16(min(need, int(gmux.MaxScrollbackPageRows)))); perr == nil {
			for _, row := range page.Rows {
				lines = append(lines, strings.TrimRight(gridCellsToText(row.Cells), " "))
			}
		}
	}
	for _, row := range snap.RowsData {
		lines = append(lines, strings.TrimRight(gridCellsToText(row.Cells), " "))
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > linesLimit {
		lines = lines[len(lines)-linesLimit:]
	}
	content := strings.Join(lines, "\n")

	cwd := ""
	if client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata) {
		if det, derr := client.DescribeTerminal(rpcCtx, binding.TerminalID, nil); derr == nil {
			cwd = det.Cwd
		}
	}
	sc, _ := ReadAgentState(sv.agentStateDir, binding.TerminalID)

	var questions *CaptureQuestions
	if req.Classify {
		qRes := promptscan.Scan(content)
		var reason *string
		if qRes.Reason != "" {
			rStr := qRes.Reason
			reason = &rStr
		}
		questions = &CaptureQuestions{
			Indicator:   qRes.Indicator,
			Reason:      reason,
			Snippet:     qRes.Snippet,
			Input:       qRes.Input,
			Highlighted: qRes.Highlighted,
		}
	}

	return CaptureTerminalResp{
		TabID:        tab.ID,
		PageID:       tab.PageID,
		CanonicalURL: tab.CanonicalURL,
		Lines:        linesLimit,
		Content:      content,
		Cwd:          cwd,
		Agent:        sc,
		Questions:    questions,
	}, nil
}

// SendTerminal sends text, paste, or key input to a live terminal Tab addressed strictly by tab_<12>.
func (sv *Service) SendTerminal(ctx context.Context, req SendTerminalReq) (SendTerminalResp, error) {
	tabID, err := resolvePublicTerminalTabID(req.TabID, req.Target)
	if err != nil {
		return SendTerminalResp{}, err
	}
	hasKeys := len(req.Keys) > 0
	hasText := req.Text != ""
	if req.Raw && hasKeys {
		return SendTerminalResp{}, fmt.Errorf("%w: raw cannot be combined with keys", ErrValidation)
	}
	if req.NoEnter && hasKeys {
		return SendTerminalResp{}, fmt.Errorf("%w: no_enter cannot be combined with keys", ErrValidation)
	}
	if hasKeys == hasText {
		return SendTerminalResp{}, fmt.Errorf("%w: provide exactly one of non-empty text or keys", ErrValidation)
	}

	type parsedKey struct {
		kc   gmux.KeyCode
		mods gmux.Modifiers
	}
	parsedKeys := make([]parsedKey, 0, len(req.Keys))
	for _, k := range req.Keys {
		kc, mods, kerr := parseKeyToken(k)
		if kerr != nil {
			return SendTerminalResp{}, fmt.Errorf("%w: %v", ErrValidation, kerr)
		}
		parsedKeys = append(parsedKeys, parsedKey{kc: kc, mods: mods})
	}

	rpcCtx, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()

	tab, binding, client, info, err := sv.dialVerifiedTerminalTab(rpcCtx, tabID, gmux.DialOptions{})
	if err != nil {
		return SendTerminalResp{}, err
	}
	defer func() { _ = client.Close() }()

	if !req.Force {
		if sc, _ := ReadAgentState(sv.agentStateDir, binding.TerminalID); sc != nil {
			if sc.State == "active" || (sc.State == "waiting" && !req.Answer) {
				return SendTerminalResp{}, &ActiveWorkConfirmationError{TabID: tabID}
			}
		}
	}

	var (
		report string
		enter  bool
	)
	switch {
	case hasKeys:
		for _, pk := range parsedKeys {
			if err := client.InputKey(rpcCtx, info.Ref, pk.kc, pk.mods, gmux.KeyPress); err != nil {
				return SendTerminalResp{}, &EngineUnavailableError{Err: err}
			}
		}
		report = "sent"
	case req.Raw:
		if err := client.InputPaste(rpcCtx, info.Ref, []byte(req.Text)); err != nil {
			return SendTerminalResp{}, &EngineUnavailableError{Err: err}
		}
		report = "pasted"
	default:
		if err := client.InputText(rpcCtx, info.Ref, req.Text); err != nil {
			return SendTerminalResp{}, &EngineUnavailableError{Err: err}
		}
		if req.NoEnter {
			report = "staged"
		} else {
			if err := client.InputKey(rpcCtx, info.Ref, gmux.KeyCode{Kind: gmux.KeyEnter}, gmux.ModifierNone, gmux.KeyPress); err != nil {
				return SendTerminalResp{}, &EngineUnavailableError{Err: err}
			}
			report = "delivered"
			enter = true
		}
	}

	return SendTerminalResp{
		Report:       report,
		TabID:        tab.ID,
		PageID:       tab.PageID,
		CanonicalURL: tab.CanonicalURL,
		Enter:        enter,
	}, nil
}

// AwaitTerminal polls a live terminal Tab for an agent state or file signal.
func (sv *Service) AwaitTerminal(ctx context.Context, req AwaitTerminalReq) (AwaitTerminalResp, error) {
	tabID, err := resolvePublicTerminalTabID(req.TabID, req.Target)
	if err != nil {
		return AwaitTerminalResp{}, err
	}
	until, err := parseUntilStates(req.Until)
	if err != nil {
		return AwaitTerminalResp{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if req.Timeout < 0 {
		return AwaitTerminalResp{}, fmt.Errorf("%w: timeout must be >= 0", ErrValidation)
	}
	timeoutSec := req.Timeout
	if timeoutSec > awaitMaxTimeoutSec {
		timeoutSec = awaitMaxTimeoutSec
	}

	start := sv.now()
	var deadline time.Time
	if timeoutSec > 0 {
		deadline = start.Add(time.Duration(timeoutSec) * time.Second)
	}
	sawActive := !req.AfterActive

	for {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		tab, binding, client, _, derr := sv.dialVerifiedTerminalTab(pctx, tabID, gmux.DialOptions{})
		cancel()
		if derr != nil {
			return AwaitTerminalResp{}, derr
		}
		_ = client.Close()

		if req.File != "" {
			if _, ferr := os.Stat(req.File); ferr == nil {
				return AwaitTerminalResp{
					Report:       "file",
					TabID:        tab.ID,
					PageID:       tab.PageID,
					CanonicalURL: tab.CanonicalURL,
					ElapsedMs:    sv.now().Sub(start).Milliseconds(),
				}, nil
			}
		}

		sc, _ := ReadAgentState(sv.agentStateDir, binding.TerminalID)
		state := ""
		if sc != nil {
			state = sc.State
		}
		if state == "active" {
			sawActive = true
		}
		if sawActive && state != "" && slices.Contains(until, state) {
			return AwaitTerminalResp{
				Report:       state,
				TabID:        tab.ID,
				PageID:       tab.PageID,
				CanonicalURL: tab.CanonicalURL,
				ElapsedMs:    sv.now().Sub(start).Milliseconds(),
			}, nil
		}
		if !deadline.IsZero() && !sv.now().Before(deadline) {
			return AwaitTerminalResp{
				Report:       "running",
				TabID:        tab.ID,
				PageID:       tab.PageID,
				CanonicalURL: tab.CanonicalURL,
				ElapsedMs:    sv.now().Sub(start).Milliseconds(),
			}, nil
		}

		select {
		case <-ctx.Done():
			return AwaitTerminalResp{}, ctx.Err()
		case <-time.After(awaitPollInterval):
		}
	}
}

// KillTerminal terminates only the live PTY for tabID while leaving sibling
// terminals, the host gmuxd, and the durable Tab record intact (use CloseTab
// to close and retire the Tab).
func (sv *Service) KillTerminal(ctx context.Context, req KillTerminalReq) (KillTerminalResp, error) {
	tabID, err := resolvePublicTerminalTabID(req.TabID, req.Target)
	if err != nil {
		return KillTerminalResp{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()

	tab, binding, client, info, err := sv.dialVerifiedTerminalTab(rpcCtx, tabID, gmux.DialOptions{})
	if err != nil {
		return KillTerminalResp{}, err
	}
	defer func() { _ = client.Close() }()

	if !req.Force && !req.ConfirmActiveWork {
		if sc, _ := ReadAgentState(sv.agentStateDir, binding.TerminalID); sc != nil {
			if sc.State == "active" || sc.State == "waiting" {
				return KillTerminalResp{}, &ActiveWorkConfirmationError{TabID: tabID}
			}
		}
	}

	if err := client.CloseTerminal(rpcCtx, info.Ref, true); err != nil {
		return KillTerminalResp{}, &EngineUnavailableError{Err: err}
	}
	RemoveAgentState(sv.agentStateDir, binding.TerminalID)

	return KillTerminalResp{
		Report:       "killed",
		TabID:        tab.ID,
		PageID:       tab.PageID,
		CanonicalURL: tab.CanonicalURL,
	}, nil
}

// --- Internal gmuxd helpers ---

func (sv *Service) homeDirFn() func() (string, error) {
	if sv != nil && sv.userHomeDir != nil {
		return sv.userHomeDir
	}
	return os.UserHomeDir
}

func sourceTabIDForCreateTab(doc gridv2.WorkspaceDoc, placement gridv2.TabPlacement) string {
	//exhaustive:enforce
	switch placement.Mode {
	case gridv2.PlacementSolo:
		return ""
	case gridv2.PlacementTabPane:
		return placement.AnchorTabID
	case gridv2.PlacementFocused:
		pageID := placement.PageID
		if pageID == "" {
			pageID = doc.SelectedPageID
		}
		pg, ok := doc.Pages[pageID]
		if !ok {
			return ""
		}
		pane := gridv2.FindPaneByID(pg.Layout, pg.FocusedPaneID)
		if pane == nil {
			pane = gridv2.TopLeftPane(pg.Layout)
		}
		if pane != nil && pane.ActiveTabID != "" {
			return pane.ActiveTabID
		}
		return pg.FocusedTabID
	case gridv2.PlacementTopLeft:
		pg, ok := doc.Pages[placement.PageID]
		if !ok {
			return ""
		}
		if pane := gridv2.TopLeftPane(pg.Layout); pane != nil {
			return pane.ActiveTabID
		}
		return ""
	}
	return ""
}

func (sv *Service) describeTerminalCwd(
	ctx context.Context,
	client *gmux.Client,
	binding TerminalBinding,
	requireRunning bool,
) string {
	if client == nil || binding.TerminalID == 0 {
		return ""
	}
	if !client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata) {
		return ""
	}
	det, err := client.DescribeTerminal(ctx, binding.TerminalID, nil)
	if err != nil {
		return ""
	}
	if binding.LastIncarnation > 0 && det.Info.Ref.Incarnation != binding.LastIncarnation {
		return ""
	}
	if requireRunning && det.Info.State.Kind != gmux.TerminalStateRunning {
		return ""
	}
	return strings.TrimSpace(det.Cwd)
}

func (sv *Service) spawnTerminal(
	ctx context.Context,
	doc gridv2.WorkspaceDoc,
	sourceTabID string,
	spec *gridv2.TerminalTabSpec,
) (TerminalBinding, error) {
	if sv.mux == nil {
		return TerminalBinding{}, &EngineUnavailableError{Err: errors.New("gmux manager not configured")}
	}

	var sp *gridv2.TerminalSpawnSpec
	if spec != nil {
		sp = spec.Spawn
	}

	homeFn := sv.homeDirFn()
	var requestedCwd string
	if sp != nil {
		requestedCwd = sp.Cwd
	}
	_, explicitValid := resolveValidDir(requestedCwd, homeFn)

	var sourceBinding TerminalBinding
	canQuerySource := false
	if !explicitValid && sourceTabID != "" {
		if tab, ok := doc.Tabs[sourceTabID]; ok && tab.Kind == gridv2.TabTerminal {
			if b, kind, err := sv.store.ReadTabTerminalBinding(ctx, sourceTabID); err == nil && kind == gridv2.TabTerminal && b.TerminalID != 0 {
				sourceBinding = b
				canQuerySource = sv.mux.IsSocketPresent()
			}
		}
	}

	// Fail closed before lazily starting gmuxd if no valid working directory exists.
	if !explicitValid && !canQuerySource {
		if _, err := resolveSpawnCwd(requestedCwd, "", doc.DefaultCwd, homeFn); err != nil {
			return TerminalBinding{}, err
		}
	}

	rpcCtx, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()
	client, err := sv.mux.EnsureRunning(rpcCtx)
	if err != nil {
		return TerminalBinding{}, &EngineUnavailableError{Err: err}
	}
	defer func() { _ = client.Close() }()

	sourceCwd := ""
	if canQuerySource {
		sourceCwd = sv.describeTerminalCwd(rpcCtx, client, sourceBinding, true)
	}

	cols, rows := resolveDims(sp)
	argv, cwdPtr, envVars, err := buildSpawnParams(sp, sourceCwd, doc.DefaultCwd, homeFn)
	if err != nil {
		return TerminalBinding{}, err
	}

	info, err := client.CreateTerminal(rpcCtx, gmux.TerminalCreateMsg{
		Cols: cols,
		Rows: rows,
		Argv: argv,
		Cwd:  cwdPtr,
		Env:  envVars,
	})
	if err != nil {
		return TerminalBinding{}, &EngineUnavailableError{Err: err}
	}
	return TerminalBinding{
		TerminalID:      info.Ref.TerminalID,
		LastIncarnation: info.Ref.Incarnation,
	}, nil
}

func (sv *Service) labelTerminalBestEffort(ctx context.Context, b TerminalBinding, hostID, tabID string) {
	if sv.mux == nil || b.TerminalID == 0 || !sv.mux.IsSocketPresent() {
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	client, err := sv.mux.DialExisting(rpcCtx)
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	if !client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata) {
		return
	}
	inc := b.LastIncarnation
	_ = client.SetLabels(rpcCtx, gmux.TerminalSetLabelsMsg{
		TerminalID:  b.TerminalID,
		Incarnation: &inc,
		Set: map[string]string{
			"host": hostID,
			"tab":  tabID,
		},
	})
}

func (sv *Service) closeTerminalBestEffort(b TerminalBinding) {
	if b.TerminalID == 0 {
		return
	}
	sv.closeTerminalsBestEffort([]TerminalBinding{b})
}

func (sv *Service) closeTerminalsBestEffort(bindings []TerminalBinding) {
	if sv.mux == nil || len(bindings) == 0 || !sv.mux.IsSocketPresent() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := sv.mux.DialExisting(ctx)
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()

	// Query current incarnations so CloseTerminal succeeds even if incarnation advanced.
	liveRefs := make(map[uint64]gmux.TerminalRef)
	if list, lerr := client.ListTerminals(ctx); lerr == nil {
		for _, tm := range list {
			liveRefs[tm.Ref.TerminalID] = tm.Ref
		}
	}
	for _, b := range bindings {
		if b.TerminalID == 0 {
			continue
		}
		ref := gmux.TerminalRef{TerminalID: b.TerminalID, Incarnation: b.LastIncarnation}
		if live, ok := liveRefs[b.TerminalID]; ok {
			ref = live
		}
		_ = client.CloseTerminal(ctx, ref, true)
	}
}

func resolveDims(sp *gridv2.TerminalSpawnSpec) (uint16, uint16) {
	cols := defaultTermCols
	rows := defaultTermRows
	if sp != nil {
		if sp.Cols > 0 {
			cols = sp.Cols
		}
		if sp.Rows > 0 {
			rows = sp.Rows
		}
	}
	return cols, rows
}

func buildSpawnParams(
	sp *gridv2.TerminalSpawnSpec,
	sourceCwd string,
	defaultCwd string,
	homeFn func() (string, error),
) ([]string, *string, []gmux.EnvVar, error) {
	var argv []string
	var requestedCwd string
	var envVars []gmux.EnvVar

	if sp != nil {
		if len(sp.Argv) > 0 {
			argv = append([]string(nil), sp.Argv...)
		}
		requestedCwd = sp.Cwd
		if len(sp.Env) > 0 {
			keys := make([]string, 0, len(sp.Env))
			for k := range sp.Env {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			envVars = make([]gmux.EnvVar, 0, len(keys))
			for _, k := range keys {
				envVars = append(envVars, gmux.EnvVar{Key: k, Val: sp.Env[k]})
			}
		}
	}

	cwd, err := resolveSpawnCwd(requestedCwd, sourceCwd, defaultCwd, homeFn)
	if err != nil {
		return nil, nil, nil, err
	}
	return argv, &cwd, envVars, nil
}

func resolveSpawnCwd(
	requestedCwd string,
	sourceCwd string,
	defaultCwd string,
	homeFn func() (string, error),
) (string, error) {
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	if dir, ok := resolveValidDir(requestedCwd, homeFn); ok {
		return dir, nil
	}
	if dir, ok := resolveValidDir(sourceCwd, homeFn); ok {
		return dir, nil
	}
	if dir, ok := resolveValidDir(defaultCwd, homeFn); ok {
		return dir, nil
	}
	if home, err := homeFn(); err == nil {
		if dir, ok := resolveValidDir(home, homeFn); ok {
			return dir, nil
		}
	}
	return "", fmt.Errorf("%w: no valid working directory available for terminal spawn", ErrValidation)
}

func resolveValidDir(raw string, homeFn func() (string, error)) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	expanded, ok := expandCwdWithHome(trimmed, homeFn)
	if !ok || expanded == "" {
		return "", false
	}
	cleaned := filepath.Clean(expanded)
	if !filepath.IsAbs(cleaned) {
		return "", false
	}
	info, err := os.Stat(cleaned)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return cleaned, true
}

func expandCwdWithHome(raw string, homeFn func() (string, error)) (string, bool) {
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if homeFn == nil {
			homeFn = os.UserHomeDir
		}
		home, err := homeFn()
		if err != nil {
			return "", false
		}
		home = strings.TrimSpace(home)
		if home == "" {
			return "", false
		}
		if raw == "~" {
			return home, true
		}
		return filepath.Join(home, raw[2:]), true
	}
	return raw, true
}

func gridCellsToText(cells []gmux.Cell) string {
	var sb strings.Builder
	for _, c := range cells {
		//exhaustive:enforce
		switch c.Content.Kind {
		case gmux.CellContentEmpty:
			sb.WriteByte(' ')
		case gmux.CellContentASCII, gmux.CellContentRune:
			sb.WriteRune(c.Content.Char)
		case gmux.CellContentGrapheme:
			sb.WriteString(c.Content.Grapheme)
		}
	}
	return sb.String()
}

func parseKeyToken(raw string) (gmux.KeyCode, gmux.Modifiers, error) {
	mods := gmux.ModifierNone
	cur := raw
	for {
		switch {
		case strings.HasPrefix(cur, "C-"):
			mods |= gmux.ModifierCtrl
			cur = strings.TrimPrefix(cur, "C-")
		case strings.HasPrefix(cur, "M-"):
			mods |= gmux.ModifierAlt
			cur = strings.TrimPrefix(cur, "M-")
		case strings.HasPrefix(cur, "S-"):
			mods |= gmux.ModifierShift
			cur = strings.TrimPrefix(cur, "S-")
		default:
			kc, err := gmux.ParseKeyCode(cur)
			return kc, mods, err
		}
	}
}

func parseUntilStates(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{"idle", "waiting"}, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		switch s {
		case "idle", "waiting", "active":
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		default:
			return nil, fmt.Errorf("invalid until state %q (want idle, waiting, or active)", s)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("until must name at least one state")
	}
	return out, nil
}
