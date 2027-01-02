# Connecting Grid hosts

[Clients and servers](client-server.md) · [Host API](api.md) · [Tab addresses](grid-pages/index.md#one-canonical-address) · [Viewer preferences](ui-state.md)

Adding a host makes its existing Workspace available in the sidebar. It leaves the host's Pages, terminals, plan ownership and the CLI default alone. This is the target design for the [host linking plan](https://linear.app/shllai/project/grid-host-linking-and-embedded-tailscale-8b3c5f7f01a9). See [implementation notes](../memory/grid/hosts.md) for the registry in current builds.

## Two ways to add a host

In **Settings → Hosts** (rendered inside the ephemeral client-local `Settings` tab, usable online or offline with 0 connected hosts), show **This computer** first, then **Other hosts**. Keep the local machine clearly identified even while viewing another server. Show local server status, the **Auto-start local server on app launch** toggle (`localDaemon.autoStart` in `<userData>/prefs.json`, default `true`), Tailscale readiness and **Copy address** when a canonical HTTPS address is available. Guide the user through **Enable Tailscale**, sign-in, any device approval and certificate issuance. A successful login alone does not make an HTTPS endpoint ready.

Under **Other hosts**, offer **Link new host** and **Add existing host**. Surface the same actions from the sidebar, the `Welcome` client tab (State B), and command palette. Remove SSH host registration, tunnel management and SSH connection records from Grid.

### A. Link new host

Use this when the user can run a command on the target. The source is the computer receiving the registration. Its local `gridd` must have a reachable canonical HTTPS address. If it lacks one, show the setup step in place and keep **Add existing host** available.

1. **Link new host** shows one copyable command for both fresh and existing installations. Substitute the source's verified address. For example, a source on Tailscale generates the following command.

   ```sh
   curl -fsSL https://grid.hexokit.com/link | sh -s -- grid-mac.tail1234.ts.net
   ```

2. The user runs it on the target and completes any required Tailscale authentication. The target installs missing server components, checks compatibility, ensures supervised `gridd` is running and reuses existing enrollment. When needed, it takes the user through Tailscale setup and waits for HTTPS readiness.
3. The target registers its canonical address on the source and saves the source on the target by default. The source shows the new Workspace automatically and offers **Open Workspace**. Closing the desktop during setup does not lose the registration. Check reachability from the viewer separately, since a server may be able to reach a peer that the viewer cannot.
4. Report each direction independently. If the target cannot call back, print its canonical URL and a ready-to-copy `grid hosts add <url>` command for the source. If only the second registration failed, preserve the first and say which direction still needs attention. Repeating setup must preserve existing identities and avoid duplicate entries.

### B. Add existing host

Use this when the target already has a reachable address. Copy it from **Settings → Hosts** on the target or run `grid whoami` there. Paste the full HTTPS origin or bare Tailscale FQDN into **Add existing host**. Normalize a bare `*.ts.net` name to HTTPS, check the host and show its reported name and color. Save on this computer only.

Either client can save an address offline. Show the address until verification succeeds. When a tailnet address needs connectivity, offer **Set up Grid Tailscale** on this computer. Adding an existing host requires outbound connectivity only. Receiving automatic registration in workflow A also needs a reachable local HTTPS endpoint.

## CLI, API and distribution

- `grid whoami` reads the local host's [canonical origin](grid-pages/index.md#one-canonical-address). With no shareable URL, leave URL output empty and explain how to run `grid tailscale on`. Inspection never enrolls a machine. Retain explicit HTTPS origins for self-hosted deployments.
- `grid hosts add` writes the invoking computer's registry. `grid hosts link` coordinates mutual registration through the target's loopback-only `POST /api/hosts/link` and the source's `POST /api/hosts/add`. Preserve `--one-way` for registering only on the source. Follow [API negotiation](api.md#connect-and-negotiate) for every write, including Tailscale setup and the peer request.
- The Grid repository owns the bootstrap script, tests and [Pages deployment](../../.github/workflows/pages.yml). Serve shell script bytes at `https://grid.hexokit.com/link`. Keep install detection in the script and linking behavior in Grid. Neither path invokes HexoKit or requires a coordinated change to its installer.
- Move the archive, posts, assets and feed to `https://grid.hexokit.com/release/`. Update the app's archive and feed base together. Keep old post, asset and feed URLs readable for installed clients. Test the staged script against a compatible Grid build before enabling it for users. Reserve `/` for Grid. The site distributes static files and never receives host registrations.

## Local access and Tailscale

Grid must work with no system Tailscale installation on either machine. Grid owns one embedded [tsnet](https://tailscale.com/docs/features/tsnet) identity per local Grid installation. The desktop and CLI share that identity. Do not invoke the system Tailscale CLI, discover Serve mappings or silently switch to the system network when Grid's tailnet connection is unavailable.

| Connection | Who owns it | Behavior |
|---|---|---|
| Local Workspace | Local `gridd` on loopback, normally `http://localhost:6133` | Discover the configured port. Keep local HTTP and WebSocket connections on loopback throughout Tailscale changes. |
| Published Workspace | Work host’s `gridd` using embedded Tailscale | Publish the verified HTTPS address for remote connections and Tab links. |
| Remote tailnet Workspace | Grid's embedded connection on the client machine | Carry HTTPS/WSS to the selected server using the shared Grid identity. |
| Independently reachable HTTPS Workspace | Client network | Grid.app and the CLI can connect directly without local `gridd`. |

Enabling Tailscale changes the advertised address without replacing the local Workspace or interrupting terminal streams. An embedded node belongs to the process running it. It does not give other applications on that computer a system-wide route. Distinguish **Can reach other hosts** from **This computer can receive links** in diagnostics.

On an outage or host-specific failure (`auth_required`, `id_conflict`, `cert_error`, `version_incompatible`, `disconnected`), keep saved remote hosts visible and render **per-host Recovery** strictly inside the stage as an ephemeral client-local tab (`client:host-recovery:<hostKey>`) while all healthy alternate hosts remain interactive in the sidebar. Bearer tokens entered for `401` recovery stay strictly in memory (cleared immediately on submit, never persisted); `id_conflict` requires explicit **Replace Host Identity**; TLS `cert_error` fails closed with zero bypass. Never substitute localhost for a remote target. Keep local work and offline `Settings` (`hosts.yaml`, `Appearance`, `Shortcuts`) usable. Follow the [origin lifecycle](grid-pages/api-v2.md) when disabling, renaming or restoring Tailscale. Only an active trusted origin can produce new shareable links. A remembered URL can be used to retry a connection.

### Connections through local gridd

The supervised local `gridd` opens tailnet connections for Grid.app and the CLI through its embedded node (`Manager.DialContext`). Both clients need this service for tailnet traffic. A user can work entirely on remote hosts without opening a local Workspace or starting a terminal engine. Keep the client-only install profiles. Offer to set up or start the local service on first tailnet use and identify that dependency in CLI diagnostics.

- Local `gridd` hosts a dedicated loopback-only (`127.0.0.1:0`) authenticated HTTP `CONNECT` transport and publishes a `0600` descriptor at `${XDG_STATE_HOME:-~/.local/state}/grid/tailnet-transport.json` with a per-boot random token. End-to-end remote TLS, SNI, certificate verification, HTTP requests, WebSockets, and bound guest resources pass untouched over raw `CONNECT` tunnels without MITM or OS DNS resolution.
- Keep the forwarding interface private to authorized local clients. Require constant-time Basic proxy auth, reject non-`CONNECT` methods, browser/guest headers (`Origin`, `Sec-Fetch-*`, `X-Forwarded-For`), remote callers, and system dial fallback. Limit destinations to registered Grid hosts and bounded explicit initial health-verification grants (`POST /api/tailscale/transport/approve` with `X-Grid-Api-Version: 2` and `X-Grid-Transport-Token`). Never expose general forwarding to remote callers, web guests or arbitrary sites.
- Electron routes tailnet host sessions (`persist:grid-host:<hostId>`) via `session.setProxy({ mode: "fixed_servers", proxyRules, proxyBypassRules: "<local>" })` (avoiding `data:` PAC URLs under custom `grid-app://` origins), keeps direct non-tailnet HTTPS and loopback sessions on `mode: "direct"`, denies guest `webContents` in `app.on("login")`, and warms `HttpAuthCache` during initial `GET /api/health` negotiation via `net.request`.
- Keep the original remote HTTPS origin throughout. The client authenticates the remote server, verifies its host ID and negotiates the API. Carry API calls, WebSockets, terminals and host resources over the same route. The local service has no role in remote scheduling, retries or workspace storage.
- A local service restart rotates the transport port and token, immediately interrupts active connections using that node, and removes the stale descriptor on clean shutdown. Show one local connectivity problem, reconnect each host and reconcile [uncertain operations](api.md#resolve-ambiguous-operations). Remote work continues. An individual VM outage affects only that VM.
- Grid.app can resolve a registered Tab link internally. An external browser needs its own route to the origin before it can load the launch page. Provide **Open link in Grid** via **Command Palette (`Cmd+K`)** and the desktop **Hosts → Open Link in Grid…** menu (never as a startup hero CTA on Welcome) by pasting the HTTPS URL when the browser has no route. Keep the shared link unchanged.

## Storage and identity

Use one per-user registry, `~/.config/grid/hosts.yaml` or `$GRID_CONFIG_DIR/hosts.yaml`. Grid.app and the CLI can edit it offline. A local `gridd` uses that same file to receive registrations and find peers. Preserve unrelated entries and the CLI default across concurrent edits. Retire Electron's separate `hosts.json` registry. Keep viewer choices such as active host and sidebar order in `prefs.json`.

Store one normalized HTTPS origin per remote host. Register the verified canonical origin once as `url`. If a supplied address and the advertised origin differ, verify that both reach the same host before adopting the advertised address. Keep the full `canonical_url` on [Tab responses](grid-pages/index.md#one-canonical-address), where it identifies a specific Tab. Discover localhost separately. Match the local server's advertised origin to the same Workspace.

Registrations are per computer. Adding two VMs to a Mac lets the Mac reach both. Operations that require VM A to call VM B, such as a [plan handoff](plan-to-plan/spec-plan-machine.md), also require a reachable peer on A. Show which machine needs the registration when that step is missing.

The work host owns its durable `host_id`, display name and accent color. Edit the latter two through that host's Settings API and read them back from `GET /api/health`. Fall back to the host's reported hostname when its display name is unset. Changing a label never silently renames an enrolled Tailscale node, changes a CLI default or transfers a plan. Show the address to disambiguate identical names.

### Shared registry format (version 2)

Go and Electron use the same format and cross-process lock. Re-read under the lock and write atomically. Keep `instance_name` and `instance_color` in the owning host’s `config.yaml`. Only remote registrations appear in the list.

```yaml
version: 2
hosts:
  - url: https://grid-build.tail1234.ts.net
    host_id: host_y8m4k2qx7n3p
default_host: host_y8m4k2qx7n3p
cache:
  host_y8m4k2qx7n3p:
    name: Build
    instance_color: blue-3
```

The URL records where to connect. The verified ID records which Workspace the user expects there. A newly saved offline URL can lack an ID until verified. When an address reports a different ID, stop and ask the user to confirm the replacement before sending work. Verify the same ID before accepting an address change.

The optional `default_host` references a verified ID. Clear it when removing that registration. During upgrade, preserve direct HTTPS entries and resolve legacy defaults only when unambiguous. Surface unresolved choices for review. Never turn old SSH records into loopback registrations or overwrite an unreadable or unsupported registry.

The optional `cache` only improves offline display. Refresh it from the host, including cleared values. Deleting it leaves registrations, identity checks and default selection intact. Never route by a cached name, write cached values back to the server or store credentials here. A name used as CLI shorthand must resolve unambiguously to a verified target.

## Checks for the cutover

See the reproducible [host linking qualification runbook](../runbooks/host-linking-qualification.md) (`just qualify-hosts`) for the automated isolated-rig harness, explicit simulation boundaries, and deferred live-tailnet / packaged-macOS sign-off protocol.

- Exercise both readers against shared fixtures for new and legacy records. Check concurrent edits, offline adds, name collisions, address changes, mismatched host IDs and deletion of the default.
- Run the same generated command on a fresh VM and again after installation. Verify both directions against real API v2 servers, then deny the callback and complete registration with the printed address.
- With system Tailscale absent on both machines, add a VM in Grid.app and use the same registration from the CLI. Confirm one Grid enrollment on the client. Interrupt that connection and verify that neither client redirects work. Restore it and reconnect to the same Workspace.
- With local `gridd` absent, verify offline registry edits and direct access to an independently reachable HTTPS host. Check that a tailnet target explains the required setup.
- Enable and disable Tailscale during a local terminal session. Verify one sidebar entry, continuous local input and correct availability of **Copy Link**.
- Change a host's name and color from a second computer. Clear the first computer's cache, reconnect and check that both viewers agree and the CLI default still targets the same host.
