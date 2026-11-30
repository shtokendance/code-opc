"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Check, RefreshCw } from "@multica/ui/icons";
import { useCurrentWorkspace } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import {
  pmKeys,
  pmOverviewOptions,
  pmProjectSyncsOptions,
  useTriggerPMSync,
  useUpsertPMUserBinding,
} from "@multica/core/pm-sync";
import {
  SettingsCard,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "../settings/components/settings-layout";
import { LarkMark } from "../settings/components/lark-mark";

export function PMProjectSyncTab() {
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const qc = useQueryClient();

  const overviewQuery = useQuery(pmOverviewOptions(wsId));
  const syncsQuery = useQuery(pmProjectSyncsOptions(wsId));
  const projectsQuery = useQuery(projectListOptions(wsId));
  const triggerSync = useTriggerPMSync(wsId);
  const upsertBinding = useUpsertPMUserBinding(wsId, "feishu_project");

  const [manualUserKey, setManualUserKey] = useState("");

  if (!wsId) return null;

  const overview = overviewQuery.data;
  const syncs = syncsQuery.data ?? [];
  const projects = projectsQuery.data ?? [];

  const handleBindUserKey = () => {
    const trimmed = manualUserKey.trim();
    if (!trimmed) return;
    upsertBinding.mutate(trimmed, {
      onSuccess: () => {
        setManualUserKey("");
        toast.success("已绑定飞书项目账号");
        void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId) });
        void qc.invalidateQueries({ queryKey: pmKeys.projectSyncs(wsId) });
      },
      onError: (err) => toast.error(err instanceof Error ? err.message : "绑定失败"),
    });
  };

  return (
    <SettingsTab title="飞书项目" scope="workspace">
      <SettingsSection title="服务端自动同步状态">
        <SettingsCard>
          <SettingsRow
            label={
              <span className="flex items-center gap-2">
                <LarkMark className="h-4 w-4" />
                <span>飞书项目（服务端自动同步）</span>
              </span>
            }
            description={
              overview?.server_configured
                ? "服务端已配置插件凭证，将每 5 分钟自动拉取飞书项目空间、工作项与工作流节点。"
                : "服务端尚未配置 FEISHU_PROJECT_PLUGIN_ID / SECRET，请联系管理员配置。"
            }
          >
            {overview?.server_configured ? (
              <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2.5 py-0.5 text-xs text-emerald-600">
                <Check className="h-3 w-3" />
                自动同步已开启
              </span>
            ) : (
              <span className="rounded-full bg-muted px-2.5 py-0.5 text-xs text-muted-foreground">
                未配置
              </span>
            )}
          </SettingsRow>

          {overview?.server_configured && !overview.has_default_user_key && !overview.user_bound ? (
            <div className="border-t px-4 py-3 flex flex-col gap-2 bg-muted/20">
              <div className="text-xs text-muted-foreground">
                服务端未设置默认读取账号（FEISHU_PROJECT_DEFAULT_USER_KEY），可绑定你的飞书项目 user_key（左下角双击头像复制）以立即触发同步：
              </div>
              <div className="flex items-center gap-2">
                <Input
                  value={manualUserKey}
                  onChange={(e) => setManualUserKey(e.target.value)}
                  placeholder="粘贴飞书项目 user_key"
                  className="max-w-xs"
                />
                <Button
                  size="sm"
                  onClick={handleBindUserKey}
                  disabled={!manualUserKey.trim() || upsertBinding.isPending}
                >
                  绑定
                </Button>
              </div>
            </div>
          ) : null}
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title="已同步的飞书项目">
        <SettingsCard>
          {syncs.length === 0 ? (
            <div className="px-4 py-6 text-center text-xs text-muted-foreground">
              {overview?.server_configured
                ? "暂无已同步的飞书项目空间（服务端会在后台自动发现并同步）。"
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
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={triggerSync.isPending}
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
                </SettingsRow>
              );
            })
          )}
        </SettingsCard>
      </SettingsSection>
    </SettingsTab>
  );
}
