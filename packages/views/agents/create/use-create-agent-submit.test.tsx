// @vitest-environment jsdom

import { isValidElement, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { EMPTY_AGENT_DRAFT } from "@multica/core/agents";
import { toast } from "sonner";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent } from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import enAgents from "../../locales/en/agents.json";
import enBilling from "../../locales/en/billing.json";
import { ApiError } from "@multica/core/api";
import { workspaceFeatureKeys } from "@multica/core/billing";

const mockCreateAgent = vi.hoisted(() => vi.fn());
const mockCreateAgentShare = vi.hoisted(() => vi.fn());
const mockReplace = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (agentId: string) => `/acme/agents/${agentId}`,
    squadDetail: (squadId: string) => `/acme/squads/${squadId}`,
    newAgentDone: (agentId: string) => `/acme/agents/new/done/${agentId}`,
  }),
}));

vi.mock("../../navigation", () => ({
  useNavigation: () => ({ replace: mockReplace }),
}));

vi.mock("@multica/core/api", () => {
  class ApiError extends Error {
    status: number;
    body: unknown;
    constructor(message: string, status: number, _statusText?: string, body?: unknown) {
      super(message);
      this.status = status;
      this.body = body;
    }
  }
  return {
    api: {
      createAgent: mockCreateAgent,
      createAgentShare: mockCreateAgentShare,
      addSquadMember: vi.fn(),
    },
    ApiError,
  };
});

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), warning: vi.fn() },
}));

import { useCreateAgentSubmit } from "./use-create-agent-submit";

