import { describe, it, expect } from "vitest";
import {
  alignedWebPaths,
  hasWebUrl,
  hasCode,
  hasGui,
  type ViewWindow,
} from "./window-view";

const tabsWin: ViewWindow = { webTabs: ["http://localhost:8080"] };
const twoTabsWin: ViewWindow = {
  webTabs: ["/proxy/3000/", "/present/@7/2/x.html"],
  webActive: 2,
};
const emptyTabsWin: ViewWindow = { webTabs: [] };
const plain: ViewWindow = {};

describe("hasWebUrl", () => {
  it("is true when the window carries at least one web tab", () => {
    expect(hasWebUrl(tabsWin)).toBe(true);
    expect(hasWebUrl(twoTabsWin)).toBe(true);
  });

  it("is false for an empty or missing tab family", () => {
    expect(hasWebUrl(emptyTabsWin)).toBe(false);
    expect(hasWebUrl(plain)).toBe(false);
    expect(hasWebUrl(null)).toBe(false);
    expect(hasWebUrl(undefined)).toBe(false);
  });
});

describe("alignedWebPaths", () => {
  it("returns paths when aligned with tabs and undefined otherwise", () => {
    expect(alignedWebPaths(["a", "b"], ["/x", "/y"])).toEqual(["/x", "/y"]);
    expect(alignedWebPaths(["a", "b"], ["/x"])).toBeUndefined();
    expect(alignedWebPaths(["a"], undefined)).toBeUndefined();
  });
});

describe("hasCode", () => {
  it("is true with a shared codeRoot alone", () => {
    expect(hasCode({ codeRoot: "/repo" })).toBe(true);
    expect(hasCode({ codeRoot: "/repo", gitRoot: "" })).toBe(true);
  });

  it("is true with a derived gitRoot alone", () => {
    expect(hasCode({ gitRoot: "/repo" })).toBe(true);
    expect(hasCode({ codeRoot: "", gitRoot: "/repo" })).toBe(true);
  });

  it("is false when neither root exists", () => {
    expect(hasCode(plain)).toBe(false);
    expect(hasCode({ codeRoot: "", gitRoot: "" })).toBe(false);
    expect(hasCode(null)).toBe(false);
    expect(hasCode(undefined)).toBe(false);
  });
});

describe("hasGui", () => {
  it("is true only when the host signal's enabled is exactly true", () => {
    expect(hasGui({ enabled: true })).toBe(true);
    expect(hasGui({ enabled: false })).toBe(false);
  });

  it("reads an absent signal as not available", () => {
    expect(hasGui(null)).toBe(false);
    expect(hasGui(undefined)).toBe(false);
  });
});
