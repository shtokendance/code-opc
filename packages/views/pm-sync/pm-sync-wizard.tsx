"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import {
  pmConnectionsOptions,
  pmOverviewOptions,
  pmProjectSyncsOptions,
  pmSpaceMembersOptions,
  pmSpaceSchemaOptions,
  pmTargetWorkspacesOptions,
  pmWorkspaceStatusesOptions,
  resolvePMWebhookUrl,
  useCreatePMProjectSync,
  useUpdatePMProjectSync,
  type PMLocalUser,
  type PMOwnerRoleRule,
  type PMProjectSyncPayload,
  type PMProviderDescriptor,
  type PMRemoteStatus,
  type PMRoleDefinition,
  type PMSpaceMember,
  type PMTypeStatusMapping,
} from "@multica/core/pm-sync";
import { useT } from "../i18n";
import {
  SettingsCard,
  SettingsTab,
} from "../settings/components/settings-layout";
import { StepConfigure } from "./wizard/step-configure";
import { BUILTIN_STATUSES, StepStatusMapping } from "./wizard/step-status-mapping";
import { StepMemberMapping } from "./wizard/step-member-mapping";
import { StepImportOptions } from "./wizard/step-import-options";
import { StepConfirm } from "./wizard/step-confirm";

export interface WizardDraft {
  connectionId: string;
  spaceKey: string;
  spaceName: string;
  workItemTypes: string[];
  availableTypes: Array<{ key: string; name: string; workflow_mode: string }>;
  targetMode: "new" | "existing";
  newWorkspaceName: string;
  targetWorkspaceId: string;
  syncDirection: "bidirectional" | "inbound_only";
  statusMapping: Record<string, PMTypeStatusMapping>;
  ownerRoleMapping: Record<string, PMOwnerRoleRule>;
  memberOverrides: Record<string, string>;
  unmatchedPolicy: string;
  spaceMembers: PMSpaceMember[];
  localUsers: PMLocalUser[];
  rolesByType: Record<string, PMRoleDefinition[]>;
  statusesByType: Record<string, PMRemoteStatus[]>;
  stagesByType: Record<string, PMRemoteStatus[]>;
  transitionsByType: Record<string, Record<string, string>>;
  sprints: Array<{ id: string; name: string }>;
  importHistory: boolean;
  days: string;
  onlyOpen: boolean;
  sprintIDs: string[];
  syncComments: boolean;
  syncAgentRuns: boolean;
  syncCreateRemote: boolean;
  syncDeleteRemote: boolean;
  syncMembers: boolean;
  workflowFetchMode: string;
  conflictPolicy: string;
  syncActorUserID: string;
}

