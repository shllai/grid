/**
 * node:test suite for the window-open policy (run via `pnpm run test` after
 * compile — the `hosts.test.ts` convention). Compiled output is excluded
 * from packaging via the electron-builder `files` pattern.
 */
import assert from "node:assert/strict";
import test from "node:test";
import {
  guestNavigationAction,
  isEditorDeeplink,
  isHttpUrl,
  isSameUrlNavigation,
  parseCanonicalTabUrl,
  resolveHostTabDeeplink,
  validateOpenPath,
  windowOpenAction,
} from "./window-open";
import type { HostList } from "./hosts";

test("https URLs open externally", () => {
  assert.equal(windowOpenAction("https://github.com/shllai/grid/pull/1"), "open-external");
});

test("http URLs open externally", () => {
  assert.equal(windowOpenAction("http://localhost:8080/docs"), "open-external");
});

test("about:blank is denied (the addon-default URL that used to swallow links)", () => {
  assert.equal(windowOpenAction("about:blank"), "deny");
});

test("file: URLs are denied", () => {
  assert.equal(windowOpenAction("file:///etc/passwd"), "deny");
});

test("smb: URLs are denied — arbitrary schemes never reach openExternal", () => {
  assert.equal(windowOpenAction("smb://fileserver/share"), "deny");
});

test("a registered-origin http URL opens externally — no in-window branch exists", () => {
  assert.equal(windowOpenAction("http://100.101.2.3:3000/utils2/rk-dev?x=1"), "open-external");
});

test("isHttpUrl accepts only http/https", () => {
  assert.equal(isHttpUrl("http://host"), true);
  assert.equal(isHttpUrl("https://host"), true);
  assert.equal(isHttpUrl("ftp://host"), false);
  assert.equal(isHttpUrl(""), false);
});

test("allowlisted editor deeplinks open externally (windowOpenAction)", () => {
  assert.equal(
    windowOpenAction("vscode://vscode-remote/ssh-remote+devbox/home/u/repo"),
    "open-external",
  );
  assert.equal(
    windowOpenAction("cursor://vscode-remote/ssh-remote+devbox/home/u/repo"),
    "open-external",
  );
  assert.equal(
    windowOpenAction("windsurf://vscode-remote/ssh-remote+devbox/home/u/repo"),
    "open-external",
  );
});

test("isEditorDeeplink matches exactly the allowlisted schemes (guardNavigation's gate)", () => {
  assert.equal(isEditorDeeplink("vscode://vscode-remote/ssh-remote+h/p"), true);
  assert.equal(isEditorDeeplink("cursor://vscode-remote/ssh-remote+h/p"), true);
  assert.equal(isEditorDeeplink("windsurf://vscode-remote/ssh-remote+h/p"), true);
  assert.equal(isEditorDeeplink("vscode-insiders://vscode-remote/ssh-remote+h/p"), false);
  assert.equal(isEditorDeeplink("jetbrains-gateway://connect"), false);
  assert.equal(isEditorDeeplink("file:///etc/passwd"), false);
  assert.equal(isEditorDeeplink("https://host"), false);
  assert.equal(isEditorDeeplink(""), false);
});

test("non-allowlisted schemes stay denied — openExternal is never a pass-through", () => {
  assert.equal(windowOpenAction("vscode-insiders://vscode-remote/ssh-remote+h/p"), "deny");
  assert.equal(windowOpenAction("smb://fileserver/share"), "deny");
  assert.equal(windowOpenAction("file:///etc/passwd"), "deny");
});

test("guests navigate http(s) in place", () => {
  assert.equal(guestNavigationAction("https://github.com/shllai/grid"), "allow");
  assert.equal(guestNavigationAction("http://localhost:8080/docs"), "allow");
});

test("guest navigation to a non-http(s) scheme is denied, not forwarded", () => {
  assert.equal(guestNavigationAction("vscode://vscode-remote/ssh-remote+h/p"), "deny");
  assert.equal(guestNavigationAction("mailto:user@example.com"), "deny");
  assert.equal(guestNavigationAction("file:///etc/passwd"), "deny");
  assert.equal(guestNavigationAction("grid-app://ui/"), "deny");
  assert.equal(guestNavigationAction("GRID-APP://ui/tab_7kf3m9x2qp4d"), "deny");
  assert.equal(guestNavigationAction("grid://open?url=https%3A%2F%2Fgrid.example.org%2Ftab_7kf3m9x2qp4d"), "deny");
  assert.equal(guestNavigationAction("about:blank"), "deny");
  assert.equal(guestNavigationAction("javascript:alert(1)"), "deny");
  assert.equal(guestNavigationAction("smb://fileserver/share"), "deny");
  assert.equal(windowOpenAction("grid-app://ui/"), "deny");
  assert.equal(windowOpenAction("file:///etc/passwd"), "deny");
});

test("parseCanonicalTabUrl parses strict canonical https://<fqdn>[:port]/tab_<12> URLs", () => {
  assert.deepEqual(parseCanonicalTabUrl("https://hk-loom2.tail1234.ts.net/tab_7kf3m9x2qp4d"), {
    origin: "https://hk-loom2.tail1234.ts.net",
    tabId: "tab_7kf3m9x2qp4d",
    path: "/tab_7kf3m9x2qp4d",
  });
  assert.deepEqual(parseCanonicalTabUrl("https://grid.example.org:8443/tab_4vn8p2w6ry9z"), {
    origin: "https://grid.example.org:8443",
    tabId: "tab_4vn8p2w6ry9z",
    path: "/tab_4vn8p2w6ry9z",
  });
});

