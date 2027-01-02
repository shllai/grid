# Grid skill: plan

Depth for one job: **working with Linear-backed Plan Machine plans** — whole-plan host placement, drafting plans, operating inside **Chart in Tab**, graduating fog into `Backlog`, missing-repo recovery, and driving the `grid plan` CLI. This is a static topic page (`grid skill plan`); the [core bundle](../skill.md) covers Grid in general. Everything here is byte-identical on every invocation.

```sh
command -v grid >/dev/null 2>&1 || exit 0
```

## Plan model, whole-plan placement & ownership

A plan is one **Linear Project** bound onto a host's singleton Grid Pages v2 Workspace (`host_<12>`) via multi-plan `plan_bindings` (`--host <name>` targets any remote `gridd`; a desktop/CLI with no local daemon can manage plans on several hosts). Every active worker or charting tab is a `tab_<12>` linked to its issue (`plan_issue_links` + `Tab.PlanIssue`).

- **Linear** owns canonical plan state (`Project.content`, Project Milestones, issues, `blocks` & `related` relations, built-in workflow states, `exec`/`kind`/`repo`/`mode` labels, `## Result` & alert comments). External Linear edits always win.
- **Selected host (`gridd`)** owns multi-plan `plan_bindings`, `plan_issue_links`, local `hop` repo resolution, the deterministic zero-LLM `grid plan tick` loop, Autopilot attempts (`plan:<org>:<slug>:<key>`), and pushes. Selecting an execution host makes its `gridd` sole coordinator and local executor for the whole plan, fenced by `## Policy owner_host`.
- **GitHub** owns PR, CI, and merge truth. `grid plan tick` verifies PRs directly from GitHub and never trusts Linear state alone to prove code merged.

Keep `Project.content` compact (<2 KB) so every worker and chart tab can load it cheaply:

```markdown
## Goal
<1-2 sentences stating the desired outcome and how final success is verified>

## Policy
- **authority:** `explore` | `build` | `deliver`
- **merge_mode:** `cherry-pick-ladder` | `stacked-prs` | `merge-auto` | `integration-branch` | `plain`
- **review_cap:** `3`
- **default_mode:** `fab` | `code` | `agent` | `operator` | `human`   # optional; omitted leaves unlabeled issues held as "Choose execution mode"
- **default_repo:** `<hop-name>`
- **owner_host:** `<host-name>`          # stamped by `bind` / execution-host; fences `tick` to one host
- **base_branch:** `<branch>`            # optional target branch for build worktrees, PRs, and fail-closed base guard

## Decisions So Far
- [SHL-12: Navigation model](<url>) — Sidebar + Cmd+K; keep both in sync.

## Fog (Not Yet Scheduled)
- Coarse ideas not yet sharp enough to promote into Ready issues.

## Out of Scope
- Consciously excluded work.
```

Authority presets (set once per project; defaults: `authority: build`, `merge_mode: cherry-pick-ladder`, `review_cap: 3`, `default_mode` unset):
- `explore` — AI runs `agent` (`research`/`prototype`) only; every PR-producing `fab`/`code` (`build`) issue requires human clearance.
- `build` — AI also runs `fab`/`code`, opens PRs, and fixes CI, but never auto-merges (`auto_merge: false`).
- `deliver` — AI also squash-merges green non-draft PRs under `merge-auto` (or `integration-branch` when `base_branch` is set and matches the PR base; `auto_merge: true`); explicit `human` (`gate`/`decision`) issues still require human approval. Promoting to `deliver` via the toolbar modal or `grid plan policy --authority deliver --preview` previews eligible immediate merges while keeping release authorization separate. `base_branch` edits are forward-only: dispatched attempts snapshot `dispatched_base`, running workers continue undisturbed, and open PRs targeting an older base are flagged in `Needs You` (`base_branch_mismatch`) rather than silently retargeted or auto-merged.

## Worktree retention, launch preflight & recovery

