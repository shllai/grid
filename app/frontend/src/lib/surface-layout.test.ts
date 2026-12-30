import { describe, it, expect } from "vitest";
import {
  addSurface,
  applyTemplate,
  availableTiles,
  closeSurface,
  cycleTemplate,
  degradeLayout,
  effectiveLayout,
  fitsFloor,
  parseLayoutTree,
  promote,
  serializeLayoutTree,
  templatesFor,
  NOMINAL_BOX,
  type Layout,
  type SurfaceKind,
} from "./surface-layout";
import { TEMPLATE_NAMES, TEMPLATES, type TemplateName } from "./layout-tree";
import type { ViewWindow } from "./window-view";
import fixtures from "./layout-tree.fixtures.json";

const plain: ViewWindow = {};
const webWin: ViewWindow = { webTabs: ["http://localhost:8080"] };
const fullWin: ViewWindow = {
  webTabs: ["http://localhost:8080"],
  gitRoot: "/repo",
};

const parse = (s: string): Layout => {
  const t = parseLayoutTree(s);
  if (!t) throw new Error(`fixture start ${JSON.stringify(s)} does not parse`);
  return t;
};
const ser = (t: Layout | null): string | null => (t === null ? null : serializeLayoutTree(t));

// The shared fixture table (also read by the Go layoutspec tests): the verbs
// here are this module's; the parse half is covered in layout-tree.test.ts.
describe("shared fixture verbs (layout-tree.fixtures.json)", () => {
  const isKind = (v: string | undefined): v is SurfaceKind =>
    v === "tty" || v === "web" || v === "code" || v === "gui";
  for (const c of fixtures.verbs) {
    const label = `${c.verb} ${c.start}${c.kind ? ` +${c.kind}` : ""}${c.id ? ` ${c.id}` : ""}${c.name ? ` → ${c.name}` : ""}`;
    it(label, () => {
      const start = parse(c.start);
      let out: Layout | null;
      switch (c.verb) {
        case "add":
          if (!isKind(c.kind)) throw new Error(`bad fixture kind ${c.kind}`);
          out = addSurface(start, c.kind);
          break;
        case "close":
          out = closeSurface(start, c.id ?? "");
          break;
        case "promote":
          out = promote(start, c.id ?? "");
          break;
        case "cycle":
          out = cycleTemplate(start);
          break;
        case "template":
          out = (TEMPLATE_NAMES as string[]).includes(c.name ?? "")
            ? applyTemplate(start, c.name as TemplateName)
            : null;
          break;
        default:
          throw new Error(`unknown fixture verb ${c.verb}`);
      }
      expect(ser(out)).toBe(c.expect);
    });
  }
});

describe("availableTiles", () => {
  it("always lists tty + web, then code per capability — web availability is unconditional", () => {
    expect(availableTiles(plain)).toEqual(["tty", "web"]);
    expect(availableTiles(webWin)).toEqual(["tty", "web"]);
    expect(availableTiles(fullWin)).toEqual(["tty", "code", "web"]);
    expect(availableTiles(null)).toEqual(["tty", "web"]);
  });

  it("appends gui last iff the host signal is enabled", () => {
    expect(availableTiles(fullWin, { enabled: true })).toEqual([
      "tty",
      "code",
      "web",
      "gui",
    ]);
    expect(availableTiles(plain, { enabled: true })).toEqual(["tty", "web", "gui"]);
  });

  it("omits gui when the host is disabled or the signal is absent", () => {
    expect(availableTiles(fullWin, { enabled: false })).toEqual(["tty", "code", "web"]);
    expect(availableTiles(fullWin, null)).toEqual(["tty", "code", "web"]);
    expect(availableTiles(fullWin)).toEqual(["tty", "code", "web"]);
  });
});

