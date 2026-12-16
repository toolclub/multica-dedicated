"use client";

import { Unplug } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { useT } from "../../i18n";

// 会话绑定的智能体已经不在可见列表里时显示（spec LC-7）：共享被撤销/被拒绝，
// 或智能体被删除。与 AgentAccessRevokedBanner 的区别是——那个还有目标（只是
// 不许调用），这个**没有目标**：会话历史只读，输入框禁用，且绝不回落到本区
// 其它智能体（否则下一次发送会发给错误的对象）。
export function SessionAgentUnavailableBanner({
  reason,
}: {
  /** missing：智能体已从列表消失（撤销/删除）；rejected：本区已拒绝该共享。 */
  reason: "missing_session_agent" | "rejected";
}) {
  const { t } = useT("chat");
  return (
    <div className={cn(CHAT_GUTTER, "mb-1.5")}>
      <div
        data-testid="chat-agent-unavailable"
        className={cn(
          CHAT_COLUMN,
          "flex items-center gap-1.5 rounded-md px-2.5 py-1.5 text-caption bg-muted text-muted-foreground ring-1 ring-border",
        )}
      >
        <Unplug className="size-3.5 shrink-0" />
        <span className="truncate">
          {reason === "rejected"
            ? t(($) => $.session_agent_rejected_banner)
            : t(($) => $.session_agent_unavailable_banner)}
        </span>
      </div>
    </div>
  );
}
