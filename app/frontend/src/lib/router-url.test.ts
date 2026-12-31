import { describe, expect, it } from "vitest";
import { validateTerminalSearch } from "./router-url";

describe("validateTerminalSearch (?pop= pass-through)", () => {
  it.each(["tty", "tty#2", "@12/tty"] as const)("accepts pop=%s", (pop) => {
    expect(validateTerminalSearch({ pop })).toEqual({ pop });
  });

  it("drops empty and non-string values", () => {
    expect(validateTerminalSearch({ pop: "" }).pop).toBeUndefined();
    expect(validateTerminalSearch({ pop: 3 }).pop).toBeUndefined();
  });
});

describe("validateTerminalSearch (drops retired ?view/?panel/?layout/?from)", () => {
  it("strips retired tmux view/panel/layout/from params", () => {
    expect(
      validateTerminalSearch({
        view: "web",
        panel: "code",
        layout: "v",
        from: "@5",
        pop: "code",
      }),
    ).toEqual({ pop: "code" });
  });
});

describe("validateTerminalSearch (?tab= drop)", () => {
  it.each(["terminal", "tasks", "activity", "cron"] as const)("accepts tab=%s", (tab) => {
    expect(validateTerminalSearch({ tab })).toEqual({ tab });
  });

  it.each(["log", "list"])("normalizes the legacy tab=%s to cron", (tab) => {
    expect(validateTerminalSearch({ tab })).toEqual({ tab: "cron" });
  });

  it("drops an unknown value without throwing (?tab=bogus → tab undefined)", () => {
    expect(() => validateTerminalSearch({ tab: "bogus" })).not.toThrow();
    expect(validateTerminalSearch({ tab: "bogus" }).tab).toBeUndefined();
  });

  it("drops a non-string tab (?tab=1 → tab undefined)", () => {
    expect(validateTerminalSearch({ tab: 1 }).tab).toBeUndefined();
  });
});

describe("validateTerminalSearch (?settings= pass-through)", () => {
  it("passes ?settings= through alongside ?tab=", () => {
    expect(validateTerminalSearch({ tab: "tasks", settings: "agents/preset/one" })).toEqual({
      tab: "tasks",
      settings: "agents/preset/one",
    });
  });

  it("coerces bare/unknown ?settings= to general", () => {
    expect(validateTerminalSearch({ settings: 4 }).settings).toBe("general");
  });
});
