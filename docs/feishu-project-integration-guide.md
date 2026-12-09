# 飞书项目（Feishu Project）集成与操作手册

本文记录 CodeOPC 对接飞书项目（`https://project.feishu.cn`）的整体架构、服务端配置、身份绑定规则，以及已实测验证的飞书项目 OpenAPI 完整操作说明与待补齐事项。

---

## 1. 架构与核心原则

### 1.1 调用链路

```text
客户端 (Web / Desktop)
   │  1. 携带当前登录 JWT，调用 /api/pm/*
   ▼
code-opc-backend
   │  2. 用服务端 FEISHU_PROJECT_PLUGIN_ID / SECRET 换取 X-PLUGIN-TOKEN (type=1)
   │  3. 从 pm_user_binding 读取当前用户绑定的 X-USER-KEY
   │  4. 携带 X-PLUGIN-TOKEN + X-USER-KEY 请求飞书项目 OpenAPI
   ▼
https://project.feishu.cn/open_api/...
```

### 1.2 双凭证鉴权与强约束

- **双凭证缺一不可**：
  - `X-PLUGIN-TOKEN`：服务端用插件凭证（`FEISHU_PROJECT_PLUGIN_ID` / `FEISHU_PROJECT_PLUGIN_SECRET`）换取。
  - `X-USER-KEY`：当前操作人绑定在 `pm_user_binding` 的飞书项目 19 位数字 `user_key`。除换票（`authen/plugin_token`）和查人（`user/query`）外，几乎所有空间、工作项、工作流接口不带 `X-USER-KEY` 都会返回 `HTTP 400 / err_code: 20039`（`Plugin Token Must Have User Key`）。
- **未绑定禁止操作**：
  - 用户未绑定 `user_key` 时，不允许拉取可添加空间列表、添加同步项目、触发同步、或推进工作流。
  - 服务端**不得**使用全局 `FEISHU_PROJECT_DEFAULT_USER_KEY` 覆盖或代替个人 `user_key`。
- **`plugin_token` 的 `type` 枚举差异**：
  - `type: 0`（`AccessTokenTypePlugin`，标准安装型插件）：仅返回该标准插件已正式发布并安装在空间内的列表；对虚拟/纯 OpenAPI 插件，`/open_api/projects` 会返回空数组 `[]`。
  - `type: 1`（`AccessTokenTypeVirtualPlugin`，虚拟插件 / OpenAPI 插件）：当前 `MII_*` 插件凭证必须使用 `type: 1`，实测可正常返回有权限的空间列表、详情与工作流。

---

## 2. 服务端配置与部署

### 2.1 环境变量说明

| 变量名 | 必填 | 用途 |
| --- | --- | --- |
| `FEISHU_PROJECT_PLUGIN_ID` | 是 | 飞书项目插件 ID（如 `MII_...`） |
| `FEISHU_PROJECT_PLUGIN_SECRET` | 是 | 飞书项目插件 Secret |
| `FEISHU_OAUTH_APP_ID` | OAuth 绑定必填 | 飞书开放平台应用 App ID（`cli_...`，用于「飞书登录绑定」） |
| `FEISHU_OAUTH_APP_SECRET` | OAuth 绑定必填 | 飞书开放平台应用 App Secret |
| `FEISHU_PROJECT_BASE_URL` | 否 | 默认 `https://project.feishu.cn` |
| `FEISHU_PROJECT_WEBHOOK_SECRET` | 否 | 飞书项目 Webhook 验签密钥 |

> 注意：不要配置 `FEISHU_PROJECT_DEFAULT_USER_KEY`。

### 2.2 Docker Compose 透传示例（以测试服 `/data/aiwork-bl-new` 为例）

在 `03-business.env` 中填写：

```env
FEISHU_PROJECT_PLUGIN_ID=<FEISHU_PROJECT_PLUGIN_ID>
FEISHU_PROJECT_PLUGIN_SECRET=<FEISHU_PROJECT_PLUGIN_SECRET>
FEISHU_OAUTH_APP_ID=<FEISHU_OAUTH_APP_ID>
FEISHU_OAUTH_APP_SECRET=<FEISHU_OAUTH_APP_SECRET>
```

在 `03-docker-compose.business.yml` 的 `code-opc-backend.environment` 中透传：

```yaml
      - FEISHU_PROJECT_PLUGIN_ID=${FEISHU_PROJECT_PLUGIN_ID:-}
      - FEISHU_PROJECT_PLUGIN_SECRET=${FEISHU_PROJECT_PLUGIN_SECRET:-}
      - FEISHU_OAUTH_APP_ID=${FEISHU_OAUTH_APP_ID:-}
      - FEISHU_OAUTH_APP_SECRET=${FEISHU_OAUTH_APP_SECRET:-}
```

