"use client";

// Personal variables (spec: personal-variable credentials). The list is
// write-only by default: it renders the name, hint, status and timestamps. The
// stored value is fetched only when the owner explicitly reveals it, and it
// lives in this component's memory until hidden — it is never persisted.
import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Eye, EyeOff, KeyRound, Loader2, Save, Trash2 } from "@multica/ui/icons";
import { api } from "@multica/core/api";
import type { VariableInfo } from "@multica/core/api/schemas";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useT, useTimeAgo } from "../../i18n";
import { SettingsSection, SettingsTab } from "./settings-layout";

export const variableKeys = {
  all: ["variables"] as const,
};

// Backend rule: [A-Z_][A-Z0-9_]* — the value is injected as an environment
// variable, and uppercase-only stays unambiguous on case-insensitive daemons.
const VARIABLE_NAME_RE = /^[A-Z_][A-Z0-9_]*$/;

function isExpired(variable: VariableInfo, now: number): boolean {
  if (!variable.expires_at) return false;
  const at = new Date(variable.expires_at).getTime();
  return Number.isFinite(at) && at < now;
}

function expiryDate(value: string | null | undefined): string | null {
  if (!value) return null;
  const at = new Date(value);
  return Number.isNaN(at.getTime()) ? null : at.toISOString().slice(0, 10);
}

