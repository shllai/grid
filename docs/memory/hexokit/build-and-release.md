---
type: memory
description: "Standalone Grid tag-driven versioning (`just release`, first tag v0.1.0), zero-SPA dual-binary Go builds (`grid` and headless `gridd`), staged desktop React UI (`app/desktop/dist/ui/`), server archives (`grid-{version}-{os}-{arch}.tar.gz` + `checksums.txt`), desktop checksums (`grid-desktop-checksums.txt`), conditional macOS Developer ID signing and notarization, pinned shllai/gmux and shllai/tmux test manifests, and What's new Pages."
---
# Build & Release

**Domain**: hexokit (Grid — originated from HexoKit)

## Version Management

- Git tags of the form `vMAJOR.MINOR.PATCH` supply the release version. The release workflow strips the `v` and passes the version through `-X main.version=...`.
- `scripts/build.sh` uses the nearest reachable tag from `git describe --tags --abbrev=0`, strips the `v`, and falls back to `0.0.0-dev`.
- **Go variable**: `var version = "dev"` in `app/backend/cmd/grid/root.go` — defaults to `"dev"` for local `go build` without ldflags.
- **Displayed by**: the `--version`/`-v` global flag (Cobra built-in — there is no `version` subcommand); also read by `grid update` (shows current version, delegates managed CLI updates to `shll update grid`).
- **Version output string**: prints `grid version <v>` (dev builds: `grid version dev`). The string flows from Cobra's version template using `buildid.Current().BinaryName` (`"grid"`).
- **Exposed to the web UI over the state socket**: `cmd/grid/serve.go` plumbs the ldflags `main.version` into `*api.Server` via `SetVersion(version, boot, selfManaged, started, port)` after `NewRouterAndServer`, seeding the server-global `version` slot (replayed once after `hello`). Also fed to `internal/updatecheck.New(version, selfManaged)` (`selfToolName = "grid"`).


## Build Pipeline

`scripts/build.sh` encapsulates the Go CLI/server production build (decoupled from `app/frontend`, supporting `--archive` → `dist/` and `--archive-dir <dir>`):

