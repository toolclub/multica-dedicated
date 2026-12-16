import { createServer } from "node:http";
import type { BrowserWindow } from "electron";
import { openExternalSafely } from "../../external-url";

const loopbackHosts = ["127.0.0.1", "localhost", "[::1]"];
import { appAuthorizationPolicies } from "@multica/core/seeyon/agentapps/catalog";

export function authorizeApp(owner: BrowserWindow, appId: unknown, value: unknown, locale: unknown = "en"): Promise<string | { nativeCallback: true } | null> {
  const policy = typeof appId === "string" ? appAuthorizationPolicies[appId] : undefined;
  if (!policy) return Promise.resolve(null);
  if (typeof value !== "string" || value.length > 8192) return Promise.resolve(null);
  const authorization = URL.parse(value);
  if (authorization?.origin !== `https://${policy.host}` || authorization.pathname !== policy.path ||
      authorization.username || authorization.password || authorization.hash) return Promise.resolve(null);

  const redirect = URL.parse(authorization.searchParams.get("redirect_uri") ?? "");
  const state = authorization.searchParams.get("state");
  if (!redirect || redirect.protocol !== "http:" || !loopbackHosts.includes(redirect.hostname) || !redirect.port ||
      redirect.username || redirect.password || redirect.search || redirect.hash || !state ||
      state.length < 16 || state.length > 512) return Promise.resolve(null);

  return new Promise((resolve) => {
    let finished = false;
    const server = createServer({ requestTimeout: 10_000, headersTimeout: 5_000 }, (request, response) => {
      const callback = URL.parse(request.url ?? "", redirect.origin);
      const query = callback?.searchParams;
      const issuer = query?.get("iss");
      if (finished || request.method !== "GET" || request.headers.host !== redirect.host ||
          callback?.origin !== redirect.origin || callback.pathname !== redirect.pathname ||
          query?.getAll("state").length !== 1 || query.get("state") !== state ||
          !(query.get("code") || query.get("error")) || (issuer && issuer !== policy.issuer)) {
        response.writeHead(404).end();
        return;
      }

      response.writeHead(200, {
        "Cache-Control": "no-store",
        "Content-Type": "text/html; charset=utf-8",
        "Referrer-Policy": "no-referrer",
        "X-Frame-Options": "DENY",
      }).end(`<!doctype html><meta charset="utf-8"><title>Multica</title>
        <script>history.replaceState(null, "", location.pathname)</script>
        <p>${callbackMessage(locale)}</p>`);
      finish(callback.href);
      if (!owner.isDestroyed()) {
        if (owner.isMinimized()) owner.restore();
        owner.show();
        owner.focus();
      }
    });

    const timer = setTimeout(() => finish(null), 5 * 60_000);
    function finish(callback: string | { nativeCallback: true } | null) {
      if (finished) return;
      finished = true;
      clearTimeout(timer);
      owner.removeListener("closed", onClose);
      server.close();
      resolve(callback);
    }
    function onClose() { finish(null); }

    owner.once("closed", onClose);
    server.once("error", (error: NodeJS.ErrnoException) => {
      // A connector running directly on this machine can own the port already.
      if (error.code === "EADDRINUSE") {
        void Promise.resolve(openExternalSafely(authorization.href)).then(() => finish({ nativeCallback: true }), () => finish(null));
      } else {
        finish(null);
      }
    });
    server.listen(Number(redirect.port), redirect.hostname === "[::1]" ? "::1" : "127.0.0.1", () => {
      void Promise.resolve(openExternalSafely(authorization.href)).catch(() => finish(null));
    });
  });
}

function callbackMessage(locale: unknown): string {
 const language = typeof locale === "string" ? locale.split("-")[0] : "en";
 const messages: Record<string,string> = {
  zh: "已收到授权响应，请返回 Multica 查看连接结果。",
  en: "Authorization response received. Return to Multica to see the connection status.",
  fr: "Réponse reçue. Revenez dans Multica pour consulter l’état de la connexion.",
  ja: "認証応答を受信しました。Multica に戻って接続状態を確認してください。",
  ko: "인증 응답을 받았습니다. Multica로 돌아가 연결 상태를 확인하세요.",
 };
 return messages[language ?? "en"] ?? messages.en!;
}
