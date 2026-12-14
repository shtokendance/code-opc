import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { pmKeys, type PMProviderDescriptor } from "@multica/core/pm-sync";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { ExternalIntegrationsTab } from "./external-integrations-tab";
import { FeishuProjectDetail } from "./feishu-project-detail";

const mocks = vi.hoisted(() => ({
  userId: "user-1",
  role: "admin" as "owner" | "admin" | "member" | "guest",
  userBound: false,
  oauthConfigured: true,
  appId: "cli_a1234567890abcd",
  hasAppSecret: true,
  apiRequest: vi.fn(),
  listMembers: vi.fn(),
  openExternal: vi.fn(),
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
}));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    request: mocks.apiRequest,
    listMembers: mocks.listMembers,
    listProjects: vi.fn().mockResolvedValue({ projects: [] }),
    getBaseUrl: vi.fn(() => ""),
  },
}));

vi.mock("@multica/core/auth", () => {
  const getState = () => ({ user: { id: mocks.userId, name: "测试用户" } });
  const useAuthStore = ((selector: (s: ReturnType<typeof getState>) => unknown) =>
    selector(getState())) as unknown as {
    <T>(selector: (s: ReturnType<typeof getState>) => T): T;
    getState: typeof getState;
  };
  useAuthStore.getState = getState;
  return { useAuthStore };
});

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "ws-1", name: "本来技术", slug: "benlai" }),
}));

vi.mock("../platform", () => ({
  openExternal: mocks.openExternal,
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}));

const descriptor: PMProviderDescriptor = {
  id: "feishu_project",
  name: "飞书项目",
  description: "将飞书项目的需求、缺陷与工作流导入到 CodeOPC 并保持同步。",
  category: "task_management",
  status: "available",
  space_label: "飞书项目空间",
  auth_mode: "plugin_user_key",
  supports_user_oauth: true,
  credential_fields: [],
  capabilities: {
    supports_dag: true,
    supports_state_machine: true,
    supports_webhook: true,
    requires_dynamic_form: true,
    supports_comments: true,
    supports_bidirectional_status: true,
    supports_create_work_item: true,
    supports_file_import: false,
    auth_mode: "plugin_user_key",
  },
};

function makeNavigation(search = "tab=external-integrations&provider=feishu_project"): NavigationAdapter {
  return {
    push: mocks.push,
    replace: mocks.replace,
    back: mocks.back,
    pathname: "/benlai/settings",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (path) => path,
  };
}

