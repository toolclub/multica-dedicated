// This repository ships a managed LDAP distribution. Replacing either the app
// or its execution protocol with a public release would break authentication.
// This policy is compiled into the app and cannot be changed through user IPC.
export const MANAGED_DISTRIBUTION = true;

// How a managed build receives updates.
//
// macOS requires a Developer ID signature for Squirrel.Mac to install a
// replacement, and this distribution is ad-hoc signed, so macOS users are
// updated by the administrator. Windows and Linux install the deployment's own
// feed instead, which never carries an upstream artifact: the feed URL is baked
// into the bundle at build time and points at this deployment's
// `/desktop-downloads/updates` directory.
export function updaterDistributedByAdmin(
  platform: NodeJS.Platform = process.platform,
): boolean {
  return platform === "darwin";
}

// The update feed this fork publishes to, kept beside the pinned server address
// for the same reason: the build targets one deployment and the URL is not
// user-configurable. Windows and Linux read electron-updater metadata from it;
// macOS reads mac-<arch>.json for in-place payload updates.
export const DEPLOYMENT_UPDATE_FEED =
  "https://multica.example.invalid/desktop-downloads/updates";

// P1 update-manifest signing. Provision the matching private key only in the
// release environment; the client embeds the public key. An empty key keeps
// existing unsigned releases compatible until the deployment enables signing.
export const DEPLOYMENT_UPDATE_SIGNING_KEY_ID = "multica-update-v1";
export const DEPLOYMENT_UPDATE_SIGNING_PUBLIC_KEY = `-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAGOzEOzjSPMCYIKIhLenrutTsCI5VoNyYRaB/+SX1It4=
-----END PUBLIC KEY-----`;
