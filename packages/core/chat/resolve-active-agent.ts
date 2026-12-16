// 会话的"活跃智能体"解析（纯函数）。
//
// 为什么抽出来：全页聊天（chat-page）与浮窗（chat-window）各自实现过一遍同样的
// 解析顺序，评审档已记录它们漂移过（一处有"共享"徽标、另一处没有）。本函数把
// **解析顺序**与**不可用分支**收成一份，两个入口只负责渲染。
//
// 关键行为（spec LC-7）：会话存在、但它的智能体已经不可用时，**不得**回落到本区
// 其它智能体——那会把下一次发送发给错误的对象。两种形态分开表达：
//   - 智能体已从列表消失（共享被撤销 / 被删除）→ agent=null、unavailable="missing_session_agent"
//   - 智能体还在列表但已不可调用（本区拒绝 / 已归档 / 权限被撤）→ 返回该 agent + 对应原因
// 由调用方渲染不可用态。
import type { Agent } from "../types";

export interface ActiveAgentResolution {
  /**
   * 应当展示/发送的智能体。archived / rejected / access_revoked 仍然返回该智能体
   * （保留头像与只读的会话历史）；只有"会话智能体已经消失"时返回 null。
   */
  agent: Agent | null;
  /** 不可用原因；null 表示正常可用。 */
  unavailable:
    | "archived"
    | "missing_session_agent"
    | "rejected"
    | "access_revoked"
    | null;
}

interface ResolveActiveAgentInput {
  /** 已打开会话绑定的智能体 id；没有会话时为 null/undefined。 */
  sessionAgentId: string | null | undefined;
  /**
   * 全量智能体列表（**含归档**）。调用方需要带 include_archived 取数：只有拿到
   * 归档行，才能区分"被归档"与"已消失"。
   */
  agents: Agent[];
  /** 用户上次选择的智能体（新会话用）。 */
  selectedAgentId: string | null | undefined;
  /** 当前用户能否使用该智能体（由调用方注入，避免 core 依赖 views 的权限模块）。 */
  canAssign: (agent: Agent) => boolean;
}

/**
 * 解析活跃智能体。
 *
 * 有会话时只认会话绑定的那个智能体；没有会话时才走"上次选择 → 第一个可用"，
 * 与既有行为一致。
 */
export function resolveActiveAgent(
  input: ResolveActiveAgentInput,
): ActiveAgentResolution {
  const { sessionAgentId, agents, selectedAgentId, canAssign } = input;

  if (sessionAgentId) {
    // 从全量列表里找：归档的智能体不在可用列表里，但会话仍要绑定到它。
    const sessionAgent = agents.find((a) => a.id === sessionAgentId) ?? null;
    if (!sessionAgent) {
      // 空列表时无法区分"列表还没回来"与"真的没了"：不下结论，保持加载态的
      // 静默（与既有 noAgent 的口径一致），否则首次渲染会闪一下"已不可用"。
      if (agents.length === 0) {
        return { agent: null, unavailable: null };
      }
      // 会话还在、智能体已经不可见（共享被撤销/拒绝或智能体被删除）：
      // 不回落到别的智能体，交给调用方渲染不可用态。
      return { agent: null, unavailable: "missing_session_agent" };
    }
    if (sessionAgent.archived_at) {
      return { agent: sessionAgent, unavailable: "archived" };
    }
    // 接收方已拒绝该共享：记录与智能体都还在（它仍出现在列表里），但服务端
    // 准入判定会拒掉每一次调用。成员侧投影已经把结论算好，这里直接消费——
    // 否则会话看起来可用，发送后才拿到一句通用失败（spec LC-7）。
    if (sessionAgent.seeyon_share_status === "rejected") {
      return { agent: sessionAgent, unavailable: "rejected" };
    }
    if (!canAssign(sessionAgent)) {
      return { agent: sessionAgent, unavailable: "access_revoked" };
    }
    return { agent: sessionAgent, unavailable: null };
  }

  const available = agents.filter((a) => !a.archived_at && canAssign(a));
  const selected = selectedAgentId
    ? (available.find((a) => a.id === selectedAgentId) ?? null)
    : null;
  return { agent: selected ?? available[0] ?? null, unavailable: null };
}
