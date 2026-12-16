// Native images, previews, and downloads cannot set API bearer headers. Keep
// the current session in memory and attach it only to this server's resources.
export class ResourceAuthorization {
  private readonly origin: string;
  private token: string | null = null;

  constructor(apiUrl: string) {
    this.origin = new URL(apiUrl).origin;
  }

  clear(): void { this.token = null; }

  headers(url: string, existing: Record<string, string>): Record<string, string> {
    const target = new URL(url);
    if (target.origin !== this.origin) {
      // A redirected native request must not carry an injected credential to
      // another origin, even if the network stack preserved that header.
      const headers = { ...existing };
      if (this.token && headers.Authorization === this.token) delete headers.Authorization;
      if (this.token && headers.authorization === this.token) delete headers.authorization;
      return headers;
    }
    if (target.pathname === "/auth/logout" || target.pathname === "/auth/ldap") {
      this.clear();
      return existing;
    }
    const authorization = existing.Authorization ?? existing.authorization;
    // Learn only from authenticated API calls, not resource URLs or redirects.
    if (target.pathname.startsWith("/api/") && !isProtectedResource(target.pathname) && authorization?.startsWith("Bearer ")) {
      this.token = authorization;
    }
    if (authorization || !this.token || !isProtectedResource(target.pathname)) return existing;
    return { ...existing, Authorization: this.token };
  }
}

function isProtectedResource(path: string): boolean {
  return path.startsWith("/uploads/") || path.startsWith("/api/attachments/") || path.startsWith("/api/avatars/");
}
