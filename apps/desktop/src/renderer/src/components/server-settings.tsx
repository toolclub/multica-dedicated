import { useState, type FormEvent } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { useT } from "@multica/views/i18n";
import { SettingsTab } from "@multica/views/settings";
import { configFromServerAddress, DEFAULT_SERVER_ADDRESS, serverAddressFromConfig } from "../../../shared/server-address";

function ServerSettingsForm({ onCancel, onBusyChange }: { onCancel?: () => void; onBusyChange?: (busy: boolean) => void }) {
  const { t } = useT("settings");
  const runtime = window.desktopAPI.runtimeConfig;
  const [settings, setSettings] = useState(() => runtime.ok
    ? serverAddressFromConfig(runtime.config) : { ...DEFAULT_SERVER_ADDRESS });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<"invalid" | "failed" | null>(null);
  const editable = window.desktopAPI.canConfigureServer;
  async function save(event: FormEvent) {
    event.preventDefault();
    if (saving || !editable) return;
    try { configFromServerAddress(settings); }
    catch { setError("invalid"); return; }
    setError(null);
    setSaving(true);
    onBusyChange?.(true);
    try {
      await window.desktopAPI.switchServer(settings, localStorage.getItem("multica_token"));
    } catch {
      setError("failed");
      setSaving(false);
      onBusyChange?.(false);
    }
  }
  return (
    <form onSubmit={save} className="space-y-4">
      <div className="space-y-2">
        <Label htmlFor="server-address">{t(($) => $.desktop.server.address)}</Label>
        <Input id="server-address" autoComplete="off" spellCheck={false}
          placeholder={DEFAULT_SERVER_ADDRESS.address} aria-describedby="server-address-hint"
          value={settings.address} disabled={!editable || saving}
          onChange={(event) => {
            const address = event.target.value;
            const scheme = /^(https?):\/\//i.exec(address.trim());
            setSettings({ address, https: scheme ? scheme[1].toLowerCase() === "https" : settings.https });
          }} />
        <p id="server-address-hint" className="text-caption text-muted-foreground">{t(($) => $.desktop.server.hint)}</p>
      </div>
      <div className="flex items-center gap-3">
        <Switch id="server-https" checked={settings.https} disabled={!editable || saving}
          onCheckedChange={(https) => setSettings({
            address: settings.address.replace(/^(\s*)https?:\/\//i, `$1${https ? "https" : "http"}://`),
            https,
          })} />
        <Label htmlFor="server-https">{t(($) => $.desktop.server.https)}</Label>
      </div>
      {!editable && <p className="text-body text-muted-foreground">{t(($) => $.desktop.server.dev)}</p>}
      {error && <p role="alert" className="text-body text-destructive">
        {error === "invalid" ? t(($) => $.desktop.server.invalid) : t(($) => $.desktop.server.failed)}
      </p>}
      <div className="flex justify-end gap-2">
        {onCancel && <Button type="button" variant="outline" disabled={saving} onClick={onCancel}>{t(($) => $.desktop.server.cancel)}</Button>}
        <Button type="submit" disabled={!editable || saving}>
          {saving ? t(($) => $.desktop.server.saving) : t(($) => $.desktop.server.save)}
        </Button>
      </div>
    </form>
  );
}

export function ServerSettingsButton() {
  const { t } = useT("settings");
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  // Issue windows share the session but cannot change the application's server.
  if (window.desktopAPI.windowContext?.kind === "issue") return null;
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!saving) setOpen(next); }}>
      <Button variant="ghost" onClick={() => setOpen(true)}>{t(($) => $.desktop.server.title)}</Button>
      <DialogContent className="sm:max-w-md" showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>{t(($) => $.desktop.server.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.desktop.server.description)}</DialogDescription>
        </DialogHeader>
        <ServerSettingsForm onCancel={() => setOpen(false)} onBusyChange={setSaving} />
      </DialogContent>
    </Dialog>
  );
}

export function ServerSettingsTab() {
  const { t } = useT("settings");
  return <SettingsTab title={t(($) => $.desktop.server.title)} description={t(($) => $.desktop.server.description)}>
    <div className="max-w-md"><ServerSettingsForm /></div>
  </SettingsTab>;
}
