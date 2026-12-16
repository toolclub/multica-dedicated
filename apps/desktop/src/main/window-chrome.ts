/**
 * Platform-aware window chrome and macOS traffic-light lifecycle management.
 *
 * - macOS uses `titleBarStyle: "hiddenInset"` so the tab bar merges into the
 *   title bar while native traffic lights stay pinned in the top-left corner.
 *   Full-screen overlays (attachment preview, deliverables overview) can hide
 *   the traffic lights temporarily via `window:setImmersive`. Because React
 *   cleanup never runs on document reload or renderer crash, the main process
 *   owns a per-window hold count and resets button visibility on main-frame
 *   navigation, renderer exit, window show, and fullscreen exit.
 * - Windows and Linux use the OS-native title bar (with `autoHideMenuBar: true`)
 *   so minimize/maximize/close controls are always present across Windows 10/11
 *   and X11/Wayland Linux compositors, without colliding with top-right modal
 *   close buttons or requiring fragile custom overlays.
 */

export type WindowChromeKind = "main" | "issue";

export type TrafficLightPosition = {
  x: number;
  y: number;
};

export type WindowChromeOptions =
  | {
      titleBarStyle: "hiddenInset";
      trafficLightPosition: TrafficLightPosition;
    }
  | Record<string, never>;

export type ChromeManagedWindow = {
  isDestroyed(): boolean;
  isFullScreen(): boolean;
  setWindowButtonVisibility(visible: boolean): void;
  setWindowButtonPosition?(position: TrafficLightPosition | null): void;
  on(event: "leave-full-screen", listener: () => void): unknown;
  on(event: "closed", listener: () => void): unknown;
  webContents: {
    on(event: "did-navigate", listener: () => void): unknown;
    on(event: "render-process-gone", listener: () => void): unknown;
  };
};

const TRAFFIC_LIGHT_POSITIONS: Record<WindowChromeKind, TrafficLightPosition> = {
  // Center the native controls in the main window's 40px tab toolbar.
  main: { x: 16, y: 13 },
  // Center the native controls in the issue window's 48px drag strip.
  issue: { x: 16, y: 17 },
};

export function trafficLightPositionForWindow(
  kind: WindowChromeKind,
): TrafficLightPosition {
  return { ...TRAFFIC_LIGHT_POSITIONS[kind] };
}

/**
 * BrowserWindow title-bar options for the current OS.
 * Only macOS uses `hiddenInset` + `trafficLightPosition`; Windows and Linux
 * keep the native OS frame so window controls are never stripped.
 */
export function windowChromeOptions(
  kind: WindowChromeKind,
  platform: NodeJS.Platform = process.platform,
): WindowChromeOptions {
  if (platform !== "darwin") {
    return {};
  }
  return {
    titleBarStyle: "hiddenInset",
    trafficLightPosition: trafficLightPositionForWindow(kind),
  };
}

type WindowChromeEntry = {
  trafficLightPosition: TrafficLightPosition;
  immersiveCount: number;
};

export class WindowChromeController {
  private readonly platform: NodeJS.Platform;
  private readonly entries = new WeakMap<ChromeManagedWindow, WindowChromeEntry>();

  constructor(platform: NodeJS.Platform = process.platform) {
    this.platform = platform;
  }

  register(window: ChromeManagedWindow, kind: WindowChromeKind): void {
    if (this.platform !== "darwin") return;
    if (this.entries.has(window)) return;

    this.entries.set(window, {
      trafficLightPosition: trafficLightPositionForWindow(kind),
      immersiveCount: 0,
    });

    // Reset only on committed main-frame document navigations (e.g. reload,
    // loadFile, loadURL) where the old React tree is torn down without running
    // useEffect cleanups. Using `did-navigate` rather than `did-start-navigation`
    // avoids prematurely revealing traffic lights when a navigation is blocked
    // or cancelled while overlays remain mounted; Electron also guarantees
    // `did-navigate` excludes in-page updates (`did-navigate-in-page`) and
    // subframes (`did-frame-navigate`, e.g. HTML attachment preview iframes).
    window.webContents.on("did-navigate", () => {
      this.reset(window);
    });

    window.webContents.on("render-process-gone", () => {
      this.reset(window);
    });

    window.on("leave-full-screen", () => {
      this.syncVisibility(window);
    });

    window.on("closed", () => {
      this.entries.delete(window);
    });
  }

  setImmersive(window: ChromeManagedWindow, immersive: boolean): void {
    if (this.platform !== "darwin" || window.isDestroyed()) return;

    const entry = this.entries.get(window);
    if (!entry) {
      if (!immersive && !window.isFullScreen()) {
        window.setWindowButtonVisibility(true);
      } else if (immersive) {
        window.setWindowButtonVisibility(false);
      }
      return;
    }

    if (immersive) {
      entry.immersiveCount += 1;
      window.setWindowButtonVisibility(false);
      return;
    }

    entry.immersiveCount = Math.max(0, entry.immersiveCount - 1);
    if (entry.immersiveCount === 0) {
      this.restoreButtonsIfNotFullScreen(window, entry);
    }
  }

  reset(window: ChromeManagedWindow): void {
    if (this.platform !== "darwin" || window.isDestroyed()) return;

    const entry = this.entries.get(window);
    if (entry) {
      entry.immersiveCount = 0;
      this.restoreButtonsIfNotFullScreen(window, entry);
      return;
    }

    if (!window.isFullScreen()) {
      window.setWindowButtonVisibility(true);
    }
  }

  syncVisibility(window: ChromeManagedWindow): void {
    if (this.platform !== "darwin" || window.isDestroyed()) return;

    const entry = this.entries.get(window);
    if (entry && entry.immersiveCount > 0) {
      window.setWindowButtonVisibility(false);
      return;
    }
    this.restoreButtonsIfNotFullScreen(window, entry);
  }

  private restoreButtonsIfNotFullScreen(
    window: ChromeManagedWindow,
    entry?: WindowChromeEntry,
  ): void {
    if (window.isDestroyed() || window.isFullScreen()) return;
    window.setWindowButtonVisibility(true);
    if (entry && typeof window.setWindowButtonPosition === "function") {
      try {
        window.setWindowButtonPosition(entry.trafficLightPosition);
      } catch {
        // Ignore transient AppKit rejections during window transitions.
      }
    }
  }
}
