import { z } from "zod";

export const workspaceSnapshotSchema = z
  .object({
    schema_version: z.literal(1),
    captured_at: z.string(),
    skills: z
      .array(
        z.object({
          name: z.string(),
          sha256: z.string(),
          origin: z.string().default("unknown"),
        }),
      )
      .default([]),
    repositories: z
      .array(
        z
          .object({
            path: z.string(),
            role: z.string(),
            status: z.string(),
            branch: z.string().default(""),
            commit: z.string().default(""),
            source_available: z.boolean().default(false),
            index: z.string().default("unknown"),
            generation: z.string().default(""),
            service: z.string().default(""),
            sha256: z.string().default(""),
            reason: z.string().default(""),
          })
          .transform((v) => ({
            path: v.path,
            role: v.role,
            status: v.status,
            branch: v.branch,
            commit: v.commit,
            sourceAvailable: v.source_available,
            index: v.index,
            generation: v.generation,
            service: v.service,
            sha256: v.sha256,
            reason: v.reason,
          })),
      )
      .default([]),
    clients: z.array(z.string()).default([]),
    checks: z
      .array(z.object({ name: z.string(), status: z.string() }))
      .default([]),
  })
  .transform((v) => ({
    schemaVersion: v.schema_version,
    capturedAt: v.captured_at,
    skills: v.skills,
    repositories: v.repositories,
    clients: v.clients,
    checks: v.checks,
  }));
