import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError, api } from "@multica/core/api";
import type { AgentRuntime, LocalDirectoryResourceRef, ProjectResource } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { LocalDirectoryBindingControl, LocalDirectoryBindingRow } from "./directory-binding";
import { ProjectResourcesSection } from "../../projects/components/project-resources-section";
import { projectResourceKeys } from "@multica/core/projects";
import enProjects from "../../locales/en/projects.json";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: { listRuntimes: vi.fn(), listProjectResources: vi.fn(), createProjectResource: vi.fn(), updateProjectResource: vi.fn(), deleteProjectResource: vi.fn() },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/config", () => {
  const state = { localWorktreeSupported: true };
  return { useConfigStore: Object.assign((selector: (s: typeof state) => unknown) => selector(state), { getState: () => state }) };
});
vi.mock("@multica/core/paths", () => ({ useCurrentWorkspace: () => ({ id: "ws", slug: "ws", repos: [] }) }));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "alice" } };
  return { useAuthStore: Object.assign((selector: (s: typeof state) => unknown) => selector(state), { getState: () => state }) };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const runtime = (overrides: Partial<AgentRuntime> = {}): AgentRuntime => ({
  id: "claude-a", workspace_id: "ws", daemon_id: "computer-a", name: "Claude (Mac mini)", custom_name: "Alice's Mac mini", provider: "claude",
  runtime_mode: "local", launch_header: "", status: "online", device_info: "", metadata: {},
  owner_id: "alice", visibility: "private", last_seen_at: null, created_at: "2026-10-17", updated_at: "2026-10-17", ...overrides,
});
const existing: ProjectResource & { resource_ref: LocalDirectoryResourceRef } = {
  id: "resource", project_id: "p1", workspace_id: "ws", resource_type: "local_directory",
  resource_ref: { local_path: "/work/original", daemon_id: "computer-a", label: "Original", execution_mode: "worktree" },
  label: "Project source", position: 0, created_at: "2026-10-17", created_by: "alice",
};
let resources: ProjectResource[];

function render(ui = <LocalDirectoryBindingControl projectId="p1" />) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return { ...renderWithI18n(<QueryClientProvider client={client}>{ui}</QueryClientProvider>), client };
}
async function open() {
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Add local directory" }));
  await waitFor(() => expect(screen.getByRole("combobox")).toBeEnabled());
  return { user, dialog: within(screen.getByRole("dialog")) };
}
async function choose(user: ReturnType<typeof userEvent.setup>, name = "Alice's Mac mini · Online") {
  await user.click(screen.getByRole("combobox"));
  await user.click(await screen.findByRole("option", { name }));
}

beforeEach(() => {
  vi.clearAllMocks();
  resources = [];
  vi.mocked(api.listRuntimes).mockResolvedValue([runtime(), runtime({ id: "codex-a", provider: "codex" })]);
  vi.mocked(api.listProjectResources).mockImplementation(async () => ({ resources, total: resources.length }));
  vi.mocked(api.createProjectResource).mockImplementation(async (_projectId, data) => {
    const created = { ...existing, ...data, id: `resource-${resources.length + 1}`, label: null };
    resources = [...resources, created];
    return created;
  });
  vi.mocked(api.updateProjectResource).mockImplementation(async (_projectId, _resourceId, data) => ({ ...existing, ...data, label: existing.label }));
  vi.mocked(api.deleteProjectResource).mockImplementation(async (_projectId, resourceId) => {
    resources = resources.filter((r) => r.id !== resourceId);
  });
});

