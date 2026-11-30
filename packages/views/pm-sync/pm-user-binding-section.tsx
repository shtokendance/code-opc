"use client";

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  pmKeys,
  pmUserBindingOptions,
  useDeletePMUserBinding,
  useStartFeishuOAuth,
  useUpsertPMUserBinding,
} from "@multica/core/pm-sync";
import {
  SettingsCard,
  SettingsRow,
  SettingsSection,
} from "../settings/components/settings-layout";
import { LarkMark } from "../settings/components/lark-mark";
import { openExternal } from "../platform";

export function PMUserBindingSection() {
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const qc = useQueryClient();
  const [manualUserKey, setManualUserKey] = useState("");
  const [showManual, setShowManual] = useState(false);
  const [pollingOAuth, setPollingOAuth] = useState(false);
  const [authURL, setAuthURL] = useState<string | null>(null);

  const bindingQuery = useQuery(pmUserBindingOptions(wsId, "feishu_project"));
  const startOAuth = useStartFeishuOAuth();
  const upsertMutation = useUpsertPMUserBinding(wsId, "feishu_project");
  const deleteMutation = useDeletePMUserBinding(wsId, "feishu_project");

  const bound = bindingQuery.data?.bound;
  const binding = bindingQuery.data?.binding;

  useEffect(() => {
    if (!pollingOAuth || !wsId || bound) {
      if (bound && pollingOAuth) {
        setPollingOAuth(false);
        setAuthURL(null);
        void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId) });
      }
      return;
    }
    const timer = window.setInterval(() => {
      void qc.invalidateQueries({ queryKey: pmKeys.userBinding(wsId, "feishu_project") });
    }, 2000);
    return () => window.clearInterval(timer);
  }, [pollingOAuth, wsId, bound, qc]);

  if (!wsId) return null;

  const handleOAuthBind = () => {
    startOAuth.mutate(undefined, {
      onSuccess: (res) => {
        if (res.auth_url) {
          setAuthURL(res.auth_url);
          setPollingOAuth(true);
          openExternal(res.auth_url);
          toast.info("已在浏览器打开飞书授权页，请完成登录授权");
        }
      },
      onError: (err) => {
        toast.error(err instanceof Error ? err.message : "发起飞书登录失败");
      },
    });
  };

  const handleAutoBind = () => {
    upsertMutation.mutate(undefined, {
      onSuccess: () => {
        toast.success("已自动关联飞书项目账号");
      },
      onError: (err) => {
        setShowManual(true);
        toast.error(err instanceof Error ? err.message : "自动关联失败，可尝试手动输入 user_key");
      },
    });
  };

  const handleManualBind = () => {
    const trimmed = manualUserKey.trim();
    if (!trimmed) return;
    upsertMutation.mutate(trimmed, {
      onSuccess: () => {
        setManualUserKey("");
        setShowManual(false);
        toast.success("已绑定飞书项目 user_key");
      },
      onError: (err) => {
        toast.error(err instanceof Error ? err.message : "绑定失败");
      },
    });
  };

  const handleUnbind = () => {
    deleteMutation.mutate(undefined, {
      onSuccess: () => toast.success("已解除飞书项目绑定"),
      onError: (err) => toast.error(err instanceof Error ? err.message : "解绑失败"),
    });
  };

  return (
    <SettingsSection title="飞书项目身份绑定">
      <SettingsCard>
        <SettingsRow
          label={
            <span className="flex items-center gap-2">
              <LarkMark className="h-4 w-4" />
              <span>飞书项目（Feishu Project）</span>
            </span>
          }
          description={
            bound && binding
              ? `已绑定 user_key：${binding.external_user_id}（来源：${binding.bind_source}）`
              : "绑定后，你在客户端推进工作流节点或修改状态时将以本人身份同步回写飞书项目。"
          }
        >
          {bound ? (
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={handleAutoBind}
                disabled={upsertMutation.isPending}
              >
                刷新身份
              </Button>
              <Button
                variant="ghost"
                size="sm"
                onClick={handleUnbind}
                disabled={deleteMutation.isPending}
              >
                解除绑定
              </Button>
            </div>
          ) : (
            <div className="flex items-center gap-2">
              <Button
                size="sm"
                onClick={handleOAuthBind}
                disabled={startOAuth.isPending || pollingOAuth}
              >
                {pollingOAuth ? "等待飞书授权..." : "飞书登录绑定"}
              </Button>
              {pollingOAuth ? (
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setPollingOAuth(false);
                    setAuthURL(null);
                  }}
                >
                  取消
                </Button>
              ) : null}
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setShowManual((v) => !v)}
              >
                手动填写
              </Button>
            </div>
          )}
        </SettingsRow>

        {!bound && pollingOAuth && authURL ? (
          <div className="border-t px-4 py-2.5 flex items-center justify-between gap-2 text-xs text-muted-foreground">
            <span>如果浏览器未自动弹出，可点击右侧按钮手动打开授权页：</span>
            <Button variant="outline" size="xs" onClick={() => openExternal(authURL)}>
              打开飞书授权页
            </Button>
          </div>
        ) : null}

        {!bound && showManual ? (
          <div className="border-t px-4 py-3 flex flex-col gap-2">
            <div className="text-xs text-muted-foreground">
              在飞书项目左下角双击个人头像即可复制 user_key：
            </div>
            <div className="flex items-center gap-2">
              <Input
                value={manualUserKey}
                onChange={(e) => setManualUserKey(e.target.value)}
                placeholder="粘贴飞书项目 user_key"
                className="max-w-sm"
              />
              <Button
                size="sm"
                onClick={handleManualBind}
                disabled={!manualUserKey.trim() || upsertMutation.isPending}
              >
                验证并绑定
              </Button>
            </div>
          </div>
        ) : null}
      </SettingsCard>
    </SettingsSection>
  );
}
