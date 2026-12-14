"use client";

import { toast } from "sonner";
import type { PMTypeStatusMapping } from "@multica/core/pm-sync";
import { Button } from "@multica/ui/components/ui/button";
import { Copy } from "@multica/ui/icons";
import { copyText } from "@multica/ui/lib/clipboard";
import { useT } from "../../i18n";
import type { WizardDraft } from "../pm-sync-wizard";

export function StepConfirm({
  draft,
  effectiveStatusMapping,
  webhookURL,
  targetWorkspaceName,
  onJump,
}: {
  draft: WizardDraft;
  effectiveStatusMapping?: Record<string, PMTypeStatusMapping>;
  webhookURL?: string;
  targetWorkspaceName: string;
  onJump: (step: number) => void;
}) {
  const { t } = useT("settings");
  const rows = [
    {
      label: t(($) => $.pm_sync.cf_source),
      value: `${draft.spaceName || draft.spaceKey} · ${draft.workItemTypes.join("、")}`,
      step: 1,
    },
    {
      label: t(($) => $.pm_sync.cf_target),
      value: draft.targetMode === "new"
        ? t(($) => $.pm_sync.cf_new_space, { name: draft.newWorkspaceName })
        : t(($) => $.pm_sync.cf_existing_space, { name: targetWorkspaceName }),
      step: 1,
    },
    {
      label: t(($) => $.pm_sync.cf_direction),
      value: draft.syncDirection === "bidirectional" ? t(($) => $.pm_sync.dir_bi) : t(($) => $.pm_sync.dir_in),
      step: 1,
    },
    {
      label: t(($) => $.pm_sync.cf_status),
      value: t(($) => $.pm_sync.cf_status_val, { count: Object.keys(effectiveStatusMapping ?? draft.statusMapping).length }),
      step: 2,
    },
    {
      label: t(($) => $.pm_sync.cf_members),
      value: `${t(($) => $.pm_sync.cf_members_val, {
        pre: draft.spaceMembers.filter((m) => m.match_source !== "unmatched").length,
        manual: Object.keys(draft.memberOverrides).length,
      })} · ${draft.syncMembers ? t(($) => $.pm_sync.cf_members_sync_on) : t(($) => $.pm_sync.cf_members_sync_off)}`,
      step: 3,
    },
    {
      label: t(($) => $.pm_sync.cf_history),
      value: draft.importHistory
        ? t(($) => $.pm_sync.cf_history_yes, {
            range: draft.days === "all" ? t(($) => $.pm_sync.range_all) : t(($) => $.pm_sync.range_30d),
          })
        : t(($) => $.pm_sync.cf_history_no),
      step: 4,
    },
  ];

  return (
    <div className="space-y-4">
      <h3 className="text-title-md font-semibold">{t(($) => $.pm_sync.cf_heading)}</h3>
      <div className="divide-y overflow-hidden rounded-lg border">
        {rows.map((r) => (
          <div key={r.label} className="flex items-center justify-between gap-4 px-4 py-3 text-body">
            <span className="text-muted-foreground">{r.label}</span>
            <span className="flex items-center gap-3 text-right">
              <span>{r.value}</span>
              <Button variant="link" size="xs" className="h-auto px-0" onClick={() => onJump(r.step)}>
                {t(($) => $.pm_sync.cf_modify)}
              </Button>
            </span>
          </div>
        ))}
      </div>

      {webhookURL ? (
        <div className="flex items-center justify-between gap-3 rounded-lg border px-4 py-3">
          <div className="min-w-0">
            <div className="text-caption font-medium">{t(($) => $.pm_sync.cf_webhook)}</div>
            <div className="break-all font-mono text-caption text-muted-foreground" title={webhookURL}>
              {webhookURL}
            </div>
          </div>
          <Button
            type="button"
            variant="outline"
            size="xs"
            className="shrink-0"
            onClick={() => {
              void copyText(webhookURL).then((ok) => {
                if (ok) {
                  toast.success(t(($) => $.pm_sync.cf_copied));
                } else {
                  toast.error(t(($) => $.workspace.copy_failed));
                }
              });
            }}
          >
            <Copy className="size-3.5" />
            {t(($) => $.pm_sync.cf_copy)}
          </Button>
        </div>
      ) : null}
    </div>
  );
}
