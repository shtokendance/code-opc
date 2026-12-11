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
   │  2. 从当前工作区 pm_connection 解密读取插件凭证，换取 X-PLUGIN-TOKEN (type=1)
   │  3. 从 pm_user_binding 读取当前用户绑定的 X-USER-KEY
   │  4. 携带 X-PLUGIN-TOKEN + X-USER-KEY 请求飞书项目 OpenAPI
   ▼
https://project.feishu.cn/open_api/...
```

> **凭证归属原则**：飞书项目插件凭证（`MII_...`）由每个工作区在「设置 → 外部应用集成 → 飞书项目」中自行绑定，加密存储于 `pm_connection.config_encrypted`；服务端环境变量**不再配置** `FEISHU_PROJECT_*`，仅保留飞书开放平台 OAuth 应用凭证用于「飞书登录绑定」。

### 1.2 双凭证鉴权与强约束

- **双凭证缺一不可**：
  - `X-PLUGIN-TOKEN`：服务端用当前工作区绑定的插件凭证换取（`type: 1`）。
  - `X-USER-KEY`：当前操作人绑定在 `pm_user_binding` 的飞书项目 19 位数字 `user_key`。除换票（`authen/plugin_token`）和查人（`user/query`）外，几乎所有空间、工作项、工作流接口不带 `X-USER-KEY` 都会返回 `HTTP 400 / err_code: 20039`（`Plugin Token Must Have User Key`）。
- **未绑定禁止操作**：
  - 工作区未绑定实例时，不能拉取空间或配置同步；用户未绑定 `user_key` 时，不允许拉取可同步空间列表、添加同步项目、触发同步、或推进工作流。
  - 后台定时同步使用链路指定的 `sync_actor_user_id` 的已绑定 `user_key`；执行人解绑时自动暂停该链路并记录 `last_sync_error`。
- **`plugin_token` 的 `type` 枚举差异**：
  - `type: 0`（`AccessTokenTypePlugin`，标准安装型插件）：仅返回该标准插件已正式发布并安装在空间内的列表；对虚拟/纯 OpenAPI 插件，`/open_api/projects` 会返回空数组 `[]`。
  - `type: 1`（`AccessTokenTypeVirtualPlugin`，虚拟插件 / OpenAPI 插件）：当前 `MII_*` 插件凭证必须使用 `type: 1`，实测可正常返回有权限的空间列表、详情与工作流。

---

## 2. 服务端配置与部署

### 2.1 环境变量说明

| 变量名 | 必填 | 用途 |
| --- | --- | --- |
| `FEISHU_OAUTH_APP_ID` | 否（兜底） | 飞书开放平台应用 App ID（`cli_...`）。也可在工作区「绑定飞书项目实例」弹窗中按工作区配置，工作区配置优先于环境变量 |
| `FEISHU_OAUTH_APP_SECRET` | 否（兜底） | 飞书开放平台应用 App Secret。与工作区 App ID 配套使用，加密存储 |
| `CODEOPC_PM_SECRET_KEY` | 生产建议配置 | 加密工作区 PM 实例凭证（Plugin Secret / Webhook Secret）的密钥 |

> 飞书项目插件 ID / Secret（`MII_...`）、服务地址与 Webhook Secret 均在产品界面按工作区绑定，不再通过服务端环境变量配置。

### 2.2 Docker Compose 透传示例（以测试服 `/data/aiwork-bl-new` 为例）

在 `03-business.env` 中填写：

```env
FEISHU_OAUTH_APP_ID=<FEISHU_OAUTH_APP_ID>
FEISHU_OAUTH_APP_SECRET=<FEISHU_OAUTH_APP_SECRET>
```

在 `03-docker-compose.business.yml` 的 `code-opc-backend.environment` 中透传：

```yaml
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

### 5.2 本次迭代已补齐与后续规划

**已完成（v2）**：
1. **Provider 化统一架构**：`PMProvider` 增加 `Descriptor()`（含凭证表单 Schema 与能力声明），目录页、详情页、5 步同步向导均由 Provider 描述符驱动。
2. **按范围筛选同步与条数预估**：支持选择工作项类型（`story`/`issue` 等）、更新时间范围、仅未完成，并通过 `work_item/filter`（`page_size=1`）读取 `pagination.total` 实时预估条数。
3. **异步历史导入与补导**：新增 `pm_import_job` 与后台 Worker（5 req/s 限流、游标断点、取消、单条错误隔离）。
4. **人员按绑定自动匹配 + 链路级手动兜底**：从 `flow_roles` 读取角色定义，优先按 `pm_user_binding` 匹配负责人，未绑定可留空或指定默认执行人。

**后续规划（Phase 2 / 3）**：
1. **详情页 DAG 懒加载**：打开 Issue 详情时按需调用 `/workflow/query` 或 `work_item/{type}/query`（`need_workflow=true`）刷新 `pm_workflow_node`。
2. **支持创建需求**：封装 `work_item/{type}/meta` 与 `work_item/create`，支持从 CodeOPC 界面或 Agent 创建飞书需求。
3. **Excel / CSV 离线导入**：支持上传飞书项目导出的表格并保留外部工作项 ID 去重。
