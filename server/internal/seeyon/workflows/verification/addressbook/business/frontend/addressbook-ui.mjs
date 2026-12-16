const escapeHTML = (s) =>
  String(s ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
export function searchParams({ department, q = "", includeChildren = false }) {
  return new URLSearchParams({
    department,
    q: q.trim(),
    includeChildren: String(includeChildren),
  });
}
export function render(params, departments, result) {
  const selected = params.get("department") || "";
  const options = [
    '<option value="">请选择部门</option>',
    ...departments.map(
      (d) =>
        '<option value="' +
        escapeHTML(d.id) +
        '"' +
        (d.id === selected ? " selected" : "") +
        ">" +
        escapeHTML(d.name) +
        "</option>",
    ),
  ].join("");
  const rows = (result.people || [])
    .map(
      (p) =>
        '<li data-person="' +
        escapeHTML(p.id) +
        '">' +
        escapeHTML(p.name) +
        "</li>",
    )
    .join("");
  const feedback =
    result.status !== 200
      ? '<p role="alert">' +
        (result.status === 403 ? "没有该部门的查看权限" : "请选择有效部门") +
        "</p>"
      : rows
        ? "<ul>" + rows + "</ul>"
        : '<p role="status">当前范围内没有匹配的人员</p>';
  return (
    '<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>通讯录</title><main><h1>通讯录</h1><form method="GET" action="/"><label>部门<select required name="department">' +
    options +
    '</select></label><label>姓名<input name="q" value="' +
    escapeHTML(params.get("q")) +
    '"></label><label><input type="checkbox" name="includeChildren" value="true"' +
    (params.get("includeChildren") === "true" ? " checked" : "") +
    ">包含下级部门</label><button>搜索</button></form>" +
    feedback +
    "</main></html>"
  );
}