describe("web local directory binding", () => {
  it("preserves a remotely changed path when saving an already-open execution mode dialog", async () => {
    resources = [{ ...existing, resource_ref: { ...existing.resource_ref, execution_mode: "in_place" } }];
    const { client } = render(<ProjectResourcesSection projectId="p1" />);
    await userEvent.click(await screen.findByRole("button", { name: enProjects.resources.mode_badge_in_place }));
    const dialog = within(screen.getByRole("dialog"));
    const refreshedRef = { ...existing.resource_ref, execution_mode: "in_place", local_path: "/work/changed-in-another-browser" };
    resources = [{ ...existing, resource_ref: refreshedRef }];
    await act(async () => { await client.invalidateQueries({ queryKey: projectResourceKeys.list("ws", "p1") }); });
    expect(await dialog.findByText(refreshedRef.local_path)).toBeVisible();
    await userEvent.click(dialog.getByText(enProjects.resources.mode_worktree_title));
    await waitFor(() => expect(api.updateProjectResource).toHaveBeenCalledWith("p1", existing.id, {
      resource_ref: { ...refreshedRef, execution_mode: "worktree" },
    }));
  });

  it("waits for deletion, preserves failures and allows the same computer to be rebound after retry", async () => {
    resources = [existing];
    let reject!: (error: Error) => void;
    vi.mocked(api.deleteProjectResource).mockImplementationOnce(() => new Promise((_resolve, fail) => { reject = fail; }));
    render(<ProjectResourcesSection projectId="p1" />);
    const actions = await screen.findByRole("button", { name: "Actions for Project source" });
    async function remove() {
      await userEvent.click(actions);
      await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
    }
    await remove();
    await waitFor(() => expect(actions).toBeDisabled());
    reject(new Error("Delete failed"));
    await waitFor(() => expect(actions).toBeEnabled());
    await remove();
    await waitFor(() => expect(actions).not.toBeInTheDocument());
    expect(api.deleteProjectResource).toHaveBeenCalledTimes(2);
    const { user, dialog } = await open();
    await choose(user);
    await user.type(dialog.getByLabelText("Directory path"), "/work/rebound");
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(resources).toHaveLength(1);
    expect(resources[0]?.resource_ref).toEqual({ daemon_id: "computer-a", local_path: "/work/rebound", execution_mode: "in_place" });
  });

  it("lets one account bind two computers to the same project even with identical paths", async () => {
    vi.mocked(api.listRuntimes).mockResolvedValue([
      runtime(),
      runtime({ id: "alice-laptop", daemon_id: "computer-b", custom_name: "Alice's laptop" }),
    ]);
    render(<ProjectResourcesSection projectId="p1" />);
    for (const name of ["Alice's Mac mini · Online", "Alice's laptop · Online"]) {
      const { user, dialog } = await open();
      await choose(user, name);
      await user.type(dialog.getByLabelText("Directory path"), "/work/shared-name");
      await user.click(dialog.getByRole("button", { name: "Add local directory" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    }
    expect(resources.map((r) => r.resource_ref)).toEqual([
      { daemon_id: "computer-a", local_path: "/work/shared-name", execution_mode: "in_place" },
      { daemon_id: "computer-b", local_path: "/work/shared-name", execution_mode: "in_place" },
    ]);
    expect(screen.getAllByRole("button", { name: "Edit directory path: /work/shared-name" })).toHaveLength(2);
  });

  it("wires the web entry and computer details into the existing project resource section", async () => {
    resources = [existing];
    render(<ProjectResourcesSection projectId="p1" />);
    expect(screen.getByRole("button", { name: "Add local directory" })).toBeVisible();
    const machine = await screen.findByText("Alice's Mac mini");
    const row = machine.closest<HTMLElement>("[data-resource-row]")!;
    expect(row).not.toHaveClass("opacity-60");
    expect(within(row).getByRole("button", { name: "Edit directory path: /work/original" })).toBeVisible();
  });

  it("groups provider records, validates before sending, and creates an in_place resource", async () => {
    render();
    const { user, dialog } = await open();
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    expect(dialog.getByText("Choose an available computer.")).toBeVisible();
    expect(api.createProjectResource).not.toHaveBeenCalled();
    await user.click(screen.getByRole("combobox"));
    await screen.findByRole("option");
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.click(screen.getByRole("option"));
    const path = dialog.getByLabelText("Directory path");
    await user.type(path, "~/work");
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    expect(path).toHaveAttribute("aria-invalid", "true");
    expect(api.createProjectResource).not.toHaveBeenCalled();
    await user.clear(path);
    await user.type(path, " /work/项目 with spaces ");
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(api.createProjectResource).toHaveBeenCalledWith("p1", {
      resource_type: "local_directory", resource_ref: { daemon_id: "computer-a", local_path: "/work/项目 with spaces", execution_mode: "in_place" },
    });
  });

  it("disables attached and private computers and permits offline configuration", async () => {
    resources = [existing];
    vi.mocked(api.listRuntimes).mockResolvedValue([
      runtime(), runtime({ id: "b", daemon_id: "b", custom_name: "Bob's private PC", owner_id: "bob" }),
      runtime({ id: "c", daemon_id: "c", custom_name: "Shared Linux", owner_id: "bob", visibility: "public", status: "offline" }),
    ]);
    render();
    const { user, dialog } = await open();
    await user.click(screen.getByRole("combobox"));
    expect(await screen.findByRole("option", { name: /Alice/ })).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("option", { name: /Bob/ })).toHaveAttribute("aria-disabled", "true");
    await user.click(screen.getByRole("option", { name: "Shared Linux · Offline" }));
    await user.type(dialog.getByLabelText("Directory path"), "/work/linux");
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    await waitFor(() => expect(api.createProjectResource).toHaveBeenCalled());
  });

  it("keeps values and shows a conflict when a concurrent create wins", async () => {
    vi.mocked(api.createProjectResource).mockImplementation(async () => {
      resources = [existing];
      throw new ApiError("conflict", 409, "Conflict");
    });
    render();
    const { user, dialog } = await open();
    await choose(user);
    await user.type(dialog.getByLabelText("Directory path"), "/work/keep-me");
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    expect(await dialog.findByText("This computer already has a directory bound to this project. Edit the existing resource.")).toBeVisible();
    expect(dialog.getByLabelText("Directory path")).toHaveValue("/work/keep-me");
    await waitFor(() => expect(api.listProjectResources).toHaveBeenCalledTimes(2));
  });

  it("updates only the path and preserves daemon, execution mode and labels", async () => {
    resources = [existing];
    render(<LocalDirectoryBindingRow projectId="p1" resource={existing} onEditMode={vi.fn()} />);
    expect(await screen.findByText("Alice's Mac mini · Online")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Edit directory path: /work/original" }));
    const dialog = within(screen.getByRole("dialog"));
    const path = dialog.getByLabelText("Directory path");
    fireEvent.change(path, { target: { value: "D:\\work\\新项目" } });
    await userEvent.click(dialog.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.updateProjectResource).toHaveBeenCalledWith("p1", "resource", {
      resource_ref: { ...existing.resource_ref, local_path: "D:\\work\\新项目" },
    }));
    expect(api.createProjectResource).not.toHaveBeenCalled();
  });

  it("holds the dialog and prevents duplicate writes while saving, then permits retry", async () => {
    let reject!: (error: Error) => void;
    vi.mocked(api.createProjectResource).mockImplementationOnce(() => new Promise((_resolve, fail) => { reject = fail; }));
    render();
    const { user, dialog } = await open();
    await choose(user);
    await user.type(dialog.getByLabelText("Directory path"), "/work/project");
    await user.dblClick(dialog.getByRole("button", { name: "Add local directory" }));
    await user.keyboard("{Escape}");
    expect(screen.getByRole("dialog")).toBeVisible();
    expect(api.createProjectResource).toHaveBeenCalledTimes(1);
    reject(new Error("Temporary failure"));
    expect(await dialog.findByText("Temporary failure")).toBeVisible();
    expect(dialog.getByLabelText("Directory path")).toHaveValue("/work/project");
    await user.click(dialog.getByRole("button", { name: "Add local directory" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(api.createProjectResource).toHaveBeenCalledTimes(2);
  });

  it("offers a retry when the computer list fails", async () => {
    vi.mocked(api.listRuntimes).mockRejectedValueOnce(new Error("Network failure"));
    render();
    await userEvent.click(screen.getByRole("button", { name: "Add local directory" }));
    const dialog = within(screen.getByRole("dialog"));
    expect(await dialog.findByText("Could not load computers or project resources. Retry before saving.")).toBeVisible();
    expect(dialog.getByRole("button", { name: "Add local directory" })).toBeDisabled();
    await userEvent.click(dialog.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(dialog.getByRole("combobox")).toBeEnabled());
  });

  it("explains the empty state without offering a save", async () => {
    vi.mocked(api.listRuntimes).mockResolvedValue([]);
    render();
    await userEvent.click(screen.getByRole("button", { name: "Add local directory" }));
    const dialog = within(screen.getByRole("dialog"));
    expect(await dialog.findByText("No computers registered in this workspace. Register a runtime first.")).toBeVisible();
    expect(dialog.getByRole("button", { name: "Add local directory" })).toBeDisabled();
  });
});
