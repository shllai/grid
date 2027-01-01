---
type: memory
description: "Standalone grid and gridd binaries, archive contents, packaged Electron UI, release tags, desktop signing and checksum publication."
---
# Grid builds and release assets

**Domain**: grid/platform

## Artifact boundaries

`app/backend/internal/buildid.Current()` supplies the runtime identity used across the CLI, server, service managers and installers. The repository is `shllai/grid`, the app bundle is `ai.shll.grid` and desktop downloads start with `grid-desktop-`. Config, state and user services have independent names so running other toolkit products alongside Grid does not overwrite their installations.

`just build` runs `scripts/build.sh`. It copies the canonical tmux config into the Go build directory, builds and packages `app/code-bridge` with pnpm, stages its VSIX and VERSION, then builds `dist/grid` and `dist/gridd` with `CGO_ENABLED=0`. The version comes from the Git tag with a development fallback. Neither Go binary embeds the React SPA. A local build with a version string also lacks the [telemetry release stamp](/grid/platform/telemetry.md).

`just build-candidate-archive` and CI share `scripts/package-archive.sh`. The installer contract for `grid-{version}-{os}-{arch}.tar.gz` contains these paths.

```text
grid
gridd
code-bridge/grid-code-bridge.vsix
code-bridge/VERSION
```

Check the [bridge's lookup order](/grid/platform/code-bridge.md) when an extracted candidate behaves differently from a development build. The gmux engine comes from its own release.

## Release path

`scripts/release.sh` backs `just release`. It requires a clean checkout on main, selects stable `vMAJOR.MINOR.PATCH` tags and pushes the new tag to origin. Patch is the default. Without a stable tag, patch and minor start at v0.1.0 and major starts at v1.0.0. The minor/major check for a [What's New post](/grid/platform/announcements.md) is advisory. Use `just test-release` for the isolated release, `/link` bootstrap (`scripts/link.sh`), and Grid Pages staging (`scripts/stage-pages.sh`, `configs/pages/link-gate.env`) tests.

`.github/workflows/release.yml` handles tag pushes and manual dispatch. The binary matrix builds macOS and Linux for amd64 and arm64. Publishing writes `checksums.txt` for these archives. Desktop packaging uses `scripts/stage-desktop-ui.sh` to place the local React bundle in `app/desktop/dist/ui/` before Electron packaging.

| Desktop job | Artifact and checks |
|---|---|
| macOS on the Parallels self-hosted runner | DMGs. With `CSC_LINK` set, the job requires a signing password and complete API-key or Apple-ID notarization credentials. Without the certificate it uses ad hoc signing. See `.github/SELF_HOSTED_MACOS.md`. |
| Linux | AppImage builds for x86_64 and arm64 |
| Windows | x64 executable |

Each platform uploads a checksum fragment. The single `publish-desktop-checksums` job combines available fragments, sorts by filename, validates them and uploads `grid-desktop-checksums.txt`. It can publish the successful platforms even if another failed. Check individual jobs before inferring platform coverage from the presence of the checksum file.
