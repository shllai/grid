import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { PassThrough } from "node:stream";
import test from "node:test";
import {
  DEFAULT_SSH_REMOTE_PORT,
  SshTunnelManager,
  type TunnelChildLike,
  buildSshTunnelArgs,
  classifySshTunnelError,
  validateSshTunnelConfig,
} from "./ssh-tunnel";

class FakeTunnelChild extends EventEmitter implements TunnelChildLike {
  exitCode: number | null = null;
  killed = false;
  readonly stderr = new PassThrough();
  readonly signals: Array<NodeJS.Signals | number | undefined> = [];

  kill(signal?: NodeJS.Signals | number): boolean {
    this.signals.push(signal);
    this.killed = true;
    if (this.exitCode === null) {
      this.exitCode = 0;
      queueMicrotask(() => this.emit("exit", 0, signal ?? "SIGTERM"));
    }
    return true;
  }
}

test("validateSshTunnelConfig accepts valid targets and rejects credentials, flags, and shell metacharacters", () => {
  assert.deepEqual(validateSshTunnelConfig({ target: "  ubuntu@dev-vm.internal  " }), {
    ok: true,
    config: { target: "ubuntu@dev-vm.internal", remotePort: DEFAULT_SSH_REMOTE_PORT },
  });

  assert.deepEqual(
    validateSshTunnelConfig({
      target: "my-alias",
      remotePort: 7133,
      sshPort: "2222",
      identityFile: "  /Users/me/.ssh/id_ed25519  ",
    }),
    {
      ok: true,
      config: {
        target: "my-alias",
        remotePort: 7133,
        sshPort: 2222,
        identityFile: "/Users/me/.ssh/id_ed25519",
      },
    },
  );

  for (const bad of [
    null,
    {},
    { target: "" },
    { target: "-oProxyCommand=evil" },
    { target: "user@host;rm -rf /" },
    { target: "user@host$(id)" },
    { target: "user@host with space" },
    { target: "http://host:6133" },
    { target: "@host" },
    { target: "user@" },
    { target: "a@b@c" },
    { target: "host", remotePort: 0 },
    { target: "host", remotePort: 70000 },
    { target: "host", sshPort: -1 },
    { target: "host", password: "secret" },
    { target: "host", passphrase: "secret" },
    { target: "host", identityFile: "-----BEGIN OPENSSH PRIVATE KEY-----" },
    { target: "host", identityFile: "-leading" },
  ]) {
    assert.equal(validateSshTunnelConfig(bad).ok, false, JSON.stringify(bad));
  }
});

test("buildSshTunnelArgs builds explicit non-interactive argv slice with strict host-key posture", () => {
  const args = buildSshTunnelArgs(
    {
      target: "ubuntu@vm.example",
      remotePort: 6133,
      sshPort: 2222,
      identityFile: "/home/u/.ssh/id_ed25519",
    },
    45123,
  );
  assert.deepEqual(args, [
    "-N",
    "-T",
    "-o",
    "BatchMode=yes",
    "-o",
    "ExitOnForwardFailure=yes",
    "-o",
    "ServerAliveInterval=15",
    "-o",
    "ServerAliveCountMax=3",
    "-o",
    "ConnectTimeout=10",
    "-p",
    "2222",
    "-i",
    "/home/u/.ssh/id_ed25519",
    "-L",
    "127.0.0.1:45123:127.0.0.1:6133",
    "--",
    "ubuntu@vm.example",
  ]);
  assert.equal(args.some((a) => /StrictHostKeyChecking=no/i.test(a)), false);
});

test("classifySshTunnelError distinguishes missing ssh, host key, auth, port forward, and network failures", () => {
  const missingErr = Object.assign(new Error("spawn ssh ENOENT"), { code: "ENOENT" });
  assert.equal(classifySshTunnelError("", missingErr).code, "ssh_missing");
  assert.equal(
    classifySshTunnelError("Host key verification failed.", undefined, "ubuntu@vm").code,
    "host_key_failed",
  );
  assert.equal(
    classifySshTunnelError("Permission denied (publickey).").code,
    "auth_failed",
  );
  assert.equal(
    classifySshTunnelError("Error: remote port forwarding failed for listen port 6133").code,
    "forward_failed",
  );
  assert.equal(
    classifySshTunnelError("ssh: connect to host vm port 22: Connection refused").code,
    "connection_refused",
  );
});

test("SshTunnelManager connects, tracks unexpected disconnect, tests connection, and stops cleanly", async () => {
  const spawned: Array<{ cmd: string; args: readonly string[]; child: FakeTunnelChild }> = [];
  const statuses: string[] = [];

  const mgr = new SshTunnelManager({
    allocatePortFn: async () => 43210,
    tcpProbeFn: async () => true,
    fetchFn: async () =>
      new Response(
        JSON.stringify({
          status: "ok",
          version: "0.2.0",
          api: { current: 2, min: 2, max: 2 },
          host: { hostname: "vm-box", os: "linux", instanceName: "vm-box" },
        }),
        { status: 200, headers: { "content-type": "application/json" } },
      ),
    spawnFn: (cmd, args) => {
      const child = new FakeTunnelChild();
      spawned.push({ cmd, args, child });
      return child;
    },
    onStatusChange: (s) => statuses.push(`${s.hostId}:${s.state}`),
    pollIntervalMs: 5,
    readyTimeoutMs: 500,
    stopGraceMs: 50,
  });

  const status = await mgr.connect("h1", { target: "ubuntu@vm", remotePort: 6133 });
  assert.equal(status.state, "connected");
  assert.equal(status.localOrigin, "http://127.0.0.1:43210");
  assert.equal(spawned.length, 1);
  assert.equal(spawned[0].cmd, "ssh");

  // Re-connect with identical live config is idempotent.
  const same = await mgr.connect("h1", { target: "ubuntu@vm", remotePort: 6133 });
  assert.equal(same.localOrigin, "http://127.0.0.1:43210");
  assert.equal(spawned.length, 1);

  // Unexpected exit moves state to disconnected.
  spawned[0].child.exitCode = 255;
  spawned[0].child.stderr.write("packet_write_wait: Connection broken by remote host\n");
  spawned[0].child.emit("exit", 255, null);
  assert.equal(mgr.getStatus("h1").state, "disconnected");

  // Test connection probes and immediately cleans up its ephemeral tunnel.
  const probe = await mgr.testConnection({ target: "ubuntu@vm", remotePort: 6133 });
  assert.equal(probe.ok, true);
  assert.equal(probe.instanceName, "vm-box");
  assert.equal(spawned.length, 2);
  assert.equal(spawned[1].child.signals.includes("SIGTERM"), true);

  await mgr.stopAll();
  assert.equal(statuses.includes("h1:connected"), true);
  assert.equal(statuses.includes("h1:disconnected"), true);
});
