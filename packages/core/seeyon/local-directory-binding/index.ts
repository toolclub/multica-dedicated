import type { AgentRuntime, LocalDirectoryExecutionMode, ProjectResource, UpdateProjectResourceRequest } from "../../types";
import { isRuntimeUsableForUser } from "../../runtimes/access";
export { useRemoveDirectoryBinding } from "./mutations";

export interface DirectoryMachine {
  daemonId: string;
  name: string;
  online: boolean;
  attached: boolean;
  usable: boolean;
}

/** Structural input from the shared buildRuntimeMachines presentation helper. */
interface MachineInput {
  daemonId: string | null;
  title: string;
  mode: AgentRuntime["runtime_mode"];
  onlineCount: number;
  runtimes: AgentRuntime[];
}

export function directoryMachines(
  machines: MachineInput[],
  resources: ProjectResource[],
  userId: string | null,
): DirectoryMachine[] {
  const attached = new Set(
    resources.filter((r) => r.resource_type === "local_directory" && "daemon_id" in r.resource_ref)
      .map((r) => "daemon_id" in r.resource_ref ? r.resource_ref.daemon_id : null),
  );
  return machines.flatMap((machine) => {
    if (machine.mode !== "local" || !machine.daemonId) return [];
    return [{
      daemonId: machine.daemonId,
      name: machine.title,
      online: machine.onlineCount > 0,
      attached: attached.has(machine.daemonId),
      usable: machine.runtimes.some((r) => isRuntimeUsableForUser(r, userId)),
    }];
  });
}

/** Matches the API's POSIX, Windows drive and UNC absolute-path syntax. */
export function isAbsoluteDirectoryPath(value: string): boolean {
  const path = value.trim();
  return path.startsWith("/") || path.startsWith("\\\\") || /^[a-z]:[\\/]/i.test(path);
}

export function currentDirectoryPath(resources: ProjectResource[], resourceId: string): string | undefined {
  const ref = resources.find((r) => r.id === resourceId && r.resource_type === "local_directory")?.resource_ref;
  return ref && "local_path" in ref && typeof ref.local_path === "string" ? ref.local_path : undefined;
}

/** A mode dialog must not replay the path it captured when it opened. */
export function prepareDirectoryModeChange(
  resources: ProjectResource[],
  resourceId: string,
  mode: LocalDirectoryExecutionMode,
): { resourceId: string; data: UpdateProjectResourceRequest } | null {
  const current = resources.find((r) => r.id === resourceId && r.resource_type === "local_directory");
  if (!current) throw new Error("The directory was removed. Close this dialog and reload the project.");
  const ref = current.resource_ref;
  const currentMode = "execution_mode" in ref && ref.execution_mode === "worktree" ? "worktree" : "in_place";
  if (currentMode === mode) return null;
  return { resourceId, data: { resource_ref: { ...ref, execution_mode: mode } } };
}