- **Worktree retention & safe cleanup:** Worker worktrees stay on disk after completion, exit, or failure for inspection and follow-up. `grid plan retry --worktree-mode resume` reuses the retained worktree/branch, whereas `--worktree-mode fresh` or `grid plan worktree cleanup <KEY>` refuses with `409 worktree_protected` if uncommitted edits, untracked files, unpushed commits, or an active occupying tab exist (deleting clean unoccupied worktrees via `wt delete --non-interactive`).
- **Launch preflight & error separation:** Before creating a worktree, `grid plan tick` and `grid plan preflight <KEY>` verify resolved repo, `base_branch`, `execution_mode`, `fab/` presence, and `WORKTREE_INIT_SCRIPT` (parsed statically from `.envrc` and daemon env). Non-Fab repos whose `.envrc` sets a Fab initializer fail preflight (`worktree_init_fab_mismatch`), while leaked host-env `WORKTREE_INIT_SCRIPT` is stripped automatically at spawn. Original `launch_error` is preserved separately from any subsequent `retry_error`, and `grid plan show` surfaces `quiet_summary` (`Why` / `Next`).

## Drafting a new plan

1. Verify Linear auth and provision the team's `exec` and `kind` label groups and the workspace-scoped `plan` project label (zero custom workflow states required):
   ```sh
   grid plan auth status --verify --json
   grid plan init --team <TEAM_KEY> --json
   ```
2. Model every piece with one explicit execution mode (`exec:<mode>` label, or legacy `kind:` compatibility mapping). Resolution order: (1) explicit issue `exec:<mode>` / `mode:<exec_mode>`, (2) explicit legacy `kind:` (`decision`/`gate`→`human`, `build`+`mode:plain`→`code`, `build`→`fab`, `research`/`prototype`→`agent`), (3) intentionally configured `## Policy default_mode`, (4) unset (`"Choose execution mode"` hold in Needs You, never dispatched). **Explicit `human` choices are always preserved**, even when `default_mode` is set.

| `exec` mode | Who works | PR? | Done evidence (`gridd` current-attempt `VerifyCompletionEvidence`) |
|---|---|---|---|
| `fab` | Worker running full Fab pipeline (`RunnerFab`; escalates if repo lacks `fab/`) | Yes (1 PR) | GitHub PR merged or eligible auto-merge (`deliver`, `merge_mode`, `base_branch`, green CI) |
| `code` | Direct coding worker without Fab stages (`RunnerPlain`) | Yes (1 PR) | Same PR, `base_branch`, and merge checks |
| `agent` | Non-PR AI worker (`research`/`prototype`, exempt from `review_cap`, allowed under `explore`) | No | Current-attempt `## Result` (`UpdatedAt >= DispatchedAt`) + finished worker + no drift/canceled blocker |
| `operator` | Assigned Plan Operator Tab (`plan_bindings.operator_tab_id`); stays queued when absent/busy | No | Active unreleased claim (`grid plan claim <KEY>`) + `--pass` report (`grid plan report <KEY> --pass`) matching `AttemptSeq` with evidence |
| `human` | Person resolving `decision`, `gate`, or `exec:human` task | No | Human resolution (`grid plan answer` / `reject` → `Canceled`); never auto-dispatched |

3. Enforce **`1 build leaf = 1 repo = 1 PR`** and structure cleanly (`Milestone → Parent → Leaf`):
   - Group waves or tracks with native **Project Milestones** (structural grouping only). For multi-PR or multi-repo work, create a **Linear Parent Issue** (`CONTAINER` — never dispatched directly) and wire `kind:build` Sub-Issues under `--parent <PARENT_KEY>`, each targeting one repo (`--repo <hop-name>`, resolved locally via `hop`; registered uncloned repos auto-clone on the owner host).
   - Wire execution order with directed `blocks` edges (`grid plan issue block <blocker> <blocked>`). Under `stacked-prs` or `cherry-pick-ladder`, an `In Review` (workflow state or derived open PR) same-repo `build` satisfies downstream same-repo builds; cross-repo and `merge-auto` edges wait for `Done`. Use symmetric `related` links only for non-blocking context — `related` never gates dispatch, `unlock_count`, or fail-closed checks.
   - Workflow states (built-in Linear defaults only): `Backlog` (draft/fog/proposed, never dispatched), `Todo` or `Ready` (authorized), `In Progress` / optional `In Review` (tick-owned; `In Review` is derived from open GitHub PR state if absent on the team), `Done` (verified evidence only), `Canceled`/`Duplicate` (fail-closed — dependents surface in Needs You). **Needs You** (`HITL_ACTIONABLE`) combines unblocked human `Todo` issues with active escalation/drift/fail-closed alerts (or optional `needs-input`/`needs-you` label).
