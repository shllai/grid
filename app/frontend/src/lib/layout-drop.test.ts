import { describe, it, expect } from "vitest";
import {
  ROOT_EDGE_PX,
  EDGE_BAND_FRACTION,
  EDGE_BAND_MIN_PX,
  EDGE_BAND_MAX_PX,
  edgeBand,
  rootZoneAt,
  zoneAt,
} from "./layout-drop";
import type { Rect } from "./layout-tree";

describe("edgeBand", () => {
  it("clamps the 25% fraction to [28, 110]", () => {
    expect(EDGE_BAND_FRACTION).toBe(0.25);
    expect(EDGE_BAND_MIN_PX).toBe(28);
    expect(EDGE_BAND_MAX_PX).toBe(110);
    expect(edgeBand(80)).toBe(28);
    expect(edgeBand(112)).toBe(28);
    expect(edgeBand(200)).toBe(50);
    expect(edgeBand(400)).toBe(100);
    expect(edgeBand(440)).toBe(110);
    expect(edgeBand(1000)).toBe(110);
  });
});

describe("zoneAt", () => {
  const rect: Rect = { x: 0, y: 0, w: 420, h: 280 };

  it("a point in no band is center; a point in one band is that side", () => {
    expect(zoneAt(rect, { x: 210, y: 140 })).toBe("center");
    expect(zoneAt(rect, { x: 50, y: 140 })).toBe("left");
    expect(zoneAt(rect, { x: 415, y: 140 })).toBe("right");
    expect(zoneAt(rect, { x: 210, y: 20 })).toBe("top");
    expect(zoneAt(rect, { x: 210, y: 275 })).toBe("bottom");
  });

  it("a corner goes to the deepest edge (the smallest distance/band ratio)", () => {
    expect(zoneAt(rect, { x: 5, y: 5 })).toBe("left");
    expect(zoneAt(rect, { x: 100, y: 5 })).toBe("top");
  });

  it("band edges: a point exactly at the band width is center", () => {
    expect(zoneAt(rect, { x: 105, y: 140 })).toBe("center");
    expect(zoneAt(rect, { x: 104.9, y: 140 })).toBe("left");
  });
});

describe("rootZoneAt", () => {
  const box: Rect = { x: 0, y: 0, w: 1200, h: 800 };

  it("fires within 18px of a box edge, nearest side wins a corner", () => {
    expect(ROOT_EDGE_PX).toBe(18);
    expect(rootZoneAt(box, { x: 10, y: 400 })).toBe("left");
    expect(rootZoneAt(box, { x: 1190, y: 400 })).toBe("right");
    expect(rootZoneAt(box, { x: 600, y: 5 })).toBe("top");
    expect(rootZoneAt(box, { x: 600, y: 795 })).toBe("bottom");
    expect(rootZoneAt(box, { x: 5, y: 10 })).toBe("left");
    expect(rootZoneAt(box, { x: 10, y: 5 })).toBe("top");
    expect(rootZoneAt(box, { x: 18, y: 400 })).toBeNull();
    expect(rootZoneAt(box, { x: 600, y: 400 })).toBeNull();
  });
});
