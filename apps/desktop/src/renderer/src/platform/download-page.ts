// The deployment's download page lists every installer for the current
// release. It is served by the same entry point the app talks to, so the
// link follows the configured server instead of a baked-in host: switching
// the server address in settings also switches where this button sends the
// user. Returns null only when the runtime config itself failed, in which
// case callers hide the affordance rather than guess an origin.
export function deploymentDownloadPageUrl(
  runtimeConfig: typeof window.desktopAPI.runtimeConfig | undefined,
): string | null {
  if (!runtimeConfig?.ok) return null;
  return `${runtimeConfig.config.appUrl.replace(/\/+$/, "")}/download`;
}
