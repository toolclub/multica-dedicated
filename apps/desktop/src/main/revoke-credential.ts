// Revoke the Desktop-owned PAT as well as clearing its local profile. The
// server accepts either a JWT or PAT at this endpoint without exposing it.
export async function revokeDesktopCredential(
  apiUrl: string,
  token: string,
  request: typeof fetch = fetch,
): Promise<void> {
  const response = await request(`${apiUrl.replace(/\/+$/, "")}/auth/logout`, {
    method: "POST",
    redirect: "error",
    headers: { Authorization: `Bearer ${token}` },
    signal: AbortSignal.timeout(5_000),
  });
  if (!response.ok) throw new Error(`Desktop credential revocation failed (${response.status})`);
}
