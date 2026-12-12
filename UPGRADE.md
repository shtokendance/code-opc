# CodeOPC 上游版本升级与合并指南

本文档专门为 `code-opc` 仓库定制，详细说明如何基于企业分支 `origin/release` 拉取 `code-opc` 最新代码、切出 `feature/desktop-embedded-daemon` 升级分支，并在**彻底理解代码且以 `code-opc` 为主**的前提下合并上游 `multica-ai/multica` 的新版本改动，同时确保全面去除 `code-opc` 中的任何 Multica 相关残留。

---

## 一、核心宗旨与合并边界

### 合并总原则：以 `code-opc` 为主，先理解代码再合并

- **严禁盲目覆盖**：禁止使用 `git merge -X theirs`、`git checkout --theirs` 直接以官方上游覆盖本地文件，也禁止不看代码机械执行 `--ours` 而漏掉上游安全修复或接口变更。
- **先理解、后合并**：执行合并前必须先通读 `release..<target>` 的提交历史与差异摘要，理解上游每个关键改动的真实意图；遇到冲突或耦合逻辑时，逐个对照三方差异（共同祖先 base / 我方 `code-opc` / 上游 `upstream`），在保留 `code-opc` 架构和企业定制能力的基础上融合上游有益改动。
- **重视无冲突语义变更**：即使 Git 自动合并没有报文本冲突，也必须重点审查函数签名、事件载荷结构、Preload IPC、环境变量、Agent Prompt 及数据库迁移序号，防止“文本无冲突但运行崩溃/行为回退”。

### 必须守住的 5 项 `code-opc` 核心边界

1. **去外部全局 CLI 依赖 + 收拢内嵌 `codeopc` CLI**
   - 不依赖系统全局安装外部 CLI 二进制程序。
   - 上游 `server/cmd/multica/` 下的 CLI 实现统一收归到 `server/pkg/multicacli/`，`server/cmd/multica/main.go` 仅保留调用 `multicacli.Execute(...)` 的薄入口，并在 `server/pkg/multicacli/root.go` 中保留 `ApplyTaskEnvFileOverlay()` 与 `Use: "codeopc"`。
2. **Daemon 纯内存嵌入模式**
   - 通过 `server/pkg/embeddeddaemon/` 的 `RunEmbedded` 与 `HealthSnapshot` 在桌面进程内运行，不绑定本地固定 HTTP `/health` 端口，消除端口冲突与多开问题。
   - 保留 `WithPreloadedIssueContext` 与 `formatPreloadedIssueBlock`：任务详情与讨论历史由桌面端 Go 进程预加载，状态变更与评论回写由桌面端托管，内嵌 `codeopc` CLI 仅通过任务环境注入供智能体执行平台动作使用。
3. **Wails 原生桌面壳**
   - 桌面端已采用 Wails（Go 原生壳 + WebView）替代 Electron，所有前端桥接方法统一在 `apps/desktop/src/renderer/src/platform/wails-desktop-api.ts` 中维护。
4. **全面去 Multica 化**
   - 严禁在 `code-opc` 中残留或重新引入任何用户可见或运行期的 Multica 相关品牌名称、多语言文案、CLI 命令、环境变量、配置路径、域名、打包产物名与标识。
5. **保护 `code-opc` 企业定制模块**
   - 包括但不限于：内置 `codeopc` MCP Server 与原生工具、企业 MCP 鉴权与请求头、飞书项目双向同步（`server/internal/integrations/pm/`、`packages/core/pm-sync/`、`packages/views/pm-sync/`）、内置浏览器自动化、多环境桌面端构建配置（`apps/desktop/config/endpoints.prod.json`、`apps/desktop/config/endpoints.test.json`、`apps/desktop/scripts/build-macos.sh`、`apps/desktop/scripts/build-windows.sh`）等，合并冲突时一律以 `code-opc` 实现为主。

---

## 二、Git 双 Remote 架构配置

本仓库采用企业双远程源架构：

| Remote 名称 | 远程地址 | 用途 |
|---|---|---|
| **`origin`** | `https://github.com/shtokendance/code-opc.git` | **企业私有主源**：日常开发、维护 `release` 主发布分支、推送升级分支 `feature/desktop-embedded-daemon`、PR 评审与打 Tag 发布 |
| **`upstream`** | `https://github.com/multica-ai/multica.git` | **官方开源上游**：只读源，仅用于 `fetch` 上游最新提交与 Release 标签 |

