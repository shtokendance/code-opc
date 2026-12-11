"use client";

import { useQuery } from "@tanstack/react-query";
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

export function StepMemberMapping({
  wsId,
  draft,
  membersLoading,
  onChange,
}: {
  wsId: string;
  draft: WizardDraft;
  membersLoading: boolean;
  onChange: (patch: Partial<WizardDraft>) => void;
}) {
  const { t } = useT("settings");
  const membersQuery = useQuery(memberListOptions(wsId));
  const members = membersQuery.data ?? [];
  const types = draft.availableTypes.filter((t) => draft.workItemTypes.includes(t.key));

  const setRule = (typeKey: string, rule: PMOwnerRoleRule) => {
    onChange({ ownerRoleMapping: { ...draft.ownerRoleMapping, [typeKey]: rule } });
  };

  const setOverride = (externalUserID: string, localUserID: string) => {
    const next = { ...draft.memberOverrides };
    if (localUserID === UNASSIGNED) delete next[externalUserID];
    else next[externalUserID] = localUserID;
    onChange({ memberOverrides: next });
  };

  const matchedCount = draft.spaceMembers.filter(
    (m) => m.match_source !== "unmatched" || draft.memberOverrides[m.external_user_id],
  ).length;

  const memberOptions = [
    { value: UNASSIGNED, label: t(($) => $.pm_sync.mm_leave_blank) },
    ...members.map((mem) => ({ value: mem.user_id, label: mem.name || mem.email })),
  ];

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
              : t(($) => $.pm_sync.mm_matched, { matched: matchedCount, total: draft.spaceMembers.length })}
          </span>
        </div>
        {membersLoading ? (
          <div className="flex items-center justify-center gap-2 rounded-md border border-dashed py-6 text-caption text-muted-foreground">
            <Loader2 className="size-4 animate-spin" />
            {t(($) => $.pm_sync.mm_loading_detail)}
          </div>
        ) : (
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
                {draft.spaceMembers.length === 0 ? (
                  <tr>
                    <td colSpan={3} className="px-3 py-4 text-center text-caption text-muted-foreground">
                      {t(($) => $.pm_sync.mm_empty)}
                    </td>
                  </tr>
                ) : (
                  draft.spaceMembers.map((m) => {
                    const selected = draft.memberOverrides[m.external_user_id] ?? m.local_user_id ?? UNASSIGNED;
                    return (
                      <tr key={m.external_user_id}>
                        <td className="px-3 py-2">
                          <div>{m.name || m.external_user_id}</div>
                          <div className="text-caption text-muted-foreground">{m.email || m.external_user_id}</div>
                        </td>
                        <td className="px-3 py-2 text-caption">
                          {m.match_source === "bound" ? (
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
                            onValueChange={(v) => setOverride(m.external_user_id, v ?? UNASSIGNED)}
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
                  })
                )}
              </tbody>
            </table>
          </div>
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
    </div>
  );
}
