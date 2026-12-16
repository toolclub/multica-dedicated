# Agent 变更记忆

本文件记录 Multica 工作区智能体在本仓库的需求变更与关键决策，随代码在同一分支/提交/MR 中评审。

## 变更记录

### 2026-10-09 · AIHUB-74（再续）· 人工等待改为「用户回复或改状态」结束
- 需求：用户明确口径——AI 执行任务后需要确认时，等待区间从交付（进入 `in_review`）到「用户回复 **或** 修改任务状态」为止（二者先到为准）。
- 变更：迁移 565 新增 `comment` 的 AFTER INSERT 触发器 `trg_close_in_review_wait_on_member_comment`：当成员评论（`author_type='member'`）命中「当前处于 `in_review` 且等待段未闭合」的需求时，立即结算该段（累加 `in_review_seconds`、写 `in_review_ended_at`、清 `in_review_at`）。同时 `CREATE OR REPLACE` 主触发器函数，把离开状态时写 `*_ended_at` 移入 `at IS NOT NULL` 守卫，避免回复已结算后、后续状态变更把 `ended_at` 覆盖到错误日期。`blocked` 仍仅以状态变更结束（外部依赖语义）。
- 涉及文件：`server/migrations/565_issue_in_review_wait_ends_on_reply.{up,down}.sql`。
- 影响范围：仅 DB 触发器语义，接口/前端/查询不变；无新表、无索引、无外键。
- 验证：迁移与 Go 本机无法编译/运行（离线）；文件满足 migration lint 的命名唯一与 up/down 匹配约束。
- 状态：随本次提交推送。

### 2026-10-09 · AIHUB-74（续）· 人工等待指标（方案 A′，零增长）
- 需求：在「需求流速」中补充「等用户实际确认」的人工等待；用户选定零增长方案 A′，避免事件表随时间增长。
- 变更内容：
  - 迁移 564：`issue` 增加零增长累加列 `in_review_at/_seconds/_ended_at`、`blocked_at/_seconds/_ended_at`，由 `trg_issue_wait_accumulators`（BEFORE UPDATE OF status）维护——离开状态时累加时长并写 `*_ended_at`，进入时写 `*_at`。对部署时仍停在 in_review/blocked 的行按 `updated_at` 做一次性 best-effort 回填。行数不增长（每 issue 固定几列）。
  - 后端：`GET /api/dashboard/flow/human-wait`（`?days=&tz=&project_id=`），返回窗口内「离开 in_review / blocked 的需求」累计秒数与需求数（平均的分子/分母）。
  - 前端：Flow Tab 新增「人工等待（等确认）」卡片，展示平均验收等待、平均阻塞等待。
- 涉及文件：`server/migrations/564_issue_wait_accumulators.{up,down}.sql`、`server/pkg/db/queries/flow.sql`、`server/pkg/db/generated/flow.sql.go`、`server/internal/handler/flow.go`、`server/cmd/server/router.go`、`server/internal/handler/dashboard_test.go`；`packages/core/{types/agent.ts,types/index.ts,api/schemas.ts,api/client.ts,dashboard/queries.ts}`、`packages/views/dashboard/{utils.ts,utils.test.ts,components/flow-tab.tsx,components/dashboard-page.tsx}`、`packages/views/locales/{en,zh-Hans,ja,ko,fr}/usage.json`。
- 影响范围：新增迁移（issue 加列 + 触发器）与只读接口/看板卡片；无外键、无级联、无新增索引。人工等待按「最近一次离开状态日」归因，无逐次明细（A′ 取舍）。
- 验证：core/views `tsc --noEmit`、改动文件 eslint、`vitest run dashboard`（views，84）、`vitest run api`（core，488）通过；`locales/parity.test.ts` 仍仅 `settings: fr` / `chat: fr` 两处既有失败。**Go 与迁移未验证**：本机无网络、无 DB，`make migrate-up` / `make test` 无法运行；Go 文件仅过 `gofmt`。
- 状态：本地改动，未提交。

