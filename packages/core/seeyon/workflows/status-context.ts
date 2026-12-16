import { z } from "zod";
import { api, parseWithFallback } from "../../api";

const path = "/api/seeyon/workflows/node-status-contexts";
const statusContextSchema = z.object({
  issue_id: z.string(),
  document_id: z.string(),
  node_id: z.string(),
  round: z.number().int().positive(),
  dispatch_epoch: z.number().int().positive(),
  issue_revision: z.number().int().positive().optional(),
  state: z.string(),
  status_disposition: z.string().optional(),
});

export type WorkflowStatusContext = z.infer<typeof statusContextSchema>;

export async function workflowStatusContexts(ids: string[]): Promise<WorkflowStatusContext[]> {
  const result: WorkflowStatusContext[] = [];
  for (let offset = 0; offset < ids.length; offset += 200) {
    const raw = await api.requestJSON(path, {
      method: "POST", body: JSON.stringify({ issue_ids: ids.slice(offset, offset + 200) }),
    });
    const rows = parseWithFallback<WorkflowStatusContext[] | null>(raw, z.array(statusContextSchema), null, { endpoint: path });
    if (!rows) throw new Error("Invalid workflow status context");
    result.push(...rows);
  }
  return result;
}
