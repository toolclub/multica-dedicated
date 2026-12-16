"use client";

import type { ComponentProps } from "react";
import { runtimeDisplayName } from "@multica/core/runtimes";
import { RuntimePicker } from "../../agents/components/runtime-picker";
import {
  buildRuntimeMachines,
  runtimeRowLabel,
} from "../../runtimes/components/runtime-machines";
import { useT } from "../../i18n";

/** Plaza installation names the destination; selection behavior stays native. */
export function PlazaRuntimePicker({
  installation,
  ...props
}: ComponentProps<typeof RuntimePicker> & { installation: boolean }) {
  const { t } = useT("agents");
  if (!installation) return <RuntimePicker {...props} />;

  const selected = props.runtimes.find(
    (item) => item.id === props.selectedRuntimeId,
  );
  const machine = selected
    ? buildRuntimeMachines(props.runtimes, {
        now: Date.now(),
        currentUserId: props.currentUserId,
      }).find((item) =>
        item.runtimes.some((runtime) => runtime.id === selected.id),
      )
    : undefined;
  const owner = props.members.find(
    (item) => item.user_id === selected?.owner_id,
  )?.name;
  return (
    <RuntimePicker
      {...props}
      label={t(($) => $.plaza.install_location)}
      selectedDisplay={
        selected
          ? {
              title: machine?.title ?? runtimeDisplayName(selected),
              description: [
                machine
                  ? runtimeRowLabel(selected, machine.title)
                  : runtimeDisplayName(selected),
                owner,
              ].filter(Boolean).join(" · "),
            }
          : undefined
      }
    />
  );
}
