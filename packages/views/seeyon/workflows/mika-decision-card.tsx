"use client";

import { useState } from "react";
import { ArrowUpRight, LoaderCircle } from "@multica/ui/icons";
import type { ChatQuickAction } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function MikaDecisionCard({ actions, disabled, onSelect }: {
  actions: ChatQuickAction[];
  disabled: boolean;
  onSelect: (action: ChatQuickAction) => void | Promise<unknown>;
}) {
  const { t } = useT("chat");
  const [sending, setSending] = useState<string>();
  const labels = actions.map(action => action.label.trim());
  if (labels.length < 2 || labels.length > 3 || labels.some(label => !label) ||
      new Set(labels).size !== labels.length || !actions.every(action => action.decision === true)) {
    return null;
  }

  async function reply(label: string) {
    if (sending || disabled) return;
    setSending(label);
    try {
      // Unlike a suggestion, this is a member's decision. Only ever send
      // what the member can read on the button, including on touch screens.
      const result = await onSelect({ label, prompt: label, decision: true });
      if (result === false) setSending(undefined);
    } catch {
      // The existing chat sender reports failures. Keep all choices available.
      setSending(undefined);
    }
  }

  return (
    <section data-testid="mika-decision-card"
      aria-label={t($ => $.message_list.decision_heading)}
      className="mt-3 max-w-xl space-y-2 rounded-xl border border-surface-border bg-surface p-3">
      <p className="text-caption text-muted-foreground">{t($ => $.message_list.decision_hint)}</p>
      <div className="grid min-w-0 gap-1.5">
        {labels.map(label => (
          <Button key={label} type="button" size="sm" variant="outline"
            className="h-auto min-h-9 min-w-0 justify-between gap-2 whitespace-pre-wrap px-3 py-2 text-start"
            disabled={disabled || !!sending} aria-busy={sending === label}
            onClick={() => void reply(label)}>
            <span className="min-w-0 [overflow-wrap:anywhere]">{label}</span>
            {sending === label
              ? <LoaderCircle aria-hidden className="animate-spin motion-reduce:animate-none text-brand"/>
              : <ArrowUpRight aria-hidden className="text-brand"/>}
          </Button>
        ))}
      </div>
    </section>
  );
}
