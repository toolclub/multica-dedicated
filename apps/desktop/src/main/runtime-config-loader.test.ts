// @vitest-environment node
import { mkdtemp, readFile, readdir, rm, writeFile } from "fs/promises";
import { join } from "path";
import { tmpdir } from "os";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("electron", () => ({
  app: { getPath: () => tmpdir() },
}));

import { loadRuntimeConfig } from "./runtime-config-loader";

const temporaryDirectories: string[] = [];
async function configDirectory() {
  const dir = await mkdtemp(join(tmpdir(), "multica-desktop-config-"));
  temporaryDirectories.push(dir);
  return dir;
}
afterEach(async () => {
  await Promise.all(temporaryDirectories.splice(0).map((dir) => rm(dir, { recursive: true, force: true })));
});

describe("loadRuntimeConfig", () => {
  it("uses dev env and ignores desktop.json during electron-vite dev", async () => {
    const dir = await configDirectory();
    const configPath = join(dir, "desktop.json");
    await writeFile(
      configPath,
      JSON.stringify({ schemaVersion: 1, apiUrl: "https://prod.example.com" }),
    );

    await expect(
      loadRuntimeConfig({
        isDev: true,
        configPath,
        env: {
          apiUrl: "http://localhost:8080",
          wsUrl: "ws://localhost:8080/ws",
          appUrl: "http://localhost:3000",
        },
      }),
    ).resolves.toEqual({
      ok: true,
      config: {
        schemaVersion: 1,
        apiUrl: "http://localhost:8080",
        wsUrl: "ws://localhost:8080/ws",
        appUrl: "http://localhost:3000",
      },
    });
  });

  it("uses the company LDAP server on first launch without requiring a saved file", async () => {
    const dir = await configDirectory();
    const result = await loadRuntimeConfig({ isDev: false, configPath: join(dir, "missing.json"), env: {} });
    expect(result).toEqual({
      ok: true,
      config: {
        schemaVersion: 1,
        apiUrl: "https://multica.example.invalid",
        appUrl: "https://multica.example.invalid",
        wsUrl: "wss://multica.example.invalid/ws",
      },
    });
    expect(await readdir(dir)).toEqual([]);
  });

  it("parses a valid packaged desktop.json", async () => {
    const dir = await configDirectory();
    const configPath = join(dir, "desktop.json");
    await writeFile(
      configPath,
      JSON.stringify({ schemaVersion: 1, apiUrl: "https://api.example.com" }),
    );

    await expect(
      loadRuntimeConfig({ isDev: false, configPath, env: {} }),
    ).resolves.toEqual({
      ok: true,
      config: {
        schemaVersion: 1,
        apiUrl: "https://api.example.com",
        wsUrl: "wss://api.example.com/ws",
        appUrl: "https://example.com",
      },
    });
    expect(JSON.parse(await readFile(configPath, "utf-8")).apiUrl).toBe("https://api.example.com");
  });

  it("fails closed when packaged desktop.json is invalid", async () => {
    const dir = await configDirectory();
    const configPath = join(dir, "desktop.json");
    await writeFile(configPath, "{");

    const result = await loadRuntimeConfig({ isDev: false, configPath, env: {} });

    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.error.message).toContain(configPath);
      expect(result.error.message).toContain("Invalid desktop runtime config JSON");
    }
  });
});
