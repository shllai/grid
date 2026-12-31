# HexoKit skill: plan

Depth for one job: **working with Linear-backed Plan Machine plans** — drafting new plans, operating inside **Chart in Tab**, graduating fog into `Backlog`, and driving the `xk plan` CLI. This is a static topic page (`xk skill plan`); the [core bundle](../skill.md) covers HexoKit in general. Everything here is byte-identical on every invocation.

```sh
command -v xk >/dev/null 2>&1 || exit 0
```

## Plan model & ownership

A plan is one **Linear Project** bound to one HexoKit **Workspace** (tmux server) via `@rk_srv_plan_project=<slugId>`. Every active worker or charting tab links back to its issue via `@rk_win_plan_issue=<KEY>`.

- **Linear** owns canonical plan state (`Project.content`, Project Milestones, issues, `blocks` & `related` relations, built-in workflow states, `kind`/`repo`/`mode` labels, `## Result` & alert comments). External Linear edits always win.
- **HexoKit** owns runtime bindings (`@rk_srv_plan_project`, `@rk_win_plan_issue`), the deterministic zero-LLM `xk plan tick` loop, Autopilot attempts (`plan-<key>` with `depends_on: []`), and pushes.
- **GitHub** owns PR, CI, and merge truth. `xk plan tick` verifies PRs directly from GitHub and never trusts Linear state alone to prove code merged.

Keep `Project.content` compact (<2 KB) so every worker and chart tab can load it cheaply:

```markdown
## Goal
<1-2 sentences stating the desired outcome and how final success is verified>

## Policy
- **authority:** `explore` | `build` | `deliver`
- **merge_mode:** `cherry-pick-ladder` | `stacked-prs` | `merge-auto` | `integration-branch` | `plain`
- **review_cap:** `3`
- **default_repo:** `<hop-name>`
- **owner_host:** `<host-name>`          # stamped by `xk plan bind`; fences `tick` to one host
- **base_branch:** `<branch>`            # optional target branch for build worktrees, PRs, and fail-closed base guard

## Decisions So Far
- [SHL-12: Navigation model](<url>) — Sidebar + Cmd+K; keep both in sync.

## Fog (Not Yet Scheduled)
- Coarse ideas not yet sharp enough to promote into Ready issues.

## Out of Scope
- Consciously excluded work.
```

Authority presets (set once per project; defaults: `authority: build`, `merge_mode: cherry-pick-ladder`, `review_cap: 3`):
- `explore` — AI runs `research` and `prototype` only; every `build` requires human clearance.
- `build` — AI also runs `build`, opens PRs, and fixes CI, but never auto-merges (`auto_merge: false`).
- `deliver` — AI also squash-merges green non-draft PRs under `merge-auto` (or `integration-branch` when `base_branch` is set and matches the PR base; `auto_merge: true`); explicit `gate` issues still require human approval.

## Drafting a new plan

1. Verify Linear auth and provision the team's `kind` label group and the workspace-scoped `plan` project label (zero custom workflow states required):
   ```sh
   xk plan auth status --verify --json
   xk plan init --team <TEAM_KEY> --json
   ```
2. Model every piece with one mutually-exclusive `kind` label (single actor, single completion rule):

| `kind` | Actor | PR? | Done evidence (verified by `tick`) |
|---|---|---|---|
| `build` | AI | Yes (1 PR) | GitHub PR merged (`fab-kit` optional; `plain` if no `fab/` or `mode:plain`) |
| `research` | AI | No (`plain`) | `## Result` comment via `xk plan result` and worker finished |
| `prototype` | AI | No (`plain`) | `## Result` linking runnable artifact (`xk present`) and worker finished |
| `decision` | Human | No | Human `## Result` + `## Decisions So Far` bullet + `Done` (or `reject` → `Canceled`) |
| `gate` | Human | No | Human `Approve` (`## Result` + `Done`) or `Reject` (`## Result` + `Canceled`, fail-closed) |

