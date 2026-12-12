"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useDefaultLayout, usePanelRef } from "react-resizable-panels";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  CalendarClock,
  CalendarDays,
  ChevronDown,
  FileQuestion,
  Filter,
  Link2,
  ListTodo,
  ListTree,
  PanelRight,
  Plus,
  User,
} from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@multica/ui/components/ui/resizable";
import { Separator } from "@multica/ui/components/ui/separator";
import { Sheet, SheetContent } from "@multica/ui/components/ui/sheet";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { copyText } from "@multica/ui/lib/clipboard";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useReducedMotion } from "@multica/core/appearance";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { formatDateOnly } from "@multica/core/issues/date";
import { sprintSummaryIssuesOptions } from "@multica/core/issues/queries";
import { getIssueSurfaceViewStore } from "@multica/core/issues/stores";
import { countAdvancedConditions } from "@multica/core/issues/stores/filter-tree";
import { useViewStore, useViewStoreApi } from "@multica/core/issues/stores/view-store-context";
import { issueScopeKey } from "@multica/core/issues/surface/scope";
import { labelListOptions } from "@multica/core/labels";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { pmSprintsOptions, type PMSprint } from "@multica/core/pm-sync";
import type { Issue, IssueStatusCategory, Label } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../common/actor-avatar";
import { useLocale, useT } from "../i18n";
import { FilterChipsBar, useFilterChips } from "../issues/components/filter-chips-bar";
import { IssueDisplayControls, IssueFilterMenu } from "../issues/components/issues-header";
import { WorkspaceAgentWorkingChip } from "../issues/components/workspace-agent-working-chip";
import { IssueSurface } from "../issues/surface/issue-surface";
import type { IssueSurfaceController } from "../issues/surface/use-issue-surface-controller";
import {
  AnimatedRightSidebar,
  getAnimatedRightSidebarInitialOpen,
  rightSidebarPanelMotionProps,
  useAnimatedRightSidebarState,
  useRightSidebarShortcut,
} from "../layout/animated-right-sidebar";
import { CollectionPageState } from "../layout/collection-page";
import { ObjectPanelSection, ObjectProperty } from "../layout/object-page";
import { PageHeader } from "../layout/page-header";
import { RefreshablePageIcon } from "../layout/refreshable-page-icon";
import { AppLink, currentPath, useNavigation } from "../navigation";
import { SprintCreateDialog } from "./sprint-create-dialog";

export const SPRINT_DETAIL_LAYOUT_ID = "multica_sprint_detail_layout";

const EMPTY_ISSUES: Issue[] = [];
const EMPTY_LABELS: Label[] = [];

export type SprintBreakdownFilter =
  | { kind: "assignee"; type: "member" | "agent" | "squad"; id: string }
  | { kind: "unassigned" }
  | { kind: "label"; id: string };

export interface SprintAssigneeBreakdownRow {
  assignee_type: "member" | "agent" | "squad" | null;
  assignee_id: string | null;
  completed: number;
  scope: number;
}

export interface SprintLabelBreakdownRow {
  label_id: string | null;
  completed: number;
  scope: number;
}

export interface SprintMetrics {
  completed: number;
  started: number;
  unstarted: number;
  cancelled: number;
  scope: number;
  percent: number;
  byAssignee: SprintAssigneeBreakdownRow[];
  byLabel: SprintLabelBreakdownRow[];
}

/**
 * Derive sprint progress and assignee/label breakdowns from sprint issues,
 * matching ProjectDetail's progress rules (cancelled excluded from scope).
 */
