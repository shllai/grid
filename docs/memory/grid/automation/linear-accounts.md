---
type: memory
description: "Linear authentication, per-account credentials, OAuth callback, routing, cache partitions and plan discovery."
---
# Linear accounts and project discovery

**Domain**: grid/automation

## Local sign-in and host authorization

`grid plan auth` manages credentials for the local OS user. Settings → Hosts → Connections uses `/api/linear/auth/*` on the selected server. For a remote plan, connect in that host's settings or run the CLI as the service user on that machine. [Setup and verification](../../../site/linear.md) covers both paths.

- `internal/linear/accounts.go` stores accounts by organization slug in `$XDG_STATE_HOME/grid/linear-accounts.json`. A cross-process lock protects updates. Atomic replacement keeps the file at 0600 inside a 0700 directory. The account store can also read single-account `linear-oauth.json` and `linear-key`. It does not source `LINEAR_API_KEY`.
- `grid plan auth login` uses the shared public app, S256 PKCE, `read,write` and `https://shll.ai/oauth/linear/callback/`. Paste the returned URL into the waiting login, including over SSH. `--client-id` and `--redirect-uri` override `LINEAR_OAUTH_CLIENT_ID` and `LINEAR_OAUTH_REDIRECT_URI`, then the corresponding `linear.oauth_*` settings and built-in defaults. An explicit loopback redirect or `--port` selects a local listener. The CLI timeout defaults to three minutes.
- In `api/linear_auth.go`, `oauth/start` holds state and verifier in memory for ten minutes, with up to 64 pending flows. `oauth/complete` validates the response and exchanges the code. Restarting the server invalidates pending logins. The account list and `grid plan auth status --verify` expose metadata and viewer identity without token values. OAuth refresh happens in the credential layer.
- `grid plan auth clear --account <slug>` removes one connection. Without a slug it clears all local accounts. Removing an account in Settings drops its server cache partition.

## Choosing the account

`linear.ParseProjectRef` accepts a project URL, `org_slug:project_slug`, bare slug or UUID. Bindings carry the organization when known. `internal/linear/router.go` resolves an explicit account first, then organization information from the reference, then cached ownership and cold probes. Issue team keys can collide. The router checks unprobed accounts before trusting one cached team match. `AmbiguousAccountError` names the candidate organizations so the caller can choose `--account`. A disconnected explicit account fails closed.

`MultiHostCache` separates graph caches and rate-limit governors per organization. `ListProjectsAll` combines account results and populates routing indexes. The watcher and `serverruntime.BatchProbeBoundPlans` group revision probes by organization. A throttled account can serve stale data while others continue. A manual refresh can retry before normal polling resumes.

## Discovery, labeling and ownership

`GET /api/plans/discover` uses project summaries without loading every issue graph. The picker excludes terminal projects. `grid plan list` includes locally bound plans even without a label and active unbound projects with the workspace-level `plan` project label. `--all` broadens discovery. An unconfigured server still reports local bindings with `configured: false`.

Link and unlink change the project label under the project lock, invalidate cached data and broadcast a plans event. Binding associates a workspace and plan in Grid's store. `POST /api/plans/{id}/execution-host` checks for active workers before changing placement. Remote workspace discovery probes `/api/grid/host` with a compatibility fallback to `/api/servers`. See [Plan Machine](/grid/automation/plan-machine.md) for scheduling.
