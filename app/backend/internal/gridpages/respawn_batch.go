package gridpages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"grid/internal/gmux"
	"grid/internal/gridv2"
)

const (
	batchRespawnMinTimeout = 30 * time.Second
	batchRespawnPerTab     = 5 * time.Second
	batchRespawnMaxTimeout = 120 * time.Second
)

// RespawnTabsBatch explicitly respawns a batch of lost or exited terminal Tabs
// in a single CAS-guarded, idempotent operation while preserving each Tab's
// tab_<12> ID, Page/Pane placement, cwd, and Operator binding.
//
// Per-tab errors or skips never abort sibling tabs in the batch. When
// req.ResumeAgents is true and a tab carries a verified resumable agent
// session (validated via gig facts), the agent is reopened idle at its
// composer via `gig start session --resume <ref> --` without ever auto-sending
// a prompt or replaying arbitrary commands (Constitution §II & §III).
func (sv *Service) RespawnTabsBatch(ctx context.Context, req gridv2.RespawnTabsBatchReq) (gridv2.RespawnTabsBatchResp, error) {
	if len(req.TabIDs) == 0 {
		return gridv2.RespawnTabsBatchResp{}, fmt.Errorf("%w: tab_ids must contain at least one tab_id", ErrValidation)
	}
	for _, tabID := range req.TabIDs {
		if err := gridv2.ValidateTabID(tabID); err != nil {
			return gridv2.RespawnTabsBatchResp{}, err
		}
	}
	if req.OpID != "" {
		if err := gridv2.ValidateOpID(req.OpID); err != nil {
			return gridv2.RespawnTabsBatchResp{}, err
		}
	}

	digest, err := DigestOperation("tab.respawn_batch", "", req)
	if err != nil {
		return gridv2.RespawnTabsBatchResp{}, err
	}
	if raw, replayed, rerr := sv.store.CheckOpReplay(ctx, OpSpec{OpID: req.OpID, Digest: digest}); rerr != nil {
		return gridv2.RespawnTabsBatchResp{}, rerr
	} else if replayed {
		var resp gridv2.RespawnTabsBatchResp
		if uerr := json.Unmarshal(raw, &resp); uerr != nil {
			return gridv2.RespawnTabsBatchResp{}, &CorruptError{Path: sv.store.DBPath(), Err: uerr}
		}
		resp.IdempotentReplay = true
		return resp, nil
	}

	doc, err := sv.store.ReadWorkspace(ctx)
	if err != nil {
		return gridv2.RespawnTabsBatchResp{}, err
	}
	if err := checkCAS(req.ExpectedRev, doc.Rev); err != nil {
		return gridv2.RespawnTabsBatchResp{}, err
	}

	allBindings, err := sv.store.ReadAllTerminalBindings(ctx)
	if err != nil {
		return gridv2.RespawnTabsBatchResp{}, err
	}

	done := sv.trackInFlight(req.OpID)
	defer done()

	preManifest := sv.readPreRespawnManifest()
	agentStates := ReadAllAgentStates(sv.agentStateDir)

	type batchCandidate struct {
		resultIdx int
		tabID     string
		tab       gridv2.Tab
		binding   TerminalBinding
	}

	results := make([]gridv2.RespawnTabBatchResult, len(req.TabIDs))
	candidates := make([]batchCandidate, 0, len(req.TabIDs))
	seen := make(map[string]bool, len(req.TabIDs))

	for i, tabID := range req.TabIDs {
		if seen[tabID] {
			results[i] = gridv2.RespawnTabBatchResult{
				TabID:  tabID,
				Status: gridv2.BatchRespawnSkipped,
				Reason: "duplicate tab_id in batch",
			}
			continue
		}
		seen[tabID] = true

		tab, ok := doc.Tabs[tabID]
		if !ok {
			retired, _ := sv.store.IsIDRetired(ctx, gridv2.PublicIDTab, tabID)
			msg := fmt.Sprintf("tab %s not found", tabID)
			if retired {
				msg = fmt.Sprintf("tab %s was closed and retired", tabID)
			}
			results[i] = gridv2.RespawnTabBatchResult{
				TabID:  tabID,
				Status: gridv2.BatchRespawnError,
				Error:  msg,
			}
			continue
		}
		if tab.Kind != gridv2.TabTerminal {
			results[i] = gridv2.RespawnTabBatchResult{
				TabID:  tabID,
				Status: gridv2.BatchRespawnSkipped,
				Reason: fmt.Sprintf("non-terminal tab (kind=%s)", tab.Kind),
			}
			continue
		}
		candidates = append(candidates, batchCandidate{
			resultIdx: i,
			tabID:     tabID,
			tab:       tab,
			binding:   allBindings[tabID],
		})
	}

	respawnedBindings := make(map[string]TerminalBinding)
	var (
		createdFresh []TerminalBinding
		oldSidecars  []uint64
	)

	if len(candidates) > 0 {
		if sv.mux == nil {
			return gridv2.RespawnTabsBatchResp{}, &EngineUnavailableError{Err: errors.New("gmux manager not configured")}
		}

		timeout := max(batchRespawnMinTimeout, time.Duration(len(candidates))*batchRespawnPerTab)
		if timeout > batchRespawnMaxTimeout {
			timeout = batchRespawnMaxTimeout
		}
		rpcCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var (
			client    *gmux.Client
			termsByID = make(map[uint64]gmux.TerminalInfo)
		)
		defer func() {
			if client != nil {
				_ = client.Close()
			}
		}()

		// First probe any already-running gmuxd without spawning one, so a
		// batch targeting only already-live terminals never mutates engine state.
		if sv.mux.IsSocketPresent() {
			if c, derr := sv.mux.DialExisting(rpcCtx); derr == nil {
				if terms, lerr := c.ListTerminals(rpcCtx); lerr == nil {
					client = c
					for _, tm := range terms {
						termsByID[tm.Ref.TerminalID] = tm
					}
				} else {
					_ = c.Close()
				}
			}
		}

		pending := make([]batchCandidate, 0, len(candidates))
		for _, cand := range candidates {
			if cand.binding.TerminalID != 0 {
				if tm, ok := termsByID[cand.binding.TerminalID]; ok && tm.State.Kind == gmux.TerminalStateRunning {
					results[cand.resultIdx] = gridv2.RespawnTabBatchResult{
						TabID:  cand.tabID,
						Status: gridv2.BatchRespawnSkipped,
						Reason: "terminal is already live",
					}
					continue
				}
			}
			pending = append(pending, cand)
		}

		if len(pending) > 0 {
			if client == nil {
				c, err := sv.mux.EnsureRunning(rpcCtx)
				if err != nil {
					return gridv2.RespawnTabsBatchResp{}, &EngineUnavailableError{Err: err}
				}
				client = c
				if terms, lerr := client.ListTerminals(rpcCtx); lerr == nil {
					for _, tm := range terms {
						termsByID[tm.Ref.TerminalID] = tm
					}
				}
			}

			gigAvailable := false
			if req.ResumeAgents {
				if _, lerr := sv.lookPathFn()("gig"); lerr == nil {
					gigAvailable = true
				}
			}

			for _, cand := range pending {
				if cand.binding.TerminalID != 0 {
					if tm, ok := termsByID[cand.binding.TerminalID]; ok && tm.State.Kind == gmux.TerminalStateRunning {
						results[cand.resultIdx] = gridv2.RespawnTabBatchResult{
							TabID:  cand.tabID,
							Status: gridv2.BatchRespawnSkipped,
							Reason: "terminal is already live",
						}
						continue
					}
				}

				spawnSpec := cloneTerminalSpec(cand.tab.Terminal)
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

				liveCwd := sv.describeTerminalCwd(rpcCtx, client, cand.binding, false)
				manifestCwd := preManifest[cand.binding.TerminalID].Cwd
				cwd, cerr := resolveRespawnCwd(liveCwd, manifestCwd, spawnSpec.Spawn.Cwd, doc.DefaultCwd, sv.homeDirFn())
				if cerr != nil {
					results[cand.resultIdx] = gridv2.RespawnTabBatchResult{
						TabID:  cand.tabID,
						Status: gridv2.BatchRespawnError,
						Error:  cerr.Error(),
					}
					continue
				}

				var (
					argv          []string
					resumedAgent  *gridv2.ResumableAgent
					resumeSkipped string
				)
				if req.ResumeAgents {
					if sc, hasAgent := agentStates[cand.binding.TerminalID]; hasAgent {
						ra, skipReason := sv.resolveResumableAgent(&sc)
						switch {
						case ra != nil && !gigAvailable:
							resumeSkipped = "gig not found on PATH"
							argv = safeRespawnShellArgv(spawnSpec.Spawn)
						case ra != nil:
							rArgv, aerr := buildAgentResumeArgv(ra)
							if aerr != nil {
								resumeSkipped = aerr.Error()
								argv = safeRespawnShellArgv(spawnSpec.Spawn)
							} else {
								argv = rArgv
								resumedAgent = ra
							}
						case skipReason != "":
							resumeSkipped = skipReason
							argv = safeRespawnShellArgv(spawnSpec.Spawn)
						default:
							argv = safeRespawnShellArgv(spawnSpec.Spawn)
						}
					} else {
						argv = safeRespawnShellArgv(spawnSpec.Spawn)
					}
				} else {
					argv = safeRespawnShellArgv(spawnSpec.Spawn)
				}

				envVars := buildSpawnEnvVars(spawnSpec.Spawn)
				var (
					newBinding TerminalBinding
					inPlace    bool
					spawnErr   error
				)

				if cand.binding.TerminalID != 0 {
					if tm, ok := termsByID[cand.binding.TerminalID]; ok &&
						(tm.State.Kind == gmux.TerminalStateExited || tm.State.Kind == gmux.TerminalStateRestorable) {
						RemoveAgentState(sv.agentStateDir, cand.binding.TerminalID)
						info, rerr := client.RespawnTerminal(rpcCtx, gmux.TerminalRespawnMsg{
							Ref:  tm.Ref,
							Argv: argv,
							Cwd:  &cwd,
							Env:  envVars,
						})
						if rerr != nil {
							spawnErr = rerr
						} else {
							newBinding = TerminalBinding{
								TabID:           cand.tabID,
								TerminalID:      info.Ref.TerminalID,
								LastIncarnation: info.Ref.Incarnation,
							}
							inPlace = true
						}
					}
				}

				if !inPlace && spawnErr == nil {
					cols, rows := resolveDims(spawnSpec.Spawn)
					info, cerr := client.CreateTerminal(rpcCtx, gmux.TerminalCreateMsg{
						Cols: cols,
						Rows: rows,
						Argv: argv,
						Cwd:  &cwd,
						Env:  envVars,
					})
					if cerr != nil {
						spawnErr = cerr
					} else {
						newBinding = TerminalBinding{
							TabID:           cand.tabID,
							TerminalID:      info.Ref.TerminalID,
							LastIncarnation: info.Ref.Incarnation,
						}
						createdFresh = append(createdFresh, newBinding)
					}
				}

				if spawnErr != nil {
					results[cand.resultIdx] = gridv2.RespawnTabBatchResult{
						TabID:  cand.tabID,
						Status: gridv2.BatchRespawnError,
						Error:  spawnErr.Error(),
					}
					continue
				}

				respawnedBindings[cand.tabID] = newBinding
				if cand.binding.TerminalID != 0 && cand.binding.TerminalID != newBinding.TerminalID {
					oldSidecars = append(oldSidecars, cand.binding.TerminalID)
				}
				results[cand.resultIdx] = gridv2.RespawnTabBatchResult{
					TabID:         cand.tabID,
					Status:        gridv2.BatchRespawnRespawned,
					Cwd:           cwd,
					ResumedAgent:  resumedAgent,
					ResumeSkipped: resumeSkipped,
				}
			}
		}
	}

	resp, err := sv.store.CommitTabRespawnBatch(ctx, req, respawnedBindings, results)
	if err != nil {
		if len(createdFresh) > 0 {
			sv.closeTerminalsBestEffort(createdFresh)
		}
		return gridv2.RespawnTabsBatchResp{}, err
	}
	if resp.IdempotentReplay {
		if len(createdFresh) > 0 {
			sv.closeTerminalsBestEffort(createdFresh)
		}
		return resp, nil
	}

	for _, oldTID := range oldSidecars {
		RemoveAgentState(sv.agentStateDir, oldTID)
	}
	if len(respawnedBindings) > 0 {
		sv.labelTerminalsBestEffort(ctx, resp.Workspace.HostID, respawnedBindings)
	}
	return resp, nil
}

