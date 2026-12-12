# 飞书项目（Feishu Project）外部应用集成与同步设计文档

> **文档版本**：v3.0（Provider 化与工作区自管凭证落地版）  
> **关联文档**：[feishu-project-integration-guide.md](./feishu-project-integration-guide.md)（已实测 OpenAPI 手册 + 官方开发者手册核实）、[codeopc-external-integrations-design.md](./codeopc-external-integrations-design.md)  
> **代码位置**：`server/internal/integrations/pm/`、`packages/core/pm-sync/`、`packages/views/pm-sync/`

### v3.0 关键决策（相对 v2.0 的变更）

1. **Provider 化统一架构**：后端 `PMProvider` 增加 `Descriptor()`（含凭证表单 `CredentialFields` 与 `Capabilities`），目录页、详情页、绑定弹窗、5 步向导均按描述符驱动，后续接入 TAPD / Jira / 云效只需新增 Provider 实现与前端插槽。
2. **凭证归属调整**：服务端**不再配置** `FEISHU_PROJECT_*` 环境变量，仅保留 `FEISHU_OAUTH_APP_ID / SECRET` 用于飞书登录绑定；飞书项目插件凭证（`MII_...`）由工作区管理员在 UI 绑定并加密存入 `pm_connection`。
3. **空间对应规则**：飞书空间 ↔ CodeOPC 空间（Project）。支持自动新建空间，或选择**未设置任何项目管理插件**的已有空间；`uq_pm_project_sync_project_id` 唯一索引保证一空间一插件。
4. **可同步空间前置展示**：实例与本人身份就绪后，详情页直接列出「可同步的飞书项目空间」，点「配置同步」自动带入该空间进入 5 步向导。
5. **映射人员（Step 3）保留**：以用户自行绑定的身份自动预匹配为主，管理员可对未匹配/外部协作人员做链路级手动覆盖；负责人取值支持选择飞书流程角色（`flow_roles`）、默认 `is_owner` 或创建人。
6. **飞书官方接口核实**：空间成员通过 `user_groups/members/page` 拉取（无权限时降级为工作项 `role_owners` 采样），状态选项取自 `work_item/{type}/meta`，`work_item/filter` 总数读取信封顶层 `pagination.total`。

---

## 1. 参考界面深度拆解与产品洞察

在动手设计之前，先对参考界面的 4 张截图做逐层视觉与交互拆解，提炼出**不可丢失的产品骨架与细节约束**，再结合飞书项目自身特性与 CodeOPC 现有架构做精准映射。

### 1.1 领域模型三方映射

| 参考界面（HiFox） | CodeOPC 对应概念 | 飞书项目（Feishu Project）对应概念 |
| --- | --- | --- |
| 组织（如 `tokendance`） | 工作区（`Workspace`） | 飞书租户 / 插件实例（`Plugin ID`） |
| 空间（如 `默认空间`） | 项目（`Project`） | 飞书项目空间（`project_key`，如「本来技术」） |
| 任务（需求 / 缺陷） | Issue（`issue`） | 工作项（`story` 需求、`issue` 缺陷、`sub_task` 任务等） |
| 左侧「全部设置 → 管理 → 外部应用集成」 | 设置 → 连接 →「外部应用集成」 | 飞书项目集成入口（兼容旧 `?tab=feishu-project`） |

### 1.2 四张参考图的关键设计细节（不可忽略）

1. **图 1 — 外部应用集成目录页（极简扫描型网格）**
   - **页面结构**：左上标题 `外部应用集成` + 一行浅灰副标题 `浏览并为你的工作区配置集成。` → 通栏浅灰分割线 → 分类标题 `任务管理工具` + 副标题 `接入团队用于推进产品工作的任务与项目系统。` → **2 列等宽卡片网格**。
   - **卡片规范**：白底、`1px` 浅灰边框、`rounded-xl`；左侧 `28–32px` 彩色应用图标（无冗余底框）、中间「加粗名称 + 单行截断简介」、右侧居中细箭头 `>`。克制克制再克制，不在卡片上堆砌复杂按钮或大片说明。

2. **图 2 / 图 3 — 单个集成详情页（以单栏聚焦 + 严格视觉层级为核心）**
   - **整体布局**：左上角极简文字面包屑 `< 外部应用集成`；主体为**居中单栏**（最大宽约 `680–720px`），留白充足。
   - **应用 Header**：左侧 `48×48` 白色圆角微阴影图标框 + 右侧大号粗体名称与一行副标题。
   - **严格的主按钮唯一原则**：在未绑定实例时，全页**仅有一个高对比度黑色实心主按钮**（`绑定飞书项目`），引导用户完成第 1 步。
   - **极关键的按钮启禁用差异（图 2 核心产品逻辑）**：
     - 区块 `连接` 下「绑定实例」卡片内部由一条细横线分成上下两段（上段说明安全存储规则，下段放空态/列表与主操作按钮）。
     - 区块 `同步与导入` 下分为两张独立卡片：
       - **卡片 1「同步链路」**右上角 `+ 新建同步` 在**未绑定实例时为置灰禁用态**（实时同步必须依赖外部 API 凭证）。
       - **卡片 2「需求&缺陷数据导入」**右上角 `+ 导入` 在**未绑定实例时依然为可点击亮态**！因为其同时支持**上传飞书项目导出的 Excel/CSV 离线导入**（无需先配 API 凭证）；绑定实例后则可在「从飞书项目 API 拉取导入（可选顺带开启同步）」与「上传 Excel/CSV」间切换。
     - **「实时同步」与「历史导入 / 补导」的明确边界**（直接来自参考报文案）：
       - 同步链路**默认只处理开启之后的新变动**；
       - 已有工作项可在**新建同步向导第 4 步勾选「导入历史数据」一并导入**；
       - 同步建好后，**依然可以在同步链路配置中随时触发「补导历史」**；
       - 若只需一次性迁移而不持续同步，直接走「需求&缺陷数据导入」。

