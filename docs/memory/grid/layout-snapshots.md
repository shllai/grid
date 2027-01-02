---
type: memory
description: "Grid Pages bulk post-reboot terminal Restore (gmuxd loss), agent resume metadata, and legacy tmux layout snapshots / boot recovery cohorts."
---
# Layout snapshots

**Domain**: grid

## Grid Pages bulk post-reboot / engine-loss Restore (`gmuxd`)

A Grid terminal that survives a `gridd` service restart reconnects automatically to its existing [gmux engine](/grid/terminal-lifetime.md). When `gmuxd` dies (crash, `SIGKILL`, or host reboot), `app/backend/internal/gridpages/reconcile.go` detects missing PTYs without mutating durable layouts and surfaces `lost_terminal_count` on `ReconciledWorkspace` along with per-tab `restorable`, `last_cwd`, and optional `resumable_agent` (`app/backend/internal/gridpages/resume.go`, via gig-provided resume metadata).

- **Bulk respawn API & CLI**: `POST /api/grid/tabs/respawn-batch` (`app/backend/internal/gridpages/respawn_batch.go`, `grid tab restore [tab_id...] [--all] [--resume] [--json]`) lazily restarts `gmuxd` and respawns each requested lost/exited terminal Tab in place — preserving `tab_<12>` IDs, Page split layouts, `cwd`s, and `host_operator_tab_id` / `plan_bindings.operator_tab_id` Operator bindings. Per-tab outcomes (`respawned`, `skipped`, `error`) report partial failures inline without rolling back successful respawns; `resume_agents: true` uses explicit gig resume commands and never replays arbitrary shell commands.
- **UI workflow**: Whenever `lost_terminal_count > 0`, `GridV2Sidebar` displays a per-host **Restore N** pill (and `Cmd+K` exposes **Restore Lost Terminals (N)**) that opens the ephemeral `<host> · Host` client-local tab (`HostOverviewTab`) directly to the **Post-Reboot Restore** card (grouped by Page with checkboxes, `cwd`, `Resume <agent>` / `Fresh shell` badge, agent-resume toggle, `Respawn Selected`, inline partial-failure errors, and `Dismiss`).

## tmux layout snapshots and boot cohorts

The snapshot subsystem in `app/backend/internal/snapshot` handles legacy/imported tmux layouts. Restoring a tmux snapshot creates sessions and windows; it cannot recover an in-memory child process. Importing a tmux snapshot into Grid is a separate operation in `internal/gridstore/import_tmux.go`.

## Membership and storage

`internal/serverboot/boot.go` opens the snapshot store under the state home’s `snapshots/` directory. `snapshotter.go` observes the supervisor. `cohort.go` stores active membership in `.active.json` and the sealed shutdown set in `.last-shutdown.json`. Membership excludes infrastructure and ephemeral servers. A stored layout alone does not imply that a workspace was still open at shutdown.

`internal/serverboot/autorestore.go` checks the setting `daemon.autorestore` and the service registration before starting asynchronous boot recovery. `RunAutorestoreOnBoot` tracks the boot ID, so restarting the service during the same boot is distinct from restarting the machine.

## Inspection and restore

- `grid mux snapshot offers --json` shows the shutdown cohort. Compare live servers and the stored names before requesting restoration.
- `snapshot.Restore` uses tmux operations. A mismatched server or empty snapshot fails validation. Individual failed windows can be skipped and reported alongside successful ones. Inspect the returned report before retrying.
- The explicit `--resume` path uses available session identities to resume agents at their composer. Resuming a conversation does not authorize sending a follow-up prompt or launching the same task again.

See `internal/snapshot/cohort_test.go`, `restore_test.go` and `autorestore_test.go` for coverage, and the [restore guide](../../site/skill/restore.md) for the operator workflow.
