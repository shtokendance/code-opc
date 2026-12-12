import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { getIssueSurfaceViewStore, pruneIssueSurfaceViewStates } from "@multica/core/issues/stores";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import { issueScopeKey, type IssueScope } from "@multica/core/issues/surface/scope";
import type { Issue, Label } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { computeSprintMetrics, SprintDetailPage } from "./sprint-detail-page";

const mocks = vi.hoisted(() => ({
  isMobile: false,
  defaultLayout: undefined as Record<string, number> | undefined,
  copyText: vi.fn().mockResolvedValue(true),
  push: vi.fn(),
  replace: vi.fn(),
  getShareableUrl: vi.fn((path: string) => `https://app.example${path}`),
  toastSuccess: vi.fn(),
  apiRequest: vi.fn(),
  listIssues: vi.fn(),
  listLabels: vi.fn(),
  listIssueStatuses: vi.fn(),
}));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    request: mocks.apiRequest,
    listIssues: mocks.listIssues,
    listLabels: mocks.listLabels,
    listIssueStatuses: mocks.listIssueStatuses,
  },
}));

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme Workspace", slug: "acme" }),
  useWorkspacePaths: () => ({
    projects: () => "/acme/projects",
    sprintDetail: (id: string) => `/acme/sprints/${id}`,
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string, id: string) => (type === "agent" ? `Agent ${id}` : `User ${id}`),
  }),
}));

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyText: mocks.copyText,
}));

vi.mock("sonner", () => ({
  toast: { success: mocks.toastSuccess, error: vi.fn() },
}));

vi.mock("react-resizable-panels", () => ({
  useDefaultLayout: () => ({
    defaultLayout: mocks.defaultLayout,
    onLayoutChanged: vi.fn(),
  }),
  usePanelRef: () => ({
    current: {
      isCollapsed: () => false,
      expand: vi.fn(),
      collapse: vi.fn(),
    },
  }),
}));

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => mocks.isMobile,
}));

vi.mock("@multica/ui/components/ui/resizable", () => ({
  ResizablePanelGroup: ({
    children,
    defaultLayout: _defaultLayout,
    onLayoutChanged: _onLayoutChanged,
    ...props
  }: React.HTMLAttributes<HTMLDivElement> & {
    defaultLayout?: unknown;
    onLayoutChanged?: unknown;
  }) => <div {...props}>{children}</div>,
  ResizablePanel: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  ResizableHandle: () => null,
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => ({
  DropdownMenu: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuTrigger: ({
    render,
    children,
  }: {
    render: React.ReactElement;
    children?: React.ReactNode;
  }) => React.cloneElement(render, undefined, children),
  DropdownMenuContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  DropdownMenuItem: ({
    children,
    onClick,
  }: {
    children: React.ReactNode;
    onClick?: () => void;
  }) => (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  ),
}));

vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  TooltipContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));

