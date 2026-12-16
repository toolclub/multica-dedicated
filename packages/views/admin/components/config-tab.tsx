"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  adminConfigOptions,
  testAdminSkillHub,
  useUpdateAdminInstanceConfig,
  type AdminInstanceConfig,
  type AdminInstanceConfigUpdate,
  type AdminSkillHubTestResult,
} from "@multica/core/admin";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { AdminError, AdminLoading } from "./admin-states";

/**
 * Runtime-editable instance settings (Seeyon). Every field maps to a row in
 * instance_config on the server: a saved value overrides the deployment's
 * environment default and takes effect on the next request; "Reset to
 * defaults" deletes the overrides so the env values apply again.
 */
export function ConfigTab() {
  const { t } = useT("admin");
  const { data, isLoading, isError } = useQuery(adminConfigOptions());

  if (isLoading) return <AdminLoading />;
  if (isError) return <AdminError message={t(($) => $.error)} />;

  // Remount the form whenever the authoritative values change (initial load,
  // or a save that normalized input) so local edit state can never outlive the
  // server's view. Keying on the values is enough — the form owns no other
  // identity.
  return <ConfigForm key={JSON.stringify(data!.values)} config={data!} />;
}

function splitLines(value: string): string[] {
  return value
    .split(/[\n,]/)
    .map((entry) => entry.trim())
    .filter((entry) => entry.length > 0);
}

function linesOrEmpty(values: string[]): string {
  return values.join("\n");
}