### 验证远程源配置
在仓库根目录执行（`origin` / `upstream` 也兼容对应的 `git@github.com:...` SSH 地址）：
```bash
git remote -v
```
若缺少 `upstream`，可执行：
```bash
git remote add upstream https://github.com/multica-ai/multica.git
```

---

## 三、标准版本升级步骤

### 步骤 1：确认工作区干净，并从 `origin/release` 拉取 `code-opc` 最新代码

> **重要前提**：必须从企业主发布分支 `release` 出发升级，确保合并基线包含 `code-opc` 最新的已发布功能与修复。

```bash
git status
git fetch origin release
git checkout release
git pull origin release
```

### 步骤 2：基于最新 `release` 切出升级分支 `feature/desktop-embedded-daemon`

> **重要原则**：永远不要直接在 `release` 分支上 `merge` 上游代码，统一在 `feature/desktop-embedded-daemon` 上完成合并、理解、去 Multica 化与全量验证。

```bash
# 首次创建或重置对齐到最新的 release
git checkout -B feature/desktop-embedded-daemon release
```

### 步骤 3：从 `upstream` 拉取官方最新代码与 Release Tags，并先预览理解改动

```bash
git fetch upstream --tags --prune

# 查看官方最新 Release 标签
git tag --sort=-v:refname | head -n 10

# 将 <target> 替换为目标上游 Tag（例如 v0.13.42）或 upstream/main
# 先通读提交列表和文件变更统计，理解上游此次改动的设计意图与影响面
git log --oneline release..<target>
git diff --stat release..<target>
```

对重点模块的提交可通过 `git show <commit>` 或 `git diff release..<target> -- <path>` 先行阅读，确认与 `code-opc` 定制模块的交互边界后再执行合并。

### 步骤 4：在 `feature/desktop-embedded-daemon` 上执行合并（暂不自动提交）

```bash
git merge --no-commit --no-ff <target>
```
> **为什么必须加 `--no-commit`**：即使合并过程中没有发生文本冲突，也能确保在最终生成提交前，强制执行第 4 节的 6 大检查点与“去 Multica 化”全局扫描。

---

## 四、冲突解决原则与 6 大必查检查点

### 冲突排查命令

```bash
# 1. 列出当前存在冲突的文件
git status --short
git diff --name-only --diff-filter=U

# 2. 查看上游在关键敏感目录中的变动概览
git diff --stat release..<target> -- \
  server/cmd/multica/ \
  server/internal/daemon/ \
  server/internal/migrations/ \
  apps/desktop/src/preload/ \
  apps/desktop/src/renderer/src/
```

解决冲突时请坚持：**以 `code-opc` 现有逻辑为骨架，读懂上游改动要解决的问题后再精准合入对应变更**，不要整文件二选一覆盖。

---

### 检查点 1：CLI 代码归拢（`server/cmd/multica/` → `server/pkg/multicacli/`）

- 检查 `server/cmd/multica/` 下是否有上游新增的 `.go` 文件：
  - 若有，迁移至 `server/pkg/multicacli/` 并将包声明改为 `package multicacli`：
    ```bash
    mv server/cmd/multica/<new_file>.go server/pkg/multicacli/
    sed -i '' '1s/^package main$/package multicacli/' server/pkg/multicacli/<new_file>.go
    ```
  - 若 `server/cmd/multica/main.go` 中新增了子命令注册（例如 `rootCmd.AddCommand(...)`），同步迁移到 `server/pkg/multicacli/root.go`，保持 `server/cmd/multica/main.go` 仅作调用 `multicacli.Execute(...)` 的薄入口。
- 检查 `server/pkg/multicacli/root.go`：确保 `Use: "codeopc"`、应用简介、`ApplyTaskEnvFileOverlay()` 以及各类 `codeopc` 命名均未被上游改回。

### 检查点 2：Daemon 纯内嵌模式与 Prompt 审查

- **`server/internal/daemon/daemon.go` 与 `server/internal/daemon/health.go`**：
  - 保留 `RunEmbedded(ctx)`、`HealthSnapshot` 与 `WithPreloadedIssueContext`，不得恢复阻塞/固定本地 HTTP 端口或引入外部 CLI 依赖。
