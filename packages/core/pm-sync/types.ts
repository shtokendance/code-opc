export interface PMFieldOption {
  value: string;
  label: string;
}

export interface PMFieldSchema {
  key: string;
  label: string;
  type: string;
  required: boolean;
  options?: PMFieldOption[];
}

export interface PMTransitionValidationErrorPayload {
  message: string;
  missing_fields?: PMFieldSchema[];
  code?: string;
}

export interface PMCredentialField {
  key: string;
  label: string;
  type: string;
  required: boolean;
  placeholder?: string;
  default?: string;
  help?: string;
}

export interface PMProviderCapabilities {
  supports_dag: boolean;
  supports_state_machine: boolean;
  supports_webhook: boolean;
  requires_dynamic_form: boolean;
  supports_comments: boolean;
  supports_bidirectional_status: boolean;
  supports_create_work_item: boolean;
  supports_file_import: boolean;
  auth_mode: string;
}

export interface PMProviderDescriptor {
  id: string;
  name: string;
  description: string;
  category: string;
  status: string;
  space_label: string;
  auth_mode: string;
  supports_user_oauth: boolean;
  credential_fields: PMCredentialField[];
  capabilities: PMProviderCapabilities;
}

export interface PMRemoteProject {
  key: string;
  name: string;
}

export interface PMConnection {
  id: string;
  provider: string;
  name: string;
  base_url?: string;
  plugin_id?: string;
  has_secret: boolean;
  app_id?: string;
  has_app_secret: boolean;
  status: string;
  webhook_url?: string;
  created_at: string;
  updated_at: string;
}

export interface PMConnectionPayload {
  provider: string;
  name: string;
  base_url?: string;
  plugin_id: string;
  plugin_secret?: string;
  app_id?: string;
  app_secret?: string;
  webhook_secret?: string;
}

export interface PMOverview {
  provider: string;
  oauth_configured: boolean;
  has_connection: boolean;
  default_connection_id?: string;
  user_bound: boolean;
  user_key?: string;
  remote_projects: PMRemoteProject[];
  schema_error?: string;
}

export interface PMWorkItemType {
  key: string;
  name: string;
  workflow_mode: string;
}

export interface PMRemoteStatus {
  key: string;
  name: string;
  color?: string;
}

export interface PMRoleDefinition {
  id: string;
  name: string;
  is_owner: boolean;
  is_required: boolean;
  is_member_multi: boolean;
}

export interface PMSpaceSchema {
  work_item_types: PMWorkItemType[];
  statuses_by_type: Record<string, PMRemoteStatus[]>;
  stages_by_type: Record<string, PMRemoteStatus[]>;
  transitions_by_type: Record<string, Record<string, string>>;
  sprints: Array<{ id: string; name: string }>;
  roles_by_type: Record<string, PMRoleDefinition[]>;
}

export interface PMSpaceMember {
  external_user_id: string;
  name: string;
  email: string;
  avatar_url?: string;
  status?: string;
  local_user_id?: string;
  local_user_name?: string;
  match_source: string;
}

export interface PMWorkspaceStatus {
  key: string;
  name: string;
  category: string;
  color: string;
  is_system: boolean;
}

export interface PMSprint {
  id: string;
  name: string;
  status: string;
  start_at?: string;
  end_at?: string;
  issue_count: number;
}

export interface PMLocalUser {
  id: string;
  name: string;
  email?: string;
}

export interface PMSpaceMembersResponse {
  members: PMSpaceMember[];
  roles_by_type: Record<string, PMRoleDefinition[]>;
  local_users?: PMLocalUser[];
}

export interface PMPreviewCount {
  total: number;
  by_type: Record<string, number>;
}

export interface PMWorkItemFilter {
  work_item_types: string[];
  updated_after?: string;
  only_open?: boolean;
  sprint_ids?: string[];
}

export interface PMTypeStatusMapping {
  inbound: Record<string, string>;
  outbound: Record<string, string>;
}

export interface PMOwnerRoleRule {
  mode: string;
  role_id?: string;
}

export interface PMMemberMapping {
  overrides: Record<string, string>;
  unmatched_policy: string;
}

export interface PMScopeFilter {
  updated_after?: string;
  only_open?: boolean;
  sprint_ids?: string[];
}

