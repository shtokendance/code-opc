import { z } from "zod";

const stringMap = z.record(z.string(), z.string()).catch({});

export const pmCredentialFieldSchema = z.object({
  key: z.string(),
  label: z.string(),
  type: z.string().catch("text"),
  required: z.boolean().catch(false),
  placeholder: z.string().optional(),
  default: z.string().optional(),
  help: z.string().optional(),
});

export const pmProviderCapabilitiesSchema = z.object({
  supports_dag: z.boolean().catch(false),
  supports_state_machine: z.boolean().catch(false),
  supports_webhook: z.boolean().catch(false),
  requires_dynamic_form: z.boolean().catch(false),
  supports_comments: z.boolean().catch(false),
  supports_bidirectional_status: z.boolean().catch(false),
  supports_create_work_item: z.boolean().catch(false),
  supports_file_import: z.boolean().catch(false),
  auth_mode: z.string().catch(""),
});

export const pmProviderDescriptorSchema = z.object({
  id: z.string(),
  name: z.string(),
  description: z.string().catch(""),
  category: z.string().catch("task_management"),
  status: z.string().catch("available"),
  space_label: z.string().catch("空间"),
  auth_mode: z.string().catch(""),
  supports_user_oauth: z.boolean().catch(false),
  credential_fields: z.array(pmCredentialFieldSchema).catch([]),
  capabilities: pmProviderCapabilitiesSchema,
});

export const pmRemoteProjectSchema = z.object({
  key: z.string(),
  name: z.string().catch(""),
});

export const pmConnectionSchema = z.object({
  id: z.string(),
  provider: z.string(),
  name: z.string(),
  base_url: z.string().optional(),
  plugin_id: z.string().optional(),
  has_secret: z.boolean().catch(false),
  app_id: z.string().optional(),
  has_app_secret: z.boolean().catch(false),
  status: z.string().catch("active"),
  webhook_url: z.string().optional(),
  created_at: z.string(),
  updated_at: z.string(),
});

export const pmOverviewSchema = z.object({
  provider: z.string().catch("feishu_project"),
  oauth_configured: z.boolean().catch(false),
  has_connection: z.boolean().catch(false),
  default_connection_id: z.string().optional(),
  user_bound: z.boolean().catch(false),
  user_key: z.string().optional(),
  remote_projects: z.array(pmRemoteProjectSchema).catch([]),
  schema_error: z.string().optional(),
});

const remoteWorkItemTypeSchema = z.object({
  key: z.string(),
  name: z.string(),
  workflow_mode: z.string().catch("dag_nodes"),
});

const remoteStatusSchema = z.object({
  key: z.string(),
  name: z.string(),
  color: z.string().optional(),
});

const roleDefinitionSchema = z.object({
  id: z.string(),
  name: z.string(),
  is_owner: z.boolean().catch(false),
  is_required: z.boolean().catch(false),
  is_member_multi: z.boolean().catch(true),
});

export const pmSpaceSchemaSchema = z.object({
  work_item_types: z.array(remoteWorkItemTypeSchema).catch([]),
  statuses_by_type: z.record(z.string(), z.array(remoteStatusSchema)).catch({}),
  stages_by_type: z.record(z.string(), z.array(remoteStatusSchema)).catch({}),
  transitions_by_type: z.record(z.string(), stringMap).catch({}),
  sprints: z
    .array(z.object({ id: z.string(), name: z.string() }))
    .catch([]),
  roles_by_type: z.record(z.string(), z.array(roleDefinitionSchema)).catch({}),
});

const externalUserShape = {
  external_user_id: z.string(),
  name: z.string().catch(""),
  email: z.string().catch(""),
  avatar_url: z.string().optional(),
  status: z.string().optional(),
};

export const pmWorkspaceStatusSchema = z.object({
  key: z.string(),
  name: z.string(),
  category: z.string().catch("unstarted"),
  color: z.string().catch(""),
  is_system: z.boolean().catch(false),
});

export const pmWorkspaceBindingSchema = z.object({
  bound: z.boolean().catch(false),
  provider: z.string().catch(""),
  sync_direction: z.string().catch("inbound_only"),
  bidirectional: z.boolean().catch(false),
});

export const pmSprintSchema = z.object({
  id: z.string(),
  name: z.string(),
  status: z.string().catch("planned"),
  start_at: z.string().optional(),
  end_at: z.string().optional(),
  issue_count: z.number().catch(0),
});

export const pmLocalUserSchema = z.object({
  id: z.string(),
  name: z.string().catch(""),
  email: z.string().optional(),
});

export const pmSpaceMembersResponseSchema = z.object({
  members: z
    .array(
      z.object({
        ...externalUserShape,
        local_user_id: z.string().optional(),
        local_user_name: z.string().optional(),
        match_source: z.string().catch("unmatched"),
      }),
    )
    .catch([]),
  roles_by_type: z.record(z.string(), z.array(roleDefinitionSchema)).catch({}),
  local_users: z.array(pmLocalUserSchema).catch([]),
});

export const pmPreviewCountSchema = z.object({
  total: z.number().catch(0),
  by_type: z.record(z.string(), z.number()).catch({}),
});

const typeStatusMappingSchema = z.object({
  inbound: stringMap,
  outbound: stringMap,
});

const ownerRoleRuleSchema = z.object({
  mode: z.string().catch("is_owner"),
  role_id: z.string().optional(),
});

export const pmTargetWorkspaceSchema = z.object({
  id: z.string(),
  name: z.string(),
  slug: z.string(),
  role: z.string().catch("member"),
  has_pm_sync: z.boolean().catch(false),
});