4. Seed projects/milestones/issues, wire edges, bind the host (`plan_bindings` supports N plans on one `host_<12>`), preview with `--dry-run`, then tick:
   ```sh
   grid plan project create --name "<name>" --team <TEAM_KEY> --authority build --dry-run --json
   grid plan milestone create <project-id> --name "Wave 1" --target-date <YYYY-MM-DD> --json
   grid plan issue create <project-id> --title "<title>" --mode fab --repo <repo> --state Ready --desc "<brief>" --json
   grid plan issue mode <KEY> <fab|code|agent|operator|human> --json
   grid plan milestone assign <KEY> --milestone "Wave 1" --json
   grid plan issue block <BLOCKER_KEY> <BLOCKED_KEY> --json
   grid plan issue relate <KEY_A> <KEY_B> --json
   grid plan link <project-id> --json
   grid plan bind <org:project> --json
   grid plan show <project-id> --json
   grid plan tick <project-id> --dry-run --json
   ```
   - Pure-Linear planning verbs (`project create`, `milestone list|create|assign`, `issue duplicate|supersede|relate|unrelate`) support `--dry-run` and `--json`, print `target: account=... · team=... · project=...`, and stay strictly separate from dispatch (never triggering `tick` or wakes).

## Operating inside Chart in Tab

`grid plan chart <KEY>` focuses an existing linked `tab_<12>` or opens a new Tab at the issue's repo checkout (no worktree), seeded with the Project Map, issue brief, direct upstream `## Result`s, and the Chart Rule.

1. **Read full context** before advising:
   ```sh
   grid plan show <project-id> --json
   grid plan issue show <KEY> --json
   ```
2. **Explore and draft.** Draft a concise (<10 lines) `## Result` (outcome, invariants, caveats). Format `## Options` bullets (`- **Label** — detail (recommended)`) plus `Recommendation: <Label>` for decision cards.
3. **Never write before confirmation.** Do not run mutating `grid plan` commands until the human confirms.
4. **Record after confirmation**:
   - **`decision` / `gate`:** answer with `grid plan answer <KEY>` (or `result` + `map update` + `issue state Done`), or deny with `grid plan reject <KEY> "<reason>"` (`Canceled`, fail-closed).
     ```sh
     grid plan result <KEY> "<result>" --json
     grid plan map update <project-id> --decision <KEY> --gist "<one line>" --json
     grid plan issue state <KEY> Done --json
     ```
   - **Non-`human` modes (`fab`, `code`, `agent`, `operator`, unset): NEVER mark `Done`.** Non-`human` issues complete only on `gridd`-verified current-attempt evidence (merged/eligible PR, current-attempt `## Result` + finished worker, or active Operator claim + `--pass` evidence). Manual `Done` via `grid plan issue state` or Inspector is refused.

## Plan Operator claim / report protocol & takeover reconciliation

- Issues in `operator` mode never spawn an Autopilot worker Tab. When the assigned Plan Operator Tab is absent or busy, `tick` leaves the issue queued in `Ready`. Neither Tab exit nor idle state counts as completion.
- The assigned Plan Operator Tab claims work, records passing evidence or holds missing checks:
  ```sh
  grid plan claim <KEY> [--project <project-id>] [--tab <tab_id>] [--op-id <op_id>] --json
  grid plan report <KEY> --pass "<evidence>" [--project <project-id>] [--tab <tab_id>] [--op-id <op_id>] --json
  grid plan report <KEY> --hold "<reason>" --missing "<check1,check2>" [--project <project-id>] [--tab <tab_id>] --json
  ```
