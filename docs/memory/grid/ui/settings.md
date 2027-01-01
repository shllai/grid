---
type: memory
description: "Single shared SettingsSurface across inline kind:settings Tabs and ?settings= overlay, canonical section destinations, scopes, host and desktop preference persistence, and Linear account controls."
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

## Single Settings surface (Tab and overlay)

`app/frontend/src/components/settings-surface.tsx` (`SettingsSurface`) owns the single registry-driven settings implementation (`useSettingsRegistry`, `SettingsScopeProvider`, `SettingsScopeStrip`, `useSettingsAnchor`, and the 6 panels: `General`, `Appearance`, `Agents`, `Hosts`, `Shortcuts`, `All`). Two entry wrappers render this same component per Constitution IV:

- **Inline `kind: settings` Tab (`mode="tab"`, `hideTabList`)**: `GridV2TabView` mounts `SettingsSurface` directly inside a Workspace Pane without `role="dialog"`, `aria-modal`, `useFocusTrap`, or `useOccludes("modal")`, keeping sibling split Panes (such as `[Settings Tab | Terminal Tab]`) interactive. `GridV2TabToolbar` projects the canonical 6 `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`), `adaptGridV2SettingsView` normalizes `tab.settings?.section` through `parseSettingsAddress` (defaulting to `"general"` and normalizing legacy `"connections"` and `"remote"` values to `"hosts"`), and in-Tab sub-navigation (`address` / `onNavigateAddress`, including `AgentsTabPanel`, `SettingsRemotePanel`, and `OpenAIMCPDisclosure`) updates and persists the Tab's `section` via `POST /api/grid/tabs/{tabId}/update` without opening a `?settings=` modal overlay. Inside `GridV2ShellEntry`, Sidebar `Settings`, `⌘,`, Pane `+ → Settings`, and Command Palette `Open Settings Tab` open or focus a `kind: settings` Tab.
- **Modal `?settings=` overlay (`mode="dialog"`)**: `SettingsDialog` (`app/frontend/src/components/settings-dialog.tsx`) wraps `SettingsSurface` with modal backdrop, `role="dialog"`, `aria-modal`, `useFocusTrap`, `useOccludes("modal", true)`, header close button, and focus restoration for `?settings=` URL deep links and non-workspace routes (`/`, `/plan/$id`).

`settings-dialog.test.tsx`, `grid-v2-tab-view.test.tsx`, `grid-v2-pane-header.test.tsx`, `grid-v2-entry.test.tsx`, `settings-dialog.spec.ts`, `grid-v2-plan-settings-tabs.spec.ts`, and `grid-v2-plan-settings-tabs.demo.ts` verify inline Tab vs. overlay parity and canonical section persistence.

## Viewer preferences

`lib/viewer-prefs-store.ts` publishes snapshots through `useSyncExternalStore`. It distinguishes confirmed values from the effective projection of pending edits. The shell can seed preferences and report desktop-wide changes. The cache supports startup before the asynchronous preference read settles. Appearance, sidebar layout, notifications and opacity have sharing checks. A local browser preference cannot be treated as host-wide configuration. The desktop store is backed by `app/desktop/src/prefs.ts`.

## Linear

`SettingsRemotePanel` mounts `LinearAuthSettingsCard` under Hosts → Connections. The palette entry **Settings: Linear** opens it directly. The account list identifies the organization, authentication method and rate-limit headroom. Disconnect requires inline confirmation for the selected account.

The OAuth button starts a PKCE flow. The pending panel links to the authorization page if the browser did not open and accepts the copied callback URL or code. The built-in public client uses `https://shll.ai/oauth/linear/callback/`. The optional custom app fields commit `linear.oauth_client_id` and `linear.oauth_redirect_uri`. A different organization can use the same public client with a distinct authorization. The personal key form writes a key without displaying stored secrets.

Successful connection or removal refreshes the account list and notifies other consumers. See [Plan discovery](/grid/ui/plans.md). `settings-linear-auth.test.tsx` and `tests/e2e/linear-auth.spec.ts` exercise the card with mocked authorization responses.

## Design Decisions

### Single Shared `SettingsSurface` Component
**Decision**: Extract the inner registry-driven settings panels, scope provider, and anchor handling from `SettingsDialogBody` into one `SettingsSurface` component rendered inline inside `kind: settings` Tabs and wrapped in modal chrome by `SettingsDialog` (`?settings=`).
**Why**: Constitution IV mandates strictly one registry-driven settings surface; sharing one component guarantees zero drift between Tab and overlay entry points while avoiding modal focus traps and occlusion when Settings is split beside a Terminal Tab.
**Rejected**: Rendering a second simplified settings UI inside `kind: settings` Tabs (violates Constitution IV and drifts from the registry) or mounting `SettingsDialog` as an absolute overlay inside a Pane (focus trap and `useOccludes("modal")` break sibling split Panes).
*Introduced by*: 261231-niwh-plan-settings-tabs
