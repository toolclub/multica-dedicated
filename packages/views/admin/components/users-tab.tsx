"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  adminUserListOptions,
  useSetAdminUserSuperAdmin,
  type AdminUser,
} from "@multica/core/admin";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { AdminSearch } from "./admin-search";
import { FilterChips } from "./admin-filter-chips";
import { AdminError, AdminLoading } from "./admin-states";
import { AdminTable, type AdminColumn } from "./admin-table";
import { formatAdminDateTime } from "../format";

type RoleFilter = "all" | "super" | "member";
type OnboardFilter = "all" | "done" | "pending";

/**
 * Every account on the instance. Filters by role and onboarding state, and the
 * only write is granting/revoking the super-admin flag (confirmed, and refused
 * by the backend if it would remove the last super admin).
 */
export function UsersTab() {
  const { t } = useT("admin");
  const [query, setQuery] = useState("");
  const [role, setRole] = useState<RoleFilter>("all");
  const [onboarded, setOnboarded] = useState<OnboardFilter>("all");
  const { data, isLoading, isError } = useQuery(adminUserListOptions());

  const filtered = useMemo<AdminUser[]>(() => {
    const q = query.trim().toLowerCase();
    return (data ?? []).filter((user) => {
      if (role === "super" && !user.is_super_admin) return false;
      if (role === "member" && user.is_super_admin) return false;
      if (onboarded === "done" && !user.onboarded_at) return false;
      if (onboarded === "pending" && user.onboarded_at) return false;
      if (!q) return true;
      return (
        user.name.toLowerCase().includes(q) ||
        user.email.toLowerCase().includes(q)
      );
    });
  }, [data, query, role, onboarded]);

  const columns = useMemo<Array<AdminColumn<AdminUser>>>(
    () => [
      {
        id: "name",
        header: t(($) => $.users.name),
        sortValue: (user) => user.name || user.email,
        cell: (user) => (
          <div className="flex items-center gap-2.5">
            <ActorAvatar
              name={user.name}
              initials={(user.name || "U").charAt(0).toUpperCase()}
              avatarUrl={resolvePublicFileUrl(user.avatar_url)}
              size="sm"
            />
            <div className="min-w-0">
              <div className="truncate font-medium">{user.name}</div>
              <div className="truncate text-caption text-muted-foreground">
                {user.email}
              </div>
            </div>
          </div>
        ),
      },
      {
        id: "role",
        header: t(($) => $.users.role),
        sortValue: (user) => (user.is_super_admin ? 0 : 1),
        cell: (user) =>
          user.is_super_admin ? (
            <Badge variant="secondary">{t(($) => $.users.super_admin)}</Badge>
          ) : (
            <span className="text-muted-foreground">
              {t(($) => $.users.member)}
            </span>
          ),
      },
      {
        id: "onboarded",
        header: t(($) => $.users.onboarded),
        sortValue: (user) => user.onboarded_at ?? "",
        cell: (user) =>
          user.onboarded_at ? (
            <span className="text-muted-foreground">
              {formatAdminDateTime(user.onboarded_at)}
            </span>
          ) : (
            <Badge variant="outline">{t(($) => $.users.not_onboarded)}</Badge>
          ),
      },
      {
        id: "created",
        header: t(($) => $.users.created),
        sortValue: (user) => user.created_at,
        cellClassName: "text-muted-foreground",
        cell: (user) => formatAdminDateTime(user.created_at),
      },
    ],
    [t],
  );

  if (isLoading) return <AdminLoading />;
  if (isError) return <AdminError message={t(($) => $.error)} />;

  return (
    <AdminTable
      rows={filtered}
      columns={columns}
      getRowId={(user) => user.id}
      emptyMessage={t(($) => $.empty)}
      toolbar={
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <AdminSearch
            value={query}
            onChange={setQuery}
            placeholder={t(($) => $.users.search_placeholder)}
          />
          <FilterChips
            label={t(($) => $.users.filter_role)}
            value={role}
            onChange={setRole}
            options={[
              { value: "all", label: t(($) => $.filters.all) },
              { value: "super", label: t(($) => $.users.super_admin) },
              { value: "member", label: t(($) => $.users.member) },
            ]}
          />
          <FilterChips
            label={t(($) => $.users.filter_onboarded)}
            value={onboarded}
            onChange={setOnboarded}
            options={[
              { value: "all", label: t(($) => $.filters.all) },
              { value: "done", label: t(($) => $.users.onboarded) },
              { value: "pending", label: t(($) => $.users.not_onboarded) },
            ]}
          />
        </div>
      }
      renderRowAction={(user) => <SuperAdminToggle user={user} />}
    />
  );
}

function SuperAdminToggle({ user }: { user: AdminUser }) {
  const { t } = useT("admin");
  const mutation = useSetAdminUserSuperAdmin();
  const [open, setOpen] = useState(false);
  const next = !user.is_super_admin;
  const displayName = user.name || user.email;

  return (
    <>
      <Button
        size="sm"
        variant={user.is_super_admin ? "outline" : "secondary"}
        onClick={() => setOpen(true)}
      >
        {next ? t(($) => $.users.promote) : t(($) => $.users.demote)}
      </Button>
      <AlertDialog open={open} onOpenChange={setOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {next
                ? t(($) => $.users.promote_title, { name: displayName })
                : t(($) => $.users.demote_title, { name: displayName })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {next
                ? t(($) => $.users.promote_description)
                : t(($) => $.users.demote_description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.users.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() =>
                mutation.mutate(
                  { userId: user.id, isSuperAdmin: next },
                  { onSuccess: () => setOpen(false) },
                )
              }
              disabled={mutation.isPending}
            >
              {t(($) => $.users.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
