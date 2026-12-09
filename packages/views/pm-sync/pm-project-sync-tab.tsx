"use client";

import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Check, RefreshCw } from "@multica/ui/icons";
import { useCurrentWorkspace } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import {
  pmOverviewOptions,
  pmProjectSyncsOptions,
  useCreatePMProjectSync,
  useDeletePMProjectSync,
  useTriggerPMSync,
} from "@multica/core/pm-sync";
import {
  SettingsCard,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "../settings/components/settings-layout";
import { LarkMark } from "../settings/components/lark-mark";
import { PMUserBindingSection } from "./pm-user-binding-section";

export function PMProjectSyncTab() {
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";

  const overviewQuery = useQuery(pmOverviewOptions(wsId));
  const syncsQuery = useQuery(pmProjectSyncsOptions(wsId));
  const projectsQuery = useQuery(projectListOptions(wsId));
  const triggerSync = useTriggerPMSync(wsId);
  const createSync = useCreatePMProjectSync(wsId);
  const deleteSync = useDeletePMProjectSync(wsId);

  if (!wsId) return null;

  const overview = overviewQuery.data;
  const syncs = syncsQuery.data ?? [];
  const projects = projectsQuery.data ?? [];

  const remoteProjects = overview?.remote_projects ?? [];
  const syncedKeys = new Set(syncs.map((s) => s.external_project_key));
  const availableProjects = remoteProjects.filter((rp) => !syncedKeys.has(rp.key));

  return (
    <SettingsTab title="飞书项目" scope="workspace">
      <SettingsSection title="飞书项目连接状态">
        <SettingsCard>
          <SettingsRow
            label={
              <span className="flex items-center gap-2">
                <LarkMark className="h-4 w-4" />
                <span>飞书项目（按个人身份手动同步）</span>
              </span>
            }
            description={
              overview?.server_configured
                ? "服务端已配置插件凭据。绑定你的飞书账号后，可拉取你有权限的飞书项目并手动同步；状态变更与评论将使用操作人自己的身份同步到飞书。"
                : "服务端尚未配置 FEISHU_PROJECT_PLUGIN_ID / SECRET，请联系管理员配置。"
            }
          >
            {overview?.server_configured ? (
              <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2.5 py-0.5 text-xs text-emerald-600">
                <Check className="h-3 w-3" />
                {overview.user_bound ? "已就绪" : "待绑定个人身份"}
              </span>
            ) : (
              <span className="rounded-full bg-muted px-2.5 py-0.5 text-xs text-muted-foreground">
                未配置
              </span>
            )}
          </SettingsRow>

          {overview?.schema_error ? (
            <div className="border-t px-4 py-2 text-xs text-destructive bg-destructive/5">
              拉取飞书项目失败：{overview.schema_error}
            </div>
          ) : null}
        </SettingsCard>
      </SettingsSection>

      <PMUserBindingSection />

      {overview?.server_configured && overview.user_bound ? (
        <SettingsSection title="可添加的飞书项目">
          <SettingsCard>
            {availableProjects.length === 0 ? (
              <div className="px-4 py-4 text-center text-xs text-muted-foreground">
                {remoteProjects.length === 0
                  ? "未拉取到你有权限访问的飞书项目空间。"
                  : "所有可见的飞书项目均已添加到同步列表。"}
              </div>
            ) : (
              availableProjects.map((rp) => (
                <SettingsRow
                  key={rp.key}
                  label={rp.name || rp.key}
                  description={`飞书空间 Key：${rp.key}`}
                >
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={createSync.isPending || !overview.default_connection_id}
                    onClick={() =>
                      createSync.mutate(
                        {
                          connection_id: overview.default_connection_id,
                          external_project_key: rp.key,
                          external_project_name: rp.name || rp.key,
                        },
                        {
                          onSuccess: () => toast.success(`已添加 ${rp.name || rp.key}`),
                          onError: (err) =>
                            toast.error(err instanceof Error ? err.message : "添加失败"),
                        },
                      )
                    }
                  >
                    添加到同步
                  </Button>
                </SettingsRow>
              ))
            )}
          </SettingsCard>
        </SettingsSection>
      ) : null}

      <SettingsSection title="已关联的飞书项目">
        <SettingsCard>
          {syncs.length > 0 && !overview?.user_bound ? (
            <div className="border-b px-4 py-2 text-xs text-muted-foreground bg-muted/30">
              请先在上方绑定飞书项目账号后再执行同步。
            </div>
          ) : null}
          {syncs.length === 0 ? (
            <div className="px-4 py-6 text-center text-xs text-muted-foreground">
              {overview?.server_configured
                ? "暂未添加需要同步的飞书项目，请先在上方选择飞书项目添加到同步。"
                : "请先在服务端配置飞书项目凭证。"}
            </div>
          ) : (
            syncs.map((s) => {
              const proj = projects.find((p) => p.id === s.project_id);
              return (
                <SettingsRow
                  key={s.id}
                  label={`${proj?.title ?? s.external_project_key}`}
                  description={`飞书空间：${s.external_project_key} · 已同步 ${s.synced_issues_count} 条工作项${
                    s.last_synced_at
                      ? ` · 上次同步 ${new Date(s.last_synced_at).toLocaleString()}`
                      : ""
                  }`}
                >
                  <div className="flex items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={triggerSync.isPending || !overview?.user_bound}
                      onClick={() =>
                        triggerSync.mutate(
                          { syncId: s.id, full: false },
                          {
                            onSuccess: (res) => toast.success(`同步完成：${res.synced} 条`),
                            onError: (err) =>
                              toast.error(err instanceof Error ? err.message : "同步失败"),
                          },
                        )
                      }
                    >
                      <RefreshCw className="h-3.5 w-3.5 mr-1" />
                      立即同步
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={deleteSync.isPending}
                      onClick={() =>
                        deleteSync.mutate(s.id, {
                          onSuccess: () => toast.success("已移除同步配置"),
                          onError: (err) =>
                            toast.error(err instanceof Error ? err.message : "移除失败"),
                        })
                      }
                    >
                      移除
                    </Button>
                  </div>
                </SettingsRow>
              );
            })
          )}
        </SettingsCard>
      </SettingsSection>
    </SettingsTab>
  );
}