describe("degradeLayout", () => {
  it("keeps an already-available layout untouched", () => {
    const tree = parse("h(tty,v(code,web))");
    expect(degradeLayout(tree, fullWin)).toEqual(tree);
  });

  it("drops an unavailable leaf, keeping the remaining structure", () => {
    // No gitRoot → code unavailable; web is always available.
    expect(ser(degradeLayout(parse("h(tty,v(code,web))"), webWin))).toBe("h(tty,web)");
    expect(ser(degradeLayout(parse("v(tty,code,web)"), webWin))).toBe("v(tty,web)");
  });

  it("drops unavailable leaves down to a bare leaf", () => {
    expect(ser(degradeLayout(parse("h(web,code)"), webWin))).toBe("web");
  });

  it("returns null when nothing is available (fully invalid → the tty fallback)", () => {
    expect(degradeLayout(parse("code"), plain)).toBeNull();
  });

  it("never drops web — a web deep link keeps its tile on a URL-less window", () => {
    const tree = parse("h(tty,web)");
    expect(degradeLayout(tree, plain)).toEqual(tree);
    expect(degradeLayout(parse("web"), plain)).toEqual(parse("web"));
  });

  it("drops gui when the host signal is off and keeps the remaining structure", () => {
    expect(ser(degradeLayout(parse("v(tty,h(gui,web))"), plain, { enabled: false }))).toBe(
      "v(tty,web)",
    );
    const tree = parse("h(tty,gui)");
    expect(ser(degradeLayout(tree, plain, { enabled: false }))).toBe("tty");
    expect(ser(degradeLayout(tree, plain, null))).toBe("tty");
    expect(degradeLayout(tree, plain, { enabled: true })).toEqual(tree);
  });

  it("never degrades a FOREIGN leaf by the route window's capabilities", () => {
    // Borrowing @3/code into a code-less window keeps the tile — the home
    // window's record carries the capability; dead homes are pruned elsewhere.
    expect(ser(degradeLayout(parse("h(tty,@3/code)"), plain))).toBe("h(tty,@3/code)");
    const foreignOnly = parse("@3/code");
    expect(degradeLayout(foreignOnly, plain)).toEqual(foreignOnly);
  });
});

describe("effectiveLayout", () => {
  it("falls back to the bare tty leaf for an unset or absent layout", () => {
    expect(effectiveLayout(plain)).toEqual({ leaf: "tty" });
    expect(effectiveLayout({ layout: "" })).toEqual({ leaf: "tty" });
    expect(effectiveLayout(null)).toEqual({ leaf: "tty" });
    expect(effectiveLayout(undefined)).toEqual({ leaf: "tty" });
  });

  it("reads the tree form as written", () => {
    const win: ViewWindow = { layout: "h(tty,v(code,web))", gitRoot: "/repo" };
    expect(effectiveLayout(win)).toEqual(parse("h(tty,v(code,web))"));
  });

  it("reads the legacy preset strings identically to today", () => {
    const win: ViewWindow = { layout: "main-right:tty,code,web", gitRoot: "/repo" };
    expect(effectiveLayout(win)).toEqual(parse("h(v(code,web),tty)"));
  });

  it("degrades a partially-unavailable layout in place, never rewriting the option", () => {
    const win: ViewWindow = { layout: "main-left:tty,code,web", gitRoot: "" };
    expect(ser(effectiveLayout(win))).toBe("h(tty,web)");
    expect(win.layout).toBe("main-left:tty,code,web");
  });

  it("heals a stored chat layout to tty via parse-reject", () => {
    // "chat" is no longer a surface kind, so any stored layout containing it
    // fails the parse and the whole value falls back to the tty leaf (the
    // stale option is overwritten on the next layout write).
    expect(effectiveLayout({ layout: "single:chat" })).toEqual({ leaf: "tty" });
    expect(effectiveLayout({ layout: "h(chat,tty)", gitRoot: "/repo" })).toEqual({
      leaf: "tty",
    });
  });

  it("falls back to tty when nothing in the layout is available", () => {
    expect(effectiveLayout({ layout: "single:code" })).toEqual({ leaf: "tty" });
  });

  it("keeps a foreign leaf the route window could not host itself", () => {
    // A borrowed @3/code tile on a code-less window renders — capability
    // degradation is a BARE-leaf ladder.
    expect(ser(effectiveLayout({ layout: "h(tty,@3/code)" }))).toBe("h(tty,@3/code)");
  });

  it("falls back to tty for a malformed or non-canonical layout string", () => {
    expect(effectiveLayout({ layout: "garbage" })).toEqual({ leaf: "tty" });
    expect(effectiveLayout({ layout: "h(h(tty,web),code)" })).toEqual({ leaf: "tty" });
  });

  it("degrades a gui layout when the switch is off and restores it when on", () => {
    const win: ViewWindow = { layout: "split-h:tty,gui" };
    expect(effectiveLayout(win, { enabled: false })).toEqual({ leaf: "tty" });
    expect(effectiveLayout(win, null)).toEqual({ leaf: "tty" });
    expect(effectiveLayout(win, { enabled: true })).toEqual(parse("h(tty,gui)"));
    expect(win.layout).toBe("split-h:tty,gui");
  });
});

