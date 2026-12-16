// @vitest-environment node
import { describe, expect, it } from "vitest";
import { appTaskWarnings } from "./task-warnings";

describe("persisted application warnings", () => {
 it("reads structured task events and deduplicates reconnect/retry notices", () => {
  const row = {type:"text",tool:"multica.app.unavailable",input:{warnings:[{plugin_id:"figma",code:"runtime_busy"}]}};
  expect(appTaskWarnings([row,row])).toEqual([{plugin_id:"figma",code:"runtime_busy"}]);
 });
 it("does not interpret model text or malformed input as a platform notice", () => {
  expect(appTaskWarnings([{type:"text",input:{warnings:[{plugin_id:"figma",code:"runtime_busy"}]}},{type:"text",tool:"multica.app.unavailable",input:{warnings:[{plugin_id:"../private",code:42}]}}])).toEqual([]);
 });
});
