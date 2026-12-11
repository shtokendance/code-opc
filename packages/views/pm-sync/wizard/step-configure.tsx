"use client";

import { useQuery } from "@tanstack/react-query";
import { Label } from "@multica/ui/components/ui/label";
import { Input } from "@multica/ui/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { cn } from "@multica/ui/lib/utils";
import { projectListOptions } from "@multica/core/projects/queries";
import {
  pmProjectSyncsOptions,
  type PMProviderDescriptor,
  type PMRemoteProject,
} from "@multica/core/pm-sync";
import { useT } from "../../i18n";
import type { WizardDraft } from "../pm-sync-wizard";

export function StepConfigure({
  wsId,
  descriptor,
  draft,
  spaces,
  spacesLoading,
  editProjectID,
  onChange,
}: {
  wsId: string;
  descriptor: PMProviderDescriptor;
  draft: WizardDraft;
  spaces: PMRemoteProject[];
  spacesLoading: boolean;
  editProjectID?: string;
  onChange: (patch: Partial<WizardDraft>) => void;
}) {
  const { t } = useT("settings");
  const projectsQuery = useQuery(projectListOptions(wsId));
  const syncsQuery = useQuery(pmProjectSyncsOptions(wsId));
  const boundProjectIDs = new Set(
    (syncsQuery.data ?? [])
      .filter((s) => s.project_id !== editProjectID)
      .map((s) => s.project_id),
  );
  const availableProjects = (projectsQuery.data ?? []).filter((p) => !boundProjectIDs.has(p.id));

  const toggleType = (key: string) => {
    const next = draft.workItemTypes.includes(key)
      ? draft.workItemTypes.filter((t) => t !== key)
      : [...draft.workItemTypes, key];
    onChange({ workItemTypes: next });
  };

  const types = draft.availableTypes.length > 0
    ? draft.availableTypes
    : [{ key: "story", name: "story" }, { key: "issue", name: "issue" }];

  return (
    <div className="space-y-5">
      <h3 className="text-title-md font-semibold">{t(($) => $.pm_sync.cfg_heading, { name: descriptor.name })}</h3>

      <div className="space-y-1.5">
        <Label>{t(($) => $.pm_sync.spaces_section, { space: descriptor.space_label })}</Label>
        <Select
          items={spaces.map((sp) => ({ value: sp.key, label: sp.name || sp.key }))}
          value={draft.spaceKey}
          onValueChange={(v) => {
            const sp = spaces.find((s) => s.key === v);
            onChange({
              spaceKey: v ?? "",
              spaceName: sp?.name ?? v ?? "",
              newProjectName: draft.targetMode === "new" ? sp?.name ?? "" : draft.newProjectName,
              statusMapping: {},
            });
          }}
        >
          <SelectTrigger className="w-full" disabled={spacesLoading}>
            <SelectValue placeholder={spacesLoading ? t(($) => $.pm_sync.loading) : t(($) => $.pm_sync.select_space)} />
          </SelectTrigger>
          <SelectContent>
            {spaces.map((sp) => (
              <SelectItem key={sp.key} value={sp.key}>
                {sp.name || sp.key}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p className="text-caption text-muted-foreground">{t(($) => $.pm_sync.cfg_space_hint)}</p>
      </div>

      <div className="space-y-1.5">
        <Label>{t(($) => $.pm_sync.cfg_types)}</Label>
        <div className="flex flex-wrap gap-2">
          {types.map((wt) => {
            const selected = draft.workItemTypes.includes(wt.key);
            return (
              <button
                key={wt.key}
                type="button"
                onClick={() => toggleType(wt.key)}
                className={cn(
                  "rounded-md border px-3 py-1.5 text-caption transition-colors",
                  selected
                    ? "border-primary bg-primary text-primary-foreground"
                    : "bg-card text-muted-foreground hover:bg-accent",
                )}
              >
                {selected ? "✓ " : ""}
                {wt.name} ({wt.key})
              </button>
            );
          })}
        </div>
      </div>

      <div className="space-y-2">
        <Label>{t(($) => $.pm_sync.cfg_target)}</Label>
        <p className="text-caption text-muted-foreground">{t(($) => $.pm_sync.cfg_target_hint)}</p>
        <div className="space-y-3 rounded-lg border p-4">
          <label className="flex items-start gap-2.5">
            <input
              type="radio"
              name="target-mode"
              className="mt-1"
              checked={draft.targetMode === "new"}
              onChange={() => onChange({ targetMode: "new" })}
            />
            <span className="flex-1 space-y-2">
              <span className="block text-body font-medium">{t(($) => $.pm_sync.cfg_new_space)}</span>
              <span className="block text-caption text-muted-foreground">{t(($) => $.pm_sync.cfg_new_space_hint)}</span>
              {draft.targetMode === "new" ? (
                <Input
                  value={draft.newProjectName}
                  onChange={(e) => onChange({ newProjectName: e.target.value })}
                  placeholder={t(($) => $.pm_sync.cfg_space_name_ph)}
                />
              ) : null}
            </span>
          </label>
          <label className="flex items-start gap-2.5">
            <input
              type="radio"
              name="target-mode"
              className="mt-1"
              checked={draft.targetMode === "existing"}
              onChange={() => onChange({ targetMode: "existing" })}
            />
            <span className="flex-1 space-y-2">
              <span className="block text-body font-medium">{t(($) => $.pm_sync.cfg_existing_space)}</span>
              <span className="block text-caption text-muted-foreground">{t(($) => $.pm_sync.cfg_existing_space_hint)}</span>
              {draft.targetMode === "existing" ? (
                <Select
                  items={availableProjects.map((p) => ({ value: p.id, label: p.title }))}
                  value={draft.projectId}
                  onValueChange={(v) => onChange({ projectId: v ?? "" })}
                >
                  <SelectTrigger className="w-full">
                    <SelectValue placeholder={t(($) => $.pm_sync.cfg_existing_space)} />
                  </SelectTrigger>
                  <SelectContent>
                    {availableProjects.map((p) => (
                      <SelectItem key={p.id} value={p.id}>
                        {p.title}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              ) : null}
            </span>
          </label>
        </div>
      </div>

      <div className="space-y-2">
        <Label>{t(($) => $.pm_sync.cfg_direction)}</Label>
        <div className="space-y-3 rounded-lg border p-4">
          <label className="flex items-start gap-2.5">
            <input
              type="radio"
              name="sync-direction"
              className="mt-1"
              checked={draft.syncDirection === "bidirectional"}
              onChange={() => onChange({ syncDirection: "bidirectional" })}
            />
            <span>
              <span className="block text-body font-medium">{t(($) => $.pm_sync.cfg_dir_bi, { name: descriptor.name })}</span>
              <span className="block text-caption text-muted-foreground">{t(($) => $.pm_sync.cfg_dir_bi_desc)}</span>
            </span>
          </label>
          <label className="flex items-start gap-2.5">
            <input
              type="radio"
              name="sync-direction"
              className="mt-1"
              checked={draft.syncDirection === "inbound_only"}
              onChange={() => onChange({ syncDirection: "inbound_only" })}
            />
            <span>
              <span className="block text-body font-medium">{t(($) => $.pm_sync.cfg_dir_in, { name: descriptor.name })}</span>
              <span className="block text-caption text-muted-foreground">{t(($) => $.pm_sync.cfg_dir_in_desc, { name: descriptor.name })}</span>
            </span>
          </label>
        </div>
      </div>
    </div>
  );
}