test("parseCanonicalTabUrl rejects legacy, non-HTTPS, /_grid/, query, fragment, short-name, and hostile URLs", () => {
  const bad = [
    "",
    " https://box.ts.net/tab_7kf3m9x2qp4d",
    "http://box.ts.net/tab_7kf3m9x2qp4d",
    "https://box.ts.net:443/tab_7kf3m9x2qp4d",
    "https://Box.ts.net/tab_7kf3m9x2qp4d",
    "https://user:pass@box.ts.net/tab_7kf3m9x2qp4d",
    "https://box.ts.net/_grid/tab_7kf3m9x2qp4d",
    "https://box.ts.net/tabs/tab_7kf3m9x2qp4d",
    "https://box.ts.net/tab_7kf3m9x2qp4d/",
    "https://box.ts.net/tab_7kf3m9x2qp4d/extra",
    "https://box.ts.net/tab_7kf3m9x2qp4d?x=1",
    "https://box.ts.net/tab_7kf3m9x2qp4d#tty",
    "https://short/tab_7kf3m9x2qp4d",
    "https://10.0.0.5/tab_7kf3m9x2qp4d",
    "https://box.ts.net/hexokit/12",
    "https://box.ts.net/pg_3mx8k4qp9w2d",
    "grid://open?url=https%3A%2F%2Fbox.ts.net%2Ftab_7kf3m9x2qp4d",
    "vscode://vscode-remote/ssh-remote+h/p",
  ];
  for (const input of bad) {
    assert.equal(parseCanonicalTabUrl(input), null, `expected null for ${input}`);
  }
});

test("validateOpenPath accepts safe relative paths and rejects unsafe targets", () => {
  assert.equal(validateOpenPath("/tab_7kf3m9x2qp4d"), "/tab_7kf3m9x2qp4d");
  assert.equal(validateOpenPath("/workspace/ws_1/tab_7kf3m9x2qp4d"), "/workspace/ws_1/tab_7kf3m9x2qp4d");
  assert.equal(validateOpenPath("/"), "/");

  for (const bad of [
    null,
    undefined,
    123,
    "",
    "tab_7kf3m9x2qp4d",
    "//evil.com/tab_7kf3m9x2qp4d",
    "/\\evil.com",
    "/tab_7kf3m9x2qp4d\n",
    "/tab_7kf3m9x2qp4d foo",
    "/workspace/../12",
  ]) {
    assert.equal(validateOpenPath(bad), null, `expected null for ${String(bad)}`);
  }
});

test("resolveHostTabDeeplink matches registered hosts without active-host fallback and isolates external /tab_<12> sites", () => {
  const list: HostList = {
    version: 1,
    activeId: "h2",
    hosts: [
      {
        id: "h1",
        name: "local",
        url: "http://127.0.0.1:6123",
        canonicalUrl: "https://hk-loom1.tail1234.ts.net",
      },
      {
        id: "h2",
        name: "loom2",
        url: "https://hk-loom2.tail1234.ts.net:8443",
      },
    ],
  };

  assert.deepEqual(
    resolveHostTabDeeplink("https://hk-loom1.tail1234.ts.net/tab_7kf3m9x2qp4d", list),
    {
      hostId: "h1",
      path: "/tab_7kf3m9x2qp4d",
      tabId: "tab_7kf3m9x2qp4d",
      origin: "https://hk-loom1.tail1234.ts.net",
    },
  );
  assert.deepEqual(
    resolveHostTabDeeplink("https://hk-loom2.tail1234.ts.net:8443/tab_4vn8p2w6ry9z", list),
    {
      hostId: "h2",
      path: "/tab_4vn8p2w6ry9z",
      tabId: "tab_4vn8p2w6ry9z",
      origin: "https://hk-loom2.tail1234.ts.net:8443",
    },
  );
  // External site with /tab_<12> path must never match or fall back to active host h2.
  assert.equal(
    resolveHostTabDeeplink("https://external.example.com/tab_7kf3m9x2qp4d", list),
    null,
  );
  assert.equal(
    resolveHostTabDeeplink("https://hk-loom2.tail1234.ts.net:8443/board/conductors", list),
    null,
  );
});

test("isSameUrlNavigation matches identical http(s) URLs (reloads) and rejects distinct targets", () => {
  assert.equal(
    isSameUrlNavigation("https://hk-mac.ts.net/tab_7kf3m9x2qp4d", "https://hk-mac.ts.net/tab_7kf3m9x2qp4d"),
    true,
  );
  assert.equal(
    isSameUrlNavigation("https://HK-MAC.ts.net:443/tab_7kf3m9x2qp4d", "https://hk-mac.ts.net/tab_7kf3m9x2qp4d"),
    true,
  );
  assert.equal(
    isSameUrlNavigation("https://hk-mac.ts.net/tab_7kf3m9x2qp4d", "https://hk-mac.ts.net/tab_4vn8p2w6ry9z"),
    false,
  );
  assert.equal(isSameUrlNavigation("file:///app/welcome.html", "file:///app/welcome.html"), false);
  assert.equal(isSameUrlNavigation("", "https://hk-mac.ts.net/tab_7kf3m9x2qp4d"), false);
  assert.equal(isSameUrlNavigation("not a url", "not a url"), false);
});
