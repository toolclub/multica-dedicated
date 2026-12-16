import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Box, ChevronDown } from "@multica/ui/icons";
import { appSkillOptions } from "@multica/core/seeyon/agentapps";
import { useT } from "../../i18n";
import { AppLoading } from "./app-status";

export function SkillRow({ wsId, appId, name, description }: { wsId: string; appId: string; name: string; description: string }) {
  const { t } = useT("agents");
  const [open, setOpen] = useState(false);
  const skill = useQuery({ ...appSkillOptions(wsId, appId, name), enabled: open });
  return <details onToggle={(event) => setOpen(event.currentTarget.open)} className="group rounded-lg">
    <summary className="flex cursor-pointer list-none items-center gap-3 rounded-lg px-4 py-4 transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
      <Box aria-hidden="true" className="size-5 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1"><span className="block break-words text-body font-medium">{name}</span>{description && <span className="mt-0.5 line-clamp-2 block text-caption text-muted-foreground">{description}</span>}</span><ChevronDown aria-hidden="true" className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
    </summary>
    <div className="px-4 pb-5 sm:pl-12">{skill.isPending ? <AppLoading /> : skill.isError ? <p role="alert" className="text-caption text-destructive">{t(($) => $.agent_apps.skill_unavailable)}</p> : <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-surface-hover p-4 font-sans text-caption">{skill.data.content}</pre>}</div>
  </details>;
}
