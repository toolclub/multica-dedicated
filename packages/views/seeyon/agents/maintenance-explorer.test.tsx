import { useEffect, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { plazaApi, workspaceFileApi, workspaceFileOptionsSchema } from "@multica/core/seeyon/agents";
import type { Agent } from "@multica/core/types";
import { MaintenanceExplorer } from "./maintenance-explorer";
import en from "../../locales/en/agents.json";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (select: (v: typeof en) => string) => select(en) }),
}));
vi.mock("./workspace-file-editor", () => ({ WorkspaceFileEditor: () => null }));
vi.mock("./memory-sync-panel", () => ({ MemorySyncPanel: () => null }));
vi.mock("./memory-notebook", () => ({
  MemoryNotebook: ({
    onDirtyChange,
  }: {
    onDirtyChange: (dirty: boolean) => void;
  }) => {
    const [draft, setDraft] = useState("");
    useEffect(() => {
      onDirtyChange(!!draft);
    }, [draft, onDirtyChange]);
    return (
      <input
        aria-label="Draft"
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
      />
    );
  },
}));
let client: QueryClient;
afterEach(() => {
  cleanup();
  client?.clear();
  vi.restoreAllMocks();
});
it("ignores clicking the current tree node and discards only when navigating away", () => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const agent = {
    id: "agent",
    owner_id: "owner",
    workspace_id: "ws",
    skills: [],
    runtime_config: {},
  } as unknown as Agent;
  render(
    <QueryClientProvider client={client}>
      <MaintenanceExplorer
        agent={agent}
        userId="owner"
        wsId="ws"
      />
    </QueryClientProvider>,
  );
  expect(screen.queryByText("Skills")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", {name: en.plaza.maintenance.add_skill})).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Draft"), {
    target: { value: "unsaved note" },
  });
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.personal_memory }),
  );
  expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  expect(screen.getByLabelText("Draft")).toHaveValue("unsaved note");
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.maintenance.directory }),
  );
  expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.maintenance.discard }),
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.personal_memory }),
  );
  expect(screen.getByLabelText("Draft")).toHaveValue("");
});

it.each(["remote-index", "existing"])("shows historical index evidence only for recorded indexes (%s)", async (status) => {
  const remote = status === "remote-index";
  vi.spyOn(plazaApi, "operation").mockResolvedValue({
    id: "op",
    ownerId: "me",
    workspaceId: "ws",
    kind: "install",
    state: "completed",
    selection: {
      name: "Agent",
      localRoot: "/work",
      runtimeId: "rt",
      sourceAgentId: "",
      productLine: "comi",
      installMode: "existing",
    },
    sessionId: "",
    taskId: "",
    releaseId: "r",
    agentId: "a",
    errorCode: "",
    missingRepositories: [],
    workspaceConflicts: [],
    draft: null,
    stage: "complete",
    createdAt: "",
    updatedAt: "",
    composeVersion: remote ? "2026.11.16.1" : "2026.11.26.1",
    snapshot: {
      schemaVersion: 1,
      capturedAt: "2026-11-02T00:00:00Z",
      skills: [],
      clients: ["claude"],
      checks: [],
      repositories: [
        {
          path: "repos/dependency",
          role: "code",
          status,
          branch: "master",
          commit: "abc",
          sourceAvailable: !remote,
          index: remote ? "present-not-executed" : "not-applicable",
          generation: "g1",
          service: "https://index.example",
          sha256: "hash",
          reason: "git-permission-denied",
        },
        {
          path: "repos/unavailable",
          role: "code",
          status: "source-unavailable",
          branch: "", commit: "", sourceAvailable: false, index: "not-applicable",
          generation: "", service: "", sha256: "", reason: "",
        },
      ],
    },
  });
  client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(
    <QueryClientProvider client={client}>
      <MaintenanceExplorer
        agent={{ id: "a", owner_id: "me", workspace_id: "ws" } as Agent}
        userId="me"
        wsId="ws"
        installation={{
          agentId: "a",
          name: "Agent",
          workspaceId: "ws",
          runtimeId: "rt",
          localRoot: "/work",
          listingId: "listing",
          releaseId: "r",
          operationId: "op",
          version: 1,
          productLine: "comi",
          packageSha256: "hash",
        }}
      />
    </QueryClientProvider>,
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.maintenance.directory }),
  );
  expect(await screen.findByText(remote ? "Remote index · no source" : "Source available")).toBeInTheDocument();
  expect(!!screen.queryByText("CodeGraph")).toBe(remote);
  expect(screen.queryByText("repos/unavailable")).not.toBeInTheDocument();
  fireEvent.click(screen.getAllByRole("button",{name:/repos\/dependency/})[0]!);
  expect(!!screen.queryByText(en.plaza.catalog.remote_limit)).toBe(remote);
  expect(!!screen.queryByRole("button", { name: "CodeGraph" })).toBe(remote);
  expect(plazaApi.operation).toHaveBeenCalledWith("op","ws");
});

it("keeps memories usable before linking a suggested directory and enables import after binding", async () => {
  const unbound = workspaceFileOptionsSchema.parse({
    agent_id: "a", runtime_id: "rt", can_bind: true, suggested_root: "/suggested",
  });
  vi.spyOn(workspaceFileApi, "options").mockResolvedValue(unbound);
  const linked = { ...unbound, localRoot: "/suggested", bindingKey: "a".repeat(64), importSupported: true, bindingSource: "manual" as const };
  vi.spyOn(workspaceFileApi, "bind").mockResolvedValue(linked);
  client = new QueryClient({ defaultOptions: {queries: {retry: false}} });
  render(<QueryClientProvider client={client}>
    <MaintenanceExplorer agent={{id: "a", owner_id: "me", workspace_id: "ws"} as Agent} userId="me" wsId="ws"/>
  </QueryClientProvider>);
  expect(screen.getByLabelText("Draft")).toBeVisible();
  expect(screen.queryByRole("button", {name: en.plaza.lifecycle.public_memory})).not.toBeInTheDocument();
  fireEvent.click(await screen.findByRole("button", {name: en.plaza.binding.setup}));
  expect(await screen.findByRole("textbox", {name: en.plaza.binding.directory})).toHaveValue("/suggested");
  expect(workspaceFileApi.bind).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", {name: en.plaza.binding.save}));
  expect(await screen.findByRole("button", {name: en.plaza.binding.change})).toBeVisible();
  expect(workspaceFileApi.bind).toHaveBeenCalledWith("ws","a","rt","","/suggested","");
  fireEvent.click(screen.getByRole("button", {name: en.plaza.lifecycle.personal_memory}));
  expect(await screen.findByRole("button", {name: en.plaza.binding.import})).toBeEnabled();
});
