"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, Circle, Play, Plus } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { useWorkspacePaths } from "@multica/core/paths";
import { pmSprintsOptions, pmWorkspaceBindingOptions } from "@multica/core/pm-sync";
import { SprintCreateDialog } from "../../pm-sync/sprint-create-dialog";
import { useT } from "../../i18n";
import { PanelCount, PanelLink, PanelList, PanelSection, isPathWithin } from "../panel-nav";
import { useNavigation } from "../../navigation";

function SprintStatusIcon({ status }: { status: string }) {
  if (status === "active") return <Play className="size-3.5 text-emerald-600" />;
  if (status === "completed") return <CheckCircle2 className="size-3.5 text-muted-foreground" />;
  return <Circle className="size-3.5 text-muted-foreground/70" />;
}

export function SprintsSection({ wsId }: { wsId: string }) {
  const { t } = useT("layout");
  const [collapsed, setCollapsed] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const { pathname } = navigation;
  const bindingQuery = useQuery(pmWorkspaceBindingOptions(wsId));
  const sprintsQuery = useQuery(pmSprintsOptions(wsId));
  const sprints = sprintsQuery.data ?? [];

  // Only workspaces with a configured PM provider expose Feishu sprint sync.
  if (!bindingQuery.data?.bound && sprints.length === 0) {
    return null;
  }

  return (
    <>
      <PanelSection
        label={t(($) => $.nav.sprints)}
        collapsed={collapsed}
        onCollapsedChange={setCollapsed}
        action={
          bindingQuery.data?.bidirectional ? (
            <IconButton
              label={t(($) => $.panels.sprints.create_title)}
              size="icon-xs"
              className="text-muted-foreground"
              onClick={() => setCreateOpen(true)}
            >
              <Plus />
            </IconButton>
          ) : undefined
        }
      >
        {sprints.length === 0 ? (
          <li className="px-2 py-1.5 text-caption text-muted-foreground">{t(($) => $.panels.sprints.empty)}</li>
        ) : (
          <PanelList>
            {sprints.map((sp) => (
              <PanelLink
                key={sp.id}
                href={paths.sprintDetail(sp.id)}
                label={sp.name}
                icon={<SprintStatusIcon status={sp.status} />}
                active={isPathWithin(pathname, paths.sprintDetail(sp.id))}
                trailing={<PanelCount value={sp.issue_count} />}
              />
            ))}
          </PanelList>
        )}
      </PanelSection>

      <SprintCreateDialog
        wsId={wsId}
        open={createOpen}
        onOpenChange={setCreateOpen}
        onCreated={(sp) => navigation.push(paths.sprintDetail(sp.id))}
      />
    </>
  );
}
