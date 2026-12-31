# Plan: Composable grid plan CLI verbs

**Change**: 261231-h3nw-composable-plan-cli-verbs
**Intake**: `intake.md`

## Requirements

### Linear Client & Consolidation Helpers (`internal/linear`)

#### R1: Linear GraphQL Project, Milestone, and Issue Relation Primitives
`internal/linear.Client` MUST expose bounded GraphQL primitives for creating projects (`CreateProject`, `ResolveProjectStatusID`), listing/creating project milestones (`ListProjectMilestones`, `CreateProjectMilestone`), assigning/clearing an issue's milestone (`UpdateIssueMilestone`), and creating `related`/`duplicate` issue relations (`CreateRelatedRelation`, `CreateDuplicateRelation`, sharing an internal helper with `CreateBlockRelation`). `rawIssue` and `Issue` MUST additively carry `TeamName`, `ProjectID`, `ProjectSlug`, `ProjectName`, and `DuplicateRelationIDs` (`omitempty`) while keeping `Blocks`/`BlockedBy`/`BlockRelationIDs` and `Related`/`RelatedRelationIDs` strictly isolated. `linear.RouterClient` and `*RoutedAccountClient` MUST expose all new methods.

- **GIVEN** a Linear team and project status type
- **WHEN** `CreateProject` is called with `Name`, `TeamIDs`, optional `Description`, `Content`, `StatusID`, and `LabelIDs`
- **THEN** Linear `projectCreate` is invoked with those fields and returns a hydrated `Project` with parsed `Policy`
- **AND** `ListProjectMilestones` returns milestones sorted deterministically by `(SortOrder, Name, ID)`
- **AND** `UpdateIssueMilestone` sets `projectMilestoneId` (or JSON `null` when clearing) and returns the hydrated `Issue` with `TeamName`, `ProjectID`, `ProjectSlug`, `ProjectName`, and `MilestoneID`/`MilestoneName`

#### R2: Single-Sourced Source-Link Extraction and Idempotent Consolidation Comments
`internal/linear` (`consolidate.go`) MUST provide `TargetContext`, `ExtractURLs(texts ...string) []string`, `FormatConsolidationTargetComment`, `FormatConsolidationSourceComment`, and `HasCommentPrefix` so daemon HTTP handlers and direct CLI fallback produce identical, retry-safe consolidation comments preserving source issue links, deduplicated `http(s)` URLs from source descriptions/comments not already present on the target, and source relation summaries without auto-rewiring `blocks` edges.

- **GIVEN** a source issue whose description and comments contain `https://` links (including Markdown links with trailing `)`) and `blocks`/`related` relations
- **WHEN** `ExtractURLs` and `FormatConsolidationTargetComment` run for `duplicate` or `supersede`
- **THEN** trailing punctuation is stripped, URLs already present on the target issue are omitted, and the resulting comment links to the source issue URL and lists preserved links and source relations
- **AND** `HasCommentPrefix` detects an already-posted consolidation or audit comment so retrying the verb posts zero duplicate comments

### Server HTTP API & Thin Client (`api/`, `internal/gridclient/`)

#### R3: Uniform POST Planning Routes Separated Strictly From Dispatch
`api.Server` MUST register the following routes with `maxPlanBodyBytes` (64 KiB) body caps, strict JSON decoding, per-project/issue locking, `dry_run` support, and `POST`-only mutations (Constitution IX):
- `POST /api/plans/projects/create`
- `GET /api/plans/{id}/milestones`
- `POST /api/plans/{id}/milestones/create`
- `POST /api/plans/{id}/milestones/assign`
- `POST /api/plans/{id}/issues/{key}/duplicate`
- `POST /api/plans/{id}/issues/{key}/supersede`
- `POST /api/plans/{id}/issues/{key}/relate`
- `POST /api/plans/{id}/issues/{key}/unrelate`

On live mutations (`!dry_run && changed`), handlers MUST invalidate `MultiHostCache` and broadcast `event: plans`. Handlers MUST NOT write `state.db`, MUST NOT write `operator/host.wake`, and MUST NOT invoke `wakeBoundWorkspaces` or `planmachine.Tick`. `internal/gridclient` MUST provide typed request/response methods for every route.