- **`server/internal/daemon/prompt.go`、`server/internal/daemon/execenv/`、`server/internal/service/builtin_skills/`**：
  - 保留 `formatPreloadedIssueBlock` 以及“任务与评论预加载 + 桌面端托管状态/评论流转 + 仅通过任务环境使用内嵌 `codeopc` CLI”的提示词策略。
  - 若上游在这些文件中新增提示词或内置技能，必须审查并将其中涉及的命令与名称全部改为 `codeopc`。

### 检查点 3：彻底清理 `code-opc` 中的 Multica 相关内容（强制必做）

每次合并上游后，必须对本次合入和修改的文件做全局关键词扫描：

```bash
# 处于 --no-commit 合并状态（未提交）时，扫描暂存区与工作区改动文件：
git diff --cached --name-only | xargs grep -inE "multica|MULTICA_" || true

# 提交后也可基于 release 再次复核完整差异范围：
git diff --name-only release..HEAD | xargs grep -inE "multica|MULTICA_" || true
```

以下 5 类位置如发现新增或回潮的 `multica` / `MULTICA_` 引用，必须逐项改写为 `CodeOPC` / `CODEOPC_` / `codeopc` 或直接移除：

1. **品牌名称、文档与多语言 UI 文案**：
   - `packages/views/locales/`、`apps/web/`、`apps/desktop/`、`apps/docs/`、`README*.md`、错误提示、邮件/通知模板、上游 Changelog 或官网外链 → 全部替换为 `CodeOPC` 或删除。
2. **CLI 命令、Prompt 与内置技能**：
   - 所有命令示例与提示词统一使用 `codeopc`，不允许向智能体或用户暴露 `multica` CLI。
3. **环境变量与本地配置目录**：
   - 环境变量统一使用 `CODEOPC_*` 替代 `MULTICA_*`。
   - 配置目录统一使用 `~/.codeopc`；仅保留 `apps/desktop/config_dir.go` 中一次性从旧目录迁移的兼容逻辑，严禁新增写入 `.multica` 的代码或配置文件目录。
4. **桌面端标识与打包产物**：
   - 应用名、Bundle ID、协议头与打包产物名统一保持 `CodeOPC`、`ai.codeopc.desktop`、`codeopc://`、`CodeOPC.app`、`CodeOPC-<version>-arm64.dmg`、`CodeOPC-<version>-arm64.zip`、`CodeOPC-<version>-win-x64.zip`，**绝不允许**出现 `Multica-*` 产物名。
5. **运行期标识与构建配置**：
   - HTTP 请求头、Team ID、内置 MCP 服务名统一保持 `codeopc`，同时复核 `.env.example`、`Makefile` 及打包/发布脚本未被上游还原。

> **关于底层历史编译路径的识别边界**：当前 Go module（`github.com/multica-ai/multica`）、pnpm workspace scope（`@multica/*`）以及 Go 包目录（`server/cmd/multica/`、`server/pkg/multicacli/`）属于历史遗留的代码导入路径，常规上游版本升级时**不要**在合并过程中顺手做全局导入路径重命名，以免人为放大 diff 和冲突面；除此之外的所有新增目录、业务标识、文案、配置、环境变量与交付产物中严禁保留或引入任何 Multica 相关内容。若未来计划将上述底层模块路径也彻底移除，需单独开重构任务专项处理。

### 检查点 4：Preload API 与 Wails 桥接对齐（防页面卡死/白屏）

- 检查 Preload 接口变化：
  ```bash
  git diff release..<target> -- apps/desktop/src/preload/index.d.ts
  ```
- 若上游 Electron Preload 新增或修改了任何 IPC 方法（如 `window.updater.*`、`window.desktop*` 等），**必须**同步在 `apps/desktop/src/renderer/src/platform/wails-desktop-api.ts` 中补齐实现或安全的空兜底，否则前端调用 `undefined` 会导致工作区视图卸载，页面长期卡在“正在加载工作区...”。

### 检查点 5：版本号、更新标识与桌面端环境配置

- 将 `apps/desktop/package.json` 的 `version` 更新为本次计划发布的 CodeOPC 版本号。
- 同步核对以下文件中的版本与启动标识：
  - `apps/desktop/app.go` 中的 `appVersion`（`GetAppInfo().Version`）
  - `apps/desktop/daemon_service.go` 中的 `CLIVersion`
  - `server/pkg/embeddeddaemon/manager.go` 中的默认 `CLIVersion`
