"use client";

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Check, Loader2 } from "@multica/ui/icons";
import {
  pmKeys,
  pmUserBindingOptions,
  useDeletePMUserBinding,
  useStartFeishuOAuth,
  useUpsertPMUserBinding,
} from "@multica/core/pm-sync";
import { useT } from "../i18n";
import { openExternal } from "../platform";

export function PMUserBindingRow({
  wsId,
  provider,
  oauthConfigured,
}: {
  wsId: string;
  provider: string;
  oauthConfigured: boolean;
}) {
  const { t } = useT("settings");
  const qc = useQueryClient();
  const [manualUserKey, setManualUserKey] = useState("");
  const [showManual, setShowManual] = useState(false);
  const [pollingOAuth, setPollingOAuth] = useState(false);
  const [authURL, setAuthURL] = useState<string | null>(null);

  const bindingQuery = useQuery(pmUserBindingOptions(wsId, provider));
  const startOAuth = useStartFeishuOAuth();
  const upsertMutation = useUpsertPMUserBinding(wsId, provider);
  const deleteMutation = useDeletePMUserBinding(wsId, provider);

  const bound = Boolean(bindingQuery.data?.bound);
  const binding = bindingQuery.data?.binding;

  useEffect(() => {
    if (!pollingOAuth || !wsId || bound) {
      if (bound && pollingOAuth) {
        setPollingOAuth(false);
        setAuthURL(null);
        void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId, provider) });
      }
      return;
    }
    const timer = window.setInterval(() => {
      void qc.invalidateQueries({ queryKey: pmKeys.userBinding(wsId, provider) });
    }, 2000);
    return () => window.clearInterval(timer);
  }, [pollingOAuth, wsId, bound, qc, provider]);

  const handleOAuthBind = () => {
    startOAuth.mutate(undefined, {
      onSuccess: (res) => {
        if (res.auth_url) {
          setAuthURL(res.auth_url);
          setPollingOAuth(true);
          openExternal(res.auth_url);
          toast.info(t(($) => $.pm_sync.oauth_opened_toast));
        }
      },
      onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.oauth_failed)),
    });
  };

  const handleManualBind = () => {
    const trimmed = manualUserKey.trim();
    if (!trimmed) return;
    upsertMutation.mutate(trimmed, {
      onSuccess: () => {
        setManualUserKey("");
        setShowManual(false);
        toast.success(t(($) => $.pm_sync.identity_bound_toast));
      },
      onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.identity_bind_failed)),
    });
  };

  const maskKey = (key: string) =>
    key.length > 8 ? `${key.slice(0, 4)}••••${key.slice(-4)}` : key;

  const boundIdentity = binding
    ? `${binding.external_meta?.name ? `${String(binding.external_meta.name)} · ` : ""}${maskKey(binding.external_user_id)}`
    : "";

  return (
    <div className="space-y-2 bg-muted/20 px-4 py-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2 text-body font-medium">
            {bound ? <Check className="size-3.5 text-emerald-600" /> : null}
            {t(($) => $.pm_sync.identity_title)}
          </div>
          <p className="mt-0.5 text-caption text-muted-foreground">
            {bound && binding
              ? t(($) => $.pm_sync.identity_bound, { identity: boundIdentity, source: binding.bind_source })
              : oauthConfigured
                ? t(($) => $.pm_sync.identity_unbound_oauth)
                : t(($) => $.pm_sync.identity_unbound_manual)}
          </p>
        </div>
        {bound ? (
          <div className="flex items-center gap-1">
            <Button
              variant="ghost"
              size="xs"
              disabled={upsertMutation.isPending}
              onClick={() =>
                upsertMutation.mutate(undefined, {
                  onSuccess: () => toast.success(t(($) => $.pm_sync.identity_refreshed_toast)),
                  onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.identity_refresh_failed)),
                })
              }
            >
              {t(($) => $.pm_sync.identity_refresh)}
            </Button>
            <Button
              variant="ghost"
              size="xs"
              disabled={deleteMutation.isPending}
              onClick={() =>
                deleteMutation.mutate(undefined, {
                  onSuccess: () => toast.success(t(($) => $.pm_sync.identity_unbound_toast)),
                  onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.identity_unbind_failed)),
                })
              }
            >
              {t(($) => $.pm_sync.unbind)}
            </Button>
          </div>
        ) : (
          <div className="flex items-center gap-2">
            <span
              className={!oauthConfigured ? "inline-flex cursor-not-allowed" : "inline-flex"}
              title={!oauthConfigured ? t(($) => $.pm_sync.identity_unbound_manual) : undefined}
            >
              <Button
                size="sm"
                variant={oauthConfigured ? "default" : "secondary"}
                onClick={handleOAuthBind}
                disabled={!oauthConfigured || startOAuth.isPending || pollingOAuth}
              >
                {pollingOAuth ? <Loader2 className="animate-spin" /> : null}
                {pollingOAuth ? t(($) => $.pm_sync.oauth_waiting) : t(($) => $.pm_sync.oauth_bind)}
              </Button>
            </span>
            {pollingOAuth ? (
              <Button variant="ghost" size="sm" onClick={() => { setPollingOAuth(false); setAuthURL(null); }}>
                {t(($) => $.pm_sync.cancel)}
              </Button>
            ) : null}
            <Button
              variant={oauthConfigured ? "ghost" : "outline"}
              size="sm"
              onClick={() => setShowManual((v) => !v)}
            >
              {t(($) => $.pm_sync.manual_fill)}
            </Button>
          </div>
        )}
      </div>

      {!bound && pollingOAuth && authURL ? (
        <div className="flex items-center justify-between gap-2 text-caption text-muted-foreground">
          <span>{t(($) => $.pm_sync.oauth_popup_hint)}</span>
          <Button variant="outline" size="xs" onClick={() => openExternal(authURL)}>
            {t(($) => $.pm_sync.oauth_open_page)}
          </Button>
        </div>
      ) : null}

      {!bound && showManual ? (
        <div className="flex items-center gap-2 pt-1">
          <Input
            value={manualUserKey}
            onChange={(e) => setManualUserKey(e.target.value)}
            placeholder={t(($) => $.pm_sync.manual_placeholder)}
            className="max-w-sm"
          />
          <Button
            size="sm"
            variant="outline"
            disabled={!manualUserKey.trim() || upsertMutation.isPending}
            onClick={handleManualBind}
          >
            {t(($) => $.pm_sync.manual_verify_bind)}
          </Button>
        </div>
      ) : null}
    </div>
  );
}