---

## 3. 用户身份绑定流程

1. **飞书 OAuth 自动绑定**：
   - 前端调用 `GET /api/pm/feishu-oauth/start` 获取飞书授权 URL 并打开浏览器。
   - 飞书回调 `GET /api/pm/feishu-oauth/callback` → 换取 `union_id` 与 `email` → 调飞书项目 `POST /open_api/user/query`（先按 `out_ids` 查，未命中时回退按 `emails` 查）解析出 `user_key`。
   - 解析失败时直接返回明确错误提示，**严禁**回退写入 `union_id`（`on_...`）。
2. **手动填写绑定**：
   - 用户在飞书项目左下角双击个人头像复制 `user_key`（19 位数字），在「设置 → 飞书项目 → 手动填写」提交 `PUT /api/pm/user-binding`。
3. **前端状态联动**：
   - `useUpsertPMUserBinding` / `useDeletePMUserBinding` 成功后同时失效 `userBinding` 与 `overview` 查询缓存，绑定完成后无需刷新整页即可展示「可添加的飞书项目」。

---

## 4. 飞书项目 OpenAPI 完整操作手册（已实测）

以下所有接口均已在 `https://project.feishu.cn` 针对「本来技术」空间（`project_key: 66a89b9b63f07c7eb1aa5654`）实测通过。

### 4.1 获取插件凭证（`X-PLUGIN-TOKEN`）

- **Endpoint**：`POST /open_api/authen/plugin_token`
- **Body**：
  ```json
  {
    "plugin_id": "<FEISHU_PROJECT_PLUGIN_ID>",
    "plugin_secret": "<FEISHU_PROJECT_PLUGIN_SECRET>",
    "type": 1
  }
  ```
- **返回**：`data.token` 与 `data.expire_time`（服务端内存缓存，提前 5 分钟续期）。

### 4.2 查询用户信息 / 换取 `user_key`

- **Endpoint**：`POST /open_api/user/query`
- **Headers**：`X-PLUGIN-TOKEN: <token>`
- **Body**（三选一）：
  - 按飞书 `union_id`：`{"out_ids": ["on_..."]}`
  - 按邮箱：`{"emails": ["user@example.com"]}`
  - 按 `user_key`：`{"user_keys": ["7403191982325088259"]}`
- **返回**：包含 `user_key`、`out_id`、`name_cn`、`email`、`status`（`activated`）、`avatar_url`。

### 4.3 获取可操作空间列表与空间详情

1. **获取空间 Key 列表**：
   - `POST /open_api/projects`
   - **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
   - **Body**：`{"user_key": "<user_key>"}`
   - **返回**：空间 `project_key` 数组（如 `["66a89b9b63f07c7eb1aa5654"]`）。
2. **获取空间名称与详情**：
   - `POST /open_api/projects/detail`
   - **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
   - **Body**：`{"project_keys": ["66a89b9b63f07c7eb1aa5654"], "user_key": "<user_key>"}`
   - **返回**：`data.<project_key>.name`（如 `"本来技术"`）、`simple_name`（如 `"benlai-dev"`）。

### 4.4 获取空间下的工作项类型

- **Endpoint**：`GET /open_api/{project_key}/work_item/all-types`
- **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
- **说明**：`is_disable = 2` 表示当前启用。
- **「本来技术」空间实测主要启用类型与数据规模**：
  - `sprint`（迭代）：62 条
  - `story`（需求）：3,003 条
  - `issue`（缺陷）：17,428 条
  - `sub_task`（任务）：18,199 条
  - `682eefeb26d1352aba646bc6`（项目表单）：179 条
  - 其他：`publish`（发布评审）、`ticket`（系统运维工单）、`dba`（DBA 工单）等

### 4.5 筛选拉取工作项列表

- **Endpoint**：`POST /open_api/{project_key}/work_item/filter`
- **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
- **Body**：
  ```json
  {
    "work_item_type_keys": ["story"],
    "page_num": 1,
    "page_size": 50
  }
  ```
  > 可附加 `updated_at: { "start": <unix_ms> }` 做增量拉取。注意：该列表接口**不返回**工作流节点详情（`workflow_nodes`）。

### 4.6 获取单个需求的工作流（DAG 节点与连线）

