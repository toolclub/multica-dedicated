"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import { AdminStatsPage } from "@multica/views/admin";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";

/**
 * `/admin/stats` — the super-admin statistics report.
 *
 * Same super-admin gate as `/admin`: this is UX only, the backend enforces it
 * on every `/api/admin/*` read. Web-only, like the console itself.
 */
export default function AdminStatsRoutePage() {
  const router = useRouter();
  const user = useAuthStore((s) => s.user);
  const isLoading = useAuthStore((s) => s.isLoading);
  const isSuperAdmin = user?.is_super_admin === true;

  useEffect(() => {
    if (isLoading) return;
    if (!user) {
      router.replace(
        `${paths.login()}?next=${encodeURIComponent(paths.adminStats())}`,
      );
      return;
    }
    if (!isSuperAdmin) {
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

  return <AdminStatsPage />;
}
