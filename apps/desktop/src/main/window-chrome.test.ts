// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import {
  WindowChromeController,
  windowChromeOptions,
  type ChromeManagedWindow,
  type TrafficLightPosition,
} from "./window-chrome";

function createFakeWindow(initial: { fullScreen?: boolean; destroyed?: boolean } = {}) {
  const windowListeners = new Map<string, Array<() => void>>();
  const webContentsListeners = new Map<string, Array<(...args: unknown[]) => void>>();

  let fullScreen = initial.fullScreen ?? false;
  let destroyed = initial.destroyed ?? false;

  const setWindowButtonVisibility = vi.fn<(visible: boolean) => void>();
  const setWindowButtonPosition = vi.fn<(position: TrafficLightPosition | null) => void>();

  const window: ChromeManagedWindow = {
    isDestroyed: () => destroyed,
    isFullScreen: () => fullScreen,
    setWindowButtonVisibility,
    setWindowButtonPosition,
    on: ((event: "leave-full-screen" | "closed", listener: () => void) => {
      const list = windowListeners.get(event) ?? [];
      list.push(listener);
      windowListeners.set(event, list);
      return window;
    }) as ChromeManagedWindow["on"],
    webContents: {
      on: ((event: string, listener: (...args: unknown[]) => void) => {
        const list = webContentsListeners.get(event) ?? [];
        list.push(listener);
        webContentsListeners.set(event, list);
        return window;
      }) as ChromeManagedWindow["webContents"]["on"],
    },
  };

  return {
    window,
    setWindowButtonVisibility,
    setWindowButtonPosition,
    registeredWebContentsEvents(): string[] {
      return [...webContentsListeners.keys()];
    },
    setFullScreen(value: boolean) {
      fullScreen = value;
    },
    setDestroyed(value: boolean) {
      destroyed = value;
    },
    emitWindow(event: "leave-full-screen" | "closed") {
      for (const listener of windowListeners.get(event) ?? []) listener();
    },
    emitWebContents(event: string, ...args: unknown[]) {
      for (const listener of webContentsListeners.get(event) ?? []) {
        listener(...args);
      }
    },
  };
}

describe("windowChromeOptions", () => {
  it("uses hiddenInset and centered traffic lights on macOS", () => {
    expect(windowChromeOptions("main", "darwin")).toEqual({
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 13 },
    });
    expect(windowChromeOptions("issue", "darwin")).toEqual({
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 17 },
    });
  });

  it("keeps the OS-native title bar on Windows and Linux so window controls are never removed", () => {
    expect(windowChromeOptions("main", "win32")).toEqual({});
    expect(windowChromeOptions("issue", "win32")).toEqual({});
    expect(windowChromeOptions("main", "linux")).toEqual({});
    expect(windowChromeOptions("issue", "linux")).toEqual({});
  });
});

