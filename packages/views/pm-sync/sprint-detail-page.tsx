"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, CalendarDays, Loader2, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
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

export function SprintDetailPage({ sprintId }: { sprintId: string }) {
  const { t } = useT("layout");
  const { t: tIssues } = useT("issues");
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const statusCatalog = useIssueStatuses(wsId);
  const [createOpen, setCreateOpen] = useState(false);

  const sprintsQuery = useQuery(pmSprintsOptions(wsId));
  const sprint = (sprintsQuery.data ?? []).find((s) => s.id === sprintId);

  const tasksQuery = useQuery({
    queryKey: ["pm-sprint-tasks", wsId, sprintId],
    queryFn: () => api.listIssues({ workspace_id: wsId, sprint_id: sprintId, limit: 200 }),
    enabled: Boolean(wsId && sprintId),
  });
  const issues = tasksQuery.data?.issues ?? [];

  return (
    <div className="flex h-full min-h-0 flex-col" data-mc="object-page" data-type="sprint">
      <PageHeader>
        <div className="flex min-w-0 flex-1 items-center gap-2 px-2">
          <Button variant="ghost" size="icon-xs" aria-label={t(($) => $.panels.sprints.back_to_projects)} nativeButton={false} render={<AppLink href={paths.projects()} />}>
            <ArrowLeft className="size-4" />
          </Button>
          <CalendarDays className="size-4 shrink-0 text-muted-foreground" />
          <h1 className="truncate text-title-md font-semibold">{sprint?.name ?? t(($) => $.panels.sprints.loading)}</h1>
          {sprint ? (
            <span className="shrink-0 rounded-full border px-2 py-0.5 text-caption text-muted-foreground">
              {t(($) => $.panels.sprints[`status_${sprint.status}` as "status_active"])}
            </span>
          ) : null}
        </div>
        <Button variant="outline" size="sm" onClick={() => setCreateOpen(true)}>
          <Plus className="size-3.5" />
          {t(($) => $.panels.sprints.create_title)}
        </Button>
      </PageHeader>

      <div className="flex min-h-0 flex-1">
        {/* Center: all tasks in this sprint, styled like the project task list */}
        <main className="min-w-0 flex-1 overflow-y-auto">
          <div className={PAGE_GUTTER}>
            <div className="mb-2 flex items-center justify-between px-2 text-caption text-muted-foreground">
              <span>{t(($) => $.panels.sprints.tasks_heading)}</span>
              <span>{String(t(($) => $.panels.sprints.task_count, { count: tasksQuery.data?.total ?? issues.length }))}</span>
            </div>
            {tasksQuery.isLoading ? (
              <div className="flex items-center justify-center py-16">
                <Loader2 className="size-5 animate-spin text-muted-foreground" />
              </div>
            ) : issues.length === 0 ? (
              <div className="flex items-center justify-center rounded-lg border border-dashed py-16 text-caption text-muted-foreground">
                {t(($) => $.panels.sprints.empty)}
              </div>
            ) : (
              <div className="overflow-hidden rounded-lg border">
                <div className="grid grid-cols-[110px_minmax(0,1fr)_180px_140px_110px] items-center gap-3 border-b bg-muted/40 px-3 py-2 text-caption text-muted-foreground">
                  <span>{t(($) => $.panels.sprints.col_status)}</span>
                  <span>{t(($) => $.panels.sprints.col_title)}</span>
                  <span>{t(($) => $.panels.sprints.col_labels)}</span>
                  <span>{tIssues(($) => $.detail.prop_assignee)}</span>
                  <span className="text-right">{t(($) => $.panels.sprints.col_due)}</span>
                </div>
                {issues.map((issue) => (
                  <AppLink
                    key={issue.id}
                    href={paths.issueDetail(issueRouteRef(issue))}
                    className="grid grid-cols-[110px_minmax(0,1fr)_180px_140px_110px] items-center gap-3 border-b px-3 py-2 text-body transition-colors last:border-b-0 hover:bg-accent/50"
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <StatusIcon status={issue.status} category={statusCatalog.categoryOf(issue.status)} className="size-4 shrink-0" />
                      <span className="truncate text-caption text-muted-foreground">{issue.identifier}</span>
                    </span>
                    <span className="truncate font-medium">{issue.title}</span>
                    <span className="flex min-w-0 flex-wrap gap-1">
                      {(issue.labels ?? []).map((lbl) => (
                        <span key={lbl.id} className="rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">
                          {lbl.name}
                        </span>
                      ))}
                    </span>
                    <span className="flex min-w-0 items-center gap-1.5">
                      {issue.assignee_id && issue.assignee_type ? (
                        <ActorAvatar actorType={issue.assignee_type} actorId={issue.assignee_id} size="sm" enableHoverCard />
                      ) : (
                        <span className="text-caption text-muted-foreground">—</span>
                      )}
                    </span>
                    <span className="text-right text-caption text-muted-foreground">{issue.due_date ?? "—"}</span>
                  </AppLink>
                ))}
              </div>
            )}
          </div>
        </main>

        {/* Right properties sidebar — same primitive as ProjectPropertiesPanel */}
        <aside className="hidden w-80 shrink-0 overflow-y-auto border-l bg-card/30 p-4 lg:block">
          <ObjectPanelSection title={t(($) => $.panels.sprints.prop_section)}>
            <ObjectProperty label={t(($) => $.panels.sprints.field_status)}>
              <span className="rounded-full border px-2 py-0.5 text-caption">
                {sprint ? t(($) => $.panels.sprints[`status_${sprint.status}` as "status_active"]) : "—"}
              </span>
            </ObjectProperty>
            <ObjectProperty label={t(($) => $.panels.sprints.field_start)}>
              <span>{sprint?.start_at?.slice(0, 10) ?? "—"}</span>
            </ObjectProperty>
            <ObjectProperty label={t(($) => $.panels.sprints.field_end)}>
              <span>{sprint?.end_at?.slice(0, 10) ?? "—"}</span>
            </ObjectProperty>
            <ObjectProperty label={t(($) => $.panels.sprints.field_workspace)}>
              <span className="truncate">{ws?.name ?? "—"}</span>
            </ObjectProperty>
            <ObjectProperty label={t(($) => $.panels.sprints.col_status)}>
              <span>{String(t(($) => $.panels.sprints.task_count, { count: tasksQuery.data?.total ?? issues.length }))}</span>
            </ObjectProperty>
          </ObjectPanelSection>
        </aside>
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
