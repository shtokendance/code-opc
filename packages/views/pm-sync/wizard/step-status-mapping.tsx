"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { pmWorkspaceStatusesOptions, type PMTypeStatusMapping, type PMWorkspaceStatus } from "@multica/core/pm-sync";
import { useT } from "../../i18n";
import type { WizardDraft } from "../pm-sync-wizard";

export const BUILTIN_STATUSES: PMWorkspaceStatus[] = [
  { key: "backlog", name: "Backlog", category: "unstarted", color: "", is_system: true },
  { key: "todo", name: "Todo", category: "unstarted", color: "", is_system: true },
  { key: "in_progress", name: "In Progress", category: "started", color: "", is_system: true },
  { key: "in_review", name: "In Review", category: "started", color: "", is_system: true },
  { key: "done", name: "Done", category: "done", color: "", is_system: true },
  { key: "blocked", name: "Blocked", category: "started", color: "", is_system: true },
  { key: "cancelled", name: "Cancelled", category: "closed", color: "", is_system: true },
];

export function StepStatusMapping({
  wsId,
  draft,
  onChange,
}: {
  wsId: string;
  draft: WizardDraft;
  onChange: (patch: Partial<WizardDraft>) => void;
}) {
  const { t } = useT("settings");
  const wsStatusesQuery = useQuery(
    pmWorkspaceStatusesOptions(
      wsId,
      draft.targetWorkspaceId,
      draft.targetMode === "existing" && Boolean(draft.targetWorkspaceId),
    ),
  );
  const wsStatuses = draft.targetMode === "existing" ? (wsStatusesQuery.data ?? []) : BUILTIN_STATUSES;

  const types = draft.availableTypes.filter((t) => draft.workItemTypes.includes(t.key));
  const [activeType, setActiveType] = useState(types[0]?.key ?? "issue");
  const current = types.find((t) => t.key === activeType) ?? types[0];
  if (!current) return null;

  const isDAG = current.workflow_mode === "dag_nodes";
  const statusList = draft.statusesByType[current.key] ?? [];
  const stageList = draft.stagesByType[current.key] ?? [];
  const rawStatuses = statusList.length > 0 ? statusList : stageList;
  const statuses = rawStatuses.length > 0
    ? rawStatuses
    : Object.keys(draft.transitionsByType[current.key] ?? {}).map((k) => ({ key: k, name: k }));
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

  const setOutbound = (localStatus: string, remoteKey: string) => {
    onChange({
      statusMapping: {
        ...draft.statusMapping,
        [current.key]: {
          ...mapping,
          outbound: { ...mapping.outbound, [localStatus]: remoteKey },
        },
      },
    });
  };

  const reverseInbound: Record<string, string> = {};
  for (const st of statuses) {
    const explicit = mapping.inbound[st.key];
    const sameName = wsStatuses.find((s) => s.name === st.name)?.key;
    const localKey = explicit ?? sameName;
    if (localKey && !localKey.startsWith("__create__:") && !reverseInbound[localKey]) {
      reverseInbound[localKey] = st.key;
    }
  }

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
              {statuses.map((st) => {
                const explicit = mapping.inbound[st.key];
                const sameName = wsStatuses.find((s) => s.name === st.name)?.key;
                const selected = explicit ?? sameName ?? `__create__:${st.name}`;
                const options = [
                  ...wsStatuses.map((s) => ({ value: s.key, label: s.name })),
                  { value: `__create__:${st.name}`, label: t(($) => $.pm_sync.st_create_new, { name: st.name }) },
                ];
                return (
                  <tr key={st.key}>
                    <td className="px-3 py-2.5">
                      {st.name} <span className="text-caption text-muted-foreground">({st.key})</span>
                    </td>
                    <td className="px-3 py-2">
                      <div className="space-y-1">
                        <Select
                          items={options}
                          value={selected}
                          onValueChange={(v) => setInbound(st.key, v ?? selected)}
                        >
                          <SelectTrigger size="sm" className="w-full max-w-xs">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {options.map((s) => (
                              <SelectItem key={s.value} value={s.value}>
                                {s.label}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        {selected.startsWith("__create__:") ? (
                          <p className="text-caption text-emerald-600">{t(($) => $.pm_sync.st_create_hint)}</p>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <div className="space-y-1.5">
        <Label>{t(($) => $.pm_sync.st_scope_label)}</Label>
        <p className="text-caption text-muted-foreground">{t(($) => $.pm_sync.st_scope_hint)}</p>
      </div>

      {draft.syncDirection === "bidirectional" && !isDAG && statuses.length > 0 ? (
        <div className="space-y-2 pt-2">
          <h4 className="text-body font-medium">{t(($) => $.pm_sync.st_out_heading)}</h4>
          <div className="overflow-hidden rounded-md border">
            <table className="w-full text-body">
              <thead className="bg-muted/40 text-caption text-muted-foreground">
                <tr>
                  <th className="px-3 py-2 text-left font-medium">{t(($) => $.pm_sync.st_out_col_local)}</th>
                  <th className="px-3 py-2 text-left font-medium">{t(($) => $.pm_sync.st_out_col_remote)}</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {wsStatuses.map((wsSt) => {
                  const selected = mapping.outbound?.[wsSt.key] ?? reverseInbound[wsSt.key] ?? "__none__";
                  const outOptions = [
                    { value: "__none__", label: t(($) => $.pm_sync.st_out_skip) },
                    ...statuses.map((s) => ({ value: s.key, label: `${s.name} (${s.key})` })),
                  ];
                  return (
                    <tr key={wsSt.key}>
                      <td className="px-3 py-2.5">{wsSt.name}</td>
                      <td className="px-3 py-2">
                        <Select
                          items={outOptions}
                          value={selected}
                          onValueChange={(v) => setOutbound(wsSt.key, v ?? selected)}
                        >
                          <SelectTrigger size="sm" className="w-full max-w-xs">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {outOptions.map((opt) => (
                              <SelectItem key={opt.value} value={opt.value}>
                                {opt.label}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      ) : null}
    </div>
  );
}
