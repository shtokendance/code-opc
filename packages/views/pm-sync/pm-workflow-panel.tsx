"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Check, Circle, ExternalLink } from "@multica/ui/icons";
import { ApiError } from "@multica/core/api";
import { useCurrentWorkspace } from "@multica/core/paths";
import { issueKeys } from "@multica/core/issues/queries";
import {
  pmIssueDetailOptions,
  useTransitionPMIssue,
  type PMFieldSchema,
  type PMTransitionValidationErrorPayload,
} from "@multica/core/pm-sync";
import { useT } from "../i18n";
import { LarkMark } from "../settings/components/lark-mark";
import { PMTransitionFieldsDialog } from "./pm-transition-fields-dialog";

interface PMWorkflowPanelProps {
  issueId: string;
}

export function PMWorkflowPanel({ issueId }: PMWorkflowPanelProps) {
  const { t } = useT("settings");
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const qc = useQueryClient();

  const detailQuery = useQuery(pmIssueDetailOptions(wsId, issueId));
  const transitionMutation = useTransitionPMIssue(wsId, issueId);

  const [pendingNodeKey, setPendingNodeKey] = useState<string | null>(null);
  const [missingFields, setMissingFields] = useState<PMFieldSchema[]>([]);

  const detail = detailQuery.data;
  if (!wsId || !detail?.linked) return null;

  const runCompleteNode = (nodeKey: string, fields?: Record<string, unknown>) => {
    transitionMutation.mutate(
      {
        action: "complete_node",
        node_key: nodeKey,
        fields,
      },
      {
        onSuccess: () => {
          setPendingNodeKey(null);
          setMissingFields([]);
          toast.success(t(($) => $.pm_sync.wf_toast_ok));
          void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
        },
        onError: (err) => {
          if (err instanceof ApiError && err.status === 422 && err.body) {
            const payload = err.body as PMTransitionValidationErrorPayload;
            if (payload.missing_fields && payload.missing_fields.length > 0) {
              setPendingNodeKey(nodeKey);
              setMissingFields(payload.missing_fields);
              return;
            }
            toast.error(payload.message || t(($) => $.pm_sync.wf_toast_invalid));
            return;
          }
          toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.wf_toast_failed));
        },
      },
    );
  };

  return (
    <>
      <div className="my-3 rounded-lg border bg-card/50 p-3">
        <div className="flex items-center justify-between gap-2 border-b pb-2.5">
          <div className="flex items-center gap-2 text-caption font-medium">
            <LarkMark className="size-3.5" />
            <span>{t(($) => $.pm_sync.wf_panel_title, { id: detail.external_issue_id ?? "" })}</span>
            {detail.sync_status === "failed" ? (
              <span className="rounded bg-destructive/15 px-1.5 py-0.5 text-caption text-destructive">
                {t(($) => $.pm_sync.wf_sync_failed, { error: detail.sync_error ? `：${detail.sync_error}` : "" })}
              </span>
            ) : null}
          </div>
          {detail.external_url ? (
            <a
              href={detail.external_url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-caption text-muted-foreground hover:text-foreground"
            >
              <span>{t(($) => $.pm_sync.wf_open_external)}</span>
              <ExternalLink className="size-3" />
            </a>
          ) : null}
        </div>

        {detail.nodes.length > 0 ? (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            {detail.nodes.map((node) => {
              const isCompleted = node.status === "completed";
              const isActive = node.status === "in_progress";
              return (
                <div
                  key={node.node_key}
                  className={`flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-caption ${
                    isActive
                      ? "border-primary/50 bg-primary/5"
                      : isCompleted
                        ? "border-border bg-muted/40 text-muted-foreground"
                        : "border-border/60 text-muted-foreground"
                  }`}
                >
                  {isCompleted ? (
                    <Check className="size-3.5 text-emerald-500" />
                  ) : (
                    <Circle
                      className={`size-3.5 ${isActive ? "text-primary" : "text-muted-foreground/50"}`}
                    />
                  )}
                  <span className="font-medium">{node.name}</span>
                  {isActive ? (
                    <Button
                      size="xs"
                      variant="secondary"
                      disabled={transitionMutation.isPending}
                      onClick={() => runCompleteNode(node.node_key)}
                    >
                      {t(($) => $.pm_sync.wf_complete_node)}
                    </Button>
                  ) : null}
                </div>
              );
            })}
          </div>
        ) : (
          <div className="mt-2 text-caption text-muted-foreground">
            {t(($) => $.pm_sync.wf_empty_nodes)}
          </div>
        )}
      </div>

      <PMTransitionFieldsDialog
        open={Boolean(pendingNodeKey && missingFields.length > 0)}
        title={t(($) => $.pm_sync.wf_dialog_title)}
        fields={missingFields}
        pending={transitionMutation.isPending}
        onClose={() => {
          setPendingNodeKey(null);
          setMissingFields([]);
        }}
        onSubmit={(values) => {
          if (pendingNodeKey) {
            runCompleteNode(pendingNodeKey, values);
          }
        }}
      />
    </>
  );
}