- **GIVEN** a bound workspace with a running `HostLoop` / `planKicker`
- **WHEN** any planning route runs (live or with `dry_run: true`)
- **THEN** `dry_run: true` issues zero Linear GraphQL mutations, zero cache invalidations, and zero `event: plans` broadcasts
- **AND** a live mutation invalidates cache and broadcasts `event: plans` while issuing zero `wakeBoundWorkspaces` calls, zero `operator/host.wake` writes, and zero `state.db` writes

### Composable CLI Verbs (`cmd/grid/`)

#### R4: Shared Pre-Mutation Target Printing, `--dry-run`, `--json`, and Daemon-First / Direct Fallback
Every new mutating verb (`project create`, `milestone create`, `milestone assign`, `issue duplicate`, `issue supersede`, `issue relate`, `issue unrelate`) MUST support `--dry-run`, `--json`, and `--account <org>`, resolve `linear.TargetContext{Account, OrgName, TeamKey, TeamName, ProjectSlug, ProjectName}` before mutating, explicitly print `target: account=<...> · team=<...> · project=<...>` to stderr (`sink.Notef`) before mutating in human mode, and emit a clean single JSON envelope containing `result.target`, `result.dry_run`, and `result.planned_actions` (when dry-run) with empty stderr on success under `--json`. All new verbs MUST route daemon-first through `internal/gridclient` and fall back directly to Linear ONLY when local `gridd` is unreachable (`ErrKindUnreachable`) and neither `--host` nor MCP tool-child isolation is active.

- **GIVEN** a connected Linear account (or multiple accounts requiring `--account`)
- **WHEN** any mutating verb runs in human mode without `--quiet`
- **THEN** stderr prints `target: account=... · team=... · project=...` before executing the mutation
- **AND** under `--dry-run`, zero Linear mutations occur and stdout lists the planned actions (or JSON `dry_run: true` + `planned_actions`)
- **AND** when `--host` is passed or `GRID_MCP_TOOL_CHILD=1` is active and `gridd` is unreachable, the command fails closed (exit `1`) with zero direct Linear calls

#### R5: `grid plan project create`
`grid plan project create --name <name> [--team <KEY>] [--desc <text|->] [--content <md|->] [--status <type>] [--authority <preset>] [--merge-mode <mode>] [--review-cap <n>] [--default-repo <repo>] [--base-branch <branch>] [--no-link] [--account <org>] [--dry-run] [--json]` MUST validate inputs fail-fast (exit `2`), auto-select the sole team or require `--team` when multiple teams exist, merge any supplied policy flags into `content` via `linear.UpdateProjectPolicy`, attach the workspace `plan` project label by default unless `--no-link` is set (non-fatal warning if label permissions are unavailable), and never bind a workspace or trigger dispatch.

- **GIVEN** an authenticated Linear account with one team `SHL`
- **WHEN** `grid plan project create --name "Grid Q1" --authority build --merge-mode merge-auto --dry-run` runs, followed by the live command with `--json`
- **THEN** `--dry-run` prints `target: account=... · team=SHL ... · project=Grid Q1 (new)` and executes zero mutations
- **AND** the live run creates the project with merged `## Policy` and the `plan` label and returns `{ dry_run: false, target, project, linked }`

#### R6: `grid plan milestone list|create|assign`
- `grid plan milestone list [<project-id-or-url>] [-L <ws>] [--workspace <ws>] [--account <org>] [--json]` MUST list native Linear Project Milestones sorted by `(SortOrder, Name, ID)`.
- `grid plan milestone create [<project-id-or-url>] --name <name> [--desc <text|->] [--target-date <YYYY-MM-DD>] [--sort-order <float>] [-L <ws>] [--workspace <ws>] [--account <org>] [--dry-run] [--json]` MUST validate `--name` and optional `YYYY-MM-DD` `--target-date` (exit `2`), be idempotent on case-insensitive existing milestone name (`created: false`), and create the milestone via `projectMilestoneCreate`.
- `grid plan milestone assign <issue-key>... (--milestone <name-or-id> | --clear) [--project <id-or-url>] [-L <ws>] [--workspace <ws>] [--account <org>] [--dry-run] [--json]` MUST require mutually exclusive `--milestone` or `--clear` (exit `2`), pre-validate all issue keys and milestone before mutating any issue, infer the project from the issues when `--project` is omitted (failing closed if issues span multiple projects or have none), and skip unchanged issues idempotently.

