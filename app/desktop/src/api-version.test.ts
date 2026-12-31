/**
 * node:test suite for API version negotiation and TLS cert error classification.
 */
import assert from "node:assert/strict";
import test from "node:test";
import {
  GRID_API_VERSION_HEADER,
  GRID_CLIENT_API_CURRENT,
  GRID_CLIENT_API_MAX,
  GRID_CLIENT_API_MIN,
  checkServerApiCompatibility,
  classifyTlsCertificateError,
} from "./api-version";

test("client API constants match backend v2 contract", () => {
  assert.equal(GRID_CLIENT_API_CURRENT, 2);
  assert.equal(GRID_CLIENT_API_MIN, 2);
  assert.equal(GRID_CLIENT_API_MAX, 2);
  assert.equal(GRID_API_VERSION_HEADER, "X-Grid-Api-Version");
});

test("checkServerApiCompatibility negotiates API v2 and rejects legacy v1 and mismatches", () => {
  assert.deepEqual(checkServerApiCompatibility({ current: 2, min: 2, max: 2 }), {
    ok: true,
    negotiated: 2,
  });
  // Legacy servers omitting api metadata or advertising v1 are rejected by v2 client.
  assert.equal(checkServerApiCompatibility(undefined).ok, false);
  assert.equal(checkServerApiCompatibility({ min: 0, max: 0 }).ok, false);
  assert.equal(checkServerApiCompatibility({ current: 1, min: 1, max: 1 }).ok, false);

  // Explicit multi-version overlap selects server current when within overlap.
  assert.deepEqual(checkServerApiCompatibility({ current: 2, min: 1, max: 3 }, 1, 2), {
    ok: true,
    negotiated: 2,
  });

  // Disjoint range fails closed.
  const mismatch = checkServerApiCompatibility({ current: 99, min: 99, max: 99 });
  assert.equal(mismatch.ok, false);
  assert.equal(mismatch.negotiated, null);

  // Invalid server range fails closed.
  assert.equal(checkServerApiCompatibility({ current: 2, min: 3, max: 2 }).ok, false);
});

test("classifyTlsCertificateError identifies Chromium net codes and Node TLS errors", () => {
  assert.equal(classifyTlsCertificateError(-202).isCertError, true);
  assert.equal(
    classifyTlsCertificateError(
      Object.assign(new TypeError("fetch failed"), {
        cause: Object.assign(new Error("self-signed certificate"), {
          code: "DEPTH_ZERO_SELF_SIGNED_CERT",
        }),
      }),
    ).isCertError,
    true,
  );
  assert.equal(
    classifyTlsCertificateError({ code: "ERR_TLS_CERT_ALTNAME_INVALID", message: "altname invalid" }).isCertError,
    true,
  );
  assert.equal(
    classifyTlsCertificateError(new Error("net::ERR_CERT_AUTHORITY_INVALID")).isCertError,
    true,
  );
  assert.equal(classifyTlsCertificateError({ code: "ECONNREFUSED", message: "refused" }).isCertError, false);
  assert.equal(classifyTlsCertificateError(-102).isCertError, false);
});
