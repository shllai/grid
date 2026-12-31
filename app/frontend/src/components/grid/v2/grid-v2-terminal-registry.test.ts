import { afterEach, describe, expect, it, vi } from "vitest";
import type {
  GridStreamCallbacks,
  GridStreamHandle,
  GridTerminalMux,
} from "@/lib/gmux/grid-mux";
import {
  clearGridV2TerminalRegistryForTests,
  createGridV2TerminalCaptureMux,
  getGridV2Terminal,
  registerGridV2Terminal,
} from "./grid-v2-terminal-registry";

describe("grid-v2-terminal-registry", () => {
  afterEach(() => {
    clearGridV2TerminalRegistryForTests();
  });

  it("registers, looks up, and safely unregisters entries by hostKey and tabId", () => {
    const entryA = {
      hostKey: "host_a",
      tabId: "tab_7kf3m9x2qp4d",
      canWrite: () => true,
      sendSubmit: () => true,
      sendInsert: () => true,
      sendEnter: () => true,
    };
    const entryB = {
      ...entryA,
      sendSubmit: () => false,
    };

    const unregA = registerGridV2Terminal(entryA);
    expect(getGridV2Terminal("host_a", "tab_7kf3m9x2qp4d")).toBe(entryA);
    expect(getGridV2Terminal("host_b", "tab_7kf3m9x2qp4d")).toBeNull();

    // Newer registration is not clobbered by older cleanup
    const unregB = registerGridV2Terminal(entryB);
    unregA();
    expect(getGridV2Terminal("host_a", "tab_7kf3m9x2qp4d")).toBe(entryB);

    unregB();
    expect(getGridV2Terminal("host_a", "tab_7kf3m9x2qp4d")).toBeNull();
  });

  it("captures live owner HMXP handle via Proxy mux and sends submit/insert/enter", () => {
    const inputPaste = vi.fn(() => true);
    const inputKey = vi.fn(() => true);
    const unsubscribe = vi.fn();

    let capturedCallbacks: GridStreamCallbacks | undefined;
    const fakeHandle = {
      id: 1,
      target: "tab_7kf3m9x2qp4d",
      subscribed: false,
      readOnly: false,
      isOwner: false,
      setCallbacks: vi.fn(),
      focus: vi.fn(),
      resync: vi.fn(),
      setPriority: vi.fn(),
      setOffscreenPaused: vi.fn(),
      inputText: vi.fn(() => true),
      inputKey,
      inputPaste,
      inputRaw: vi.fn(() => true),
      inputMouse: vi.fn(() => true),
      inputFocus: vi.fn(() => true),
      resize: vi.fn(() => true),
      scrollbackGet: vi.fn(),
      unsubscribe,
    } as unknown as GridStreamHandle;

    const fakeBaseMux = {
      subscribe: vi.fn((_opts, cb: GridStreamCallbacks) => {
        capturedCallbacks = cb;
        return fakeHandle;
      }),
    } as unknown as GridTerminalMux;

    const focusSpy = vi.fn();
    const { mux, dispose } = createGridV2TerminalCaptureMux(fakeBaseMux, {
      hostKey: "host_y8m4k2qx7n3p",
      tabId: "tab_7kf3m9x2qp4d",
      focusTerminal: focusSpy,
    });

    const handle = mux.subscribe({ target: "tab_7kf3m9x2qp4d" }, {});
    expect(getGridV2Terminal("host_y8m4k2qx7n3p", "tab_7kf3m9x2qp4d")).toBeNull();

    // Simulate subscribe ack
    Object.assign(fakeHandle, { subscribed: true, isOwner: true });
    capturedCallbacks?.onSubscribed?.({
      op: "subscribed",
      id: 1,
      target: "tab_7kf3m9x2qp4d",
      isOwner: true,
      ownerConnected: true,
      screen: "normal",
    } as never);

    const entry = getGridV2Terminal("host_y8m4k2qx7n3p", "tab_7kf3m9x2qp4d");
    expect(entry).not.toBeNull();
    expect(entry!.canWrite()).toBe(true);

    expect(entry!.sendSubmit("ls -la")).toBe(true);
    expect(inputPaste).toHaveBeenCalledWith("ls -la", "utf8");
    expect(inputKey).toHaveBeenCalledWith("Enter");

    inputPaste.mockClear();
    inputKey.mockClear();
    expect(entry!.sendInsert("staged line")).toBe(true);
    expect(inputPaste).toHaveBeenCalledWith("staged line", "utf8");
    expect(inputKey).not.toHaveBeenCalled();

    expect(entry!.sendEnter()).toBe(true);
    expect(inputKey).toHaveBeenCalledWith("Enter");

    entry!.focusTerminal?.();
    expect(focusSpy).toHaveBeenCalledTimes(1);

    handle.unsubscribe();
    expect(unsubscribe).toHaveBeenCalledTimes(1);
    expect(getGridV2Terminal("host_y8m4k2qx7n3p", "tab_7kf3m9x2qp4d")).toBeNull();
    dispose();
  });
});