3. Enforce **`1 build leaf = 1 repo = 1 PR`** and structure cleanly (`Milestone → Parent → Leaf`):
   - Group waves or tracks with native **Project Milestones** (structural grouping only). For multi-PR or multi-repo work, create a **Linear Parent Issue** (`CONTAINER` — never dispatched directly) and wire `kind:build` Sub-Issues under `--parent <PARENT_KEY>`, each targeting one repo (`--repo <hop-name>`, resolved via `hop`, fallback `@rk_srv_operator_root`).
   - Wire execution order with directed `blocks` edges (`xk plan issue block <blocker> <blocked>`). Under `stacked-prs` or `cherry-pick-ladder`, an `In Review` (workflow state or derived open PR) same-repo `build` satisfies downstream same-repo builds; cross-repo and `merge-auto` edges wait for `Done`. Use symmetric `related` links only for non-blocking context — `related` never gates dispatch, `unlock_count`, or fail-closed checks.
   - Workflow states (built-in Linear defaults only): `Backlog` (draft/fog/proposed, never dispatched), `Todo` or `Ready` (authorized), `In Progress` / optional `In Review` (tick-owned; `In Review` is derived from open GitHub PR state if absent on the team), `Done` (verified evidence only), `Canceled`/`Duplicate` (fail-closed — dependents surface in Needs You). **Needs You** (`HITL_ACTIONABLE`) is derived from unblocked human `Todo` issues plus escalation/drift/fail-closed comments (or optional plain `needs-input`/`needs-you` label), with no custom `Needs Input` workflow state.
4. Seed projects/milestones/issues, wire edges, bind the workspace, preview with `--dry-run`, then tick:
   ```sh
   grid plan project create --name "<name>" --team <TEAM_KEY> --authority build --dry-run --json
   grid plan milestone create <project-id> --name "Wave 1" --target-date <YYYY-MM-DD> --json
   xk plan issue create <project-id> --title "<title>" --kind build --repo <repo> --state Ready --desc "<brief>" --json
   grid plan milestone assign <KEY> --milestone "Wave 1" --json
   xk plan issue block <BLOCKER_KEY> <BLOCKED_KEY> --json
   grid plan issue relate <KEY_A> <KEY_B> --json     # symmetric non-blocking context link
   xk plan link <project-id> --json                 # optional if drafting unbound; `bind` auto-applies `plan`
   xk plan bind <project-id> -L <workspace> --json
   xk plan show <project-id> -L <workspace> --json
   xk plan tick <project-id> -L <workspace> --dry-run --json
   ```
   - All pure-Linear planning verbs (`project create`, `milestone list|create|assign`, `issue duplicate|supersede|relate|unrelate`) support `--dry-run` and `--json`, print `target: account=... · team=... · project=...` before mutating in human mode, and stay strictly separate from dispatch (never triggering `tick` or workspace wakes).
   - Backlog consolidation uses `grid plan issue duplicate <source-key> <canonical-key>` (`duplicate` relation + `Duplicate`/`Canceled` fallback) or `grid plan issue supersede <old-key> <replacement-key>` (`related` relation + `Canceled`). Both preserve source links and extracted URLs in an idempotent comment on the target without auto-rewiring `blocks` edges.

## Operating inside Chart in Tab

`xk plan chart <KEY>` focuses an existing `@rk_win_plan_issue=<KEY>` tab or opens a new workspace tab at the issue's repo checkout (no worktree), seeded with the Project Map, issue brief, direct upstream `## Result`s, and the Chart Rule.

1. **Read full context.** If a long Project Map, description, or upstream result was shortened to fit the 12 KiB prompt cap, fetch the full body first:
   ```sh
   xk plan show <project-id> --json
   xk plan issue show <KEY> --json
   ```
2. **Explore and draft.** Walk through tradeoffs with the human, recommend one option, and draft a concise (<10 lines) `## Result` (outcome, invariants for downstream, caveats).
   - When drafting a `research`/`prototype` result (or decision description) that feeds a Clear Queue decision card, format choices as an `## Options` list (`- **Label** — detail (recommended)`) plus a `Recommendation: <Label>` line. Conflicting or free-text recommendations preselect nothing.
