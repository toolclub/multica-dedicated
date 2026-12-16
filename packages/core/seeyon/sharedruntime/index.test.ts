// @vitest-environment node
import { expect, it } from "vitest";
import { canBindAgentRuntime } from "./index";
it("offers foreign public runtimes and rejects private ownership mismatches",()=>{
 const r={owner_id:"B",visibility:"public" as const};
 expect(canBindAgentRuntime(r,"A","A")).toBe(true);
 expect(canBindAgentRuntime({...r,visibility:"private"},"A","A")).toBe(false);
 expect(canBindAgentRuntime({...r,visibility:"private"},"B","A")).toBe(false);
 expect(canBindAgentRuntime({...r,visibility:"private"},"B","B")).toBe(true);
 expect(canBindAgentRuntime({...r,owner_id:null},"A","A")).toBe(false);
});
