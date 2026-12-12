"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, CalendarDays, Loader2, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { api } from "@multica/core/api";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { pmSprintsOptions } from "@multica/core/pm-sync";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import { SprintCreateDialog } from "./sprint-create-dialog";

export function SprintDetailPage({ sprintId }: { sprintId: string }) {
  const { t } = useT("layout");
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
    <div className="flex h-full min-h-0">
      {/* Left column: sprint summary & properties (mirrors project overview column) */}
      <aside className="flex w-72 shrink-0 flex-col gap-5 overflow-y-auto border-r bg-muted/10 p-5">
        <Button variant="link" size="sm" className="h-auto self-start px-0 text-muted-foreground" nativeButton={false} render={<AppLink href={paths.projects()} />}>
          <ArrowLeft className="size-3.5" />
          {t(($) => $.panels.sprints.back_to_projects)}
        </Button>

        <div className="space-y-2">
          <div className="flex size-10 items-center justify-center rounded-lg border bg-card">
            <CalendarDays className="size-5 text-muted-foreground" />
          </div>
          <h1 className="text-title-lg font-semibold leading-snug">{sprint?.name ?? t(($) => $.panels.sprints.loading)}</h1>
          {sprint ? (
            <span className="inline-flex rounded-full border px-2.5 py-0.5 text-caption">
              {t(($) => $.panels.sprints[`status_${sprint.status}` as "status_active"])}
            </span>
          ) : null}
        </div>

        <div className="space-y-3 border-t pt-4 text-body">
          <div className="space-y-1">
            <div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.field_start)}</div>
            <div>{sprint?.start_at?.slice(0, 10) ?? "—"}</div>
          </div>
          <div className="space-y-1">
            <div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.field_end)}</div>
            <div>{sprint?.end_at?.slice(0, 10) ?? "—"}</div>
          </div>
          <div className="space-y-1">
            <div className="text-caption text-muted-foreground">{t(($) => $.panels.sprints.col_status)}</div>
            <div>{String(t(($) => $.panels.sprints.task_count, { count: tasksQuery.data?.total ?? issues.length }))}</div>
          </div>
        </div>

        <Button variant="outline" size="sm" onClick={() => setCreateOpen(true)}>
          <Plus className="size-3.5" />
          {t(($) => $.panels.sprints.create_title)}
        </Button>
      </aside>

      {/* Right column: all tasks in this sprint */}
      <section className="flex min-w-0 flex-1 flex-col overflow-y-auto p-6">
        <h2 className="mb-4 text-title-md font-semibold">{t(($) => $.panels.sprints.tasks_heading)}</h2>
        {tasksQuery.isLoading ? (
          <div className="flex flex-1 items-center justify-center">
            <Loader2 className="size-6 animate-spin text-muted-foreground" />
          </div>
        ) : issues.length === 0 ? (
          <div className="flex flex-1 items-center justify-center rounded-lg border border-dashed text-caption text-muted-foreground">
            {t(($) => $.panels.sprints.empty)}
          </div>
        ) : (
          <div className="overflow-hidden rounded-lg border">
            <table className="w-full text-body">
              <thead className="bg-muted/40 text-caption text-muted-foreground">
                <tr>
                  <th className="px-4 py-2.5 text-left font-medium">{t(($) => $.panels.sprints.col_id)}</th>
                  <th className="px-4 py-2.5 text-left font-medium">{t(($) => $.panels.sprints.col_title)}</th>
                  <th className="px-4 py-2.5 text-left font-medium">{t(($) => $.panels.sprints.col_labels)}</th>
                  <th className="px-4 py-2.5 text-left font-medium">{t(($) => $.panels.sprints.col_status)}</th>
                  <th className="px-4 py-2.5 text-left font-medium">{t(($) => $.panels.sprints.col_due)}</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {issues.map((issue) => (
                  <tr key={issue.id} className="transition-colors hover:bg-accent/50">
                    <td className="px-4 py-2.5 text-caption text-muted-foreground">
                      <AppLink href={paths.issueDetail(issueRouteRef(issue))}>{issue.identifier}</AppLink>
                    </td>
                    <td className="max-w-md px-4 py-2.5">
                      <AppLink href={paths.issueDetail(issueRouteRef(issue))} className="block truncate font-medium hover:text-primary">
                        {issue.title}
                      </AppLink>
                    </td>
                    <td className="px-4 py-2.5">
                      <div className="flex flex-wrap gap-1">
                        {(issue.labels ?? []).map((lbl) => (
                          <span key={lbl.id} className="rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">
                            {lbl.name}
                          </span>
                        ))}
                      </div>
                    </td>
                    <td className="px-4 py-2.5 text-caption">{statusCatalog.labelOf(issue.status)}</td>
                    <td className="px-4 py-2.5 text-caption text-muted-foreground">{issue.due_date ?? "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <SprintCreateDialog
        wsId={wsId}
        open={createOpen}
        onOpenChange={setCreateOpen}
        onCreated={(sp) => navigation.push(paths.sprintDetail(sp.id))}
      />
    </div>
  );
}