func (sv *Service) readPreRespawnManifest() map[uint64]gmuxManifestEntry {
	if sv == nil || sv.mux == nil {
		return nil
	}
	stateDir, err := sv.mux.StateDir()
	if err != nil || stateDir == "" {
		return nil
	}
	return readManifestFallback(filepath.Join(stateDir, "manifest.json"))
}

func (sv *Service) labelTerminalsBestEffort(ctx context.Context, hostID string, bindings map[string]TerminalBinding) {
	if sv.mux == nil || len(bindings) == 0 || !sv.mux.IsSocketPresent() {
		return
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client, err := sv.mux.DialExisting(rpcCtx)
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	if !client.NegotiatedCapabilities().Contains(gmux.CapTerminalMetadata) {
		return
	}
	for tabID, b := range bindings {
		if b.TerminalID == 0 {
			continue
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
}

func resolveRespawnCwd(
	liveCwd string,
	manifestCwd string,
	spawnCwd string,
	defaultCwd string,
	homeFn func() (string, error),
) (string, error) {
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	for _, candidate := range []string{liveCwd, manifestCwd, spawnCwd, defaultCwd} {
		if dir, ok := resolveValidDir(candidate, homeFn); ok {
			return dir, nil
		}
	}
	if home, err := homeFn(); err == nil {
		if dir, ok := resolveValidDir(home, homeFn); ok {
			return dir, nil
		}
	}
	return "", fmt.Errorf("%w: no valid working directory available for terminal respawn", ErrValidation)
}

func buildSpawnEnvVars(sp *gridv2.TerminalSpawnSpec) []gmux.EnvVar {
	if sp == nil || len(sp.Env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(sp.Env))
	for k := range sp.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	envVars := make([]gmux.EnvVar, 0, len(keys))
	for _, k := range keys {
		envVars = append(envVars, gmux.EnvVar{Key: k, Val: sp.Env[k]})
	}
	return envVars
}
