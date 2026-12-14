// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import {
  pmIssueDetailSchema,
  pmOverviewSchema,
  pmProjectSyncSchema,
  pmProviderDescriptorSchema,
  pmSpaceMembersResponseSchema,
  pmSyncLogSchema,
  pmWorkspaceBindingSchema,
} from "./schemas";
import type { PMProjectSync } from "./types";

describe("pm-sync schemas", () => {
  it("parses a valid provider descriptor", () => {
    const parsed = pmProviderDescriptorSchema.parse({
      id: "feishu_project",
      name: "飞书项目",
      description: "sync",
      category: "task_management",
      status: "available",
      space_label: "飞书项目空间",
      auth_mode: "plugin_user_key",
      supports_user_oauth: true,
      credential_fields: [
        { key: "plugin_id", label: "Plugin ID", type: "text", required: true },
      ],
      capabilities: {
        supports_dag: true,
        supports_state_machine: true,
        supports_webhook: true,
        requires_dynamic_form: true,
        supports_comments: true,
        supports_bidirectional_status: true,
        supports_create_work_item: false,
        supports_file_import: false,
        auth_mode: "plugin_user_key",
      },
    });
    expect(parsed.credential_fields).toHaveLength(1);
    expect(parsed.capabilities.supports_dag).toBe(true);
  });

  it("falls back to safe overview defaults when server omits optional fields", () => {
    const parsed = pmOverviewSchema.parse({
      provider: "feishu_project",
      oauth_configured: true,
      has_connection: false,
      user_bound: false,
    });
    expect(parsed.remote_projects).toEqual([]);
  });

  it("uses fallback instead of throwing on malformed project-sync payloads", () => {
    const fallback: PMProjectSync = {
      id: "s1",
      connection_id: "c1",
      provider: "feishu_project",
      target_workspace_id: "w1",
      target_workspace_name: "W1",
      target_workspace_slug: "w1",
      external_project_key: "k1",
      external_project_name: "",
      sync_direction: "inbound_only",
      work_item_types: [],
      workflow_mode_by_type: {},
      status_mapping: {},
      owner_role_mapping: {},
      member_mapping: { overrides: {}, unmatched_policy: "unassigned" },
      scope_filter: { only_open: false },
      sync_options: {
        sync_comments: true,
        workflow_fetch_mode: "lazy",
        conflict_policy: "feishu_wins",
        allow_dag_transition: true,
      },
      field_mapping: {},
      sync_cursor: "1",
      last_sync_error: "",
      sync_enabled: true,
      synced_issues_count: 0,
      failed_issues_count: 0,
    };
    const result = parseWithFallback({ id: 123 }, pmProjectSyncSchema, fallback, {
      endpoint: "/api/pm/project-syncs",
    });
    expect(result).toBe(fallback);
  });

  it("keeps backward-compatible defaults for workspace binding, issue detail, sync options, and logs", () => {
    const legacyBinding = pmWorkspaceBindingSchema.parse({ bound: true, provider: "feishu_project" });
    expect(legacyBinding).toEqual({
      bound: true,
      provider: "feishu_project",
      sync_direction: "inbound_only",
      bidirectional: false,
    });

    const detail = pmIssueDetailSchema.parse({ issue_id: "i1", linked: true });
    expect(detail.nodes).toEqual([]);
    expect(detail.available_transitions).toEqual([]);

    const log = pmSyncLogSchema.parse({
      id: "l1",
      event_type: "comment:created",
      entity_type: "comment",
      status: "success",
      created_at: "2026-12-13T00:00:00Z",
    });
    expect(log.direction).toBe("outbound");
    expect(log.duration_ms).toBe(0);

    const defaultSync = pmProjectSyncSchema.parse({
      id: "s1",
      connection_id: "c1",
      target_workspace_id: "w1",
      external_project_key: "k1",
    });
    expect(defaultSync.sync_options.sync_members).toBe(true);

    const disabledMemberSync = pmProjectSyncSchema.parse({
      id: "s2",
      connection_id: "c1",
      target_workspace_id: "w1",
      external_project_key: "k1",
      sync_options: { sync_members: false },
    });
    expect(disabledMemberSync.sync_options.sync_members).toBe(false);

    const emptyMembersResp = pmSpaceMembersResponseSchema.parse({});
    expect(emptyMembersResp.local_users).toEqual([]);

    const membersResp = pmSpaceMembersResponseSchema.parse({
      members: [],
      local_users: [{ id: "u1", name: "Alice", email: "alice@benlai.com" }],
    });
    expect(membersResp.local_users).toEqual([
      { id: "u1", name: "Alice", email: "alice@benlai.com" },
    ]);
  });
});
