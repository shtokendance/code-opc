import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Issue, IssueProperty, Label } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { BoardCardContent } from "./board-card";

const mockProperties = vi.hoisted(() => ({ current: [] as IssueProperty[] }));

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: mockProperties.current }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/properties", () => ({
  propertyListOptions: () => ({ queryKey: ["properties"] }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "viewer-1" } }),
}));

vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: () => true,
  useAgentPresenceDetail: () => ({ availability: "offline", workload: null }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }),
  useWorkspacePaths: () => ({
    memberDetail: (id: string) => `/acme/members/${id}`,
    agentDetail: (id: string) => `/acme/agents/${id}`,
    squadDetail: (id: string) => `/acme/squads/${id}`,
  }),
}));

const viewState = vi.hoisted(() => ({
  viewMode: "board",
  grouping: "status",
  swimlaneGrouping: "assignee",
  cardProperties: {
    priority: false,
    description: false,
    assignee: true,
    startDate: false,
    dueDate: true,
    project: true,
    childProgress: false,
    labels: true,
    pullRequests: false,
  },
  cardPropertyIds: [] as string[],
  hiddenCardPropertyIds: [] as string[],
}));

vi.mock("@multica/core/issues/stores/view-store-context", () => ({
  useViewStore: (selector: (state: typeof viewState) => unknown) => selector(viewState),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: () => "Alice",
    getActorInitials: () => "AL",
    getActorAvatarUrl: () => null,
  }),
}));

vi.mock("../../i18n", () => ({
  useLocale: () => "en",
  useT: () => ({ t: () => "Translated" }),
  useTimeAgo: () => () => "now",
}));

vi.mock("../../agents/components/agent-profile-card", () => ({
  AgentProfileCard: () => null,
}));

vi.mock("../../agents/components/agent-live-peek-card", () => ({
  AgentLivePeekCard: () => null,
}));

vi.mock("../../members/member-profile-card", () => ({
  MemberProfileCard: () => null,
}));

vi.mock("../../squads/components/squad-profile-card", () => ({
  SquadProfileCard: () => null,
}));

vi.mock("./issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: () => null,
}));

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://app.example${path}`,
};

function makeLabel(id: string, name: string, color = "#3b82f6"): Label {
  return {
    id,
    workspace_id: "ws-1",
    name,
    color,
    created_at: "2026-08-12T00:00:00Z",
    updated_at: "2026-08-12T00:00:00Z",
  } as Label;
}

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    workspace_id: "ws-1",
    number: 101,
    identifier: "MUL-101",
    title: "Render labels at bottom-left",
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: "member",
    assignee_id: "member-1",
    creator_type: "member",
    creator_id: "member-1",
    parent_issue_id: null,
    project_id: null,
    position: 1,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    labels: [],
    created_at: "2026-08-12T00:00:00Z",
    updated_at: "2026-08-12T00:00:00Z",
    ...overrides,
  };
}

function renderCard(issue: Issue) {
  return render(
    <NavigationProvider value={navigation}>
      <BoardCardContent issue={issue} />
    </NavigationProvider>,
  );
}

