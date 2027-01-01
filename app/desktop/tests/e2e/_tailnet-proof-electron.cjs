// Real Electron 45+ route-proof entrypoint for SHL-228.
// Driven by tailnet-transport-proof.mjs against a live Go tailnet.Manager +
// TransportServer + remote TLS servers. Exercises:
//   - Electron session.fetch (net.fetch)
//   - Renderer fetch() from packaged grid-app://ui/ origin (auth + cookie isolation + bad cert rejection)
//   - Renderer upgraded WebSocket (wss://)
//   - Bound guest resource (<iframe src="https://host-a.tail1234.ts.net/present/doc.html">)
//   - Untrusted guest partition isolation
//   - 4 MiB streaming backpressure + SHA-256 verification
//   - Direct non-tailnet HTTPS + local loopback preservation while local gridd is down
//   - Local gridd restart + seamless reconnect with remote work continuity

const assert = require("node:assert/strict");
const { X509Certificate } = require("node:crypto");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { app, BrowserWindow, net, protocol, session } = require("electron");

const {
  authorizeProxyLogin,
  loadTransportDescriptor,
  tailnetSessionProxyConfig,
} = require(join(__dirname, "../../dist/tailnet-transport.js"));

const rigConfig = JSON.parse(process.env.GRID_PROOF_RIG_JSON || "{}");
const caCert = new X509Certificate(readFileSync(rigConfig.caPath));

protocol.registerSchemesAsPrivileged([
  {
    scheme: "grid-app",
    privileges: {
      standard: true,
      secure: true,
      supportFetchAPI: true,
      corsEnabled: true,
    },
  },
]);

function sendControl(cmd) {
  return new Promise((resolve, reject) => {
    const onLine = (line) => {
      if (!line.startsWith("CTRL_ACK ")) return;
      cleanup();
      try {
        resolve(JSON.parse(line.slice("CTRL_ACK ".length)));
      } catch (err) {
        reject(err);
      }
    };
    const cleanup = () => {
      process.stdin.off("data", onData);
    };
    let buf = "";
    const onData = (chunk) => {
      buf += chunk.toString("utf8");
      let nl;
      while ((nl = buf.indexOf("\n")) >= 0) {
        const line = buf.slice(0, nl).trim();
        buf = buf.slice(nl + 1);
        onLine(line);
      }
    };
    process.stdin.on("data", onData);
    process.stdout.write(`CTRL_REQ ${cmd}\n`);
  });
}

function makeStrictCertVerifier(ca) {
  return (request, callback) => {
    try {
      const leaf = new X509Certificate(request.certificate.data);
      const sigOk = leaf.verify(ca.publicKey);
      const hostOk = Boolean(leaf.checkHost(request.hostname) || leaf.checkIP(request.hostname));
      if (sigOk && hostOk) {
        callback(0); // OK
        return;
      }
    } catch {
      // fall through to reject
    }
    callback(-2); // ERR_CERT_INVALID / fail closed
  };
}