describe("mutations beyond the fixture table", () => {
  it("addSurface on a portrait last leaf splits vertically; a square leaf splits horizontally", () => {
    const two = parse("h(tty,web)");
    const portrait = new Map([
      ["tty", { x: 0, y: 0, w: 600, h: 1000 }],
      ["web", { x: 606, y: 0, w: 600, h: 1000 }],
    ]);
    expect(ser(addSurface(two, "code", portrait))).toBe("h(tty,v(web,code))");
    const square = new Map([
      ["tty", { x: 0, y: 0, w: 500, h: 500 }],
      ["web", { x: 506, y: 0, w: 500, h: 500 }],
    ]);
    // the wrap merges into the parent h-split (canonical form)
    expect(ser(addSurface(two, "code", square))).toBe("h(tty,web,code)");
  });

  it("promote is a no-op for an absent leaf", () => {
    const tree = parse("h(tty,web)");
    expect(promote(tree, "code")).toEqual(tree);
  });

  it("cycleTemplate walks templatesFor(n); a custom tree cycles to the first template", () => {
    const custom: Layout = {
      dir: "h",
      children: [
        { leaf: "tty" },
        {
          dir: "v",
          children: [
            { leaf: "web" },
            { dir: "h", children: [{ leaf: "code" }, { leaf: "gui" }] },
          ],
        },
      ],
    };
    expect(ser(cycleTemplate(custom))).toBe("h(tty,web,code,gui)");
  });

  it("applyTemplate rebuilds from the current slot order", () => {
    expect(ser(applyTemplate(parse("v(h(code,web),tty)"), "main-left"))).toBe(
      "h(tty,v(code,web))",
    );
    expect(applyTemplate(parse("tty"), "row")).toBeNull();
  });

  it("template-built layouts serialize to the tree form (sizes never persist)", () => {
    const t = TEMPLATES["main-left"](["tty", "code", "web"]);
    expect(serializeLayoutTree(t)).toBe("h(tty,v(code,web))");
  });

  it("applyTemplate and cycleTemplate preserve foreign @N/tty leaves", () => {
    expect(ser(cycleTemplate(parse("h(tty,@12/tty)")))).toBe("v(tty,@12/tty)");
    expect(ser(applyTemplate(parse("h(tty,@12/tty,@15/tty,@19/tty)"), "grid"))).toBe(
      "v(h(tty,@12/tty),h(@15/tty,@19/tty))",
    );
  });
});

