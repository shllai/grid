import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { join } from "node:path";
import {
  desktopProfile,
  hasExplicitUserDataOverride,
  resolveUserDataIsolation,
} from "./channel";

describe("desktopProfile", () => {
  it("returns Grid standalone desktop identity isolated from HexoKit", () => {
    const p = desktopProfile();
    assert.equal(p.productName, "Grid");
    assert.equal(p.userDataDirName, "grid-desktop");
    assert.equal(p.configHomeName, "grid");
    assert.deepEqual(p.cliBinaryCandidates, ["grid"]);
    assert.equal(p.cliFallbackBinary, "grid");
    assert.equal(p.cliDisplayName, "grid");
    assert.equal(p.defaultPort, 6133);
    assert.equal(p.linuxDesktopEntryName, "grid-desktop.desktop");
  });

  it("returns defensive copies of cliBinaryCandidates", () => {
    const a = desktopProfile();
    a.cliBinaryCandidates.push("mutated");
    assert.deepEqual(desktopProfile().cliBinaryCandidates, ["grid"]);
  });
});

describe("userData isolation", () => {
  it("detects --user-data-dir flag forms and GRID_DESKTOP_USER_DATA env override", () => {
    assert.equal(hasExplicitUserDataOverride(["electron", "."], {}), false);
    assert.equal(hasExplicitUserDataOverride(["electron", "--user-data-dir=/tmp/u"], {}), true);
    assert.equal(hasExplicitUserDataOverride(["electron", "--user-data-dir", "/tmp/u"], {}), true);
    assert.equal(hasExplicitUserDataOverride(["electron", "--", "--user-data-dir=/tmp/u"], {}), false);
    assert.equal(
      hasExplicitUserDataOverride(["electron", "."], { GRID_DESKTOP_USER_DATA: "/tmp/custom" }),
      true,
    );
    assert.equal(
      hasExplicitUserDataOverride(["electron", "."], { GRID_DESKTOP_USER_DATA: "   " }),
      false,
    );
  });

  it("isolates Grid userData to <appData>/grid-desktop when no override is active", () => {
    const p = desktopProfile();
    const appData = "/Users/test/Library/Application Support";
    assert.deepEqual(resolveUserDataIsolation(p, appData, ["Grid"], {}, false), {
      isolate: true,
      appName: "Grid",
      userDataPath: join(appData, "grid-desktop"),
    });
  });

  it("skips isolation when --user-data-dir switch, argv flag, or env override is present", () => {
    const p = desktopProfile();
    const appData = "/Users/test/Library/Application Support";
    assert.deepEqual(resolveUserDataIsolation(p, appData, ["Grid"], {}, true), { isolate: false });
    assert.deepEqual(
      resolveUserDataIsolation(p, appData, ["Grid", "--user-data-dir=/tmp/pw"], {}, false),
      { isolate: false },
    );
    assert.deepEqual(
      resolveUserDataIsolation(p, appData, ["Grid"], { GRID_DESKTOP_USER_DATA: "/tmp/u" }, false),
      { isolate: false },
    );
  });
});