vi.mock("@multica/ui/components/ui/sheet", () => ({
  Sheet: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  SheetContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

vi.mock("../issues/components/issues-header", () => ({
  IssueFilterMenu: ({ trigger }: { trigger: React.ReactNode }) => <>{trigger}</>,
  IssueDisplayControls: () => <div data-testid="issue-display-controls" />,
}));

vi.mock("../issues/components/filter-chips-bar", () => ({
  FilterChipsBar: () => <div data-testid="filter-chips-bar" />,
  useFilterChips: () => ({ chips: [], hasAny: false, clearAll: vi.fn() }),
}));

vi.mock("../issues/components/workspace-agent-working-chip", () => ({
  WorkspaceAgentWorkingChip: () => null,
}));

vi.mock("./sprint-create-dialog", () => ({
  SprintCreateDialog: () => null,
}));

vi.mock("../layout/animated-right-sidebar", () => ({
  AnimatedRightSidebar: ({ children }: { children: React.ReactNode }) => <aside>{children}</aside>,
  getAnimatedRightSidebarInitialOpen: (
    defaultOpen: boolean,
    layout?: Record<string, number>,
  ) => (typeof layout?.sidebar === "number" ? layout.sidebar > 0 : defaultOpen),
  rightSidebarPanelMotionProps: {},
  useRightSidebarShortcut: vi.fn(),
  useAnimatedRightSidebarState: (initialOpen: boolean) => ({
    open: initialOpen,
    visualOpen: initialOpen,
    motionEnabled: false,
    beginToggle: vi.fn(),
    handleResize: vi.fn(),
  }),
}));

vi.mock("../issues/surface/issue-surface", () => ({
  IssueSurface: ({
    scope,
    modes,
    allowCreate,
    renderHeader,
  }: {
    scope: IssueScope;
    modes: string[];
    allowCreate?: boolean;
    renderHeader?: (ctx: { controller: unknown }) => React.ReactNode;
  }) => {
    const store = getIssueSurfaceViewStore(issueScopeKey(scope));
    return (
      <ViewStoreProvider store={store}>
        <div
          data-testid="mock-issue-surface"
          data-scope={JSON.stringify(scope)}
          data-modes={JSON.stringify(modes)}
          data-allow-create={String(allowCreate)}
        >
          {renderHeader?.({
            controller: {
              isRefreshing: false,
              workingAgents: [],
              surfaceIssues: [],
              facetCountsExact: false,
              tableFacetCounts: undefined,
              setActiveTableFacet: vi.fn(),
              hasActiveFilters: false,
            },
          })}
        </div>
      </ViewStoreProvider>
    );
  },
}));

const LABELS: Label[] = [
  {
    id: "lbl-1",
    workspace_id: "ws-1",
    name: "Backend",
    color: "#3b82f6",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  },
];

function makeIssue(overrides: Partial<Issue>): Issue {
  return {
    id: "iss-1",
    workspace_id: "ws-1",
    identifier: "ACME-1",
    number: 1,
    title: "Sample issue",
    description: null,
    status: "todo",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "u-1",
    parent_issue_id: null,
    project_id: null,
    sprint_id: "sp-1",
    position: 0,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    labels: [],
    ...overrides,
  };
}

const SPRINT_ISSUES: Issue[] = [
  makeIssue({
    id: "iss-1",
    identifier: "ACME-1",
    status: "done",
    assignee_type: "member",
    assignee_id: "u-1",
    labels: [LABELS[0]!],
  }),
  makeIssue({
    id: "iss-2",
    identifier: "ACME-2",
    status: "in_progress",
    assignee_type: "agent",
    assignee_id: "ag-1",
    labels: [LABELS[0]!],
  }),
  makeIssue({
    id: "iss-3",
    identifier: "ACME-3",
    status: "todo",
    assignee_type: null,
    assignee_id: null,
    labels: [],
  }),
  makeIssue({
    id: "iss-4",
    identifier: "ACME-4",
    status: "cancelled",
    assignee_type: "member",
    assignee_id: "u-1",
    labels: [LABELS[0]!],
  }),
];

let qc: QueryClient;

function renderSprintDetail(sprintId = "sp-1") {
  const adapter: NavigationAdapter = {
    push: mocks.push,
    replace: mocks.replace,
    back: vi.fn(),
    pathname: `/acme/sprints/${sprintId}`,
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: mocks.getShareableUrl,
  };

  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={adapter}>
        <SprintDetailPage sprintId={sprintId} />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.isMobile = false;
  mocks.defaultLayout = undefined;
  pruneIssueSurfaceViewStates([]);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

  mocks.apiRequest.mockResolvedValue([
    {
      id: "sp-1",
      name: "Sprint 20261201",
      status: "active",
      start_at: "2026-12-01T00:00:00Z",
      end_at: "2026-12-14T00:00:00Z",
      issue_count: 4,
    },
  ]);
  mocks.listIssues.mockResolvedValue({
    issues: SPRINT_ISSUES,
    total: SPRINT_ISSUES.length,
  });
  mocks.listLabels.mockResolvedValue({ labels: LABELS });
  mocks.listIssueStatuses.mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  pruneIssueSurfaceViewStates([]);
});

describe("computeSprintMetrics", () => {
  it("excludes cancelled issues from scope and computes progress and breakdowns", () => {
    const categoryOf = (status: Issue["status"]) => {
      if (status === "done") return "done" as const;
      if (status === "in_progress") return "started" as const;
      if (status === "cancelled") return "closed" as const;
      return "unstarted" as const;
    };
    const metrics = computeSprintMetrics(SPRINT_ISSUES, categoryOf);
    expect(metrics.completed).toBe(1);
    expect(metrics.started).toBe(1);
    expect(metrics.unstarted).toBe(1);
    expect(metrics.cancelled).toBe(1);
    expect(metrics.scope).toBe(3);
    expect(metrics.percent).toBe(33);
    expect(metrics.byAssignee).toEqual([
      { assignee_type: "member", assignee_id: "u-1", completed: 1, scope: 1 },
      { assignee_type: "agent", assignee_id: "ag-1", completed: 0, scope: 1 },
      { assignee_type: null, assignee_id: null, completed: 0, scope: 1 },
    ]);
    expect(metrics.byLabel).toEqual([
      { label_id: "lbl-1", completed: 1, scope: 2 },
      { label_id: null, completed: 0, scope: 1 },
    ]);
  });
});

describe("SprintDetailPage", () => {
  it("renders sprint IssueSurface with sprint scope and list/board/table/swimlane modes", async () => {
    renderSprintDetail("sp-1");

    const surface = await screen.findByTestId("mock-issue-surface");
    expect(JSON.parse(surface.getAttribute("data-scope") ?? "{}")).toEqual({
      type: "sprint",
      sprintId: "sp-1",
    });
    expect(JSON.parse(surface.getAttribute("data-modes") ?? "[]")).toEqual([
      "list",
      "board",
      "table",
      "swimlane",
    ]);
    expect(surface.getAttribute("data-allow-create")).toBe("false");

    await waitFor(() => {
      expect(screen.getByText("Sprint 20261201")).toBeTruthy();
    });
  });

  it("renders Properties, Progress, and Breakdown sections in the right sidebar", async () => {
    renderSprintDetail("sp-1");

    const propsPanel = await screen.findByTestId("sprint-properties");
    await waitFor(() => {
      expect(within(propsPanel).getByText("Active")).toBeTruthy();
    });
    expect(within(propsPanel).getByText("Acme Workspace")).toBeTruthy();
    expect(within(propsPanel).getByText("Dec 1, 2026")).toBeTruthy();
    expect(within(propsPanel).getByText("Dec 14, 2026")).toBeTruthy();

    const insightsPanel = screen.getByTestId("sprint-insights");
    await waitFor(() => {
      expect(within(insightsPanel).getByText("1 of 3 issues done")).toBeTruthy();
    });
    expect(within(insightsPanel).getByText("1 cancelled issue isn't counted")).toBeTruthy();
    expect(within(insightsPanel).getByText("User u-1")).toBeTruthy();
    expect(within(insightsPanel).getByText("Agent ag-1")).toBeTruthy();
    expect(within(insightsPanel).getByText("Unassigned")).toBeTruthy();
  });

  it("filters the sprint IssueSurface store when clicking assignee or label breakdown rows", async () => {
    renderSprintDetail("sp-1");

    await screen.findByText("User u-1");

    await userEvent.click(screen.getByRole("button", { name: /User u-1/i }));
    const sprintStore = getIssueSurfaceViewStore("sprint:sp-1");
    expect(sprintStore.getState().assigneeFilters).toEqual([{ type: "member", id: "u-1" }]);

    await userEvent.click(screen.getByRole("button", { name: /Unassigned/i }));
    expect(sprintStore.getState().assigneeFilters).toEqual([]);
    expect(sprintStore.getState().includeNoAssignee).toBe(true);

    await userEvent.click(screen.getByRole("tab", { name: "Label" }));
    await userEvent.click(await screen.findByRole("button", { name: /Backend/i }));
    expect(sprintStore.getState().includeNoAssignee).toBe(false);
    expect(sprintStore.getState().labelFilters).toEqual(["lbl-1"]);
  });

  it("renders not-found state when sprintId does not exist", async () => {
    renderSprintDetail("missing-sprint");

    await waitFor(() => {
      expect(screen.getByText("Sprint not found")).toBeTruthy();
    });
    expect(screen.getByRole("link", { name: "Back to Projects" })).toBeTruthy();
  });
});