export function PMSyncWizard({
  wsId,
  descriptor,
  mode,
  syncId,
  initialSpaceKey,
  onExit,
}: {
  wsId: string;
  descriptor: PMProviderDescriptor;
  mode: "create" | "edit";
  syncId?: string;
  initialSpaceKey?: string;
  onExit: () => void;
}) {
  const { t } = useT("settings");
  const currentUserID = useAuthStore((s) => s.user?.id ?? "");

  const connectionsQuery = useQuery(pmConnectionsOptions(wsId));
  const overviewQuery = useQuery(pmOverviewOptions(wsId, descriptor.id));
  const syncsQuery = useQuery(pmProjectSyncsOptions(wsId));
  const targetWorkspacesQuery = useQuery(pmTargetWorkspacesOptions(currentUserID));

  const connections = (connectionsQuery.data ?? []).filter((c) => c.provider === descriptor.id);
  const editingSync = (syncsQuery.data ?? []).find((s) => s.id === syncId);
  const spaces = useMemo(() => overviewQuery.data?.remote_projects ?? [], [overviewQuery.data]);

  const STEPS = [
    { n: 1, label: t(($) => $.pm_sync.step_1) },
    { n: 2, label: t(($) => $.pm_sync.step_2) },
    { n: 3, label: t(($) => $.pm_sync.step_3) },
    { n: 4, label: t(($) => $.pm_sync.step_4) },
    { n: 5, label: t(($) => $.pm_sync.step_5) },
  ];

  const [step, setStep] = useState(1);
  const [draft, setDraft] = useState<WizardDraft>(() => ({
    connectionId: editingSync?.connection_id ?? connections[0]?.id ?? "",
    spaceKey: editingSync?.external_project_key ?? initialSpaceKey ?? "",
    spaceName: editingSync?.external_project_name ?? "",
    workItemTypes: editingSync?.work_item_types?.length ? editingSync.work_item_types : ["story", "issue"],
    availableTypes: [],
    targetMode: mode === "edit" ? "existing" : "new",
    newWorkspaceName: "",
    targetWorkspaceId: editingSync?.target_workspace_id ?? "",
    syncDirection: editingSync?.sync_direction === "inbound_only" ? "inbound_only" : "bidirectional",
    statusMapping: editingSync?.status_mapping ?? {},
    ownerRoleMapping: editingSync?.owner_role_mapping ?? {},
    memberOverrides: editingSync?.member_mapping?.overrides ?? {},
    unmatchedPolicy: editingSync?.member_mapping?.unmatched_policy ?? "unassigned",
    spaceMembers: [],
    localUsers: [],
    rolesByType: {},
    statusesByType: {},
    stagesByType: {},
    transitionsByType: {},
    sprints: [],
    importHistory: false,
    days: "30",
    onlyOpen: true,
    sprintIDs: editingSync?.scope_filter?.sprint_ids ?? [],
    syncComments: editingSync?.sync_options?.sync_comments ?? true,
    syncAgentRuns: editingSync?.sync_options?.sync_agent_runs ?? true,
    syncCreateRemote: editingSync?.sync_options?.sync_create_remote ?? true,
    syncDeleteRemote: editingSync?.sync_options?.sync_delete_remote ?? true,
    syncMembers: editingSync?.sync_options?.sync_members ?? true,
    workflowFetchMode: editingSync?.sync_options?.workflow_fetch_mode ?? "lazy",
    conflictPolicy: editingSync?.sync_options?.conflict_policy ?? "feishu_wins",
    syncActorUserID: editingSync?.sync_actor_user_id ?? currentUserID,
  }));

  const wsStatusCatalogQuery = useQuery(
    pmWorkspaceStatusesOptions(wsId, draft.targetWorkspaceId, draft.targetMode === "existing" && Boolean(draft.targetWorkspaceId)),
  );
  const wsStatusCatalog = draft.targetMode === "existing" ? (wsStatusCatalogQuery.data ?? []) : BUILTIN_STATUSES;

  useEffect(() => {
    if (!draft.connectionId && connections[0]?.id) {
      setDraft((prev) => ({ ...prev, connectionId: connections[0]?.id ?? "" }));
    }
    if (!draft.syncActorUserID && currentUserID) {
      setDraft((prev) => ({ ...prev, syncActorUserID: currentUserID }));
    }
  }, [connections, currentUserID, draft.connectionId, draft.syncActorUserID]);

  const schemaQuery = useQuery(
    pmSpaceSchemaOptions(wsId, draft.connectionId, draft.spaceKey, draft.workItemTypes, Boolean(draft.spaceKey)),
  );
  const membersQuery = useQuery(
    pmSpaceMembersOptions(wsId, draft.connectionId, draft.spaceKey, descriptor.id, step >= 3 && Boolean(draft.spaceKey)),
  );

  useEffect(() => {
    const s = schemaQuery.data;
    if (!s) return;
    setDraft((prev) => {
      const resolvedName = prev.spaceName || spaces.find((sp) => sp.key === prev.spaceKey)?.name || "";
      return {
        ...prev,
        spaceName: resolvedName,
        availableTypes: s.work_item_types,
        rolesByType: s.roles_by_type,
        statusesByType: s.statuses_by_type,
        stagesByType: s.stages_by_type,
        transitionsByType: s.transitions_by_type,
        sprints: s.sprints,
        newWorkspaceName: prev.newWorkspaceName || resolvedName,
      };
    });
  }, [schemaQuery.data, spaces]);

  const spaceMembersData = membersQuery.data;
  useEffect(() => {
    if (spaceMembersData) {
      setDraft((prev) => ({
        ...prev,
        spaceMembers: spaceMembersData.members,
        localUsers: spaceMembersData.local_users ?? [],
      }));
    }
  }, [spaceMembersData]);

  const [previewPending, setPreviewPending] = useState(false);
  const patchDraft = (patch: Partial<WizardDraft>) => setDraft((prev) => ({ ...prev, ...patch }));

  const schemaLoading = Boolean(draft.spaceKey) && (schemaQuery.isLoading || schemaQuery.isFetching);
  const membersLoading = Boolean(draft.spaceKey) && (membersQuery.isLoading || membersQuery.isFetching);
  const stepLoading =
    (step === 1 && (overviewQuery.isLoading || overviewQuery.isFetching || targetWorkspacesQuery.isLoading || schemaLoading)) ||
    (step === 2 && schemaLoading) ||
    (step === 3 && membersLoading) ||
    (step === 4 && draft.importHistory && (previewPending || membersQuery.isLoading));

  const canNext = useMemo(() => {
    if (stepLoading) return false;
    if (step === 1) {
      if (!draft.connectionId || !draft.spaceKey || draft.workItemTypes.length === 0) return false;
      if (draft.targetMode === "new") return Boolean(draft.newWorkspaceName.trim());
      return Boolean(draft.targetWorkspaceId);
    }
    return true;
  }, [step, draft, stepLoading]);

  const createMutation = useCreatePMProjectSync(wsId);
  const updateMutation = useUpdatePMProjectSync(wsId);
  const pending = createMutation.isPending || updateMutation.isPending;

  const workflowModeByType = Object.fromEntries(
    draft.availableTypes.map((t) => [t.key, t.workflow_mode]),
  );

  // Materialize the displayed default status mappings (including "__create__:<name>") for untouched rows.
  const effectiveStatusMapping: Record<string, PMTypeStatusMapping> = { ...draft.statusMapping };
  for (const wt of draft.availableTypes) {
    if (!draft.workItemTypes.includes(wt.key)) continue;
    const statusList = draft.statusesByType[wt.key] ?? [];
    const stageList = draft.stagesByType[wt.key] ?? [];
    const rawRemote = statusList.length > 0 ? statusList : stageList;
    const remoteStatuses = rawRemote.length > 0
      ? rawRemote
      : Object.keys(draft.transitionsByType[wt.key] ?? {}).map((k) => ({ key: k, name: k }));
    if (remoteStatuses.length === 0) continue;
    const existing = effectiveStatusMapping[wt.key] ?? { inbound: {}, outbound: {} };
    const inbound = { ...existing.inbound };
    for (const st of remoteStatuses) {
      if (inbound[st.key]) continue;
      const sameNameKey = wsStatusCatalog.find((s) => s.name === st.name)?.key;
      inbound[st.key] = sameNameKey ?? `__create__:${st.name}`;
    }
    const outbound = { ...existing.outbound };
    if (draft.syncDirection === "bidirectional" && wt.workflow_mode !== "dag_nodes") {
      for (const [remoteKey, localVal] of Object.entries(inbound)) {
        if (!localVal || localVal.startsWith("__create__:")) continue;
        if (!outbound[localVal]) {
          outbound[localVal] = remoteKey;
        }
      }
    }
    effectiveStatusMapping[wt.key] = { ...existing, inbound, outbound };
  }
  const rawWebhookURL = connections.find((c) => c.id === draft.connectionId)?.webhook_url;
  const webhookURL = resolvePMWebhookUrl({
    webhookUrl: rawWebhookURL,
    apiBaseUrl: api.getBaseUrl(),
    currentOrigin: typeof window !== "undefined" ? window.location.origin : undefined,
  });
  const targetWorkspaceName =
    targetWorkspacesQuery.data?.find((w) => w.id === draft.targetWorkspaceId)?.name ?? "";

  const handleSubmit = () => {
    const scopeFilter = {
      updated_after:
        draft.days === "all" ? undefined : new Date(Date.now() - Number(draft.days) * 86400_000).toISOString(),
      only_open: draft.onlyOpen,
      sprint_ids: draft.sprintIDs,
    };
    const payload: PMProjectSyncPayload = {
      connection_id: draft.connectionId,
      provider: descriptor.id,
      target_workspace_id: draft.targetMode === "existing" ? draft.targetWorkspaceId : "__auto__",
      new_workspace_name: draft.targetMode === "new" ? draft.newWorkspaceName.trim() : undefined,
      external_project_key: draft.spaceKey,
      external_project_name: draft.spaceName || draft.spaceKey,
      sync_direction: draft.syncDirection,
      work_item_types: draft.workItemTypes,
      workflow_mode_by_type: workflowModeByType,
      status_mapping: effectiveStatusMapping,
      owner_role_mapping: draft.ownerRoleMapping,
      member_mapping: {
        overrides: draft.memberOverrides,
        unmatched_policy: draft.unmatchedPolicy,
      },
      scope_filter: scopeFilter,
      sync_options: {
        sync_comments: draft.syncComments,
        workflow_fetch_mode: draft.workflowFetchMode,
        conflict_policy: draft.conflictPolicy,
        allow_dag_transition: true,
        sync_agent_runs: draft.syncAgentRuns,
        sync_create_remote: draft.syncCreateRemote,
        sync_delete_remote: draft.syncDeleteRemote,
        sync_members: draft.syncMembers,
      },
      sync_actor_user_id: draft.syncActorUserID || undefined,
      import_history: mode === "create" && draft.importHistory,
    };

    const onSuccess = () => {
      toast.success(
        mode === "edit"
          ? t(($) => $.pm_sync.updated_toast)
          : draft.importHistory
            ? t(($) => $.pm_sync.created_import_toast)
            : t(($) => $.pm_sync.created_toast),
      );
      onExit();
    };
    const onError = (err: Error) => toast.error(err.message || t(($) => $.pm_sync.save_failed));

    if (mode === "edit" && syncId) {
      updateMutation.mutate({ syncId, payload }, { onSuccess, onError });
    } else {
      createMutation.mutate(payload, { onSuccess, onError });
    }
  };

  return (
    <SettingsTab title={mode === "edit" ? t(($) => $.pm_sync.wizard_edit_title) : t(($) => $.pm_sync.wizard_new_title)}>
      <SettingsCard className="overflow-hidden">
        <div className="flex items-center justify-between border-b px-6 py-4">
          {STEPS.map((s, idx) => (
            <div key={s.n} className="flex flex-1 items-center last:flex-none">
              <button
                type="button"
                onClick={() => { if (s.n < step) setStep(s.n); }}
                className="flex flex-col items-center gap-1.5"
              >
                <span
                  className={cn(
                    "flex size-6 items-center justify-center rounded-full border text-caption font-medium transition-colors",
                    s.n === step && "border-foreground text-foreground",
                    s.n < step && "border-primary bg-primary text-primary-foreground",
                    s.n > step && "border-border text-muted-foreground",
                  )}
                >
                  {s.n < step ? "✓" : s.n}
                </span>
                <span className={cn("text-caption", s.n === step ? "font-semibold text-foreground" : "text-muted-foreground")}>
                  {s.label}
                </span>
              </button>
              {idx < STEPS.length - 1 ? <div className="mx-3 mb-5 h-px flex-1 bg-border" /> : null}
            </div>
          ))}
        </div>

        <div className="p-6">
          {step === 1 ? (
            <StepConfigure
              wsId={wsId}
              descriptor={descriptor}
              draft={draft}
              spaces={spaces}
              spacesLoading={overviewQuery.isLoading}
              editWorkspaceID={editingSync?.target_workspace_id}
              onChange={patchDraft}
            />
          ) : null}
          {step === 2 ? <StepStatusMapping wsId={wsId} draft={draft} onChange={patchDraft} /> : null}
          {step === 3 ? (
            <StepMemberMapping
              wsId={wsId}
              draft={draft}
              membersLoading={membersLoading}
              membersError={membersQuery.isError}
              onRetryMembers={() => void membersQuery.refetch()}
              onChange={patchDraft}
            />
          ) : null}
          {step === 4 ? (
            <StepImportOptions
              wsId={wsId}
              draft={draft}
              onChange={patchDraft}
              onPreviewPendingChange={setPreviewPending}
            />
          ) : null}
          {step === 5 ? (
            <StepConfirm
              draft={draft}
              effectiveStatusMapping={effectiveStatusMapping}
              webhookURL={webhookURL}
              targetWorkspaceName={targetWorkspaceName}
              onJump={setStep}
            />
          ) : null}

          <div className="mt-6 flex items-center justify-between border-t pt-4">
            <Button variant="ghost" onClick={() => (step === 1 ? onExit() : setStep(step - 1))}>
              {step === 1 ? t(($) => $.pm_sync.back) : t(($) => $.pm_sync.prev)}
            </Button>
            {step < 5 ? (
              <Button disabled={!canNext} aria-busy={stepLoading} onClick={() => setStep(step + 1)}>
                {stepLoading ? <Loader2 className="animate-spin" /> : null}
                {t(($) => $.pm_sync.next)}
              </Button>
            ) : (
              <Button disabled={pending} onClick={handleSubmit}>
                {pending ? <Loader2 className="animate-spin" /> : null}
                {mode === "edit"
                  ? t(($) => $.pm_sync.save_config)
                  : draft.importHistory
                    ? t(($) => $.pm_sync.create_and_import)
                    : t(($) => $.pm_sync.create_confirm)}
              </Button>
            )}
          </div>
        </div>
      </SettingsCard>
    </SettingsTab>
  );
}