1. Copy `configs/tmux/default.conf` → `app/backend/build/tmux.conf`.
2. Resolve the version from the nearest reachable Git tag (`git describe --tags --abbrev=0`, fallback `0.0.0-dev`).
3. Build and package the code-bridge extension (`pnpm install --frozen-lockfile && pnpm run build && pnpm run package -- <version>` in `app/code-bridge/`) and copy `grid-code-bridge-<version>.vsix` → `app/backend/build/codebridge/grid-code-bridge.vsix` plus a `VERSION` sidecar. [Code bridge distribution](/hexokit/code-bridge.md#distribution)
4. Build both Go binaries with `CGO_ENABLED=0` and `-ldflags "-X main.version=${VERSION}"`:
   - `dist/grid` (`./cmd/grid`, standalone CLI + local/dev `serve`, embedding only `build.CodeBridge` and `build.TmuxConfig` with zero embedded SPA)
   - `dist/gridd` (`./cmd/gridd`, default headless foreground server with zero embedded SPA)
   Both `./cmd/grid` and `./cmd/gridd` are verified free of any `frontendembed` SPA package dependency by `TestGriddZeroFrontendEmbedDependency` (`go list -deps`).
5. When `--archive` or `--archive-dir <dir>` is passed, invoke `scripts/package-archive.sh` to stage and verify `grid-{version}-{os}-{arch}.tar.gz` (containing `grid`, `gridd`, `code-bridge/grid-code-bridge.vsix`, and `code-bridge/VERSION`) plus `checksums.txt` (`sha256sum` / `shasum -a 256`).

`justfile` recipes: `build` delegates to `scripts/build.sh`, `build-candidate-archive` delegates to `scripts/build-candidate-archive.sh` (producing and SHA-256-verifying `dist/candidate/grid-{version}-{os}-{arch}.tar.gz`, `checksums.txt`, and `MANIFEST.json` for installer integration), `prod` builds and runs foreground `./dist/gridd`, `up`/`down`/`restart` delegate to `./dist/grid daemon start|stop|restart`, `release` delegates to `scripts/release.sh`; `setup` installs `app/frontend` and `app/code-bridge` pnpm deps plus both pinned `shllai/tmux` and pinned `shllai/gmux`. (`261230-glez-headless-gridd-server-negotiation`, `261230-78l9-switch-defaults-verify-release-candidates`)

**Desktop-shell build** — a separate, self-contained pipeline for the Electron shell (`app/desktop`, `Grid.app`, see [desktop-shell](/hexokit/desktop-shell.md)), independent of `scripts/build.sh`: `just dev-desktop` → `scripts/dev-desktop.sh` and `just build-desktop [mac|win|linux]` → `scripts/build-desktop.sh` (`scripts/stage-desktop-ui.sh --build` + `electron-builder --mac|--win|--linux --publish never --config.extraMetadata.version=$VERSION` using `app/desktop/electron-builder.yml`: `appId: ai.shll.grid`, `productName: Grid`, `protocols: [{ name: "Grid", schemes: ["grid"] }]`, `artifactName: "grid-desktop-${version}-${arch}.${ext}"`), producing ad-hoc-signed per-arch DMGs (`mac`), an NSIS installer (`win`), or AppImages (`linux`, x64 + arm64) in `app/desktop/release/`. `scripts/stage-desktop-ui.sh` (`--build` / `--if-needed` / `--if-present`, also wired via `app/desktop/package.json` `stage:ui` and `scripts/compile-desktop.sh`) builds and copies `app/frontend/dist/` into `app/desktop/dist/ui/` so `app.asar` carries the local React bundle as the default UI mode (`DEFAULT_BUNDLED_UI = true`, with viewer fallback when unstaged). Standalone desktop installation (DMG/AppImage/installer without `grid` CLI or `gridd`), CLI-free GitHub Releases update checks/downloads, and SSH tunnel prerequisites are documented in `docs/site/install.md`. (`261230-n0oq-packaged-electron-ui-two-hosts`, `261230-6nde-desktop-navigation-resources-recovery`)

## Standalone Build Identity (`internal/buildid`)

`app/backend/internal/buildid` holds Grid's single standalone `Profile` (`Current()`): binary `grid`, config/state home `grid` (`~/.config/grid`, `~/.local/state/grid`), GitHub repo `shllai/grid`, daemon socket/session `grid-daemon`, default daemon port `6133` (`gh-hooks` `21901`), autostart labels `ai.shll.grid.daemon` / `grid-daemon.service`, Tailscale prefix `grid-` / fallback `grid-host`, desktop bundle `Grid.app` / `ai.shll.grid` / asset prefix `grid-desktop-` / Linux entry `grid-desktop.desktop`, and tarball prefix `grid-`. Dual-channel canary profiles (`ChannelGrid`, `hexokit-grid`/`xk-grid`, `electron-builder.grid.yml`, `release-grid`) were retired when Grid cut over to its own `shllai/grid` repository (SHL-139, SHL-140).

- **Managed updates**: `grid update` delegates managed installs to `shll update grid` (which downloads `grid-{version}-{os}-{arch}.tar.gz` + `checksums.txt` from `shllai/grid` releases and invokes `grid update --post-swap`), then runs the desktop (`internal/desktop`, querying `shllai/grid` `/releases/latest` for `grid-desktop-*{arch}.{dmg,AppImage}`) and code-server legs.
- **Ambient updatecheck (`internal/updatecheck`)**: delegates to `shll check-updates --json` and matches `selfToolName = "grid"`.


## Release Flow & CI/CD

The single release script `scripts/release.sh` (`just release [patch|minor|major]`, default `patch`) requires a clean working tree on branch `main` (refusing dirty trees, detached HEAD, and any non-`main` branch without tagging or pushing). It computes the next version from the highest version-sorted plain stable `^v[0-9]+\.[0-9]+\.[0-9]+$` tag (ignoring prerelease tags):

- **First tag**: when no plain `vMAJOR.MINOR.PATCH` tag exists in the repository, `patch` and `minor` start at **`v0.1.0`** (and `major` starts at `v1.0.0`), independent of inherited HexoKit history or prerelease tags.
- **Subsequent bumps**: `patch` (`v0.1.0` → `v0.1.1`), `minor` (`v0.1.0` → `v0.2.0`), `major` (`v0.1.0` → `v1.0.0`).
- **What's-new reminder**: minor and major bumps check `docs/whats-new/<MAJOR.MINOR>/index.html` before tagging and emit a nonblocking warning when missing or uncheckable; patch bumps skip the check. The script modifies no tracked files.
- **Release tests**: `scripts/test-release.sh` exercises initial `v0.1.0`, subsequent bumps, What's-new reminders, SIGPIPE pipe-buffer safety, and wrong-branch/detached-HEAD/dirty-tree refusals against stubbed Git; `scripts/test-latest-release-tag.sh` exercises tag lookup against real Git. `scripts/test-release-suite.sh` runs both via `just test-release` (wired into `just test` and CI `backend-checks`).

**GitHub Actions** (`.github/workflows/release.yml`): two triggers — `v*` tag push and `workflow_dispatch` with a `bump` choice input (`patch`/`minor`/`major`, guarded to `main` by `prepare`'s `if:`). Top-level workflow `permissions` are `contents: read`, while mutating jobs (`prepare`, `publish`, `desktop-macos`, `desktop-linux`, `desktop-windows`, `publish-desktop-checksums`) scope `contents: write` individually so `build-binary` stays strictly read-only. Every job carries an explicit `timeout-minutes` (`5`–`35`m). Seven job definitions in five layers: `prepare` (ubuntu), a 4-way `build-binary` matrix (ubuntu), `publish` (ubuntu), three native desktop-packaging jobs (`desktop-macos`, `desktop-linux`, `desktop-windows`), and `publish-desktop-checksums` (ubuntu). The retired canary recipe (`just release-grid`), script (`scripts/release-grid.sh`), and workflow (`.github/workflows/release-grid.yml`) are absent.

**`prepare` job**: full-history checkout (`fetch-depth: 0`) → create tag on `workflow_dispatch` via `./scripts/release.sh` → extract `tag` and `version` (`${tag#v}`, leading `v` omitted) → compute `base_tag` for minor-release notes (when `patch == 0` and `minor > 0`) → setup Node 26 + pnpm → build & package `app/code-bridge` (`grid-code-bridge-<version>.vsix`) → stage embedded Go assets (`codebridge/grid-code-bridge.vsix`, `codebridge/VERSION`, `tmux.conf`, with zero `app/frontend` build or SPA embed) and upload `embed-assets` → check `gh release view` and create a **draft** GitHub Release via `softprops/action-gh-release` (`v3.1.1`, `draft: true`, `generate_release_notes: true`, `previous_tag`).

**`build-binary` matrix job** (`needs: prepare`, `strategy.fail-fast: false`, `permissions: contents: read` inherited): runs four parallel `ubuntu-latest` legs for `darwin/arm64`, `darwin/amd64`, `linux/arm64`, and `linux/amd64`. Each leg checks out `needs.prepare.outputs.tag`, runs `actions/setup-go` with `cache: false`, downloads `embed-assets` into `app/backend/build`, compiles both `./cmd/grid` and `./cmd/gridd` with `CGO_ENABLED=0` and `-ldflags "-s -w -X main.version=<version> -X main.telemetryRelease=true"`, packages `grid`, `gridd`, `code-bridge/grid-code-bridge.vsix`, and `code-bridge/VERSION` via `./scripts/package-archive.sh --no-checksums` into `dist/grid-<version>-<os>-<arch>.tar.gz`, and uploads the tarball artifact. (`261230-glez-headless-gridd-server-negotiation`, `261230-78l9-switch-defaults-verify-release-candidates`)

**`publish` job** (`needs: [prepare, build-binary]`): downloads all four `binary-*` tarballs into `dist/`, writes `dist/checksums.txt` (`(cd dist && sha256sum grid-*.tar.gz > checksums.txt)`), uploads `dist/grid-*.tar.gz` and `dist/checksums.txt` via `gh release upload --repo "${{ github.repository }}" --clobber`, and publishes the release (`--draft=false`).

**Desktop-packaging jobs & checksums** — `desktop-macos`, `desktop-linux`, `desktop-windows`, all `needs: prepare` with job-scoped `permissions: contents: write` and `actions/setup-node` (`node-version: 26`) — run in parallel with `build-binary`, install `app/frontend` dependencies and run `scripts/stage-desktop-ui.sh --build` before `electron-builder`, attach directly to the release with `gh release upload --repo "${{ github.repository }}" --clobber`, and upload per-platform SHA256 fragments (`desktop-checksums-{macos,linux,windows}`):

| Job | Runner | Build flag | Artifacts uploaded |
|-----|--------|-----------|--------------------|
| `desktop-macos` | `[self-hosted, parallels-macos]` | `--mac` (conditional Developer ID + notarization + stapling when `CSC_LINK` is set; ad-hoc fallback with `CSC_IDENTITY_AUTO_DISCOVERY: "false"` otherwise) | `grid-desktop-<version>-{arm64,x64}.dmg` + `macos.sha256` |
| `desktop-linux` | `ubuntu-latest` | `--linux` | `grid-desktop-<version>-{x86_64,arm64}.AppImage` + `linux.sha256` |
| `desktop-windows` | `windows-latest` | `--win` (`shell: bash`) | `grid-desktop-<version>-x64.exe` + `windows.sha256` |

**`publish-desktop-checksums` job** (`needs: [prepare, desktop-macos, desktop-linux, desktop-windows]`, `if: always() && prepare succeeded && at least one desktop job succeeded`, `permissions: contents: write`, `timeout-minutes: 5`): downloads all `desktop-checksums-*` fragments, sorts them deterministically (`LC_ALL=C sort -k2`) into `grid-desktop-checksums.txt`, validates every line matches `^[0-9a-f]{64}  grid-desktop-`, and uploads `grid-desktop-checksums.txt` to the release via `gh release upload --clobber` so `shll install grid-desktop` and `grid desktop install` verify desktop packages fail-closed while keeping server `publish` decoupled from desktop runners. (`261230-78l9-switch-defaults-verify-release-candidates`)

**macOS runner & conditional signing/notarization** (see `.github/SELF_HOSTED_MACOS.md`): `desktop-macos` targets `[self-hosted, parallels-macos]` (`timeout-minutes: 35`), requiring `actions/runner >= v2.327.1` (for `node24` JS actions), `/opt/homebrew/opt/node@26/bin` as fallback on `PATH` (while `actions/setup-node` installs Node 26 `darwin-arm64`), Command Line Tools / Xcode (`codesign`, `notarytool`, `stapler`), `hdiutil`, and `gh`. `app/desktop/electron-builder.yml` enables `hardenedRuntime: true`, `gatekeeperAssess: false`, `entitlements` + `entitlementsInherit` (`build/entitlements.mac.plist`), `mac.notarize: true`, and `dmg.sign: true`. When `CSC_LINK` is set (from `shllai` org secrets), `desktop-macos` fails closed on missing `CSC_KEY_PASSWORD` or notarization creds (App Store Connect API key primary, Apple ID fallback), builds with `--config.forceCodeSigning=true`, notarizes and staples each `.dmg` via `xcrun notarytool submit --wait` + `xcrun stapler staple`, and hard-gates on `codesign --verify --deep --strict`, `Developer ID Application` authority + Hardened Runtime `runtime` flag (+ `TeamIdentifier`), `spctl --assess --type execute`, and `xcrun stapler validate` over `.app` and `.dmg`. When `CSC_LINK` is absent (forks / local `scripts/build-desktop.sh`), it falls back to `CSC_IDENTITY_AUTO_DISCOVERY=false` + `--config.mac.notarize=false` with `after-pack.js` applying deep ad-hoc signing and `codesign --verify --deep --strict` gating every `.app`.

**CI workflows & pinned action runtimes** (`.github/workflows/ci.yml`, `pages.yml`, `release.yml`): project Node steps (`actions/setup-node` `node-version: 26`) cover `frontend`, `code-bridge`, `e2e`, `desktop`, `prepare`, and `desktop-*`, distinct from each GitHub Action's `runs.using` JS runtime (`node24`, or `composite`). Every action across all three workflows is pinned to a 40-character commit SHA with a `# vX.Y.Z` version comment (`checkout@v7.0.1`, `setup-go@v7.1.0`, `setup-node@v7.2.0`, `cache@v6.1.0`, `pnpm/action-setup@v6.1.1`, `setup-just@v4`, `upload-artifact@v7.0.2`, `download-artifact@v8.0.2`, `upload-pages-artifact@v5.0.1`, `deploy-pages@v5.0.1`, `action-gh-release@v3.1.1`). In `ci.yml`, `code-bridge` pins pnpm from `app/code-bridge/package.json` (`pnpm@10.33.0`), `e2e` and `desktop` run on `ubuntu-latest` (`26.04`, supported by `@playwright/test: ^1.66.0`), `e2e` runs `playwright install --with-deps chromium` with `~/.cache/ms-playwright` cached, `desktop` builds and stages `app/desktop/dist/ui/` via `scripts/stage-desktop-ui.sh --build`, verifies `app/desktop/release/linux-unpacked/resources/app.asar` contains staged `ui/index.html` via `electron-builder --linux --dir --publish never` on shard 1, and passes `GRID_DESKTOP_SKIP_UI_BUILD=1` to `xvfb-run -a just test-desktop-e2e`, and every job defines `timeout-minutes` (`5`–`15`m) with `6`-minute test-step ceilings. (`261230-qj9h-modernize-ci-workflows-optimize-shards`, `261230-n0oq-packaged-electron-ui-two-hosts`)

**Help-tree publish to shll.ai — pull, not push:** the release workflow carries no push step or tap token; `shll` installs Grid directly from `shllai/grid` GitHub Releases (`grid-{version}-{os}-{arch}.tar.gz` + `checksums.txt`).

## Pinned Test `gmux` and `tmux`

- **Pinned `shllai/gmux`**: `configs/gmux/pinned-version.env` pins `GMUX_VERSION` (currently `0.1.4`) and four platform SHA256 digests from `https://github.com/shllai/gmux/releases/download/v<GMUX_VERSION>/checksums.txt`. `scripts/ensure-pinned-gmux.sh` verifies SHA256 fail-closed, extracts `gmux` and `gmuxd` into `${GRID_GMUX_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/grid/gmux}/${GMUX_VERSION}/bin`, verifies both `gmux --version` and `gmuxd --version`, and prints the `bin` dir for `PATH` prepending (`just test-pinned-gmux` tests it; `GRID_TEST_STOCK_GMUX=1` opts out).
- **Pinned `shllai/tmux`**: `configs/tmux/pinned-version.env` pins `TMUX_VERSION` and four SHA256 digests from `https://github.com/shllai/tmux/releases/download/v<TMUX_VERSION>/checksums.txt`. `scripts/ensure-pinned-tmux.sh` caches under `${GRID_TMUX_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/grid/tmux}/${TMUX_VERSION}/bin` (`just test-pinned-tmux`). CI (`backend-test`, `backend-checks`, `e2e`, `desktop`) caches and installs both pinned `tmux` and pinned `gmux` (the legacy `backend-stock-tmux` stock-tmux compatibility lane is retired; pinned `tmux` remains only until `gridd` and Host Operator migrate off `grid-daemon` tmux).


## What's new publishing

`.github/workflows/pages.yml` publishes Grid's What's new archive and feed exclusively to `shllai/grid`'s own GitHub Pages destination (`https://shllai.github.io/grid/`, matching `WHATS_NEW_BASE` in `app/frontend/src/lib/whats-new.ts` and independent of HexoKit's `releases.hexokit.com`). It runs on `main` pushes touching `docs/whats-new/`, `cmd/whats-new/`, `internal/announce/`, Go module files, `scripts/latest-release-tag.sh`, or `.github/workflows/pages.yml`, after successful `Release` workflow runs, and on `workflow_dispatch`. `scripts/latest-release-tag.sh` resolves the newest plain `vMAJOR.MINOR.PATCH` tag (failing closed when none exists); `pages.yml` skips build and deploy cleanly before the first stable tag (`v0.1.0`) so it never publishes an unbounded feed or breaks `main` pre-release. Once tagged, `go run ./cmd/whats-new --output ../../_site --released-through "$latest"` publishes `welcome/` plus release posts with minor `<=` the latest tag (leaving inherited historical HexoKit `3.28`–`4.0` folders out of `v0.1.0` builds).

`just whats-new-preview` builds and serves the upcoming-inclusive preview locally with `VITE_WHATS_NEW_BASE` printed for `just dev`.

## Historical Provenance: HexoKit Homebrew Bridge

Historical HexoKit (`shllai/hexokit`) releases previously transitioned users off `sahil87/homebrew-tap` (`Formula/hexokit.rb`, frozen at `v3.44.0`) onto direct `shll` installs. Standalone Grid (`shllai/grid`) distributes exclusively through GitHub Releases and `shll` (no Homebrew tap formula updates in CI). The Design Decisions below retain historical HexoKit provenance alongside Grid's standalone cutover.


## Design Decisions

### Prebuilt binaries over build-from-source Homebrew formula
**Decision**: Ship cross-compiled binaries via GitHub Release.
**Why**: Zero build dependencies on the user's machine (no Go, Node.js, pnpm). Faster install.
**Rejected**: Build-from-source formula (like tu), which requires all build tools.
*Introduced by*: 260317-ukyz-homebrew-deployment

### Desktop packages ride the release train as parallel dependent jobs behind `prepare`, not a separate workflow
**Decision**: `desktop-macos`, `desktop-linux`, and `desktop-windows` sit in `release.yml` behind `needs: prepare` alongside the 4-way `build-binary` matrix, consume `prepare`'s `tag`/`version` outputs, and upload to the draft (or published) release `prepare` created. Steps are inline rather than a call to `scripts/build-desktop.sh`.
**Why**: One trigger surface and one version source keeps every desktop artifact's version identical to the server-binary version by construction, `needs: prepare` gives both the ordering guarantee (the draft GitHub Release exists before upload) and free skip-propagation when `prepare`'s `main` guard skips it, and running desktop jobs in parallel with Go cross-compilation removes ~6 minutes of idle waiting. Inline steps because the script derives its version from `git describe`, which a shallow CI checkout cannot be trusted for, and its icon-existence check is redundant against a committed icon.
**Rejected**: A standalone desktop workflow (needs its own trigger, its own tag resolution, and a way to wait for the release to exist); gating desktop jobs behind Go compilation (`needs: release`, blocking desktop jobs for ~6m even though they use no Go or frontend artifacts); `continue-on-error` on the jobs (a silently missing artifact is worse than a red run — `publish` depends only on `[prepare, build-binary]` so server artifacts still publish either way).
*Introduced by*: 260729-5uae-desktop-shell-release-ci, 261226-etby-speed-up-release-workflow

### Parallel `prepare` → `build-binary` matrix → `publish` with `cache: false`, `-s -w`, and `pigz`
**Decision**: Split release binary building into `prepare` (tag/version + frontend + code-bridge + draft release), four parallel `build-binary` matrix jobs (`cache: false`, `-ldflags "-s -w ..."`, `pigz` with `tar -czf` fallback), and `publish` (`checksums.txt` + `gh release upload` + `gh release edit --draft=false`).
**Why**: Go keys its build cache by `(GOOS, GOARCH, CGO_ENABLED)`, so sequential cross-compilation on one runner spent 5m 31s (~82% of the job) compiling four targets cold. GitHub Actions scopes tag caches per ref, so `setup-go`'s default cache had a 0% hit rate on tags and wrote ~848 MB orphaned caches per release; cold `go mod download` takes ~4s. Stripping DWARF (`-s -w`) keeps panic stack traces via `.gopclntab` while shrinking tarballs and speeding up link and `pigz` compression.
**Rejected**: Single-runner sequential cross-compile loop; cross-workflow restore of `main`'s 583 MB `-race` build cache (slower to unpack than a 4s module download).
*Introduced by*: 261226-etby-speed-up-release-workflow

### Cancel superseded `main` CI runs
**Decision**: `.github/workflows/ci.yml` sets `concurrency.cancel-in-progress: true` for all refs including `refs/heads/main`.
**Why**: Keeping `cancel-in-progress: false` on `main` queued sequential 19-job CI runs during rapid PR merges. Cancelling superseded `main` runs ensures CI always verifies tip-of-`main` and warms default-branch caches without runner pile-up.
**Rejected**: Dropping `push: branches: [main]` (loses default-branch cache warming and post-merge verification on tip-of-`main`).
*Introduced by*: 261226-etby-speed-up-release-workflow

### One job per desktop platform on a native runner, sharing a single step shape
**Decision**: Three sibling jobs rather than one matrix job or a wine cross-compile from the ubuntu runner; `desktop-windows` sets `defaults.run.shell: bash` so the shared `cd app/desktop && …` step bodies are byte-identical across all three.
**Why**: The jobs are only *mostly* alike — mac adds a signing env var and the `codesign --verify --deep --strict` hard gate, and each uploads a different artifact glob — so a matrix would need per-leg conditionals for the mac-only steps, which is the shape a matrix is supposed to remove. Native runners keep each platform's packaging on its own toolchain with no emulation layer to debug, and runner minutes are not a constraint here.
**Rejected**: A `strategy.matrix` over runner+flag (the mac-only signing/verify steps force `if:` conditionals per leg); wine cross-compilation of the Windows target from ubuntu (one fewer job, a whole extra failure surface); PowerShell on the Windows job (forks the step bodies from its two siblings).
*Introduced by*: 260730-ler1-desktop-windows-linux-packaging

### Zero SPA embedding in Go binaries (`grid` and `gridd`)
**Decision**: Embed only `CodeBridge` and `TmuxConfig` in `app/backend/build/embed.go`, omit any frontend SPA embed package from both `./cmd/grid` and `./cmd/gridd`, and enforce zero SPA embed dependency across both commands in `TestGriddZeroFrontendEmbedDependency` (`go list -deps`).
**Why**: Packaged `Grid.app` (`grid-app://ui/`) is the default client and headless `gridd` is the default server; removing the mandatory SPA embed (~37 MB including viewer assets) decouples Go CLI/server builds and CI release archives from `app/frontend` while preserving filesystem SPA serving (`mountFilesystemSPA`) for local `just dev` and web E2E harnesses.
**Rejected**: Retaining `frontendembed` in `./cmd/grid` or behind Go build tags (keeps frontend toolchain coupling in Go release builds and adds dual-build matrix complexity).
*Introduced by*: 261230-78l9-switch-defaults-verify-release-candidates

### Single-writer `publish-desktop-checksums` job for `grid-desktop-checksums.txt`
**Decision**: Have each `desktop-{macos,linux,windows}` job upload a per-OS `.sha256` artifact fragment and assemble/upload `grid-desktop-checksums.txt` in a dedicated `publish-desktop-checksums` job (`needs: [prepare, desktop-macos, desktop-linux, desktop-windows]`, `if: always()`) without gating server `publish`.
**Why**: A single writer prevents parallel desktop jobs from racing or clobbering `grid-desktop-checksums.txt` on `gh release upload`, still publishes digests for every platform that succeeded, satisfies `shll install grid-desktop` fail-closed verification, and preserves `publish` independence from macOS/Windows runners.
**Rejected**: Concurrent in-job appends/uploads of a shared checksum file (race condition) or folding desktop checksums into `publish` (blocks server releases on desktop packaging runners).
*Introduced by*: 261230-78l9-switch-defaults-verify-release-candidates

### Shared archive staging script (`scripts/package-archive.sh`) for local and CI builds
**Decision**: Centralize `grid-{version}-{os}-{arch}.tar.gz` assembly (`grid`, `gridd`, `code-bridge/grid-code-bridge.vsix`, `code-bridge/VERSION`), entry verification (`tar -tzf`), and `checksums.txt` generation in `scripts/package-archive.sh`, invoked by `scripts/build.sh` (`--archive` / `just build-candidate-archive`) and `.github/workflows/release.yml` (`build-binary`).
**Why**: Prevents archive layout or permission drift between local candidate fixtures and GitHub release tarballs for `shll` installers.
**Rejected**: Maintaining separate `tar` and staging commands inline in `build.sh` and `release.yml`.
*Introduced by*: 261230-glez-headless-gridd-server-negotiation

### Static `exportToSvg` over the interactive excalidraw viewer
**Decision**: `.excalidraw` documents render to a static SVG via the pinned `@excalidraw/utils@0.1.4` `exportToSvg` export in a lazy chunk; the compile-time contract is a locally declared typed adapter (`ExcalidrawUtils`/`ExcalidrawSceneInput`) because the package's own d.ts references unresolvable sibling type packages.
**Why**: The viewer is read-only; the editor bundle is heavy and adds interactivity nobody asked for, and the exact-version pin plus local adapter keep the runtime signature fixed. The built graph contains zero editor code (no React/radix), and the upgrade path to an interactive viewer stays open.
**Rejected**: The full `@excalidraw/excalidraw` editor/viewer embed — weight and scope. (The registry `latest` dist-tag points at a test build; 0.1.4 is the pinned stable.)
*Introduced by*: 260908-krov-present-viewer-shell

### Viewer assets fully embedded — inlined fonts, no CDN
**Decision**: Everything the viewer loads is same-origin embedded build output; the excalidraw utils bundle's fonts (including CJK Xiaolai unicode-range subsets) ride as base64 woff2 data URIs inside the lazy chunk, making it ~19.6MB.
**Why**: Remote hosts and the desktop shell must work offline, and the intake's all-assets-same-origin constraint admits no CDN fallback. The size is acceptable because the chunk loads only for `.excalidraw` URLs via dynamic import — markdown and the SPA never pay it.
**Rejected**: CDN font fallbacks (violates the offline contract); shipping font files through `public/` copies plus an asset-path mechanism (extra build wiring for assets the bundle already carries); a hard bundle-size budget (none exists).
*Introduced by*: 260908-krov-present-viewer-shell

### Version injection at build time
**Decision**: The build injects its selected version through `-X main.version=...`.
**Why**: Release tagging supplies the version without a source edit.
**Rejected**: A Go constant that changes for each release.
*Introduced by*: 260317-ukyz-homebrew-deployment

### Version rides the state socket; no `GET /api/version`
**Decision**: The ldflags version is seeded into the server-global `version` slot and replayed once after `hello` over the state socket; there is no dedicated HTTP endpoint.
**Why**: The socket connect is the moment the client needs it, and the reconnect after a `xk update`-driven daemon restart delivers a *different* version, which is exactly the signal the frontend's auto-reload guard keys on.
**Rejected**: A `GET /api/version` endpoint; the SSE stream as the transport (the state socket carries it).
*Introduced by*: 260713-4zap-update-notify-one-click-upgrade, 260716-qf3j-state-socket

### Help-tree publish to shll.ai is pull, not push
**Decision**: shll.ai runs `xk help-dump` itself on a schedule; the release job carries no publish step and no `SHLLAI_TOKEN`.
**Why**: A push step would be redundant work and a redundant attack surface — dual writers to `help/run-kit.json` could race.
**Rejected**: A push step in which each toolkit CLI produces its help JSON in CI and PRs it into shll.ai.
*Introduced by*: 260603-iak3-teardown-shllai-publish-ci

### Formula declares no runtime `depends_on`
**Decision**: Neither code-server nor tmux is a formula dependency; rk installs code-server itself (digest-verified standalone tarball under `<state>/code-server/bin/`), tmux is host-provided.
**Why**: Homebrew's code-server formula is deprecated and pinned upstream since it bundles non-FOSS `@github/copilot` from 4.113.0; depending on it would make `brew install run-kit` itself fail when upstream disables it.
**Rejected**: `depends_on "code-server"` in the formula.
*Introduced by*: 260813-oid2-own-code-server-install

### Command names: `hexokit` real binary, `rk` canonical short name
**Decision**: `hexokit` is the long command name (formula `Formula/hexokit.rb`, class `Hexokit`, real binary `hexokit`, with `rk`, `xk`, `run-kit` symlinks); `rk` is the canonical, permanently-supported short name. Internals (module path, `cmd/xk/`, `RK_*`, socket/session names, build outputs, tarball names) stay `rk`.
**Why**: The Homebrew-core unqualified-install conflict that would otherwise force the short name does not apply — the shll meta-CLI always installs fully qualified. `rk` stays on PATH indefinitely because installed `xk agent setup` hooks embed `/opt/homebrew/bin/rk` and fab-kit skills gate on `command -v rk`.
**Rejected**: Keeping `rk` as the canonical name; dropping the `rk` alias.
*Introduced by*: 260926-tza7-hexokit-formula-release, 260709-gidk-swap-canonical-cli-name-run-kit, 260707-ook7-run-kit-command-alias

### Static Cobra `Use` string, not argv[0]-dynamic
**Decision**: `Use: "hexokit"` + matching `Short` are static strings.
**Why**: help-dump determinism — shll.ai regenerates the help JSON on a schedule and its output must not depend on which name invoked the CLI.
**Rejected**: argv[0]-dynamic `Use`.
*Introduced by*: 260709-gidk-swap-canonical-cli-name-run-kit

### Hexokit-primary keg detection with a legacy `run-kit` keg fallback
**Decision**: `internal/selfpath` recognizes the `hexokit` keg first and the `run-kit` keg as a fallback, each mapping to its own `<prefix>/bin/<keg>` stable symlink; `xk update` targets `sahil87/tap/hexokit`. The `/Cellar/rk/` keg is not recognized.
**Why**: The binary ships only in the `hexokit` formula, so the hexokit keg is what it must recognize. The `run-kit` keg is kept because a binary stranded there by an incomplete brew rename migration would otherwise lose self-update and hand out a version-pinned `RK_BIN`. `/Cellar/rk/` needs nothing: an old binary runs its own old logic and brew's `formula_renames` redirects its upgrade.
**Rejected**: An exclusive `/Cellar/hexokit/` marker — a few lines cheaper, but an unmigrated keg would silently lose self-update.
*Introduced by*: 260926-tza7-hexokit-formula-release, 260709-gidk-swap-canonical-cli-name-run-kit

### Central `internal/buildid` package with closed-set `Channel` enum
**Decision**: Own build-time channel identity in `app/backend/internal/buildid` via a closed-set `Channel` type (`ChannelStable`, `ChannelGrid`), link-time `-X hexokit/internal/buildid.rawChannel=grid`, and a pure `Profile` struct, alongside `MatchesPrereleaseTag` and `ComparePrereleaseTags`.
**Why**: `internal/*` packages (`apphome`, `portpolicy`, `daemon`, `autostart`, `desktop`, `tailnet`, `updatecheck`) cannot import `main`; one central package eliminates scattered string comparisons, satisfies the closed-set enum rule, avoids duplicate tag-parsing logic, and exposes `OverrideForTest` so both profiles run inside one `go test ./...` pass.
**Rejected**: Stamping `main.channel` and threading a string into every package constructor (high churn); Go build tags `//go:build grid` (doubles compilation matrix for tests and prevents testing both profiles in one run).
*Introduced by*: 261228-wni0-grid-canary-identity-prerelease

### Sibling `release-grid.yml` workflow with `!v*-grid.*` exclusion in `release.yml`
**Decision**: Publish Grid canary prereleases from `.github/workflows/release-grid.yml` (`Release Grid (Canary)`, `--prerelease --latest=false`) and exclude `!v*-grid.*` in `.github/workflows/release.yml` (plus `./scripts/latest-release-tag.sh` on `workflow_dispatch` and plain-stable tag filtering in `scripts/release.sh`).
**Why**: Keeps stable `release.yml` isolated and risk-free, guarantees `.github/workflows/pages.yml` (`workflow_run: workflows: [Release]`) never triggers on canary tags, and keeps `workflow_dispatch` on `grid` separate from `main`.
**Rejected**: Branching inside `release.yml` with `if:` conditionals across every job (risks publishing a canary tag as stable `latest` or firing What's New Pages).
*Introduced by*: 261228-wni0-grid-canary-identity-prerelease

### Project Node 26 paired with `node24` SHA-pinned actions and job-scoped release write permissions
**Decision**: Set `actions/setup-node` `node-version: 26` across CI and release jobs while keeping all GitHub Actions pinned by 40-char commit SHA on the `node24` Actions runner runtime (or `composite`), scoping `release.yml` `contents: write` per mutating job under top-level `contents: read`.
**Why**: Project toolchains (`@types/node: ^26.6.12`, Vite 8, Vitest 5, Playwright `^1.66.0`, Electron 45) run on Node 26 LTS across Linux/macOS/Windows, whereas GitHub's runner runtime executes JS actions under `node24` (requiring `actions/runner >= v2.327.1` on self-hosted runners). Scoping `contents: write` per job keeps the 4-way `build-binary` matrix read-only.
**Rejected**: Staying on Node 24 for project commands; granting workflow-wide `contents: write` to `build-binary`; using mutable major tags (`@v4`/`@v7`).
*Introduced by*: 261230-qj9h-modernize-ci-workflows-optimize-shards

### Stage `app/frontend/dist/` into `app/desktop/dist/ui/` at desktop compile and package time
**Decision**: Build and atomically copy `app/frontend/dist/` into `app/desktop/dist/ui/` via `scripts/stage-desktop-ui.sh` (`--build`, `--if-needed`, `--if-present`) during `scripts/build-desktop.sh`, `scripts/compile-desktop.sh`, CI `desktop`, and release `desktop-*` jobs, packaging `dist/**` via `electron-builder` without committing built bundle assets or coupling `scripts/build.sh`.
**Why**: Keeps `app/desktop/dist/ui/` fresh across local E2E, CI unpacked `app.asar` verification, and multi-platform release builds while keeping Go server (`grid`/`gridd`) and desktop (`Grid.app`) pipelines decoupled and git history clean.
**Rejected**: Checking built frontend artifacts into git or downloading `embed-assets` from Go release jobs into desktop packaging jobs.
*Introduced by*: 261230-n0oq-packaged-electron-ui-two-hosts
