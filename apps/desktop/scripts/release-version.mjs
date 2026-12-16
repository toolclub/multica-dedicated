// Shared by packaging and CLI compilation so managed builds cannot drift.
export function managedReleaseVersion(env = process.env) {
  const value = env.MULTICA_RELEASE_VERSION;
  if (value === undefined) return null;
  const version = value.trim();
  const match = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-ldap\.(\d{8})\.([1-9]\d*)$/.exec(version);
  if (!match) throw new Error("MULTICA_RELEASE_VERSION must be <source-version>-ldap.YYYYMMDD.<sequence>, without leading zeros in the sequence");
  const day = match[4];
  const iso = `${day.slice(0,4)}-${day.slice(4,6)}-${day.slice(6,8)}`;
  const date = new Date(`${iso}T00:00:00Z`);
  if (Number.isNaN(date.getTime()) || date.toISOString().slice(0,10) !== iso) throw new Error("Invalid release date");
  return version;
}

export function buildTimestamp(env = process.env) {
  const value = env.MULTICA_BUILD_TIME || new Date().toISOString().replace(/\.\d+Z$/, "Z");
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(value) || !Number.isFinite(Date.parse(value))) throw new Error("MULTICA_BUILD_TIME must be a UTC timestamp");
  return value;
}
