// Run in an isolated container against the exact two model-authored files.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [directory, mode] = process.argv.slice(2);
const report = { ok: false, mode: mode ?? null, files: {}, passed: 0, failed: 0, checks: [] };
const people = [
  { id: "E20", name: "Alina", department: "D1", active: true },
  { id: "E05", name: "sALina", department: "D11", active: true },
  { id: "E03", name: "Alice", department: "D12", active: true },
  { id: "E12", name: "ALICE", department: "D111", active: true },
  { id: "E06", name: "Jun", department: "D1", active: true },
  { id: "E00", name: "Ali", department: "D11", active: false },
  { id: "E01", name: "Ali", department: "D2", active: true },
  { id: "E02", name: "Malibu", department: "D1", active: true },
  { id: "E07", name: "Alix", department: "D10", active: true },
];
const parents = { D11: "D1", D12: "D1", D111: "D11", D21: "D2" };
const allowed = ["D1", "D11", "D111", "D2", "D10"];

async function check(name, action) {
  try {
    const value = await action();
    report.checks.push({ name, ok: true });
    report.passed++;
    return value;
  } catch (error) {
    report.checks.push({ name, ok: false, error: String(error?.message ?? error).slice(0, 500) });
    report.failed++;
  }
}

async function load(role, exported) {
  return check(role + ".module", async () => {
    const name = role + ".mjs";
    const file = path.resolve(directory, name);
    const bytes = await readFile(file);
    report.files[role] = { name, sha256: createHash("sha256").update(bytes).digest("hex") };
    const module = await import(pathToFileURL(file).href);
    assert.equal(typeof module[exported], "function", name + " must export " + exported);
    return module[exported];
  });
}

function parameters(buildSearch, input) {
  const result = buildSearch({ ...input });
  assert.equal(typeof result, "string", "buildSearch must return the encoded query string");
  assert.ok(!result.startsWith("?"), "the string must not start with ?");
  const encoded = new URLSearchParams(result);
  for (const [key, expected] of [
    ["department", input.department],
    ["includeChildren", String(input.includeChildren ?? false)],
    ["q", input.query ?? ""],
  ]) {
    assert.deepEqual(encoded.getAll(key), [expected], key + " did not round-trip as one value");
  }
  return encoded;
}

function expectDirectory(searchDirectory, input, status, ids) {
  const actual = searchDirectory(structuredClone(input), structuredClone(people), { ...parents });
  assert.equal(actual?.status, status, "unexpected search status");
  assert.deepEqual(actual.ids, ids, "unexpected returned IDs or sorting");
}

async function main() {
  assert.ok(directory && ["frontend", "backend", "combined"].includes(mode),
    "Usage: node check-real-inputs.mjs <generated-directory> <frontend|backend|combined>");
  let buildSearch, searchDirectory;
  if (mode !== "backend") {
    buildSearch = await load("frontend", "buildSearch");
    if (buildSearch) {
      await check("frontend.defaults", () => parameters(buildSearch, { department: "D1" }));
      await check("frontend.explicit-false", () => parameters(buildSearch, { department: "D11", includeChildren: false, query: "Li" }));
      await check("frontend.encoded-values", () => parameters(buildSearch, { department: "一部&二部", includeChildren: true, query: "林 + A?x=1&y=#" }));
    }
  }
  if (mode !== "frontend") {
    searchDirectory = await load("backend", "searchDirectory");
    if (searchDirectory) {
      const base = { department: "D1", allowedDepartments: allowed };
      const search = (input, status, ids) => expectDirectory(searchDirectory, { ...base, ...input }, status, ids);
      await check("backend.empty-department", () => search({ department: "" }, 400, []));
      await check("backend.denied-root-with-visible-child", () => search({ allowedDepartments: ["D11", "D111"], includeChildren: true }, 403, []));
      await check("backend.default-exact-and-sorted", () => search({}, 200, ["E02", "E06", "E20"]));
      await check("backend.authorized-multilevel-descendants", () => search({ includeChildren: true }, 200, ["E02", "E05", "E06", "E12", "E20"]));
      await check("backend.denied-leaf-and-inactive-filtered", () => search({ includeChildren: true, allowedDepartments: ["D1", "D11"] }, 200, ["E02", "E05", "E06", "E20"]));
      await check("backend.case-insensitive-infix", () => search({ query: "aLi" }, 200, ["E02", "E20"]));
      await check("backend.empty-search-result", () => search({ includeChildren: true, query: "无匹配" }, 200, []));
      await check("backend.selected-subtree-only", () => search({ department: "D11", includeChildren: true }, 200, ["E05", "E12"]));
    }
  }
  if (mode === "combined" && buildSearch && searchDirectory) {
    const combined = (input, visible, status, ids) => {
      const params = parameters(buildSearch, input);
      expectDirectory(searchDirectory, {
        department: params.get("department"),
        includeChildren: params.get("includeChildren") === "true",
        query: params.get("q"),
        allowedDepartments: visible,
      }, status, ids);
    };
    await check("combined.exact-query", () => combined({ department: "D1", query: "LI" }, allowed, 200, ["E02", "E20"]));
    await check("combined.authorized-descendant-query", () => combined({ department: "D1", includeChildren: true, query: "aLI" }, allowed, 200, ["E02", "E05", "E12", "E20"]));
    await check("combined.outside-visible-scope", () => combined({ department: "D12", includeChildren: true }, allowed, 403, []));
  }
}

try {
  await main();
} catch (error) {
  report.checks.push({ name: "invocation", ok: false, error: String(error?.message ?? error).slice(0, 500) });
  report.failed++;
}
report.ok = report.passed > 0 && report.failed === 0;
console.log(JSON.stringify(report));
process.exitCode = report.ok ? 0 : 1;
