"use client";

import { useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { memberListOptions } from "@multica/core/workspace/queries";
import { usePreviewPMCount } from "@multica/core/pm-sync";
import { useT } from "../../i18n";
import { scopeFromDays } from "../pm-backfill-dialog";
import type { WizardDraft } from "../pm-sync-wizard";

export function StepImportOptions({
  wsId,
  draft,
  onChange,
  onPreviewPendingChange,
}: {
  wsId: string;
  draft: WizardDraft;
  onChange: (patch: Partial<WizardDraft>) => void;
  onPreviewPendingChange?: (pending: boolean) => void;
}) {
  const { t } = useT("settings");
  const membersQuery = useQuery(memberListOptions(wsId));
  const members = membersQuery.data ?? [];
  const previewMutation = usePreviewPMCount();
  const scope = scopeFromDays(draft.days, draft.onlyOpen);
  const estimate = previewMutation.data;
  const previewPending = previewMutation.isPending;

  useEffect(() => {
    onPreviewPendingChange?.(previewPending);
    return () => onPreviewPendingChange?.(false);
  }, [previewPending, onPreviewPendingChange]);

  useEffect(() => {
    if (!draft.importHistory || !draft.connectionId || !draft.spaceKey) return;
    const timer = window.setTimeout(() => {
      previewMutation.mutate({
        connectionId: draft.connectionId,
        projectKey: draft.spaceKey,
        filter: { work_item_types: draft.workItemTypes, ...scope },
      });
    }, 400);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [draft.importHistory, draft.connectionId, draft.spaceKey, draft.workItemTypes.join(","), draft.days, draft.onlyOpen]);

  const rangeOptions = [
    { value: "7", label: t(($) => $.pm_sync.range_7d) },
    { value: "30", label: t(($) => $.pm_sync.range_30d) },
    { value: "90", label: t(($) => $.pm_sync.range_90d) },
    { value: "all", label: t(($) => $.pm_sync.range_all) },
  ];
  const sprintOptions = [
    { value: "all", label: t(($) => $.pm_sync.io_all_sprints) },
    ...draft.sprints.map((sp) => ({ value: sp.id, label: sp.name })),
  ];
  const dagOptions = [
    { value: "lazy", label: t(($) => $.pm_sync.io_dag_lazy) },
    { value: "batch", label: t(($) => $.pm_sync.io_dag_batch) },
  ];
  const memberOptions = members.map((m) => ({ value: m.user_id, label: m.name || m.email }));

  return (
    <div className="space-y-5">
      <h3 className="text-title-md font-semibold">{t(($) => $.pm_sync.io_heading)}</h3>

      <label className="flex items-start gap-2.5">
        <Checkbox
          className="mt-0.5"
          checked={draft.importHistory}
          onCheckedChange={(c) => onChange({ importHistory: Boolean(c) })}
        />
        <span>
          <span className="block text-body font-medium">{t(($) => $.pm_sync.io_history)}</span>
          <span className="block text-caption text-muted-foreground">{t(($) => $.pm_sync.io_history_desc)}</span>
        </span>
      </label>

      {draft.importHistory ? (
        <div className="space-y-3 rounded-lg border bg-muted/20 p-4">
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label>{t(($) => $.pm_sync.time_range)}</Label>
              <Select items={rangeOptions} value={draft.days} onValueChange={(v) => onChange({ days: v ?? "30" })}>
                <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {rangeOptions.map((o) => (
                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label>{t(($) => $.pm_sync.io_sprint)}</Label>
              <Select
                items={sprintOptions}
                value={draft.sprintIDs[0] ?? "all"}
                onValueChange={(v) => onChange({ sprintIDs: !v || v === "all" ? [] : [v] })}
              >
                <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {sprintOptions.map((o) => (
                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <label className="flex items-center gap-2 text-body">
            <Checkbox checked={draft.onlyOpen} onCheckedChange={(c) => onChange({ onlyOpen: Boolean(c) })} />
            {t(($) => $.pm_sync.io_only_open)}
          </label>
          <div className="flex items-center justify-between rounded-md border bg-card px-3 py-2 text-caption">
            <span className={estimate && estimate.total > 2000 ? "text-amber-600" : "text-muted-foreground"}>
              {previewMutation.isPending
                ? t(($) => $.pm_sync.io_estimating)
                : estimate
                  ? t(($) => $.pm_sync.io_estimate, {
                      count: estimate.total,
                      breakdown: Object.entries(estimate.by_type)
                        .map(([k, v]) => `${draft.availableTypes.find((t) => t.key === k)?.name ?? k} ${v}`)
                        .join(" · "),
                      warn: estimate.total > 2000 ? t(($) => $.pm_sync.io_warn_narrow) : "",
                    })
                  : t(($) => $.pm_sync.io_estimate_idle)}
            </span>
            <Button
              variant="ghost"
              size="xs"
              disabled={previewMutation.isPending}
              onClick={() =>
                previewMutation.mutate({
                  connectionId: draft.connectionId,
                  projectKey: draft.spaceKey,
                  filter: { work_item_types: draft.workItemTypes, ...scope },
                })
              }
            >
              {t(($) => $.pm_sync.io_reestimate)}
            </Button>
          </div>
        </div>
      ) : null}

      <div className="space-y-3">
        <Label>{t(($) => $.pm_sync.io_rules)}</Label>
        <div className="space-y-2 rounded-lg border p-4">
          <label className="flex items-center gap-2 text-body">
            <Checkbox
              checked={draft.syncComments}
              onCheckedChange={(c) => onChange({ syncComments: Boolean(c) })}
            />
            {t(($) => $.pm_sync.io_sync_comments)}
          </label>
          {draft.syncDirection === "bidirectional" ? (
            <>
              <label className="flex items-center gap-2 text-body">
                <Checkbox
                  checked={draft.syncAgentRuns}
                  onCheckedChange={(c) => onChange({ syncAgentRuns: Boolean(c) })}
                />
                {t(($) => $.pm_sync.io_sync_agent_runs)}
              </label>
              <label className="flex items-center gap-2 text-body">
                <Checkbox
                  checked={draft.syncCreateRemote}
                  onCheckedChange={(c) => onChange({ syncCreateRemote: Boolean(c) })}
                />
                {t(($) => $.pm_sync.io_sync_create_remote)}
              </label>
              <label className="flex items-center gap-2 text-body">
                <Checkbox
                  checked={draft.syncDeleteRemote}
                  onCheckedChange={(c) => onChange({ syncDeleteRemote: Boolean(c) })}
                />
                {t(($) => $.pm_sync.io_sync_delete_remote)}
              </label>
            </>
          ) : null}
          <div className="flex items-center justify-between gap-3 pt-1">
            <span className="text-body">{t(($) => $.pm_sync.io_dag_mode)}</span>
            <Select
              items={dagOptions}
              value={draft.workflowFetchMode}
              onValueChange={(v) => onChange({ workflowFetchMode: v ?? "lazy" })}
            >
              <SelectTrigger size="sm" className="w-64">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {dagOptions.map((o) => (
                  <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="flex items-center justify-between gap-3 pt-1">
            <span className="text-body">{t(($) => $.pm_sync.io_actor)}</span>
            <Select
              items={memberOptions}
              value={draft.syncActorUserID}
              onValueChange={(v) => onChange({ syncActorUserID: v ?? "" })}
            >
              <SelectTrigger size="sm" className="w-64">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {memberOptions.map((o) => (
                  <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </div>
      </div>
    </div>
  );
}