export function MyVariablesTab() {
  const { t } = useT("settings");
  const timeAgo = useTimeAgo();
  const queryClient = useQueryClient();
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [expiresAt, setExpiresAt] = useState("");
  const [pendingRevoke, setPendingRevoke] = useState<VariableInfo | null>(null);

  // Revealed values live only in this component's memory: the eye fetches the
  // plaintext once and drops it again on hide or unmount. Nothing persists it.
  const [revealed, setRevealed] = useState<Record<string, string>>({});
  const [revealing, setRevealing] = useState<string | null>(null);

  const toggleReveal = async (name: string) => {
    if (revealed[name] !== undefined) {
      setRevealed((prev) => {
        const next = { ...prev };
        delete next[name];
        return next;
      });
      return;
    }
    setRevealing(name);
    try {
      const { value } = await api.revealVariable(name);
      setRevealed((prev) => ({ ...prev, [name]: value }));
    } catch {
      toast.error(t(($) => $.variables.reveal_failed));
    } finally {
      setRevealing(null);
    }
  };

  const variables = useQuery({
    queryKey: variableKeys.all,
    queryFn: () => api.listVariables(),
  });

  const save = useMutation({
    mutationFn: () =>
      api.setVariable({
        name: name.trim(),
        value,
        expires_at: expiresAt
          ? new Date(`${expiresAt}T00:00:00Z`).toISOString()
          : undefined,
      }),
    onSuccess: (info) => {
      toast.success(t(($) => $.variables.saved, { name: info.name }));
      setName("");
      setValue("");
      setExpiresAt("");
      void queryClient.invalidateQueries({ queryKey: variableKeys.all });
    },
    onError: (err: Error) => {
      toast.error(err.message || t(($) => $.variables.save_failed));
    },
  });

  const revoke = useMutation({
    mutationFn: (variableName: string) => api.revokeVariable(variableName),
    onSuccess: (_data, variableName) => {
      toast.success(t(($) => $.variables.revoked, { name: variableName }));
      void queryClient.invalidateQueries({ queryKey: variableKeys.all });
    },
    onError: (err: Error) => {
      toast.error(err.message || t(($) => $.variables.revoke_failed));
    },
  });

  useEffect(() => {
    if (variables.isError) {
      toast.error(t(($) => $.variables.load_failed));
    }
  }, [variables.isError, t]);

  const trimmedName = name.trim();
  const nameValid = VARIABLE_NAME_RE.test(trimmedName);
  const nameError = trimmedName.length > 0 && !nameValid;
  const busy = save.isPending || revoke.isPending;
  const now = Date.now();
  // The list endpoint returns the member's current variables only; an
  // elapsed one stays listed but is shown as expired so it can be refreshed.
  const items = variables.data ?? [];

  return (
    <SettingsTab
      title={t(($) => $.variables.title)}
      description={t(($) => $.variables.description)}
    >
      <SettingsSection title={t(($) => $.variables.form_title)}>
        <Card>
          <CardContent className="space-y-4 pt-6">
            <div className="grid gap-2">
              <Label htmlFor="variable-name">
                {t(($) => $.variables.name_label)}
              </Label>
              <Input
                id="variable-name"
                value={name}
                onChange={(e) => setName(e.target.value.toUpperCase())}
                placeholder={t(($) => $.variables.name_placeholder)}
                aria-invalid={nameError}
                autoComplete="off"
                className="font-mono"
              />
              <p className="text-caption text-muted-foreground">
                {nameError
                  ? t(($) => $.variables.name_invalid)
                  : t(($) => $.variables.name_hint)}
              </p>
            </div>
            <div className="grid gap-2">
              <Label htmlFor="variable-value">
                {t(($) => $.variables.value_label)}
              </Label>
              <Input
                id="variable-value"
                type="password"
                value={value}
                onChange={(e) => setValue(e.target.value)}
                placeholder={t(($) => $.variables.value_placeholder)}
                autoComplete="off"
              />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="variable-expires">
                {t(($) => $.variables.expires_label)}
              </Label>
              <Input
                id="variable-expires"
                type="date"
                value={expiresAt}
                onChange={(e) => setExpiresAt(e.target.value)}
                className="w-fit"
              />
            </div>
            <Button
              onClick={() => save.mutate()}
              disabled={busy || !nameValid || value.trim().length === 0}
            >
              {save.isPending ? (
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
              ) : (
                <Save className="size-4" aria-hidden="true" />
              )}
              {t(($) => $.variables.save_action)}
            </Button>
          </CardContent>
        </Card>
      </SettingsSection>

      <SettingsSection title={t(($) => $.variables.list_title)}>
        <Card>
          <CardContent className="pt-6">
            {variables.isLoading ? (
              <div className="flex items-center gap-2 text-muted-foreground">
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                {t(($) => $.issue_statuses.loading)}
              </div>
            ) : items.length === 0 ? (
              <p className="text-body text-muted-foreground">
                {t(($) => $.variables.empty)}
              </p>
            ) : (
              <ul className="space-y-2">
                {items.map((variable) => {
                  const expired = isExpired(variable, now);
                  return (
                    <li
                      key={variable.name}
                      className="flex items-center justify-between gap-4 rounded-md border px-4 py-3"
                    >
                      <div className="min-w-0">
                        <p className="truncate font-mono text-body font-medium">
                          {variable.name}
                        </p>
                        <p className="text-caption text-muted-foreground">
                          <KeyRound
                            className="mr-1 inline size-3"
                            aria-hidden="true"
                          />
                          {variable.hint}
                          {variable.expires_at
                            ? ` · ${t(($) => $.variables.expires, {
                                date: expiryDate(variable.expires_at) ?? variable.expires_at,
                              })}`
                            : ""}
                          {" · "}
                          {variable.last_used_at
                            ? t(($) => $.variables.last_used, {
                                when: timeAgo(variable.last_used_at),
                              })
                            : t(($) => $.variables.never_used)}
                        </p>
                        {revealed[variable.name] !== undefined ? (
                          <p className="mt-1 break-all font-mono text-caption text-foreground">
                            {revealed[variable.name]}
                          </p>
                        ) : null}
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        <span
                          className={
                            expired
                              ? "text-caption text-destructive"
                              : "text-caption text-muted-foreground"
                          }
                        >
                          {expired
                            ? t(($) => $.variables.status_expired)
                            : t(($) => $.variables.status_active)}
                        </span>
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={
                            revealed[variable.name] !== undefined
                              ? t(($) => $.variables.hide_value)
                              : t(($) => $.variables.show_value, { name: variable.name })
                          }
                          disabled={busy || revealing === variable.name}
                          onClick={() => toggleReveal(variable.name)}
                        >
                          {revealing === variable.name ? (
                            <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                          ) : revealed[variable.name] !== undefined ? (
                            <EyeOff className="size-4" aria-hidden="true" />
                          ) : (
                            <Eye className="size-4" aria-hidden="true" />
                          )}
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={t(($) => $.variables.revoke_action, {
                            name: variable.name,
                          })}
                          disabled={busy}
                          onClick={() => setPendingRevoke(variable)}
                        >
                          <Trash2 className="size-4" aria-hidden="true" />
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </CardContent>
        </Card>
      </SettingsSection>

      <AlertDialog
        open={pendingRevoke !== null}
        onOpenChange={(open) => {
          if (!open) setPendingRevoke(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.variables.revoke_dialog_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.variables.revoke_dialog_description, {
                name: pendingRevoke?.name ?? "",
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>
              {t(($) => $.variables.revoke_dialog_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                if (pendingRevoke) revoke.mutate(pendingRevoke.name);
                setPendingRevoke(null);
              }}
            >
              {t(($) => $.variables.revoke_dialog_confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
