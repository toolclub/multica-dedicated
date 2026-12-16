type AuthorizationResult = string | { nativeCallback: true } | null;
interface DesktopAuthorization {
 authorizeApp?: (appId: string, url: string, locale: string) => Promise<AuthorizationResult>;
 authorizeFigma?: (url: string) => Promise<AuthorizationResult>;
}

// Older installed desktops only expose the first application's callback API.
export function desktopAuthorization(appId: string) {
 const api = (window as unknown as { desktopAPI?: DesktopAuthorization }).desktopAPI;
 if (api?.authorizeApp) return (url: string, locale: string) => api.authorizeApp!(appId, url, locale);
 if (appId === "figma" && api?.authorizeFigma) return (url: string, _locale: string) => api.authorizeFigma!(url);
 return undefined;
}
