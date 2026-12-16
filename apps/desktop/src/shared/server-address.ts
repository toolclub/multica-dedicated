import { parseRuntimeConfig, type RuntimeConfig } from "./runtime-config";

export interface ServerAddress {
  address: string;
  https: boolean;
}

export const DEFAULT_SERVER_ADDRESS: Readonly<ServerAddress> = Object.freeze({
  address: "https://multica.example.invalid",
  https: true,
});

// Accept an authority or an HTTP(S) origin. Explicit schemes take precedence
// over the switch; omitted ports use the selected protocol's default.
export function configFromServerAddress(value: unknown): RuntimeConfig {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_address");
  const { address, https } = value as Partial<ServerAddress>;
  if (typeof address !== "string" || typeof https !== "boolean") throw new Error("invalid_address");
  const input = address.trim();
  const scheme = /^(https?):\/\//i.exec(input);
  const useHttps = scheme ? scheme[1].toLowerCase() === "https" : https;
  const authority = scheme ? input.slice(scheme[0].length).replace(/\/$/, "") : input;
  if (!authority || /[\s/\\?#@%]/.test(authority)) throw new Error("invalid_address");
  // Brackets make the IPv6/port boundary unambiguous.
  if (!/^(?:\[[0-9a-fA-F:]+\]|[^:]+)(?::[0-9]+)?$/.test(authority)) throw new Error("invalid_address");
  let url: URL;
  try { url = new URL(`${useHttps ? "https" : "http"}://${authority}`); }
  catch { throw new Error("invalid_address"); }
  if (!url.hostname || url.port === "0") throw new Error("invalid_address");
  const host = url.hostname;
  if (!host.startsWith("[") && !host.split(".").every((label) =>
    label.length <= 63 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/i.test(label))) {
    throw new Error("invalid_address");
  }
  // LDAP deployments expose Web, API and WebSocket through one entry point.
  // Explicit appUrl avoids the generic parser's api.<domain> convention.
  return parseRuntimeConfig(JSON.stringify({
    schemaVersion: 1, apiUrl: url.origin, appUrl: url.origin,
  }));
}

export function serverAddressFromConfig(config: RuntimeConfig): ServerAddress {
  const url = new URL(config.apiUrl);
  const https = url.protocol === "https:";
  return { address: url.host, https };
}