- **务必保持** `LaunchedBy: "desktop"`，防止前端误判为独立 CLI 并弹出无效更新卡片。
- 确认 `apps/desktop/config/endpoints.prod.json` 与 `apps/desktop/config/endpoints.test.json` 中的接口地址与平台地址未被上游覆盖。

### 检查点 6：数据库迁移与企业自研模块核对

#### 1. 逐版本核对双方迁移，一点点合并，确保最大兼容

上游与 `code-opc` 可能在同一基线上各自新增迁移，**禁止只对比文件名或盲目重编号覆盖**。必须逐个版本核对并理解双方的 migration，一点点进行合并：

1. **列出双方相对共同祖先的新增迁移并逐个阅读**：
   ```bash
   BASE=$(git merge-base release <target>)
   # 上游新增的迁移
   git diff --name-status "$BASE"..<target> -- server/migrations/
   # 我方新增的迁移
   git diff --name-status "$BASE"..release -- server/migrations/
   ```
2. **理解每个版本的真实意图与依赖顺序**：确认每个迁移建了哪些表/列/索引、回填了什么数据，以及后续迁移是否依赖它。若双方改动涉及同一张表、同一列或同一索引，需对照 SQL 合并为兼容双方的最终结构（例如一方加列、一方调整默认值或约束），不能因文件名不同就跳过语义核对。
3. **序号冲突处理以最大兼容为准，保证幂等与可重入**：
   - 迁移运行器以完整文件名（如 `685_docs`）作为 `schema_migrations` 的版本键，但 `migrations_lint_test.go` 要求 129 起数字前缀唯一，以便发布与运维按序号唯一定位变更。
   - 若双方占用了相同序号，仅对**确认尚未在任何环境执行过**的分支迁移按当前最高序号 + 1 重编号，并运行 `go test ./cmd/migrate ./internal/migrations` 校验。
   - **已在部署环境执行过的迁移不要轻易改名**：改名会被视为新迁移重复执行。确需调整时，必须让迁移 SQL 保持幂等（`IF NOT EXISTS` / `IF EXISTS`），或通过 `server/cmd/migrate/main.go` 中的 `upMigrationConditions` / `downMigrationConditions` 识别已应用的变更并安全跳过，防止重复建表/加列报错或破坏已有数据。
   - 当前 `release` 基线已存在历史重号 `685_docs` / `685_project_knowledge_base` 与 `686_doc_folder_pkey_index` / `686_project_knowledge_base_uniq_idx`，会导致 `TestMigrationNumericPrefixesAreUnique` 失败。验证时应区分该存量失败与本次新引入的重号；如需清理存量重号，须单独评估已部署库的 `schema_migrations` 兼容方案，不要在功能合并中顺手改名。

#### 2. 并发索引与条件跳过的特殊规则

- **并发索引独立成文件**：所有迁移创建的索引（含新表上的索引）必须使用 `CREATE [UNIQUE] INDEX CONCURRENTLY`，且每个并发索引单独占一个单语句迁移文件。
- **注册中断清理钩子**：在 `server/cmd/migrate/main.go` 的 `concurrentIndexCleanups`（up 方向）与 `concurrentDownIndexCleanups`（down 方向）中登记 `版本号 -> 索引名`，确保中断留下的 INVALID 索引在重试前被清理。
- **条件跳过的幂等性**：被条件跳过的迁移仍会写入 `schema_migrations`；后续引用这些对象的 DDL 必须使用 `IF EXISTS` / `IF NOT EXISTS`，并注明对象缺失时的恢复方式。

#### 3. 飞书项目（PM）独立迁移表

- 飞书项目同步的表结构不走 `server/migrations/`，而是维护在 `server/internal/integrations/pm/schema.go` 的 `pmMigrations` 列表中（独立记录于 `pm_schema_migrations` 表）。
- 合并或新增 PM 字段时，在 `pmMigrations` 末尾按 `version + 1` 追加迁移，DDL 使用 `CREATE TABLE IF NOT EXISTS`、`ADD COLUMN IF NOT EXISTS`、`CREATE INDEX IF NOT EXISTS` 保证可重复执行。

#### 4. 企业自研模块兼容性回归