- **Endpoint**：`POST /open_api/{project_key}/work_item/{work_item_type_key}/{work_item_id}/workflow/query`
- **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`（**必传**）
- **Body**：
  ```json
  { "flow_type": 0 }
  ```
  - `flow_type: 0`：节点流（DAG）；`1`：状态流。
- **返回结构**（以实测需求 `7204014903` 为例，共 17 个节点、20 条连线）：
  - `data.workflow_nodes[]`：`id`、`state_key`、`name`、`status`（`1` 未开始 / `2` 进行中 / `3` 已完成）、`owners`、`node_schedule_start/end`、`actual_finish_time`
  - `data.connections[]`：`{"source_state_key": "doing", "target_state_key": "state_10"}`

### 4.7 推进节点 / 状态流转

- **节点完成（DAG 模式）**：
  - `POST /open_api/{project_key}/workflow/{work_item_type_key}/{work_item_id}/node/{node_key}/operate`
  - **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY` + `X-IDEM-UUID`
  - **Body**：`{"action": "confirm", "fields": [{"field_key": "...", "field_value": ...}]}`
- **状态变更（Stateflow 模式）**：
  - `POST /open_api/{project_key}/workflow/{work_item_type_key}/{work_item_id}/node/state_change`
  - **Body**：`{"transition_id": "<target_state>", "fields": [...]}`
- **必填字段校验**：若节点流转缺少必填字段，飞书项目返回 `err_code: 30005`（或 `20069`）及 `data.missing_fields`，由前端弹窗收集后重提。

### 4.8 创建需求（`story`）

1. **获取创建元数据与必填字段**：
   - `GET /open_api/{project_key}/work_item/story/meta`
   - **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
   - **「本来技术」空间实测返回 40 个字段，其中 9 个必填**：

     | `field_key` | 字段名 | 字段类型 |
     | --- | --- | --- |
     | `name` | 需求名称 | `text` |
     | `priority` | 优先级 | `select` |
     | `field_8eb749` | 敏捷团队 | `multi_select` |
     | `field_817440` | 需求对接人 | `text` |
     | `field_d9de1b` | 迭代 | `work_item_related_select` |
     | `field_455785` | 团队里程碑 | `work_item_related_multi_select` |
     | `field_b6b7b2` | 业务模块 | `select` |
     | `field_2dd744` | 需求部门 | `select` |
     | `field_99013e` | 产品故事点 | `number` |

     > 所有下拉字段的可选值均可从该接口返回字段的 `options` 中读取。

2. **创建工作项**：
   - `POST /open_api/{project_key}/work_item/create`
   - **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
   - **Body**：
     ```json
     {
       "work_item_type_key": "story",
       "name": "需求标题",
       "field_value_pairs": [
         { "field_key": "priority", "field_value": { "value": "..." } },
         { "field_key": "description", "field_value": "需求描述" }
       ]
     }
     ```

### 4.9 评论回写

- **Endpoint**：`POST /open_api/{project_key}/work_item/{work_item_type_key}/{work_item_id}/comment/create`
- **Headers**：`X-PLUGIN-TOKEN` + `X-USER-KEY`
- **Body**：`{"content": "评论内容"}`

---

## 5. CodeOPC 现有代码对照与待补齐项

### 5.1 已有模块

- 后端服务与路由：[service.go](../server/internal/integrations/pm/service.go)、[handlers.go](../server/internal/integrations/pm/handlers.go)、[feishu_oauth.go](../server/internal/integrations/pm/feishu_oauth.go)
- 飞书项目适配器：[client.go](../server/internal/integrations/pm/feishuproject/client.go)、[provider.go](../server/internal/integrations/pm/feishuproject/provider.go)
- 前端 Hooks 与视图：[queries.ts](../packages/core/pm-sync/queries.ts)、[pm-project-sync-tab.tsx](../packages/views/pm-sync/pm-project-sync-tab.tsx)、[pm-user-binding-section.tsx](../packages/views/pm-sync/pm-user-binding-section.tsx)、[pm-workflow-panel.tsx](../packages/views/pm-sync/pm-workflow-panel.tsx)

### 5.2 待补齐能力（后续迭代）

1. **空间下按项目/范围筛选同步**：目前按整个 `project_key` 全量分页拉取（「本来技术」全空间有 3.8 万+ 条工作项），后续需支持选择工作项类型（`story`/`issue`/`sub_task`）、按迭代/项目表单/我负责的条件过滤同步。
2. **补拉工作流节点**：在同步需求或打开需求详情时调用 `/workflow/query`，将 `workflow_nodes` 与 `connections` 持久化到 `pm_issue_workflow_node`，驱动前端 DAG 工作流面板。
3. **支持创建需求**：在 `PMProvider` 中封装 `GetWorkItemMeta`（`/work_item/story/meta`）与 `CreateWorkItem`（`/work_item/create`），支持从 CodeOPC 界面或 Agent 创建飞书需求。
