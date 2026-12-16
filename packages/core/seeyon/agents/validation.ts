import { type GitLabIdentity, type PlazaSelection } from "./schema";

export const plazaRoles = ["product", "development", "testing"] as const;
export const customPlazaRolePrefix = "tag:";

export function validCustomPlazaRole(value: string): boolean {
  const name = value.normalize("NFKC").trim().replace(/\s+/g, " ");
  return (
    name.length > 0 &&
    Array.from(name).length <= 24 &&
    !/[\p{Cc}\p{Cf}]/u.test(name)
  );
}

export function selectionError(
  input: PlazaSelection,
  kind: "export" | "install",
  gitlab?: GitLabIdentity,
): string | null {
  if (!input.workspaceId || !input.runtimeId) return "runtime_required";
  if (!input.name.trim() || Array.from(input.name.trim()).length > 64)
    return "invalid_name";
  if (
    !/^(?:\/(?!$)|[A-Za-z]:[\\/].+)/.test(input.localRoot.trim()) ||
    ["\0", "\r", "\n"].some((char) => input.localRoot.includes(char))
  )
    return "absolute_workspace_root_required";
  if (kind === "export" && !input.sourceAgentId) return "source_agent_required";
  if (
    input.role?.startsWith(customPlazaRolePrefix) &&
    !validCustomPlazaRole(input.role.slice(customPlazaRolePrefix.length))
  )
    return "invalid_role";
  if (gitlab && (!gitlab.server || !gitlab.user || !gitlab.token))
    return "gitlab_identity_incomplete";
  if (kind === "install" && input.installMode === "new" && !gitlab)
    return "gitlab_identity_required";
  if (gitlab) {
    try {
      const u = new URL(gitlab.server);
      if (
        !["http:", "https:"].includes(u.protocol) ||
        u.username ||
        u.password ||
        u.search ||
        u.hash
      )
        return "invalid_gitlab_server";
    } catch {
      return "invalid_gitlab_server";
    }
  }
  return null;
}
export function suggestAgentName(name: string, existing: string[]): string {
  const names = new Set(
    existing.map((v) => v.normalize("NFKC").trim().toLocaleLowerCase()),
  );
  const base = Array.from(name.trim()).slice(0, 58).join("") || "Agent";
  if (!names.has(base.toLocaleLowerCase())) return base;
  for (let i = 2; i < 10000; i++) {
    const next = `${base} ${i}`;
    if (!names.has(next.toLocaleLowerCase())) return next;
  }
  return `${base.slice(0, 48)} ${Date.now()}`;
}
export function operationAction(
  state: string,
): "review" | "register" | "retry" | "wait" | "done" | "none" {
  switch (state) {
    case "awaiting_review":
      return "review";
    case "installed":
      return "register";
    case "cancelled":
    case "failed":
      return "retry";
    case "pending":
    case "running":
      return "wait";
    case "completed":
    case "published":
      return "done";
    default:
      return "none";
  }
}
