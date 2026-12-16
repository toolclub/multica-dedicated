// @vitest-environment node
import { expect, it, vi } from "vitest";
import { ApiClient } from "../../api/client";
import { parseIssueBatchUpdateResult, workflowBatchFailures } from "./batch-update";

it("defaults missing per-item failures for older backends",()=>{
  expect(parseIssueBatchUpdateResult({updated:2})).toEqual({updated:2,errors:[]});
});
it("preserves per-item errors and translates their issue IDs at the boundary",()=>{
  const result=parseIssueBatchUpdateResult({updated:1,errors:[{issue_id:"blocked",code:"workflow_acceptance_required"},{issue_id:"other",code:"forbidden"}]});
  expect(result.errors).toEqual([{issueId:"blocked",code:"workflow_acceptance_required"},{issueId:"other",code:"forbidden"}]);
  expect(workflowBatchFailures(result.errors)).toEqual([{issueId:"blocked",code:"workflow_acceptance_required"}]);
});
it.each([{}, {updated:-1},{updated:"2"},{updated:1,errors:null},{updated:1,errors:[{issue_id:"broken"}]},{updated:1,errors:[{issue_id:42,code:"workflow_blocked"}]}])("rejects malformed batch results without reporting success: %j",(raw)=>{
  expect(()=>parseIssueBatchUpdateResult(raw)).toThrow("Invalid issue batch update response");
});
it("parses the actual batch API response instead of discarding partial failures",async()=>{
  const fetch=vi.spyOn(globalThis,"fetch").mockResolvedValue(new Response(JSON.stringify({updated:1,errors:[{issue_id:"blocked",code:"workflow_acceptance_required"}]}),{status:200}));
  try {
    const api=new ApiClient("http://example.test");
    expect(await api.batchUpdateIssues(["success","blocked"],{status:"done"})).toEqual({updated:1,errors:[{issueId:"blocked",code:"workflow_acceptance_required"}]});
  } finally {fetch.mockRestore();}
});