### 2026-10-09 · AIHUB-74 · 需求流速指标（任务等待时间 + 吞吐量 + 流转效率）
- 需求：当前仅有任务执行时间，要求统计等待时间，并提供「需求流速」指标；用户确认口径为——吞吐量、(等待时间)从 `dispatched_at` 起算且包含等待状态、独立视图；并加上流转效率以定位最耗时环节。
- 变更内容：
  - 后端新增 `GET /api/dashboard/flow/daily`（可选 `?days=&tz=&project_id=`），按天返回终态任务的三段时长与计数：queue(created→dispatched)、wait(dispatched→started，含 waiting_local_directory)、run(started→completed)，以及 completed/failed/cancelled/task 计数。
  - 前端 Dashboard 新增独立 Tab「流速 / Flow」：KPI（吞吐量、平均等待、平均执行、流转效率）、环节耗时占比条（标注耗时最多环节）、每日环节耗时堆叠图。
- 涉及文件：
  - 服务端：`server/pkg/db/queries/flow.sql`、`server/pkg/db/generated/flow.sql.go`（手写，等价 sqlc 产物）、`server/internal/handler/flow.go`、`server/cmd/server/router.go`、`server/internal/handler/dashboard_test.go`（新增 `TestDashboardFlowDailySplitsStages`）。
  - 前端：`packages/core/types/agent.ts`、`packages/core/types/index.ts`、`packages/core/api/schemas.ts`、`packages/core/api/client.ts`、`packages/core/dashboard/queries.ts`、`packages/views/dashboard/utils.ts`（含单测）、`packages/views/dashboard/components/flow-tab.tsx`、`packages/views/dashboard/components/dashboard-page.tsx`、`packages/views/runtimes/components/charts/daily-flow-chart.tsx`（含 barrel 导出）、`packages/views/locales/{en,zh-Hans,ja,ko,fr}/usage.json`。
- 影响范围：新增只读统计接口与 Dashboard 独立视图；无迁移、无数据模型改动，等待/执行时间由现有 `agent_task_queue` 时间戳派生。
- 验证：`packages/core`、`packages/views` 的 `tsc --noEmit` 通过；改动文件 `eslint` 通过；`vitest run dashboard`（views）81 通过、`dashboard api`（core）500 通过。`locales/parity.test.ts` 仍仅 `settings: fr`、`chat: fr` 两处既有失败。**Go 侧未验证**：本机无网络且 Go module cache 缺依赖，`make test`/`go build` 无法运行；Go 文件仅通过 `gofmt` 解析。
- 状态：本地改动，未提交。

### 2026-10-09 · AIHUB-71 · 切换工作区支持搜索
- 变更内容：侧边栏工作区切换器下拉中新增搜索框，按名称过滤工作区列表（大小写不敏感子串 + 拼音首字母/全拼），并新增“未找到工作区”空态；关闭菜单时清空搜索词。
- 涉及文件：`packages/views/layout/app-sidebar.tsx`（新增并导出 `filterWorkspaces`、搜索输入与空态）、`packages/views/layout/app-sidebar.test.tsx`（过滤/空态/`filterWorkspaces` 单测）、`packages/views/locales/{en,zh-Hans,ja,ko,fr}/layout.json`（新增 `sidebar.workspace_search_placeholder`、`sidebar.workspace_search_empty`）。
- 影响范围：仅 Web/Desktop 侧边栏工作区切换器的展示与交互，无后端/数据模型改动。复用既有 `matchesPinyin`，中文工作区名可用拼音检索。
- 验证：`packages/views` 下 `tsc --noEmit`、`eslint`、`vitest run layout locales` 通过；`locales/parity.test.ts` 中 `settings: fr`、`chat: fr` 两处失败为本次改动前既有问题（已 stash 复现），与本改动无关。
- 状态：本地改动，未提交。

### 2026-09-30 · AIHUB-56 · 管理后台统计：成本维度改为 Token 用量
- 变更内容：`/admin`、`/admin/stats`、`/admin/overview` 统计不再展示金额（成本 USD），改为展示 Token 用量；按时间、模型、工作区、智能体、运行时、项目维度聚合 Token。
- 涉及文件：`packages/views/admin/admin-stats-page.tsx`、`packages/views/admin/admin-overview-page.tsx`、`packages/views/admin/components/usage-tab.tsx`、`packages/views/admin/components/usage-charts.tsx`、`packages/views/admin/admin-stats-page.test.tsx`、`packages/views/locales/{en,zh-Hans,ja,ko,fr}/admin.json`、`server/internal/handler/admin_usage.go`。
- 影响范围：Web 端管理后台展示层 + 用量聚合接口的排序维度（`by_model`/`by_runtime`/`by_project` 等 `ORDER BY total_tokens DESC`）；无数据模型/迁移改动。模型榜标题（`usage.by_model`）即用户所指的「成本最高的模型」，本次已一并改为「Token 用量最多的模型」。
- 交付：用户 2026-09-30 确认后提交并 push 到 `master`；随后移交「服务器助手」重建部署 `multica-ldap-frontend` + `multica-ldap-backend`（实例部署记录见 [deploy/ldap/253.md](../deploy/ldap/253.md)）。

