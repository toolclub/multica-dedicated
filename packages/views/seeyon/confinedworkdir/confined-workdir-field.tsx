"use client";

import { useEffect, useState } from "react";
import { isImeComposing } from "@multica/core/utils";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export function ConfinedWorkdirField({
  value,
  canEdit,
  onSave,
}: {
  value: string;
  canEdit: boolean;
  onSave: (next: string) => Promise<void>;
}) {
  const { t } = useT("agents");
  const [draft, setDraft] = useState(value);

  useEffect(() => setDraft(value), [value]);

  const commit = () => {
    const next = draft.trim();
    if (next === value) return;
    void onSave(next);
  };

  return (
    <Input
      value={draft}
      disabled={!canEdit}
      placeholder={t(($) => $.inspector.prop_confined_workdir_placeholder)}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={commit}
      onKeyDown={(event) => {
        if (event.key === "Enter" && !isImeComposing(event)) {
          event.currentTarget.blur();
        }
      }}
    />
  );
}