- `--pass` writes the `## Result` comment and attempt report before running `VerifyCompletionEvidence` and moving Linear to `Done`. `--hold` posts an Operator Hold alert (`Needs You`) without setting `DoneAt`, keeping dependents blocked.
- Plan Operator takeover (`POST /api/grid/plan-bindings/operator`) and Tab close (`ReconcileTabClose`) release active claims (`AttemptSeq` preserved so late reports from the demoted Tab fail closed), and `tick` returns released claims to reclaimable `Ready`.

## Fog graduation, missing-repo recovery & reconnect reconciliation

- **Graduating fog:** create draft issues strictly in `Backlog` via `grid plan propose` (**no `--state` flag**):
  ```sh
  grid plan propose <project-id> --title "<title>" --kind build --repo <repo> \
    [--parent <PARENT_KEY>] --desc "<brief>" [--blocks <KEY>] [--blocked-by <KEY>] --json
  ```
- **Missing-repo & credential recovery:** `tick` auto-clones registered uncloned repos via `hop clone <name>` on the owner host. If `hop`, `hop.yaml`, repo registration, or git/SSH/HTTPS credentials are missing, `tick` escalates with structured `repo_recovery` diagnostics. Recover on the owner host with scoped clone-and-retry (`--op-id` reuses the same operation ID across ambiguous retries; reconciles committed attempts before retrying):
  ```sh
  grid plan retry <KEY> [--hint "<guidance>"] [--op-id <op_id>] [--project <project-id>] --json
  grid plan retry <KEY> --clone [--op-id <op_id>] [--project <project-id>] --json
  grid plan retry <KEY> --clone-url <git-url> [--group <g>] [--op-id <op_id>] --json
  ```

## Full `grid plan` CLI reference

All verbs except interactive `clear` support `--json` (`{"ok":true,"result":…}`). Omit `<project-id>` when only one plan is bound on the target host; pass `--host <name>` to target any remote host without a local daemon.

```sh
# Auth, setup & multi-plan host bindings (API v2)
grid plan auth status [--verify] --json
grid plan auth login [--client-id <id>] [--redirect-uri <url>] [--no-browser] --json
grid plan auth set - --json
grid plan auth clear --json
grid plan init [--team <TEAM_KEY>] --json
grid plan project create --name <name> [--team <KEY>] [--status <state>] [--authority <explore|build|deliver>] [--no-link] [--dry-run] --json
grid plan milestone list [<project-id>] --json
grid plan milestone create [<project-id>] --name <name> [--target-date <YYYY-MM-DD>] [--dry-run] --json
grid plan milestone assign <KEY> --milestone <name-or-id> [--dry-run] --json
grid plan list [--all] [--account <org>] --json
grid plan link <project-id> [--account <org>] --json
grid plan unlink <project-id> [--account <org>] --json
grid plan bind <org:project> [--operator <tab_id>] [--operator-root <dir>] [--op-id <op_id>] --json
grid plan unbind <org:project> [--op-id <op_id>] --json
grid plan bindings --json
grid plan bindings operator <org:project> (--tab <tab_id> | --clear) [--expect-operator <tab_id>] [--handoff-note <text>] [--deliver-handoff] [--op-id <op_id>] --json

# Inspect & deterministic state-machine pass
grid plan show <project-id> --json
grid plan frontier <project-id> --json
grid plan tick <project-id> [--dry-run] [--max-workers <n>] --json

# Human clearing, Operator claim/report, Chart in Tab & live policy
grid plan inbox <project-id> --json
grid plan clear <project-id>
grid plan answer <KEY> "<result>" [--option <n>] [--gist "<line>"] [--project <project-id>] --json
grid plan reject <KEY> "<reason>" [--project <project-id>] --json
grid plan claim <KEY> [--project <project-id>] [--tab <tab_id>] [--op-id <op_id>] --json
grid plan report <KEY> (--pass | --hold) [evidence-or-reason] [--evidence <text>] [--missing <check>...] [--project <project-id>] [--tab <tab_id>] [--op-id <op_id>] --json
grid plan retry <KEY> [--worktree-mode <resume|fresh>] [--hint "<guidance>"] [--clone] [--clone-url <url>] [--group <g>] [--op-id <op_id>] [--project <project-id>] --json
grid plan worktree cleanup <KEY> [--project <project-id>] [--op-id <op_id>] --json
grid plan preflight <KEY> [--project <project-id>] --json
grid plan chart <KEY> [--project <project-id>] --json
grid plan policy <project-id> [--authority <explore|build|deliver>] [--merge-mode <mode>] [--review-cap <n>] [--base-branch <branch>] [--default-mode <mode>] [--default-repo <repo>] [--owner-host <host>] [--preview] [--dry-run] --json

# Handoff results, fog proposals & low-level graph edits
grid plan result <KEY> "<summary>" --json
grid plan propose <project-id> --title "<title>" [--mode <mode>] [--kind <kind>] [--repo <repo>] [--parent <KEY>] [--desc "<text>"] [--blocks <KEY>] [--blocked-by <KEY>] --json
grid plan issue show <KEY> --json
grid plan issue create <project-id> --title "<title>" [--mode <mode>] [--kind <kind>] [--repo <repo>] [--state <state>] [--parent <KEY>] [--desc "<text>"] --json
grid plan issue mode <KEY> <fab|code|agent|operator|human> [--project <project-id>] --json
grid plan issue state <KEY> <state> --json
grid plan issue comment <KEY> "<text>" --json
grid plan issue block <BLOCKER_KEY> <BLOCKED_KEY> --json
grid plan issue unblock <BLOCKER_KEY> <BLOCKED_KEY> --json
grid plan issue duplicate <SOURCE_KEY> <CANONICAL_KEY> [--reason <text>] [--no-preserve-links] [--dry-run] --json
grid plan issue supersede <OLD_KEY> <REPLACEMENT_KEY> [--reason <text>] [--no-preserve-links] [--dry-run] --json
grid plan issue relate <KEY_A> <KEY_B> [--dry-run] --json
grid plan issue unrelate <KEY_A> <KEY_B> [--dry-run] --json
grid plan map update <project-id> --decision <KEY> --gist "<one line>" --json
```

