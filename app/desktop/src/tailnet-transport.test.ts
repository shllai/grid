import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import test from "node:test";

import {
  TRANSPORT_DESCRIPTOR_VERSION,
  TRANSPORT_PROTOCOL_HTTP_CONNECT,
  TRANSPORT_TOKEN_HEADER,
  authorizeProxyLogin,
  classifyTransportError,
  defaultTransportDescriptorPath,
  hostSessionPartitionName,
  isTailnetHost,
  parseTransportDescriptor,
  tailnetSessionProxyConfig,
} from "./tailnet-transport";

const FIXTURE_DIR = resolve(__dirname, "../../../configs/fixtures/tailnet-transport");

test("shared manifest matches TypeScript transport constants", () => {
  const manifest = JSON.parse(readFileSync(resolve(FIXTURE_DIR, "manifest.json"), "utf8"));
  assert.equal(manifest.version, TRANSPORT_DESCRIPTOR_VERSION);
  assert.equal(manifest.protocol, TRANSPORT_PROTOCOL_HTTP_CONNECT);
  assert.equal(manifest.control_token_header, TRANSPORT_TOKEN_HEADER);
});

test("shared descriptor fixtures parse valid and reject invalid", () => {
  const fx = JSON.parse(readFileSync(resolve(FIXTURE_DIR, "descriptors.json"), "utf8"));
  for (const tc of fx.valid) {
    const parsed = parseTransportDescriptor(JSON.stringify(tc.raw));
    assert.equal(parsed.host, tc.expect_host, tc.name);
    assert.equal(parsed.port, tc.expect_port, tc.name);
  }
  for (const tc of fx.invalid) {
    assert.throws(
      () => parseTransportDescriptor(JSON.stringify(tc.raw)),
      `invalid descriptor ${tc.name} must throw`,
    );
  }
});

test("shared destination classification fixtures match Go", () => {
  const fx = JSON.parse(readFileSync(resolve(FIXTURE_DIR, "destinations.json"), "utf8"));
  for (const tc of fx.tailnet_host_classification) {
    assert.equal(
      isTailnetHost(tc.host, tc.extra_suffix),
      tc.expect,
      `isTailnetHost(${tc.host}, ${tc.extra_suffix})`,
    );
  }
});

test("shared proxy-auth fixtures enforce caller and endpoint isolation", () => {
  const fx = JSON.parse(readFileSync(resolve(FIXTURE_DIR, "proxy-auth.json"), "utf8"));
  const desc = parseTransportDescriptor(JSON.stringify(fx.descriptor));
  for (const tc of fx.cases) {
    const creds = authorizeProxyLogin(tc.auth_info, desc, tc.is_authorized_caller);
    if (tc.expect_allow) {
      assert.deepEqual(creds, { username: desc.username, password: desc.token }, tc.name);
    } else {
      assert.equal(creds, null, tc.name);
    }
  }
  assert.equal(
    authorizeProxyLogin({ isProxy: true, host: "127.0.0.1", port: 54321 }, null, true),
    null,
    "missing descriptor must deny",
  );
});

test("tailnetSessionProxyConfig routes tailnet via fixed_servers and preserves direct HTTPS and loopback", () => {
  const fx = JSON.parse(readFileSync(resolve(FIXTURE_DIR, "proxy-auth.json"), "utf8"));
  const desc = parseTransportDescriptor(JSON.stringify(fx.descriptor));

  assert.deepEqual(tailnetSessionProxyConfig("https://vm-a.tail1234.ts.net", desc), {
    mode: "fixed_servers",
    proxyRules: desc.proxyUrl,
    proxyBypassRules: "<local>",
  });
  assert.deepEqual(tailnetSessionProxyConfig("https://independent.example.org", desc), {
    mode: "direct",
  });
  assert.deepEqual(tailnetSessionProxyConfig("http://127.0.0.1:6133", desc), {
    mode: "direct",
  });
  assert.deepEqual(tailnetSessionProxyConfig("https://vm-a.tail1234.ts.net", null), {
    mode: "direct",
  });
  assert.equal(hostSessionPartitionName("host_abc"), "persist:grid-host:host_abc");
  assert.equal(
    defaultTransportDescriptorPath({ XDG_STATE_HOME: "/tmp/state" }, "/home/u"),
    "/tmp/state/grid/tailnet-transport.json",
  );
  assert.equal(
    defaultTransportDescriptorPath({}, "/home/u"),
    "/home/u/.local/state/grid/tailnet-transport.json",
  );
  assert.equal(classifyTransportError("ERR_PROXY_CONNECTION_FAILED"), "local_transport_unavailable");
  assert.equal(classifyTransportError("tailnet_disabled"), "local_tailnet_disabled");
  assert.equal(classifyTransportError("tailnet_not_ready"), "local_tailnet_not_ready");
  assert.equal(classifyTransportError("destination_not_approved"), "destination_not_approved");
  assert.equal(classifyTransportError("ERR_CERT_COMMON_NAME_INVALID"), "tls_certificate_error");
  assert.equal(classifyTransportError("ERR_TUNNEL_CONNECTION_FAILED"), "remote_peer_unreachable");
});
