# CodeOPC 原生桌面端升级合并指南

> 完整的企业级升级与合并规范见仓库根目录：[UPGRADE.md](../../UPGRADE.md)。

---

## 升级核心速记

1. **拉取 `code-opc` 最新 `release`**：`git fetch origin release && git checkout release && git pull origin release`
2. **基于 `release` 切出升级分支**：`git checkout -B feature/desktop-embedded-daemon release`
3. **拉取上游并先读代码再合并（以 `code-opc` 为主，不自动提交）**：`git fetch upstream --tags --prune && git log --oneline release..<target> && git merge --no-commit --no-ff <target>`
4. **6 大关键检查**：
   - `server/cmd/multica/` 新代码收拢到 `server/pkg/multicacli/`，保留 `main.go` 薄入口与 `codeopc` 命令配置。
   - `server/internal/daemon/` 保持 `RunEmbedded` 纯内嵌模式与 `WithPreloadedIssueContext` / `formatPreloadedIssueBlock`。
   - **彻底清理 Multica 相关内容**：扫描并替换合入改动中的品牌文案、CLI 命令、Prompt、`CODEOPC_*` 环境变量、配置目录及 `CodeOPC` 产物名。
   - `apps/desktop/src/preload/index.d.ts` 变更同步到 `apps/desktop/src/renderer/src/platform/wails-desktop-api.ts`。
   - 同步更新 `apps/desktop/package.json`、`app.go`、`daemon_service.go` 版本号并保持 `LaunchedBy: "desktop"`。
   - 逐版本理解并核对双方数据库 migration（`server/migrations/` 与 `server/internal/integrations/pm/schema.go`），一点点合并并保持幂等、最大兼容；同步检查飞书同步、企业 MCP 等自研模块兼容性。
5. **验证与打包**：服务端 `go test` / `go build`、根目录 `pnpm typecheck && pnpm lint && pnpm test`、`apps/desktop` `go test -v .` 与 `pnpm package:mac:test`（或 `pnpm package:all-native`）。
6. **推送与合流**：`git push -u origin feature/desktop-embedded-daemon` 后在 `shtokendance/code-opc` 提 PR 合入 `release`。