describe("WindowChromeController", () => {
  it("reference-counts overlapping immersive overlays before restoring macOS traffic lights", () => {
    const controller = new WindowChromeController("darwin");
    const fake = createFakeWindow();
    controller.register(fake.window, "main");

    // E.g. DeliverablesOverview opens, then opens AttachmentPreviewModal on top.
    controller.setImmersive(fake.window, true);
    controller.setImmersive(fake.window, true);
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(false);

    // Closing the inner modal keeps buttons hidden while the outer overview remains open.
    controller.setImmersive(fake.window, false);
    expect(fake.setWindowButtonVisibility).not.toHaveBeenCalledWith(true);

    // Closing the outer overview drops the count to 0 and restores traffic lights + position.
    controller.setImmersive(fake.window, false);
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(true);
    expect(fake.setWindowButtonPosition).toHaveBeenLastCalledWith({ x: 16, y: 13 });

    // An extra false stays clamped at 0 so the next open still hides properly.
    controller.setImmersive(fake.window, false);
    controller.setImmersive(fake.window, true);
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(false);
  });

  it("keeps traffic lights hidden when a navigation is cancelled and resets only on committed did-navigate", () => {
    const controller = new WindowChromeController("darwin");
    const fake = createFakeWindow();
    controller.register(fake.window, "main");

    expect(fake.registeredWebContentsEvents()).toEqual([
      "did-navigate",
      "render-process-gone",
    ]);

    // Two overlapping previews are open.
    controller.setImmersive(fake.window, true);
    controller.setImmersive(fake.window, true);
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(false);

    // Cancelled/blocked navigation (did-start-navigation fires, did-navigate does not),
    // in-page updates (did-navigate-in-page), and subframe loads (did-frame-navigate)
    // must leave both the hold count and hidden button state intact.
    fake.emitWebContents("did-start-navigation", {
      isMainFrame: true,
      isSameDocument: false,
    });
    fake.emitWebContents("did-navigate-in-page");
    fake.emitWebContents("did-frame-navigate");
    expect(fake.setWindowButtonVisibility).not.toHaveBeenCalledWith(true);

    // Closing one of the two overlays still preserves immersive mode because the
    // cancelled navigation did not wipe the hold count.
    controller.setImmersive(fake.window, false);
    expect(fake.setWindowButtonVisibility).not.toHaveBeenCalledWith(true);

    // A committed main-frame navigation/reload (Cmd+R, loadFile, loadURL) tears
    // down React without running useEffect cleanup, so did-navigate restores buttons.
    fake.emitWebContents("did-navigate");
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(true);
    expect(fake.setWindowButtonPosition).toHaveBeenLastCalledWith({ x: 16, y: 13 });
  });

  it("resets leaked immersive state when the renderer process crashes", () => {
    const controller = new WindowChromeController("darwin");
    const fake = createFakeWindow();
    controller.register(fake.window, "issue");

    controller.setImmersive(fake.window, true);
    fake.emitWebContents("render-process-gone");

    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(true);
    expect(fake.setWindowButtonPosition).toHaveBeenLastCalledWith({ x: 16, y: 17 });
  });

  it("ensures traffic lights are visible and positioned on window show and fullscreen exit", () => {
    const controller = new WindowChromeController("darwin");
    const fake = createFakeWindow();
    controller.register(fake.window, "main");

    controller.syncVisibility(fake.window);
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(true);
    expect(fake.setWindowButtonPosition).toHaveBeenLastCalledWith({ x: 16, y: 13 });

    // Modal opened and closed while in native fullscreen: defer button restore
    // until leaving fullscreen so AppKit receives the restore in normal mode.
    fake.setFullScreen(true);
    fake.setWindowButtonVisibility.mockClear();
    fake.setWindowButtonPosition.mockClear();
    controller.setImmersive(fake.window, true);
    controller.setImmersive(fake.window, false);
    expect(fake.setWindowButtonVisibility).not.toHaveBeenCalledWith(true);

    fake.setFullScreen(false);
    fake.emitWindow("leave-full-screen");
    expect(fake.setWindowButtonVisibility).toHaveBeenLastCalledWith(true);
    expect(fake.setWindowButtonPosition).toHaveBeenLastCalledWith({ x: 16, y: 13 });
  });

  it("is a complete no-op on Windows, Linux, and destroyed windows", () => {
    for (const platform of ["win32", "linux"] as const) {
      const controller = new WindowChromeController(platform);
      const fake = createFakeWindow();
      controller.register(fake.window, "main");
      controller.setImmersive(fake.window, true);
      controller.setImmersive(fake.window, false);
      controller.syncVisibility(fake.window);
      controller.reset(fake.window);

      expect(fake.setWindowButtonVisibility).not.toHaveBeenCalled();
      expect(fake.setWindowButtonPosition).not.toHaveBeenCalled();
    }

    const macController = new WindowChromeController("darwin");
    const destroyed = createFakeWindow({ destroyed: true });
    macController.register(destroyed.window, "main");
    macController.setImmersive(destroyed.window, true);
    macController.syncVisibility(destroyed.window);
    expect(destroyed.setWindowButtonVisibility).not.toHaveBeenCalled();
  });
});
