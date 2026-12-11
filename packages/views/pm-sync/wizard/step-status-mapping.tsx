"use client";

import { useState } from "react";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import type { PMTypeStatusMapping } from "@multica/core/pm-sync";
import { useT } from "../../i18n";
import type { WizardDraft } from "../pm-sync-wizard";

export function StepStatusMapping({
  draft,
  onChange,
}: {
  draft: WizardDraft;
  onChange: (patch: Partial<WizardDraft>) => void;
}) {
  const { t } = useT("settings");
  const types = draft.availableTypes.filter((t) => draft.workItemTypes.includes(t.key));
  const [activeType, setActiveType] = useState(types[0]?.key ?? "issue");
  const current = types.find((t) => t.key === activeType) ?? types[0];
  if (!current) return null;

  const CODEOPC_STATUSES = [
    { value: "todo", label: t(($) => $.pm_sync.st_todo) },
    { value: "in_progress", label: t(($) => $.pm_sync.st_in_progress) },
    { value: "in_review", label: t(($) => $.pm_sync.st_in_review) },
    { value: "done", label: t(($) => $.pm_sync.st_done) },
    { value: "cancelled", label: t(($) => $.pm_sync.st_cancelled) },
  ];

  const isDAG = current.workflow_mode === "dag_nodes";
  const statuses = isDAG
    ? draft.stagesByType[current.key] ?? []
    : draft.statusesByType[current.key] ?? [];
  const mapping: PMTypeStatusMapping = draft.statusMapping[current.key] ?? { inbound: {}, outbound: {} };

  const setInbound = (remoteKey: string, localStatus: string) => {
    onChange({
      statusMapping: {
        ...draft.statusMapping,
        [current.key]: {
          ...mapping,
          inbound: { ...mapping.inbound, [remoteKey]: localStatus },
        },
      },
    });
  };

  return (
    <div className="space-y-4">
      <h3 className="text-title-md font-semibold">{t(($) => $.pm_sync.st_heading)}</h3>
      <div className="rounded-md border border-blue-200 bg-blue-50 px-3 py-2 text-caption text-blue-800 dark:border-blue-900 dark:bg-blue-950/40 dark:text-blue-200">
        {isDAG
          ? t(($) => $.pm_sync.st_dag_note, { name: current.name })
          : t(($) => $.pm_sync.st_flow_note, {
              name: current.name,
              suffix: draft.syncDirection === "bidirectional" ? t(($) => $.pm_sync.st_flow_suffix) : "",
            })}
      </div>

      {types.length > 1 ? (
        <Tabs value={current.key} onValueChange={(v) => setActiveType(v ?? current.key)}>
          <TabsList>
            {types.map((t) => (
              <TabsTrigger key={t.key} value={t.key}>
                {t.name}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      ) : null}

      {statuses.length === 0 ? (
        <p className="rounded-md border border-dashed px-4 py-6 text-center text-caption text-muted-foreground">
          {t(($) => $.pm_sync.st_empty)}
        </p>
      ) : (
        <div className="overflow-hidden rounded-md border">
          <table className="w-full text-body">
            <thead className="bg-muted/40 text-caption text-muted-foreground">
              <tr>
                <th className="px-3 py-2 text-left font-medium">
                  {t(($) => $.pm_sync.st_col_remote, {
                    kind: isDAG ? t(($) => $.pm_sync.st_kind_stage) : t(($) => $.pm_sync.st_kind_status),
                  })}
                </th>
                <th className="px-3 py-2 text-left font-medium">{t(($) => $.pm_sync.st_col_local)}</th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {statuses.map((st) => (
                <tr key={st.key}>
                  <td className="px-3 py-2.5">
                    {st.name} <span className="text-caption text-muted-foreground">({st.key})</span>
                  </td>
                  <td className="px-3 py-2">
                    <Select
                      items={CODEOPC_STATUSES}
                      value={mapping.inbound[st.key] ?? guessLocalStatus(st.key, st.name)}
                      onValueChange={(v) => setInbound(st.key, v ?? "todo")}
                    >
                      <SelectTrigger size="sm" className="w-full max-w-xs">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {CODEOPC_STATUSES.map((s) => (
                          <SelectItem key={s.value} value={s.value}>
                            {s.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div className="space-y-1.5">
        <Label>{t(($) => $.pm_sync.st_scope_label)}</Label>
        <p className="text-caption text-muted-foreground">{t(($) => $.pm_sync.st_scope_hint)}</p>
      </div>
    </div>
  );
}

function guessLocalStatus(key: string, name: string) {
  const s = `${key} ${name}`.toLowerCase();
  if (/done|closed|complete|resolved|结束|完成|已解决|关闭/.test(s)) return "done";
  if (/review|test|验收|评审|回归/.test(s)) return "in_review";
  if (/doing|progress|fixing|进行|修复中|开发/.test(s)) return "in_progress";
  if (/cancel|终止|取消/.test(s)) return "cancelled";
  return "todo";
}