export function computeSprintMetrics(
  issues: readonly Issue[],
  categoryOf: (status: Issue["status"]) => IssueStatusCategory,
): SprintMetrics {
  let completed = 0;
  let started = 0;
  let unstarted = 0;
  let cancelled = 0;
  const assigneeMap = new Map<string, SprintAssigneeBreakdownRow>();
  const labelMap = new Map<string, SprintLabelBreakdownRow>();

  for (const issue of issues) {
    const category = categoryOf(issue.status);
    if (category === "closed") {
      cancelled++;
      continue;
    }

    const isDone = category === "done";
    if (isDone) completed++;
    else if (category === "started") started++;
    else unstarted++;

    const hasAssignee = Boolean(issue.assignee_type && issue.assignee_id);
    const assigneeKey = hasAssignee ? `${issue.assignee_type}:${issue.assignee_id}` : "unassigned";
    const assigneeRow = assigneeMap.get(assigneeKey) ?? {
      assignee_type: hasAssignee ? issue.assignee_type : null,
      assignee_id: hasAssignee ? issue.assignee_id : null,
      completed: 0,
      scope: 0,
    };
    assigneeRow.scope++;
    if (isDone) assigneeRow.completed++;
    assigneeMap.set(assigneeKey, assigneeRow);

    const issueLabels = issue.labels ?? [];
    if (issueLabels.length === 0) {
      const unlabeled = labelMap.get("unlabeled") ?? { label_id: null, completed: 0, scope: 0 };
      unlabeled.scope++;
      if (isDone) unlabeled.completed++;
      labelMap.set("unlabeled", unlabeled);
    } else {
      for (const label of issueLabels) {
        const labelRow = labelMap.get(label.id) ?? { label_id: label.id, completed: 0, scope: 0 };
        labelRow.scope++;
        if (isDone) labelRow.completed++;
        labelMap.set(label.id, labelRow);
      }
    }
  }

  const scope = completed + started + unstarted;
  const byAssignee = [...assigneeMap.values()].sort((a, b) => {
    if (b.scope !== a.scope) return b.scope - a.scope;
    if (a.assignee_id === null && b.assignee_id !== null) return 1;
    if (a.assignee_id !== null && b.assignee_id === null) return -1;
    return 0;
  });
  const byLabel = [...labelMap.values()].sort((a, b) => {
    if (b.scope !== a.scope) return b.scope - a.scope;
    if (a.label_id === null && b.label_id !== null) return 1;
    if (a.label_id !== null && b.label_id === null) return -1;
    return 0;
  });

  return {
    completed,
    started,
    unstarted,
    cancelled,
    scope,
    percent: scope > 0 ? Math.floor((completed * 100) / scope) : 0,
    byAssignee,
    byLabel,
  };
}

function sprintStatusLabelKey(status: string | undefined): "status_active" | "status_completed" | "status_planned" {
  if (status === "active") return "status_active";
  if (status === "completed") return "status_completed";
  return "status_planned";
}