const CREATED_AGENT: Agent = {
  id: "agent-new",
  workspace_id: "ws-1",
  runtime_id: "runtime-1",
  name: "Blank agent",
  description: "",
  instructions: "",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-1",
  skills: [],
  created_at: "2026-08-15T00:00:00Z",
  updated_at: "2026-08-15T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

function wrapper(queryClient: QueryClient) {
  return function TestWrapper({ children }: { children: ReactNode }) {
    return (
      <I18nProvider locale="en" resources={{ en: { agents: enAgents, billing: enBilling } }}>
        <QueryClientProvider client={queryClient}>
          {children}
        </QueryClientProvider>
      </I18nProvider>
    );
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  mockCreateAgent.mockResolvedValue(CREATED_AGENT);
});

describe("useCreateAgentSubmit cache handoff", () => {
  it("hydrates list and detail before navigating without awaiting reconciliation", async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData<Agent[]>(workspaceKeys.agents("ws-1"), []);

    // A slow list reconciliation must not gate the detail route.
    vi.spyOn(queryClient, "invalidateQueries").mockReturnValue(
      new Promise<void>(() => {}),
    );
    let navigationSnapshot:
      | { path: string; list: Agent[] | undefined; detail: Agent | undefined }
      | undefined;
    mockReplace.mockImplementation((path: string) => {
      navigationSnapshot = {
        path,
        list: queryClient.getQueryData<Agent[]>(
          workspaceKeys.agents("ws-1"),
        ),
        detail: queryClient.getQueryData<Agent>(
          workspaceKeys.agent("ws-1", CREATED_AGENT.id),
        ),
      };
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    expect(navigationSnapshot).toEqual({
      path: "/acme/agents/new/done/agent-new",
      list: [CREATED_AGENT],
      detail: CREATED_AGENT,
    });
    expect(queryClient.invalidateQueries).toHaveBeenCalledWith({
      queryKey: workspaceKeys.agents("ws-1"),
    });
  });
  it("shares the created agent to the workspaces picked in the draft", async () => {
    mockCreateAgentShare.mockResolvedValue({
      agent_id: "agent-new",
      workspace_id: "ws-2",
      created_at: "",
    });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            sharedWorkspaceIds: new Set(["ws-2", "ws-3"]),
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    expect(mockCreateAgentShare).toHaveBeenCalledWith("agent-new", "ws-2");
    expect(mockCreateAgentShare).toHaveBeenCalledWith("agent-new", "ws-3");
  });

  it("submits cross-workspace skill ids and reports the copy counts", async () => {
    mockCreateAgent.mockResolvedValue({
      ...CREATED_AGENT,
      skills: [
        {
          id: "clone-skill",
          name: "Review (2)",
          description: "",
          enabled: true,
        },
      ],
    });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            skillIds: new Set(["source-skill"]),
            foreignSkills: [
              {
                id: "source-skill",
                name: "Review",
                workspaceId: "ws-src",
                sameNameAsTarget: true,
              },
            ],
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    // The foreign id travels in skill_ids; the server authorizes and clones it.
    expect(mockCreateAgent).toHaveBeenCalledWith(
      expect.objectContaining({ skill_ids: ["source-skill"] }),
    );

    const summary = vi
      .mocked(toast.success)
      .mock.calls.map(([message]) => message)
      .find(
        (message) =>
          isValidElement<{ "data-testid"?: string }>(message) &&
          message.props["data-testid"] === "agent-copy-skill-summary",
      );
    if (!isValidElement<{ children?: string }>(summary)) {
      throw new Error("copied-skill summary toast was not shown");
    }
    // The server returned "Review (2)", so the copy was renamed — the notice
    // reports the response, not the form's preview.
    expect(summary.props.children).toContain("Also copied 1 skill");
    expect(summary.props.children).toContain("was renamed");
  });

  it("submits disabled source skill ids so the copy keeps the source state", async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            skillIds: new Set(["source-skill", "local-skill"]),
            disabledSkillIds: new Set(["source-skill"]),
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    expect(mockCreateAgent).toHaveBeenCalledWith(
      expect.objectContaining({
        skill_ids: ["source-skill", "local-skill"],
        disabled_skill_ids: ["source-skill"],
      }),
    );
  });

  it("does not report skill copies for an ordinary create", async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            skillIds: new Set(["local-skill"]),
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    // Upstream moved the created-agents confirmation onto the done step, so an
    // ordinary create raises no toast at all; the copy notice is the only one.
    expect(vi.mocked(toast.success)).not.toHaveBeenCalled();
  });

  it("explains a deny-policy refusal instead of calling it a name conflict", async () => {
    mockCreateAgent.mockRejectedValue(
      new ApiError("denied", 409, "Conflict", {
        error: "this workspace does not accept foreign agents",
        code: "workspace_foreign_agent_policy_denied",
      }),
    );
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            skillIds: new Set(["source-skill"]),
            foreignSkills: [
              {
                id: "source-skill",
                name: "Review",
                workspaceId: "ws-src",
                sameNameAsTarget: false,
              },
            ],
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    expect(result.current.nameError).toBeNull();
    expect(result.current.formError).toBe(
      "This workspace does not accept foreign agents, so their skills cannot be copied here.",
    );
  });

  it("explains an exhausted rename budget instead of a name conflict", async () => {
    mockCreateAgent.mockRejectedValue(
      new ApiError("conflict", 409, "Conflict", {
        error: "no free name left for the copied skill",
        code: "shared_skill_copy_name_exhausted",
      }),
    );
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            skillIds: new Set(["source-skill"]),
            foreignSkills: [
              {
                id: "source-skill",
                name: "Review",
                workspaceId: "ws-src",
                sameNameAsTarget: true,
              },
            ],
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    expect(result.current.nameError).toBeNull();
    expect(result.current.formError).toBe(
      "This skill could not be copied because no available name was found. Rename an existing skill and try again.",
    );
  });

  it("localizes an oversized copy instead of showing the English cap", async () => {
    mockCreateAgent.mockRejectedValue(
      new ApiError("too large", 413, "Payload Too Large", {
        error: "skill copy is 9437184 bytes, exceeding the 8388608 byte limit",
        code: "shared_skill_copy_cap_exceeded",
        category: "bundle_size",
        limit: "8 MiB",
      }),
    );
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: {
            ...EMPTY_AGENT_DRAFT,
            name: CREATED_AGENT.name,
            runtimeId: CREATED_AGENT.runtime_id,
            skillIds: new Set(["source-skill"]),
            foreignSkills: [
              {
                id: "source-skill",
                name: "Review",
                workspaceId: "ws-src",
                sameNameAsTarget: false,
              },
            ],
          },
          runtimeId: CREATED_AGENT.runtime_id,
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await act(async () => {
      await result.current.create();
    });

    expect(result.current.nameError).toBeNull();
    expect(result.current.formError).toBe(
      "This skill cannot be copied: the total size exceeds the 8 MiB limit.",
    );
  });
});

describe("useCreateAgentSubmit plan refusal", () => {
  it("shows the paid-feature message for feature_locked and refetches the plan", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    mockCreateAgent.mockRejectedValue(
      new ApiError("locked", 403, "Forbidden", { code: "feature_locked", feature: "agent_invocation_members" }),
    );
    const { result } = renderHook(
      () =>
        useCreateAgentSubmit({
          draft: { ...EMPTY_AGENT_DRAFT, name: "Shared", runtimeId: "runtime-1", permissionScope: "members", memberIds: new Set(["u2"]) },
          runtimeId: "runtime-1",
          squadId: null,
        }),
      { wrapper: wrapper(queryClient) },
    );
    await act(async () => {
      await result.current.create();
    });
    expect(result.current.formError).toBe(enBilling.paid_feature.locked_error);
    expect(result.current.nameError).toBeNull();
    expect(invalidate).toHaveBeenCalledWith({ queryKey: workspaceFeatureKeys.all("ws-1") });
    expect(mockReplace).not.toHaveBeenCalled();
  });
});
