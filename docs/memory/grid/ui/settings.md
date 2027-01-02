---
type: memory
description: "Single shared SettingsSurface rendered inside the ephemeral client-local Settings tab, Host scope picker, offline parity, localDaemon.autoStart, ?settings= sync, viewer preferences, and Linear account controls."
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

## Single ephemeral client-local Settings surface

`app/frontend/src/components/settings-surface.tsx` (`SettingsSurface`) owns the single registry-driven settings implementation (`useSettingsRegistry`, `SettingsScopeProvider`, `SettingsScopeStrip`, `useSettingsAnchor`, and the 6 panels: `General`, `Appearance`, `Agents`, `Hosts`, `Shortcuts`, `All`). The modal `SettingsDialog` wrapper is retired; `SettingsTab` (`app/frontend/src/components/client-tabs/settings-tab.tsx`, `client:settings`) is the single entry point per Constitution IV:

- **Inline ephemeral client-local Tab (`mode="tab"`, `hideTabList`)**: `SettingsTab` mounts `SettingsSurface` inside the stage (`GridV2ClientTabPane`, or inline on `/plan/$id`) with zero `role="dialog"`, `aria-modal`, `useFocusTrap`, or `useOccludes("modal")`, allowing client-only `Split beside` next to a live Terminal pane with zero `POST /api/grid/tabs` (`state.db`) writes. Opening Settings from Sidebar `Settings`, `⌘,`, Pane `+ → Settings`, Command Palette `Open Settings Tab`, or `?settings=` focuses the single `client:settings` tab and synchronizes `?settings=<section>[#<item>]` bidirectionally with browser history (`SettingsDialogContext`).
- **Host scope picker & offline parity**: `SettingsHostScopeContext` (`contexts/settings-host-scope-context.tsx`) renders a **Host** scope picker in the `SettingsTab` header that routes host-scoped panels (`General`, `Agents`, `All`) via `runWithHostConnection` without mutating `activeConnection`. When 0 hosts are connected or offline, the picker disables with an explanation and host-scoped panels skip network fetches, while App-scoped panels (`Hosts`, `Appearance`, `Shortcuts`) remain 100% functional — including editing `hosts.yaml` and toggling **Auto-start local server on app launch** (`localDaemon.autoStart` in `<userData>/prefs.json`) under **Hosts → This computer**.
- **Legacy persisted `kind: settings` Tabs**: No entry point issues `POST /api/grid/tabs` with `kind: "settings"`. Existing `state.db` `kind: settings` rows from older builds still render via `SettingsSurface` (`mode="tab"`) and close cleanly.

`settings-tab.test.tsx`, `settings-dialog.test.tsx`, `grid-v2-entry.test.tsx`, `settings-dialog.spec.ts`, `grid-v2-plan-settings-tabs.spec.ts`, `client-tabs-and-offline-shell.spec.ts`, `offline-settings-tab.spec.ts`, and `client-settings-tab.demo.ts` (web + shell) verify online/offline parity, split-beside-terminal posture, Host scope routing, `localDaemon.autoStart` persistence, and zero `POST /api/grid/tabs` writes.

## Viewer preferences

`lib/viewer-prefs-store.ts` publishes snapshots through `useSyncExternalStore`. It distinguishes confirmed values from the effective projection of pending edits. The shell can seed preferences and report desktop-wide changes. The cache supports startup before the asynchronous preference read settles. Appearance, sidebar layout, notifications and opacity have sharing checks. A local browser preference cannot be treated as host-wide configuration. The desktop store is backed by `app/desktop/src/prefs.ts`.

## Linear

`SettingsRemotePanel` mounts `LinearAuthSettingsCard` under Hosts → Connections. The palette entry **Settings: Linear** opens it directly. The account list identifies the organization, authentication method and rate-limit headroom. Disconnect requires inline confirmation for the selected account.

The OAuth button starts a PKCE flow. The pending panel links to the authorization page if the browser did not open and accepts the copied callback URL or code. The built-in public client uses `https://shll.ai/oauth/linear/callback/`. The optional custom app fields commit `linear.oauth_client_id` and `linear.oauth_redirect_uri`. A different organization can use the same public client with a distinct authorization. The personal key form writes a key without displaying stored secrets.

Successful connection or removal refreshes the account list and notifies other consumers. See [Plan discovery](/grid/ui/plans.md). `settings-linear-auth.test.tsx` and `tests/e2e/linear-auth.spec.ts` exercise the card with mocked authorization responses.

## Design Decisions

### Single Ephemeral Client-Local `SettingsTab` Around `SettingsSurface`
**Decision**: Mount the single registry-driven `SettingsSurface` (`mode="tab"`, zero `role="dialog"` / focus trap / `useOccludes("modal")`) inside one ephemeral client-local tab (`client:settings`) with a header Host scope picker (`SettingsHostScopeContext`), bidirectional `?settings=` sync, and offline App-scoped parity — retiring both the modal `SettingsDialog` overlay and new `POST /api/grid/tabs` `kind: settings` creation.
**Why**: Persisting Settings in `state.db` failed offline (0 hosts connected) and polluted host Page state, while the modal `SettingsDialog` occluded sibling split Panes. One ephemeral client-local tab honors Constitution IV (strictly one settings surface), works offline, and splits beside live Terminals with zero host mutations.
**Rejected**: Keeping a dual modal `SettingsDialog` + persisted `kind: settings` Tab split (occludes panes on deep links and fails offline) or adding a second simplified offline Settings UI (violates Constitution IV).