function SprintSurfaceHeader({
  sprint,
  issueCount,
  controller,
  onCopyLink,
  onOpenCreateSprint,
  trailing,
}: {
  sprint: PMSprint | undefined;
  issueCount: number;
  controller: IssueSurfaceController;
  onCopyLink: () => void;
  onOpenCreateSprint: () => void;
  trailing: ReactNode;
}) {
  const { t } = useT("layout");
  const { t: tIssues } = useT("issues");
  const { t: tProjects } = useT("projects");
  const reduceMotion = useReducedMotion();
  const storeApi = useViewStoreApi();
  const dateFilter = useViewStore((s) => s.dateFilter);
  const setDateFilter = useViewStore((s) => s.setDateFilter);
  const agentRunningFilter = useViewStore((s) => s.agentRunningFilter);
  const toggleAgentRunningFilter = useViewStore((s) => s.toggleAgentRunningFilter);
  const advancedFilter = useViewStore((s) => s.advancedFilter);
  const advancedMode = advancedFilter !== null;
  const { chips: filterChips } = useFilterChips(dateFilter, setDateFilter);
  const filterCount =
    filterChips.filter((chip) => chip.key !== "advanced").length +
    countAdvancedConditions(advancedFilter);
  const filterLabel = advancedMode ? tIssues(($) => $.filters.advanced_title) : tIssues(($) => $.views.filter);
  const filterTooltip =
    filterChips.length > 0
      ? `${filterLabel} · ${filterChips.map((chip) => chip.label).join(tIssues(($) => $.workflows.list_separator))}`
      : filterLabel;
  const showAgentsChip = agentRunningFilter || (controller.workingAgents?.length ?? 0) > 0;

  return (
    <>
      <PageHeader className="@container/issue-header">
        <div className="flex min-w-0 flex-1 items-center gap-1 self-stretch overflow-x-clip">
          <DropdownMenu>
            <h1 className="flex min-w-20">
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="ghost"
                    size="sm"
                    className="h-7 min-w-0 max-w-64 shrink gap-2 px-2 text-body font-medium text-foreground"
                  />
                }
              >
                <RefreshablePageIcon refreshing={controller.isRefreshing}>
                  <CalendarDays className="size-4 shrink-0 text-muted-foreground" />
                </RefreshablePageIcon>
                <span className="min-w-0 truncate">{sprint?.name ?? t(($) => $.panels.sprints.loading)}</span>
                <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
              </DropdownMenuTrigger>
            </h1>
            <DropdownMenuContent align="start" className="w-auto min-w-52">
              <DropdownMenuItem onClick={onCopyLink}>
                <Link2 className="size-3.5" />
                {tProjects(($) => $.detail.copy_link)}
              </DropdownMenuItem>
              <DropdownMenuItem onClick={onOpenCreateSprint}>
                <Plus className="size-3.5" />
                {t(($) => $.panels.sprints.create_title)}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>

          <span className="shrink-0 px-1.5 text-caption tabular-nums text-muted-foreground">
            {t(($) => $.panels.sprints.tab_tasks)} {issueCount}
          </span>

          <IssueFilterMenu
            align="start"
            tooltip={filterTooltip}
            summaryTitle={sprint?.name}
            scopedIssues={controller.surfaceIssues}
            facetCountsExact={controller.facetCountsExact}
            tableFacetCounts={controller.tableFacetCounts}
            onTableFacetChange={controller.setActiveTableFacet}
            dateFilter={dateFilter}
            onDateFilterChange={setDateFilter}
            trigger={
              <Button
                variant="ghost"
                size="sm"
                className={cn(
                  "h-7 min-w-7 shrink-0 gap-1.5 px-1.5 text-muted-foreground",
                  filterCount > 0 && "text-foreground",
                )}
                aria-label={
                  filterCount > 0 && !advancedMode
                    ? tIssues(($) => $.views.filter_count, { count: filterCount })
                    : filterLabel
                }
              >
                {advancedMode ? <ListTree className="size-4" /> : <Filter className="size-4" />}
                {filterCount > 0 && (
                  <span className="rounded-sm bg-brand/10 px-1 text-caption font-medium tabular-nums text-brand">
                    {filterCount}
                  </span>
                )}
              </Button>
            }
          />

          <AnimatePresence initial={false}>
            {controller.hasActiveFilters && (
              <motion.span
                key="dirty-actions"
                initial={reduceMotion ? false : { opacity: 0, x: -4, scale: 0.97 }}
                animate={{
                  opacity: 1,
                  x: 0,
                  scale: 1,
                  transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
                }}
                exit={
                  reduceMotion
                    ? { opacity: 0, transition: { duration: 0 } }
                    : {
                        opacity: 0,
                        x: -4,
                        scale: 0.97,
                        transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                      }
                }
                className="flex shrink-0 items-center gap-1"
              >
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-7 px-2 text-muted-foreground"
                  onClick={() => {
                    storeApi.getState().clearFilters();
                    setDateFilter(null);
                  }}
                >
                  {tIssues(($) => $.views.reset)}
                </Button>
              </motion.span>
            )}
          </AnimatePresence>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          {showAgentsChip && (
            <WorkspaceAgentWorkingChip
              value={agentRunningFilter}
              onToggle={toggleAgentRunningFilter}
              agents={controller.workingAgents}
              compact
            />
          )}
          <IssueDisplayControls
            hideFilter
            iconOnly
            scopedIssues={controller.surfaceIssues}
            allowGantt={false}
            facetCountsExact={controller.facetCountsExact}
            tableFacetCounts={controller.tableFacetCounts}
            onTableFacetChange={controller.setActiveTableFacet}
          />
          <Separator orientation="vertical" className="ml-1 data-vertical:h-4 data-vertical:self-center" />
          {trailing}
        </div>
      </PageHeader>
      <FilterChipsBar dateFilter={dateFilter} onDateFilterChange={setDateFilter} />
    </>
  );
}