function setupDefaultResponses() {
  mocks.listMembers.mockImplementation(async () => [
    {
      id: "m-owner",
      workspace_id: "ws-1",
      user_id: "user-owner",
      name: "超级管理员",
      email: "owner@example.com",
      role: "owner",
    },
    {
      id: "m-current",
      workspace_id: "ws-1",
      user_id: mocks.userId,
      name: "测试用户",
      email: "user@example.com",
      role: mocks.role,
    },
  ]);

  mocks.apiRequest.mockImplementation(async (url: string, init?: RequestInit) => {
    if (url === "/api/pm/providers") {
      return [descriptor];
    }
    if (url.startsWith("/api/pm/overview")) {
      return {
        provider: "feishu_project",
        oauth_configured: mocks.oauthConfigured,
        has_connection: true,
        default_connection_id: "conn-1",
        user_bound: mocks.userBound,
        user_key: mocks.userBound ? "7403191982325088259" : undefined,
        remote_projects: [{ key: "proj-1", name: "核心项目" }],
      };
    }
    if (url === "/api/pm/connections") {
      return [
        {
          id: "conn-1",
          provider: "feishu_project",
          name: "飞书项目",
          base_url: "https://project.feishu.cn",
          plugin_id: "MII_6B0D1234564D21",
          has_secret: true,
          app_id: mocks.appId,
          has_app_secret: mocks.hasAppSecret,
          status: "active",
          webhook_url: "https://example.com/api/webhooks/pm/feishu_project/conn-1",
          created_at: "2026-12-01T00:00:00Z",
          updated_at: "2026-12-01T00:00:00Z",
        },
      ];
    }
    if (url === "/api/pm/project-syncs") {
      return [
        {
          id: "sync-1",
          connection_id: "conn-1",
          connection_name: "飞书项目",
          provider: "feishu_project",
          target_workspace_id: "ws-1",
          target_workspace_name: "本来技术",
          target_workspace_slug: "benlai",
          external_project_key: "proj-1",
          external_project_name: "核心项目",
          sync_direction: "bidirectional",
          work_item_types: ["story", "issue"],
          workflow_mode_by_type: {},
          status_mapping: {},
          owner_role_mapping: {},
          member_mapping: { overrides: {}, unmatched_policy: "unassigned" },
          scope_filter: { only_open: false },
          sync_options: {
            sync_comments: true,
            workflow_fetch_mode: "lazy",
            conflict_policy: "feishu_wins",
            allow_dag_transition: true,
            sync_agent_runs: true,
            sync_create_remote: true,
            sync_delete_remote: true,
          },
          field_mapping: {},
          sync_actor_user_id: "user-owner",
          sync_actor_name: "超级管理员",
          sync_cursor: "1",
          last_synced_at: "2026-12-10T00:00:00Z",
          last_sync_error: "",
          sync_enabled: true,
          synced_issues_count: 12,
          failed_issues_count: 0,
        },
      ];
    }
    if (url === "/api/pm/imports") {
      return [
        {
          id: "job-1",
          workspace_id: "ws-1",
          connection_id: "conn-1",
          project_sync_id: "sync-1",
          project_id: "",
          source_type: "sync_full",
          status: "running",
          total_count: 100,
          processed_count: 40,
          created_count: 20,
          updated_count: 20,
          failed_count: 0,
          error_summary: "",
          error_samples: [],
          filter_config: {},
          created_at: "2026-12-10T00:00:00Z",
          updated_at: "2026-12-10T00:00:00Z",
        },
      ];
    }
    if (url.startsWith("/api/pm/user-binding") && init?.method === "PUT") {
      mocks.userBound = true;
      return {
        bound: true,
        binding: {
          id: "ub-1",
          user_id: mocks.userId,
          provider: "feishu_project",
          external_user_id: "7403191982325088259",
          external_meta: { name: "测试用户" },
          bind_source: "manual",
          updated_at: "2026-12-10T00:00:00Z",
        },
      };
    }
    if (url.startsWith("/api/pm/user-binding") && init?.method === "DELETE") {
      mocks.userBound = false;
      return undefined;
    }
    if (url.startsWith("/api/pm/user-binding")) {
      if (!mocks.userBound) {
        return { bound: false };
      }
      return {
        bound: true,
        binding: {
          id: "ub-1",
          user_id: mocks.userId,
          provider: "feishu_project",
          external_user_id: "7403191982325088259",
          external_meta: { name: "测试用户" },
          bind_source: "oauth",
          updated_at: "2026-12-10T00:00:00Z",
        },
      };
    }
    if (url === "/api/pm/feishu-oauth/start") {
      return { auth_url: "https://accounts.feishu.cn/open-apis/authen/v1/authorize?state=abc" };
    }
    return [];
  });
}

function renderDetail(
  nav = makeNavigation(),
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  const res = renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={nav}>
        <FeishuProjectDetail
          wsId="ws-1"
          descriptor={descriptor}
          onBack={vi.fn()}
          onConfigureSpace={vi.fn()}
          onNewSync={vi.fn()}
          onEditSync={vi.fn()}
        />
      </NavigationProvider>
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
  return { ...res, qc };
}

function renderTab(search: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={makeNavigation(search)}>
        <ExternalIntegrationsTab />
      </NavigationProvider>
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
}

