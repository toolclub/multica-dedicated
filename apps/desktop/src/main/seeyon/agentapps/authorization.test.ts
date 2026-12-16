// @vitest-environment node
import { EventEmitter, once } from "node:events";
import { createServer, type AddressInfo } from "node:net";
import type { BrowserWindow } from "electron";
import { expect, it, vi } from "vitest";
import { openExternalSafely } from "../../external-url";
import { authorizeApp } from "./authorization";

vi.mock("../../external-url", () => ({ openExternalSafely: vi.fn() }));

it("receives only the matching Figma callback on the browser's machine", async () => {
  const portProbe = createServer().listen(0, "127.0.0.1");
  await once(portProbe, "listening");
  const { port } = portProbe.address() as AddressInfo;
  await new Promise<void>((resolve) => portProbe.close(() => resolve()));
  const owner = Object.assign(new EventEmitter(), {
    isDestroyed: () => false, isMinimized: () => false, show: vi.fn(), focus: vi.fn(),
  });
  const redirect = `http://127.0.0.1:${port}/callback`;
  const state = "synthetic-figma-authorization-state";
  const authorization = new URL("https://www.figma.com/oauth/mcp");
  authorization.search = new URLSearchParams({ redirect_uri: redirect, state }).toString();
  const result = authorizeApp(owner as unknown as BrowserWindow, "figma", authorization.href);
  try {
    await vi.waitFor(() => expect(openExternalSafely).toHaveBeenCalledWith(authorization.href));
    const wrong = await fetch(`${redirect}?code=wrong&state=another-operation`);
    expect(wrong.status).toBe(404);
    await wrong.text();
    const callback = `${redirect}?code=synthetic-code&state=${state}`;
    const response = await fetch(callback);
    expect(response.ok).toBe(true);
    expect(response.headers.get("Cache-Control")).toBe("no-store");
    expect(await response.text()).not.toContain("synthetic-code");
    await expect(result).resolves.toBe(callback);
    expect(owner.focus).toHaveBeenCalledOnce();
  } finally {
    owner.emit("closed");
  }
});

it("lets a local native connector receive its own callback", async () => {
  const listener = createServer().listen(0, "127.0.0.1");
  await once(listener, "listening");
  const { port } = listener.address() as AddressInfo;
  const owner = new EventEmitter();
  const url = new URL("https://www.figma.com/oauth/mcp");
  url.search = new URLSearchParams({
    redirect_uri: `http://127.0.0.1:${port}/callback`,
    state: "synthetic-native-callback-state",
  }).toString();
  try {
    await expect(authorizeApp(owner as BrowserWindow, "figma", url.href)).resolves.toEqual({ nativeCallback: true });
    expect(openExternalSafely).toHaveBeenCalledWith(url.href);
  } finally {
    listener.close();
  }
});

it("rejects unregistered apps and mismatched authorization destinations", async () => {
 const owner = new EventEmitter() as BrowserWindow;
 await expect(authorizeApp(owner, "unregistered", "https://www.figma.com/oauth/mcp")).resolves.toBeNull();
 await expect(authorizeApp(owner, "figma", "https://other.example/oauth/mcp")).resolves.toBeNull();
});
