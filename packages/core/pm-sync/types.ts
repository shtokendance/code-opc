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

export interface PMConnection {
  id: string;
  workspace_id: string;
  provider: string;
  name: string;
  base_url?: string;
  plugin_id?: string;
  has_secret: boolean;
  status: string;
  webhook_url?: string;
  created_at: string;
  updated_at: string;
}

export interface PMRemoteSchema {
  projects: Array<{ key: string; name: string }>;
  work_item_types: Array<{ key: string; name: string; workflow_mode: string }>;
  statuses: Array<{ key: string; name: string }>;
}

export interface PMProjectSync {
  id: string;
  connection_id: string;
  workspace_id: string;
  project_id: string;
  external_project_key: string;
  workflow_mode_by_type: Record<string, string>;
  status_mapping: Record<string, string>;
  field_mapping: Record<string, string>;
  sync_cursor: string;
  last_synced_at?: string;
  sync_enabled: boolean;
  synced_issues_count: number;
  failed_issues_count: number;
}

export interface PMUserBinding {
  id: string;
  workspace_id: string;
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

export interface PMOverview {
  server_configured: boolean;
  default_connection_id?: string;
  has_default_user_key: boolean;
  user_bound: boolean;
  user_key?: string;
  remote_projects: Array<{ key: string; name: string }>;
  schema_error?: string;
}

export interface PMIssueDetail {
  issue_id: string;
  linked: boolean;
  provider?: string;
  external_project_key?: string;
  external_issue_type?: string;
  external_issue_id?: string;
  external_url?: string;
  workflow_mode?: "dag_nodes" | "state_machine" | string;
  sync_status?: string;
  sync_error?: string;
  remote_updated_at?: string;
  nodes: PMWorkflowNode[];
  remote_fields?: Record<string, unknown>;
}