export const pmProjectSyncSchema = z.object({
  id: z.string(),
  connection_id: z.string(),
  connection_name: z.string().optional(),
  provider: z.string().catch("feishu_project"),
  target_workspace_id: z.string(),
  target_workspace_name: z.string().catch(""),
  target_workspace_slug: z.string().catch(""),
  external_project_key: z.string(),
  external_project_name: z.string().catch(""),
  sync_direction: z.string().catch("inbound_only"),
  work_item_types: z.array(z.string()).catch([]),
  workflow_mode_by_type: stringMap,
  status_mapping: z.record(z.string(), typeStatusMappingSchema).catch({}),
  owner_role_mapping: z.record(z.string(), ownerRoleRuleSchema).catch({}),
  member_mapping: z
    .object({
      overrides: stringMap,
      unmatched_policy: z.string().catch("unassigned"),
    })
    .catch({ overrides: {}, unmatched_policy: "unassigned" }),
  scope_filter: z
    .object({
      updated_after: z.string().optional(),
      only_open: z.boolean().catch(false),
      sprint_ids: z.array(z.string()).optional(),
    })
    .catch({ only_open: false }),
  sync_options: z
    .object({
      sync_comments: z.boolean().catch(true),
      workflow_fetch_mode: z.string().catch("lazy"),
      conflict_policy: z.string().catch("feishu_wins"),
      allow_dag_transition: z.boolean().catch(true),
      sync_agent_runs: z.boolean().catch(true),
      sync_create_remote: z.boolean().catch(true),
      sync_delete_remote: z.boolean().catch(true),
      sync_members: z.boolean().catch(true),
    })
    .catch({
      sync_comments: true,
      workflow_fetch_mode: "lazy",
      conflict_policy: "feishu_wins",
      allow_dag_transition: true,
      sync_agent_runs: true,
      sync_create_remote: true,
      sync_delete_remote: true,
      sync_members: true,
    }),
  field_mapping: stringMap,
  sync_actor_user_id: z.string().optional(),
  sync_actor_name: z.string().optional(),
  sync_cursor: z.string().catch("1"),
  last_synced_at: z.string().optional(),
  last_sync_error: z.string().catch(""),
  sync_enabled: z.boolean().catch(true),
  synced_issues_count: z.number().catch(0),
  failed_issues_count: z.number().catch(0),
});

export const pmImportJobSchema = z.object({
  id: z.string(),
  workspace_id: z.string(),
  connection_id: z.string().optional(),
  project_sync_id: z.string().optional(),
  project_id: z.string(),
  source_type: z.string(),
  status: z.string().catch("pending"),
  total_count: z.number().catch(0),
  processed_count: z.number().catch(0),
  created_count: z.number().catch(0),
  updated_count: z.number().catch(0),
  failed_count: z.number().catch(0),
  error_summary: z.string().catch(""),
  error_samples: z.array(z.string()).catch([]),
  filter_config: z.record(z.string(), z.unknown()).catch({}),
  started_at: z.string().optional(),
  finished_at: z.string().optional(),
  created_at: z.string(),
  updated_at: z.string(),
});

export const pmUserBindingResponseSchema = z.object({
  bound: z.boolean().catch(false),
  binding: z
    .object({
      id: z.string(),
      user_id: z.string(),
      provider: z.string(),
      external_user_id: z.string(),
      external_meta: z.record(z.string(), z.unknown()).optional(),
      bind_source: z.string().catch("manual"),
      updated_at: z.string(),
    })
    .optional(),
});

const pmWorkflowNodeSchema = z.object({
  node_key: z.string(),
  name: z.string(),
  node_type: z.string().catch("node"),
  status: z.string().catch("pending"),
  depends_on: z.array(z.string()).catch([]),
  available_actions: z.array(z.string()).catch([]),
  owner_ids: z.array(z.string()).catch([]),
  estimate_start_at: z.string().optional(),
  estimate_end_at: z.string().optional(),
  actual_finished_at: z.string().optional(),
  sort_order: z.number().catch(0),
});

export const pmRemoteTransitionSchema = z.object({
  transition_id: z.number(),
  source_state_key: z.string().catch(""),
  target_state_key: z.string().catch(""),
  target_state_name: z.string().optional(),
});

export const pmSyncLogSchema = z.object({
  id: z.string(),
  direction: z.string().catch("outbound"),
  event_type: z.string().catch(""),
  entity_type: z.string().catch(""),
  entity_id: z.string().catch(""),
  external_id: z.string().catch(""),
  actor_name: z.string().optional(),
  status: z.string().catch("success"),
  message: z.string().catch(""),
  duration_ms: z.number().catch(0),
  created_at: z.string(),
});

export const pmIssueDetailSchema = z.object({
  issue_id: z.string(),
  linked: z.boolean().catch(false),
  provider: z.string().optional(),
  sync_direction: z.string().optional(),
  external_project_key: z.string().optional(),
  external_issue_type: z.string().optional(),
  external_issue_id: z.string().optional(),
  external_node_id: z.string().optional(),
  external_url: z.string().optional(),
  workflow_mode: z.string().optional(),
  sync_status: z.string().optional(),
  sync_error: z.string().optional(),
  remote_updated_at: z.string().optional(),
  current_state_key: z.string().optional(),
  current_state_name: z.string().optional(),
  nodes: z.array(pmWorkflowNodeSchema).catch([]),
  available_transitions: z.array(pmRemoteTransitionSchema).catch([]),
  remote_fields: z.record(z.string(), z.unknown()).optional(),
});
