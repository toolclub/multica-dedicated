"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import { AdminConsolePage } from "@multica/views/admin";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";

/**
 * `/admin` — the super-admin console.
 *
 * Global (pre-workspace) route: it renders outside the dashboard chrome and is
 * gated on `user.is_super_admin`. The gate here is UX only — the backend
 * enforces the same rule on every `/api/admin/*` call, so a bypassed mount
 * still gets 403s instead of data.
 *
 * Web-only by design: the desktop shell has no pre-workspace page category
 * (pre-workspace flows are WindowOverlay state), so the desktop sidebar never
 * links here.
 */
export default function AdminRoutePage() {
  const router = useRouter();
  const user = useAuthStore((s) => s.user);
  const isLoading = useAuthStore((s) => s.isLoading);
  const isSuperAdmin = user?.is_super_admin === true;

  useEffect(() => {
    if (isLoading) return;
    if (!user) {
      router.replace(
        `${paths.login()}?next=${encodeURIComponent(paths.admin())}`,
      );
      return;
    }
    if (!isSuperAdmin) {
      // Non-admins have no business here; send them to their workspace (the
      // root path redirects a logged-in visitor to their last workspace).
      router.replace(paths.root());
    }
  }, [isLoading, user, isSuperAdmin, router]);

  if (isLoading || !user || !isSuperAdmin) {
    return (
      <div className="flex h-svh items-center justify-center">
        <MulticaIcon className="size-6 animate-pulse motion-reduce:animate-none" />
      </div>
    );
  }

  return <AdminConsolePage />;
}
