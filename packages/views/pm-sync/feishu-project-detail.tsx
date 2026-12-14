"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Button } from "@multica/ui/components/ui/button";
import { Progress } from "@multica/ui/components/ui/progress";
import { ArrowLeft, ArrowUpRight, History, Plus, RefreshCw } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { memberListOptions, workspaceKeys } from "@multica/core/workspace/queries";
import {
  pmConnectionsOptions,
  pmImportsOptions,
  pmKeys,
  pmOverviewOptions,
  pmProjectSyncsOptions,
  pmSyncLogsOptions,
  useBackfillPMProjectSync,
  useCancelPMImport,
  useDeletePMConnection,
  useDeletePMProjectSync,
  useTestPMConnection,
  useTriggerPMSync,
  type PMImportJob,
  type PMProjectSync,
  type PMProviderDescriptor,
} from "@multica/core/pm-sync";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import {
  SettingsCard,
  SettingsReadOnlyNotice,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "../settings/components/settings-layout";
import { LarkMark } from "../settings/components/lark-mark";
import { PMConnectionDialog } from "./pm-connection-dialog";
import { PMUserBindingRow } from "./pm-user-binding-row";
import { PMBackfillDialog } from "./pm-backfill-dialog";
import { PMImportDialog } from "./pm-import-dialog";

function maskPluginID(id?: string) {
  if (!id) return "";
  return id.length > 10 ? `${id.slice(0, 8)}••••${id.slice(-4)}` : id;
}

function ImportProgress({
  job,
  canCancel,
  onCancel,
  cancelling,
}: {
  job: PMImportJob;
  canCancel: boolean;
  onCancel: () => void;
  cancelling: boolean;
}) {
  const { t } = useT("settings");
  const pct = job.total_count > 0 ? Math.min(100, Math.round((job.processed_count / job.total_count) * 100)) : 0;
  return (
    <div className="space-y-2 border-t bg-muted/20 px-4 py-3">
      <div className="flex items-center justify-between gap-3 text-caption text-muted-foreground">
        <span>
          {t(($) => $.pm_sync.import_progress, {
            processed: job.processed_count,
            total: job.total_count || "…",
            pct,
            failed: job.failed_count > 0 ? t(($) => $.pm_sync.import_failed_suffix, { count: job.failed_count }) : "",
          })}
        </span>
        {canCancel ? (
          <Button variant="ghost" size="xs" disabled={cancelling} onClick={onCancel}>
            {t(($) => $.pm_sync.cancel)}
          </Button>
        ) : null}
      </div>
      <Progress value={pct} className="w-full" />
    </div>
  );
}

function SyncLogList({ wsId, syncId }: { wsId: string; syncId: string }) {
  const { t } = useT("settings");
  const logsQuery = useQuery(pmSyncLogsOptions(wsId, syncId, true));
  const logs = logsQuery.data ?? [];
  return (
    <div className="border-t bg-muted/20 px-4 py-3">
      {logsQuery.isLoading ? (
        <div className="text-caption text-muted-foreground">{t(($) => $.pm_sync.loading)}</div>
      ) : logs.length === 0 ? (
        <div className="text-caption text-muted-foreground">{t(($) => $.pm_sync.sync_logs_empty)}</div>
      ) : (
        <div className="space-y-1.5">
          {logs.map((entry) => (
            <div key={entry.id} className="flex flex-wrap items-center justify-between gap-2 text-caption">
              <div className="flex min-w-0 items-center gap-2">
                <span
                  className={cn(
                    "size-1.5 shrink-0 rounded-full",
                    entry.status === "success" ? "bg-emerald-500" : "bg-destructive",
                  )}
                />
                <span className="font-mono text-muted-foreground">{entry.event_type}</span>
                <span className="truncate text-foreground">
                  {entry.entity_type}
                  {entry.external_id ? ` #${entry.external_id}` : ""}
                </span>
                {entry.message ? (
                  <span className="truncate text-destructive">{entry.message}</span>
                ) : null}
              </div>
              <span className="shrink-0 text-muted-foreground">
                {entry.actor_name ? `${entry.actor_name} · ` : ""}
                {new Date(entry.created_at).toLocaleTimeString()}
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export function FeishuProjectDetail({
  wsId,
  descriptor,
  onBack,
  onConfigureSpace,
  onNewSync,
  onEditSync,
}: {
  wsId: string;
  descriptor: PMProviderDescriptor;
  onBack: () => void;
  onConfigureSpace: (spaceKey: string) => void;
  onNewSync: () => void;
  onEditSync: (syncId: string) => void;
}) {
  const { t } = useT("settings");
  const [connDialogOpen, setConnDialogOpen] = useState(false);
  const [appDialogOpen, setAppDialogOpen] = useState(false);
  const [editingConnId, setEditingConnId] = useState<string | null>(null);
  const [deletingConnId, setDeletingConnId] = useState<string | null>(null);
  const [deletingSyncId, setDeletingSyncId] = useState<string | null>(null);
  const [backfillSync, setBackfillSync] = useState<PMProjectSync | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [expandedLogSyncId, setExpandedLogSyncId] = useState<string | null>(null);

  const qc = useQueryClient();
  const currentUser = useAuthStore((s) => s.user);
  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: !!wsId,
  });
  const myRole = members.find((m) => m.user_id === currentUser?.id)?.role ?? null;
  const isAdmin = myRole === "owner" || myRole === "admin";

  const overviewQuery = useQuery(pmOverviewOptions(wsId, descriptor.id));
  const connectionsQuery = useQuery(pmConnectionsOptions(wsId));
  const importsQuery = useQuery(pmImportsOptions(wsId, true));
  const jobs = useMemo(() => importsQuery.data ?? [], [importsQuery.data]);
  const hasActiveJob = jobs.some((j) => j.status === "pending" || j.status === "running");
  const syncsQuery = useQuery(pmProjectSyncsOptions(wsId, hasActiveJob));

  const terminalJobSig = jobs
    .filter((j) => j.status === "completed" || j.status === "failed" || j.status === "cancelled")
    .map((j) => `${j.id}:${j.status}:${j.finished_at ?? ""}`)
    .join("|");
  const prevTerminalRef = useRef<{ wsId: string; sig: string } | null>(null);

  useEffect(() => {
    if (!importsQuery.isSuccess) return;
    const prev = prevTerminalRef.current;
    if (!prev || prev.wsId !== wsId) {
      prevTerminalRef.current = { wsId, sig: terminalJobSig };
      return;
    }
    if (prev.sig === terminalJobSig) return;
    prevTerminalRef.current = { wsId, sig: terminalJobSig };

    void qc.invalidateQueries({ queryKey: pmKeys.projectSyncs(wsId) });
    void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId, descriptor.id) });
    void qc.invalidateQueries({ queryKey: ["pm-sync", wsId, "sync-logs"] });
    const targetWsIds = new Set(jobs.map((j) => j.workspace_id).filter(Boolean));
    for (const targetWsId of targetWsIds) {
      void qc.invalidateQueries({ queryKey: ["issues", targetWsId] });
      void qc.invalidateQueries({ queryKey: pmKeys.sprints(targetWsId) });
      void qc.invalidateQueries({ queryKey: workspaceKeys.members(targetWsId) });
    }
  }, [importsQuery.isSuccess, terminalJobSig, jobs, qc, wsId, descriptor.id]);

  const overview = overviewQuery.data;
  const connections = (connectionsQuery.data ?? []).filter((c) => c.provider === descriptor.id);
  const activeConn = connections[0];
  const spaces = overview?.remote_projects ?? [];
  const allSyncs = (syncsQuery.data ?? []).filter((s) => s.provider === descriptor.id);
  const ready = Boolean(overview?.has_connection && overview?.user_bound);

  const testConn = useTestPMConnection(wsId);
  const deleteConn = useDeletePMConnection(wsId);
  const deleteSync = useDeletePMProjectSync(wsId);
  const triggerSync = useTriggerPMSync(wsId);
  const cancelImport = useCancelPMImport(wsId);
  const backfillMutation = useBackfillPMProjectSync(wsId);

  const editingConn = connections.find((c) => c.id === editingConnId) ?? null;

  return (
    <SettingsTab
      title={descriptor.name}
      description={descriptor.description}
      scope="workspace"
      breadcrumb={
        <Button variant="link" size="sm" className="h-auto px-0 text-muted-foreground" onClick={onBack}>
          <ArrowLeft className="size-3.5" />
          {t(($) => $.pm_sync.catalog_title)}
        </Button>
      }
    >
      {wsId && myRole && !isAdmin ? <SettingsReadOnlyNotice wsId={wsId} /> : null}
      <div className="flex items-center gap-3">
        <div className="flex size-12 items-center justify-center rounded-xl border bg-card shadow-sm">
          <LarkMark className="size-7" />
        </div>
        <div>
          <h2 className="text-title-lg font-semibold">{descriptor.name}</h2>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.pm_sync.space_pair_desc, { space: descriptor.space_label })}
          </p>
        </div>
      </div>

      <SettingsSection title={t(($) => $.pm_sync.connection_section)}>
        <div className="space-y-4">
          {/* Step 1: Feishu Open Platform OAuth app */}
          <SettingsCard>
            <SettingsRow
              label={t(($) => $.pm_sync.step_app_title)}
              description={t(($) => $.pm_sync.step_app_desc)}
            >
              {null}
            </SettingsRow>
            {!activeConn ? (
              <div className="flex items-center justify-between gap-3 px-4 py-4">
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.pm_sync.step_app_need_project)}
                </span>
                {isAdmin ? (
                  <Button variant="outline" size="sm" disabled>
                    {t(($) => $.pm_sync.configure_app)}
                  </Button>
                ) : null}
              </div>
            ) : (
              <SettingsRow
                label={
                  <span className="flex items-center gap-2">
                    <span className={cn("size-2 rounded-full", activeConn.app_id ? "bg-emerald-500" : "bg-muted-foreground/40")} />
                    {activeConn.app_id
                      ? t(($) => $.pm_sync.app_configured_label, { id: maskPluginID(activeConn.app_id) })
                      : t(($) => $.pm_sync.app_not_configured)}
                  </span>
                }
                description={
                  activeConn.app_id
                    ? activeConn.has_app_secret
                      ? t(($) => $.pm_sync.app_secret_ready)
                      : t(($) => $.pm_sync.app_secret_missing)
                    : undefined
                }
              >
                {isAdmin ? (
                  <Button variant="outline" size="sm" onClick={() => setAppDialogOpen(true)}>
                    {activeConn.app_id ? t(($) => $.pm_sync.edit_app) : t(($) => $.pm_sync.configure_app)}
                  </Button>
                ) : null}
              </SettingsRow>
            )}
          </SettingsCard>

          {/* Step 2: Feishu Project plugin credentials */}
          <SettingsCard>
            {connections.length === 0 ? (
              <>
                <SettingsRow
                  label={t(($) => $.pm_sync.step_project_title)}
                  description={t(($) => $.pm_sync.step_project_desc)}
                >
                  {null}
                </SettingsRow>
                <div className="flex items-center justify-between gap-3 px-4 py-4">
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.pm_sync.no_instance, { name: descriptor.name })}
                  </span>
                  {isAdmin ? (
                    <Button onClick={() => { setEditingConnId(null); setConnDialogOpen(true); }}>
                      {t(($) => $.pm_sync.bind_button)}
                    </Button>
                  ) : null}
                </div>
              </>
            ) : (
              <>
                <SettingsRow
                  label={t(($) => $.pm_sync.step_project_title)}
                  description={t(($) => $.pm_sync.step_project_desc)}
                >
                  {isAdmin ? (
                    <Button
                      variant="outline"
                      size="xs"
                      onClick={() => { setEditingConnId(null); setConnDialogOpen(true); }}
                    >
                      <Plus className="size-3.5" />
                      {t(($) => $.pm_sync.bind_new_instance)}
                    </Button>
                  ) : null}
                </SettingsRow>
                {connections.map((conn) => (
                  <SettingsRow
                    key={conn.id}
                    label={
                      <span className="flex items-center gap-2">
                        <span className="size-2 rounded-full bg-emerald-500" />
                        {conn.name} · {(conn.base_url ?? "project.feishu.cn").replace(/^https?:\/\//, "")}
                      </span>
                    }
                    description={t(($) => $.pm_sync.plugin_id_label, { id: maskPluginID(conn.plugin_id) })}
                  >
                    {isAdmin ? (
                      <div className="flex items-center gap-1">
                        <Button
                          variant="outline"
                          size="xs"
                          disabled={testConn.isPending}
                          onClick={() =>
                            testConn.mutate(conn.id, {
                              onSuccess: () => toast.success(t(($) => $.pm_sync.test_ok)),
                              onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.test_failed)),
                            })
                          }
                        >
                          {t(($) => $.pm_sync.test)}
                        </Button>
                        <Button
                          variant="ghost"
                          size="xs"
                          onClick={() => { setEditingConnId(conn.id); setConnDialogOpen(true); }}
                        >
                          {t(($) => $.pm_sync.edit)}
                        </Button>
                        <Button variant="ghost" size="xs" onClick={() => setDeletingConnId(conn.id)}>
                          {t(($) => $.pm_sync.unbind)}
                        </Button>
                      </div>
                    ) : null}
                  </SettingsRow>
                ))}
              </>
            )}
          </SettingsCard>

          {/* Step 3: Personal Feishu identity */}
          {activeConn ? (
            <SettingsCard>
              <div className="px-4 pt-3 text-caption font-medium text-muted-foreground">
                {t(($) => $.pm_sync.step_identity_title)}
              </div>
              <PMUserBindingRow
                wsId={wsId}
                provider={descriptor.id}
                oauthConfigured={Boolean(
                  activeConn.app_id && activeConn.has_app_secret && overview?.oauth_configured,
                )}
              />
            </SettingsCard>
          ) : null}
        </div>
        {overview?.schema_error ? (
          <p className="rounded-md bg-destructive/5 px-3 py-2 text-caption text-destructive">
            {t(($) => $.pm_sync.schema_error, { error: overview.schema_error })}
          </p>
        ) : null}
      </SettingsSection>

      {ready && activeConn ? (
        <SettingsSection
          title={t(($) => $.pm_sync.spaces_section, { space: descriptor.space_label })}
          description={t(($) => $.pm_sync.spaces_desc, { count: spaces.length })}
          action={
            <Button
              variant="ghost"
              size="xs"
              onClick={() => overviewQuery.refetch()}
              disabled={overviewQuery.isFetching}
            >
              <RefreshCw className={cn("size-3.5", overviewQuery.isFetching && "animate-spin")} />
              {t(($) => $.pm_sync.refresh_list)}
            </Button>
          }
        >
          <SettingsCard>
            {spaces.length === 0 ? (
              <div className="px-4 py-6 text-center text-caption text-muted-foreground">
                {t(($) => $.pm_sync.no_spaces)}
              </div>
            ) : (
              spaces.map((sp) => {
                const count = allSyncs.filter((s) => s.external_project_key === sp.key).length;
                return (
                  <SettingsRow
                    key={sp.key}
                    label={
                      <span className="flex items-center gap-2">
                        <span className={cn("size-2 rounded-full", count > 0 ? "bg-amber-500" : "bg-emerald-500")} />
                        {sp.name || sp.key}
                      </span>
                    }
                    description={t(($) => $.pm_sync.space_key_desc, {
                      key: sp.key,
                      status: count > 0
                        ? t(($) => $.pm_sync.space_linked, { count })
                        : t(($) => $.pm_sync.space_unlinked),
                    })}
                  >
                    {isAdmin ? (
                      <Button variant={count > 0 ? "outline" : "default"} size="sm" onClick={() => onConfigureSpace(sp.key)}>
                        {count > 0 ? t(($) => $.pm_sync.continue_config) : t(($) => $.pm_sync.configure_sync)}
                      </Button>
                    ) : null}
                  </SettingsRow>
                );
              })
            )}
          </SettingsCard>
        </SettingsSection>
      ) : null}

      <SettingsSection title={t(($) => $.pm_sync.sync_import_section)}>
        <div className="space-y-4">
          <SettingsCard>
            <SettingsRow
              label={t(($) => $.pm_sync.pipelines_title)}
              description={t(($) => $.pm_sync.pipelines_desc)}
            >
              {isAdmin ? (
                <Button variant="outline" size="sm" disabled={!ready} onClick={onNewSync}>
                  <Plus className="size-3.5" />
                  {t(($) => $.pm_sync.new_sync)}
                </Button>
              ) : null}
            </SettingsRow>
            {allSyncs.map((s) => {
              const targetWsHref = `/${s.target_workspace_slug}/projects`;
              const activeJob = jobs.find(
                (j) => j.project_sync_id === s.id && (j.status === "pending" || j.status === "running"),
              );
              const directionLabel = s.sync_direction === "bidirectional" ? "⇄" : "→";
              return (
                <div key={s.id}>
                  <SettingsRow
                    label={
                      <span className="flex flex-wrap items-center gap-2">
                        <span className={cn("size-2 rounded-full", s.last_sync_error ? "bg-destructive" : "bg-emerald-500")} />
                        <span>
                          {s.external_project_name || s.external_project_key}
                          {t(($) => $.pm_sync.sync_link_types_wrap, { types: s.work_item_types.join("、") })} {directionLabel}{" "}
                        </span>
                        <AppLink
                          href={targetWsHref}
                          className="inline-flex items-center gap-1 font-semibold text-primary hover:underline"
                        >
                          {s.target_workspace_name || s.target_workspace_slug}
                          <ArrowUpRight className="size-3.5" />
                        </AppLink>
                      </span>
                    }
                    description={
                      s.last_sync_error
                        ? t(($) => $.pm_sync.sync_error, { error: s.last_sync_error })
                        : t(($) => $.pm_sync.sync_row_desc, {
                            direction: s.sync_direction === "bidirectional"
                              ? t(($) => $.pm_sync.sync_direction_bi)
                              : t(($) => $.pm_sync.sync_direction_in),
                            count: s.synced_issues_count,
                            last: s.last_synced_at ? t(($) => $.pm_sync.sync_last_at, { time: new Date(s.last_synced_at).toLocaleString() }) : "",
                            actor: s.sync_actor_name ? t(($) => $.pm_sync.sync_actor, { name: s.sync_actor_name }) : "",
                          })
                    }
                  >
                    <div className="flex flex-wrap items-center gap-1">
                      <Button variant="ghost" size="xs" nativeButton={false} render={<AppLink href={targetWsHref} />}>
                        {t(($) => $.pm_sync.open_space)}
                      </Button>
                      {isAdmin ? (
                        <>
                          <Button
                            variant="outline"
                            size="xs"
                            disabled={!overview?.user_bound || triggerSync.isPending}
                            onClick={() =>
                              triggerSync.mutate(
                                { syncId: s.id },
                                {
                                  onSuccess: (res) =>
                                    toast.success(
                                      res.job_id
                                        ? t(($) => $.pm_sync.sync_queued_toast)
                                        : t(($) => $.pm_sync.sync_ok_toast, { count: res.synced }),
                                    ),
                                  onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.sync_failed)),
                                },
                              )
                            }
                          >
                            {t(($) => $.pm_sync.sync_now)}
                          </Button>
                          <Button variant="outline" size="xs" disabled={!overview?.user_bound} onClick={() => setBackfillSync(s)}>
                            {t(($) => $.pm_sync.backfill)}
                          </Button>
                        </>
                      ) : null}
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => setExpandedLogSyncId((prev) => (prev === s.id ? null : s.id))}
                      >
                        <History className="size-3.5" />
                        {t(($) => $.pm_sync.sync_logs_btn)}
                      </Button>
                      {isAdmin ? (
                        <>
                          <Button variant="ghost" size="xs" onClick={() => onEditSync(s.id)}>
                            {t(($) => $.pm_sync.edit)}
                          </Button>
                          <Button variant="ghost" size="xs" onClick={() => setDeletingSyncId(s.id)}>
                            {t(($) => $.pm_sync.delete)}
                          </Button>
                        </>
                      ) : null}
                    </div>
                  </SettingsRow>
                  {activeJob ? (
                    <ImportProgress
                      job={activeJob}
                      canCancel={isAdmin}
                      cancelling={cancelImport.isPending}
                      onCancel={() =>
                        cancelImport.mutate(activeJob.id, {
                          onSuccess: () => toast.info(t(($) => $.pm_sync.import_cancelled_toast)),
                          onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.cancel_failed)),
                        })
                      }
                    />
                  ) : null}
                  {expandedLogSyncId === s.id ? <SyncLogList wsId={wsId} syncId={s.id} /> : null}
                </div>
              );
            })}
          </SettingsCard>

          <SettingsCard>
            <SettingsRow
              label={t(($) => $.pm_sync.onetime_title)}
              description={t(($) => $.pm_sync.onetime_desc)}
            >
              {isAdmin ? (
                <Button variant="outline" size="sm" onClick={() => setImportOpen(true)}>
                  <Plus className="size-3.5" />
                  {t(($) => $.pm_sync.import_button)}
                </Button>
              ) : null}
            </SettingsRow>
            {jobs.filter((j) => !j.project_sync_id).slice(0, 1).map((j) => (
              <SettingsRow
                key={j.id}
                label={t(($) => $.pm_sync.recent_import, { time: new Date(j.created_at).toLocaleString() })}
                description={t(($) => $.pm_sync.recent_import_desc, {
                  status: j.status,
                  success: j.created_count + j.updated_count,
                  failed: j.failed_count,
                })}
              >
                {null}
              </SettingsRow>
            ))}
          </SettingsCard>
        </div>
      </SettingsSection>

      {isAdmin ? (
        <>
          <PMConnectionDialog
            wsId={wsId}
            descriptor={descriptor}
            connection={editingConn}
            fieldKeys={["name", "base_url", "plugin_id", "plugin_secret", "webhook_secret"]}
            open={connDialogOpen}
            onOpenChange={setConnDialogOpen}
          />

          {activeConn ? (
            <PMConnectionDialog
              wsId={wsId}
              descriptor={descriptor}
              connection={activeConn}
              fieldKeys={["app_id", "app_secret"]}
              title={t(($) => $.pm_sync.app_dialog_title)}
              description={t(($) => $.pm_sync.app_dialog_desc)}
              showTest={false}
              open={appDialogOpen}
              onOpenChange={setAppDialogOpen}
            />
          ) : null}

          <PMBackfillDialog
            open={Boolean(backfillSync)}
            pending={backfillMutation.isPending}
            onOpenChange={(open) => { if (!open) setBackfillSync(null); }}
            onSubmit={(scope) => {
              if (!backfillSync) return;
              backfillMutation.mutate(
                { syncId: backfillSync.id, scope },
                {
                  onSuccess: () => {
                    toast.success(t(($) => $.pm_sync.backfill_started_toast));
                    setBackfillSync(null);
                  },
                  onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.backfill_failed)),
                },
              );
            }}
          />

          {activeConn ? (
            <PMImportDialog
              wsId={wsId}
              descriptor={descriptor}
              connectionId={activeConn.id}
              spaces={spaces}
              open={importOpen}
              onOpenChange={setImportOpen}
            />
          ) : (
            <AlertDialog open={importOpen} onOpenChange={setImportOpen}>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>{t(($) => $.pm_sync.bind_first_title)}</AlertDialogTitle>
                  <AlertDialogDescription>{t(($) => $.pm_sync.bind_first_desc)}</AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel>{t(($) => $.pm_sync.got_it)}</AlertDialogCancel>
                  <AlertDialogAction onClick={() => { setImportOpen(false); setConnDialogOpen(true); }}>
                    {t(($) => $.pm_sync.go_bind)}
                  </AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
          )}

          <AlertDialog open={Boolean(deletingConnId)} onOpenChange={(open) => { if (!open) setDeletingConnId(null); }}>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t(($) => $.pm_sync.unbind_conn_title)}</AlertDialogTitle>
                <AlertDialogDescription>{t(($) => $.pm_sync.unbind_conn_desc)}</AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t(($) => $.pm_sync.cancel)}</AlertDialogCancel>
                <AlertDialogAction
                  onClick={() => {
                    if (!deletingConnId) return;
                    deleteConn.mutate(deletingConnId, {
                      onSuccess: () => { toast.success(t(($) => $.pm_sync.unbound_toast)); setDeletingConnId(null); },
                      onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.unbind_failed)),
                    });
                  }}
                >
                  {t(($) => $.pm_sync.confirm_unbind)}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>

          <AlertDialog open={Boolean(deletingSyncId)} onOpenChange={(open) => { if (!open) setDeletingSyncId(null); }}>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t(($) => $.pm_sync.delete_sync_title)}</AlertDialogTitle>
                <AlertDialogDescription>{t(($) => $.pm_sync.delete_sync_desc)}</AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t(($) => $.pm_sync.cancel)}</AlertDialogCancel>
                <AlertDialogAction
                  onClick={() => {
                    if (!deletingSyncId) return;
                    deleteSync.mutate(deletingSyncId, {
                      onSuccess: () => { toast.success(t(($) => $.pm_sync.deleted_sync_toast)); setDeletingSyncId(null); },
                      onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.delete_failed)),
                    });
                  }}
                >
                  {t(($) => $.pm_sync.confirm_delete)}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </>
      ) : null}
    </SettingsTab>
  );
}
