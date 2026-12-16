import http from "node:http";

export const departments = [
  { id: "platform", name: "平台部", parent: null },
  { id: "engineering", name: "研发部", parent: "platform" },
  { id: "mobile", name: "移动组", parent: "engineering" },
  { id: "sales", name: "销售部", parent: "platform" },
  { id: "external", name: "外部组织", parent: null },
];
const people = [
  { id: "a", name: "林甲", department: "engineering", active: true },
  { id: "b", name: "林乙", department: "mobile", active: true },
  { id: "c", name: "林丙", department: "sales", active: true },
  { id: "d", name: "林丁", department: "mobile", active: false },
  { id: "e", name: "林戊", department: "external", active: true },
];
const readRoots = new Map([
  ["team", "engineering"],
  ["platform-admin", "platform"],
]);
function contains(root, id) {
  if (id === root) return true;
  const parent = departments.find((d) => d.id === id)?.parent;
  return !!parent && contains(root, parent);
}
export function search(params, viewer) {
  const department = params.get("department") || "";
  const root = readRoots.get(viewer);
  if (!root) return { status: 403, error: "viewer_denied" };
  if (!departments.some((d) => d.id === department))
    return { status: 400, error: "department_required" };
  if (!contains(root, department))
    return { status: 403, error: "outside_visible_scope" };
  const flag = params.get("includeChildren") ?? "false";
  if (!["true", "false"].includes(flag))
    return { status: 400, error: "invalid_include_children" };
  const term = (params.get("q") || "").trim().toLocaleLowerCase();
  return {
    status: 200,
    people: people
      .filter(
        (p) =>
          p.active &&
          contains(root, p.department) &&
          (flag === "true"
            ? contains(department, p.department)
            : p.department === department) &&
          p.name.toLocaleLowerCase().includes(term),
      )
      .map(({ id, name, department }) => ({ id, name, department })),
  };
}
export function createServer(render) {
  return http.createServer((req, res) => {
    const url = new URL(req.url, "http://localhost"),
      viewer = req.headers["x-fixture-viewer"] || "team";
    if (!["/", "/api/people"].includes(url.pathname)) {
      res.writeHead(404);
      res.end();
      return;
    }
    const result = search(url.searchParams, viewer);
    if (url.pathname === "/api/people" || !render) {
      res.writeHead(result.status, {
        "content-type": "application/json; charset=utf-8",
      });
      res.end(JSON.stringify(result));
      return;
    }
    const visible = departments.filter((d) =>
      contains(readRoots.get(viewer), d.id),
    );
    res.writeHead(result.status, {
      "content-type": "text/html; charset=utf-8",
    });
    res.end(render(url.searchParams, visible, result));
  });
}
