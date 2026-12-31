---
type: memory
description: "Announcement read marks and telemetry notice gating, What's New site publication, VAPID key storage and Web Push subscription expiry."
---
# Announcements, release posts and Web Push

**Domain**: grid/platform

## In-app marks

`internal/announce.Registry` supplies release notices. The host's `announcements.json` records first shown and dismissal timestamps, plus read timestamps for posts. `Store.Snapshot` assembles notices, read state and the pending welcome post from one load. The store locks a stable parent across atomic file replacement and keeps up to 64 post marks.

The API accepts POSTs to `/api/announcements/{id}/shown`, `/api/announcements/{id}/dismiss` and `/api/announcements/posts/{id}/read`. Showing a notice differs from dismissing it. The first shown time also matters for the [telemetry grace period](/grid/platform/telemetry.md).

## What's New

A minor release's page lives in `docs/whats-new/<major.minor>/index.html`. `internal/announce/posts.go` validates the post tree, including shared assets, and caps post bytes at 1,000,000. `cmd/whats-new` builds the site. `.github/workflows/pages.yml` selects a released tag and passes `--released-through` when generating the archive and feed. Publishing is separate from building the CLI or shipping a desktop UI.

## Browser push

`internal/push` stores the private VAPID keypair in `vapid.json` and subscriptions in `push-subscriptions.json` under the Grid state home. Only the public key is served by `GET /api/push/vapid-public-key`. The browser registers with `POST /api/push/subscribe`. `POST /api/notify` uses the server's keypair to send a title, body and optional link to subscribed browsers.

`Notify` bounds the whole delivery pass at ten seconds. A push endpoint returning HTTP 404 or 410 is pruned. A transport error can be temporary, so its subscription survives. Check sent and pruned counts separately when diagnosing a missing notification.
