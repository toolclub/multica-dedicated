import { z } from "zod";
import { workspaceSnapshotSchema } from "./snapshot";
import { packageImagePreview } from "./package-image";

export const productLines = [
  "v8",
  "v5",
  "comi",
  "ai-native",
  "ehr",
  "bpp",
  "other",
] as const;
export type ProductLine = (typeof productLines)[number];

const strings = z
  .array(z.string())
  .nullish()
  .transform((v) => v ?? []);
export const requirementsSchema = z
  .object({
    product_line: z.string().default(""),
    compose_version: z.string().default(""),
    toolkit_revision: z.string().default(""),
    node_major: z.number().default(18),
    platforms: strings,
    providers: strings,
  })
  .transform((v) => ({
    productLine: v.product_line,
    composeVersion: v.compose_version,
    toolkitRevision: v.toolkit_revision,
    nodeMajor: v.node_major,
    platforms: v.platforms,
    providers: v.providers,
  }));

export const platformSkillsSchema = z.array(z.object({ name: z.string().min(1), directory: z.string().min(1) })).max(200);
export const platformMCPSchema = z.record(z.string(), z.record(z.string(), z.unknown()));

export const isWorkspaceExperienceFile = (path: string) =>
  /^knowledge\/entries\/[a-f0-9]{64}\.md$/.test(path);

const publicationMemoryRefs = z.array(z.object({
  id: z.string().min(1),
  checksum: z.string().min(1),
})).max(1024);
export type PublicationMemoryRefs = z.infer<typeof publicationMemoryRefs>;

// Keep the editable package in its portable wire format.
export const packageSchema = z
  .object({
    format: z.enum(["seeyon.agent-package/v1", "seeyon.agent-package/v2"]),
    agent: z.object({
      description: z.string(),
      instructions: z.string(),
      conversation_starters: z
        .array(z.object({ label: z.string(), prompt: z.string() }))
        .nullish()
        .transform((v) => v ?? []),
      recommended_provider: z.string(),
      recommended_model: z.string().optional(),
      skills: platformSkillsSchema.optional(),
      mcp_servers: platformMCPSchema.optional(),
    }),
    requirements: z.object({
      product_line: z.string(),
      compose_version: z.string(),
      toolkit_revision: z.string().optional(),
      node_major: z.number(),
      platforms: strings,
      providers: strings,
    }),
    files: z
      .array(
        z.object({
          path: z.string(),
          content: z.string(),
          sha256: z.string(),
          encoding: z.literal("base64").optional(),
        }),
      )
      .max(1224),
  })
  .superRefine((value, ctx) => {
    const local = value.files.filter(file => isWorkspaceExperienceFile(file.path)).length;
    if (local > 1024 || value.files.length - local > 200) {
      ctx.addIssue({ code: "custom", path: ["files"], message: "package_file_limit" });
    }
    value.files.forEach((file, index) => {
      if (
        (file.encoding || /\.(png|jpe?g|gif|webp)$/i.test(file.path)) &&
        (value.format !== "seeyon.agent-package/v2" ||
          !packageImagePreview(file))
      ) {
        ctx.addIssue({
          code: "custom",
          path: ["files", index],
          message: "invalid_package_image",
        });
      }
    });
  });
export type CapabilityPackage = z.infer<typeof packageSchema>;

export const listingSchema = z
  .object({
    id: z.string(),
    owner_id: z.string(),
    author: z.string().default(""),
    name: z.string(),
    description: z.string().default(""),
    role: z.string().default("general"),
    product_line: z.string(),
    release_id: z.string(),
    version: z.number(),
    sha256: z.string(),
    requirements: requirementsSchema,
    file_count: z.number().default(0),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
    can_manage: z.boolean().default(false),
    can_publish: z.boolean().optional(),
    can_withdraw: z.boolean().optional(),
  })
  .transform((v) => ({
    id: v.id,
    ownerId: v.owner_id,
    author: v.author,
    name: v.name,
    description: v.description,
    role: v.role,
    productLine: v.product_line,
    releaseId: v.release_id,
    version: v.version,
    sha256: v.sha256,
    requirements: v.requirements,
    fileCount: v.file_count,
    createdAt: v.created_at,
    updatedAt: v.updated_at,
    canManage: v.can_manage,
    canPublish: v.can_publish ?? v.can_manage,
    canWithdraw: v.can_withdraw ?? v.can_manage,
  }));
