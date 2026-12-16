import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { publicationMemoryOptions, type PublicationMemoryItem, type PublicationMemoryRefs } from "@multica/core/seeyon/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

type Props = {
  userId: string;
  wsId: string;
  agentId: string;
  selected?: PublicationMemoryRefs;
  republish: boolean;
  onChange: (value?: PublicationMemoryRefs) => void;
};

export function PublicationMemoryPicker({ userId, wsId, agentId, selected, republish, onChange }: Props) {
  const { t } = useT("agents");
  const [filter, setFilter] = useState("");
  const list = useQuery(publicationMemoryOptions(userId, wsId, agentId));
  const sourceEntries = (list.data?.items ?? []).filter(item => item.agent_id === agentId &&
    item.scope === "agent" && item.kind === "experience" && (item.status === "active" || item.status === "searchable"));
  const eligible = sourceEntries.filter(item => item.publishable);
  const blocked = sourceEntries.length - eligible.length;
  const chosen = new Map((selected ?? []).map(ref => [ref.id, ref]));
  const visible = eligible.filter(item => (item.category + " " + item.title).toLocaleLowerCase().includes(filter.trim().toLocaleLowerCase()));
  const groups = new Map<string, PublicationMemoryItem[]>();
  for (const item of visible) {
    const name = item.category || t(($) => $.plaza.publish_form.uncategorized);
    const group = groups.get(name);
    if (group) group.push(item);
    else groups.set(name, [item]);
  }

  function toggle(items: PublicationMemoryItem[], checked: boolean) {
    const next = new Map(chosen);
    for (const { id, checksum } of items) {
      if (checked) next.set(id, { id, checksum });
      else next.delete(id);
    }
    onChange([...next.values()]);
  }
  return <fieldset className="min-w-0 space-y-2 border-t pt-3">
    <legend className="text-body font-medium">{t(($) => $.plaza.publish_form.library)}</legend>
    {list.isPending ? <p role="status">{t(($) => $.plaza.loading)}</p> :
      list.isError ? <p role="alert">{t(($) => $.plaza.failed)} <Button variant="ghost" size="sm" onClick={() => void list.refetch()}>{t(($) => $.plaza.retry)}</Button></p> :
      <>
        {republish && <label className="flex items-center gap-2 text-body">
          <Checkbox checked={selected !== undefined} onCheckedChange={checked => onChange(checked ? [] : undefined)} />
          {t(($) => $.plaza.publish_form.replace_selection)}
        </label>}
        {(!republish || selected !== undefined) && <>
          {republish && <p className="text-caption text-muted-foreground">{t(($) => $.plaza.publish_form.replace_hint)}</p>}
          <p className="text-caption text-muted-foreground">{t(($) => $.plaza.publish_form.selection_count, { count: chosen.size, total: eligible.length })}</p>
          {blocked > 0 && <p className="text-caption text-muted-foreground">{t(($) => $.plaza.publish_form.blocked_count, { count: blocked })}</p>}
          {eligible.length > 0 && <>
            <Input aria-label={t(($) => $.plaza.memory_manager.search)} placeholder={t(($) => $.plaza.memory_manager.search)} value={filter} onChange={e => setFilter(e.target.value)} />
            <label className="flex items-center gap-2 text-body">
              <Checkbox disabled={!visible.length} checked={visible.length > 0 && visible.every(item => chosen.has(item.id))} onCheckedChange={checked => toggle(visible, checked)} />
              {t(($) => $.plaza.publish_form.select_matches, { count: visible.length })}
            </label>
            <div className="max-h-72 space-y-1 overflow-y-auto">
              {[...groups].map(([category, entries]) => <details className="rounded-sm border px-3 py-1" key={category}>
                <summary className="cursor-pointer text-body">{category} ({entries.filter(item => chosen.has(item.id)).length}/{entries.length})</summary>
                <label className="my-2 flex items-center gap-2 text-caption">
                  <Checkbox checked={entries.every(item => chosen.has(item.id))} onCheckedChange={checked => toggle(entries, checked)} />
                  {t(($) => $.plaza.publish_form.select_category, { category })}
                </label>
                {entries.map(item => <label className="my-2 flex items-start gap-2 break-words text-body" key={item.id}>
                  <Checkbox checked={chosen.has(item.id)} onCheckedChange={checked => toggle([item], checked)} />
                  {item.title}
                </label>)}
              </details>)}
            </div>
          </>}
        </>}
      </>}
  </fieldset>;
}
