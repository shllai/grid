---
type: memory
description: "Announcement read marks and telemetry notice gating, What's New site publication, VAPID key storage and Web Push subscription expiry."
---
# Announcements, release posts and Web Push

**Domain**: grid/platform

## In-app marks

`internal/announce.Registry` supplies release notices. The host's `announcements.json` records first shown and dismissal timestamps, plus read timestamps for posts. `Store.Snapshot` assembles notices, read state and the pending welcome post from one load. The store locks a stable parent across atomic file replacement and keeps up to 64 post marks.

The API accepts POSTs to `/api/announcements/{id}/shown`, `/api/announcements/{id}/dismiss` and `/api/announcements/posts/{id}/read`. Showing a notice differs from dismissing it. The first shown time also matters for the [telemetry grace period](/grid/platform/telemetry.md).

## What's New and Grid Pages

A minor release's page lives in `docs/whats-new/<major.minor>/index.html`. `internal/announce/posts.go` validates the post tree, including shared assets, and caps post bytes at 1,000,000. `cmd/whats-new` (`internal/announce.WritePagesSite`) builds the static Grid Pages root (`https://grid.hexokit.com/`):

- `/` serves a reserved static Grid landing page (`internal/announce/root.html`, no host registrations).
- `/release/` serves the canonical What's New archive (`index.html`), feed (`index.json`), shared assets (`_shared/`), and published post folders. The frontend consumes `WHATS_NEW_BASE = "https://grid.hexokit.com/release/"` (`app/frontend/src/lib/whats-new.ts`).
- `/index.json`, `/_shared/`, and `/<post-id>/` mirror the published release feed, shared assets, and posts at the root so previously installed clients remain readable.
- `/link` serves the exact static bytes of `scripts/link.sh` independently of note generation (`--skip-notes` + `--link-script`).

`scripts/stage-pages.sh` drives `.github/workflows/pages.yml` and enforces `configs/pages/link-gate.env` (`LINK_PUBLISH_ENABLED=true`, `LINK_MIN_RELEASE_VERSION=0.1.9`). Automatic Pages runs keep `/link` omitted while `LINK_PUBLISH_ENABLED=false` or whenever the latest stable release tag is absent or below `LINK_MIN_RELEASE_VERSION`, preventing activation against an incompatible Grid release. After `actions/deploy-pages`, the `verify` job runs `scripts/verify-pages-deploy.sh` with bounded retries for CDN propagation to require HTTP 200 and exact byte parity with `scripts/link.sh` at `https://grid.hexokit.com/link` (or HTTP 404 when disabled), plus HTTP 200 on `/`, `/release/`, `/release/index.json`, and legacy `/index.json`. Publishing is separate from building the CLI or shipping a desktop UI.

### Activating and rolling back `/link`

- **Local staging & inspection**: run `./scripts/stage-pages.sh --output /tmp/grid-pages` (or pass `--force-link` when testing a disabled gate / `just whats-new-preview`) to inspect `/`, `/link`, `/release/`, and legacy mirrors locally without deploying.
- **Activation**: set `LINK_MIN_RELEASE_VERSION=<MAJOR.MINOR.PATCH>` and `LINK_PUBLISH_ENABLED=true` in `configs/pages/link-gate.env` on `main` (and keep `GRID_LINK_DEFAULT_MIN_VERSION` in `scripts/link.sh` aligned).
- **Disable rollback (keep `/release/` live)**: set `LINK_PUBLISH_ENABLED=false` in `configs/pages/link-gate.env` (or `git revert` the enabling commit on `main`) and let `.github/workflows/pages.yml` redeploy (or run `workflow_dispatch`). The `verify` job confirms `https://grid.hexokit.com/link` returns HTTP 404 while `/release/`, `/release/index.json`, and legacy `/index.json` remain HTTP 200.
- **Script rollback (pin prior `/link` bytes)**: `git revert` the `scripts/link.sh` commit on `main`; `pages.yml` triggers on `scripts/link.sh` changes and republishes the exact reverted bytes at `/link` without modifying release notes.

## Browser push

`internal/push` stores the private VAPID keypair in `vapid.json` and subscriptions in `push-subscriptions.json` under the Grid state home. Only the public key is served by `GET /api/push/vapid-public-key`. The browser registers with `POST /api/push/subscribe`. `POST /api/notify` uses the server's keypair to send a title, body and optional link to subscribed browsers.

`Notify` bounds the whole delivery pass at ten seconds. A push endpoint returning HTTP 404 or 410 is pruned. A transport error can be temporary, so its subscription survives. Check sent and pruned counts separately when diagnosing a missing notification.
