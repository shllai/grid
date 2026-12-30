/**
 * node:test suite for the update-check pure logic (run via `pnpm run test`
 * after compile — the `hosts.test.ts` convention). Compiled output is
 * excluded from packaging via the electron-builder `files` pattern.
 */
import assert from "node:assert/strict";
import test from "node:test";
import {
  availableUpdateVersion,
  isNewerSemver,
  isUpdateCheckDue,
  isValidGithubReleaseDownloadUrl,
  LATEST_DESKTOP_RELEASE_PAGE_URL,
  parseDesktopStatus,
  parseLatestGithubRelease,
  selectDesktopReleaseAsset,
  updateMenuItems,
  UPDATE_CHECK_INTERVAL_MS,
} from "./update-check";

// Real CLI output shapes (cmd/rk/desktop.go runDesktopStatus — data channel).
const UPDATE_AVAILABLE =
  "Installed: v3.12.7\nLatest:    v3.13.0\nUpdate available — run 'rk desktop update'.\n";
const UP_TO_DATE = "Installed: v3.13.0\nLatest:    v3.13.0\nUp to date.\n";
const NOT_INSTALLED =
  "Installed: not installed\nLatest:    v3.13.0\nRun 'rk desktop install' to install.\n";

// ─── parseDesktopStatus ─────────────────────────────────────────────────────

test("parses the update-available output shape", () => {
  assert.deepEqual(parseDesktopStatus(UPDATE_AVAILABLE), {
    installedVersion: "3.12.7",
    latestVersion: "3.13.0",
    updateAvailable: true,
  });
});

test("parses the up-to-date output shape (no marker)", () => {
  assert.deepEqual(parseDesktopStatus(UP_TO_DATE), {
    installedVersion: "3.13.0",
    latestVersion: "3.13.0",
    updateAvailable: false,
  });
});

test("'Installed: not installed' does not parse as a version", () => {
  assert.deepEqual(parseDesktopStatus(NOT_INSTALLED), {
    installedVersion: null,
    latestVersion: "3.13.0",
    updateAvailable: false,
  });
});

test("keeps pre-release suffixes on parsed versions", () => {
  const report = parseDesktopStatus("Installed: v3.13.0-rc.1\nLatest:    v3.13.0-rc.2\n");
  assert.equal(report.installedVersion, "3.13.0-rc.1");
  assert.equal(report.latestVersion, "3.13.0-rc.2");
});

test("unrecognizable output parses to all-null/false, never throws", () => {
  assert.deepEqual(parseDesktopStatus("rk desktop supports macOS and Linux\n"), {
    installedVersion: null,
    latestVersion: null,
    updateAvailable: false,
  });
  assert.deepEqual(parseDesktopStatus(""), {
    installedVersion: null,
    latestVersion: null,
    updateAvailable: false,
  });
});

// ─── availableUpdateVersion ─────────────────────────────────────────────────

test("derives the latest version when the marker and Latest line are present", () => {
  assert.equal(availableUpdateVersion(UPDATE_AVAILABLE), "3.13.0");
});

test("derives null for up-to-date, not-installed, and garbage output", () => {
  assert.equal(availableUpdateVersion(UP_TO_DATE), null);
  assert.equal(availableUpdateVersion(NOT_INSTALLED), null);
  assert.equal(availableUpdateVersion("no such command"), null);
  assert.equal(availableUpdateVersion(""), null);
});

test("marker without a parseable Latest version derives null (silent, no broken label)", () => {
  assert.equal(availableUpdateVersion("Update available — run 'rk desktop update'.\n"), null);
  assert.equal(
    availableUpdateVersion("Latest:    unknown\nUpdate available — run 'rk desktop update'.\n"),
    null,
  );
});

// ─── isUpdateCheckDue ───────────────────────────────────────────────────────

test("a never-checked (null) timestamp is due", () => {
  assert.equal(isUpdateCheckDue(null, 1_000_000), true);
});

test("a timestamp fresher than the interval is not due", () => {
  const now = 10 * UPDATE_CHECK_INTERVAL_MS;
  assert.equal(isUpdateCheckDue(now - UPDATE_CHECK_INTERVAL_MS + 1, now), false);
  assert.equal(isUpdateCheckDue(now, now), false);
});

test("a timestamp at or past the interval is due", () => {
  const now = 10 * UPDATE_CHECK_INTERVAL_MS;
  assert.equal(isUpdateCheckDue(now - UPDATE_CHECK_INTERVAL_MS, now), true);
  assert.equal(isUpdateCheckDue(now - 2 * UPDATE_CHECK_INTERVAL_MS, now), true);
});

test("a clock that moved backwards is due (negative delta must not suppress checks)", () => {
  const now = 10 * UPDATE_CHECK_INTERVAL_MS;
  assert.equal(isUpdateCheckDue(now + 1, now), true);
  assert.equal(isUpdateCheckDue(now + UPDATE_CHECK_INTERVAL_MS, now), true);
});

