---
type: memory
description: "Settings destinations and scopes, host and desktop preference persistence, offline edits and Linear account controls."
---
# Settings and viewer preferences

**Domain**: grid/ui

## Destinations and scope

`app/frontend/src/lib/settings-address.ts` defines typed destinations in General, Appearance, Agents, Hosts, Shortcuts and All. The address can include a section and item. For example, `SETTINGS_PLACES.linear` selects the Hosts tab and the Linear section. `shortcutAddress` resolves a binding by action ID. A named agent preset routes to its item and the reserved `none` value routes to the list.

`lib/settings-scope.ts` provides names, hints and accessible labels for each scope.

| Scope | Persistence |
|---|---|
| `host` | Selected server. Other viewers opening that host see the same setting. |
| `app` | The desktop installation across hosts. |
| `local` | A particular browser or desktop view for the selected host. |

The settings registry exposes `settingValue` and `commitSetting` to individual controls. A failed write should leave the user able to identify the affected setting and host.

## Viewer preferences

`lib/viewer-prefs-store.ts` publishes snapshots through `useSyncExternalStore`. It distinguishes confirmed values from the effective projection of pending edits. The shell can seed preferences and report desktop-wide changes. The cache supports startup before the asynchronous preference read settles. Appearance, sidebar layout, notifications and opacity have sharing checks. A local browser preference cannot be treated as host-wide configuration. The desktop store is backed by `app/desktop/src/prefs.ts`.

## Linear

`SettingsRemotePanel` mounts `LinearAuthSettingsCard` under Hosts → Connections. The palette entry **Settings: Linear** opens it directly. The account list identifies the organization, authentication method and rate-limit headroom. Disconnect requires inline confirmation for the selected account.

The OAuth button starts a PKCE flow. The pending panel links to the authorization page if the browser did not open and accepts the copied callback URL or code. The built-in public client uses `https://shll.ai/oauth/linear/callback/`. The optional custom app fields commit `linear.oauth_client_id` and `linear.oauth_redirect_uri`. A different organization can use the same public client with a distinct authorization. The personal key form writes a key without displaying stored secrets.

Successful connection or removal refreshes the account list and notifies other consumers. See [Plan discovery](/grid/ui/plans.md). `settings-linear-auth.test.tsx` and `tests/e2e/linear-auth.spec.ts` exercise the card with mocked authorization responses.
