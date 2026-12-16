// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("../../api", async () => {
  const { ApiClient } = await import("../../api/client");
  const api = new ApiClient("https://multica.example");
  api.setToken("session-test-token");
  return { api };
});
import { plazaApi } from "./api";

afterEach(() => vi.unstubAllGlobals());

describe("real API transport routing", () => {
  it("uses the registered API prefix and authenticated headers", async () => {
    const fetch = vi.fn().mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ items: [] }), {
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );
    vi.stubGlobal("fetch", fetch);
    await plazaApi.list();
    await plazaApi.installations();
    await plazaApi.operations();
    expect(fetch.mock.calls.map((call) => call[0])).toEqual([
      "https://multica.example/api/seeyon/agents/",
      "https://multica.example/api/seeyon/agents/installations",
      "https://multica.example/api/seeyon/agents/operations",
    ]);
    expect(fetch.mock.calls[0]?.[1].headers.Authorization).toBe(
      "Bearer session-test-token",
    );
  });

  it("keeps publication writes on the authenticated API origin", async () => {
    const fetch = vi.fn().mockResolvedValue(
      new Response("{}", {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetch);
    await plazaApi.withdraw("published-id");
    expect(fetch.mock.calls[0]?.[0]).toBe(
      "https://multica.example/api/seeyon/agents/published-id/withdraw",
    );
    expect(fetch.mock.calls[0]?.[1].method).toBe("POST");
  });
});

describe("scoped conversation and baseline transport", () => {
  it("pins the selected workspace instead of a later active-tab workspace", async () => {
    const fetch = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ items: [] }), {
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetch);
    await plazaApi.conversations("workspace-a", "operation-a");
    expect(fetch.mock.calls[0]?.[0]).toBe(
      "https://multica.example/api/seeyon/agents/operations/operation-a/conversations",
    );
    expect(fetch.mock.calls[0]?.[1].headers["X-Workspace-ID"]).toBe(
      "workspace-a",
    );
    expect(fetch.mock.calls[0]?.[1].headers["X-Workspace-Slug"]).toBe("");
  });
  it("uses an immutable request key and preserves terminal response-only status", async () => {
    const fetch = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          message_id: "m",
          task_id: "t",
          session_id: "s",
          attempt: 2,
          created_at: "",
          queued: false,
          supports_queue: true,
          response_only: true,
        }),
        { headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetch);
    const result = await plazaApi.sendConversation(
      "w",
      "op",
      "s",
      "Explain failure",
      "stable-id",
    );
    expect(result.responseOnly).toBe(true);
    expect(JSON.parse(fetch.mock.calls[0]?.[1].body)).toEqual({
      content: "Explain failure",
      request_key: "stable-id",
    });
  });
  it("uploads a raw archive with workspace authentication and no JSON serialization", async () => {
    const fetch = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          version: { id: "v", version: "2026.09.28.1", sha256: "sha" },
        }),
        { headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetch);
    const blob = new Blob(["PK fixture"]);
    await plazaApi.uploadBootstrap("w", blob, "a".repeat(40));
    expect(fetch.mock.calls[0]?.[1].body).toBe(blob);
    expect(fetch.mock.calls[0]?.[1].headers["Content-Type"]).toBe(
      "application/octet-stream",
    );
    expect(fetch.mock.calls[0]?.[1].headers["X-Workspace-ID"]).toBe("w");
    expect(fetch.mock.calls[0]?.[0]).toContain(
      "source_commit=" + "a".repeat(40),
    );
  });
});

it("uploads private reviews using authenticated multipart with a stable request identity", async () => {
  const { agentMemoryApi } = await import("./memory");
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ items: [] })));
  vi.stubGlobal("fetch", fetch);
  const source = new File(["retro"], "retro.md", { type: "text/markdown" });
  await agentMemoryApi.upload("workspace-a", "agent-a", source, "retry-id", new AbortController().signal);
  const [url, init] = fetch.mock.calls[0]!;
  expect(url).toBe("https://multica.example/api/seeyon/agents/memory/uploads");
  expect(init.headers.Authorization).toBe("Bearer session-test-token");
  expect(init.headers["X-Workspace-ID"]).toBe("workspace-a");
  expect(init.headers["Content-Type"]).toBeUndefined();
  expect(init.body.get("file").name).toBe("retro.md");
  expect(init.body.get("agent_id")).toBe("agent-a");
  expect(init.body.get("request_id")).toBe("retry-id");
});