const HOST_PAGE_HTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Grid Route Proof</title></head>
<body>
<div id="status">ready</div>
<iframe id="bound-frame" sandbox="allow-scripts allow-same-origin"></iframe>
<script>
window.__proof = {
  async fetchJson(url, opts) {
    const t0 = performance.now();
    const res = await fetch(url, opts);
    const body = await res.json();
    return { status: res.status, body, ms: performance.now() - t0 };
  },
  async fetchText(url, opts) {
    const t0 = performance.now();
    const res = await fetch(url, opts);
    const text = await res.text();
    return { status: res.status, text, ms: performance.now() - t0 };
  },
  async fetchExpectFail(url) {
    try {
      const res = await fetch(url);
      return { failed: false, status: res.status };
    } catch (err) {
      return { failed: true, message: String(err) };
    }
  },
  async openWs(url) {
    const t0 = performance.now();
    return new Promise((resolve, reject) => {
      const ws = new WebSocket(url);
      window.__activeWs = ws;
      window.__wsClosed = false;
      window.__wsClosePromise = new Promise((resClose) => {
        ws.addEventListener("close", (ev) => {
          window.__wsClosed = true;
          resClose({ code: ev.code, reason: ev.reason, wasClean: ev.wasClean });
        });
      });
      ws.addEventListener("open", () => {
        const sendAndRecv = (msg) => new Promise((resMsg, rejMsg) => {
          const onMsg = (ev) => {
            ws.removeEventListener("message", onMsg);
            resMsg(String(ev.data));
          };
          ws.addEventListener("message", onMsg);
          ws.send(msg);
          setTimeout(() => rejMsg(new Error("ws recv timeout")), 5000);
        });
        window.__wsSendAndRecv = sendAndRecv;
        resolve({ opened: true, ms: performance.now() - t0 });
      });
      ws.addEventListener("error", () => reject(new Error("ws connect error")));
    });
  },
  async wsExchange(msg) {
    return window.__wsSendAndRecv(msg);
  },
  async waitWsClose(timeoutMs) {
    return Promise.race([
      window.__wsClosePromise,
      new Promise((_, rej) => setTimeout(() => rej(new Error("ws close timeout")), timeoutMs)),
    ]);
  },
  async loadBoundResource(url) {
    const t0 = performance.now();
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error("bound resource timeout")), 8000);
      const onMsg = (ev) => {
        if (ev.data && ev.data.type === "bound-resource-loaded") {
          clearTimeout(timer);
          window.removeEventListener("message", onMsg);
          resolve({ ...ev.data, originFromEvent: ev.origin, ms: performance.now() - t0 });
        }
      };
      window.addEventListener("message", onMsg);
      document.getElementById("bound-frame").src = url;
    });
  },
  async streamBackpressure(url) {
    const t0 = performance.now();
    const res = await fetch(url);
    if (!res.ok) throw new Error("stream status " + res.status);
    const reader = res.body.getReader();
    const chunks = [];
    let total = 0;
    let reads = 0;
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      chunks.push(value);
      total += value.byteLength;
      reads++;
      if (reads % 8 === 0) {
        await new Promise((r) => setTimeout(r, 2));
      }
    }
    const merged = new Uint8Array(total);
    let off = 0;
    for (const c of chunks) {
      merged.set(c, off);
      off += c.byteLength;
    }
    const digestBuf = await crypto.subtle.digest("SHA-256", merged);
    const hex = Array.from(new Uint8Array(digestBuf)).map((b) => b.toString(16).padStart(2, "0")).join("");
    return { total, reads, sha256: hex, ms: performance.now() - t0 };
  },
};
</script>
</body>
</html>`;

app.whenReady().then(async () => {
  const hostSession = session.fromPartition("persist:grid-proof-host");
  const guestSession = session.fromPartition("persist:rk-web:proof-guest");

  hostSession.protocol.handle("grid-app", () => {
    return new Response(HOST_PAGE_HTML, {
      status: 200,
      headers: {
        "Content-Type": "text/html; charset=utf-8",
        "Content-Security-Policy": "default-src 'self' 'unsafe-inline'; connect-src 'self' http: https: ws: wss:; frame-src http: https:;",
      },
    });
  });

  hostSession.setCertificateVerifyProc(makeStrictCertVerifier(caCert));
  guestSession.setCertificateVerifyProc(makeStrictCertVerifier(caCert));

  let activeDescriptor = loadTransportDescriptor(rigConfig.descriptorPath);
  assert.ok(activeDescriptor, "initial transport descriptor must exist");

  const applyHostProxy = async (desc) => {
    await hostSession.setProxy(tailnetSessionProxyConfig(rigConfig.hostA, desc));
  };
  const warmProxyAuth = (ses, url, desc) =>
    new Promise((resolve, reject) => {
      const req = net.request({ url, session: ses });
      req.on("login", (authInfo, callback) => {
        const creds = authorizeProxyLogin(authInfo, desc, true);
        if (creds) {
          loginAuthGranted++;
          callback(creds.username, creds.password);
        } else {
          loginAuthDenied++;
          callback();
        }
      });
      req.on("response", (res) => {
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => resolve({ status: res.statusCode, body: Buffer.concat(chunks).toString("utf8") }));
      });
      req.on("error", reject);
      req.end();
    });

  const authorizedWebContentsIds = new Set();
  const guestWebContentsIds = new Set();
  let loginAuthGranted = 0;
  let loginAuthDenied = 0;

  app.on("login", (event, webContents, _details, authInfo, callback) => {
    const isGuest = webContents != null && guestWebContentsIds.has(webContents.id);
    const isAuthorized = !isGuest && (webContents == null || authorizedWebContentsIds.has(webContents.id));
    const creds = authorizeProxyLogin(authInfo, activeDescriptor, isAuthorized);
    event.preventDefault();
    if (creds) {
      loginAuthGranted++;
      callback(creds.username, creds.password);
    } else {
      loginAuthDenied++;
      callback();
    }
  });

  await applyHostProxy(activeDescriptor);
  // Warm proxy credentials for hostSession via Electron net.request's login event
  // so main-process session.fetch AND cold WebSockets both authenticate on the first request.
  const tFetch0 = performance.now();
  const warmRes = await warmProxyAuth(hostSession, `${rigConfig.hostA}/api/health`, activeDescriptor);
  const mainHealthMs = performance.now() - tFetch0;
  assert.equal(warmRes.status, 200);
  const warmHealth = JSON.parse(warmRes.body);
  assert.equal(warmHealth.fqdn, "host-a.tail1234.ts.net");
  assert.equal(warmHealth.sni, "host-a.tail1234.ts.net");
  assert.equal(warmHealth.sawProxyAuth, false);

  // Verify Electron session.fetch() also succeeds immediately using the authenticated hostSession.
  const mainHealthRes = await hostSession.fetch(`${rigConfig.hostA}/api/health`);
  assert.equal(mainHealthRes.status, 200);
  const mainHealth = await mainHealthRes.json();
  assert.equal(mainHealth.fqdn, "host-a.tail1234.ts.net");

  const hostWin = new BrowserWindow({
    show: false,
    width: 800,
    height: 600,
    webPreferences: {
      session: hostSession,
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
    },
  });
  authorizedWebContentsIds.add(hostWin.webContents.id);
  await hostWin.loadURL("grid-app://ui/");

  // 1. Renderer fetch() — preserved origins, SNI, auth & cookie isolation, bad cert rejection.
  const authA1 = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchJson(${JSON.stringify(rigConfig.hostA + "/api/auth-check")}, { credentials: "include", headers: { Authorization: "Bearer token-a" } })`,
  );
  assert.equal(authA1.status, 200);
  assert.equal(authA1.body.fqdn, "host-a.tail1234.ts.net");
  assert.equal(authA1.body.sawProxyAuth, false);

  const authB1 = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchJson(${JSON.stringify(rigConfig.hostB + "/api/auth-check")}, { credentials: "include", headers: { Authorization: "Bearer token-b" } })`,
  );
  assert.equal(authB1.status, 200);
  assert.equal(authB1.body.fqdn, "host-b.tail1234.ts.net");

  const authA2 = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchJson(${JSON.stringify(rigConfig.hostA + "/api/auth-check")}, { credentials: "include", headers: { Authorization: "Bearer token-a" } })`,
  );
  assert.equal(authA2.body.cookie, "cookie-a", "Host A must retain its own isolated cookie");

  const authB2 = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchJson(${JSON.stringify(rigConfig.hostB + "/api/auth-check")}, { credentials: "include", headers: { Authorization: "Bearer token-b" } })`,
  );
  assert.equal(authB2.body.cookie, "cookie-b", "Host B must retain its own isolated cookie");

  const crossTokenA = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchJson(${JSON.stringify(rigConfig.hostA + "/api/auth-check")}, { credentials: "include", headers: { Authorization: "Bearer token-b" } })`,
  );
  assert.equal(crossTokenA.status, 401, "Host A must reject Host B's token");

  const badCertRes = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchExpectFail(${JSON.stringify(rigConfig.badCertHost + "/api/health")})`,
  );
  assert.equal(badCertRes.failed, true, "mismatched TLS certificate must fail closed in Electron");

  // 3. Renderer upgraded WebSocket (wss://) over the same private transport.
  const wsOpen = await hostWin.webContents.executeJavaScript(
    `window.__proof.openWs(${JSON.stringify(rigConfig.hostA.replace("https://", "wss://") + "/ws/echo")})`,
  );
  assert.equal(wsOpen.opened, true);
  const wsEcho = await hostWin.webContents.executeJavaScript(`window.__proof.wsExchange("hello-electron-ws")`);
  assert.equal(wsEcho, "echo:host-a.tail1234.ts.net:hello-electron-ws");
  const wsTick1 = await hostWin.webContents.executeJavaScript(`window.__proof.wsExchange("work:tick")`);
  assert.ok(wsTick1.startsWith("work:host-a.tail1234.ts.net:"), `unexpected wsTick1: ${wsTick1}`);

  // 4. Bound guest resource (<iframe src="https://host-a.tail1234.ts.net/present/doc.html">).
  const boundRes = await hostWin.webContents.executeJavaScript(
    `window.__proof.loadBoundResource(${JSON.stringify(rigConfig.hostA + "/present/doc.html")})`,
  );
  assert.equal(boundRes.fqdn, "host-a.tail1234.ts.net");
  assert.equal(boundRes.origin, "https://host-a.tail1234.ts.net");
  assert.equal(boundRes.originFromEvent, "https://host-a.tail1234.ts.net");
  assert.equal(boundRes.text, "BOUND_RESOURCE_OK:host-a.tail1234.ts.net");

  // 5. Untrusted web-tile guest isolation (separate partition, NO proxy auth).
  const guestWin = new BrowserWindow({
    show: false,
    width: 400,
    height: 300,
    webPreferences: {
      session: guestSession,
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
    },
  });
  guestWebContentsIds.add(guestWin.webContents.id);
  await guestWin.loadURL("data:text/html;charset=utf-8,<html><body>guest</body></html>");

  // Even if a rogue guest tries hitting the transport loopback port directly -> 405/403/CORS fail.
  const guestDirectProxyFail = await guestWin.webContents.executeJavaScript(
    `(async () => { try { const r = await fetch(${JSON.stringify(activeDescriptor.proxyUrl + "/")}); return { failed: false, status: r.status }; } catch (e) { return { failed: true, message: String(e) }; } })()`,
  );
  assert.equal(guestDirectProxyFail.failed, true, "guest direct fetch to private transport must fail");

  // Even if guestSession were pointed at the proxy, app.on("login") denies guest webContents!
  await guestSession.setProxy(tailnetSessionProxyConfig(rigConfig.hostA, activeDescriptor));
  const guestTailnetFail = await guestWin.webContents.executeJavaScript(
    `(async () => { try { const r = await fetch(${JSON.stringify(rigConfig.hostA + "/api/health")}); return { failed: false, status: r.status }; } catch (e) { return { failed: true, message: String(e) }; } })()`,
  );
  assert.equal(guestTailnetFail.failed, true, "untrusted guest must be denied private transport access");
  assert.ok(loginAuthDenied >= 1, `expected guest proxy auth denial, got loginAuthDenied=${loginAuthDenied}`);

  // 6. Backpressure: 4 MiB streaming fetch + SHA-256 verification.
  const streamRes = await hostWin.webContents.executeJavaScript(
    `window.__proof.streamBackpressure(${JSON.stringify(rigConfig.hostA + "/api/stream")})`,
  );
  assert.equal(streamRes.total, 4 * 1024 * 1024);
  assert.equal(streamRes.sha256, rigConfig.streamSha256);

  // 7. Local gridd restart: stop transport -> WS drops, tailnet fails, direct HTTPS & loopback STILL work -> restart -> reconnect!
  const tRestart0 = performance.now();
  const stopAck = await sendControl("stop_transport");
  const counterBeforeRestart = stopAck.workCounterA;

  const wsCloseEv = await hostWin.webContents.executeJavaScript(`window.__proof.waitWsClose(5000)`);
  assert.ok(wsCloseEv, "active Electron WebSocket must close when local transport stops");

  // Close idle keep-alive sockets on hostSession and verify tailnet fails closed while direct & loopback still work.
  await hostSession.closeAllConnections();
  const tailnetWhileDown = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchExpectFail(${JSON.stringify(rigConfig.hostA + "/api/health")})`,
  );
  assert.equal(tailnetWhileDown.failed, true, "tailnet fetch must fail closed while local gridd is down");

  const directWhileDown = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchText(${JSON.stringify(rigConfig.directHttpsUrl)})`,
  );
  assert.equal(directWhileDown.status, 200);
  assert.equal(directWhileDown.text, "direct-https-ok");

  const loopbackWhileDown = await hostWin.webContents.executeJavaScript(
    `window.__proof.fetchText(${JSON.stringify(rigConfig.loopbackHttpUrl)})`,
  );
  assert.equal(loopbackWhileDown.status, 200);
  assert.equal(loopbackWhileDown.text, "loopback-http-ok");

  // Restart local gridd transport on new port + new token.
  const startAck = await sendControl("start_transport");
  activeDescriptor = loadTransportDescriptor(rigConfig.descriptorPath);
  assert.ok(activeDescriptor, "restarted transport descriptor must exist");
  assert.notEqual(activeDescriptor.token, rigConfig.descriptor.token, "restarted gridd must rotate token");
  assert.equal(activeDescriptor.address, startAck.descriptor.address);
  await applyHostProxy(activeDescriptor);
  // Re-negotiate GET /api/health on reconnect (also warms HttpAuthCache for the rotated port/token).
  const reconnectHealth = await warmProxyAuth(hostSession, `${rigConfig.hostA}/api/health`, activeDescriptor);
  assert.equal(reconnectHealth.status, 200);

  // Reconnect WebSocket + fetch and confirm remote workCounter continued undisturbed.
  const wsOpen2 = await hostWin.webContents.executeJavaScript(
    `window.__proof.openWs(${JSON.stringify(rigConfig.hostA.replace("https://", "wss://") + "/ws/echo")})`,
  );
  assert.equal(wsOpen2.opened, true);
  const wsTick2 = await hostWin.webContents.executeJavaScript(`window.__proof.wsExchange("work:tick")`);
  const restartMs = performance.now() - tRestart0;

  const stats = await sendControl("stats");
  assert.equal(stats.workCounterA, counterBeforeRestart + 1, "remote work counter must continue undisturbed across local restart");
  assert.equal(stats.sawProxyAuth, false, "Proxy-Authorization must never leak to any remote server");
  assert.equal(stats.sniA, "host-a.tail1234.ts.net");
  assert.equal(stats.sniB, "host-b.tail1234.ts.net");

  const mibPerSec = (streamRes.total / (1024 * 1024)) / (streamRes.ms / 1000);
  process.stdout.write(
    `PROOF_PASS ${JSON.stringify({
      mainFetchMs: Number(mainHealthMs.toFixed(1)),
      rendererFetchMs: Number(authA1.ms.toFixed(1)),
      wsOpenMs: Number(wsOpen.ms.toFixed(1)),
      boundResourceMs: Number(boundRes.ms.toFixed(1)),
      stream4MiBMs: Number(streamRes.ms.toFixed(1)),
      streamMiBPerSec: Number(mibPerSec.toFixed(1)),
      restartReconnectMs: Number(restartMs.toFixed(1)),
      loginAuthGranted,
      loginAuthDenied,
      wsTick2,
      sniA: stats.sniA,
      sniB: stats.sniB,
    })}\n`,
  );

  hostWin.destroy();
  guestWin.destroy();
  app.quit();
}).catch((err) => {
  console.error("PROOF_FAIL", err);
  process.exit(1);
});