function BreakdownRow({
  icon,
  name,
  tag,
  completed,
  scope,
  onClick,
}: {
  icon: ReactNode;
  name: string;
  tag?: ReactNode;
  completed: number;
  scope: number;
  onClick?: () => void;
}) {
  const content = (
    <>
      {icon}
      <span className="min-w-0 flex-1 truncate text-left">
        {name}
        {tag}
      </span>
      <span className="h-1.5 w-16 shrink-0 overflow-hidden rounded-full bg-muted">
        <span
          className="block h-full rounded-full bg-info transition-[width] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none"
          style={{ width: `${scope > 0 ? (completed / scope) * 100 : 0}%` }}
        />
      </span>
      <span className="w-10 shrink-0 text-right tabular-nums text-muted-foreground">
        {completed}/{scope}
      </span>
    </>
  );

  return (
    <li>
      {onClick ? (
        <button
          type="button"
          onClick={onClick}
          className="-mx-1.5 flex w-[calc(100%+0.75rem)] items-center gap-2 rounded-md px-1.5 py-0.5 text-caption transition-colors hover:bg-accent/60"
        >
          {content}
        </button>
      ) : (
        <div className="flex items-center gap-2 py-0.5 text-caption">{content}</div>
      )}
    </li>
  );
}

export function SprintDetailPage({ sprintId }: { sprintId: string }) {
  const { t } = useT("layout");
  const { t: tProjects } = useT("projects");
  const locale = useLocale();
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const isMobile = useIsMobile();
  const statusCatalog = useIssueStatuses(wsId);
  const { getActorName } = useActorName();
  const [breakdownAxis, setBreakdownAxis] = useState<"assignee" | "label">("assignee");
  const [createOpen, setCreateOpen] = useState(false);

  const sprintsQuery = useQuery(pmSprintsOptions(wsId));
  const sprint = (sprintsQuery.data ?? []).find((s) => s.id === sprintId);
  const sprintSummaryQuery = useQuery(sprintSummaryIssuesOptions(wsId, sprintId));
  const sprintIssues = sprintSummaryQuery.data ?? EMPTY_ISSUES;
  const { data: labels = EMPTY_LABELS } = useQuery({
    ...labelListOptions(wsId),
    enabled: Boolean(wsId),
  });

  const metrics = useMemo(
    () => computeSprintMetrics(sprintIssues, statusCatalog.categoryOf),
    [sprintIssues, statusCatalog],
  );

  const issueScope = useMemo(() => ({ type: "sprint" as const, sprintId }), [sprintId]);

  const { defaultLayout, onLayoutChanged } = useDefaultLayout({ id: SPRINT_DETAIL_LAYOUT_ID });
  const sidebarRef = usePanelRef();
  const rightSidebarShortcutTargetRef = useRef<HTMLDivElement | null>(null);
  const desktopSidebarInitialOpen = getAnimatedRightSidebarInitialOpen(true, defaultLayout);
  const {
    open: desktopSidebarOpen,
    visualOpen: desktopSidebarVisualOpen,
    motionEnabled: desktopSidebarMotionEnabled,
    beginToggle: beginDesktopSidebarToggle,
    handleResize: handleDesktopSidebarResize,
  } = useAnimatedRightSidebarState(desktopSidebarInitialOpen);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const sidebarOpen = isMobile ? mobileSidebarOpen : desktopSidebarOpen;

  useEffect(() => {
    if (isMobile) setMobileSidebarOpen(false);
  }, [isMobile]);

  const handleToggleSidebar = useCallback(() => {
    if (isMobile) {
      setMobileSidebarOpen((open) => !open);
      return;
    }
    const panel = sidebarRef.current;
    if (!panel) return;
    const nextOpen = panel.isCollapsed();
    beginDesktopSidebarToggle(nextOpen);
    window.requestAnimationFrame(() => {
      if (nextOpen) panel.expand();
      else panel.collapse();
    });
  }, [beginDesktopSidebarToggle, isMobile, sidebarRef]);

  useRightSidebarShortcut(rightSidebarShortcutTargetRef, handleToggleSidebar);

  const handleCopyLink = useCallback(() => {
    void copyText(navigation.getShareableUrl(currentPath(navigation))).then((ok) => {
      if (ok) toast.success(tProjects(($) => $.detail.toast_link_copied));
    });
  }, [navigation, tProjects]);

  const showFilteredIssues = useCallback(
    (filter: SprintBreakdownFilter) => {
      const store = getIssueSurfaceViewStore(issueScopeKey({ type: "sprint", sprintId }));
      store.getState().clearFilters();
      if (filter.kind === "assignee") {
        store.setState({ assigneeFilters: [{ type: filter.type, id: filter.id }] });
      } else if (filter.kind === "unassigned") {
        store.setState({ includeNoAssignee: true });
      } else {
        store.setState({ labelFilters: [filter.id] });
      }
      setMobileSidebarOpen(false);
    },
    [sprintId],
  );

  if (sprintsQuery.isSuccess && !sprint) {
    return (
      <div data-mc="object-page" data-type="sprint" className="flex h-full flex-col">
        <CollectionPageState
          icon={FileQuestion}
          title={t(($) => $.panels.sprints.not_found)}
          actions={
            <AppLink href={paths.projects()} className={buttonVariants({ variant: "outline", size: "sm" })}>
              {t(($) => $.panels.sprints.back_to_projects)}
            </AppLink>
          }
        />
      </div>
    );
  }

  const startRaw = sprint?.start_at?.slice(0, 10) || null;
  const endRaw = sprint?.end_at?.slice(0, 10) || null;
  const startLabel = startRaw
    ? formatDateOnly(startRaw, { month: "short", day: "numeric", year: "numeric" }, locale) || startRaw
    : "";
  const endLabel = endRaw
    ? formatDateOnly(endRaw, { month: "short", day: "numeric", year: "numeric" }, locale) || endRaw
    : "";

  const legend = [
    {
      key: "completed",
      label: tProjects(($) => $.detail.progress_panel.legend_completed),
      count: metrics.completed,
      swatch: "bg-info",
    },
    {
      key: "started",
      label: tProjects(($) => $.detail.progress_panel.legend_started),
      count: metrics.started,
      swatch: "bg-warning",
    },
    {
      key: "unstarted",
      label: tProjects(($) => $.detail.progress_panel.legend_unstarted),
      count: metrics.unstarted,
      swatch: "bg-muted",
    },
  ];
  const share = (n: number) => `${metrics.scope > 0 ? (n / metrics.scope) * 100 : 0}%`;

  const sidebarContent = (
    <div className="space-y-5">
      <div data-testid="sprint-properties">
        <ObjectPanelSection title={tProjects(($) => $.detail.section_properties)}>
          <ObjectProperty label={t(($) => $.panels.sprints.field_status)}>
            <span className="inline-flex items-center gap-1.5">
              <span
                className={cn(
                  "size-2 shrink-0 rounded-full",
                  sprint?.status === "active"
                    ? "bg-emerald-500"
                    : sprint?.status === "completed"
                      ? "bg-blue-500"
                      : "bg-muted-foreground/50",
                )}
              />
              <span className="truncate">
                {sprint ? t(($) => $.panels.sprints[sprintStatusLabelKey(sprint.status)]) : "—"}
              </span>
            </span>
          </ObjectProperty>
          <ObjectProperty label={t(($) => $.panels.sprints.field_start)}>
            <span className="inline-flex min-w-0 items-center gap-1.5">
              <CalendarClock className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              {startLabel ? (
                <span className="truncate tabular-nums">{startLabel}</span>
              ) : (
                <span className="truncate text-muted-foreground">{tProjects(($) => $.detail.no_start_date)}</span>
              )}
            </span>
          </ObjectProperty>
          <ObjectProperty label={t(($) => $.panels.sprints.field_end)}>
            <span className="inline-flex min-w-0 items-center gap-1.5">
              <CalendarDays className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              {endLabel ? (
                <span className="truncate tabular-nums">{endLabel}</span>
              ) : (
                <span className="truncate text-muted-foreground">{tProjects(($) => $.detail.no_due_date)}</span>
              )}
            </span>
          </ObjectProperty>
          <ObjectProperty label={t(($) => $.panels.sprints.field_workspace)}>
            <span className="truncate">{ws?.name ?? "—"}</span>
          </ObjectProperty>
        </ObjectPanelSection>
      </div>

      <div className="space-y-5" data-testid="sprint-insights">
        <ObjectPanelSection title={tProjects(($) => $.detail.section_progress)}>
          {metrics.scope === 0 ? (
            <div className="space-y-2">
              <div className="flex items-baseline gap-2">
                <span className="text-title font-semibold tabular-nums">0%</span>
                <span className="text-caption text-muted-foreground">{tProjects(($) => $.detail.no_issues_yet)}</span>
              </div>
              <div className="h-2 rounded-full bg-muted" />
              {metrics.cancelled > 0 && (
                <p className="text-caption text-muted-foreground">
                  {tProjects(($) => $.detail.progress_panel.cancelled_note, { count: metrics.cancelled })}
                </p>
              )}
            </div>
          ) : (
            <div className="space-y-2">
              <div className="flex items-baseline gap-2">
                <NumberFlow value={metrics.percent} suffix="%" className="text-title font-semibold tabular-nums" />
                <span className="text-caption text-muted-foreground">
                  {tProjects(($) => $.detail.progress_panel.summary, {
                    count: metrics.scope,
                    completed: metrics.completed,
                  })}
                </span>
              </div>
              <div
                className="flex h-2 overflow-hidden rounded-full bg-muted"
                role="img"
                aria-label={legend.map((item) => `${item.label} ${item.count}`).join(", ")}
              >
                <div
                  className="h-full bg-info transition-[width] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none"
                  style={{ width: share(metrics.completed) }}
                />
                <div
                  className="h-full bg-warning transition-[width] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none"
                  style={{ width: share(metrics.started) }}
                />
              </div>
              <div className="flex flex-wrap gap-x-3 gap-y-1 text-caption text-muted-foreground">
                {legend.map((item) => (
                  <span key={item.key} className="inline-flex items-center gap-1.5">
                    <span className={cn("size-2 rounded-xs", item.swatch)} aria-hidden="true" />
                    {item.label}
                    <span className="tabular-nums text-foreground">{item.count}</span>
                  </span>
                ))}
              </div>
              {metrics.cancelled > 0 && (
                <p className="text-caption text-muted-foreground">
                  {tProjects(($) => $.detail.progress_panel.cancelled_note, { count: metrics.cancelled })}
                </p>
              )}
            </div>
          )}
        </ObjectPanelSection>

        {metrics.scope > 0 && (
          <ObjectPanelSection title={tProjects(($) => $.detail.section_breakdown)}>
            <div className="space-y-2.5">
              <Tabs value={breakdownAxis} onValueChange={(v) => setBreakdownAxis(v as "assignee" | "label")}>
                <TabsList className="h-7 w-full">
                  <TabsTrigger value="assignee" className="text-caption">
                    {tProjects(($) => $.detail.progress_panel.axis_assignee)}
                  </TabsTrigger>
                  <TabsTrigger value="label" className="text-caption">
                    {tProjects(($) => $.detail.progress_panel.axis_label)}
                  </TabsTrigger>
                </TabsList>
              </Tabs>
              {breakdownAxis === "assignee" ? (
                <ul className="space-y-1" aria-label={tProjects(($) => $.detail.progress_panel.by_assignee)}>
                  {metrics.byAssignee.map((row) => {
                    const type = row.assignee_type;
                    const id = row.assignee_id;
                    return (
                      <BreakdownRow
                        key={`${type ?? "none"}:${id ?? ""}`}
                        icon={
                          type && id ? (
                            <ActorAvatar actorType={type} actorId={id} size="sm" />
                          ) : (
                            <span className="flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
                              <User className="size-3" aria-hidden="true" />
                            </span>
                          )
                        }
                        name={type && id ? getActorName(type, id) : tProjects(($) => $.detail.progress_panel.unassigned)}
                        tag={
                          type === "agent" ? (
                            <span className="ml-1.5 rounded-sm border px-1 text-micro text-muted-foreground">
                              {tProjects(($) => $.detail.progress_panel.agent_tag)}
                            </span>
                          ) : undefined
                        }
                        completed={row.completed}
                        scope={row.scope}
                        onClick={() =>
                          showFilteredIssues(type && id ? { kind: "assignee", type, id } : { kind: "unassigned" })
                        }
                      />
                    );
                  })}
                </ul>
              ) : (
                <ul className="space-y-1" aria-label={tProjects(($) => $.detail.progress_panel.by_label)}>
                  {metrics.byLabel.map((row) => {
                    const id = row.label_id;
                    const label = id ? labels.find((l) => l.id === id) : undefined;
                    return (
                      <BreakdownRow
                        key={id ?? "none"}
                        icon={
                          <span className="flex size-5 shrink-0 items-center justify-center" aria-hidden="true">
                            <span
                              className={cn(
                                "size-2.5 rounded-full",
                                !label && "border border-dashed border-muted-foreground",
                              )}
                              style={label ? { backgroundColor: label.color } : undefined}
                            />
                          </span>
                        }
                        name={id ? (label?.name ?? "…") : tProjects(($) => $.detail.progress_panel.unlabeled)}
                        completed={row.completed}
                        scope={row.scope}
                        onClick={id ? () => showFilteredIssues({ kind: "label", id }) : undefined}
                      />
                    );
                  })}
                </ul>
              )}
            </div>
          </ObjectPanelSection>
        )}
      </div>
    </div>
  );

  const sidebarToggle = (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant={sidebarOpen ? "secondary" : "ghost"}
            size="icon-sm"
            className={sidebarOpen ? "" : "text-muted-foreground"}
            aria-label={tProjects(($) => $.detail.sidebar_tooltip)}
            onClick={handleToggleSidebar}
          >
            <PanelRight />
          </Button>
        }
      />
      <TooltipContent side="bottom">{tProjects(($) => $.detail.sidebar_tooltip)}</TooltipContent>
    </Tooltip>
  );

  const issueCount = sprintSummaryQuery.data ? sprintIssues.length : (sprint?.issue_count ?? 0);

  return (
    <>
      <ResizablePanelGroup
        data-mc="object-page"
        data-type="sprint"
        orientation="horizontal"
        className="flex-1 min-h-0"
        defaultLayout={defaultLayout}
        onLayoutChanged={onLayoutChanged}
      >
        <ResizablePanel id="content" minSize="50%">
          <div ref={rightSidebarShortcutTargetRef} className="flex h-full flex-col">
            <IssueSurface
              scope={issueScope}
              modes={["list", "board", "table", "swimlane"]}
              allowCreate={false}
              renderHeader={({ controller }) => (
                <SprintSurfaceHeader
                  sprint={sprint}
                  issueCount={issueCount}
                  controller={controller}
                  onCopyLink={handleCopyLink}
                  onOpenCreateSprint={() => setCreateOpen(true)}
                  trailing={sidebarToggle}
                />
              )}
              renderEmpty={() => (
                <CollectionPageState
                  icon={ListTodo}
                  title={t(($) => $.panels.sprints.empty)}
                />
              )}
            />
          </div>
        </ResizablePanel>
        {!isMobile && <ResizableHandle />}
        {!isMobile && (
          <ResizablePanel
            id="sidebar"
            {...rightSidebarPanelMotionProps}
            data-right-sidebar-motion={desktopSidebarMotionEnabled ? "enabled" : undefined}
            defaultSize={desktopSidebarOpen ? 320 : 0}
            minSize={260}
            maxSize={420}
            collapsible
            groupResizeBehavior="preserve-pixel-size"
            panelRef={sidebarRef}
            onResize={handleDesktopSidebarResize}
          >
            <AnimatedRightSidebar open={desktopSidebarVisualOpen} motionEnabled={desktopSidebarMotionEnabled}>
              {sidebarContent}
            </AnimatedRightSidebar>
          </ResizablePanel>
        )}
        {isMobile && (
          <Sheet open={mobileSidebarOpen} onOpenChange={setMobileSidebarOpen}>
            <SheetContent side="right" showCloseButton={false} className="w-[320px] overflow-y-auto p-4">
              {sidebarContent}
            </SheetContent>
          </Sheet>
        )}
      </ResizablePanelGroup>

      <SprintCreateDialog
        wsId={wsId}
        open={createOpen}
        onOpenChange={setCreateOpen}
        onCreated={(sp) => navigation.push(paths.sprintDetail(sp.id))}
      />
    </>
  );
}
