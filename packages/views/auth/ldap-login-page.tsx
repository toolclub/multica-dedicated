"use client";

import { useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { workspaceKeys } from "@multica/core/workspace/queries";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
  CardFooter,
} from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import type { LoginPageProps } from "./login-page";
import { redirectToCliCallback } from "./cli-callback";

// Password state is transient and cleared on both success and failure.
export function LDAPLoginPage({
  logo,
  onSuccess,
  onTokenObtained,
  cliCallback,
  extra,
  disabled = false,
  requireLDAPServer = false,
  className = "flex min-h-svh items-center justify-center",
}: LoginPageProps & { disabled?: boolean; requireLDAPServer?: boolean; className?: string }) {
  const { t } = useT("auth");
  const qc = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (loading || disabled) return;
    setLoading(true);
    setError("");
    try {
      // Desktop must not submit a password to an unconfigured/native server.
      if (requireLDAPServer && (await api.getConfig()).auth_provider !== "ldap") {
        throw new Error("LDAP sign-in is not enabled on this server");
      }
      await useAuthStore.getState().loginWithLDAP(username.trim(), password);
      setPassword("");
      if (cliCallback) {
        const { token } = await api.issueCliToken();
        onTokenObtained?.();
        redirectToCliCallback(cliCallback.url, token, cliCallback.state);
        return;
      }
      const workspaces = await api.listWorkspaces();
      qc.setQueryData(workspaceKeys.list(), workspaces);
      onTokenObtained?.();
      onSuccess();
    } catch {
      setError(t(($) => $.ldap.failed));
    } finally {
      setPassword("");
      setLoading(false);
    }
  }
  return (
    <div className={className}>
      <Card className="w-full max-w-sm">
        <CardHeader className="text-center">
          {logo && <div className="mx-auto mb-4">{logo}</div>}
          <CardTitle className="text-display-sm">
            {t(($) => $.ldap.title)}
          </CardTitle>
          <CardDescription>{t(($) => $.ldap.description)}</CardDescription>
        </CardHeader>
        <CardContent>
          <form id="ldap-login-form" onSubmit={submit} className="space-y-4">
            <div className="space-y-2">
              <Label htmlFor="ldap-username">{t(($) => $.ldap.username)}</Label>
              <Input
                id="ldap-username"
                name="username"
                autoComplete="username"
                autoFocus
                required
                maxLength={256}
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                disabled={loading || disabled}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="ldap-password">{t(($) => $.ldap.password)}</Label>
              <Input
                id="ldap-password"
                name="password"
                type="password"
                autoComplete="current-password"
                required
                maxLength={4096}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                disabled={loading || disabled}
              />
            </div>
            {error && (
              <p role="alert" className="text-body text-destructive">
                {error}
              </p>
            )}
          </form>
        </CardContent>
        <CardFooter className="flex flex-col gap-3">
          <Button
            type="submit"
            form="ldap-login-form"
            className="w-full"
            size="lg"
            disabled={loading || disabled}
          >
            {t(($) => (loading ? $.ldap.signing_in : $.ldap.sign_in))}
          </Button>
          {extra}
        </CardFooter>
      </Card>
    </div>
  );
}