3. **Never write before confirmation.** Do not run any mutating `xk plan` command or edit Linear until the human explicitly confirms the outcome.
4. **Record after confirmation** (by kind):
   - **`decision` (answer):** record `## Result`, append the one-line pointer to `## Decisions So Far`, and mark `Done` (or use `xk plan answer` directly; `xk plan reject` drops it as `Canceled`):
     ```sh
     xk plan result <KEY> "<result>" --json
     xk plan map update <project-id> --decision <KEY> --gist "<one line>" --json
     xk plan issue state <KEY> Done --json
     ```
   - **`gate` (approve / reject):** approve with `xk plan answer` (or `result` + `issue state Done`); deny with `xk plan reject <KEY> "<reason>"` — rejecting writes `## Result` and moves the gate to `Canceled` (never `Done`), holding downstream dependents in Needs You (fail-closed).
   - **AI-owned (`build`, `research`, `prototype`): NEVER mark `Done`.** An AI issue completes only on its own verified evidence (merged PR for `build`; `## Result` + finished worker for `research`/`prototype`). Charting claims nothing; a `Ready` AI issue with a chart tab is still dispatched by `tick`.

## Fog graduation & mid-flight adaptation

Agents propose, humans authorize. To graduate items out of `## Fog` — or when a `build` worker discovers work needs multiple PRs or another repo — create draft issues strictly in `Backlog` via `xk plan propose`:

```sh
xk plan propose <project-id> --title "<title>" --kind build --repo <repo> \
  [--parent <PARENT_KEY>] --desc "<brief>" \
  [--blocks <KEY>] [--blocked-by <KEY>] -L <workspace> --json
```

- `xk plan propose` exposes **no `--state` flag** — proposed issues always land in `Backlog` so agents never self-authorize dispatch. Pre-validated `--parent`, `--blocks`, and `--blocked-by` edges are wired atomically (contradictory edges are rejected before creation).
- **Upstream drift:** `tick` stores SHA-256 hashes of direct upstream `## Result`s on each dispatched attempt. Editing an upstream `## Result` flags only the affected dependent via a drift alert comment (`upstream_drift` in Needs You) without mutating its workflow state; unrelated branches keep running.
- **Retrying dead attempts:** re-ready an escalated, drifted, or closed-PR AI issue (posting a retry clear comment and moving to `Todo`/`Ready`) with an optional hint:
  ```sh
  xk plan retry <KEY> [--hint "<guidance>"] [--project <project-id>] [-L <workspace>] --json
  ```

## Full `xk plan` CLI reference

All verbs except interactive `clear` support `--json` (`{"ok":true,"result":…}`). Omit `<project-id>` inside a bound workspace to target `@rk_srv_plan_project`.

```sh
# Auth, setup & workspace binding
xk plan auth status [--verify] --json
xk plan auth login [--client-id <id>] [--redirect-uri <url>] [--no-browser] --json  # OAuth 2.0 PKCE (shll.ai copy-paste default) → linear-accounts.json (0600)
xk plan auth set - --json                     # reads key from stdin → linear-accounts.json / linear-key (0600)
xk plan auth clear --json
xk plan init [--team <TEAM_KEY>] --json
grid plan project create --name <name> [--team <KEY>] [--status <state>] [--authority <explore|build|deliver>] [--no-link] [--dry-run] --json
grid plan milestone list [<project-id>] [-L <workspace>] --json
grid plan milestone create [<project-id>] --name <name> [--target-date <YYYY-MM-DD>] [--dry-run] --json
grid plan milestone assign <KEY> --milestone <name-or-id> [--dry-run] --json
xk plan list [--all] [--account <org>] --json
xk plan link <project-id> [--account <org>] --json
xk plan unlink <project-id> [--account <org>] --json
xk plan bind <project-id> [--takeover] [-L <workspace>] --json
xk plan unbind [-L <workspace>] --json

# Inspect & deterministic state-machine pass
xk plan show <project-id> [-L <workspace>] --json
xk plan frontier <project-id> [-L <workspace>] --json
xk plan tick <project-id> [-L <workspace>] [--dry-run] [--max-workers <n>] --json

# Human clearing, Chart in Tab & live policy
xk plan inbox <project-id> [-L <workspace>] --json
xk plan clear <project-id> [-L <workspace>]   # interactive TTY sweep (1 card at a time)
xk plan answer <KEY> "<result>" [--option <n>] [--gist "<line>"] [--project <project-id>] [-L <workspace>] --json
xk plan reject <KEY> "<reason>" [--project <project-id>] [-L <workspace>] --json
xk plan retry <KEY> [--hint "<guidance>"] [--project <project-id>] [-L <workspace>] --json
xk plan chart <KEY> [--project <project-id>] [-L <workspace>] --json
xk plan policy <project-id> [--authority <explore|build|deliver>] [--merge-mode <mode>] [--review-cap <n>] [--default-repo <repo>] [--owner-host <host>] [-L <workspace>] --json

# Handoff results, fog proposals & low-level graph edits
xk plan result <KEY> "<summary>" --json
xk plan propose <project-id> --title "<title>" [--kind <kind>] [--repo <repo>] [--parent <KEY>] [--desc "<text>"] [--blocks <KEY>] [--blocked-by <KEY>] [-L <workspace>] --json
xk plan issue show <KEY> --json
xk plan issue create <project-id> --title "<title>" [--kind <kind>] [--repo <repo>] [--state <state>] [--parent <KEY>] [--desc "<text>"] [-L <workspace>] --json
xk plan issue state <KEY> <state> --json
xk plan issue comment <KEY> "<text>" --json
xk plan issue block <BLOCKER_KEY> <BLOCKED_KEY> --json
xk plan issue unblock <BLOCKER_KEY> <BLOCKED_KEY> --json
grid plan issue duplicate <SOURCE_KEY> <CANONICAL_KEY> [--reason <text>] [--no-preserve-links] [--dry-run] --json
grid plan issue supersede <OLD_KEY> <REPLACEMENT_KEY> [--reason <text>] [--no-preserve-links] [--dry-run] --json
grid plan issue relate <KEY_A> <KEY_B> [--dry-run] --json
grid plan issue unrelate <KEY_A> <KEY_B> [--dry-run] --json
xk plan map update <project-id> --decision <KEY> --gist "<one line>" [-L <workspace>] --json
```

