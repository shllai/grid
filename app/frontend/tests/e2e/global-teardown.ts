import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";

export function reapGmuxdDir(stateHome: string) {
  const tryReapPidFile = (pidPath: string) => {
    let pid = 0;
    try {
      pid = Number.parseInt(readFileSync(pidPath, "utf8").trim(), 10);
    } catch {
      return;
    }
    if (!Number.isInteger(pid) || pid <= 0) return;
    try {
      process.kill(pid, 0);
    } catch {
      return;
    }
    try {
      process.kill(-pid, "SIGTERM");
    } catch {
      // May not be a process group leader.
    }
    try {
      process.kill(pid, "SIGTERM");
    } catch {
      // Best-effort.
    }
  };

  for (const appDir of ["grid", "hexokit"]) {
    const muxDir = join(stateHome, appDir, "mux");
    tryReapPidFile(join(muxDir, "gmuxd.pid"));
    let entries: string[];
    try {
      entries = readdirSync(muxDir);
    } catch {
      continue;
    }
    for (const name of entries) {
      tryReapPidFile(join(muxDir, name, "gmuxd.pid"));
    }
  }
}

export default function globalTeardown() {
  // Family anchor when the harness provides it (per-worktree isolation —
  // trailing hyphen included so only THIS worktree's family matches).
  //
  // No identity, no teardown: the harness (test-e2e.sh / pw.sh) always
  // exports both vars, so unset env means an unmanaged direct
  // `playwright test` run that owns no server of its own. A literal
  // "grid-test-e2e" fallback here would prefix-match EVERY derived family
  // (grid-test-e2e-<token>-…) and kill sibling worktrees' in-flight servers —
  // the exact cross-worktree bleed the derived naming exists to prevent.
  const family = process.env.E2E_TMUX_FAMILY;
  const server = process.env.E2E_TMUX_SERVER;
  if (!family && !server) return;
  const prefix = family ?? server!;

  // Kill the primary e2e server AND any secondary servers tests spun up
  // (…-multi-*, …-msb-*, …-scope-*, …-csw-*) by prefix-scanning the
  // socket directory.
  // Mirrors the shell trap's prefix-complete behavior so a crash/interrupt that
  // skipped a spec's afterAll does not leak sockets. Best-effort throughout:
  // a socket already removed by the shell trap (or a prior afterAll) must not
  // fail teardown.
  //
  // Always include the primary server in the kill set so it is reaped even
  // when getuid is unavailable or the socket dir can't be read — without it,
  // an enumeration failure would silently leak the primary, regressing the
  // prior unconditional `tmux -L <server> kill-server`. The primary is
  // E2E_TMUX_SERVER when set; otherwise the derived form `<family>0` (never
  // the bare anchor — it names no real socket). A Set dedups against the
  // scanned entries.
  const primary = server ?? `${family}0`;
  const sockets = new Set<string>([primary]);

  // A token-less anchor is never a valid single-worktree family: it is a strict
  // prefix of EVERY derived family (grid-test-e2e-<token>-…), so the scan below
  // would reap sibling worktrees' in-flight servers. It reaches here when
  // E2E_TMUX_SERVER is preset to a bare default with no family — e2e-env.sh
  // then collapses E2E_TMUX_FAMILY to the server name as-is. The primary stays
  // in the kill set: it is an exact name, not a prefix.
  const bareAnchor = prefix === "grid-test-e2e" || prefix === "grid-test-e2e-";
  const uid = process.getuid?.();
  // Same rule as tmux and the daemon: <TMUX_TMPDIR or /tmp>/tmux-<uid>.
  const sockDir =
    uid === undefined ? undefined : join(process.env.TMUX_TMPDIR || "/tmp", `tmux-${uid}`);
  if (bareAnchor) {
    console.warn(
      `[e2e teardown] refusing the family sweep: anchor "${prefix}" is a bare default ` +
        `that prefixes every worktree's family. Reaping only the primary "${primary}".`,
    );
  } else {
    try {
      if (sockDir !== undefined) {
        for (const name of readdirSync(sockDir)) {
          if (name.startsWith(prefix)) sockets.add(name);
        }
      }
    } catch {
      // Socket dir missing — fall back to reaping just the primary prefix.
    }
  }

  // tmux does not unlink a killed server's socket file, so each kill is paired
  // with a best-effort rm of the exact file just targeted — leaked files pile up in
  // the socket folder and /api/servers probes every one of them per request.
  // When uid is unavailable the rm is skipped (kill-only): the file path can't
  // be derived, and the shell trap's own paired rm covers it.
  for (const srv of sockets) {
    try {
      execFileSync("tmux", ["-L", srv, "kill-server"], { stdio: "ignore", timeout: 5_000 });
    } catch {
      // Server may already be gone.
    }
    if (sockDir !== undefined) {
      try {
        rmSync(join(sockDir, srv), { force: true });
      } catch {
        // File already gone or unremovable — hygiene only, never fail teardown.
      }
    }
  }

  // Best-effort sweep of isolated gmuxd daemons if XDG_STATE_HOME points to a
  // per-run rig temp dir (test-e2e.sh's EXIT trap also reaps with SIGKILL
  // escalation).
  const stateHome = process.env.XDG_STATE_HOME;
  if (stateHome) {
    reapGmuxdDir(stateHome);
    try {
      for (const entry of readdirSync(stateHome)) {
        if (entry.startsWith("rig")) reapGmuxdDir(join(stateHome, entry));
      }
    } catch {
      // Ignore missing state home.
    }
  }
}
