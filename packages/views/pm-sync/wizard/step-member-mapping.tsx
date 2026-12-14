"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Loader2 } from "@multica/ui/icons";
import { memberListOptions } from "@multica/core/workspace/queries";
import type { PMOwnerRoleRule } from "@multica/core/pm-sync";
import { useT } from "../../i18n";
import type { WizardDraft } from "../pm-sync-wizard";

const UNASSIGNED = "__unassigned__";
const PICK_USER = "__pick_user__";

function formatUserLabel(name?: string, email?: string, fallback?: string): string {
  const cleanName = name?.trim() ?? "";
  const cleanEmail = email?.trim() ?? "";
  if (cleanName && cleanEmail && cleanName !== cleanEmail) {
    return `${cleanName} (${cleanEmail})`;
  }
  return cleanName || cleanEmail || fallback || "";
}

export function StepMemberMapping({
  wsId,
  draft,
  membersLoading,
  membersError = false,
  onRetryMembers,
  onChange,
}: {
  wsId: string;
  draft: WizardDraft;
  membersLoading: boolean;
  membersError?: boolean;
  onRetryMembers?: () => void;
  onChange: (patch: Partial<WizardDraft>) => void;
}) {
  const { t } = useT("settings");
  const [manualExtKey, setManualExtKey] = useState("");
  const [manualLocalID, setManualLocalID] = useState("");

  const memberWsID =
    draft.targetMode === "existing" && draft.targetWorkspaceId
      ? draft.targetWorkspaceId
      : wsId;
  const membersQuery = useQuery(memberListOptions(memberWsID));
  const members = membersQuery.data ?? [];
  const types = draft.availableTypes.filter((t) => draft.workItemTypes.includes(t.key));

  const setRule = (typeKey: string, rule: PMOwnerRoleRule) => {
    onChange({ ownerRoleMapping: { ...draft.ownerRoleMapping, [typeKey]: rule } });
  };

  const setOverride = (externalUserID: string, localUserID: string, hasAutoMatch = false) => {
    const next = { ...draft.memberOverrides };
    if (localUserID === UNASSIGNED) {
      if (hasAutoMatch) next[externalUserID] = UNASSIGNED;
      else delete next[externalUserID];
    } else {
      next[externalUserID] = localUserID;
    }
    onChange({ memberOverrides: next });
  };

  const spaceMemberIDSet = new Set(draft.spaceMembers.map((m) => m.external_user_id));
  const extraManualOverrides = Object.entries(draft.memberOverrides).filter(
    ([extID, localID]) => !spaceMemberIDSet.has(extID) && Boolean(localID) && localID !== UNASSIGNED,
  );

  const matchedSpaceCount = draft.spaceMembers.filter((m) => {
    const effective = draft.memberOverrides[m.external_user_id] ?? m.local_user_id ?? UNASSIGNED;
    return effective !== UNASSIGNED;
  }).length;
  const matchedCount = matchedSpaceCount + extraManualOverrides.length;
  const totalCount = draft.spaceMembers.length + extraManualOverrides.length;

  const memberOptionMap = new Map<string, string>();
  for (const u of draft.localUsers) {
    memberOptionMap.set(u.id, formatUserLabel(u.name, u.email, u.id));
  }
  for (const mem of members) {
    if (!memberOptionMap.has(mem.user_id)) {
      memberOptionMap.set(mem.user_id, formatUserLabel(mem.name, mem.email, mem.user_id));
    }
  }
  for (const sm of draft.spaceMembers) {
    if (sm.local_user_id && !memberOptionMap.has(sm.local_user_id)) {
      memberOptionMap.set(sm.local_user_id, formatUserLabel(sm.local_user_name, sm.email, sm.local_user_id));
    }
  }
  const selectableUsers = Array.from(memberOptionMap.entries()).map(([value, label]) => ({ value, label }));
  const memberOptions = [
    { value: UNASSIGNED, label: t(($) => $.pm_sync.mm_leave_blank) },
    ...selectableUsers,
  ];
  const manualUserOptions = [
    { value: PICK_USER, label: t(($) => $.pm_sync.mm_col_local) },
    ...selectableUsers,
  ];

  const handleAddManual = () => {
    const extKey = manualExtKey.trim();
    if (!extKey || !manualLocalID) return;
    const existing = draft.spaceMembers.find((m) => m.external_user_id === extKey);
    setOverride(extKey, manualLocalID, Boolean(existing?.local_user_id));
    setManualExtKey("");
    setManualLocalID("");
  };

  return (
    <div className="space-y-5">
      <div>
        <h3 className="text-title-md font-semibold">{t(($) => $.pm_sync.mm_heading)}</h3>
        <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.pm_sync.mm_desc)}</p>
      </div>

      <div className="space-y-2">
        <Label>{t(($) => $.pm_sync.mm_role_label)}</Label>
        <div className="space-y-2 rounded-md border p-3">
          {types.map((wt) => {
            const roles = draft.rolesByType[wt.key] ?? [];
            const rule = draft.ownerRoleMapping[wt.key] ?? { mode: "is_owner" };
            const selectValue = rule.mode === "is_owner" ? "is_owner" : rule.mode === "created_by" ? "created_by" : `role:${rule.role_id ?? ""}`;
            const roleOptions = [
              { value: "is_owner", label: t(($) => $.pm_sync.mm_role_default) },
              ...roles.map((r) => ({ value: `role:${r.id}`, label: t(($) => $.pm_sync.mm_role_prefix, { name: r.name }) })),
              { value: "created_by", label: t(($) => $.pm_sync.mm_role_creator) },
            ];
            return (
              <div key={wt.key} className="flex items-center justify-between gap-3">
                <span className="text-body">{wt.name}</span>
                <Select
                  items={roleOptions}
                  value={selectValue}
                  onValueChange={(v) => {
                    if (v === "is_owner" || v === "created_by") setRule(wt.key, { mode: v });
                    else setRule(wt.key, { mode: "role", role_id: v?.replace(/^role:/, "") });
                  }}
                >
                  <SelectTrigger size="sm" className="w-64">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {roleOptions.map((o) => (
                      <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            );
          })}
        </div>
      </div>

      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <Label>{t(($) => $.pm_sync.mm_users_label)}</Label>
          <span className="text-caption text-muted-foreground">
            {membersLoading
              ? t(($) => $.pm_sync.mm_loading)
              : t(($) => $.pm_sync.mm_matched, { matched: matchedCount, total: totalCount })}
          </span>
        </div>

        {!membersLoading && membersError ? (
          <div className="flex items-center justify-between gap-3 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-caption text-destructive">
            <span>{t(($) => $.pm_sync.mm_load_failed)}</span>
            {onRetryMembers ? (
              <Button type="button" variant="outline" size="xs" onClick={onRetryMembers}>
                {t(($) => $.pm_sync.mm_retry)}
              </Button>
            ) : null}
          </div>
        ) : null}

        {membersLoading ? (
          <div className="flex items-center justify-center gap-2 rounded-md border border-dashed py-6 text-caption text-muted-foreground">
            <Loader2 className="size-4 animate-spin" />
            {t(($) => $.pm_sync.mm_loading_detail)}
          </div>
        ) : (
          <>
            <div className="overflow-hidden rounded-md border">
              <table className="w-full text-body">
                <thead className="bg-muted/40 text-caption text-muted-foreground">
                  <tr>
                    <th className="px-3 py-2 text-left font-medium">{t(($) => $.pm_sync.mm_col_user)}</th>
                    <th className="px-3 py-2 text-left font-medium">{t(($) => $.pm_sync.mm_col_source)}</th>
                    <th className="px-3 py-2 text-left font-medium">{t(($) => $.pm_sync.mm_col_local)}</th>
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {draft.spaceMembers.length === 0 && extraManualOverrides.length === 0 ? (
                    <tr>
                      <td colSpan={3} className="px-3 py-4 text-center text-caption text-muted-foreground">
                        {t(($) => $.pm_sync.mm_empty)}
                      </td>
                    </tr>
                  ) : (
                    <>
                      {draft.spaceMembers.map((m) => {
                        const override = draft.memberOverrides[m.external_user_id];
                        const hasAutoMatch = Boolean(m.local_user_id) && m.match_source !== "unmatched";
                        const selected = override ?? m.local_user_id ?? UNASSIGNED;
                        const isManualOverride = Boolean(override && override !== UNASSIGNED);
                        return (
                          <tr key={m.external_user_id}>
                            <td className="px-3 py-2">
                              <div>{m.name || m.external_user_id}</div>
                              <div className="text-caption text-muted-foreground">{m.email || m.external_user_id}</div>
                            </td>
                            <td className="px-3 py-2 text-caption">
                              {isManualOverride ? (
                                <span className="text-foreground">{t(($) => $.pm_sync.mm_manual)}</span>
                              ) : override === UNASSIGNED ? (
                                <span className="text-muted-foreground">{t(($) => $.pm_sync.mm_unmatched)}</span>
                              ) : m.match_source === "bound" ? (
                                <span className="text-emerald-600">{t(($) => $.pm_sync.mm_bound)}</span>
                              ) : m.match_source === "email" ? (
                                <span className="text-blue-600">{t(($) => $.pm_sync.mm_email)}</span>
                              ) : (
                                <span className="text-muted-foreground">{t(($) => $.pm_sync.mm_unmatched)}</span>
                              )}
                            </td>
                            <td className="px-3 py-2">
                              <Select
                                items={memberOptions}
                                value={selected}
                                onValueChange={(v) => setOverride(m.external_user_id, v ?? UNASSIGNED, hasAutoMatch)}
                              >
                                <SelectTrigger size="sm" className="w-full max-w-xs">
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  {memberOptions.map((o) => (
                                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                                  ))}
                                </SelectContent>
                              </Select>
                            </td>
                          </tr>
                        );
                      })}
                      {extraManualOverrides.map(([extID, localID]) => (
                        <tr key={`manual:${extID}`}>
                          <td className="px-3 py-2">
                            <div className="font-mono text-caption">{extID}</div>
                          </td>
                          <td className="px-3 py-2 text-caption">
                            <span className="text-foreground">{t(($) => $.pm_sync.mm_manual)}</span>
                          </td>
                          <td className="px-3 py-2">
                            <div className="flex items-center gap-2">
                              <Select
                                items={memberOptions}
                                value={localID}
                                onValueChange={(v) => setOverride(extID, v ?? UNASSIGNED, false)}
                              >
                                <SelectTrigger size="sm" className="w-full max-w-xs">
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  {memberOptions.map((o) => (
                                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                                  ))}
                                </SelectContent>
                              </Select>
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                onClick={() => setOverride(extID, UNASSIGNED, false)}
                              >
                                {t(($) => $.pm_sync.mm_manual_remove)}
                              </Button>
                            </div>
                          </td>
                        </tr>
                      ))}
                    </>
                  )}
                </tbody>
              </table>
            </div>

            <div className="flex flex-wrap items-center gap-2 rounded-md border bg-muted/20 p-2.5">
              <Input
                value={manualExtKey}
                onChange={(e) => setManualExtKey(e.target.value)}
                placeholder={t(($) => $.pm_sync.mm_manual_key_placeholder)}
                aria-label={t(($) => $.pm_sync.mm_manual_key_placeholder)}
                className="h-8 min-w-44 flex-1"
              />
              <Select
                items={manualUserOptions}
                value={manualLocalID || PICK_USER}
                onValueChange={(v) => setManualLocalID(!v || v === PICK_USER ? "" : v)}
              >
                <SelectTrigger size="sm" className="w-56">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {manualUserOptions.map((o) => (
                    <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!manualExtKey.trim() || !manualLocalID}
                onClick={handleAddManual}
              >
                {t(($) => $.pm_sync.mm_manual_add)}
              </Button>
            </div>
          </>
        )}
      </div>

      <div className="space-y-2">
        <Label>{t(($) => $.pm_sync.mm_policy_label)}</Label>
        <div className="space-y-2 rounded-md border p-3">
          <label className="flex items-center gap-2 text-body">
            <input
              type="radio"
              name="unmatched-policy"
              checked={draft.unmatchedPolicy === "unassigned"}
              onChange={() => onChange({ unmatchedPolicy: "unassigned" })}
            />
            {t(($) => $.pm_sync.mm_policy_blank)}
          </label>
          <label className="flex items-center gap-2 text-body">
            <input
              type="radio"
              name="unmatched-policy"
              checked={draft.unmatchedPolicy === "default_actor"}
              onChange={() => onChange({ unmatchedPolicy: "default_actor" })}
            />
            {t(($) => $.pm_sync.mm_policy_actor)}
          </label>
        </div>
      </div>

      <label className="flex items-start gap-2.5 rounded-md border p-3">
        <Checkbox
          className="mt-0.5"
          checked={draft.syncMembers}
          onCheckedChange={(c) => onChange({ syncMembers: Boolean(c) })}
        />
        <span>
          <span className="block text-body font-medium">{t(($) => $.pm_sync.mm_sync_members)}</span>
          <span className="block text-caption text-muted-foreground">{t(($) => $.pm_sync.mm_sync_members_desc)}</span>
        </span>
      </label>
    </div>
  );
}
