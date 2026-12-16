"use client";

import { Search } from "@multica/ui/icons";
import { Input } from "@multica/ui/components/ui/input";

/**
 * Filter box shared by the console tabs. Purely presentational: each tab owns
 * its own query state and filters locally, so no tab needs a round trip to
 * narrow the list it already has.
 */
export function AdminSearch({
  value,
  onChange,
  placeholder,
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
}) {
  return (
    <div className="relative w-full max-w-sm">
      <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
      <Input
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
        className="pl-8"
      />
    </div>
  );
}