### 2026-09-30 · AIHUB-56 · 排查 /admin 与 /admin/stats 报错
- 结论：非代码回归。根因是 multica 业务库 `agent_runtime` 的索引/MultiXact 元数据不一致，导致读取该表的实例级聚合接口 500；已由服务器侧救援修复，本次未改动代码。

## 决策记录

### 人工等待采用零增长累加列（AIHUB-74 方案 A′）
- 背景：需要统计「等用户实际确认」（`in_review`）与阻塞（`blocked`）的等待时长，但担心事件表随时间线性增长。
- 决策：不新增事件/历史表，而是在 `issue` 上增加每状态固定几列（`*_at` / `*_seconds` / `*_ended_at`），由状态变更触发器维护。存储恒定，不随事件增长。
- 取舍：放弃逐次明细与「第几轮返工等了多久」；多轮等待按最近一次离开归因；部署前的历史时长不重建，仅对当前停在 `in_review`/`blocked` 的行按 `updated_at` 做 best-effort 回填。

### 需求流速指标的阶段划分与口径（AIHUB-74）
- 背景：仅有「执行时间」，用户要补齐「等待时间」并看哪个环节最耗时。
- 决策：把每个终态任务的生命周期拆成 queue(created→dispatched) / wait(dispatched→started，含 `waiting_local_directory`) / run(started→completed) 三段，一次算清「等待占比」与「瓶颈环节」。用户确认等待口径从 `dispatched_at` 起算且包含等待状态，因此「平均等待」KPI 取 wait 段；流转效率 = run /(queue+wait+run)，分母覆盖全流程。
- 展示形态：用户选择「独立视图」，实现为 Dashboard 内新增独立 Tab（`?tab=flow`），复用页面级时间范围/项目过滤器；不改侧边栏导航（`app-sidebar.tsx` 另有 AIHUB-71 未提交改动，减少耦合）。
- 关键取舍：不改 `agent_task_queue` 表，直接由既有 `created_at/dispatched_at/started_at/completed_at` 派生，`GREATEST(...,0)` 防御被回收任务时间戳倒挂；仅纳入三段齐全的终态任务，与既有 run-time 口径一致。需求级 Lead/Cycle time 因缺状态迁移历史，暂不做，留待后续补状态历史表。

### 工作区切换器搜索实现方式（AIHUB-71）
- 背景：工作区数量多时，切换需在下拉列表里人工滚动查找。
- 决策：保留现有 `DropdownMenu` 外壳与既有条目结构（用户信息、邀请、退出等），仅在工作区条目区插入过滤输入框 + 客户端过滤，而不是改造成 `Popover + Command`。原因：切换器还承载用户信息、待处理邀请、管理控制台、退出等非工作区内容，改造为 Command 会牵动既有结构与测试；就地加过滤输入改动面最小、行为可预期。
- 关键取舍：输入框 `onKeyDown` 对除 Escape/Tab 外的按键 `stopPropagation`，避免 Base UI Menu 的 typeahead/列表导航把可打印字符当作菜单项匹配并抢走焦点；选择通过点击完成。过滤复用 `matchesPinyin`，与项目内其他选择器保持一致。
- 让 `filterWorkspaces` 独立导出并以纯函数单测覆盖，因为真实下拉在 portal 中渲染，jsdom 难以驱动其交互。

### 成本维度改为 Token 用量（AIHUB-56）
- 背景：本实例的统计页展示「成本(USD)」无实际意义，用户要求不显示金额、改看 Token 用量。
- 决策：在展示层用 Token 用量替换全部金额展示；保留 `cost_usd_ticks` 数据字段与「实例配置」中的「月度成本预算(USD)」设置（属配置项，不属于统计展示），以便后续按需恢复成本展示。新增文案 key `usage.kpi.tokens_io`，五语同步。