export interface PMSyncOptions {
  sync_comments: boolean;
  workflow_fetch_mode: string;
  conflict_policy: string;
  allow_dag_transition: boolean;
  sync_agent_runs?: boolean;
  sync_create_remote?: boolean;
  sync_delete_remote?: boolean;
  sync_members?: boolean;
}

export interface PMWorkspaceBinding {
  bound: boolean;
  provider: string;
  sync_direction: string;
  bidirectional: boolean;
}

export interface PMRemoteTransition {
  transition_id: number;
  source_state_key: string;
  target_state_key: string;
  target_state_name?: string;
}

export interface PMSyncLog {
  id: string;
  direction: string;
  event_type: string;
  entity_type: string;
  entity_id: string;
  external_id: string;
  actor_name?: string;
  status: string;
  message: string;
  duration_ms: number;
  created_at: string;
}

export interface PMTargetWorkspace {
  id: string;
  name: string;
  slug: string;
  role: string;
  has_pm_sync: boolean;
}

export interface PMProjectSync {
  id: string;
  connection_id: string;
  connection_name?: string;
  provider: string;
  target_workspace_id: string;
  target_workspace_name: string;
  target_workspace_slug: string;
  external_project_key: string;
  external_project_name: string;
  sync_direction: string;
  work_item_types: string[];
  workflow_mode_by_type: Record<string, string>;
  status_mapping: Record<string, PMTypeStatusMapping>;
  owner_role_mapping: Record<string, PMOwnerRoleRule>;
  member_mapping: PMMemberMapping;
  scope_filter: PMScopeFilter;
  sync_options: PMSyncOptions;
  field_mapping: Record<string, string>;
  sync_actor_user_id?: string;
  sync_actor_name?: string;
  sync_cursor: string;
  last_synced_at?: string;
  last_sync_error: string;
  sync_enabled: boolean;
  synced_issues_count: number;
  failed_issues_count: number;
}

export interface PMProjectSyncPayload {
  connection_id?: string;
  provider: string;
  target_workspace_id?: string;
  new_workspace_name?: string;
  external_project_key: string;
  external_project_name?: string;
  sync_direction: string;
  work_item_types: string[];
  workflow_mode_by_type?: Record<string, string>;
  status_mapping?: Record<string, PMTypeStatusMapping>;
  owner_role_mapping?: Record<string, PMOwnerRoleRule>;
  member_mapping?: PMMemberMapping;
  scope_filter?: PMScopeFilter;
  sync_options?: PMSyncOptions;
  sync_actor_user_id?: string;
  import_history?: boolean;
  also_create_sync?: boolean;
}

export interface PMImportJob {
  id: string;
  workspace_id: string;
  connection_id?: string;
  project_sync_id?: string;
  project_id: string;
  source_type: string;
  status: string;
  total_count: number;
  processed_count: number;
  created_count: number;
  updated_count: number;
  failed_count: number;
  error_summary: string;
  error_samples: string[];
  filter_config: Record<string, unknown>;
  started_at?: string;
  finished_at?: string;
  created_at: string;
  updated_at: string;
}

export interface PMUserBinding {
  id: string;
  user_id: string;
  provider: string;
  external_user_id: string;
  external_meta?: Record<string, unknown>;
  bind_source: string;
  updated_at: string;
}

export interface PMUserBindingResponse {
  bound: boolean;
  binding?: PMUserBinding;
}

export interface PMWorkflowNode {
  node_key: string;
  name: string;
  node_type: string;
  status: "pending" | "in_progress" | "completed" | string;
  depends_on: string[];
  available_actions: string[];
  owner_ids: string[];
  estimate_start_at?: string;
  estimate_end_at?: string;
  actual_finished_at?: string;
  sort_order: number;
}

export interface PMIssueDetail {
  issue_id: string;
  linked: boolean;
  provider?: string;
  sync_direction?: string;
  external_project_key?: string;
  external_issue_type?: string;
  external_issue_id?: string;
  external_node_id?: string;
  external_url?: string;
  workflow_mode?: "dag_nodes" | "state_machine" | string;
  sync_status?: string;
  sync_error?: string;
  remote_updated_at?: string;
  current_state_key?: string;
  current_state_name?: string;
  nodes: PMWorkflowNode[];
  available_transitions?: PMRemoteTransition[];
  remote_fields?: Record<string, unknown>;
}
