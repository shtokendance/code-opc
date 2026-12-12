"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Check, Circle, ExternalLink, RefreshCw, RotateCcw } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { ApiError } from "@multica/core/api";
import { useCurrentWorkspace } from "@multica/core/paths";
import { issueKeys } from "@multica/core/issues/queries";
import {
  pmIssueDetailOptions,
  useRefreshPMIssueWorkflow,
  useRetryPMIssueSync,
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

type PendingFieldAction =
  | { kind: "complete_node"; nodeKey: string }
  | { kind: "transition_state"; targetState: string }
  | { kind: "retry_sync" }
  | null;

export function PMWorkflowPanel({ issueId }: PMWorkflowPanelProps) {
  const { t } = useT("settings");
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const qc = useQueryClient();

  const detailQuery = useQuery(pmIssueDetailOptions(wsId, issueId));
  const transitionMutation = useTransitionPMIssue(wsId, issueId);
  const refreshMutation = useRefreshPMIssueWorkflow(wsId, issueId);
  const retryMutation = useRetryPMIssueSync(wsId, issueId);

  const [pendingAction, setPendingAction] = useState<PendingFieldAction>(null);
  const [missingFields, setMissingFields] = useState<PMFieldSchema[]>([]);

  const detail = detailQuery.data;
  if (!wsId || !detail?.linked) return null;

  const invalidateIssue = () => {
    void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
    void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
  };

  const handleActionError = (action: PendingFieldAction, err: unknown) => {
    if (err instanceof ApiError && err.status === 422 && err.body) {
      const payload = err.body as PMTransitionValidationErrorPayload;
      if (payload.missing_fields && payload.missing_fields.length > 0) {
        setPendingAction(action);
        setMissingFields(payload.missing_fields);
        return;
      }
      toast.error(payload.message || t(($) => $.pm_sync.wf_toast_invalid));
      return;
    }
    toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.wf_toast_failed));
  };

  const runCompleteNode = (nodeKey: string, fields?: Record<string, unknown>) => {
    transitionMutation.mutate(
      { action: "complete_node", node_key: nodeKey, fields },
      {
        onSuccess: () => {
          setPendingAction(null);
          setMissingFields([]);
          toast.success(t(($) => $.pm_sync.wf_toast_ok));
          invalidateIssue();
        },
        onError: (err) => handleActionError({ kind: "complete_node", nodeKey }, err),
      },
    );
  };

  const runStateTransition = (targetState: string, fields?: Record<string, unknown>) => {
    transitionMutation.mutate(
      { action: "transition_state", target_state: targetState, fields },
      {
        onSuccess: () => {
          setPendingAction(null);
          setMissingFields([]);
          toast.success(t(($) => $.pm_sync.wf_state_ok));
          invalidateIssue();
        },
        onError: (err) => handleActionError({ kind: "transition_state", targetState }, err),
      },
    );
  };

  const runRetrySync = (fields?: Record<string, unknown>) => {
    retryMutation.mutate(fields, {
      onSuccess: () => {
        setPendingAction(null);
        setMissingFields([]);
        toast.success(t(($) => $.pm_sync.wf_retry_ok));
        invalidateIssue();
      },
      onError: (err) => handleActionError({ kind: "retry_sync" }, err),
    });
  };

  const isBusy = transitionMutation.isPending || retryMutation.isPending;
  const isStateMachine =
    detail.workflow_mode === "state_machine" ||
    (detail.nodes.length === 0 && (detail.available_transitions?.length ?? 0) > 0);
  const transitions = detail.available_transitions ?? [];

  return (
    <>
      <div className="my-3 rounded-lg border bg-card/50 p-3">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-2.5">
          <div className="flex flex-wrap items-center gap-2 text-caption font-medium">
            <LarkMark className="size-3.5" />
            <span>{t(($) => $.pm_sync.wf_panel_title, { id: detail.external_issue_id ?? "" })}</span>
            {detail.sync_direction ? (
              <span className="rounded bg-muted px-1.5 py-0.5 text-caption font-normal text-muted-foreground">
                {detail.sync_direction === "bidirectional"
                  ? t(($) => $.pm_sync.sync_direction_bi)
                  : t(($) => $.pm_sync.sync_direction_in)}
              </span>
            ) : null}
            {detail.external_node_id ? (
              <span className="rounded bg-muted px-1.5 py-0.5 text-caption font-normal text-muted-foreground">
                {t(($) => $.pm_sync.wf_subtask_badge)}
              </span>
            ) : null}
            {detail.sync_status === "failed" ? (
              <span className="rounded bg-destructive/15 px-1.5 py-0.5 text-caption text-destructive">
                {t(($) => $.pm_sync.wf_sync_failed, { error: detail.sync_error ? `：${detail.sync_error}` : "" })}
              </span>
            ) : null}
          </div>
          <div className="flex items-center gap-1.5">
            {detail.sync_status === "failed" && detail.sync_direction === "bidirectional" ? (
              <Button
                size="xs"
                variant="outline"
                disabled={isBusy}
                onClick={() => runRetrySync()}
              >
                <RotateCcw className={cn("size-3", retryMutation.isPending && "animate-spin")} />
                <span>{t(($) => $.pm_sync.wf_retry_sync)}</span>
              </Button>
            ) : null}
            {!detail.external_node_id ? (
              <Button
                size="xs"
                variant="ghost"
                disabled={refreshMutation.isPending}
                onClick={() => refreshMutation.mutate()}
              >
                <RefreshCw className={cn("size-3", refreshMutation.isPending && "animate-spin")} />
                <span>{t(($) => $.pm_sync.wf_refresh)}</span>
              </Button>
            ) : null}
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
        </div>

        {isStateMachine ? (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            {detail.current_state_name || detail.current_state_key ? (
              <span className="rounded-md border border-primary/40 bg-primary/5 px-2.5 py-1 text-caption font-medium">
                {t(($) => $.pm_sync.wf_current_state, {
                  state: detail.current_state_name || detail.current_state_key || "",
                })}
              </span>
            ) : null}
            {transitions.length > 0 ? (
              transitions.map((tr) => (
                <Button
                  key={`${tr.transition_id}-${tr.target_state_key}`}
                  size="xs"
                  variant="secondary"
                  disabled={isBusy}
                  onClick={() => runStateTransition(String(tr.transition_id))}
                >
                  {tr.target_state_name || tr.target_state_key}
                </Button>
              ))
            ) : !detail.current_state_name && !detail.current_state_key ? (
              <div className="text-caption text-muted-foreground">
                {t(($) => $.pm_sync.wf_empty_nodes)}
              </div>
            ) : null}
          </div>
        ) : detail.nodes.length > 0 ? (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            {detail.nodes.map((node) => {
              const isCompleted = node.status === "completed";
              const isActive = node.status === "in_progress";
              return (
                <div
                  key={node.node_key}
                  className={cn(
                    "flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-caption",
                    isActive
                      ? "border-primary/50 bg-primary/5"
                      : isCompleted
                        ? "border-border bg-muted/40 text-muted-foreground"
                        : "border-border/60 text-muted-foreground",
                  )}
                >
                  {isCompleted ? (
                    <Check className="size-3.5 text-emerald-500" />
                  ) : (
                    <Circle
                      className={cn("size-3.5", isActive ? "text-primary" : "text-muted-foreground/50")}
                    />
                  )}
                  <span className="font-medium">{node.name}</span>
                  {isActive ? (
                    <Button
                      size="xs"
                      variant="secondary"
                      disabled={isBusy}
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
        open={Boolean(pendingAction && missingFields.length > 0)}
        title={t(($) => $.pm_sync.wf_dialog_title)}
        fields={missingFields}
        pending={isBusy}
        onClose={() => {
          setPendingAction(null);
          setMissingFields([]);
        }}
        onSubmit={(values) => {
          if (!pendingAction) return;
          if (pendingAction.kind === "complete_node") {
            runCompleteNode(pendingAction.nodeKey, values);
          } else if (pendingAction.kind === "transition_state") {
            runStateTransition(pendingAction.targetState, values);
          } else {
            runRetrySync(values);
          }
        }}
      />
    </>
  );
}