- **GIVEN** a Linear project with two issues `DEMO-1` and `DEMO-2`
- **WHEN** `grid plan milestone create <slug> --name "Wave 1" --target-date 2027-01-15` runs twice, followed by `grid plan milestone assign DEMO-1 DEMO-2 --milestone "Wave 1"` and `grid plan milestone list <slug>`
- **THEN** the second `create` returns `created: false` without duplicating the milestone
- **AND** both issues receive the milestone (idempotent on repeat), `--clear` unassigns it, and `milestone list` displays `Wave 1`

#### R7: `grid plan issue duplicate` & `grid plan issue supersede`
- `grid plan issue duplicate <source-key> <canonical-key> [--reason <text|->] [--no-preserve-links] [--account <org>] [--dry-run] [--json]` MUST reject self-duplication (exit `2`), post an idempotent source-link-preserving consolidation comment on `<canonical-key>` (unless `--no-preserve-links`), wire Linear's `duplicate` relation (`source -> canonical`, idempotent), post an idempotent audit comment on `<source-key>`, and transition `<source-key>` to `Duplicate` (falling back to `Canceled` on default Linear teams without a `Duplicate` state per SHL-189).
- `grid plan issue supersede <old-key> <replacement-key> [--reason <text|->] [--no-preserve-links] [--account <org>] [--dry-run] [--json]` MUST reject self-supersede (exit `2`), post an idempotent consolidation comment on `<replacement-key>` (unless `--no-preserve-links`), wire a symmetric non-blocking `related` relation (`old <-> replacement`, idempotent), post an idempotent audit comment on `<old-key>`, and transition `<old-key>` to `Canceled`.
- Both verbs MUST return a warning if the closed source issue currently carries outgoing `blocks` edges, without auto-rewiring those edges.

- **GIVEN** `DEMO-2` with an external spec URL in its description and `DEMO-1` as canonical issue on a default Linear team lacking a `Duplicate` workflow state
- **WHEN** `grid plan issue duplicate DEMO-2 DEMO-1 --reason "Merged into core"` runs
- **THEN** `DEMO-1` receives a consolidation comment linking `DEMO-2` and preserving the spec URL, a `duplicate` relation is created from `DEMO-2` to `DEMO-1`, `DEMO-2` receives the audit comment, and `DEMO-2` transitions to `Canceled`
- **AND** re-running the exact command is idempotent (no duplicate comments or duplicate relations)

#### R8: `grid plan issue relate|unrelate` & `issue show` Parity
- `grid plan issue relate <issue-a> <issue-b> [--account <org>] [--dry-run] [--json]` MUST reject self-relation (exit `2`), be idempotent when already related (`changed: false`), and create a symmetric non-blocking `related` relation (`CreateRelatedRelation`) with zero impact on `blocks`.
- `grid plan issue unrelate <issue-a> <issue-b> [--account <org>] [--dry-run] [--json]` MUST reject self-relation (exit `2`), remove all matching forward and inverse `related` relation IDs regardless of creation direction, and be idempotent when no relation exists (`changed: false`, `removed: false`).
- `grid plan issue show <KEY>` human output MUST display `Milestone: <name>` and `Related: <keys>` when present.

- **GIVEN** issues `DEMO-1` and `DEMO-3`
- **WHEN** `grid plan issue relate DEMO-1 DEMO-3` runs twice, then `grid plan issue show DEMO-1`, then `grid plan issue unrelate DEMO-3 DEMO-1` (reversed direction) runs twice
- **THEN** the first `relate` creates the relation (`changed: true`), the second is a no-op (`changed: false`), `issue show` prints `Related: DEMO-3`, the first reversed `unrelate` removes it (`changed: true`), and the second is a no-op (`changed: false`)

### Documentation, Spec, and PR Evidence

#### R9: Plan Spec, `grid skill plan` Sync, and `just demo` CLI Transcript
- `docs/specs/plan-to-plan/spec-plan-machine.md` MUST document all new verbs, `--dry-run`/`--json`/pre-mutation target printing, source-link preservation, and strict planning-vs-dispatch separation.
- `docs/site/skill/plan.md` and `app/backend/cmd/grid/skill/plan.md` MUST be synced byte-identical via `scripts/sync-skill.sh`, stay ≤ 250 lines (`TestSkillTopicsWithinLineBudget`), pass `TestSkillTopicCommandsResolve`, and be pinned by updated `TestPlanTopicRules` assertions in `app/backend/cmd/grid/skill_test.go`.
- `app/backend/tests/demo/plan-composable-verbs.demo` + `app/backend/tests/demo/plan-composable-verbs-linear.py` MUST run cleanly via `just demo plan-composable-verbs --before main`, exercising project creation, milestone create/list/assign, duplicate consolidation preserving source links, supersede, and relate/unrelate.

