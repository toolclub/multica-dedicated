"use client";

import type { ReactNode } from "react";
import { useParams } from "next/navigation";
import { IssueDetailRoute } from "@multica/views/issues/components";
import { ErrorBoundary } from "@multica/ui/components/common/error-boundary";

// A UUID-to-identifier replace changes the [id] segment. Keep the detail
// above that segment so an open editor or dialog survives the same-issue
// navigation. The list and deliverable viewer own their separate pages.
export default function IssuesLayout({ children }: { children: ReactNode }) {
  const { id, name } = useParams();
  return (
    <>
      {typeof id === "string" && !name && (
        <ErrorBoundary resetKeys={[id]}>
          <IssueDetailRoute routeId={id} />
        </ErrorBoundary>
      )}
      {children}
    </>
  );
}
