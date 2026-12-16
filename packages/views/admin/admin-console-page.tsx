"use client";

import { useState } from "react";
import {
  ArrowLeft,
  Activity,
  BarChart3,
  Bot,
  LayoutGrid,
  Server,
  Settings2,
  ShieldCheck,
  Users,
} from "@multica/ui/icons";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@multica/ui/components/ui/tabs";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { WorkspacesTab } from "./components/workspaces-tab";
import { AgentsTab } from "./components/agents-tab";
import { UsersTab } from "./components/users-tab";
import { RuntimesTab } from "./components/runtimes-tab";
import { HealthTab } from "./components/health-tab";
import { ConfigTab } from "./components/config-tab";
import { UsageTab } from "./components/usage-tab";

const TAB_KEYS = [
  "workspaces",
  "agents",
  "users",
  "runtimes",
  "usage",
  "health",
  "config",
] as const;
type TabKey = (typeof TAB_KEYS)[number];

const TAB_ICONS = {
  workspaces: LayoutGrid,
  agents: Bot,
  users: Users,
  runtimes: Server,
  usage: BarChart3,
  health: Activity,
  config: Settings2,
} as const;

/**
 * Super-admin console shell.
 *
 * This is a global (pre-workspace) route: it renders outside the dashboard
 * chrome, has no workspace in the URL, and every tab it hosts is cross-workspace.
 * The page assumes the caller already passed an `is_super_admin` guard at the
 * route level; the backend enforces the same rule, so a forged mount still gets
 * 403s rather than data.
 *
 * Add-on module: lives entirely under packages/views/admin + packages/core/admin
 * so it stays decoupled from the product surfaces it observes.
 */
export function AdminConsolePage() {
  const { t } = useT("admin");
  const currentWorkspace = useCurrentWorkspace();
  const [tab, setTab] = useState<TabKey>("workspaces");

  const backHref = currentWorkspace
    ? paths.workspace(currentWorkspace.slug).issues()
    : paths.root();

  return (
    // h-svh (not min-h-svh): the web root layout pins <body> to
    // `h-full overflow-hidden`, so the page must own a bounded height or the
    // content below the fold is clipped with no scrollbar. The header is a
    // fixed row and <main> is the single scroll container.
    <div className="relative flex h-svh flex-col bg-background">
      <header className="shrink-0 border-b border-border">
        <div className="mx-auto flex w-full max-w-[1600px] items-center justify-between gap-4 px-6 py-3">
          <div className="flex min-w-0 items-center gap-2.5">
            <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <ShieldCheck className="size-4" />
            </span>
            <h1 className="truncate text-title font-semibold">
              {t(($) => $.title)}
            </h1>
            <span className="hidden truncate text-caption text-muted-foreground sm:inline">
              {t(($) => $.subtitle)}
            </span>
          </div>
          <Button
            variant="outline"
            size="sm"
            nativeButton={false}
            render={<AppLink href={paths.adminStats()} />}
          >
            <BarChart3 />
            {t(($) => $.stats.enter)}
          </Button>
          <Button
            variant="outline"
            size="sm"
            nativeButton={false}
            render={<AppLink href={backHref} />}
          >
            <ArrowLeft />
            {t(($) => $.back)}
          </Button>
        </div>
      </header>

      <main className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-[1600px] px-6 py-5">
          <Tabs
            value={tab}
            onValueChange={(next) => setTab(next as TabKey)}
            className="flex flex-col gap-5"
          >
            <div className="h-11 border-b border-border">
              <TabsList
                variant="line"
                className="w-full justify-start gap-1 overflow-x-auto rounded-none p-0 group-data-horizontal/tabs:h-full"
              >
                {TAB_KEYS.map((key) => {
                  const Icon = TAB_ICONS[key];
                  return (
                    <TabsTrigger
                      key={key}
                      value={key}
                      className="h-full flex-none gap-2 rounded-none px-3.5 text-body group-data-horizontal/tabs:after:bottom-0"
                    >
                      <Icon />
                      {t(($) => $.tabs[key])}
                    </TabsTrigger>
                  );
                })}
              </TabsList>
            </div>

            <TabsContent value="workspaces">
              <WorkspacesTab />
            </TabsContent>
            <TabsContent value="agents">
              <AgentsTab />
            </TabsContent>
            <TabsContent value="users">
              <UsersTab />
            </TabsContent>
            <TabsContent value="runtimes">
              <RuntimesTab />
            </TabsContent>
            <TabsContent value="usage">
              <UsageTab />
            </TabsContent>
            <TabsContent value="health">
              <HealthTab />
            </TabsContent>
            <TabsContent value="config">
              <ConfigTab />
            </TabsContent>
          </Tabs>
        </div>
      </main>
    </div>
  );
}
