"use client";

import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, CalendarDays, Loader2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { api } from "@multica/core/api";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { pmSprintsOptions } from "@multica/core/pm-sync";
import { AppLink } from "../navigation";
import { useT } from "../i18n";

export function SprintDetailPage({ sprintId }: { sprintId: string }) {
  const { t } = useT("layout");
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const paths = useWorkspacePaths();
  const statusCatalog = useIssueStatuses(wsId);

  const sprintsQuery = useQuery(pmSprintsOptions(wsId));
  const sprint = (sprintsQuery.data ?? []).find((s) => s.id === sprintId);

  const tasksQuery = useQuery({
    queryKey: ["pm-sprint-tasks", wsId, sprintId],
    queryFn: () => api.listIssues({ workspace_id: wsId, sprint_id: sprintId, limit: 200 }),
    enabled: Boolean(wsId && sprintId),
  });
  const issues = tasksQuery.data?.issues ?? [];

  return (
    <div className="flex h-full flex-col overflow-y-auto p-6">
      <div className="mb-5">
        <Button variant="link" size="sm" className="h-auto px-0 text-muted-foreground" nativeButton={false} render={<AppLink href={paths.projects()} />}>
          <ArrowLeft className="size-3.5" />
          {t(($) => $.panels.sprints.back_to_projects)}
        </Button>
      </div>

      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-2">
          <h1 className="text-title-xl font-semibold tracking-tight">{sprint?.name ?? t(($) => $.panels.sprints.loading)}</h1>
          <div className="flex flex-wrap items-center gap-4 text-caption text-muted-foreground">
            {sprint?.start_at || sprint?.end_at ? (
              <span className="inline-flex items-center gap-1.5">
                <CalendarDays className="size-3.5" />
                {sprint.start_at?.slice(0, 10) ?? "…"} → {sprint.end_at?.slice(0, 10) ?? "…"}
              </span>
            ) : null}
            <span>{String(t(($) => $.panels.sprints.task_count, { count: tasksQuery.data?.total ?? issues.length }))}</span>
          </div>
        </div>
        {sprint ? (
          <span className="rounded-full border px-3 py-1 text-caption">
            {t(($) => $.panels.sprints[`status_${sprint.status}` as "status_active"])}
          </span>
        ) : null}
      </div>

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
    </div>
  );
}
