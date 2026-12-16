import { z } from "zod";

const warningSchema = z.object({
 plugin_id: z.string().regex(/^[a-z][a-z0-9_-]{0,63}$/),
 code: z.string().min(1).max(128),
});
const eventSchema = z.object({ warnings: z.array(warningSchema).max(256) });
export type AppTaskWarning = z.infer<typeof warningSchema>;

export function isAppTaskWarning(item: { type: string; tool?: string | null }): boolean {
 return item.type === "text" && item.tool === "multica.app.unavailable";
}

export function appTaskWarnings(items: readonly { type: string; tool?: string | null; input?: unknown }[]): AppTaskWarning[] {
 const found = new Map<string, AppTaskWarning>();
 for (const item of items) {
  if (!isAppTaskWarning(item)) continue;
  const parsed = eventSchema.safeParse(item.input);
  if (!parsed.success) continue;
  for (const warning of parsed.data.warnings) found.set(warning.plugin_id, warning);
 }
 return [...found.values()];
}