## UI URLs & MCP

Derive `<origin>` at use-time from `xk whoami -q` (canonical HTTPS URL) or `xk url` (local fallback):

- **Live DAG inspector:** `<origin>/plan/<slugId>` (`/plan/$id`) — topological wave graph with `CONTAINER` sub-issue frames, Frontier Strip bucket filters, live `merge_mode` policy `<select>` and **Execution host** selector (`owner_host`), collapsible `☰ Map` drawer, Issue Inspector, and mobile `Frontier | Graph` view.
- **Clear Queue drawer:** `<origin>/<workspace>?plan=queue` — ranked human blocker sweep opened by the `Plan · Needs You (N)` pill and push notifications.
- **Over MCP:** read this page with `skill_topic(topic: "plan")`.

## Gotchas

- `xk plan clear` requires a TTY; scripts and agents use `xk plan inbox --json` paired with `xk plan answer` / `xk plan reject`.
- `xk plan chart` requires the running daemon and refuses if any bound workspace is unreadable (preventing duplicate tabs for one issue).
- `answer`, `reject`, `retry`, and `policy` try the daemon first (so cache invalidation, `event: plans`, and immediate background ticks fire) and fall back to direct Linear + wake markers only when no plan daemon is reachable — never after a timeout or 4xx refusal.
- `xk plan show` and `frontier` return an `explanation` (`why`, `next_to_run`) on every issue; cite it when explaining why a piece is running or held (`WAITING_CAPACITY`, `BLOCKED`, `HITL_ACTIONABLE`).
- **Single-owner fencing & `plan` label discovery:** `xk plan list` (and sidebar `PLANS`) shows bound plans plus active Linear projects carrying the workspace `plan` project label (pass `--all` to list every Linear project; `xk plan link`/`unlink` toggle the `plan` label). `xk plan bind` best-effort applies the `plan` label and stamps `owner_host` to the current host, refusing foreign-owned plans unless `--takeover` is passed; `xk plan unbind` clears `owner_host` when the last local workspace unbinds; `xk plan tick` skips foreign-owned plans (`skipped: true`, exit `0`) while `show`/`frontier`/`inbox`/`clear`/`answer`/`reject` work from any host. Note: in Grid, the CLI binary is `grid` (`grid plan ...`) and the Execution host selector is scoped strictly to choosing a plan host.
- Exit codes follow the toolkit convention: `0` success, `1` operational error, `2` usage error.
