"use client";

import { TriangleAlert } from "@multica/ui/icons";
import { Spinner } from "@multica/ui/components/ui/spinner";

/** Shared loading / error / empty blocks so every console tab reads alike. */

export function AdminLoading() {
  return (
    <div className="flex items-center justify-center py-16">
      <Spinner className="size-5 text-muted-foreground" />
    </div>
  );
}

export function AdminError({ message }: { message: string }) {
  return (
    <div className="flex flex-col items-center gap-3 py-16 text-center">
      <TriangleAlert className="size-5 text-destructive" />
      <p className="text-body text-muted-foreground">{message}</p>
    </div>
  );
}

export function AdminEmpty({ message }: { message: string }) {
  return (
    <div className="flex items-center justify-center py-16">
      <p className="text-body text-muted-foreground">{message}</p>
    </div>
  );
}