- **GIVEN** the updated repository
- **WHEN** `just lint`, `just test-backend-race`, and `just demo plan-composable-verbs --before main` run
- **THEN** all Go tests, skill drift/budget/command-resolution checks, lint checks, and the CLI demo transcript pass cleanly

### Non-Goals

- No frontend UI changes to `/plan/$id` or Clear Queue — SHL-190 is strictly CLI + backend Linear/API + spec/skill documentation.
- No changes to `planmachine.Tick`, `HostLoop`, Autopilot dispatch, or `state.db` schema — planning edits stay strictly separate from dispatch.
- No automatic rewiring of `blocks` DAG edges during `duplicate` or `supersede` — source relations are preserved in the consolidation comment and surfaced as warnings so planners rewire explicitly.

### Design Decisions

#### Daemon-First Planning Routes With Local Direct Linear Fallback
**Decision**: Route `project create`, `milestone list|create|assign`, `issue duplicate|supersede`, and `issue relate|unrelate` daemon-first through `internal/gridclient` to `/api/plans/*`, falling back directly to Linear only on local `ErrKindUnreachable` when neither `--host` nor MCP tool-child isolation is active.
**Why**: Preserves sole-writer `state.db` boundaries (never writing `state.db` or `operator/host.wake` from the CLI), refreshes `MultiHostCache` and broadcasts `event: plans` to live `/plan/$id` viewers when `gridd` is running, and allows standalone offline planning and `just demo` CLI transcripts against fake Linear without a running daemon.
**Rejected**: Daemon-only routing (breaks `just demo` fake-Linear transcripts and standalone planning when `gridd` is stopped) or direct-only routing (leaves `gridd`'s `MultiHostCache` and live `/plan/$id` views stale after CLI planning edits).
*Introduced by*: 261231-h3nw-composable-plan-cli-verbs

#### Explicit `--milestone` / `--clear` Flag on `grid plan milestone assign`
**Decision**: Accept strictly `<issue-key>...` as positional arguments to `grid plan milestone assign` and specify the milestone via mutually exclusive `--milestone <name-or-id>` or `--clear`.
**Why**: Prevents positional ambiguity when a milestone name matches the Linear issue-key pattern (e.g. `M-1`), naturally batches multiple issue keys in one command, and keeps `--clear` unambiguous.
**Rejected**: Positional `<milestone> <issue-key>...` (collides with issue-key-shaped milestone names and complicates `--clear` argument parsing).
*Introduced by*: 261231-h3nw-composable-plan-cli-verbs

#### Preserve Source Links Without Auto-Rewiring `blocks` Edges
**Decision**: `issue duplicate` and `issue supersede` record an idempotent consolidation comment on the canonical/replacement issue containing the source issue link, deduplicated `http(s)` URLs from source description/comments, and source relation summary, and warn when the closed source blocks downstream issues rather than mutating `blocks` edges automatically.
**Why**: Backlog consolidation must never drop referenced specs/mocks/PR links, while silently transferring `blocks` edges across consolidated issues risks introducing cycles or unintended blocking barriers in the execution DAG.
**Rejected**: Closing duplicates without copying links (loses context) or auto-rewiring `blocks` edges onto the canonical issue (can introduce DAG cycles or wrong dependencies).
*Introduced by*: 261231-h3nw-composable-plan-cli-verbs

## Tasks

### Phase 1: Linear Client & Consolidation Primitives

- [x] T001 Extend `app/backend/internal/linear/types.go`, `app/backend/internal/linear/client.go`, and `app/backend/internal/linear/router.go` with `TargetContext`, `Issue` target/duplicate fields (`TeamName`, `ProjectID`, `ProjectSlug`, `ProjectName`, `DuplicateRelationIDs`), `CreateProject`, `ResolveProjectStatusID`, `ListProjectMilestones`, `CreateProjectMilestone`, `UpdateIssueMilestone`, `CreateRelatedRelation`, `CreateDuplicateRelation` (sharing `createIssueRelation` with `CreateBlockRelation`), and `RouterClient`/`RoutedAccountClient` forwarding <!-- R1 -->
- [x] T002 [P] Create `app/backend/internal/linear/consolidate.go` with `ExtractURLs`, `FormatTargetLine`, `FormatConsolidationTargetComment`, `FormatConsolidationSourceComment`, and `HasCommentPrefix` plus unit tests in `app/backend/internal/linear/consolidate_test.go` and GraphQL tests in `app/backend/internal/linear/client_test.go` <!-- R1, R2 --> <!-- rework: add closed-set ConsolidationMode + ParseConsolidationMode with //exhaustive:enforce switches (A-018) and extract shared pure-Linear planning workflows into internal/linear/planning.go to eliminate server/CLI duplication and God functions (A-016, A-017) -->

### Phase 2: Server HTTP API & `internal/gridclient`

- [x] T003 Create `app/backend/api/plans_planning.go` and register the 8 new routes in `app/backend/api/router.go` (`POST /api/plans/projects/create`, `GET /api/plans/{id}/milestones`, `POST /api/plans/{id}/milestones/create`, `POST /api/plans/{id}/milestones/assign`, `POST /api/plans/{id}/issues/{key}/duplicate`, `POST /api/plans/{id}/issues/{key}/supersede`, `POST /api/plans/{id}/issues/{key}/relate`, `POST /api/plans/{id}/issues/{key}/unrelate`) with `dry_run`, cache invalidation + `event: plans`, and zero dispatch/wake/`state.db` side effects <!-- R3 --> <!-- rework: thin wrappers delegating to shared internal/linear/planning.go workflows (A-016, A-017), use linear.ConsolidationMode (A-018), skip slug == "_" in invalidatePlanRefs, enforce explicit project check for unassigned issues in consolidate -->
- [x] T004 Add typed request/response structs and client methods for all 8 planning routes in `app/backend/internal/gridclient/plan.go` <!-- R3 --> <!-- rework: use typed linear.ConsolidationMode in consolidation request/response structs (A-018) -->

### Phase 3: Composable CLI Verbs & Tests

- [x] T005 Create `app/backend/cmd/grid/plan_project.go` implementing shared target-printing & daemon-first/direct-fallback helpers and `grid plan project create` (`--name`, `--team`, `--desc`, `--content`, `--status`, policy flags, `--no-link`, `--account`, `--dry-run`, `--json`) and wire into `newPlanCmd()` in `app/backend/cmd/grid/plan.go` <!-- R4, R5 --> <!-- rework: delegate direct fallback to shared internal/linear/planning.go with onTarget callback and unified error classification (A-016, A-017), unify single-account resolution with planClientForAccount with sorted Orgs -->
- [x] T006 [P] Create `app/backend/cmd/grid/plan_milestone.go` implementing `grid plan milestone list|create|assign` with daemon-first/direct-fallback routing, target printing, `--dry-run`, `--json`, and wire into `newPlanCmd()` in `app/backend/cmd/grid/plan.go` <!-- R4, R6 --> <!-- rework: delegate direct fallback to shared internal/linear/planning.go with onTarget callback (A-016, A-017) -->
- [x] T007 [P] Create `app/backend/cmd/grid/plan_issue_planning.go` implementing `grid plan issue duplicate|supersede|relate|unrelate` with daemon-first/direct-fallback routing, target printing, source-link preservation, `--dry-run`, `--json`, wire into `newPlanIssueCmd()` in `app/backend/cmd/grid/plan.go`, and show `Milestone` and `Related` in `newPlanIssueShowCmd()` <!-- R4, R7, R8 --> <!-- rework: delegate direct fallback to shared internal/linear/planning.go with linear.ConsolidationMode and onTarget callback (A-016, A-017, A-018) -->
- [x] T008 Add comprehensive HTTP tests in `app/backend/api/plans_planning_test.go` and CLI tests in `app/backend/cmd/grid/plan_planning_verbs_test.go` covering every verb, `--dry-run`, `--json`, pre-mutation target printing, source-link preservation, default-team `Duplicate`→`Canceled` fallback, symmetric `relate`/`unrelate`, daemon-first vs direct fallback, `--host`/MCP fail-closed, and zero dispatch/wake calls <!-- R3, R4, R5, R6, R7, R8 --> <!-- rework: verify real hostWakePathFn() path and event: plans broadcast on live vs dry-run calls, plus exit-code parity between daemon and direct fallback -->

### Phase 4: Spec, Skill Sync & CLI Demo Evidence

- [x] T009 Update `docs/specs/plan-to-plan/spec-plan-machine.md`, update `docs/site/skill/plan.md`, sync byte-identical `app/backend/cmd/grid/skill/plan.md` via `scripts/sync-skill.sh` (≤ 250 lines), and update `TestPlanTopicRules` in `app/backend/cmd/grid/skill_test.go` <!-- R9 -->
- [x] T010 Create `app/backend/tests/demo/plan-composable-verbs.demo` and `app/backend/tests/demo/plan-composable-verbs-linear.py`, and run `just lint`, `just test-backend-race`, and `just demo plan-composable-verbs --before main` to verify full end-to-end compliance <!-- R9 -->

## Execution Order

- T001 blocks T003, T004, T005, T006, T007
- T002 can run alongside T001 and blocks T003, T007
- T003 and T004 block T005, T006, T007, T008
- T005, T006, T007 can run in parallel once T001–T004 land (coordinating `plan.go` command registration)
- T008, T009, T010 run after T005–T007

## Acceptance

### Functional Completeness

- [x] A-001 R1: `internal/linear.Client` and `RouterClient` implement `CreateProject`, `ResolveProjectStatusID`, `ListProjectMilestones`, `CreateProjectMilestone`, `UpdateIssueMilestone`, `CreateRelatedRelation`, and `CreateDuplicateRelation`, and `Issue` carries additive `TeamName`, `ProjectID`, `ProjectSlug`, `ProjectName`, and `DuplicateRelationIDs`
- [x] A-002 R2: `internal/linear/consolidate.go` extracts deduplicated `http(s)` URLs without trailing punctuation and formats idempotent consolidation/audit comments shared by server and direct CLI fallback
- [x] A-003 R3: All 8 `/api/plans/*` routes are registered (`POST` for all mutations, `GET` for milestone listing) with matching `internal/gridclient` methods, `dry_run` support, cache invalidation + `event: plans` on live changes, and zero dispatch/wake/`state.db` mutations
- [x] A-004 R4: Every mutating verb supports `--dry-run`, `--json`, and `--account`, prints `target: account=... · team=... · project=...` to stderr before mutating in human mode, emits a clean JSON envelope with `result.target` and empty stderr under `--json`, and routes daemon-first with local direct Linear fallback (fail-closed under `--host` and MCP tool child)
- [x] A-005 R5: `grid plan project create` validates inputs, resolves account and team, merges policy flags into `content`, attaches the `plan` label by default (`--no-link` opts out), and creates (or previews) the Linear Project without binding or dispatching
- [x] A-006 R6: `grid plan milestone list`, `create`, and `assign` work for single and batched issues, validate `YYYY-MM-DD` target dates and mutually exclusive `--milestone`/`--clear`, and are idempotent on repeat runs
- [x] A-007 R7: `grid plan issue duplicate` and `supersede` preserve source issue links and extracted URLs/relations on the canonical/replacement issue, wire `duplicate` vs `related` relations respectively, fall back cleanly from `Duplicate` to `Canceled` on default Linear teams, warn if source blocks other issues, and are retry-safe/idempotent
- [x] A-008 R8: `grid plan issue relate` and `unrelate` manage symmetric non-blocking `related` relations idempotently from either direction without affecting `blocks`, and `grid plan issue show` prints `Milestone` and `Related` when present
- [x] A-009 R9: `docs/specs/plan-to-plan/spec-plan-machine.md` and byte-identical `docs/site/skill/plan.md` / `app/backend/cmd/grid/skill/plan.md` (≤ 250 lines) document all new verbs and pass `TestSkillTopicsMatchCanonical`, `TestSkillTopicsWithinLineBudget`, `TestSkillTopicCommandsResolve`, and `TestPlanTopicRules`

### Behavioral Correctness

- [x] A-010 R3: Planning mutations never call `wakeBoundWorkspaces`, `Tick`, or `HostLoop`, never write `operator/host.wake` or `state.db`, and leave `blocks`/`BlockedBy` isolation from `related` intact
- [x] A-011 R4: `--dry-run` executes zero Linear GraphQL mutations across all 7 mutating verbs on both daemon and direct Linear paths

### Scenario Coverage

- [x] A-012 R9: `just test-backend-race` and `just lint` pass with zero errors/warnings across `internal/linear`, `api`, `internal/gridclient`, and `cmd/grid`
- [x] A-013 R9: `just demo plan-composable-verbs --before main` produces clean Before/After CLI transcripts exercising project creation, milestone create/list/assign, duplicate consolidation preserving source links, supersede, and relate/unrelate

### Edge Cases & Error Handling

- [x] A-014 R4, R5, R6, R7, R8: Usage errors (missing `--name`, invalid `--target-date`, both/neither `--milestone` and `--clear`, self-duplicate/self-supersede/self-relate, ambiguous multi-team/multi-account without `--team`/`--account`, both `--desc -` and `--content -`) fail fast with exit code `2` before any Linear mutation
- [x] A-015 R6, R7: Cross-project `milestone assign` without matching project fails closed before mutating any issue; default Linear teams lacking a `Duplicate` workflow state cleanly fall back to `Canceled` without issuing `workflowStateCreate`

### Code Quality

- [x] A-016 Pattern consistency: New Go code follows `cmd/grid/plan*.go`, `api/plans*.go`, and `internal/linear/` naming, error-wrapping, `outputSink`, and lock conventions with focused files and functions (no God functions >50 lines without clear reason)
- [x] A-017 No unnecessary duplication: Shared `createIssueRelation`, `ResolveProjectStatusID`, `lookupProject`, `consolidate.go` formatting, and `canFallbackPlanDirect` helpers are reused across server and CLI without copy-pasting
- [x] A-018 Closed sets and exhaustive switches: Any enum/closed-set type uses named types with `Parse*` and satisfies `just lint` (`exhaustive`) and `internal/exhaustiveguard`

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

None — this change adds new functionality without making existing code redundant.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Route pure-Linear planning verbs daemon-first via `/api/plans/*` with local direct Linear fallback when `gridd` is unreachable (disabled under `--host` and MCP tool child) | Matches `grid plan link`/`unlink` (`linkOrUnlinkPlanDaemonFirst`), preserves sole-writer `state.db` invariants, refreshes live UI cache when `gridd` runs, and enables standalone CLI + `just demo` | S:80 R:80 A:90 D:80 |
| 2 | Confident | `grid plan milestone assign` uses positional `<issue-key>...` and mutually exclusive `--milestone <name-or-id>` / `--clear` | Prevents ambiguity with issue-key-shaped milestone names (e.g. `M-1`), supports batching, and keeps `--clear` explicit | S:65 R:85 A:85 D:70 |
| 3 | Confident | `grid plan project create` attaches the `plan` project label by default (`--no-link` opts out) with non-fatal degradation on restricted label scopes | Matches `grid plan bind` auto-labeling so new Grid plans appear in `grid plan list` and sidebar immediately | S:60 R:85 A:85 D:75 |
| 4 | Certain | `issue duplicate` prefers `Duplicate` state and falls back to `Canceled` on default Linear teams; `issue supersede` always transitions to `Canceled` and wires symmetric `related` | Preserves SHL-189's zero-custom-workflow-states invariant while matching Linear's native `duplicate` and `related` relation types | S:80 R:85 A:95 D:85 |
| 5 | Confident | Consolidation comments preserve the source issue link, deduplicated `http(s)` URLs from source description/comments, and source relation summary without auto-rewiring `blocks` edges | Preserves full consolidation provenance while avoiding silent DAG cycles or unintended dependencies | S:75 R:80 A:85 D:75 |
| 6 | Certain | Print `target: account=... · team=... · project=...` to stderr (`sink.Notef`) before mutating in human mode and include structured `result.target` in `--json` envelopes with empty stderr on success | Complies with SHL-190 target visibility + Toolkit CLI Principle #2 + `output.go` envelope contract | S:75 R:90 A:90 D:80 |
| 7 | Certain | Planning verbs never trigger `wakeBoundWorkspaces`, `Tick`, or `HostLoop`, and never write `state.db` or `operator/host.wake` | Explicitly required by SHL-190 ("Keep planning edits strictly separate from dispatch") and Constitution II | S:95 R:95 A:95 D:95 |
| 8 | Certain | Sync `docs/site/skill/plan.md` and `app/backend/cmd/grid/skill/plan.md` byte-identical (≤ 250 lines) via `scripts/sync-skill.sh` and update `docs/specs/plan-to-plan/spec-plan-machine.md` | Pinned by `TestSkillTopicsMatchCanonical`, `TestSkillTopicsWithinLineBudget`, `TestSkillTopicCommandsResolve`, and SHL-190 PR contract | S:95 R:95 A:100 D:100 |

8 assumptions (5 certain, 3 confident, 0 tentative).