function ConfigForm({ config }: { config: AdminInstanceConfig }) {
  const { t } = useT("admin");
  const mutation = useUpdateAdminInstanceConfig();

  const [allowSignup, setAllowSignup] = useState(config.values.allow_signup);
  const [creationDisabled, setCreationDisabled] = useState(
    config.values.workspace_creation_disabled,
  );
  const [emails, setEmails] = useState(linesOrEmpty(config.values.allowed_emails));
  const [domains, setDomains] = useState(
    linesOrEmpty(config.values.allowed_email_domains),
  );
  const [budget, setBudget] = useState(
    config.values.usage_monthly_budget_usd > 0
      ? String(config.values.usage_monthly_budget_usd)
      : "",
  );
  const [skillHubBaseUrl, setSkillHubBaseUrl] = useState(
    config.values.skillhub_base_url,
  );
  const [skillHubToken, setSkillHubToken] = useState("");
  const [clearSkillHubToken, setClearSkillHubToken] = useState(false);
  const [skillHubTest, setSkillHubTest] = useState<AdminSkillHubTestResult | null>(
    null,
  );
  const [skillHubTesting, setSkillHubTesting] = useState(false);

  const overridden = useMemo(
    () => new Set(config.overridden),
    [config.overridden],
  );

  const parsedBudget = Number.parseFloat(budget);
  const budgetNumber =
    Number.isFinite(parsedBudget) && parsedBudget > 0 ? parsedBudget : 0;

  const trimmedSkillHubBaseUrl = skillHubBaseUrl.trim();
  const trimmedSkillHubToken = skillHubToken.trim();

  const draft: AdminInstanceConfigUpdate = {
    allow_signup: allowSignup,
    workspace_creation_disabled: creationDisabled,
    allowed_emails: splitLines(emails),
    allowed_email_domains: splitLines(domains),
    usage_monthly_budget_usd: budgetNumber,
    // Null clears the override, so an emptied field falls back to the env
    // default. The token is only sent when the operator typed a new one.
    skillhub_base_url: trimmedSkillHubBaseUrl || null,
    ...(trimmedSkillHubToken ? { skillhub_token: trimmedSkillHubToken } : {}),
    ...(clearSkillHubToken ? { clear_skillhub_token: true } : {}),
  };

  const dirty =
    allowSignup !== config.values.allow_signup ||
    creationDisabled !== config.values.workspace_creation_disabled ||
    splitLines(emails).join("\n") !== config.values.allowed_emails.join("\n") ||
    splitLines(domains).join("\n") !==
      config.values.allowed_email_domains.join("\n") ||
    budgetNumber !== config.values.usage_monthly_budget_usd ||
    trimmedSkillHubBaseUrl !== config.values.skillhub_base_url ||
    trimmedSkillHubToken.length > 0 ||
    (clearSkillHubToken && config.values.skillhub_token_set);

  const handleSave = () => mutation.mutate(draft);

  const handleReset = () =>
    mutation.mutate({
      allow_signup: null,
      workspace_creation_disabled: null,
      allowed_emails: null,
      allowed_email_domains: null,
      usage_monthly_budget_usd: null,
      skillhub_base_url: null,
      clear_skillhub_token: true,
    });

  const handleSkillHubTest = async () => {
    setSkillHubTesting(true);
    setSkillHubTest(null);
    try {
      const result = await testAdminSkillHub({
        base_url: trimmedSkillHubBaseUrl || undefined,
        token: trimmedSkillHubToken || undefined,
      });
      setSkillHubTest(result);
    } catch (err) {
      setSkillHubTest({
        ok: false,
        error: err instanceof Error ? err.message : t(($) => $.config.save_error),
      });
    } finally {
      setSkillHubTesting(false);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <p className="text-body text-muted-foreground">
        {t(($) => $.config.intro)}
      </p>

      <div className="flex flex-col divide-y divide-border rounded-lg border border-border">
        <ToggleRow
          label={t(($) => $.config.allow_signup.label)}
          description={t(($) => $.config.allow_signup.description)}
          checked={allowSignup}
          onCheckedChange={setAllowSignup}
          overridden={overridden.has("allow_signup")}
          overriddenLabel={t(($) => $.config.overridden)}
          defaultLabel={t(($) => $.config.default_value, {
            value: config.env.allow_signup
              ? t(($) => $.config.on)
              : t(($) => $.config.off),
          })}
        />

        <ToggleRow
          label={t(($) => $.config.workspace_creation_disabled.label)}
          description={t(($) => $.config.workspace_creation_disabled.description)}
          checked={creationDisabled}
          onCheckedChange={setCreationDisabled}
          overridden={overridden.has("workspace_creation_disabled")}
          overriddenLabel={t(($) => $.config.overridden)}
          defaultLabel={t(($) => $.config.default_value, {
            value: config.env.workspace_creation_disabled
              ? t(($) => $.config.on)
              : t(($) => $.config.off),
          })}
        />

        <ListRow
          label={t(($) => $.config.allowed_emails.label)}
          description={t(($) => $.config.allowed_emails.description)}
          placeholder={t(($) => $.config.list_placeholder)}
          value={emails}
          onChange={setEmails}
          overridden={overridden.has("allowed_emails")}
          overriddenLabel={t(($) => $.config.overridden)}
          defaultLabel={t(($) => $.config.default_value, {
            value: config.env.allowed_emails.join(", ") || "—",
          })}
        />

        <ListRow
          label={t(($) => $.config.allowed_email_domains.label)}
          description={t(($) => $.config.allowed_email_domains.description)}
          placeholder={t(($) => $.config.list_placeholder)}
          value={domains}
          onChange={setDomains}
          overridden={overridden.has("allowed_email_domains")}
          overriddenLabel={t(($) => $.config.overridden)}
          defaultLabel={t(($) => $.config.default_value, {
            value: config.env.allowed_email_domains.join(", ") || "—",
          })}
        />

        <NumberRow
          label={t(($) => $.config.usage_monthly_budget_usd.label)}
          description={t(($) => $.config.usage_monthly_budget_usd.description)}
          placeholder="0"
          value={budget}
          onChange={setBudget}
          overridden={overridden.has("usage_monthly_budget_usd")}
          overriddenLabel={t(($) => $.config.overridden)}
          defaultLabel={t(($) => $.config.default_value, {
            value: String(config.env.usage_monthly_budget_usd || 0),
          })}
        />

        <div className="flex flex-col gap-3 p-4">
          <SettingHeader
            label={t(($) => $.config.skillhub.label)}
            description={t(($) => $.config.skillhub.description)}
            overridden={
              overridden.has("skillhub_base_url") ||
              overridden.has("skillhub_token")
            }
            overriddenLabel={t(($) => $.config.overridden)}
            defaultLabel={t(($) => $.config.default_value, {
              value: config.env.skillhub_base_url || "—",
            })}
          />
          <div className="space-y-1.5">
            <Label htmlFor="skillhub-base-url" className="text-caption">
              {t(($) => $.config.skillhub.base_url_label)}
            </Label>
            <Input
              id="skillhub-base-url"
              value={skillHubBaseUrl}
              onChange={(event) => {
                setSkillHubBaseUrl(event.target.value);
                setSkillHubTest(null);
              }}
              placeholder="https://skillhub.example.com"
              className="font-mono text-caption"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="skillhub-token" className="text-caption">
              {t(($) => $.config.skillhub.token_label)}
            </Label>
            <Input
              id="skillhub-token"
              type="password"
              autoComplete="off"
              value={skillHubToken}
              onChange={(event) => {
                setSkillHubToken(event.target.value);
                setSkillHubTest(null);
              }}
              placeholder={
                config.values.skillhub_token_set
                  ? t(($) => $.config.skillhub.token_configured, {
                      hint: config.values.skillhub_token_hint || "****",
                    })
                  : t(($) => $.config.skillhub.token_placeholder)
              }
              className="font-mono text-caption"
            />
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void handleSkillHubTest()}
                disabled={skillHubTesting || trimmedSkillHubBaseUrl.length === 0}
              >
                {skillHubTesting
                  ? t(($) => $.config.skillhub.testing)
                  : t(($) => $.config.skillhub.test)}
              </Button>
              {config.values.skillhub_token_set && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setClearSkillHubToken((value) => !value);
                    setSkillHubTest(null);
                  }}
                >
                  {clearSkillHubToken
                    ? t(($) => $.config.skillhub.token_keep)
                    : t(($) => $.config.skillhub.token_clear)}
                </Button>
              )}
              {skillHubTest && (
                <span
                  role="status"
                  className={
                    skillHubTest.ok
                      ? "text-caption text-muted-foreground"
                      : "text-caption text-destructive"
                  }
                >
                  {skillHubTest.ok
                    ? skillHubTest.anonymous
                      ? t(($) => $.config.skillhub.test_ok_anonymous, {
                          total: skillHubTest.total ?? 0,
                        })
                      : t(($) => $.config.skillhub.test_ok_identity, {
                          identity: skillHubTest.identity || "—",
                        })
                    : t(($) => $.config.skillhub.test_failed, {
                        error: skillHubTest.error || "—",
                      })}
                </span>
              )}
            </div>
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between gap-3">
        <div className="min-w-0 text-caption text-muted-foreground">
          {mutation.isError ? (
            <span className="text-destructive">
              {t(($) => $.config.save_error)}
            </span>
          ) : null}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            onClick={handleReset}
            disabled={mutation.isPending || config.overridden.length === 0}
          >
            {t(($) => $.config.reset)}
          </Button>
          <Button
            size="sm"
            onClick={handleSave}
            disabled={mutation.isPending || !dirty}
          >
            {mutation.isPending
              ? t(($) => $.config.saving)
              : t(($) => $.config.save)}
          </Button>
        </div>
      </div>
    </div>
  );
}

