import { z } from "zod";

export type RequirementStartInput = { version: string; module?: string };

export const requirementStartSchema = z.object({
  version: z.string(),
  module: z.string().optional(),
  project_id: z.string(),
  project_name: z.string(),
}).optional().catch(undefined);

export type RequirementStart = NonNullable<z.infer<typeof requirementStartSchema>>;

export const requirementStartIntent = "quickStart";
export const requirementStartDraftKey = "new-requirement";

export function validRequirementDirectorySegment(value: string) {
  return Array.from(value).length <= 80 &&
    !["", ".", ".."].includes(value) &&
    !/[/\\\p{Cc}]/u.test(value);
}

export const workflowLibraryTab = "workflow-orchestration";
export const workflowLibraryHref = (settingsPath: string) =>
  `${settingsPath}?tab=${workflowLibraryTab}`;

export type RequirementTemplate = { id: string; revision: number };

export function requirementStartHref(chatPath: string, template?: RequirementTemplate) {
  const search = new URLSearchParams({ [requirementStartIntent]: "requirement" });
  if (template) {
    search.set("template", template.id);
    search.set("revision", String(template.revision));
  }
  return `${chatPath}?${search}`;
}

export function readRequirementTemplate(search: URLSearchParams): RequirementTemplate | undefined {
  const id = search.get("template");
  const revision = Number(search.get("revision"));
  return id && Number.isSafeInteger(revision) && revision > 0 ? { id, revision } : undefined;
}

export function requirementDraftKey(template?: RequirementTemplate) {
  return template ? `${requirementStartDraftKey}:${template.id}:${template.revision}` : requirementStartDraftKey;
}
