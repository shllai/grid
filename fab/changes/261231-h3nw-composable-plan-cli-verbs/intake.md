# Intake: Composable grid plan CLI verbs

**Change**: 261231-h3nw-composable-plan-cli-verbs
**Created**: 2026-12-31

## Origin

Initiated from Linear issue **SHL-190** on plan **Grid Pages** (`960a9fcf1722`, policy `authority: deliver`, `merge_mode: merge-auto`, `base_branch: main`), immediately downstream of **SHL-189** (PR #23, `261231-7ih7-default-linear-states-milestones-related`), which established default Linear workflow states only, derived Needs You & In Review, read-side native Project Milestones (`PlanGraph.Milestones`, `Issue.MilestoneID`/`MilestoneName`), and read-side symmetric `related` links (`Issue.Related`, `Issue.RelatedRelationIDs`).

> ## Issue Brief: SHL-190 — Composable grid plan CLI verbs (project create, milestone, duplicate/supersede, relate)
> - Kind: `build`
> - Repo: `grid`
> - Issue URL: https://linear.app/shllai/issue/SHL-190/composable-grid-plan-cli-verbs-project-create-milestone
>
> Close the Linear planning workflow gaps identified in the 18-to-12 backlog consolidation using the simple composable CLI approach per SHL-150:
>
> * Add `grid plan project create`, `grid plan milestone create|list|assign`, `grid plan issue duplicate|supersede`, and `grid plan issue relate|unrelate`.
> * Support `--dry-run` and `--json` on every mutating verb and explicitly print the targeted Linear account, team, and project before mutating.
> * Keep planning edits strictly separate from dispatch; update `grid skill plan` to document the new verbs.
>
> **Completion test:** Go CLI unit tests + `just demo` CLI transcript exercising project/milestone creation, duplicate consolidation preserving source links, and `relate`.
>
> **In this PR** — Keep the plan spec and grid skill plan examples in sync with the new verbs.

## Why

1. **Concrete planning workflow gaps:** During the 18-to-12 backlog consolidation, operators and agents could inspect plans (`grid plan show`), create issues (`grid plan issue create`), and manage `blocks` edges (`grid plan issue block|unblock`), but had to leave the CLI and edit Linear manually to create a new Linear Project, create/list/assign native Project Milestones, consolidate duplicate or superseded issues without losing source links/context, or wire/remove non-blocking `related` links.
2. **Risk of blind mutations across multi-account Linear setups:** Grid supports multi-org Linear credentials (`linear-accounts.json` + `MultiHostCache`). Without `--dry-run` previews and explicit pre-mutation display of the resolved Linear account, team, and project, agents or humans running planning verbs risk mutating the wrong org, team, or project.
3. **Why composable verbs over monolithic commands (per SHL-150):** Small, single-purpose, idempotent CLI verbs (`project create`, `milestone create|list|assign`, `issue duplicate|supersede`, `issue relate|unrelate`) compose cleanly in scripts and agent workflows, keep each mutation boundary explicit (Toolkit CLI Principle #5), and remain strictly separate from execution/dispatch (`grid plan tick`, `HostLoop`, `operator/host.wake`, workspace bindings) so backlog grooming never unexpectedly spawns workers or mutates `state.db`.

## What Changes

### 1. Linear Client & Router Extensions (`app/backend/internal/linear/`)

#### 1.1 Extended Issue Target & Duplicate-Relation Metadata (`types.go`, `client.go`)
- Extend `linear.Issue` with optional `omitempty` fields populated from GraphQL when present (fully backwards-compatible with existing fixtures that omit them):
  - `TeamName string` (`json:"team_name,omitempty"`)
  - `ProjectID string` (`json:"project_id,omitempty"`)
  - `ProjectSlug string` (`json:"project_slug,omitempty"`)
  - `ProjectName string` (`json:"project_name,omitempty"`)
  - `DuplicateRelationIDs []RelationRef` (`json:"duplicate_relations,omitempty"`)
- Extend `rawIssue` and `GetIssue` (plus `fetchProjectIssuesPage`, `CreateIssue`, `UpdateIssueState`) to select:
  - `team { id key name }`
  - `project { id slugId name }`
- In `rawIssue.toIssue()`, parse `type == "duplicate"` (case-insensitive) from `relations` into `Issue.DuplicateRelationIDs` while keeping `Blocks`/`BlockedBy`/`BlockRelationIDs` and `Related`/`RelatedRelationIDs` strictly isolated (SHL-189 invariant).

#### 1.2 New `linear.Client` Methods (`client.go`, `types.go`, `router.go`)
- `TargetContext` struct shared across `linear`, `api`, `gridclient`, and `cmd/grid`:
  ```go
  type TargetContext struct {
      Account     string `json:"account,omitempty"`
      OrgName     string `json:"org_name,omitempty"`
      TeamKey     string `json:"team_key,omitempty"`
      TeamName    string `json:"team_name,omitempty"`
      ProjectSlug string `json:"project_slug,omitempty"`
      ProjectName string `json:"project_name,omitempty"`
  }
  ```
- `CreateProjectInput` & `Client.CreateProject(ctx context.Context, in CreateProjectInput) (Project, error)`:
  - `CreateProjectInput{ Name string, TeamIDs []string, Description string, Content string, StatusID string, LabelIDs []string }`
  - GraphQL `projectCreate(input: ProjectCreateInput!)` selecting `id name slugId state description content url updatedAt status { id name type } teams { nodes { id key name } } labels(first: 20) { nodes { id name color } }`.
  - Hydrates `Project.Policy` via `ParseProjectPolicy(content)`.
  - Helper `Client.ResolveProjectStatusID(ctx context.Context, statusType ProjectStatusType) (string, error)` factoring the status-lookup logic already inside `UpdateProjectStatus`.
- `Client.ListProjectMilestones(ctx context.Context, projectIDOrSlug string) (Project, []ProjectMilestone, error)`:
  - Reuses `lookupProject(ctx, projectIDOrSlug, false, true)` which already fetches `projectMilestones(first: 50)` and sorts deterministically by `(SortOrder, Name, ID)`.
- `CreateProjectMilestoneInput` & `Client.CreateProjectMilestone(ctx context.Context, in CreateProjectMilestoneInput) (ProjectMilestone, error)`:
  - `CreateProjectMilestoneInput{ ProjectID string, Name string, Description string, TargetDate string, SortOrder *float64 }`
  - GraphQL `projectMilestoneCreate(input: ProjectMilestoneCreateInput!)` selecting `id name description targetDate sortOrder`.
- `Client.UpdateIssueMilestone(ctx context.Context, issueID string, milestoneID *string) (Issue, error)`:
  - GraphQL `issueUpdate(id: $id, input: $input)` with `input["projectMilestoneId"] = nil` (when `milestoneID == nil` or `*milestoneID == ""`) or `*milestoneID`, returning hydrated `Issue` including `projectMilestone { id name }`, `team { id key name }`, and `project { id slugId name }`.
- Issue relations (`client.go`):
  - Factor shared `createIssueRelation(ctx, issueID, relatedIssueID, relType string) (string, error)` used by:
    - `CreateBlockRelation(ctx, issueID, relatedIssueID)` (`type: "blocks"`)
    - `CreateRelatedRelation(ctx, issueID, relatedIssueID)` (`type: "related"`)
    - `CreateDuplicateRelation(ctx, issueID, relatedIssueID)` (`type: "duplicate"`)
- Add the new methods (`CreateProject`, `ResolveProjectStatusID`, `ListProjectLabels`, `EnsureProjectLabel`, `ListProjectMilestones`, `CreateProjectMilestone`, `UpdateIssueMilestone`, `CreateRelatedRelation`, `CreateDuplicateRelation`) to `linear.RouterClient` and forward them on `*RoutedAccountClient`.

#### 1.3 Single-Sourced Consolidation & Link-Preservation Helpers (`app/backend/internal/linear/consolidate.go`)
- `ExtractURLs(texts ...string) []string`: extracts deduplicated `http://` and `https://` URLs in first-seen order from Markdown/plain text, trimming trailing closing punctuation (`)`, `]`, `>`, `.`, `,`, `;`, `'`, `"`).
- `FormatConsolidationTargetComment(mode, sourceKey, sourceURL, sourceTitle, reason string, preservedLinks []string, blocks, blockedBy, related []string) string`:
  - For `duplicate`: heading line `Consolidated duplicate [<SOURCE_KEY>](<source_url>): <source_title>`
  - For `supersede`: heading line `Superseded [<OLD_KEY>](<old_url>): <old_title>`
  - Appends `- Reason: <reason>` when non-empty.
  - Appends `- Preserved links:` bullet list with every extracted URL from source description + comments not already present in the target issue's description or comments (plus the source issue's own URL in the heading link).
  - Appends `- Source relations:` summary when source had any `blocks`, `blocked_by`, or `related` keys (without silently rewiring `blocks` edges, preventing accidental DAG corruption/cycles).
- `FormatConsolidationSourceComment(mode, targetKey, targetURL, targetTitle, reason string) string`:
  - For `duplicate`: `Duplicate of [<CANONICAL_KEY>](<canonical_url>): <canonical_title>` (+ optional `- Reason: <reason>`).
  - For `supersede`: `Superseded by [<REPLACEMENT_KEY>](<replacement_url>): <replacement_title>` (+ optional `- Reason: <reason>`).
- `HasCommentPrefix(comments []Comment, prefix string) (Comment, bool)`: checks existing comments for idempotent retries so re-running after a partial failure never posts duplicate consolidation or audit comments.

### 2. Server HTTP API (`app/backend/api/`) & Client (`app/backend/internal/gridclient/plan.go`)

All mutating endpoints use `POST` (Constitution IX), enforce `maxPlanBodyBytes` (64 KiB) + strict JSON decoding (`decodePlanBody`), support `"dry_run": true`, validate inputs fail-closed, acquire per-project/issue locks, invalidate `MultiHostCache` and broadcast `event: plans` ONLY on `!dry_run && changed`, and **NEVER** write to `state.db`, **NEVER** write `operator/host.wake`, and **NEVER** invoke `wakeBoundWorkspaces` or `Tick`.

| Route | Purpose |
|---|---|
| `POST /api/plans/projects/create` | Resolve org account & team, optionally validate policy/status and ensure `plan` label (live only), create Linear Project (or preview on `dry_run: true`). Invalidates project list cache + `NotifyPlansChanged` when live. |
| `GET /api/plans/{id}/milestones` | Return `{ target, project_slug, project_name, milestones }` sorted by `(SortOrder, Name, ID)`. |
| `POST /api/plans/{id}/milestones/create` | Resolve project & existing milestones; idempotent on case-insensitive name match (`created: false`); create milestone via `projectMilestoneCreate` (or preview on `dry_run: true`). |
| `POST /api/plans/{id}/milestones/assign` | Resolve project (`{id}` may be `_` to infer from issues' own project, failing closed if issues span multiple projects or have none), pre-resolve all issue keys and milestone (by ID or case-insensitive exact name, or `clear: true`), then call `UpdateIssueMilestone` for issues whose `MilestoneID` differs (or preview on `dry_run: true`). |
| `POST /api/plans/{id}/issues/{key}/duplicate` | Resolve source `<key>` & canonical `target` issue + source team schema (`Duplicate` preferred, fallback `Canceled` per SHL-189 default-states rule). On live run (crash-safe idempotent order): (1) post link-preserving consolidation comment on canonical unless `no_preserve_links`, (2) wire `duplicate` relation `source -> canonical`, (3) post audit comment on source, (4) transition source to `Duplicate`/`Canceled`. Returns `warnings` if source blocks other issues. |
| `POST /api/plans/{id}/issues/{key}/supersede` | Resolve old `<key>` & replacement `target` issue + old team schema (`Canceled`). On live run (crash-safe idempotent order): (1) post link-preserving consolidation comment on replacement unless `no_preserve_links`, (2) wire symmetric `related` relation `old <-> replacement`, (3) post audit comment on old, (4) transition old to `Canceled`. Returns `warnings` if old blocks other issues. |
| `POST /api/plans/{id}/issues/{key}/relate` | Resolve `<key>` and `target`; idempotent if already in `Related`; call `CreateRelatedRelation` (or preview on `dry_run: true`). |
| `POST /api/plans/{id}/issues/{key}/unrelate` | Resolve `<key>` and `target`; find all matching forward/inverse `RelatedRelationIDs` for `target`; idempotent (`changed: false`, `removed: false`) if none exist; delete matching relation IDs (or preview on `dry_run: true`). |

Add matching request/response structs and methods in `app/backend/internal/gridclient/plan.go`.

### 3. Composable CLI Verbs (`app/backend/cmd/grid/`)

Place the new verb families in focused files (`plan_project.go`, `plan_milestone.go`, `plan_issue_planning.go`) registered under `newPlanCmd()` and `newPlanIssueCmd()` in `plan.go`.

#### 3.1 Routing: Daemon-First + Direct Linear Fallback
Mirror `linkOrUnlinkPlanDaemonFirst` / `canFallbackPlanLinkDirect`:
- Try `resolveGridClient(cmd)` against `gridd` `/api/plans/*` first so live UI viewers get immediate `MultiHostCache` invalidation and `event: plans`.
- When `gridd` is unreachable (`gridclient.ErrKindUnreachable`) AND neither `--host` was explicitly set nor `startedAsMCPToolChild || mcp.IsToolChild(cmd.Context())`, fall back directly to Linear via `planAccountStore()` / `planAccountRouter()` (`planEndpoint`). This keeps pure Linear planning verbs functional standalone and enables `just demo` CLI transcripts against a fake Linear GraphQL server without touching `state.db` or `operator/host.wake`.
- When `--host` is set or running inside an MCP tool child, fail closed on unreachable `gridd` (no silent local fallback).

#### 3.2 Pre-Mutation Target Printing & `--dry-run` / `--json` Contract
Every mutating verb (`project create`, `milestone create`, `milestone assign`, `issue duplicate`, `issue supersede`, `issue relate`, `issue unrelate`) MUST:
- Accept `--dry-run` and `--json` (plus `--account <org>`).
- Resolve `linear.TargetContext{Account, OrgName, TeamKey, TeamName, ProjectSlug, ProjectName}` before any write.
- In human mode (`!asJSON`), explicitly print the resolved target line to stderr via `sink.Notef` **before** executing the mutation (and before printing the dry-run preview):
  ```text
  target: account=shllai (Shll AI) · team=SHL (Shll) · project=Grid Pages (960a9fcf1722)
  ```
  (with `project=<name> (new)` for `project create` prior to creation, and `(none)` if an issue is unassigned to a project).
- Under `--json`, emit zero stderr chatter on success and a single clean JSON envelope on stdout containing `result.target`, `result.dry_run`, and (on `--dry-run`) `result.planned_actions`.
- Exit codes follow the toolkit contract: `0` success, `1` operational error, `2` usage/validation error (e.g. missing required flag, invalid date, self-target issue key, ambiguous org/team, mutually exclusive `--milestone`/`--clear`).

#### 3.3 Command Surface & Flags

```sh
# Project creation
grid plan project create --name <name> [--team <TEAM_KEY>] \
  [--desc <text | ->] [--content <markdown | ->] \
  [--status <backlog|planned|started|paused|completed|canceled>] \
  [--authority <explore|build|deliver>] [--merge-mode <mode>] [--review-cap <n>] \
  [--default-repo <repo>] [--base-branch <branch>] [--no-link] \
  [--account <org>] [--dry-run] [--json]

# Native Project Milestones
grid plan milestone list [<project-id-or-url>] [-L <ws>] [--workspace <ws>] [--account <org>] [--json]
grid plan milestone create [<project-id-or-url>] --name <name> \
  [--desc <text | ->] [--target-date <YYYY-MM-DD>] [--sort-order <float>] \
  [-L <ws>] [--workspace <ws>] [--account <org>] [--dry-run] [--json]
grid plan milestone assign <issue-key>... (--milestone <name-or-id> | --clear) \
  [--project <project-id-or-url>] [-L <ws>] [--workspace <ws>] [--account <org>] [--dry-run] [--json]

# Backlog consolidation & non-blocking context relations
grid plan issue duplicate <source-key> <canonical-key> \
  [--reason <text | ->] [--no-preserve-links] [--account <org>] [--dry-run] [--json]
grid plan issue supersede <old-key> <replacement-key> \
  [--reason <text | ->] [--no-preserve-links] [--account <org>] [--dry-run] [--json]
grid plan issue relate <issue-a> <issue-b> [--account <org>] [--dry-run] [--json]
grid plan issue unrelate <issue-a> <issue-b> [--account <org>] [--dry-run] [--json]
```

Also enhance `grid plan issue show <KEY>` human output (if milestone or related links are present) to display `Milestone: <name>` and `Related: <keys>` so CLI users and the `just demo` transcript can directly verify milestone assignment and `related` links!

### 4. Spec & `grid skill plan` Documentation Sync (In This PR)

- **`docs/specs/plan-to-plan/spec-plan-machine.md`**: Update § 7.2 CLI command table (and § 4/5 planning notes) with all new verbs, `--dry-run` / `--json` / pre-mutation target printing, source-link preservation on `duplicate`/`supersede`, and strict planning-vs-dispatch separation.
- **`docs/site/skill/plan.md`** + **`app/backend/cmd/grid/skill/plan.md`** (synced byte-identical via `scripts/sync-skill.sh`):
  - Document the new composable planning verbs (`project create`, `milestone create|list|assign`, `issue duplicate|supersede`, `issue relate|unrelate`) in both the drafting/consolidation workflow and the CLI reference section, noting `--dry-run`, pre-mutation target printing, and separation from dispatch.
  - Keep total line count strictly ≤ 250 lines (`TestSkillTopicsWithinLineBudget`; currently 175 lines).
  - Ensure every fenced command and flag resolves cleanly against `newRootCmd()` (`TestSkillTopicCommandsResolve`) and extend `TestPlanTopicRules` in `app/backend/cmd/grid/skill_test.go`.

### 5. Verification & PR Evidence (`just demo`)

- **Go unit tests** (`just test-backend-race`, `just lint`):
  - `app/backend/internal/linear/` — GraphQL tests for `CreateProject`, `ListProjectMilestones`, `CreateProjectMilestone`, `UpdateIssueMilestone`, `CreateRelatedRelation`, `CreateDuplicateRelation`, `rawIssue` project/team/duplicate parsing, `ExtractURLs` & consolidation comment formatting/idempotency.
  - `app/backend/api/` — HTTP handler tests for all 8 new `/api/plans/*` routes covering validation (`400`), `--dry-run` zero-mutation guarantees, cache invalidation + `event: plans`, zero `wakeBoundWorkspaces` / zero `Tick` calls, `Duplicate`→`Canceled` fallback, symmetric `unrelate`, and batch `milestone assign`.
  - `app/backend/cmd/grid/` — CLI tests covering every verb in human, `--dry-run`, and `--json` modes, explicit pre-mutation `target: account=... · team=... · project=...` output, daemon-first + direct fallback + `--host`/MCP fail-closed, `TestSkillTopicsMatchCanonical`, `TestSkillTopicsWithinLineBudget`, `TestSkillTopicCommandsResolve`, `TestPlanTopicRules`, and `help_dump_test.go`.
- **CLI demo transcript** (`just demo plan-composable-verbs --before main`):
  - Add `app/backend/tests/demo/plan-composable-verbs.demo` and fake Linear GraphQL server `app/backend/tests/demo/plan-composable-verbs-linear.py` exercising:
    1. `grid plan project create` (`--dry-run` preview + live create with target printing and `--json`)
    2. `grid plan milestone create` + `grid plan milestone list` + `grid plan milestone assign`
    3. `grid plan issue duplicate` preserving source issue link & URLs from description/comments on the canonical issue (and `grid plan issue supersede`)
    4. `grid plan issue relate`, `grid plan issue show` verifying milestone + related links, and `grid plan issue unrelate`

## Affected Memory

- `hexokit/plan-machine`: (modify) Document composable Linear planning CLI verbs (`project create`, `milestone create|list|assign`, `issue duplicate|supersede`, `issue relate|unrelate`), daemon-first + direct Linear fallback, `--dry-run`/`--json`/pre-mutation target printing, source-link preservation, and strict separation from dispatch.
- `hexokit/api-and-sockets`: (modify) Document the new `/api/plans/projects/create`, `/api/plans/{id}/milestones*`, and `/api/plans/{id}/issues/{key}/duplicate|supersede|relate|unrelate` HTTP routes.

## Impact

- `app/backend/internal/linear/` (`types.go`, `client.go`, `router.go`, new `consolidate.go`, `*_test.go`)
- `app/backend/api/` (`router.go`, `plans.go`, new `plans_planning.go`, `plans_planning_test.go`)
- `app/backend/internal/gridclient/` (`plan.go`, `client_test.go` / `sole_writer_test.go`)
- `app/backend/cmd/grid/` (`plan.go`, new `plan_project.go`, `plan_milestone.go`, `plan_issue_planning.go`, `plan_planning_verbs_test.go`, `skill/plan.md`, `skill_test.go`)
- `app/backend/tests/demo/` (`plan-composable-verbs.demo`, `plan-composable-verbs-linear.py`)
- `docs/site/skill/plan.md`
- `docs/specs/plan-to-plan/spec-plan-machine.md`
- No frontend UI changes, no SQLite `state.db` schema changes, no `planmachine.Tick` or `HostLoop` behavior changes.

## Open Questions

None — all verb names, flag shapes, Linear GraphQL operations, default-state compatibility rules (from SHL-189), and daemon-first/direct-fallback patterns are determined by the issue brief, toolkit standards, and existing codebase conventions.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Route new pure-Linear planning verbs daemon-first via `/api/plans/*` with direct Linear fallback when local `gridd` is unreachable (disabled under `--host` and MCP tool child) | Mirrors existing `grid plan link`/`unlink` (`linkOrUnlinkPlanDaemonFirst`); preserves sole-writer `state.db` invariants, broadcasts `event: plans` when `gridd` is running, and enables standalone CLI + `just demo` against fake Linear | S:80 R:80 A:90 D:80 |
| 2 | Confident | `grid plan milestone assign` takes positional `<issue-key>...` with `--milestone <name-or-id>` or `--clear` (mutually exclusive) | Eliminates positional ambiguity when milestone names resemble issue keys (e.g. `M-1`), naturally supports batching multiple issues, and provides clean `--clear` unassignment | S:65 R:85 A:85 D:70 |
| 3 | Confident | `grid plan project create` attaches the workspace `plan` project label by default (`--no-link` opts out), degrading non-fatally if label permissions are absent | Matches `grid plan bind` auto-labeling so newly created Grid plans immediately surface in `grid plan list` and the sidebar while remaining non-fatal under restricted scopes | S:60 R:85 A:85 D:75 |
| 4 | Certain | `issue duplicate` uses Linear `duplicate` relation and transitions source to `Duplicate` (falling back to `Canceled` on default teams without `Duplicate`); `issue supersede` uses symmetric `related` relation and transitions old issue to `Canceled` | Directly preserves SHL-189's default-Linear-states-only invariant (`FindStateID(StateDuplicate)` returns false without type fallback when absent) and keeps `related` isolated from `blocks` | S:80 R:85 A:95 D:85 |
| 5 | Confident | Source-link preservation in `duplicate`/`supersede` posts an idempotent consolidation comment on the canonical/replacement issue recording the source link, deduplicated `http(s)` URLs from source description/comments, and source relation summary without auto-rewiring `blocks` edges | Preserves all source links and audit context for backlog consolidation while avoiding silent DAG corruption or cycles; returns warnings when source currently blocks downstream issues | S:75 R:80 A:85 D:75 |
| 6 | Certain | Print `target: account=... · team=... · project=...` to stderr (`sink.Notef`) before mutating in human mode and carry structured `result.target` in `--json` envelopes with empty stderr on success | Satisfies explicit pre-mutation target visibility alongside Toolkit CLI Principle #2 ("stdout is data, stderr is diagnostics") and `output.go`'s single JSON envelope contract | S:75 R:90 A:90 D:80 |
| 7 | Certain | Planning verbs never call `wakeBoundWorkspaces`, `Tick`, or `HostLoop`, and never write `state.db` or `operator/host.wake` | Explicitly mandated by SHL-190 ("Keep planning edits strictly separate from dispatch") and Constitution II sole-writer boundaries | S:95 R:95 A:95 D:95 |
| 8 | Certain | Keep `docs/site/skill/plan.md` and `app/backend/cmd/grid/skill/plan.md` byte-identical (≤250 lines) via `scripts/sync-skill.sh` and sync `docs/specs/plan-to-plan/spec-plan-machine.md` | Enforced by `TestSkillTopicsMatchCanonical`, `TestSkillTopicsWithinLineBudget`, `TestSkillTopicCommandsResolve`, and SHL-190 "In this PR" requirement | S:95 R:95 A:100 D:100 |

8 assumptions (5 certain, 3 confident, 0 tentative, 0 unresolved).