function SettingHeader({
  label,
  description,
  overridden,
  overriddenLabel,
  defaultLabel,
}: {
  label: string;
  description: string;
  overridden: boolean;
  overriddenLabel: string;
  defaultLabel: string;
}) {
  return (
    <div className="min-w-0">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-body font-medium">{label}</span>
        {overridden ? (
          <Badge variant="secondary">{overriddenLabel}</Badge>
        ) : null}
      </div>
      <p className="mt-0.5 text-caption text-muted-foreground">{description}</p>
      <p className="mt-0.5 text-caption text-muted-foreground">{defaultLabel}</p>
    </div>
  );
}

function ToggleRow({
  label,
  description,
  checked,
  onCheckedChange,
  overridden,
  overriddenLabel,
  defaultLabel,
}: {
  label: string;
  description: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  overridden: boolean;
  overriddenLabel: string;
  defaultLabel: string;
}) {
  return (
    <div className="flex items-start justify-between gap-4 p-4">
      <SettingHeader
        label={label}
        description={description}
        overridden={overridden}
        overriddenLabel={overriddenLabel}
        defaultLabel={defaultLabel}
      />
      <Switch checked={checked} onCheckedChange={onCheckedChange} />
    </div>
  );
}

function ListRow({
  label,
  description,
  placeholder,
  value,
  onChange,
  overridden,
  overriddenLabel,
  defaultLabel,
}: {
  label: string;
  description: string;
  placeholder: string;
  value: string;
  onChange: (value: string) => void;
  overridden: boolean;
  overriddenLabel: string;
  defaultLabel: string;
}) {
  return (
    <div className="flex flex-col gap-3 p-4">
      <SettingHeader
        label={label}
        description={description}
        overridden={overridden}
        overriddenLabel={overriddenLabel}
        defaultLabel={defaultLabel}
      />
      <div className="space-y-1.5">
        <Label className="sr-only">{label}</Label>
        <Textarea
          value={value}
          onChange={(event) => onChange(event.target.value)}
          placeholder={placeholder}
          rows={3}
          className="font-mono text-caption"
        />
      </div>
    </div>
  );
}

function NumberRow({
  label,
  description,
  placeholder,
  value,
  onChange,
  overridden,
  overriddenLabel,
  defaultLabel,
}: {
  label: string;
  description: string;
  placeholder: string;
  value: string;
  onChange: (value: string) => void;
  overridden: boolean;
  overriddenLabel: string;
  defaultLabel: string;
}) {
  return (
    <div className="flex items-start justify-between gap-4 p-4">
      <SettingHeader
        label={label}
        description={description}
        overridden={overridden}
        overriddenLabel={overriddenLabel}
        defaultLabel={defaultLabel}
      />
      <div className="w-40 shrink-0 space-y-1.5">
        <Label className="sr-only">{label}</Label>
        <Input
          type="number"
          min="0"
          step="100"
          inputMode="decimal"
          value={value}
          onChange={(event) => onChange(event.target.value)}
          placeholder={placeholder}
        />
      </div>
    </div>
  );
}
