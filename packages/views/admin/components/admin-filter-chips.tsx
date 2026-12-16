"use client";

import { Button } from "@multica/ui/components/ui/button";

/**
 * Small single-select chip row used as a table filter (role, status, ...).
 * Kept as buttons rather than a Select so a filter is one click and its
 * current value is always visible — same pattern as the usage range selector.
 */
export function FilterChips<T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: Array<{ value: T; label: string }>;
  onChange: (value: T) => void;
}) {
  return (
    <div className="flex items-center gap-1">
      <span className="mr-0.5 text-caption text-muted-foreground">{label}</span>
      {options.map((option) => (
        <Button
          key={option.value}
          size="sm"
          variant={option.value === value ? "secondary" : "ghost"}
          className="h-7 px-2 text-caption"
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </Button>
      ))}
    </div>
  );
}