3. **图 4 — 新建同步 5 步向导（统一卡片容器 + 步进专注）**
   - **容器结构**：顶部卡片外左上角标题 `新建同步`；下方一整张带细边框的白色大圆角卡片，内部由一条横线分为：
     - **顶部 5 步 Stepper**：`1 配置` — `2 映射状态` — `3 映射人员` — `4 导入选项` — `5 确认`。当前步为「黑色细圆环 + 黑色数字 + 黑色加粗文案」，未到达步为「浅灰圆环 + 浅灰文案」，已完成步可点击回退。
     - **下方单步表单区**（以 Step 1 为例）：极度聚焦，仅包含来源选择、目标选择、同步方向三个视觉块。
   - **同步方向组件细节**：不是两张分散的卡片，而是**同一个大圆角细边框容器内**垂直排布两个 Radio 选项（选中为黑色粗外环圆点，未选中为浅灰空心圆），每项包含「加粗标题（含方向箭头 `⇄` / `→`）」与一行灰色解释文案。
   - **底栏按钮规范**：左下角极简文字按钮 `返回`（Step 1 返回详情页；Step 2–5 为 `上一步`），右下角实心圆角按钮 `下一步`（表单未填完时为中灰禁用态，合法后变为深黑主按钮；Step 5 为 `确认创建` / `创建并导入`）。

---

## 2. 飞书项目特有约束与融合方案

参考图展示的是 TAPD 接入流程，而**飞书项目（`https://project.feishu.cn`）在鉴权、数据规模、工作流模型上有 3 个本质差异**，必须在保持参考图极简交互体验的前提下做针对性设计：

### 2.1 差异一：双凭证强约束（`X-PLUGIN-TOKEN` + `X-USER-KEY`）