// ─── updateMenuItems ────────────────────────────────────────────────────────
// The single source of the Restart-to-Update item group — rendered by both
// the mac App menu and the win/linux File menu (menu.ts cannot run under
// node --test; the contract lives here).

test("null update renders no items (win32, up to date, rk missing, failures)", () => {
  assert.deepEqual(updateMenuItems(null), []);
});

test("an available update renders the labelled enabled item plus a separator", () => {
  assert.deepEqual(updateMenuItems({ latestVersion: "3.21.0", updating: false }), [
    { kind: "item", label: "Restart to Update (v3.21.0 available)…", enabled: true },
    { kind: "separator" },
  ]);
});

test("an in-flight update renders the disabled Updating… item plus a separator", () => {
  assert.deepEqual(updateMenuItems({ latestVersion: "3.21.0", updating: true }), [
    { kind: "item", label: "Updating…", enabled: false },
    { kind: "separator" },
  ]);
});

test("standalone update menu renders Download Update without CLI", () => {
  assert.deepEqual(
    updateMenuItems({
      latestVersion: "0.4.0",
      updating: false,
      mode: "standalone",
      downloadUrl: "https://github.com/shllai/grid/releases/download/v0.4.0/grid-desktop-0.4.0-arm64.dmg",
    }),
    [
      { kind: "item", label: "Download Update (v0.4.0 available)…", enabled: true },
      { kind: "separator" },
    ],
  );
  assert.deepEqual(
    updateMenuItems({ latestVersion: "0.4.0", updating: true, mode: "standalone" }),
    [
      { kind: "item", label: "Opening Download…", enabled: false },
      { kind: "separator" },
    ],
  );
});

test("parseLatestGithubRelease, isNewerSemver, and selectDesktopReleaseAsset handle standalone releases", () => {
  assert.equal(isNewerSemver("0.2.0", "0.1.0"), true);
  assert.equal(isNewerSemver("0.1.0", "0.1.0"), false);
  assert.equal(isNewerSemver("0.1.0", "0.1.0-rc.1"), true);
  assert.equal(isNewerSemver("0.1.0", "0.0.0-dev"), true);

  assert.equal(
    isValidGithubReleaseDownloadUrl(
      "https://github.com/shllai/grid/releases/download/v0.2.0/grid-desktop-0.2.0-arm64.dmg",
    ),
    true,
  );
  assert.equal(isValidGithubReleaseDownloadUrl("https://evil.example/payload.dmg"), false);
  assert.equal(isValidGithubReleaseDownloadUrl("http://github.com/shllai/grid/releases/latest"), false);

  const assets = [
    {
      name: "grid-desktop-0.2.0-arm64.dmg",
      browser_download_url:
        "https://github.com/shllai/grid/releases/download/v0.2.0/grid-desktop-0.2.0-arm64.dmg",
    },
    {
      name: "grid-desktop-0.2.0-x86_64.AppImage",
      browser_download_url:
        "https://github.com/shllai/grid/releases/download/v0.2.0/grid-desktop-0.2.0-x86_64.AppImage",
    },
    {
      name: "grid-desktop-0.2.0-x64.exe",
      browser_download_url:
        "https://github.com/shllai/grid/releases/download/v0.2.0/grid-desktop-0.2.0-x64.exe",
    },
  ];
  assert.equal(selectDesktopReleaseAsset(assets, "darwin", "arm64")?.name, "grid-desktop-0.2.0-arm64.dmg");
  assert.equal(selectDesktopReleaseAsset(assets, "linux", "x64")?.name, "grid-desktop-0.2.0-x86_64.AppImage");
  assert.equal(selectDesktopReleaseAsset(assets, "win32", "x64")?.name, "grid-desktop-0.2.0-x64.exe");

  const parsed = parseLatestGithubRelease(
    {
      tag_name: "v0.2.0",
      draft: false,
      prerelease: false,
      html_url: "https://github.com/shllai/grid/releases/tag/v0.2.0",
      assets,
    },
    "0.1.0",
    "darwin",
    "arm64",
  );
  assert.deepEqual(parsed, {
    latestVersion: "0.2.0",
    updateAvailable: true,
    downloadUrl:
      "https://github.com/shllai/grid/releases/download/v0.2.0/grid-desktop-0.2.0-arm64.dmg",
    releaseNotesUrl: "https://github.com/shllai/grid/releases/tag/v0.2.0",
  });

  // Fallback to release page when no matching asset or untrusted asset URL.
  const noAsset = parseLatestGithubRelease(
    {
      tag_name: "v0.2.0",
      assets: [{ name: "grid-desktop-0.2.0-arm64.dmg", browser_download_url: "https://evil.com/x.dmg" }],
    },
    "0.1.0",
    "darwin",
    "arm64",
  );
  assert.equal(noAsset?.downloadUrl, LATEST_DESKTOP_RELEASE_PAGE_URL);
  assert.equal(parseLatestGithubRelease({ tag_name: "v0.2.0", prerelease: true }, "0.1.0", "darwin", "arm64"), null);
});