export type PlazaListing = z.infer<typeof listingSchema>;
export const plazaRoleListSchema = z
  .object({ roles: z.array(z.string()).nullable() })
  .transform(({ roles }) => roles ?? []);
export const plazaRoleSchema = z
  .object({ role: z.string().min(1) })
  .transform(({ role }) => role);
export const listingListSchema = z
  .object({
    next_cursor: z.string().default(""),
    items: z
      .array(listingSchema)
      .nullish()
      .transform((v) => v ?? []),
  })
  .transform((v) => ({ items: v.items, nextCursor: v.next_cursor }));

export const operationSchema = z
  .object({
    id: z.string(),
    owner_id: z.string(),
    workspace_id: z.string(),
    kind: z.string(),
    state: z.string(),
    selection: z.object({
      memory_entries: publicationMemoryRefs.optional(),
      name: z.string(),
      local_root: z.string(),
      runtime_id: z.string(),
      source_agent_id: z.string().default(""),
      product_line: z.string().default(""),
      install_mode: z.string().default("auto"),
    }),
    session_id: z.string().default(""),
    task_id: z.string().default(""),
    release_id: z.string().default(""),
    agent_id: z.string().default(""),
    error_code: z.string().default(""),
    missing_repositories: z.array(z.string().min(1).max(512)).max(100).catch([]),
    workspace_conflicts: z.array(z.object({
      path: z.string().min(1).max(512),
      reason: z.enum(["cursor-project-mcp-conflict", "tracked-project-artifact-preserved", "legacy-project-settings-need-review", "legacy-project-artifact-edited", "legacy-index-recovery-required"]),
    }).nullable().catch(null)).max(100).catch([]),
    receipt: z
      .object({
        snapshot: workspaceSnapshotSchema.nullish().catch(null),
        compose_version: z.string().default(""),
      })
      .nullish(),
    draft: packageSchema.nullish(),
    stage: z.string().default(""),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .transform((v) => ({
    id: v.id,
    ownerId: v.owner_id,
    workspaceId: v.workspace_id,
    kind: v.kind,
    state: v.state,
    selection: {
      name: v.selection.name,
      ...(v.selection.memory_entries !== undefined ? { memoryEntries: v.selection.memory_entries } : {}),
      localRoot: v.selection.local_root,
      runtimeId: v.selection.runtime_id,
      sourceAgentId: v.selection.source_agent_id,
      productLine: v.selection.product_line,
      installMode: v.selection.install_mode,
    },
    sessionId: v.session_id,
    taskId: v.task_id,
    releaseId: v.release_id,
    agentId: v.agent_id,
    errorCode: v.error_code,
    missingRepositories: v.missing_repositories,
    workspaceConflicts: v.workspace_conflicts.filter((conflict) => conflict !== null),
    snapshot: v.receipt?.snapshot ?? null,
    composeVersion: v.receipt?.compose_version ?? "",
    draft: v.draft ?? null,
    stage: v.stage,
    createdAt: v.created_at,
    updatedAt: v.updated_at,
  }));
export type PlazaOperation = z.infer<typeof operationSchema>;
export const operationListSchema = z.object({
  items: z
    .array(operationSchema)
    .nullish()
    .transform((v) => v ?? []),
});

export interface PlazaSelection {
  workspaceId: string;
  runtimeId: string;
  listingId?: string;
  targetAgentId?: string;
  helperAgentId?: string;
  sourceAgentId?: string;
  localRoot: string;
  name: string;
  role?: string;
  memoryMode?: "none" | "distill" | "entries";
  memoryEntries?: PublicationMemoryRefs;
  personalSkills?: boolean;
  ruleExtensions?: boolean;
  model?: string;
  requestKey: string;
  productLine: ProductLine | "";
  installMode?: "auto" | "new" | "existing";
  projectId?: string;
}
export interface GitLabIdentity {
  server: string;
  user: string;
  token: string;
}

export const installationSchema = z
  .object({
    agent_id: z.string(),
    name: z.string(),
    workspace_id: z.string(),
    runtime_id: z.string(),
    local_root: z.string(),
    listing_id: z.string(),
    release_id: z.string(),
    operation_id: z.string(),
    version: z.number(),
    product_line: z.string(),
    package_sha256: z.string(),
  })
  .transform((v) => ({
    agentId: v.agent_id,
    name: v.name,
    workspaceId: v.workspace_id,
    runtimeId: v.runtime_id,
    localRoot: v.local_root,
    listingId: v.listing_id,
    releaseId: v.release_id,
    operationId: v.operation_id,
    version: v.version,
    productLine: v.product_line,
    packageSha256: v.package_sha256,
  }));
export type PlazaInstallation = z.infer<typeof installationSchema>;
export const installationListSchema = z.object({
  items: z
    .array(installationSchema)
    .nullish()
    .transform((v) => v ?? []),
});

export const conversationSchema = z
  .object({
    attempt: z.number().int().positive(),
    session_id: z.string(),
    task_id: z.string().default(""),
    state: z.string().default("unknown"),
    created_at: z.string().default(""),
    current: z.boolean().default(false),
    can_send: z.boolean().default(false),
    blocked_reason: z.string().default(""),
    bootstrap_message_id: z.string().default(""),
    response_only: z.boolean().default(false),
  })
  .transform((v) => ({
    attempt: v.attempt,
    sessionId: v.session_id,
    taskId: v.task_id,
    state: v.state,
    createdAt: v.created_at,
    current: v.current,
    canSend: v.can_send,
    blockedReason: v.blocked_reason,
    bootstrapMessageId: v.bootstrap_message_id,
    responseOnly: v.response_only,
  }));
export type PlazaConversation = z.infer<typeof conversationSchema>;
export const conversationsSchema = z.object({
  items: z
    .array(conversationSchema)
    .nullish()
    .transform((v) => v ?? []),
});
export const conversationSendSchema = z
  .object({
    message_id: z.string(),
    task_id: z.string(),
    session_id: z.string(),
    attempt: z.number(),
    created_at: z.string().default(""),
    queued: z.boolean().default(false),
    supports_queue: z.boolean().default(false),
    response_only: z.boolean().default(false),
  })
  .transform((v) => ({
    messageId: v.message_id,
    taskId: v.task_id,
    sessionId: v.session_id,
    attempt: v.attempt,
    createdAt: v.created_at,
    queued: v.queued,
    supportsQueue: v.supports_queue,
    responseOnly: v.response_only,
  }));
export type PlazaConversationSend = z.infer<typeof conversationSendSchema>;

export const bootstrapVersionSchema = z
  .object({
    id: z.string(),
    version: z.string(),
    sha256: z.string(),
    source_commit: z
      .string()
      .nullish()
      .transform((v) => v ?? ""),
    created_at: z.string().default(""),
    created_by: z
      .string()
      .nullish()
      .transform((v) => v ?? ""),
    is_default: z.boolean().default(false),
    source: z.string().default("unknown"),
  })
  .transform((v) => ({
    id: v.id,
    version: v.version,
    sha256: v.sha256,
    sourceCommit: v.source_commit,
    createdAt: v.created_at,
    createdBy: v.created_by,
    isDefault: v.is_default,
    source: v.source,
  }));
export type PlazaBootstrapVersion = z.infer<typeof bootstrapVersionSchema>;
export const bootstrapRegistrySchema = z
  .object({
    can_manage: z.boolean().default(false),
    default_version_id: z.string().default(""),
    versions: z
      .array(bootstrapVersionSchema)
      .nullish()
      .transform((v) => v ?? []),
  })
  .transform((v) => ({
    canManage: v.can_manage,
    defaultVersionId: v.default_version_id,
    versions: v.versions,
  }));
export type PlazaBootstrapRegistry = z.infer<typeof bootstrapRegistrySchema>;
export const bootstrapWriteSchema = z.object({
  version: bootstrapVersionSchema,
});
export const bootstrapEventsSchema = z.object({
  items: z
    .array(
      z
        .object({
          id: z.string(),
          action: z.string(),
          version_id: z.string(),
          previous_version_id: z
            .string()
            .nullish()
            .transform((v) => v ?? ""),
          actor_id: z.string(),
          created_at: z.string(),
        })
        .transform((v) => ({
          id: v.id,
          action: v.action,
          versionId: v.version_id,
          previousVersionId: v.previous_version_id,
          actorId: v.actor_id,
          createdAt: v.created_at,
        })),
    )
    .nullish()
    .transform((v) => v ?? []),
});
export type PlazaBootstrapEvents = z.infer<typeof bootstrapEventsSchema>;
