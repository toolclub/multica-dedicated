// @vitest-environment node
import { describe, expect, it } from "vitest";
import { AgentTaskSchema } from "../../api/schemas";
import { parseWithFallback } from "../../api/schema";
import type { AgentTask } from "../../types/agent";

describe("execution recovery display metadata", () => {
  it.each([undefined, null, "true", 1])("keeps a run readable with absent or malformed pending flag %s", (value) => {
    const task = parseWithFallback<AgentTask | null>(
      { id: "run-1", status: "cancelled", execution_stop_pending: value },
      AgentTaskSchema,
      null,
      { endpoint: "execution-recovery" },
    );
    expect(task?.id).toBe("run-1");
    expect(task?.execution_stop_pending).toBe(false);
  });

  it("retains the server's explicit stop-pending signal", () => {
    const task = AgentTaskSchema.parse({ id: "run-1", status: "cancelled", execution_stop_pending: true });
    expect(task.execution_stop_pending).toBe(true);
  });
});
