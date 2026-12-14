import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { I18nProvider } from "@multica/core/i18n/react";
import type { PMProviderDescriptor } from "@multica/core/pm-sync";
import enCommon from "../locales/en/common.json";
import enSettings from "../locales/en/settings.json";

const mockRequest = vi.hoisted(() => vi.fn());
const mockListProjects = vi.hoisted(() => vi.fn());
const mockGetBaseUrl = vi.hoisted(() => vi.fn(() => ""));
const schemaDeferred = vi.hoisted(() => ({ promise: null as Promise<unknown> | null, resolve: null as ((v: unknown) => void) | null }));

vi.mock("@multica/core/api", () => ({
  api: { request: mockRequest, listProjects: mockListProjects, getBaseUrl: mockGetBaseUrl },
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() } }));

import { PMSyncWizard } from "./pm-sync-wizard";

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };

const descriptor: PMProviderDescriptor = {
  id: "feishu_project",
  name: "Feishu Project",
  description: "Sync Feishu Project",
  category: "task_management",
  status: "available",
  space_label: "Feishu Project space",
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
    supports_create_work_item: false,
    supports_file_import: false,
    auth_mode: "plugin_user_key",
  },
};

function Wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    </I18nProvider>
  );
}

describe("PMSyncWizard", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockGetBaseUrl.mockReturnValue("");
    schemaDeferred.promise = new Promise((resolve) => { schemaDeferred.resolve = resolve; });
    mockListProjects.mockResolvedValue({
      projects: [
        { id: "proj-bound", title: "Already Bound Space" },
        { id: "proj-free", title: "Free Space" },
      ],
    });
    mockRequest.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.startsWith("/api/pm/connections?") || url === "/api/pm/connections") {
        return [
          {
            id: "conn-1",
            workspace_id: "ws-1",
            provider: "feishu_project",
            name: "Feishu",
            has_secret: true,
            status: "active",
            webhook_url: "https://example.com/api/webhooks/pm/feishu_project/conn-1",
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-01T00:00:00Z",
          },
        ];
      }
      if (url.startsWith("/api/pm/overview")) {
        return {
          provider: "feishu_project",
          oauth_configured: true,
          has_connection: true,
          default_connection_id: "conn-1",
          user_bound: true,
          user_key: "7403191982325088259",
          remote_projects: [{ key: "proj_a", name: "Benlai Tech" }],
        };
      }
      if (url === "/api/pm/project-syncs") {
        return [
          {
            id: "sync-existing",
            connection_id: "conn-1",
            provider: "feishu_project",
            target_workspace_id: "proj-bound",
            target_workspace_name: "Already Bound Workspace",
            target_workspace_slug: "bound-ws",
            external_project_key: "proj_b",
            work_item_types: ["story"],
            sync_direction: "inbound_only",
          },
        ];
      }
      if (url === "/api/pm/target-workspaces") {
        return [
          { id: "proj-bound", name: "Already Bound Workspace", slug: "bound-ws", role: "owner", has_pm_sync: true },
          { id: "proj-free", name: "Free Workspace", slug: "free-ws", role: "admin", has_pm_sync: false },
        ];
      }
      if (url === "/api/projects?workspace_id=ws-1" || url.startsWith("/api/projects")) {
        return [
          { id: "proj-bound", title: "Already Bound Space" },
          { id: "proj-free", title: "Free Space" },
        ];
      }
      if (url.includes("/schema")) {
        if (schemaDeferred.promise) return schemaDeferred.promise;
        return {
          work_item_types: [
            { key: "story", name: "Story", workflow_mode: "dag_nodes" },
            { key: "issue", name: "Issue", workflow_mode: "state_machine" },
          ],
          statuses_by_type: { issue: [{ key: "open", name: "Open" }, { key: "resolved", name: "Resolved" }] },
          stages_by_type: { story: [{ key: "dev", name: "Dev" }] },
          transitions_by_type: {},
          sprints: [{ id: "sp-1", name: "Sprint 12" }],
          roles_by_type: { story: [{ id: "role_owner", name: "Owner", is_owner: true, is_required: true, is_member_multi: true }] },
        };
      }
      if (url.startsWith("/api/pm/connections/") && url.includes("/members")) {
        return {
          members: [
            {
              external_user_id: "7403191982325088259",
              name: "Alice",
              email: "alice@benlai.com",
              local_user_id: "user-1",
              local_user_name: "Alice",
              match_source: "bound",
            },
            { external_user_id: "7403191982325088260", name: "Bob", email: "bob@benlai.com", match_source: "unmatched" },
          ],
          roles_by_type: {},
          local_users: [
            { id: "user-1", name: "Alice", email: "alice@benlai.com" },
            { id: "user-2", name: "Bob Local", email: "bob.local@benlai.com" },
          ],
        };
      }
      if (url === "/api/pm/project-syncs" && init?.method === "POST") {
        return { id: "sync-new" };
      }
      if (url.startsWith("/api/workspaces/") && url.endsWith("/members")) {
        return [{ user_id: "user-1", name: "Alice", email: "alice@benlai.com" }];
      }
      return [];
    });
  });

  it("gates step 1 until a space and valid target are chosen and excludes PM-bound spaces", async () => {
    const user = userEvent.setup();
    render(<PMSyncWizard wsId="ws-1" descriptor={descriptor} mode="create" onExit={vi.fn()} />, { wrapper: Wrapper });

    const nextBtn = screen.getByRole("button", { name: "Next" });
    expect(nextBtn).toBeDisabled();

    // Select Feishu space
    const spaceTrigger = screen.getAllByRole("combobox")[0]!;
    await user.click(spaceTrigger);
    await user.click(await screen.findByRole("option", { name: "Benlai Tech" }));

    // While space schema is still loading, Next stays disabled even though space + target name are filled.
    await waitFor(() => expect(schemaDeferred.resolve).not.toBeNull());
    expect(nextBtn).toBeDisabled();
    schemaDeferred.resolve?.({
      work_item_types: [
        { key: "story", name: "Story", workflow_mode: "dag_nodes" },
        { key: "issue", name: "Issue", workflow_mode: "state_machine" },
      ],
      statuses_by_type: { issue: [{ key: "open", name: "Open" }, { key: "resolved", name: "Resolved" }] },
      stages_by_type: { story: [{ key: "dev", name: "Dev" }] },
      transitions_by_type: {},
      sprints: [],
      roles_by_type: {},
    });
    // Default target mode is "new" and auto-fills name from the space; once schema resolves -> Next enabled
    await waitFor(() => expect(nextBtn).toBeEnabled());

    // Switch to existing workspace: PM-bound workspace is excluded
    await user.click(screen.getByRole("radio", { name: /Select existing workspace/i }));
    expect(nextBtn).toBeDisabled();
    const existingSelect = screen.getAllByRole("combobox").at(-1)!;
    await user.click(existingSelect);
    expect(screen.queryByRole("option", { name: "Already Bound Workspace" })).not.toBeInTheDocument();
    await user.click(await screen.findByRole("option", { name: "Free Workspace" }));
    expect(nextBtn).toBeEnabled();

    // Walk through steps 2 -> 5 and submit
    await user.click(nextBtn);
    expect(await screen.findByText("Map Statuses")).toBeInTheDocument();
    // Switch to state_machine tab ("Issue") and verify outbound status write-back section appears in bidirectional mode
    await user.click(await screen.findByRole("tab", { name: "Issue" }));
    expect(await screen.findByText("Outbound status write-back (CodeOPC -> Feishu)")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Map Members")).toBeInTheDocument();
    expect(await screen.findByText("1 / 2 matched")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Import Options")).toBeInTheDocument();
    expect(screen.getByText("Sync agent completion and failure summaries back to Feishu")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Confirm Sync Configuration")).toBeInTheDocument();
    expect(screen.getByText("2 work item types configured")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => {
      const post = mockRequest.mock.calls.find(([, init]) => init?.method === "POST");
      expect(post).toBeTruthy();
      const body = JSON.parse(post![1].body as string);
      expect(body.target_workspace_id).toBe("proj-free");
      expect(body.external_project_key).toBe("proj_a");
      expect(body.sync_actor_user_id).toBe("user-1");
      expect(body.import_history).toBe(false);
      expect(body.sync_options.sync_agent_runs).toBe(true);
      expect(body.sync_options.sync_create_remote).toBe(true);
      expect(body.sync_options.sync_delete_remote).toBe(true);
      expect(body.sync_options.sync_members).toBe(true);
    });
  });

  it("allows disabling workspace member sync in step 3 and submits sync_members=false", async () => {
    const user = userEvent.setup();
    render(<PMSyncWizard wsId="ws-1" descriptor={descriptor} mode="create" onExit={vi.fn()} />, { wrapper: Wrapper });

    await user.click(screen.getAllByRole("combobox")[0]!);
    await user.click(await screen.findByRole("option", { name: "Benlai Tech" }));

    await waitFor(() => expect(schemaDeferred.resolve).not.toBeNull());
    schemaDeferred.resolve?.({
      work_item_types: [{ key: "story", name: "Story", workflow_mode: "dag_nodes" }],
      statuses_by_type: { story: [{ key: "started", name: "Open" }] },
      stages_by_type: {},
      transitions_by_type: {},
      sprints: [],
      roles_by_type: {},
    });

    const nextBtn = screen.getByRole("button", { name: "Next" });
    await waitFor(() => expect(nextBtn).toBeEnabled());
    await user.click(nextBtn);
    await user.click(await screen.findByRole("button", { name: "Next" }));

    expect(await screen.findByText("Map Members")).toBeInTheDocument();
    const syncMembersCheckbox = screen.getByRole("checkbox", { name: /Sync members to target workspace/i });
    expect(syncMembersCheckbox).toBeChecked();
    await user.click(syncMembersCheckbox);
    expect(syncMembersCheckbox).not.toBeChecked();

    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Next" }));

    expect(await screen.findByText(/Do not sync workspace members/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => {
      const post = mockRequest.mock.calls.find(([, init]) => init?.method === "POST");
      expect(post).toBeTruthy();
      const body = JSON.parse(post![1].body as string);
      expect(body.sync_options.sync_members).toBe(false);
    });
  });

  it("prefers statuses_by_type over stages_by_type for dag_nodes types and submits effective mappings", async () => {
    const user = userEvent.setup();
    render(<PMSyncWizard wsId="ws-1" descriptor={descriptor} mode="create" onExit={vi.fn()} />, { wrapper: Wrapper });

    await user.click(screen.getAllByRole("combobox")[0]!);
    await user.click(await screen.findByRole("option", { name: "Benlai Tech" }));

    await waitFor(() => expect(schemaDeferred.resolve).not.toBeNull());
    schemaDeferred.resolve?.({
      work_item_types: [
        { key: "story", name: "Story", workflow_mode: "dag_nodes" },
        { key: "issue", name: "Issue", workflow_mode: "state_machine" },
      ],
      statuses_by_type: {
        story: [{ key: "started", name: "新建" }],
        issue: [{ key: "OPEN", name: "新建" }],
      },
      stages_by_type: { story: [{ key: "start_node", name: "节点阶段" }] },
      transitions_by_type: {},
      sprints: [],
      roles_by_type: {},
    });

    const nextBtn = screen.getByRole("button", { name: "Next" });
    await waitFor(() => expect(nextBtn).toBeEnabled());
    await user.click(nextBtn);

    expect(await screen.findByText("(started)")).toBeInTheDocument();
    expect(screen.queryByText("(start_node)")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Next" }));

    expect(await screen.findByText("Confirm Sync Configuration")).toBeInTheDocument();
    expect(screen.getByText("2 work item types configured")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => {
      const post = mockRequest.mock.calls.find(([, init]) => init?.method === "POST");
      expect(post).toBeTruthy();
      const body = JSON.parse(post![1].body as string);
      expect(body.status_mapping.story.inbound).toEqual({ started: "__create__:新建" });
      expect(body.status_mapping.issue.inbound).toEqual({ OPEN: "__create__:新建" });
    });
  });

  it("supports explicitly unassigning auto-matched users and manually adding mappings from local_users", async () => {
    const user = userEvent.setup();
    render(<PMSyncWizard wsId="ws-1" descriptor={descriptor} mode="create" onExit={vi.fn()} />, { wrapper: Wrapper });

    await user.click(screen.getAllByRole("combobox")[0]!);
    await user.click(await screen.findByRole("option", { name: "Benlai Tech" }));

    await waitFor(() => expect(schemaDeferred.resolve).not.toBeNull());
    schemaDeferred.resolve?.({
      work_item_types: [{ key: "story", name: "Story", workflow_mode: "dag_nodes" }],
      statuses_by_type: { story: [{ key: "started", name: "Open" }] },
      stages_by_type: {},
      transitions_by_type: {},
      sprints: [],
      roles_by_type: {},
    });

    const nextBtn = screen.getByRole("button", { name: "Next" });
    await waitFor(() => expect(nextBtn).toBeEnabled());
    await user.click(nextBtn);
    await user.click(await screen.findByRole("button", { name: "Next" }));

    expect(await screen.findByText("Map Members")).toBeInTheDocument();
    expect(await screen.findByText("1 / 2 matched")).toBeInTheDocument();

    // Comboboxes in step 3: [0]=Story role rule, [1]=Alice row, [2]=Bob row, [3]=Manual add target user.
    const comboboxes = screen.getAllByRole("combobox");
    await user.click(comboboxes[1]!);
    await user.click(await screen.findByRole("option", { name: "Leave unassigned (keep Feishu name)" }));
    expect(await screen.findByText("0 / 2 matched")).toBeInTheDocument();

    // Manually add a user_key mapping choosing a non-workspace account returned via local_users.
    await user.type(screen.getByPlaceholderText("Enter Feishu user_key"), "manual_uk_999");
    await user.click(screen.getAllByRole("combobox").at(-1)!);
    await user.click(await screen.findByRole("option", { name: "Bob Local (bob.local@benlai.com)" }));
    await user.click(screen.getByRole("button", { name: "Add mapping" }));

    expect(await screen.findByText("manual_uk_999")).toBeInTheDocument();
    expect(await screen.findByText("1 / 3 matched")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() => {
      const post = mockRequest.mock.calls.find(([, init]) => init?.method === "POST");
      expect(post).toBeTruthy();
      const body = JSON.parse(post![1].body as string);
      expect(body.member_mapping.overrides).toEqual({
        "7403191982325088259": "__unassigned__",
        manual_uk_999: "user-2",
      });
    });
  });

  async function openConfirmStep(user: ReturnType<typeof userEvent.setup>, webhookUrl: string) {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.startsWith("/api/pm/connections?") || url === "/api/pm/connections") {
        return [
          {
            id: "conn-1",
            workspace_id: "ws-1",
            provider: "feishu_project",
            name: "Feishu",
            has_secret: true,
            status: "active",
            webhook_url: webhookUrl,
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-01T00:00:00Z",
          },
        ];
      }
      return baseImpl(url, init);
    });

    render(<PMSyncWizard wsId="ws-1" descriptor={descriptor} mode="create" onExit={vi.fn()} />, { wrapper: Wrapper });

    await user.click(screen.getAllByRole("combobox")[0]!);
    await user.click(await screen.findByRole("option", { name: "Benlai Tech" }));

    await waitFor(() => expect(schemaDeferred.resolve).not.toBeNull());
    schemaDeferred.resolve?.({
      work_item_types: [{ key: "story", name: "Story", workflow_mode: "dag_nodes" }],
      statuses_by_type: { story: [{ key: "started", name: "Open" }] },
      stages_by_type: {},
      transitions_by_type: {},
      sprints: [],
      roles_by_type: {},
    });

    const nextBtn = screen.getByRole("button", { name: "Next" });
    await waitFor(() => expect(nextBtn).toBeEnabled());
    await user.click(nextBtn);
    await user.click(await screen.findByRole("button", { name: "Next" }));
    await user.click(await screen.findByRole("button", { name: "Next" }));
    await user.click(await screen.findByRole("button", { name: "Next" }));
  }

  it("resolves a relative webhook_url against api.getBaseUrl on the confirm step and copies the full URL", async () => {
    const user = userEvent.setup();
    const writeTextSpy = vi.spyOn(navigator.clipboard, "writeText");
    mockGetBaseUrl.mockReturnValue("https://hooks.example.com");

    await openConfirmStep(user, "/api/webhooks/pm/feishu_project/conn-1");

    const expectedUrl = "https://hooks.example.com/api/webhooks/pm/feishu_project/conn-1";
    expect(await screen.findByText(expectedUrl)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Copy" }));
    expect(writeTextSpy).toHaveBeenCalledWith(expectedUrl);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Webhook URL copied"));
  });

  it("falls back to execCommand copy on plain HTTP where navigator.clipboard is unavailable", async () => {
    const user = userEvent.setup();
    const origClipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    const origExecCommand = document.execCommand;
    const execCommandMock = vi.fn(() => true);

    try {
      Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
      document.execCommand = execCommandMock;
      mockGetBaseUrl.mockReturnValue("http://10.101.102.116:3080");

      await openConfirmStep(user, "/api/webhooks/pm/feishu_project/conn-1");

      const expectedUrl = "http://10.101.102.116:3080/api/webhooks/pm/feishu_project/conn-1";
      expect(await screen.findByText(expectedUrl)).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Copy" }));
      expect(execCommandMock).toHaveBeenCalledWith("copy");
      await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Webhook URL copied"));
    } finally {
      document.execCommand = origExecCommand;
      if (origClipboard) {
        Object.defineProperty(navigator, "clipboard", origClipboard);
      } else {
        Reflect.deleteProperty(navigator, "clipboard");
      }
    }
  });
});
