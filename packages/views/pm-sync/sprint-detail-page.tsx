"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { CalendarDays, CheckCircle2, Circle, LayoutGrid, List, Loader2, PanelRight, Play, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { pmSprintsOptions } from "@multica/core/pm-sync";
import { ActorAvatar } from "../common/actor-avatar";
import { StatusIcon } from "../issues/components/status-icon";
import { ObjectPanelSection, ObjectProperty } from "../layout/object-page";
import { PageHeader, PAGE_GUTTER } from "../layout/page-header";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import { SprintCreateDialog } from "./sprint-create-dialog";

type SprintTab = "tasks" | "overview";

export function SprintDetailPage({ sprintId }: { sprintId: string }) {
  const { t } = useT("layout");
  const { t: tIssues } = useT("issues");
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const statusCatalog = useIssueStatuses(wsId);
  const [tab, setTab] = useState<SprintTab>("tasks");
  const [boardMode, setBoardMode] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [createOpen, setCreateOpen] = useState(false);

  const sprintsQuery = useQuery(pmSprintsOptions(wsId));
  const sprint = (sprintsQuery.data ?? []).find((s) => s.id === sprintId);

  const tasksQuery = useQuery({
    queryKey: ["pm-sprint-tasks", wsId, sprintId],
    queryFn: () => api.listIssues({ workspace_id: wsId, sprint_id: sprintId, limit: 200 }),
    enabled: Boolean(wsId && sprintId),
  });
  const issues = useMemo(() => tasksQuery.data?.issues ?? [], [tasksQuery.data]);

  const progress = useMemo(() => {
    let done = 0;
    let started = 0;
    let unstarted = 0;
    for (const i of issues) {
      const cat = statusCatalog.categoryOf(i.status);
      if (cat === "done" || cat === "closed") done++;
      else if (cat === "started") started++;
      else unstarted++;
    }
    const total = issues.length;
    return {
      done,
      started,
      unstarted,
      total,
      pct: total > 0 ? Math.round(((done + started * 0.5) / total) * 100) : 0,
    };
  }, [issues, statusCatalog]);

  const groups = useMemo(
    () => [
      { key: "started", label: tIssues(($) => $.status.in_progress), items: issues.filter((i) => statusCatalog.categoryOf(i.status) === "started") },
      { key: "unstarted", label: tIssues(($) => $.status.todo), items: issues.filter((i) => statusCatalog.categoryOf(i.status) === "unstarted") },
      { key: "done", label: tIssues(($) => $.status.done), items: issues.filter((i) => { const c = statusCatalog.categoryOf(i.status); return c === "done" || c === "closed"; }) },
    ],
    [issues, statusCatalog, tIssues],
  );

  return (
    <div className="flex h-full min-h-0 flex-col" data-mc="object-page" data-type="sprint">
      <PageHeader>
        <div className="flex min-w-0 flex-1 items-center gap-2 px-2">
          <CalendarDays className="size-4 shrink-0 text-muted-foreground" />
          <h1 className="max-w-64 truncate text-title-md font-semibold">{sprint?.name ?? t(($) => $.panels.sprints.loading)}</h1>
          <nav className="ml-4 flex h-full items-center gap-1 self-stretch">
            <button
              type="button"
              onClick={() => setTab("overview")}
              className={cn("h-full border-b-2 px-2.5 text-caption transition-colors", tab === "overview" ? "border-foreground font-medium text-foreground" : "border-transparent text-muted-foreground hover:text-foreground")}
            >
              {t(($) => $.panels.sprints.tab_overview)}
            </button>
            <button
              type="button"
              onClick={() => setTab("tasks")}
              className={cn("h-full border-b-2 px-2.5 text-caption transition-colors", tab === "tasks" ? "border-foreground font-medium text-foreground" : "border-transparent text-muted-foreground hover:text-foreground")}
            >
              {t(($) => $.panels.sprints.tab_tasks)} <span className="ml-1 text-muted-foreground">{progress.total}</span>
            </button>
          </nav>
        </div>
        <div className="flex items-center gap-1.5">
          <Button variant="outline" size="sm" onClick={() => setCreateOpen(true)}>
            <Plus className="size-3.5" />
            {t(($) => $.panels.sprints.create_title)}
          </Button>
          <Button variant="ghost" size="icon-sm" aria-label={t(($) => $.panels.sprints.toggle_sidebar)} onClick={() => setSidebarOpen((v) => !v)}>
            <PanelRight className="size-4" />
          </Button>
        </div>
      </PageHeader>

      <div className="flex min-h-0 flex-1">
        <main className="min-w-0 flex-1 overflow-y-auto">
          {tab === "overview" ? (
            <div className={cn("max-w-2xl space-y-4 py-6", PAGE_GUTTER)}>
              <h2 className="text-title-lg font-semibold">{sprint?.name}</h2>
              <div className="grid grid-cols-2 gap-4 rounded-lg border p-4 text-body">
                <div><div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.field_status)}</div>{sprint ? t(($) => $.panels.sprints[`status_${sprint.status}` as "status_active"]) : "—"}</div>
                <div><div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.field_workspace)}</div>{ws?.name}</div>
                <div><div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.field_start)}</div>{sprint?.start_at?.slice(0, 10) ?? "—"}</div>
                <div><div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.field_end)}</div>{sprint?.end_at?.slice(0, 10) ?? "—"}</div>
              </div>
            </div>
          ) : (
            <div className={cn("py-4", PAGE_GUTTER)}>
              <div className="mb-3 flex items-center justify-between px-2">
                <span className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.tasks_heading)}</span>
                <div className="flex items-center gap-1 rounded-md border p-0.5">
                  <Button variant={boardMode ? "ghost" : "secondary"} size="icon-xs" aria-label={t(($) => $.panels.sprints.view_list)} onClick={() => setBoardMode(false)}>
                    <List className="size-3.5" />
                  </Button>
                  <Button variant={boardMode ? "secondary" : "ghost"} size="icon-xs" aria-label={t(($) => $.panels.sprints.view_board)} onClick={() => setBoardMode(true)}>
                    <LayoutGrid className="size-3.5" />
                  </Button>
                </div>
              </div>

              {tasksQuery.isLoading ? (
                <div className="flex justify-center py-16"><Loader2 className="size-5 animate-spin text-muted-foreground" /></div>
              ) : issues.length === 0 ? (
                <div className="flex justify-center rounded-lg border border-dashed py-16 text-caption text-muted-foreground">{t(($) => $.panels.sprints.empty)}</div>
              ) : boardMode ? (
                <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
                  {groups.map((g) => (
                    <div key={g.key} className="rounded-lg bg-muted/30 p-2.5">
                      <div className="mb-2 flex items-center justify-between px-1 text-caption font-medium">
                        <span>{g.label}</span><span className="text-muted-foreground">{g.items.length}</span>
                      </div>
                      <div className="space-y-2">
                        {g.items.map((issue) => (
                          <AppLink key={issue.id} href={paths.issueDetail(issueRouteRef(issue))} className="block space-y-2 rounded-md border bg-card p-2.5 transition-colors hover:border-primary/40">
                            <div className="flex items-center gap-1.5 text-caption text-muted-foreground">
                              <StatusIcon status={issue.status} category={statusCatalog.categoryOf(issue.status)} className="size-3.5" />
                              {issue.identifier}
                            </div>
                            <div className="line-clamp-2 text-body font-medium">{issue.title}</div>
                            <div className="flex flex-wrap gap-1">
                              {(issue.labels ?? []).map((lbl) => (
                                <span key={lbl.id} className="rounded-full bg-muted px-1.5 py-0.5 text-caption text-muted-foreground">{lbl.name}</span>
                              ))}
                            </div>
                          </AppLink>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              ) : (
                <div className="overflow-hidden rounded-lg border">
                  {issues.map((issue) => (
                    <AppLink
                      key={issue.id}
                      href={paths.issueDetail(issueRouteRef(issue))}
                      className="flex items-center gap-3 border-b px-3 py-2 text-body transition-colors last:border-b-0 hover:bg-accent/50"
                    >
                      <StatusIcon status={issue.status} category={statusCatalog.categoryOf(issue.status)} className="size-4 shrink-0" />
                      <span className="w-20 shrink-0 truncate text-caption text-muted-foreground">{issue.identifier}</span>
                      <span className="min-w-0 flex-1 truncate font-medium">{issue.title}</span>
                      <span className="flex shrink-0 gap-1">
                        {(issue.labels ?? []).map((lbl) => (
                          <span key={lbl.id} className="rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">{lbl.name}</span>
                        ))}
                      </span>
                      {issue.assignee_id && issue.assignee_type ? (
                        <ActorAvatar actorType={issue.assignee_type} actorId={issue.assignee_id} size="sm" enableHoverCard />
                      ) : null}
                      <span className="w-20 shrink-0 text-right text-caption text-muted-foreground">{issue.due_date ?? ""}</span>
                    </AppLink>
                  ))}
                </div>
              )}
            </div>
          )}
        </main>

        {sidebarOpen ? (
          <aside className="hidden w-72 shrink-0 overflow-y-auto border-l bg-card/30 p-4 lg:block">
            <ObjectPanelSection title={t(($) => $.panels.sprints.prop_section)}>
              <ObjectProperty label={t(($) => $.panels.sprints.field_status)}>
                <span className="inline-flex items-center gap-1.5">
                  <span className={cn("size-2 rounded-full", sprint?.status === "active" ? "bg-emerald-500" : sprint?.status === "completed" ? "bg-blue-500" : "bg-muted-foreground/50")} />
                  {sprint ? t(($) => $.panels.sprints[`status_${sprint.status}` as "status_active"]) : "—"}
                </span>
              </ObjectProperty>
              <ObjectProperty label={t(($) => $.panels.sprints.field_workspace)}>
                <span className="truncate">{ws?.name ?? "—"}</span>
              </ObjectProperty>
              <ObjectProperty label={t(($) => $.panels.sprints.field_start)}>
                <span>{sprint?.start_at?.slice(0, 10) ?? "—"}</span>
              </ObjectProperty>
              <ObjectProperty label={t(($) => $.panels.sprints.field_end)}>
                <span>{sprint?.end_at?.slice(0, 10) ?? "—"}</span>
              </ObjectProperty>
            </ObjectPanelSection>

            <ObjectPanelSection title={t(($) => $.panels.sprints.progress_section)}>
              <div className="space-y-2 px-0.5">
                <div className="flex items-baseline gap-2">
                  <span className="text-title-lg font-semibold">{progress.pct}%</span>
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.panels.sprints.progress_summary, { done: progress.done, total: progress.total })}
                  </span>
                </div>
                <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                  <div className="h-full bg-emerald-500 transition-all" style={{ width: `${progress.total > 0 ? (progress.done / progress.total) * 100 : 0}%` }} />
                </div>
                <div className="flex flex-wrap gap-3 text-caption text-muted-foreground">
                  <span className="inline-flex items-center gap-1"><CheckCircle2 className="size-3 text-blue-500" />{t(($) => $.panels.sprints.status_completed)} {progress.done}</span>
                  <span className="inline-flex items-center gap-1"><Play className="size-3 text-amber-500" />{t(($) => $.panels.sprints.status_active)} {progress.started}</span>
                  <span className="inline-flex items-center gap-1"><Circle className="size-3" />{t(($) => $.panels.sprints.status_planned)} {progress.unstarted}</span>
                </div>
              </div>
            </ObjectPanelSection>
          </aside>
        ) : null}
      </div>

      <SprintCreateDialog
        wsId={wsId}
        open={createOpen}
        onOpenChange={setCreateOpen}
        onCreated={(sp) => navigation.push(paths.sprintDetail(sp.id))}
      />
    </div>
  );
}