- 逐一检查 `code-opc` 自研功能是否受上游重构影响：
  - 飞书项目双向同步：`server/internal/integrations/pm/`、`packages/core/pm-sync/`、`packages/views/pm-sync/`；
  - 企业 MCP、内置 `codeopc` MCP Server、浏览器自动化与 LLM/Header 透传逻辑。

---

## 五、验证与本地打包

完成上述检查点审查后，在 `feature/desktop-embedded-daemon` 分支上执行完整验证：

```bash
# 1. 服务端内嵌 Daemon、CLI、飞书集成与数据库迁移测试
cd server
go test ./pkg/embeddeddaemon/... ./pkg/multicacli/... ./internal/integrations/pm/...
go test ./cmd/migrate ./internal/migrations
go build -o /dev/null ./cmd/server

# 2. 仓库根目录前端类型检查、Lint 与单测
cd ..
pnpm typecheck
pnpm lint
pnpm test

# 3. 桌面端 Go 单测与原生打包验证
cd apps/desktop
go test -v .
# 测试环境 macOS 安装包（输出至 apps/desktop/dist/）
pnpm package:mac:test
# 或生产全平台安装包（输出至 apps/desktop/dist/releases/）
pnpm package:all-native
```

打包完成后，确认产出目录仅包含以下以 `CodeOPC` 命名的安装包（生产环境位于 `apps/desktop/dist/releases/`，测试环境位于 `apps/desktop/dist/`）：
- `CodeOPC.app`
- `CodeOPC-<version>-arm64.dmg`
- `CodeOPC-<version>-arm64.zip`
- `CodeOPC-<version>-win-x64.zip`

---

## 六、提交、合入 `release` 与打标发布

所有校验与本地打包通过后，推送升级分支并通过企业源完成合流：

```bash
# 1. 提交合并后的成果（若此前使用了 --no-commit）
git add -A
git commit -m "chore(upgrade): merge upstream <target> into code-opc"

# 2. 推送 feature/desktop-embedded-daemon 到企业私有源 origin
git push -u origin feature/desktop-embedded-daemon
```

随后按企业发布流程完成收尾：
1. 在 GitHub（`shtokendance/code-opc`）提 PR，将 `feature/desktop-embedded-daemon` 合入 `release` 分支；
2. 评审通过并合并后，本地切回 `release` 并同步：
   ```bash
   git checkout release
   git pull origin release
   ```
3. **打标注意避免 Tag 冲突**：`git fetch upstream --tags` 已把上游的旧/同格式 Tag 拉到本地，打企业发布 Tag 时应使用 CodeOPC 自己的版本号（切勿与上游已存在 Tag 同名冲突或覆盖上游 Tag），然后仅推送给 `origin`：
   ```bash
   git tag -a v<codeopc-version> -m "Release v<codeopc-version>"
   git push origin v<codeopc-version>
   ```

---

## 七、常见问题速查（FAQ）

- **Q: 升级后桌面端页面卡在“正在加载工作区...”？**
  **A**: 常见原因是上游在 `apps/desktop/src/preload/index.d.ts` 新增或修改了 IPC 方法，而 `apps/desktop/src/renderer/src/platform/wails-desktop-api.ts` 未同步实现。打开控制台查看报错并在 `wails-desktop-api.ts` 补齐对应方法或兜底即可。

- **Q: 升级后智能体列表显示“离线”？**
  **A**: 内嵌守护进程会自动上线本机运行时。若历史智能体仍绑定着旧的 `runtime_id` 或旧设备名，在智能体属性面板将其运行时重新切换为当前在线的本机运行时即可。

- **Q: 升级后 Prompt 或内置技能里重新出现了 `multica` CLI 或覆盖了预加载说明？**
  **A**: 重点复查 `server/internal/daemon/prompt.go`、`server/internal/daemon/execenv/` 与 `server/internal/service/builtin_skills/`，确保未被 `--theirs` 覆盖，并保持 `formatPreloadedIssueBlock` 与 `codeopc` CLI 说明。

- **Q: 升级后界面、报错文案或打包文件名中又出现了 `Multica`？**
  **A**: 回到第 4 节“检查点 3”重新执行关键词扫描，重点排查新合并进来的多语言 JSON、桌面端构建脚本、环境变量读取以及邮件/通知模板，全部替换为 `CodeOPC` / `CODEOPC_` / `codeopc`。
