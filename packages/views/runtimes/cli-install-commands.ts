const OFFICIAL_INSTALL =
  "curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash";

export function quoteShell(value: string) {
  return `'${value.replace(/'/g, `'"'"'`)}'`;
}

function quotePowerShell(value: string) {
  return `'${value.replace(/'/g, "''")}'`;
}

export function cliInstallCommands(authProvider: string, daemonAppUrl: string) {
  if (!authProvider || authProvider === "unknown") return null;
  if (authProvider !== "ldap") return { unix: OFFICIAL_INSTALL, windows: null };
  try {
    const url = new URL(daemonAppUrl.trim());
    if (
      !["http:", "https:"].includes(url.protocol) ||
      url.username ||
      url.password
    )
      return null;
    const base = `${url.origin}/cli-downloads`;
    return {
      unix: `installer=$(mktemp) && curl -fsSL ${quoteShell(`${base}/install.sh`)} -o "$installer" && bash "$installer" --base-url ${quoteShell(base)}${url.protocol === "http:" ? " --allow-http" : ""}`,
      windows: `$installer = Join-Path $env:TEMP 'multica-install.ps1'; Invoke-WebRequest -Uri ${quotePowerShell(`${base}/install.ps1`)} -OutFile $installer -ErrorAction Stop; powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installer -BaseUrl ${quotePowerShell(base)}${url.protocol === "http:" ? " -AllowHttp" : ""}`,
    };
  } catch {
    return null;
  }
}

export function ldapSetupCommands(serverUrl: string, appUrl: string) {
  try {
    for (const raw of [serverUrl, appUrl]) {
      const url = new URL(raw.trim());
      if (
        !["http:", "https:"].includes(url.protocol) ||
        url.username ||
        url.password
      )
        return null;
    }
    const server = serverUrl.trim().replace(/\/+$/, "");
    const app = appUrl.trim().replace(/\/+$/, "");
    return {
      tokenCmd: `"$HOME/.local/bin/multica" config set server_url ${quoteShell(server)}
"$HOME/.local/bin/multica" config set app_url ${quoteShell(app)}
"$HOME/.local/bin/multica" login --token <YOUR_TOKEN>
"$HOME/.local/bin/multica" daemon start`,
      unix: `"$HOME/.local/bin/multica" setup self-host --server-url ${quoteShell(server)} --app-url ${quoteShell(app)}`,
      windows: `& "$env:LOCALAPPDATA/MulticaLDAP/bin/multica.exe" setup self-host --server-url ${quotePowerShell(server)} --app-url ${quotePowerShell(app)}`,
    };
  } catch {
    return null;
  }
}
