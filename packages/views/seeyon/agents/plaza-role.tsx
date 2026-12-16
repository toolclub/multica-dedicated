"use client";

import { useId, useRef, useState } from "react";
import { ChevronDown, Check, Plus } from "@multica/ui/icons";
import {
  customPlazaRolePrefix,
  normalizePlazaRole,
  plazaRoles,
  validCustomPlazaRole,
} from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import {
  Command,
  CommandInput,
  CommandItem,
  CommandList,
} from "@multica/ui/components/ui/command";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useT } from "../../i18n";

const badgeClass =
  "max-w-full rounded-full bg-muted px-2.5 py-1 text-caption font-normal text-muted-foreground";

function normalizedLabel(label: string) {
  return label.normalize("NFKC").trim().replace(/\s+/g, " ");
}

export function usePlazaRoleLabel() {
  const { t } = useT("agents");
  return (role: string) =>
    role.startsWith(customPlazaRolePrefix)
      ? role.slice(customPlazaRolePrefix.length)
      : t(($) => $.plaza.catalog[normalizePlazaRole(role)]);
}

export function PlazaRoleBadge({ role }: { role: string }) {
  const roleLabel = usePlazaRoleLabel();
  return (
    <span className={`${badgeClass} break-words`}>
      {roleLabel(role)}
    </span>
  );
}

export function PlazaRolePicker({
  value,
  roles,
  onChange,
  disabled,
  compact = false,
}: {
  value: string;
  roles: string[];
  onChange: (value: string) => void;
  disabled?: boolean;
  compact?: boolean;
}) {
  const { t } = useT("agents");
  const roleLabel = usePlazaRoleLabel();
  const id = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const selected = value.startsWith(customPlazaRolePrefix)
    ? value
    : normalizePlazaRole(value);
  const label = roleLabel(selected);
  const name = normalizedLabel(search);
  const query = name.toLowerCase();
  const options = [...new Set([...plazaRoles, ...roles, selected])].map((role) => {
    const text = roleLabel(role);
    return { role, text, key: normalizedLabel(text).toLowerCase() };
  });
  const matches = options.filter((option) => option.key.includes(query));
  const canCreate = query !== "" && !matches.some((option) => option.key === query);
  const invalid = canCreate && !validCustomPlazaRole(name);
  const searchLabel = t(($) => $.plaza.role_tags.search);
  const fieldLabel = t(($) => $.plaza.role_tags.label);

  function changeOpen(next: boolean) {
    setOpen(next);
    if (!next) setSearch("");
  }

  function choose(role: string) {
    onChange(role);
    changeOpen(false);
  }

  return (
    <div className={compact ? "min-w-0" : "flex min-w-0 flex-col gap-1.5"}>
      {!compact && (
        <label htmlFor={id} className="text-body font-medium">
          {fieldLabel}
        </label>
      )}
      <Popover open={open} onOpenChange={changeOpen}>
        <PopoverTrigger
          id={id}
          aria-label={`${compact ? t(($) => $.plaza.role_tags.edit) : fieldLabel}: ${label}`}
          disabled={disabled}
          render={
            <Button
              type="button"
              variant={compact ? "ghost" : "outline"}
              size={compact ? "sm" : "default"}
              className={compact ? badgeClass : "w-full min-w-0 justify-between font-normal"}
            />
          }
        >
          <span className="min-w-0 truncate">{label}</span>
          <ChevronDown className="size-4 shrink-0 opacity-60" aria-hidden="true" />
        </PopoverTrigger>
        <PopoverContent
          align="start"
          initialFocus={inputRef}
          aria-label={fieldLabel}
          className="w-72 max-w-(--available-width) p-0"
        >
          <Command shouldFilter={false}>
            <CommandInput
              ref={inputRef}
              aria-label={searchLabel}
              aria-invalid={invalid}
              aria-describedby={invalid ? `${id}-error` : undefined}
              autoComplete="off"
              placeholder={searchLabel}
              value={search}
              onValueChange={setSearch}
            />
            <CommandList>
              {matches.map((option) => (
                <CommandItem
                  key={option.role}
                  value={option.role}
                  onSelect={() => choose(option.role)}
                >
                  <span className="min-w-0 flex-1 break-words">{option.text}</span>
                  {option.role === selected && <Check aria-hidden="true" />}
                </CommandItem>
              ))}
              {canCreate && !invalid && (
                <CommandItem value="create-tag" onSelect={() => choose(customPlazaRolePrefix + name)}>
                  <Plus aria-hidden="true" />
                  <span className="min-w-0 break-words">
                    {t(($) => $.plaza.role_tags.create, { name })}
                  </span>
                </CommandItem>
              )}
            </CommandList>
            {invalid && (
              <p id={`${id}-error`} role="status" className="px-2 py-1.5 text-caption text-destructive">
                {t(($) => $.plaza.errors.invalid_role)}
              </p>
            )}
          </Command>
        </PopoverContent>
      </Popover>
    </div>
  );
}
