---
type: memory
description: "tmux layout snapshots, boot recovery cohorts, explicit agent resume and the boundary with live gmux recovery."
---
# Layout snapshots

**Domain**: grid

## Identify what needs recovery

A Grid terminal that survives a service restart reconnects to its existing [gmux engine](/grid/terminal-lifetime.md). The snapshot subsystem in `app/backend/internal/snapshot` handles tmux layouts. Restoring a snapshot creates sessions and windows. It cannot recover an in-memory child process. Importing a tmux snapshot into Grid is a separate operation in `internal/gridstore/import_tmux.go`.

## Membership and storage

`internal/serverboot/boot.go` opens the snapshot store under the state home’s `snapshots/` directory. `snapshotter.go` observes the supervisor. `cohort.go` stores active membership in `.active.json` and the sealed shutdown set in `.last-shutdown.json`. Membership excludes infrastructure and ephemeral servers. A stored layout alone does not imply that a workspace was still open at shutdown.

`internal/serverboot/autorestore.go` checks the setting `daemon.autorestore` and the service registration before starting asynchronous boot recovery. `RunAutorestoreOnBoot` tracks the boot ID, so restarting the service during the same boot is distinct from restarting the machine.

## Inspection and restore

- `grid mux snapshot offers --json` shows the shutdown cohort. Compare live servers and the stored names before requesting restoration.
- `snapshot.Restore` uses tmux operations. A mismatched server or empty snapshot fails validation. Individual failed windows can be skipped and reported alongside successful ones. Inspect the returned report before retrying.
- The explicit `--resume` path uses available session identities to resume agents at their composer. Resuming a conversation does not authorize sending a follow-up prompt or launching the same task again.

See `internal/snapshot/cohort_test.go`, `restore_test.go` and `autorestore_test.go` for coverage, and the [restore guide](../../site/skill/restore.md) for the operator workflow.