describe("FeishuProjectDetail", () => {
  beforeEach(() => {
    mocks.userId = "user-1";
    mocks.role = "admin";
    mocks.userBound = false;
    mocks.oauthConfigured = true;
    mocks.appId = "cli_a1234567890abcd";
    mocks.hasAppSecret = true;
    setupDefaultResponses();
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders Feishu App Configuration (1.) before Feishu Project Connection (2.) and Personal Identity (3.)", async () => {
    renderDetail();

    const appTitle = await screen.findByText("1. 飞书应用配置（选填）");
    const projectTitle = await screen.findByText("2. 飞书项目连接");
    const identityTitle = await screen.findByText("3. 我的飞书项目身份");

    expect(
      Boolean(appTitle.compareDocumentPosition(projectTitle) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
    expect(
      Boolean(projectTitle.compareDocumentPosition(identityTitle) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
  });

  it("shows management controls without read-only notice for workspace admins", async () => {
    mocks.role = "admin";
    mocks.userBound = true;
    renderDetail();

    expect(await screen.findByRole("button", { name: "编辑应用" })).toBeEnabled();
    expect(await screen.findByRole("button", { name: "刷新" })).toBeEnabled();
    expect(screen.queryByText("你只能查看此页")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "绑定新实例" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "测试" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "继续配置" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "新建同步" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "立即同步" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "补导历史" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "删除" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "导入" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "取消" })).toBeEnabled();
    expect(screen.getAllByRole("button", { name: "编辑" })).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "解绑" })).toHaveLength(2);
  });

  it("puts external integration into read-only view for normal members while keeping personal identity binding interactive", async () => {
    const user = userEvent.setup();
    mocks.role = "member";
    mocks.userBound = false;
    renderDetail();

    expect(await screen.findByText("你只能查看此页")).toBeInTheDocument();
    expect(screen.getByText(/只有所有者和管理员可以修改这些设置/)).toBeInTheDocument();

    // Connection details, pipeline rows, import progress, open link, and sync logs remain viewable.
    expect(await screen.findByText(/核心项目（story、issue）/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "本来技术" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "打开工作区" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "同步日志" })).toBeEnabled();
    expect(await screen.findByText(/40 \/ 100/)).toBeInTheDocument();

    // All non-identity admin controls are omitted.
    for (const label of [
      "配置应用",
      "编辑应用",
      "绑定实例",
      "绑定新实例",
      "测试",
      "编辑",
      "解绑",
      "配置同步",
      "继续配置",
      "新建同步",
      "立即同步",
      "补导历史",
      "删除",
      "导入",
      "取消",
    ]) {
      expect(screen.queryByRole("button", { name: label })).not.toBeInTheDocument();
    }

    // Personal identity binding stays interactive for normal members.
    const identityTitle = screen.getByText("3. 我的飞书项目身份");
    const identityCard = identityTitle.closest("div")?.parentElement as HTMLElement;
    const oauthBtn = within(identityCard).getByRole("button", { name: "飞书登录绑定" });
    expect(oauthBtn).toBeEnabled();
    await user.click(oauthBtn);
    await waitFor(() =>
      expect(mocks.apiRequest).toHaveBeenCalledWith("/api/pm/feishu-oauth/start"),
    );
    expect(mocks.openExternal).toHaveBeenCalled();

    await user.click(within(identityCard).getByRole("button", { name: "手动填写" }));
    await user.type(within(identityCard).getByRole("textbox"), "7403191982325088259");
    await user.click(within(identityCard).getByRole("button", { name: "验证并绑定" }));
    await waitFor(() =>
      expect(mocks.apiRequest).toHaveBeenCalledWith(
        "/api/pm/user-binding",
        expect.objectContaining({ method: "PUT" }),
      ),
    );

    // Once bound, member can still refresh or unbind their own personal identity.
    expect(await within(identityCard).findByRole("button", { name: "刷新" })).toBeEnabled();
    expect(within(identityCard).getByRole("button", { name: "解绑" })).toBeEnabled();
  });

  it("blocks direct URL access to PMSyncWizard for normal members and keeps it accessible for admins", async () => {
    mocks.role = "member";
    renderTab("tab=external-integrations&provider=feishu_project&view=new-sync");

    expect(await screen.findByText("你只能查看此页")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "下一步" })).not.toBeInTheDocument();

    cleanup();
    mocks.role = "admin";
    renderTab("tab=external-integrations&provider=feishu_project&view=new-sync");

    expect(await screen.findByRole("button", { name: "下一步" })).toBeInTheDocument();
    expect(screen.queryByText("你只能查看此页")).not.toBeInTheDocument();
  });

  it("disables OAuth bind button with guidance when App ID/Secret is unconfigured while keeping manual user_key bind enabled", async () => {
    mocks.oauthConfigured = false;
    mocks.appId = "";
    mocks.hasAppSecret = false;
    mocks.userBound = false;
    const user = userEvent.setup();
    renderDetail();

    const identityTitle = await screen.findByText("3. 我的飞书项目身份");
    const identityCard = identityTitle.closest("div")?.parentElement as HTMLElement;

    const oauthBtn = await within(identityCard).findByRole("button", { name: "飞书登录绑定" });
    expect(oauthBtn).toBeDisabled();
    expect(
      within(identityCard).getByText(
        "未配置飞书应用（App ID / App Secret），暂不可使用飞书登录绑定，请先配置飞书应用或手动填写 19 位 user_key。",
      ),
    ).toBeInTheDocument();

    await user.click(oauthBtn);
    expect(mocks.apiRequest).not.toHaveBeenCalledWith("/api/pm/feishu-oauth/start");

    const manualBtn = within(identityCard).getByRole("button", { name: "手动填写" });
    expect(manualBtn).toBeEnabled();
    await user.click(manualBtn);
    await user.type(within(identityCard).getByRole("textbox"), "7403191982325088259");
    await user.click(within(identityCard).getByRole("button", { name: "验证并绑定" }));

    await waitFor(() =>
      expect(mocks.apiRequest).toHaveBeenCalledWith(
        "/api/pm/user-binding",
        expect.objectContaining({ method: "PUT" }),
      ),
    );
  });

  it("keeps OAuth bind button disabled even if overview.oauth_configured is true when active connection lacks App ID/Secret", async () => {
    mocks.oauthConfigured = true;
    mocks.appId = "";
    mocks.hasAppSecret = false;
    mocks.userBound = false;
    renderDetail();

    const identityTitle = await screen.findByText("3. 我的飞书项目身份");
    const identityCard = identityTitle.closest("div")?.parentElement as HTMLElement;

    const oauthBtn = await within(identityCard).findByRole("button", { name: "飞书登录绑定" });
    expect(oauthBtn).toBeDisabled();
    expect(
      within(identityCard).getByText(
        "未配置飞书应用（App ID / App Secret），暂不可使用飞书登录绑定，请先配置飞书应用或手动填写 19 位 user_key。",
      ),
    ).toBeInTheDocument();
  });

  it("refreshes project sync counts and timestamp automatically when an import job completes", async () => {
    mocks.role = "admin";
    mocks.userBound = true;
    let jobStatus: "running" | "completed" = "running";
    let syncedCount = 0;
    let lastSyncedAt = "2026-12-14T08:57:41Z";

    const baseImpl = mocks.apiRequest.getMockImplementation()!;
    mocks.apiRequest.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === "/api/pm/project-syncs") {
        const rows = (await baseImpl(url, init)) as Array<Record<string, unknown>>;
        return rows.map((row) => ({
          ...row,
          synced_issues_count: syncedCount,
          last_synced_at: lastSyncedAt,
        }));
      }
      if (url === "/api/pm/imports") {
        const jobs = (await baseImpl(url, init)) as Array<Record<string, unknown>>;
        return jobs.map((job) => ({
          ...job,
          status: jobStatus,
          ...(jobStatus === "completed" ? { processed_count: 100, finished_at: lastSyncedAt } : {}),
        }));
      }
      return baseImpl(url, init);
    });

    const { qc } = renderDetail();

    expect(await screen.findByText(/已同步 0 条/)).toBeInTheDocument();
    expect(screen.getByText(/正在导入历史工作项/)).toBeInTheDocument();

    jobStatus = "completed";
    syncedCount = 2050;
    lastSyncedAt = "2026-12-14T09:01:56Z";

    await qc.refetchQueries({ queryKey: pmKeys.imports("ws-1") });

    expect(await screen.findByText(/已同步 2050 条/)).toBeInTheDocument();
    expect(screen.queryByText(/正在导入历史工作项/)).not.toBeInTheDocument();
    const expectedTime = new Date(lastSyncedAt).toLocaleString();
    expect(screen.getByText((text) => text.includes(`上次同步 ${expectedTime}`))).toBeInTheDocument();
  });
});
