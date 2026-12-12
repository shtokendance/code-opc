"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { CalendarDays, CheckCircle2, Circle, Loader2, Play } from "@multica/ui/icons";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { api } from "@multica/core/api";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { pmSprintsOptions, type PMSprint } from "@multica/core/pm-sync";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { PanelList, PanelSection } from "../panel-nav";

function SprintStatusIcon({ status }: { status: string }) {
  if (status === "active") return <Play className="size-3.5 text-emerald-600" />;
  if (status === "completed") return <CheckCircle2 className="size-3.5 text-muted-foreground" />;
  return <Circle className="size-3.5 text-muted-foreground/70" />;
}

export function SprintsSection({ wsId }: { wsId: string }) {
  const { t } = useT("layout");
  const [collapsed, setCollapsed] = useState(false);
  const [activeSprint, setActiveSprint] = useState<PMSprint | null>(null);
  const sprintsQuery = useQuery(pmSprintsOptions(wsId));
  const sprints = sprintsQuery.data ?? [];

  if (sprints.length === 0) return null;

  return (
    <>
      <PanelSection
        label={t(($) => $.nav.sprints)}
        collapsed={collapsed}
        onCollapsedChange={setCollapsed}
      >
        <PanelList>
          {sprints.map((sp) => (
            <li key={sp.id}>
              <button
                type="button"
                onClick={() => setActiveSprint(sp)}
                className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-caption hover:bg-accent"
              >
                <SprintStatusIcon status={sp.status} />
                <span className="min-w-0 flex-1 truncate">{sp.name}</span>
                <span className="shrink-0 text-muted-foreground">{sp.issue_count}</span>
              </button>
            </li>
          ))}
        </PanelList>
      </PanelSection>

      <SprintTasksDialog wsId={wsId} sprint={activeSprint} onClose={() => setActiveSprint(null)} />
    </>
  );
}

function SprintTasksDialog({
  wsId,
  sprint,
  onClose,
}: {
  wsId: string;
  sprint: PMSprint | null;
  onClose: () => void;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const tasksQuery = useQuery({
    queryKey: ["pm-sprint-tasks", wsId, sprint?.id ?? ""],
    queryFn: () => api.listIssues({ workspace_id: wsId, sprint_id: sprint!.id, limit: 100 }),
    enabled: Boolean(wsId && sprint?.id),
  });
  const issues = tasksQuery.data?.issues ?? [];

  return (
    <Dialog open={Boolean(sprint)} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <CalendarDays className="size-4" />
            {sprint?.name}
          </DialogTitle>
          <DialogDescription>
            {t(($) => $.panels.sprints.task_count, { count: tasksQuery.data?.total ?? sprint?.issue_count ?? 0 })}
          </DialogDescription>
        </DialogHeader>
        {tasksQuery.isLoading ? (
          <div className="flex justify-center py-8">
            <Loader2 className="size-5 animate-spin text-muted-foreground" />
          </div>
        ) : issues.length === 0 ? (
          <p className="py-6 text-center text-caption text-muted-foreground">{t(($) => $.panels.sprints.empty)}</p>
        ) : (
          <div className="max-h-96 divide-y overflow-y-auto rounded-md border">
            {issues.map((issue) => (
              <AppLink
                key={issue.id}
                href={p.issueDetail(issueRouteRef(issue))}
                onClick={onClose}
                className="flex items-center gap-3 px-3 py-2 text-body hover:bg-accent"
              >
                <span className="shrink-0 text-caption text-muted-foreground">{issue.identifier}</span>
                <span className="min-w-0 flex-1 truncate">{issue.title}</span>
                <span className="shrink-0 text-caption text-muted-foreground">{issue.status}</span>
              </AppLink>
            ))}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
