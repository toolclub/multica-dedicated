const systemVariables = new Set([
  "WORKSPACE", "PATH", "HOME", "SHELL", "USER", "PWD", "TMPDIR", "LANG", "LC_ALL", "TERM", "TZ",
  "TMP", "TEMP", "OSTYPE", "HOSTNAME", "LOGNAME", "SHLVL", "EDITOR", "PAGER", "IFS",
  "RANDOM", "SECONDS", "LINENO",
]);

// Display referenced names only. The server resolves the actual personal variables.
export function platformMCPVariables(servers: Record<string, Record<string, unknown>>) {
  const names = new Set<string>();
  function visit(value: unknown) {
    if (typeof value === "string") {
      for (const match of value.matchAll(/(?<!\\)\$(?:\{([A-Z_][A-Z0-9_]*)\}|([A-Z_][A-Z0-9_]*))/g)) {
        const name = match[1] ?? match[2]!;
        if (!systemVariables.has(name)) names.add(name);
      }
    } else if (Array.isArray(value)) {
      value.forEach(visit);
    } else if (value && typeof value === "object") {
      Object.values(value).forEach(visit);
    }
  }
  visit(servers);
  return [...names].sort();
}
