/**
 * Standalone runtime identity for the Grid desktop viewer shell.
 *
 * Deliberately electron-free with zero runtime dependencies so unit tests run
 * under plain `node --test`.
 */
import { join } from "node:path";

export interface DesktopProfile {
  productName: string;
  userDataDirName: string;
  configHomeName: string;
  cliBinaryCandidates: string[];
  cliFallbackBinary: string;
  cliDisplayName: string;
  defaultPort: number;
  linuxDesktopEntryName: string;
}

export type UserDataIsolationPlan =
  | { isolate: false }
  | { isolate: true; appName: string; userDataPath: string };

const GRID_PROFILE: DesktopProfile = {
  productName: "Grid",
  userDataDirName: "grid-desktop",
  configHomeName: "grid",
  cliBinaryCandidates: ["grid"],
  cliFallbackBinary: "grid",
  cliDisplayName: "grid",
  defaultPort: 6133,
  linuxDesktopEntryName: "grid-desktop.desktop",
};

export function desktopProfile(): DesktopProfile {
  return {
    ...GRID_PROFILE,
    cliBinaryCandidates: [...GRID_PROFILE.cliBinaryCandidates],
  };
}

/**
 * True when the caller explicitly pinned a userData directory via Electron's
 * `--user-data-dir` flag (e.g. Playwright e2e / shell demo launchers) or
 * `GRID_DESKTOP_USER_DATA`. Stops scanning argv at the `--` option terminator.
 */
export function hasExplicitUserDataOverride(
  argv: readonly string[],
  env: NodeJS.ProcessEnv = process.env,
): boolean {
  if (env.GRID_DESKTOP_USER_DATA?.trim()) return true;
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--") break;
    if (arg === "--user-data-dir" || arg.startsWith("--user-data-dir=")) return true;
  }
  return false;
}

/**
 * Decide whether main.ts should set `app.setName` and `app.setPath("userData")`
 * BEFORE `app.requestSingleInstanceLock()` so Grid always uses
 * `<appDataDir>/grid-desktop` (isolated from stable HexoKit's `hexokit-desktop`
 * and legacy `Run Kit`), unless an explicit override is active.
 */
export function resolveUserDataIsolation(
  profile: DesktopProfile,
  appDataDir: string,
  argv: readonly string[],
  env: NodeJS.ProcessEnv = process.env,
  hasCliSwitch: boolean = false,
): UserDataIsolationPlan {
  if (hasCliSwitch || hasExplicitUserDataOverride(argv, env)) return { isolate: false };
  return {
    isolate: true,
    appName: profile.productName,
    userDataPath: join(appDataDir, profile.userDataDirName),
  };
}
