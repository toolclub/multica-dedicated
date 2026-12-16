import { z } from "zod";
import { requirementsSchema, platformSkillsSchema, platformMCPSchema } from "./schema";
export const capabilitiesSchema = z
  .object({
    release_id: z.string(),
    sha256: z.string(),
    agent: z.object({
      description: z.string().default(""),
      instructions: z.string().default(""),
      conversation_starters: z
        .array(z.object({ label: z.string(), prompt: z.string() }))
        .nullish()
        .transform((v) => v ?? []),
      recommended_provider: z.string().default(""),
      recommended_model: z.string().default(""),
      skills: platformSkillsSchema.optional(),
      mcp_servers: platformMCPSchema.optional(),
    }),
    requirements: requirementsSchema,
    files: z
      .array(
        z.object({
          path: z.string(),
          sha256: z.string(),
          kind: z.string().default("unknown"),
        }),
      )
      .default([]),
  })
  .transform((v) => ({
    releaseId: v.release_id,
    sha256: v.sha256,
    agent: {
      description: v.agent.description,
      instructions: v.agent.instructions,
      conversationStarters: v.agent.conversation_starters,
      recommendedProvider: v.agent.recommended_provider,
      recommendedModel: v.agent.recommended_model,
      skills: v.agent.skills ?? [],
      mcpServers: v.agent.mcp_servers ?? {},
    },
    requirements: v.requirements,
    files: v.files,
  }));
export type PlazaCapabilities = z.infer<typeof capabilitiesSchema>;