describe("BoardCardContent labels", () => {
  afterEach(() => {
    cleanup();
    mockProperties.current = [];
    viewState.viewMode = "board";
    viewState.grouping = "status";
    viewState.cardPropertyIds = [];
    viewState.hiddenCardPropertyIds = [];
    viewState.cardProperties = {
      priority: false,
      description: false,
      assignee: true,
      startDate: false,
      dueDate: true,
      project: true,
      childProgress: false,
      labels: true,
      pullRequests: false,
    };
  });

  it("renders up to 3 compact sm label chips below the meta row and shows +N overflow", () => {
    const issue = makeIssue({
      due_date: "2026-08-20",
      labels: [
        makeLabel("l1", "Bug", "#ef4444"),
        makeLabel("l2", "Feature", "#3b82f6"),
        makeLabel("l3", "Backend", "#10b981"),
        makeLabel("l4", "UX", "#8b5cf6"),
      ],
    });

    const { container } = renderCard(issue);
    const card = container.querySelector<HTMLElement>('[data-mc="board-card"]')!;
    const labelsSlot = container.querySelector<HTMLElement>('[data-slot="board-card-labels"]')!;
    const avatar = container.querySelector<HTMLElement>('[data-slot="avatar"]')!;

    expect(labelsSlot).not.toBeNull();
    const chips = labelsSlot.querySelectorAll<HTMLElement>('[data-mc="label-chip"]');
    expect(chips).toHaveLength(3);
    for (const chip of chips) {
      expect(chip.className).toContain("text-micro");
      expect(chip.className).toContain("px-1.5");
    }
    expect(screen.getByText("Bug")).toBeInTheDocument();
    expect(screen.getByText("Feature")).toBeInTheDocument();
    expect(screen.getByText("Backend")).toBeInTheDocument();
    expect(screen.queryByText("UX")).not.toBeInTheDocument();
    expect(screen.getByText("+1")).toBeInTheDocument();

    // Bottom-left after the assignee/date meta row.
    expect(
      Boolean(avatar.compareDocumentPosition(labelsSlot) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
    expect(card.lastElementChild?.contains(labelsSlot)).toBe(true);
  });

  it("shares the single bottom row with due date on the right when no assignee is shown", () => {
    const issue = makeIssue({
      assignee_type: null,
      assignee_id: null,
      due_date: "2026-08-20",
      labels: [makeLabel("l1", "需求"), makeLabel("l2", "高优")],
    });

    const { container } = renderCard(issue);
    const labelsSlot = container.querySelector<HTMLElement>('[data-slot="board-card-labels"]')!;
    const dueText = screen.getByText(/Aug 20/);
    const bottomRow = labelsSlot.closest(".flex.items-center.justify-between");

    expect(bottomRow).not.toBeNull();
    expect(bottomRow!.contains(dueText)).toBe(true);
    expect(
      Boolean(labelsSlot.compareDocumentPosition(dueText) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
  });

  it("omits labels when issue has none or when cardProperties.labels is false", () => {
    const emptyIssue = makeIssue({ labels: [] });
    const { container, rerender } = renderCard(emptyIssue);
    expect(container.querySelector('[data-slot="board-card-labels"]')).toBeNull();

    viewState.cardProperties.labels = false;
    rerender(
      <NavigationProvider value={navigation}>
        <BoardCardContent
          issue={makeIssue({ labels: [makeLabel("l1", "Hidden")] })}
        />
      </NavigationProvider>,
    );
    expect(container.querySelector('[data-slot="board-card-labels"]')).toBeNull();
  });

  it("does not render an empty middle chip row when only labels are present", () => {
    const issue = makeIssue({
      assignee_type: null,
      assignee_id: null,
      due_date: null,
      labels: [makeLabel("l1", "OnlyLabel")],
    });

    const { container } = renderCard(issue);
    const card = container.querySelector<HTMLElement>('[data-mc="board-card"]')!;
    const labelsSlot = container.querySelector<HTMLElement>('[data-slot="board-card-labels"]')!;

    // Strictly Row 1 (identifier), Row 2 (title), and the bottom labels row.
    expect(card.children).toHaveLength(3);
    expect(card.children[1]?.textContent).toBe("Render labels at bottom-left");
    expect(card.children[2]?.contains(labelsSlot)).toBe(true);
  });

  it("renders 任务类型 property chip at bottom-left by default before business labels", () => {
    const workItemTypeProp: IssueProperty = {
      id: "prop-work-item-type",
      workspace_id: "ws-1",
      name: "任务类型",
      type: "select",
      config: {
        options: [
          { id: "opt-story", name: "需求", color: "#2563eb" },
          { id: "opt-bug", name: "缺陷", color: "#ea580c" },
        ],
      },
      position: 0,
      archived: false,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    mockProperties.current = [workItemTypeProp];
    viewState.cardProperties.labels = true;
    viewState.cardPropertyIds = [];
    viewState.hiddenCardPropertyIds = [];

    const issue = makeIssue({
      title: "Show work item type at bottom-left",
      labels: [makeLabel("l-1", "前端")],
      properties: { "prop-work-item-type": "opt-story" },
    });

    const { container } = renderCard(issue);
    const card = container.querySelector<HTMLElement>('[data-mc="board-card"]')!;
    const bottomLeft = container.querySelector<HTMLElement>('[data-slot="board-card-bottom-left"]')!;
    const typeSlot = container.querySelector<HTMLElement>('[data-slot="board-card-work-item-type"]')!;
    const labelsSlot = container.querySelector<HTMLElement>('[data-slot="board-card-labels"]')!;

    expect(bottomLeft).toBeTruthy();
    expect(card.lastElementChild?.contains(bottomLeft)).toBe(true);
    expect(bottomLeft.children[0]).toBe(typeSlot);
    expect(bottomLeft.children[1]).toBe(labelsSlot);
    expect(typeSlot.textContent).toBe("需求");
  });

  it("does not duplicate 任务类型 in the middle custom-property row even if present in cardPropertyIds", () => {
    const workItemTypeProp: IssueProperty = {
      id: "prop-work-item-type",
      workspace_id: "ws-1",
      name: "任务类型",
      type: "select",
      config: { options: [{ id: "opt-story", name: "需求", color: "#2563eb" }] },
      position: 0,
      archived: false,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    mockProperties.current = [workItemTypeProp];
    viewState.cardPropertyIds = ["prop-work-item-type"];

    renderCard(
      makeIssue({
        properties: { "prop-work-item-type": "opt-story" },
      }),
    );

    expect(screen.getAllByText("需求")).toHaveLength(1);
  });

  it("hides 任务类型 at bottom-left when included in hiddenCardPropertyIds or when grouped by 任务类型", () => {
    const workItemTypeProp: IssueProperty = {
      id: "prop-work-item-type",
      workspace_id: "ws-1",
      name: "任务类型",
      type: "select",
      config: { options: [{ id: "opt-bug", name: "缺陷", color: "#ea580c" }] },
      position: 0,
      archived: false,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    mockProperties.current = [workItemTypeProp];
    viewState.hiddenCardPropertyIds = ["prop-work-item-type"];

    const issue = makeIssue({
      properties: { "prop-work-item-type": "opt-bug" },
    });
    const first = renderCard(issue);
    expect(first.container.querySelector('[data-slot="board-card-work-item-type"]')).toBeNull();

    cleanup();
    viewState.hiddenCardPropertyIds = [];
    viewState.grouping = "property:prop-work-item-type";
    const second = renderCard(issue);
    expect(second.container.querySelector('[data-slot="board-card-work-item-type"]')).toBeNull();
  });
});