实测结论（[feishu-project-integration-guide.md](./feishu-project-integration-guide.md#12-双凭证鉴权与强约束)）：
- `X-PLUGIN-TOKEN`：由插件凭证 `plugin_id` / `plugin_secret` 换取，**必须使用 `type: 1`（虚拟插件 / OpenAPI 插件）**，否则 `/open_api/projects` 返回空数组。
- `X-USER-KEY`：当前操作人的 19 位飞书项目用户 Key。除换票与查人外，几乎所有接口不传 `X-USER-KEY` 都会报错 `HTTP 400 / err_code: 20039`；且**禁止用全局默认 `user_key` 冒充个人操作**。

**如何优雅融入图 2 的「连接」单卡片，不破坏简洁度？**
- 保留图 2「连接」区块只有**一张主卡片**的极简结构，通过卡片内的水平分割线自然承载两层信息：
  1. **第一段（卡片头）**：`绑定飞书项目实例` + 说明 `每个绑定使用一组飞书项目插件凭证（虚拟插件 type=1）。凭据加密存储，保存后不会再显示。`
  2. **第二段（实例行）**：
     - 若工作区未绑自定义实例且服务端未配环境变量 → 显示空态提示 + 黑色主按钮 `绑定飞书项目`；
     - 若服务端已配环境变量 `FEISHU_PROJECT_PLUGIN_ID / SECRET` → 自动呈现「平台默认实例（服务端托管）」已连接行，右侧保留 `+ 绑定新实例`（管理员可追加工作区独立插件实例）；
     - 若管理员已绑定自定义实例 → 列出实例名称、域名、脱敏 `Plugin ID`、连通状态，以及 `测试` / `编辑` / `解绑`。
  3. **第三段（个人身份行，仅在至少有一个可用实例时展开）**：
     - 轻量化一行展示当前用户的 `X-USER-KEY` 绑定状态：
       - 未绑定：`个人身份未绑定 · 绑定后可拉取你有权限的飞书空间并以本人身份回写` + 主按钮 `飞书登录绑定` + 文字按钮 `手动填写`。
       - 已绑定：`我的飞书身份：已绑定（user_key: 7403...8259 · OAuth）` + `刷新` / `解绑`。
- **前后台身份分工红线**：
  - **前台用户操作**（拉取空间、点击立即同步、推进 DAG 节点、发表评论、创建需求）：100% 使用**当前登录用户的 `pm_user_binding.external_user_id`**。
  - **后台自动任务**（5 分钟定时增量轮询、Webhook 触发的详情补拉）：使用该同步链路绑定的 **`sync_actor_user_id`（同步执行人，默认创建链路的管理员，可在链路设置中更换）** 的已绑定 `user_key`；若该管理员解绑了身份，则自动暂停后台同步并在链路卡片标红提醒「请重新指定同步执行人」。

### 2.2 差异二：单空间体量极大（3.8 万+ 工作项）

实测「本来技术」单空间含 `story` 3,003、`issue` 17,428、`sub_task` 18,199 条记录，直接全空间同步必然拖垮接口配额与看板体验。

**融合方案**：
- **Step 1（配置）** 保持图 4 清爽布局，在「飞书项目空间」下方紧跟一行轻量多选芯片 `工作项类型`（默认勾选 `需求 (story)`、`缺陷 (issue)`，按 `is_disable == 2` 动态加载），不做大段复杂过滤表单。
- **Step 4（导入选项）** 承担范围与体量防呆：
  - 实时同步默认**仅同步开启后的新变动**（`导入历史数据` 默认不勾选）。
  - 勾选 `导入历史数据` 后，提供「时间范围（默认近 30 天）」「状态过滤（默认仅未完成）」「按迭代（`sprint`）筛选」，并实时调用 `work_item/filter`（`page_size=1`）读取 `pagination.total`，在界面上明确提示「预计导入约 **N** 条」（超过 2,000 条给出黄色提示，建议收窄范围或改用 Excel 导入）。
- **允许同空间拆多链路**：放宽数据库对 `(connection_id, external_project_key)` 的全局唯一限制，允许同一个飞书大空间按不同工作项类型/迭代/业务模块拆分为多条同步链路，分别同步到不同的 CodeOPC Project。

### 2.3 差异三：节点流（DAG）与状态流（Stateflow）并存

飞书项目同一空间内不同工作项类型的流程引擎不同（如 `story` 多为 `nodeflow / DAG`，`issue` 多为 `stateflow`），且 `work_item/filter` 列表接口**不返回** `workflow_nodes`，节点流转还可能触发动态必填字段校验（`err_code: 30005 / 20069`）。

**融合方案**：
- **Step 2（映射状态）** 自动识别工作项类型的 `flow_mode`：
  - **状态流类型（`stateflow`）**：提供「飞书状态 → CodeOPC 状态」入站映射，以及（双向模式下）「CodeOPC 状态 → 飞书目标状态」出站映射。
  - **节点流类型（`dag_nodes`）**：提供「飞书阶段/状态 → CodeOPC 状态」入站聚合映射，让需求能在 CodeOPC 看板上正常分列；同时明确提示：**完整 DAG 节点与连线将保留在任务详情页「飞书项目工作流」面板中，双向推进节点通过该面板执行并在缺少必填字段时弹窗补齐**（复用现有 `PMWorkflowPanel` + `PMTransitionFieldsDialog`）。
- **DAG 节点拉取策略**：默认采用「**按需懒加载**」（列表同步不逐条调用 `workflow/query`，打开 Issue 详情页时若本地缺失或过期再实时拉取并写入 `pm_workflow_node`），彻底避免 N+1 API 限流。

---

## 3. 全页面线框图与交互状态设计

### 3.1 页面 1：外部应用集成目录（对应图 1）

路径：`?tab=external-integrations`

```text
外部应用集成
浏览并为你的工作区配置集成。
────────────────────────────────────────────────────────────────────────

任务管理工具
接入团队用于推进产品工作的任务与项目系统。

┌──────────────────────────────────┐  ┌──────────────────────────────────┐
│ [Lark] 飞书项目               >  │  │ [TAPD] TAPD          即将支持 >  │
│        将飞书项目的需求、缺陷…    │  │        把 TAPD 需求与缺陷导入…    │
└──────────────────────────────────┘  └──────────────────────────────────┘
┌──────────────────────────────────┐  ┌──────────────────────────────────┐
│ [Jira] Jira         即将支持 >  │  │ [云效] 云效          即将支持 >  │
│        把 Jira 任务与 Epic 导入…  │  │        把云效工作项导入并同步…    │
└──────────────────────────────────┘  └──────────────────────────────────┘
```

- 已连接的集成在右箭头前仅展示一个极轻量状态点（如 `● 2 条同步`），保持图 1 干净节奏。
- 标记「即将支持」的卡片可按配置开关控制是否展示（支持只展示已开放工具，或灰态预览即将支持的工具）。

---

### 3.2 页面 2：飞书项目详情页（对应图 2 / 图 3）

路径：`?tab=external-integrations&provider=feishu_project`

#### 状态 A：未绑定实例（对齐图 2 空态）

```text
< 外部应用集成

      ┌────┐  飞书项目
      │Lark│  将飞书项目的需求、缺陷与工作流导入到 CodeOPC 并保持同步。
      └────┘

      连接
      ┌────────────────────────────────────────────────────────────────┐
      │ 绑定飞书项目实例                                                │
      │ 每个绑定使用一组飞书项目插件凭证。凭据加密存储，保存后不会再显示。 │
      ├────────────────────────────────────────────────────────────────┤
      │ 还没有绑定飞书项目实例，绑定后即可同步任务。       [ 绑定飞书项目 ] │
      └────────────────────────────────────────────────────────────────┘
                                                       (黑色实心主按钮)

      同步与导入
      ┌────────────────────────────────────────────────────────────────┐
      │ 同步链路                                        [ + 新建同步 ]  │
      │ 数据同步功能用于和飞书项目保持双向（或单向）实时     (置灰禁用态)   │
      │ 同步。同步只处理开启之后的新变动；已有任务可在新建                 │
      │ 同步时勾选「导入历史数据」一并导入，之后也可在同步                 │
      │ 配置中补导。如果只想一次性导入，请使用下面的「需求                 │
      │ &缺陷数据导入」功能。                                           │
      └────────────────────────────────────────────────────────────────┘

      ┌────────────────────────────────────────────────────────────────┐
      │ 需求&缺陷数据导入                                    [ + 导入 ] │
      │ 把飞书项目里已有的需求和缺陷一次性导入 CodeOPC；     (亮态可点击)   │
      │ 导入时可选择是否顺带开启同步，也支持上传飞书项目导                  │
      │ 出的 Excel。                                                    │
      └────────────────────────────────────────────────────────────────┘
```

#### 状态 B：已连接实例 + 已绑定个人身份 + 已有同步链路

```text
< 外部应用集成

      ┌────┐  飞书项目
      │Lark│  将飞书项目的需求、缺陷与工作流导入到 CodeOPC 并保持同步。
      └────┘

      连接
      ┌────────────────────────────────────────────────────────────────┐
      │ 绑定飞书项目实例                               [ + 绑定新实例 ] │
      │ 每个绑定使用一组飞书项目插件凭证。凭据加密存储，保存后不会再显示。 │
      ├────────────────────────────────────────────────────────────────┤
      │ ● 本来技术飞书项目 · project.feishu.cn      [测试] [编辑] [解绑] │
      │   Plugin ID: MII_66a8••••5654 · 平台默认凭证                    │
      ├────────────────────────────────────────────────────────────────┤
      │ 我的飞书身份：方某某 (7403••••8259 · OAuth)       [刷新] [解绑] │
      └────────────────────────────────────────────────────────────────┘

      同步与导入
      ┌────────────────────────────────────────────────────────────────┐
      │ 同步链路                                        [ + 新建同步 ]  │
      │ 数据同步功能用于和飞书项目保持双向（或单向）实时     (亮态可点击)   │
      │ 同步。同步只处理开启之后的新变动；已有任务可在新建…                │
      ├────────────────────────────────────────────────────────────────┤
      │ 本来技术 (需求、缺陷)  ⇄  核心研发项目                  [● 启用] │
      │ 双向同步 · 已同步 142 条 · 上次同步 3 分钟前 · 执行人：方某某     │
      │                           [立即同步] [补导历史] [配置] [删除]   │
      │ ── 历史导入中：86 / 142 (60%) ██████████░░░░░░  [取消] ──      │
      └────────────────────────────────────────────────────────────────┘

      ┌────────────────────────────────────────────────────────────────┐
      │ 需求&缺陷数据导入                                    [ + 导入 ] │
      │ 把飞书项目里已有的需求和缺陷一次性导入 CodeOPC；…                 │
      ├────────────────────────────────────────────────────────────────┤
      │ 最近导入：2026-12-10 Excel 导入 → 核心研发项目 · 成功 88 / 失败 0│
      └────────────────────────────────────────────────────────────────┘
```

#### 绑定实例弹窗（点击 `绑定飞书项目`）
- 表单字段：
  - `实例名称`（必填，如「本来技术飞书项目」）
  - `服务地址`（选填，默认 `https://project.feishu.cn`）
  - `Plugin ID`（必填，`MII_...`）
  - `Plugin Secret`（必填，密码框，编辑时留空表示不修改）
  - `Webhook Secret`（选填，用于事件回调签名校验）
- 底部动作：`测试连接`（调用 `/open_api/authen/plugin_token` 验证 `type: 1` 换票成功）、`取消`、`保存绑定`。
- **丝滑衔接**：保存成功后，如果检测到当前用户尚未绑定个人 `user_key`，弹出轻量引导行或下一步直接触发「飞书 OAuth 一键绑定个人身份」。

---

### 3.3 页面 3：新建同步 5 步向导（对应图 4）

路径：`?tab=external-integrations&provider=feishu_project&view=new-sync`（编辑已有链路时复用同一套向导：`&view=edit-sync&syncId=...`）

#### Step 1：配置（精准还原图 4 结构）

```text
新建同步
┌──────────────────────────────────────────────────────────────────────┐
│        (1) ─────── (2) ─────── (3) ─────── (4) ─────── (5)           │
│        配置       映射状态    映射人员     导入选项     确认          │
├──────────────────────────────────────────────────────────────────────┤
│                                                                      │
│  设置 飞书项目 同步                                                   │
│                                                                      │
│  飞书项目空间                                                        │
│  ┌──────────────────────────────────────────────────────────────┐    │
│  │ 选择来源（如：本来技术 · benlai-dev）                       v │    │
│  └──────────────────────────────────────────────────────────────┘    │
│  *(若工作区绑定了多个实例，上方增加「飞书项目实例」下拉选择器)*         │
│                                                                      │
│  同步的工作项类型                                                     │
│  [✓ 需求 (story · 节点流)]  [✓ 缺陷 (issue · 状态流)]  [ 任务 ]       │
│                                                                      │
│  CodeOPC 目标项目                                                    │
│  ┌──────────────────────────────────────────────────────────────┐    │
│  │ [图标] 默认项目（或选择已有项目 / + 新建同名项目）          v │    │
│  └──────────────────────────────────────────────────────────────┘    │
│                                                                      │
│  同步方向                                                            │
│  ┌──────────────────────────────────────────────────────────────┐    │
│  │ (●) 双向：飞书项目 ⇄ CodeOPC                                 │    │
│  │     需求、缺陷及受支持的属性会双向同步                         │    │
│  │                                                              │    │
│  │ ( ) 单向：飞书项目 → CodeOPC                                 │    │
│  │     需求与缺陷仅从飞书项目单向同步到 CodeOPC；在 CodeOPC 中   │    │
│  │     的更新不会写回飞书项目                                     │    │
│  └──────────────────────────────────────────────────────────────┘    │
│                                                                      │
│  返回                                                  [ 下一步 ]    │
└──────────────────────────────────────────────────────────────────────┘
```

- **动态加载**：选定「飞书项目空间」后，自动请求 `GET /api/pm/connections/{id}/schema?project_key={key}` 拉取该空间所有启用的工作项类型（`is_disable == 2`）及其流程模式（节点流 / 状态流）。
- **按钮校验**：来源空间 + 至少 1 个工作项类型 + 目标 CodeOPC 项目均选定后，`下一步` 由灰变黑可点击。

---

#### Step 2：映射状态

按 Step 1 选中的工作项类型切换 Tab（如 `需求 (story)` | `缺陷 (issue)`）：

1. **状态流工作项（如 `issue` 缺陷）**
   - 双栏映射表（支持「一键推荐映射」）：
     - **入站映射（飞书项目 → CodeOPC）**：左侧只读展示飞书状态名，右侧下拉选择 CodeOPC 工作区 Issue 状态（读取 `listIssueStatuses`）。
     - **出站映射（仅双向模式展示，CodeOPC → 飞书项目）**：左侧列出 CodeOPC 状态，右侧选择回写飞书的 `transition_id` / 目标状态，或选「不同步回写」。
2. **节点流工作项（如 `story` 需求）**
   - 顶部浅色信息提示条：`需求 (story) 在飞书项目中为 DAG 节点流。下方映射用于将需求所处阶段同步至 CodeOPC 任务状态；完整节点列表将在任务详情页「飞书工作流」面板中保留并支持精确推进。`
   - 展示「飞书阶段/状态 → CodeOPC 任务状态」入站映射表（例如：未开始→Todo、进行中→In Progress、验收中→In Review、已结束→Done）。
   - 双向模式下附带复选框：`允许在任务详情页直接推进飞书 DAG 节点`（默认勾选）。

---

#### Step 3：映射人员

```text
  映射人员
  将飞书项目成员对应到 CodeOPC 工作区成员，用于同步负责人与创建人。
  [ 自动匹配已完成 6 / 8 人 ]                         [ 仅看未匹配 ]

  飞书项目成员                         CodeOPC 工作区成员
  ────────────────────────────────────────────────────────────────────
  方某某 (fang@benlai.com)   ──→  [ 方某某 · 已绑定飞书身份      v ]  ✓
  李四 (lisi@benlai.com)     ──→  [ 李四 · 邮箱自动匹配          v ]  ★
  王五 (wangwu@benlai.com)   ──→  [ 选择成员（或保持未指派）     v ]

  未匹配成员处理方式： (●) 留空不指派，仅保留飞书原姓名显示  ( ) 指派给默认负责人
```

- **匹配逻辑**：
  1. 优先命中 `pm_user_binding`（展示绿色 `✓ 已绑定`）；
  2. 其次通过 `POST /open_api/user/query` 按 CodeOPC 成员邮箱批量反查飞书 `user_key`（展示 `★ 邮箱匹配`，点击下一步时**只写入链路级 `member_mapping`，不越权篡改他人个人 `pm_user_binding`**）；
  3. 其余支持手动搜索下拉选择或留空。
- **底部一行轻量说明**：`双向同步回写飞书项目时，操作人需在「连接」中完成个人飞书身份绑定。`

---

#### Step 4：导入选项

```text
  导入选项

  [✓] 导入历史数据
      开启后将按下方条件一次性导入飞书项目已有工作项；不勾选则仅同步开启后的新变动。

      ┌────────────────────────────────────────────────────────────┐
      │ 更新时间范围    [ 最近 30 天                             v ] │
      │ 状态筛选        [✓] 仅导入未完成（进行中 / 待处理）工作项     │
      │ 迭代筛选 (可选) [ 全部迭代（可多选，如 2026-S12）         v ] │
      │                                                            │
      │ 预计导入约 142 条工作项（需求 38 条 · 缺陷 104 条）          │
      └────────────────────────────────────────────────────────────┘

  同步规则
  [✓] 同步评论（双向模式下 CodeOPC 评论将回写至飞书项目）
  DAG 工作流节点拉取   (●) 打开任务详情时按需拉取（推荐，节省配额）
                       ( ) 同步时后台预拉取进行中的需求节点
  双向冲突策略         (●) 飞书项目优先   ( ) 最近更新时间优先
  后台定时同步执行人   [ 方某某 (7403••••8259)                     v ]
```

- **实时条数预估**：修改时间范围 / 状态 / 迭代时防抖调用 `POST /api/pm/connections/{id}/preview-count`，给用户明确心理预期；若超过 2,000 条显示黄色提醒。

---

#### Step 5：确认

- **配置摘要卡片**（分项列表展示，每项右侧提供快捷 `修改` 跳转回对应 Step）：
  - 来源与范围：实例名 / 飞书空间名 / 工作项类型
  - 目标项目：CodeOPC 项目名（若选择新建则标注「将自动创建」）
  - 同步方向：`双向：飞书项目 ⇄ CodeOPC` 或 `单向：飞书项目 → CodeOPC`
  - 映射摘要：状态已映射 X 项 · 人员已映射 Y 人
  - 导入与规则：导入近 30 天未完成工作项（约 142 条） / 仅同步后续新变动 · 评论同步开启 · DAG 懒加载
- **实时同步 Webhook 配置提示**（可折叠）：
  - 提供该实例的回调地址 `POST https://<host>/api/webhooks/pm/feishu_project/{connectionId}` + `复制` 按钮；说明不配 Webhook 也会由后台每 5 分钟定时增量拉取兜底。
- 底部按钮：`上一步`、`确认创建`（勾选了导入历史数据时文案为 `创建并导入`）。

---

### 3.4 弹窗流程：需求&缺陷数据导入（对应图 2 底部卡片 `+ 导入`）

点击详情页 `+ 导入` 打开弹窗，顶部双 Tab 切换：

1. **Tab 1：从飞书项目导入**
   - 若尚未绑定实例或个人身份 → 显示空态提示和跳转链接「去绑定飞书项目实例」。
   - 已就绪 → 简化版 3 步流程：
     1. 选空间、工作项类型、筛选范围（时间/迭代/状态，实时预览条数）与目标 CodeOPC 项目；
     2. 确认状态与人员映射（自动预填默认映射，可展开微调）；
     3. 底部提供 Checkbox：**`导入完成后顺带开启同步链路`**（直接对齐图 2 文案「导入时可选择是否顺带开启同步」；勾选后同步选择单向/双向并自动创建 `pm_project_sync`）。
2. **Tab 2：上传 Excel / CSV 导入**（**未绑定飞书实例时立即可用**）
   - 支持拖拽上传飞书项目导出的 `.xlsx` / `.csv`（前端/后端限制如 20MB / 10,000 行）。
   - 解析表头并自动匹配标准列：`工作项 ID`（写入 `external_issue_id` 便于后续去重或建链关联）、`标题`、`描述`、`工作项类型`、`状态`、`优先级`、`负责人`、`创建时间`。
   - 选择目标 CodeOPC 项目、状态值映射与人员映射、预览前 5 行 → 提交生成异步 `pm_import_job` 执行导入。

---

## 4. 单向 vs 双向同步能力矩阵（结合飞书项目实测 OpenAPI）

| 同步维度 | 单向模式 (`飞书 → CodeOPC`) | 双向模式 (`飞书 ⇄ CodeOPC`) | 涉及飞书项目 OpenAPI | 鉴权与异常兜底 |
| --- | --- | --- | --- | --- |
| **工作项拉取（标题/描述/优先级/链接）** | ✅ 实时 Webhook + 5 分钟增量轮询 | ✅ 同左 | `POST /open_api/{project_key}/work_item/filter` | 前台用操作人 `user_key`；后台用链路 `sync_actor_user_id` |
| **工作项状态（Stateflow）** | ✅ 飞书 → CodeOPC（按入站映射） | ✅ 双向同步（出站按出站映射） | 出站：`POST /open_api/{project_key}/workflow/{type}/{id}/node/state_change` | 操作人未绑 `user_key` 时拒绝静默冒充，记录 `sync_error` 并 Toast 提示 |
| **工作流节点（DAG）** | ✅ 只读展示（懒加载缓存到 `pm_workflow_node`） | ✅ 展示 + 面板内点击推进节点 | 查询：`POST .../workflow/query` (`flow_type:0`)<br>推进：`POST .../node/{node_key}/operate` (`X-IDEM-UUID`) | 遇 `err_code: 30005 / 20069` 解析 `missing_fields` 弹窗补填后重提 |
| **负责人映射** | ✅ 按 `member_mapping` 映为 Assignee | ✅ 入站映射（出站改负责人 Phase 2 支持） | 查人：`POST /open_api/user/query` | 未匹配按策略留空并保留飞书原名 |
| **评论同步** | ⬜ 可选入站（Phase 2） | ✅ CodeOPC 评论自动回写飞书 | `POST /open_api/{project_key}/work_item/{type}/{id}/comment/create` | 监听 `comment:created` 事件；需操作人已绑 `user_key` |
| **新建需求推送** | ❌ 不回写 | ✅ Phase 2 支持在 CodeOPC 建单推送飞书 | `GET .../work_item/story/meta` + `POST .../work_item/create` | 动态渲染飞书必填项（如「本来技术」9 个必填字段） |
| **防双向回声循环** | — | ✅ 强保障 | — | `pm_issue_link` 记录 `last_sync_origin` + `last_sync_hash`，内容一致跳过出站 |

---

## 5. 数据模型与迁移设计

遵循 CodeOPC 约束：**不添加外键约束与级联删除**（应用层事务保障一致性），继续使用 `server/internal/integrations/pm/schema.go` 中的独立 `pm_schema_migrations`（新增 `version = 2`）。

### 5.1 `pm_project_sync` 演进

```sql
ALTER TABLE pm_project_sync
  ADD COLUMN IF NOT EXISTS external_project_name TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS sync_direction TEXT NOT NULL DEFAULT 'inbound_only',
  ADD COLUMN IF NOT EXISTS work_item_types JSONB NOT NULL DEFAULT '["story","issue"]'::jsonb,
  ADD COLUMN IF NOT EXISTS scope_filter JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS member_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS sync_options JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS sync_actor_user_id UUID,
  ADD COLUMN IF NOT EXISTS last_sync_error TEXT NOT NULL DEFAULT '';

-- 放宽「单空间只能对应一条链路」限制，允许大空间按类型/迭代拆多条链路
DROP INDEX IF EXISTS uq_pm_project_sync_conn_ext_key;
CREATE INDEX IF NOT EXISTS idx_pm_project_sync_conn_ext_key
  ON pm_project_sync (connection_id, external_project_key);
```

- `status_mapping` 兼容升级（保留对旧版扁平 `map[string]string` 的解析）：
  ```json
  {
    "by_type": {
      "story": { "inbound": { "started": "in_progress", "done": "done" }, "outbound": {} },
      "issue": {
        "inbound": { "open": "todo", "fixing": "in_progress", "resolved": "done" },
        "outbound": { "in_progress": "fixing", "done": "resolved" }
      }
    }
  }
  ```
- `scope_filter`：
  ```json
  { "sprint_ids": ["72010001"], "only_open": true, "updated_after": "2026-11-10T00:00:00Z" }
  ```
- `member_mapping`：
  ```json
  { "users": { "7403191982325088259": "local-user-uuid" }, "unmatched_policy": "unassigned" }
  ```
- `sync_options`：
  ```json
  { "sync_comments": true, "workflow_fetch_mode": "lazy", "conflict_policy": "feishu_wins", "allow_dag_transition": true }
  ```

### 5.2 新增 `pm_import_job`（承载历史导入、补导、API 一次性导入与 Excel/CSV 导入）

```sql
CREATE TABLE IF NOT EXISTS pm_import_job (
  id UUID PRIMARY KEY,
  workspace_id UUID NOT NULL,
  connection_id UUID,                     -- Excel/CSV 离线导入时可为 NULL
  project_sync_id UUID,                   -- 历史导入/补导关联的链路 ID，一次性导入可为 NULL
  project_id UUID NOT NULL,
  source_type TEXT NOT NULL,              -- 'sync_initial' | 'sync_backfill' | 'api_onetime' | 'file_import'
  actor_user_id UUID NOT NULL,
  filter_config JSONB NOT NULL DEFAULT '{}'::jsonb,
  mapping_snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
  status TEXT NOT NULL DEFAULT 'pending', -- 'pending' | 'running' | 'completed' | 'failed' | 'cancelled'
  total_count INTEGER NOT NULL DEFAULT 0,
  processed_count INTEGER NOT NULL DEFAULT 0,
  created_count INTEGER NOT NULL DEFAULT 0,
  updated_count INTEGER NOT NULL DEFAULT 0,
  failed_count INTEGER NOT NULL DEFAULT 0,
  cursor TEXT NOT NULL DEFAULT '',
  error_summary TEXT NOT NULL DEFAULT '',
  error_samples JSONB NOT NULL DEFAULT '[]'::jsonb,
  started_at TIMESTAMPTZ,
  finished_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_import_job_ws_created
  ON pm_import_job (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_pm_import_job_sync_status
  ON pm_import_job (project_sync_id, status);
```

---

## 6. 后端接口与核心逻辑设计

### 6.1 REST API 增量清单（挂载于 `/api/pm`）

| 分组 | 方法与路径 | 说明 |
| --- | --- | --- |
| 集成目录 | `GET /api/pm/providers` | 返回已注册 Provider、能力声明、当前工作区实例数与活跃链路数 |
| 连接实例 | `GET /api/pm/connections`<br>`POST /api/pm/connections`<br>`PATCH /api/pm/connections/{id}`<br>`DELETE /api/pm/connections/{id}`<br>`POST /api/pm/connections/{id}/test` | 完整实例管理（兼容展示环境变量默认实例，只读不可删；自定义实例用 `secretbox` 加密存储，响应永不返回 Secret 明文） |
| 向导支撑 | `GET /api/pm/connections/{id}/schema?project_key=...` | 拉取空间列表、启用工作项类型（含 `flow_mode`）、真实状态列表、迭代（`sprint`）列表 |
| 向导支撑 | `GET /api/pm/connections/{id}/members?project_key=...` | 结合 `pm_user_binding` + 工作区成员邮箱批量查 `/open_api/user/query` 返回预匹配结果 |
| 向导支撑 | `POST /api/pm/connections/{id}/preview-count` | 按筛选条件调用 `work_item/filter (page_size=1)` 返回 `total` 预估条数与各类型分布 |
| 同步链路 | `GET /api/pm/project-syncs`<br>`POST /api/pm/project-syncs`<br>`PATCH /api/pm/project-syncs/{syncId}`<br>`DELETE /api/pm/project-syncs/{syncId}` | 链路 CRUD；`POST` 时若 `import_history=true` 同步创建 `pm_import_job` 并异步启动；若 `import_history=false` 自动把 `sync_cursor` 初始化为当前时间戳，确保只同步开启后的新变动 |
| 同步动作 | `POST /api/pm/project-syncs/{syncId}/sync`<br>`POST /api/pm/project-syncs/{syncId}/backfill` | 手动增量同步 / 事后补导历史数据（创建 `sync_backfill` 类型 `pm_import_job`） |
| 数据导入 | `POST /api/pm/imports`<br>`POST /api/pm/imports/file/preview`<br>`POST /api/pm/imports/file`<br>`GET /api/pm/imports`<br>`GET /api/pm/imports/{jobId}`<br>`POST /api/pm/imports/{jobId}/cancel` | API 一次性导入（支持 `also_create_sync`）、Excel/CSV 解析预览与导入、任务列表/进度轮询/取消 |
| 工作流懒加载 | `GET /api/pm/issues/{issueId}?refresh_workflow=true` | 详情页打开时按需调 `workflow/query` 补拉 DAG 节点并持久化 |

### 6.2 关键健壮性设计

1. **大空间限流与断点续传**：`ImportWorker` 对同一 `connection_id` 施加令牌桶限流（默认 5 req/s，遇 `429` 自动指数退避）；每批（50 条）处理后更新 `pm_import_job.cursor` 与进度计数，单条解析异常记录到 `error_samples`（最多 50 条）继续处理，支持服务重启后自动续跑或人工取消。
2. **不阻塞主同步的定时任务**：`reconcileAll` 仅扫描 `sync_enabled = TRUE` 的链路，取该链路 `sync_actor_user_id` 对应的 `pm_user_binding` 执行增量拉取；若执行人未绑定或凭证失效，更新 `last_sync_error` 并跳过，不影响其他链路。
3. **Excel/CSV 导入去重与二次建链兼容**：若导入文件包含飞书项目的 `工作项 ID`（如 `7204014903`），写入 `pm_issue_link`（或外部元信息），这样用户未来开启飞书项目 API 同步时可直接按 `external_issue_id` 命中关联，避免产生重复 Issue。

---

## 7. 前端架构与组件规划

遵循 CodeOPC 仓库边界规范：
- 数据获取与 zod 校验（`parseWithFallback`）放在 `packages/core/pm-sync/`；
- UI 组件放在 `packages/views/pm-sync/`，**不定义 Zustand store**（向导 5 步草稿保留在 `PMSyncWizard` 组件状态即可）；
- 图标统一从 `@multica/ui/icons` 引入（缺失时按 `multica-icons` 规范绘制）；
- 兼容现有路由：`packages/views/settings/components/settings-navigation.ts` 中新增 `external-integrations` Tab，将旧 `?tab=feishu-project` 自动重定向至 `?tab=external-integrations&provider=feishu_project`，**不触碰**已有 `?tab=integrations` 的 Composio/GitHub/Channels 重定向契约。

### 组件目录规划

```text
packages/core/pm-sync/
├── schemas.ts                  # zod schemas + parseWithFallback 默认值
├── types.ts                    # Provider / Connection / Sync / ImportJob 类型
└── queries.ts                  # Query options & mutations（含 ImportJob 轮询）

packages/views/pm-sync/
├── external-integrations-tab.tsx      # 一级：外部应用集成目录（图 1）
├── feishu-project-detail.tsx          # 二级：飞书项目详情页（图 2 / 图 3）
├── pm-connection-dialog.tsx           # 绑定 / 编辑飞书项目实例弹窗
├── pm-user-binding-row.tsx            # 嵌入连接卡片的个人身份绑定行
├── pm-sync-wizard.tsx                 # 三级：5 步新建/编辑同步向导容器（图 4）
├── wizard/
│   ├── step-configure.tsx             # Step 1：空间、工作项类型、目标项目、方向
│   ├── step-status-mapping.tsx        # Step 2：状态流双向映射 + 节点流阶段映射
│   ├── step-member-mapping.tsx        # Step 3：人员自动匹配与手动映射
│   ├── step-import-options.tsx        # Step 4：历史数据开关、筛选、条数预估、同步规则
│   └── step-confirm.tsx               # Step 5：摘要确认 + Webhook 指引
├── pm-import-dialog.tsx               # 一次性导入弹窗（API 导入 + Excel/CSV 上传）
├── pm-backfill-dialog.tsx             # 已有同步链路的「补导历史」轻量弹窗
├── pm-workflow-panel.tsx              # 现有：Issue 详情页 DAG 面板（适配单向只读态）
└── pm-transition-fields-dialog.tsx    # 现有：动态必填字段补齐弹窗
```

---

## 8. 分期落地计划

| 阶段 | 范围 | 交付成果 |
| --- | --- | --- |
| **Phase 1：完整闭环 MVP** | 后端 v2 Schema + 连接/向导/同步链路/异步历史导入 API + 前端 3 级界面 | ① 外部应用集成目录页（图 1）<br>② 飞书项目详情页（实例绑定 + 个人身份绑定 + 同步链路列表，图 2/3）<br>③ 5 步新建同步向导（含状态/人员映射、历史导入筛选与条数预估、实时进度条，图 4）<br>④ 补导历史与 API 一次性导入（含「顺带开启同步」） |
| **Phase 2：双向深化与工作流** | 双向状态回写 + 评论回写 + DAG 懒加载 + 创建需求 | ① `issue:updated` 状态双向回写（带 `last_sync_hash` 防循环）<br>② Issue 详情页按需调用 `workflow/query` 懒加载 DAG 节点<br>③ 已有链路支持编辑配置（复用 5 步向导）<br>④ 封装 `story/meta` + `work_item/create` 支持从 CodeOPC 新建飞书需求 |
| **Phase 3：离线 Excel 导入与多平台扩展** | Excel/CSV 解析导入 + 横向扩展其他 PM 工具 | ① 详情页 `+ 导入` 的 Excel/CSV 上传、列映射与去重导入（未绑定实例时即刻可用）<br>② 复用同一套目录与 5 步向导接入 TAPD / Jira / 云效 |

---

## 9. 决策记录与后续排期

1. **目标落点层级（已确认）**：飞书空间 ↔ CodeOPC 空间（`Project`）；可新建或选择未绑定任何 PM 插件的已有空间。
2. **Excel/CSV 离线导入（排期 Phase 3）**：当前 `+ 导入` 支持 API 拉取导入（含顺带开启同步）；Excel / CSV Tab 以「即将支持」展示。
3. **目录页其他工具卡片（已确认）**：展示飞书项目（可用）与 TAPD / Jira / 云效（`coming_soon` 灰卡），由后端 `GET /api/pm/providers` 统一返回。
4. **后台定时同步执行人（已确认）**：默认链路创建者，可更换；解绑即暂停并在链路行标红提示 `last_sync_error`。

---

## 10. 评审反馈与待实施需求记录（v3.1 · 2026-12-11，待后续补充后统一实施）

> 以下为产品回顾过程中提出的新调整，**已记录、暂未改代码**，待后续修改点收集齐后一并实现。

### 10.1 工作菜单侧边栏：项目下方展示「迭代」分类
- **位置**：左侧「工作」菜单中，「项目 >」分组下方的空白区域（见评审截图红框）。
- **需求**：在项目下方新增「**迭代**」分类，用于展示和浏览同步过来的迭代（Sprint）。

### 10.2 同步模型调整：需求与缺陷统一按「任务（Issue）」同步
- **调整前（v3.0）**：飞书需求（`story`）→ CodeOPC 项目（`Project`），缺陷/子任务 → 项目下的 Issue。
- **调整后（v3.1）**：飞书**需求（`story`）和缺陷（`issue`）都作为任务（Issue）同步**到 CodeOPC，不再把每条需求单独建成项目。

### 10.3 任务模型扩展：新增「迭代」字段并关联同步数据
- CodeOPC 任务（Issue）需新增**「迭代」字段**（关联到 CodeOPC 原生的迭代实体）。
- 飞书项目中的迭代（`sprint`）工作项同步为 CodeOPC 的迭代数据；同步需求/缺陷/任务时，读取其迭代归属并写入该「迭代」字段，与侧边栏的「迭代」分类联动。

### 10.4 待后续评审补充确认的点
1. 迭代的归属层级：属于**工作区级**（跨项目），还是挂在**项目级**下（项目 → 迭代 → 任务）？
2. 需求/缺陷统一改为 Issue 后，飞书空间与工作区/项目的对应关系如何收口（空间 → 工作区，需求/缺陷 → 工作区默认项目或无项目下的任务？）。

### 10.5 补充（第 2 点）：飞书子任务需关联上一级任务 & 数据库字段设计要点
- **父子关联规则**：在飞书项目 Provider 中，`sub_task` 同步为 CodeOPC Issue 时，必须关联其上一级工作项（父需求 / 父任务 / 父缺陷）对应的 CodeOPC Issue；多级子任务保留多级嵌套。
  - 飞书侧父级 ID 来源：`POST /open_api/work_item/subtask/search` 返回的 `work_item_id`（父工作项 ID），或 `work_item/filter` 中子任务的父级字段 / `sub_task_parent_info`。
  - CodeOPC 落点：写入 `issue.parent_issue_id`（原生支持子任务树，防环校验上限 10 层）。
- **数据库字段设计注意事项**：
  1. `pm_issue_link` 除 `external_parent_story_id` 外，新增 **`external_parent_issue_id TEXT NOT NULL DEFAULT ''`**，记录飞书侧直接父级工作项 ID（story / issue / sub_task 统一按外部 ID 关联）。
  2. **乱序到达兜底**：子任务可能先于父任务被拉取。先落 `external_parent_issue_id`，待父任务创建/更新后通过二次回填（或下一轮同步）补齐 `issue.parent_issue_id`，避免丢层级。
  3. **改父级与防环**：飞书侧调整父任务时同步更新 `parent_issue_id`；不添加数据库外键，在应用层校验父子属于同一工作区且不成环。

### 10.6 补充（第 2 点再细化）：需求同时同步为「项目 + 项目下的根任务」，并关联全部子任务
- **需求的同步产物（1 → 2）**：每同步一条飞书需求（`story`），在目标 CodeOPC 工作区中同时产生：
  1. **工作 → 项目下的一个项目（Project）**：承载该需求的标题、描述、状态、负责人；
  2. **该项目下的一个根任务（Issue）**：代表需求本身，作为该项目内所有子任务/缺陷的父级任务锚点（`project_id = 该项目`）。
- **缺陷与子任务的归属**：
  - 飞书**缺陷（`issue`）**：按任务（Issue）同步，归入关联需求对应的项目（`project_id` 指向该项目），并关联到该项目下的根任务（或指定父任务）。
  - 飞书**子任务（`sub_task`）**：按任务（Issue）同步，归入同一项目，并通过 `issue.parent_issue_id` 关联上一级任务（根任务或上级子任务）。
- **项目的全量任务关联**：该项目下的根任务、所有子任务、关联缺陷统一写入 `issue.project_id = 该项目 ID`，确保在项目视图下能完整看到该需求关联的所有任务。
- **数据库与幂等设计**：
  - `pm_story_link` 同时记录 **`project_id`** 与 **`root_issue_id`**（需求对应的项目 ID 与根任务 Issue ID，保证重复同步/更新时不重复建项目或根任务）；
  - 根任务的 `pm_issue_link.external_issue_id` 与项目的 `pm_story_link.external_story_id` 指向同一飞书需求 ID，更新时同步刷新项目字段与根任务字段。

### 10.7 状态映射：无对应状态时默认「新建(对应项名称)」，同步时自动在工作区创建
- **下拉框交互（向导 Step 2 / 链路状态配置）**：
  - 选项 = 目标工作区现有 Issue 状态目录（7 个内置状态 + 已有自定义状态）+ **`新建 (<飞书状态名>)`**。
  - 若飞书项目的状态在工作区状态目录中**没有同名项或尚未映射**，下拉框**默认选中「新建 (<飞书状态名>)」**；已有对应项则默认选中现有状态。
- **同步时自动创建**：
  - 创建同步链路 / 执行同步前，对选择了「新建」的飞书状态，在**目标 CodeOPC 工作区**的 `issue_status` 表中创建自定义状态（`is_system = false`，自动生成唯一 `key`，如 `fs_<hash>`，颜色可沿用飞书状态色或默认色）。
  - 自动将映射写回链路配置：`飞书 state_key → 新建状态 key`，后续同步直接复用，不重复创建。
- **生命周期分类（category）**：CodeOPC 自定义状态必须归属 `unstarted / started / done / closed` 之一：
  - 默认按状态语义推断（待处理/未开始 → `unstarted`；进行中/待回归/评审中 → `started`；已完成/已解决/已结束 → `done`；已取消/已终止 → `closed`）；
  - 若用户先从某个现有状态切换为「新建」，则默认沿用原选中状态的 `category`。
- **适用边界**：自定义状态作用于任务（Issue）状态目录；项目（Project）状态仍为固定枚举（`planned / in_progress / paused / completed / cancelled`），不扩展自定义项目状态。

### 10.8 补充：同步工作项类型标签（区分需求 / 缺陷 / 任务）
- **需求**：每条同步进 CodeOPC 的任务（Issue，含需求根任务、缺陷、子任务），自动打上对应飞书工作项类型的**工作区标签**（如 `需求`、`缺陷`、`任务`，取飞书 `work_item/all-types` 的类型名）。
- **标签落库**：复用 CodeOPC 原生 `issue_label`（`resource_type='issue'`）与 `issue_to_label`；目标工作区无同名标签时自动创建（需求默认蓝、缺陷默认橙红、任务默认灰），已存在则直接复用，重复同步幂等（`ON CONFLICT DO NOTHING`）。
