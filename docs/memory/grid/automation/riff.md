---
type: memory
description: "Grid worker spawning, worktree rollback, operation receipts, API deduplication and issue charting."
---
# Launching workers with grid riff

**Domain**: grid/automation

## Client and server boundaries

`cmd/grid/riff.go` derives CLI options and sends a Grid launch through `internal/gridclient` to `POST /api/grid/riff`. An explicit host overrides the configured default. A remote launch can resolve its repository on the target without requiring the client to be in a local checkout. For a local invocation with no explicit workspace, the CLI can use `GMUX_SOCKET` to infer context. Protected workspaces reject launches.

`api/grid_riff.go` validates inputs including the operation ID, agent preset, layout and repository. It combines a per-workspace and operation singleflight map with durable store receipts. The server bounds the operation to 90 seconds independently of client cancellation. If the response is lost, check `GET /api/grid/ops/{opId}` and reconcile before attempting a retry. Sending the same command with a fresh operation ID would describe another launch.

## Transaction and rollback

`internal/riff/grid.go` creates the worker terminals through gmux and commits their Tab, surfaces and resources in a workspace mutation. The Tab records the owner, issue, marker and note. The primary surface also carries the plan issue. On creation or commit failure, close the new terminals and roll back the checkout created for this launch. Multi-count requests have separate bounded cleanup for partial success.

`POST /api/plans/{id}/issues/{key}/chart` uses the spawn seam in `api/plans_chart.go`. [Autopilot](/grid/automation/autopilot.md) supplies its durable dispatch operation ID to the same Grid engine so that recovery can reconnect a worker after the workspace commit. Internal spawners use the service directly to avoid a CLI round trip back to the server.