describe("addSurface — the size floor replaces the tile cap (R16)", () => {
  it("a fourth and fifth tile are permitted when the floor allows (byte cap, not tile cap, bounds size)", () => {
    const four = addSurface(parse("h(tty,v(web,code))"), "gui");
    expect(ser(four)).toBe("h(tty,v(web,h(code,gui)))");
    const five = four !== null ? addSurface(four, "tty") : null;
    expect(ser(five)).toBe("h(tty,v(web,h(code,v(gui,tty))))");
  });

  it("refuses only when no split fits the floor in the measured box", () => {
    const two = parse("h(tty,web)");
    const cramped = new Map([
      ["tty", { x: 0, y: 0, w: 150, h: 100 }],
      ["web", { x: 156, y: 0, w: 150, h: 100 }],
    ]);
    expect(addSurface(two, "code", cramped)).toBeNull();
    // One px of slack on each axis is enough.
    const fitting = new Map([
      ["tty", { x: 0, y: 0, w: 306, h: 100 }],
      ["web", { x: 312, y: 0, w: 306, h: 100 }],
    ]);
    expect(addSurface(two, "code", fitting)).not.toBeNull();
  });

  it("splits the focused tile on its longer axis, falling back to the largest tile", () => {
    // 306×300 box: the focused web tile's longer-axis (horizontal) split
    // leaves 72px columns — under the floor — so the add lands on tty, the
    // largest tile.
    const three = parse("h(tty,v(code,web))");
    const rects = new Map([
      ["tty", { x: 0, y: 0, w: 150, h: 300 }],
      ["code", { x: 156, y: 0, w: 150, h: 147 }],
      ["web", { x: 156, y: 153, w: 150, h: 147 }],
    ]);
    expect(ser(addSurface(three, "gui", rects))).toBe("h(v(tty,gui),v(code,web))");
    // An explicit focused tile that fits splits itself, not the last leaf.
    const two = parse("h(tty,web)");
    const tall = new Map([
      ["tty", { x: 0, y: 0, w: 600, h: 1000 }],
      ["web", { x: 606, y: 0, w: 600, h: 1000 }],
    ]);
    expect(ser(addSurface(two, "code", tall, "tty"))).toBe("h(v(tty,code),web)");
  });

  it("threads stored sizes into the floor check — the split tile halves from its stored share, not default fractions", () => {
    // Stored [0.81,0.19]×[0.7,0.3] in the nominal box: the focused (last)
    // web tile is 303×298 — halving its width lands at 148px, under the
    // floor — so the add splits tty instead (default fractions would split
    // web).
    const three = parse("h(tty,v(code,web))");
    expect(
      ser(addSurface(three, "gui", undefined, undefined, [[0.81, 0.19], [0.7, 0.3]])),
    ).toBe("h(tty,gui,v(code,web))");
    // Stored 9/91 on a row: the 143px tty tile can neither split (its half
    // ≈ 69px) nor survive a split of web — refused, though default fractions
    // fit.
    const two = parse("h(tty,web)");
    expect(addSurface(two, "code", undefined, undefined, [[0.09, 0.91]])).toBeNull();
  });

  it("accepts a foreign leaf and refuses a repeated address; a bare kind and a foreign leaf of it coexist", () => {
    expect(ser(addSurface(parse("tty"), { leaf: "tty", home: "@3" }))).toBe("h(tty,@3/tty)");
    expect(addSurface(parse("h(tty,@3/tty)"), { leaf: "tty", home: "@3" })).toBeNull();
    expect(ser(addSurface(parse("h(tty,web)"), { leaf: "web", home: "@3" }))).toBe(
      "h(tty,v(web,@3/web))",
    );
  });

  it("accepts a bare kind when the tree holds only a FOREIGN leaf of it; a repeated bare non-tty kind stays refused", () => {
    expect(ser(addSurface(parse("h(tty,@3/web)"), "web"))).toBe("h(tty,v(@3/web,web))");
    expect(addSurface(parse("h(tty,web,@3/web)"), "web")).toBeNull();
    // Bare tty dups keep their rule.
    expect(ser(addSurface(parse("h(tty,@3/tty)"), "tty"))).toBe("h(tty,v(@3/tty,tty))");
  });
});

describe("fitsFloor — the offer gate (R16)", () => {
  it("a leaf is offered iff it lays out at ≥ MIN_TILE_W × MIN_TILE_H in the box", () => {
    const one = parse("tty");
    expect(fitsFloor(one, undefined, { x: 0, y: 0, w: 150, h: 100 })).toBe(true);
    expect(fitsFloor(one, undefined, { x: 0, y: 0, w: 149, h: 100 })).toBe(false);
    expect(fitsFloor(one, undefined, { x: 0, y: 0, w: 150, h: 99 })).toBe(false);
  });

  it("gates Layout: <Template> offers — a template result under the floor is not offered", () => {
    const tree = parse("h(tty,v(code,web))");
    const fitting = (box: { x: number; y: number; w: number; h: number }) =>
      templatesFor(3).filter((name) => {
        const next = applyTemplate(tree, name);
        return next !== null && fitsFloor(next, undefined, box);
      });
    // 400×250: row leaves 129px columns and col leaves 79px rows; the main-*
    // templates fit.
    expect(fitting({ x: 0, y: 0, w: 400, h: 250 })).toEqual([
      "main-left",
      "main-right",
      "main-top",
      "main-bottom",
    ]);
    expect(fitting(NOMINAL_BOX)).toEqual(templatesFor(3));
  });
});
