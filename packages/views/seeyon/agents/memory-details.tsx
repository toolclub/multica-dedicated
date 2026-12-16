"use client";

import { useState, type ReactNode } from "react";

export function MemoryDetails({
  initiallyOpen = false,
  className,
  summary,
  children,
}: {
  initiallyOpen?: boolean;
  className: string;
  summary: ReactNode;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(initiallyOpen);
  return (
    <details
      className={className}
      open={open}
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      {summary}
      {open && children}
    </details>
  );
}
