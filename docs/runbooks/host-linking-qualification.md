# Host Linking & Embedded Tailscale Qualification Runbook

[Host spec](../specs/hosts.md) · [Host registry memory](../memory/grid/hosts.md) · [Pages `/link` gate](../../configs/pages/link-gate.env)

This runbook defines the reproducible qualification harness and sign-off protocol for Grid's host linking and embedded Tailscale cutover ([SHL-235](https://linear.app/shllai/issue/SHL-235/qualify-both-onboarding-paths-and-remote-continuity-on-isolated)).

> **Gate status:** Automated isolated-rig qualification runs on Linux x64 via `just qualify-hosts`. [SHL-258](https://linear.app/shllai/issue/SHL-258/activate-gridhexokitcomlink-and-verify-the-live-settings-command) verified the shipped `v0.1.9` release artifacts against `scripts/link.sh` and authorized activating `LINK_PUBLISH_ENABLED=true` (`LINK_MIN_RELEASE_VERSION=0.1.9`) in `configs/pages/link-gate.env` with post-deploy verification in `.github/workflows/pages.yml`. Full live-environment qualification remains **OPEN** until the two deferred runs ([Real Disposable Tailnet](#deferred-run-1-real-disposable-tailnet-two-vms--client) and [Packaged macOS Desktop](#deferred-run-2-packaged-macos-desktop-gridapp--dmg)) are executed and recorded.

---

## 1. Quick Start (Automated Isolated Rig)

Run the full bounded qualification harness on Linux or macOS:

```sh
just qualify-hosts
```

Options:

- `just qualify-hosts --skip-package` — reuse an existing packaged binary under `app/desktop/release/`
- `just qualify-hosts --quick` — run core SHL-235 shards only (skip extended desktop/frontend regression shards)
- `just qualify-hosts --output <dir>` — write artifacts to a custom directory (default: `.qualify/shl-235/`)

Every run produces:

- `.qualify/shl-235/summary.md` — per-platform shard table, simulation boundary disclosure, and open-gate checklist
- `.qualify/shl-235/results.json` — machine-readable platform metadata and shard timings
- `.qualify/shl-235/cli-transcript.txt` — captured CLI transcript covering staged Pages `/link`, mutual/one-way/denied recovery, known-URL add, TLS rejection, settings/cache loss, peer outage, local `gridd` absent/restart, and remote shell PID continuity
- `.qualify/shl-235/shell-evidence/*.png` — packaged Grid Desktop screenshots
- `.qualify/shl-235/logs/*.log` — per-shard command logs

---

## 2. Real vs Simulated Boundary

The automated harness never uses live credentials, production tailnets, or production enrollment. Simulations are isolated strictly at the `tailnet.Backend` boundary:

| Component | Automated Isolated Rig (`just qualify-hosts`) | Real Disposable Tailnet Run |
|---|---|---|
| Grid Desktop binary | **Real** packaged Electron binary (`app/desktop/release/linux-unpacked/grid-desktop` on Linux; `Grid.app` on macOS), launched over CDP with zero loader injection | **Real** packaged `Grid.app` / `grid-desktop` |
| `grid` CLI & `gridd` daemon | **Real** compiled Go binaries built from HEAD (`version 9.9.9`) | **Real** candidate release binaries |
| Staged Pages `/link` script | **Real** `scripts/stage-pages.sh --force-link` served over local HTTP, executed via `curl -fsSL <pages>/link \| sh -s -- <source>` | **Real** staged Pages URL (or local static mirror of `stage-pages.sh --force-link`) |
| Fresh target archive install | **Real** SHA256-verified `grid` + `gridd` + pinned `gmux`/`gmuxd` `.tar.gz` archives served over local HTTP | **Real** candidate release archive + pinned `gmux` |
| System Tailscale absence | **Real** trap `tailscale` binary on `PATH` across all nodes & CLI (fails test if invoked) | **Real** system Tailscale uninstalled on all machines |
| Local `gridd` private transport | **Real** `tailnet.Manager`, `TransportServer` (`127.0.0.1:0` authenticated HTTP `CONNECT`), `0600` `tailnet-transport.json` rotation, `DestinationPolicy`, `/api/tailscale/transport/approve`, `WhoIsMiddleware` | **Real** |
| End-to-end TLS / SNI / x509 | **Real** TLS 1.2+ handshake, SNI, leaf cert validation, bad-cert fail-closed (synthetic test PKI CA trusted via `SSL_CERT_FILE` / `GRID_DESKTOP_TEST_CA_PATH`) | **Real** Tailscale MagicDNS / Let's Encrypt HTTPS certs |
| Remote & loopback PTY workers | **Real** `gmux` / `gmuxd` PTY shell processes with verified live OS PIDs on VM-A, VM-B, and loopback node; `0` local engines on client node | **Real** `gmux` / `gmuxd` on each VM |
| Embedded `tsnet` control plane & WireGuard mesh | **Simulated** via `qualSimulatedTailnetBackend` (`app/backend/internal/serverboot/host_qualification_rig_test.go`) over local TCP + toggleable TCP outage gate | **Real** `tsnet` against an approved disposable tailnet |
| Linux systemd supervision on fresh target | **Simulated** `systemctl`/`loginctl` shim writing unit files into isolated temp `$XDG_CONFIG_HOME` (zero mutation of host systemd) | **Real** `systemd --user` (Linux) / `launchd` (macOS) |

---

## 3. Qualification Matrix

Every check in [`docs/specs/hosts.md#checks-for-the-cutover`](../specs/hosts.md#checks-for-the-cutover) and SHL-235 maps to a bounded shard in `scripts/qualify-hosts.sh`:

| Requirement | Shard | Verification Coverage |
|---|---|---|
| Shared Go & Electron readers (legacy v1 + new v2 fixtures) | `01-shared-reader-fixtures` | `internal/hosts` + `app/desktop/dist/hosts-yaml.test.js` against `configs/fixtures/hosts-yaml/v2-cases.json` & legacy `cases.json`; `internal/tailnet` + `tailnet-transport.test.js` against `configs/fixtures/tailnet-transport/` |
| Staged Pages `/link`, `/`, `/release/`, legacy `/index.json` | `02-staged-pages-link` | `scripts/test-link.sh` (all 5 install states, checksums, interrupted downloads) + `scripts/test-stage-pages.sh` (closed gate + `--force-link` parity) |
| Fresh & already-installed targets with same `curl \| sh` command | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification` | `TestQualification_CombinedOnboardingCLIAndContinuity` + `host-qualification.spec.ts` run identical `curl -fsSL <pages>/link \| sh -s -- <source>` on fresh target then repeat on installed target |
| Mutual, `--one-way`, denied callback (`403`) recovery, known-URL add | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification` | Mutual link writes both `hosts.yaml`; `--one-way` leaves target empty; real `WhoIsMiddleware` 403 exits `0`, prints `grid hosts add <url>`, completes on source; bare `*.ts.net` and full `https://` add in CLI & packaged Desktop without duplicates |
| Single local enrollment, zero duplicates, zero local engines, intended `host_id` & remote process | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification` | Asserts `localEnrollments === 1`, `localGmuxSockets === 0`, `clientHostCount === 2`, verified `host_id`, identical remote shell PIDs before & after restart |
| Settings rename/recolor from second computer + cache loss + CLI default | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification` | Second client updates VM-A `instance_name`/`instance_color`; local `cache:` cleared; Desktop & CLI agree on updated values and `default_host` stays pinned to VM-A's `host_id` |
| TLS / SNI / bad-cert fail-closed | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification`, `05-desktop-transport-registry-e2e` | Valid per-host SNI verified; untrusted `badcert.tail1234.ts.net` fails closed (`certError: true` in Desktop, x509 error in CLI) |
| Concurrent hosts, single peer outage, local `gridd` restart, uninterrupted workers | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification`, `05-desktop-transport-registry-e2e` | VM-B outage leaves VM-A live with 0 local banners; local `gridd` stop shows 1 local banner (`data-affected-hosts="2"`), restarts with rotated token/port, reconnects both hosts with identical remote shell PIDs & zero replayed input |
| Canonical Tab links & paste-to-open | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification`, `05-desktop-transport-registry-e2e` | `grid tab url` / `grid grid tab show <canonical_url>`, Desktop `deeplink:open` switches host preserving exact canonical URL, rejects unregistered origin fail-closed |
| Plan targeting | `03-cli-onboarding-continuity` | `TestPlanExecutionHost*` verifies remote `host_id` check, ambiguous label rejection, missing-peer diagnostic naming the machine needing registration, and `owner_host` fencing |
| Loopback terminal open across Tailscale enable & disable | `04b-packaged-desktop-qualification` | Packaged Desktop keeps live loopback terminal open across Tailscale off → ready → off (`ws.closes === 0`, continuous input echoed by identical shell PID, 1 sidebar entry, live **Copy Link** enable/disable) |
| Independent HTTPS & offline edits with local `gridd` absent | `03-cli-onboarding-continuity`, `04b-packaged-desktop-qualification` | With local `gridd` stopped, direct non-tailnet HTTPS succeeds and offline `hosts.yaml` edits (`hosts add --no-probe`, `list`, `remove`, `default`) succeed while tailnet targets fail closed with setup guidance |

---

## 4. Deferred Runs Keeping Full Qualification Open

Do **not** declare full live-environment qualification complete until both manual runs below pass on clean isolated rigs. (SHL-258 authorized Pages `/link` activation at `v0.1.9` with post-deploy verification and documented rollback in `configs/pages/link-gate.env`.)

### Deferred Run 1: Real Disposable Tailnet (Two VMs + Client)

**Prerequisites:**
- One approved **disposable** tailnet (never a production or personal tailnet) with MagicDNS and HTTPS certificates enabled.
- Three disposable machines with **system Tailscale absent** (`command -v tailscale` returns non-zero):
  - **Client** (macOS or Linux desktop host) with packaged Grid Desktop + candidate `grid`/`gridd` installed.
  - **VM-A** (fresh Linux VM with no Grid installed).
  - **VM-B** (fresh Linux VM with no Grid installed).
- Staged Grid Pages artifact (`scripts/stage-pages.sh --force-link --output /tmp/pages`) served from an isolated staging endpoint reachable by VM-A and VM-B.

**Protocol:**
1. On **Client**: start supervised `gridd` (`grid daemon supervise on --now`), open packaged Grid Desktop, enable embedded Tailscale (`Settings → Hosts → This computer → Enable Tailscale`), complete sign-in / device approval / cert issuance, and confirm `grid whoami` prints Client's canonical `https://<client>.<tailnet>.ts.net` URL with `0` local `gmuxd` processes (`pgrep -x gmuxd` empty).
2. Copy the single **Link new host** command from Client's **Settings → Hosts**, substituting the staged Pages URL if testing pre-release `/link`:
   ```sh
   curl -fsSL <staged-pages>/link | sh -s -- <client>.<tailnet>.ts.net
   ```
3. Run that command on fresh **VM-A**, complete Tailscale auth/cert readiness, and verify:
   - VM-A appears automatically in Client's Desktop & `grid hosts list` with verified `host_id` (1 entry, no duplicates).
   - Client appears in VM-A's `grid hosts list`.
   - Re-run the exact same command on already-installed **VM-A** and confirm `detected working Grid installation`, reused enrollment, and zero duplicates.
4. Run the command with `--one-way` on **VM-B**; verify VM-B registers on Client only and VM-B's `hosts.yaml` stays empty.
5. Temporarily deny callback on Client (or test a tagged device against owner-only policy), run the command from VM-B, verify exit `0` + printed `grid hosts add https://<vm-b>.<tailnet>.ts.net`, and complete registration on Client using **Settings → Hosts → Add existing host** (bare `<vm-b>.<tailnet>.ts.net`) and confirm repeat add creates zero duplicates.
6. Verify continuity & failure modes:
   - Confirm only **one** Grid Tailscale enrollment exists on Client in the disposable tailnet admin console.
   - Start a long-running process (e.g. `sleep 600` or shell `echo $$`) in a terminal Tab on VM-A and VM-B.
   - Change VM-A's display name & color from VM-B (or second viewer), delete `cache:` from Client's `hosts.yaml`, reconnect in Desktop and CLI (`grid hosts check`), confirm both agree and `default_host` still targets VM-A's `host_id`.
   - Stop `gridd` on VM-B only -> confirm VM-A stays live with zero local transport banner -> restart VM-B `gridd`.
   - Restart local `gridd` on Client (`grid daemon supervise restart`) -> confirm ONE local banner appears and clears, both Desktop and CLI reconnect, and the exact remote shell PIDs on VM-A and VM-B survive uninterrupted with zero local `gmuxd` processes on Client.
   - Separately open a local loopback terminal on Client, toggle Tailscale off → on → off, and confirm continuous input, identical local shell PID, one sidebar entry, and live **Copy Link** availability.
   - Stop Client `gridd` -> verify independent non-tailnet HTTPS and offline `hosts.yaml` edits still work while tailnet targets report local `gridd` setup guidance.
7. Clean up: run `grid tailscale logout` on Client, VM-A, and VM-B, and delete all three ephemeral nodes from the disposable tailnet.

### Deferred Run 2: Packaged macOS Desktop (`Grid.app` / DMG)

On a macOS arm64 (and/or x64) host:

```sh
just qualify-hosts
just build-desktop mac
```

Verify in addition to the automated shards:
- `Grid.app` launches cleanly from `app/desktop/release/mac-arm64/Grid.app` (and mounted DMG), loads bundled `grid-app://ui/`, and shares `~/.config/grid/hosts.yaml` + `~/.local/state/grid/tailnet-transport.json` with `grid` CLI.
- `launchd` supervision (`grid daemon supervise status`) and macOS `grid://` / paste-to-open Tab link handoff work cleanly.
- Attach `.qualify/shl-235/summary.md`, `results.json`, `cli-transcript.txt`, and `shell-evidence/` from the macOS run to the qualification tracking issue.