## Plan Tabs, Settings Tab, handoff & gotchas

- **First-class Plan & Settings Tabs:** Open a Plan inside the host Workspace as a read-many `kind: plan` Tab (`grid tab create --kind plan --project <org:project> --json`, sidebar Plans, Pane `+ → Plan`, or `⌘K` **Open Plan Tab**) with independent per-Tab pan/zoom/filters; closing one or all Plan Tabs never stops `plan_bindings`, scheduler ticks, or the bound Plan Operator Tab. Share a Plan Tab with its canonical `https://<fqdn>[:port]/tab_<12>` link (`grid tab url <tab_id>`). Manage Linear accounts in **Settings Tab → Hosts → Connections → Linear accounts** (`⌘,` or `grid tab create --kind settings --section hosts --json`). Over MCP: `skill_topic(topic: "plan")`.
- **Multi-plan host bindings & deliberate handoff:** `grid plan bind <org:project>` and `grid plan unbind <org:project>` mutate host plan bindings independently on the singleton `host_<12>` Workspace (and bare `grid plan bindings` lists all bound plans and issue links). `grid plan tick` skips foreign-owned plans (`skipped: true`, exit `0`). Deliberate execution-host handoff requires zero active workers for *that* plan (sibling plans on the same `host_<12>` stay active), best-effort unbinds the prior host, and never fails over automatically on disconnect or timeout.
- **Disconnect & start-once reconciliation:** While disconnected from a host, Plan Tabs preserve their last snapshot with a stale banner and disable handoff; on reconnect `Grid.app` reconciles `GET /api/plans/{id}` and pending `op_id` receipts (`GET /api/grid/ops/{opId}` — also inspectable from the CLI via hidden `grid op <op_id> --json`), and `gridd` reconciles committed ops/Tabs/worktrees before any retry so each attempt starts once.
- **Gotchas:** `grid plan clear` requires a TTY (scripts use `inbox --json` + `answer`/`reject`). `grid plan show`/`frontier` attach `explanation` (`why`, `next_to_run`) on every issue. Exit codes: `0` success, `1` operational error, `2` usage error.
