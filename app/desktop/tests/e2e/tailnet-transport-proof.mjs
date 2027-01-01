#!/usr/bin/env node
// Runnable route-proof orchestrator for SHL-228:
//   1. Spawns the real Go tailnet.Manager + TransportServer + remote TLS servers
//      (`go test -v ./internal/tailnet -run TestTailnetTransportElectronRig`).
//   2. Spawns real Electron 45+ running `_tailnet-proof-electron.cjs` against
//      that live Go transport server, forwarding restart control commands.
//   3. Exits 0 and prints verified latency/throughput measurements on success.

import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { createInterface } from "node:readline";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const desktopDir = resolve(here, "../..");
const backendDir = resolve(here, "../../../backend");
const electronBin = resolve(desktopDir, "node_modules/.bin/electron");
const electronEntry = resolve(here, "_tailnet-proof-electron.cjs");

function buildAndSpawnRig() {
  const tmp = mkdtempSync(join(tmpdir(), "grid-tailnet-rig-"));
  const binPath = join(tmp, "tailnet.test");
  execFileSync("go", ["test", "-c", "-o", binPath, "./internal/tailnet"], {
    cwd: backendDir,
    stdio: "inherit",
  });
  const proc = spawn(binPath, ["-test.v", "-test.run", "^TestTailnetTransportElectronRig$"], {
    cwd: backendDir,
    env: { ...process.env, GRID_RUN_ELECTRON_RIG: "1" },
    stdio: ["pipe", "pipe", "pipe"],
  });
  return { proc, cleanupDir: () => rmSync(tmp, { recursive: true, force: true }) };
}

function spawnElectron(rigConfig) {
  const args = [electronEntry, "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage"];
  const useXvfb = process.platform === "linux" && !process.env.DISPLAY;
  const cmd = useXvfb ? "xvfb-run" : electronBin;
  const finalArgs = useXvfb ? ["-a", electronBin, ...args] : args;
  return spawn(cmd, finalArgs, {
    cwd: desktopDir,
    env: {
      ...process.env,
      GRID_PROOF_RIG_JSON: JSON.stringify(rigConfig),
      ELECTRON_ENABLE_LOGGING: "0",
    },
    stdio: ["pipe", "pipe", "pipe"],
  });
}

async function main() {
  const { proc: rig, cleanupDir } = buildAndSpawnRig();
  const rigEvents = [];
  let waitEventResolve = null;

  const nextRigEvent = (timeoutMs = 15000) =>
    new Promise((resolvePromise, rejectPromise) => {
      if (rigEvents.length > 0) {
        resolvePromise(rigEvents.shift());
        return;
      }
      const timer = setTimeout(() => {
        waitEventResolve = null;
        rejectPromise(new Error("timed out waiting for Go rig event"));
      }, timeoutMs);
      waitEventResolve = (ev) => {
        clearTimeout(timer);
        resolvePromise(ev);
      };
    });

  const rigErrChunks = [];
  rig.stderr.on("data", (d) => rigErrChunks.push(d.toString("utf8")));
  const rigRL = createInterface({ input: rig.stdout });
  rigRL.on("line", (line) => {
    if (!line.startsWith("RIG_EVENT ")) return;
    const ev = JSON.parse(line.slice("RIG_EVENT ".length));
    if (waitEventResolve) {
      const fn = waitEventResolve;
      waitEventResolve = null;
      fn(ev);
    } else {
      rigEvents.push(ev);
    }
  });

  const cleanupRig = () => {
    try {
      rig.stdin.write("quit\n");
      rig.stdin.end();
    } catch {
      // ignore
    }
    setTimeout(() => {
      if (!rig.killed) rig.kill("SIGTERM");
    }, 1000).unref();
  };

  try {
    const ready = await nextRigEvent(30000);
    if (ready.event !== "ready") {
      throw new Error(`unexpected initial rig event: ${JSON.stringify(ready)}`);
    }

    const electron = spawnElectron(ready);
    let proofResult = null;
    const elErrChunks = [];
    electron.stderr.on("data", (d) => elErrChunks.push(d.toString("utf8")));

    const elRL = createInterface({ input: electron.stdout });
    elRL.on("line", async (line) => {
      if (line.startsWith("CTRL_REQ ")) {
        const cmd = line.slice("CTRL_REQ ".length).trim();
        rig.stdin.write(`${cmd}\n`);
        try {
          const ack = await nextRigEvent(10000);
          electron.stdin.write(`CTRL_ACK ${JSON.stringify(ack)}\n`);
        } catch (err) {
          electron.stdin.write(`CTRL_ACK ${JSON.stringify({ event: "error", error: String(err) })}\n`);
        }
        return;
      }
      if (line.startsWith("PROOF_PASS ")) {
        proofResult = JSON.parse(line.slice("PROOF_PASS ".length));
      }
    });

    const exitCode = await new Promise((resolveExit) => {
      electron.on("close", (code) => resolveExit(code ?? 1));
    });

    if (exitCode !== 0 || !proofResult) {
      console.error("Electron stderr:\n" + elErrChunks.join(""));
      console.error("Go rig stderr:\n" + rigErrChunks.join(""));
      throw new Error(`Electron route proof failed (exit=${exitCode})`);
    }

    console.log("ELECTRON_ROUTE_PROOF_PASS", JSON.stringify(proofResult));
  } finally {
    cleanupRig();
    setTimeout(cleanupDir, 1500).unref();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
