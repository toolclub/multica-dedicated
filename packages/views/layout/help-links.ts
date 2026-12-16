import { useConfigStore } from "@multica/core/config";

export const DOCS_URL = "https://multica.ai/docs";
export const CHANGELOG_URL = "https://multica.ai/changelog";
export const PRICING_URL = "https://multica.ai/pricing";

// seeyon: only the managed installers include the LDAP execution lease.
export function useDesktopDownloadUrl() {
  const provider = useConfigStore((state) => state.authProvider);
  return provider === "ldap" ? "/download" : "https://multica.ai/download";
}
