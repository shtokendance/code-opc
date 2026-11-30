package pm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// ProviderCapabilities declares what workflow and sync features a PMProvider supports.
type ProviderCapabilities struct {
	SupportsDAG          bool   `json:"supports_dag"`
	SupportsStateMachine bool   `json:"supports_state_machine"`
	SupportsWebhook      bool   `json:"supports_webhook"`
	RequiresDynamicForm  bool   `json:"requires_dynamic_form"`
	AuthMode             string `json:"auth_mode"` // e.g. "plugin_user_key", "oauth_3lo"
}

// FieldOption describes a selectable option on a dynamic transition field.
type FieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// FieldSchema describes a missing or required field returned by a remote provider on transition.
type FieldSchema struct {
	Key      string        `json:"key"`
	Label    string        `json:"label"`
	Type     string        `json:"type"` // text, textarea, select, multi_select, date, user, number, url
	Required bool          `json:"required"`
	Options  []FieldOption `json:"options,omitempty"`
}

// TransitionValidationError is returned when a remote transition fails validation (e.g. missing required fields or permissions).
type TransitionValidationError struct {
	Message       string        `json:"message"`
	MissingFields []FieldSchema `json:"missing_fields,omitempty"`
	Code          string        `json:"code,omitempty"`
}

func (e *TransitionValidationError) Error() string {
	return e.Message
}

// RemoteProject represents a remote project/space from a third-party PM platform.
type RemoteProject struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// RemoteWorkItemType describes a work item type (e.g. story, task, bug) and its default workflow mode.
type RemoteWorkItemType struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	WorkflowMode string `json:"workflow_mode"` // "dag_nodes" | "state_machine"
}

// RemoteStatus represents a remote status/stage value.
type RemoteStatus struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// RemoteSchema summarizes metadata fetched from a remote connection/space.
type RemoteSchema struct {
	Projects      []RemoteProject      `json:"projects"`
	WorkItemTypes []RemoteWorkItemType `json:"work_item_types"`
	Statuses      []RemoteStatus       `json:"statuses"`
}

// CanonicalWorkflowNode is the normalized workflow node representation across platforms.
type CanonicalWorkflowNode struct {
	NodeKey          string     `json:"node_key"`
	Name             string     `json:"name"`
	NodeType         string     `json:"node_type"`
	Status           string     `json:"status"` // "pending" | "in_progress" | "completed"
	DependsOn        []string   `json:"depends_on"`
	AvailableActions []string   `json:"available_actions"`
	OwnerIDs         []string   `json:"owner_ids"`
	EstimateStartAt  *time.Time `json:"estimate_start_at,omitempty"`
	EstimateEndAt    *time.Time `json:"estimate_end_at,omitempty"`
	ActualFinishedAt *time.Time `json:"actual_finished_at,omitempty"`
	SortOrder        int        `json:"sort_order"`
}

// CanonicalWorkItemDelta is the provider-agnostic work item payload used by the sync engine.
type CanonicalWorkItemDelta struct {
	ExternalProjectKey string                  `json:"external_project_key"`
	ExternalIssueType  string                  `json:"external_issue_type"`
	ExternalIssueID    string                  `json:"external_issue_id"`
	ExternalURL        string                  `json:"external_url"`
	Title              string                  `json:"title"`
	Description        string                  `json:"description"`
	RemoteStatus       string                  `json:"remote_status"`
	Priority           string                  `json:"priority"`
	Deleted            bool                    `json:"deleted"`
	RemoteUpdatedAt    time.Time               `json:"remote_updated_at"`
	Nodes              []CanonicalWorkflowNode `json:"nodes"`
	RemoteFields       map[string]any          `json:"remote_fields,omitempty"`
}

// TransitionRequest captures a user-initiated workflow node completion or state transition.
type TransitionRequest struct {
	ExternalProjectKey string         `json:"external_project_key"`
	ExternalIssueType  string         `json:"external_issue_type"`
	ExternalIssueID    string         `json:"external_issue_id"`
	Action             string         `json:"action"` // "complete_node" | "transition_state"
	NodeKey            string         `json:"node_key,omitempty"`
	TargetState        string         `json:"target_state,omitempty"`
	Fields             map[string]any `json:"fields,omitempty"`
	IdempotencyKey     string         `json:"idempotency_key,omitempty"`
}

// TransitionResult returns the refreshed remote state after a transition succeeds.
type TransitionResult struct {
	RemoteStatus    string                  `json:"remote_status"`
	RemoteUpdatedAt time.Time               `json:"remote_updated_at"`
	Nodes           []CanonicalWorkflowNode `json:"nodes,omitempty"`
}

// ConnectionConfig holds decrypted credentials/settings for a PM connection.
type ConnectionConfig struct {
	ID            string            `json:"id"`
	WorkspaceID   string            `json:"workspace_id"`
	Provider      string            `json:"provider"`
	Name          string            `json:"name"`
	BaseURL       string            `json:"base_url,omitempty"`
	PluginID      string            `json:"plugin_id,omitempty"`
	PluginSecret  string            `json:"plugin_secret,omitempty"`
	WebhookSecret string            `json:"webhook_secret,omitempty"`
	Extra         map[string]string `json:"extra,omitempty"`
}

// PMProvider is the pluggable adapter interface implemented by each third-party PM system.
type PMProvider interface {
	ProviderID() string
	Capabilities() ProviderCapabilities
	TestConnection(ctx context.Context, conn ConnectionConfig) error
	PullSchema(ctx context.Context, conn ConnectionConfig, projectKey string) (*RemoteSchema, error)
	PullIncremental(ctx context.Context, conn ConnectionConfig, projectKey string, since *time.Time, cursor string) ([]CanonicalWorkItemDelta, string, error)
	ParseWebhook(ctx context.Context, conn ConnectionConfig, r *http.Request) ([]CanonicalWorkItemDelta, error)
	ResolveUserIdentity(ctx context.Context, conn ConnectionConfig, projectKey, unionID, email, manualUserKey string) (string, map[string]any, error)
	PushTransition(ctx context.Context, conn ConnectionConfig, actorExternalID string, req TransitionRequest) (*TransitionResult, error)
	PushComment(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID, body string) error
}

// ConnectionView is the API-safe projection of pm_connection (secrets masked).
type ConnectionView struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Provider    string    `json:"provider"`
	Name        string    `json:"name"`
	BaseURL     string    `json:"base_url,omitempty"`
	PluginID    string    `json:"plugin_id,omitempty"`
	HasSecret   bool      `json:"has_secret"`
	Status      string    `json:"status"`
	WebhookURL  string    `json:"webhook_url,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ProjectSyncView represents a workspace project <-> external project mapping.
type ProjectSyncView struct {
	ID                  string            `json:"id"`
	ConnectionID        string            `json:"connection_id"`
	WorkspaceID         string            `json:"workspace_id"`
	ProjectID           string            `json:"project_id"`
	ExternalProjectKey  string            `json:"external_project_key"`
	WorkflowModeByType  map[string]string `json:"workflow_mode_by_type"`
	StatusMapping       map[string]string `json:"status_mapping"`
	FieldMapping        map[string]string `json:"field_mapping"`
	SyncCursor          string            `json:"sync_cursor"`
	LastSyncedAt        *time.Time        `json:"last_synced_at,omitempty"`
	SyncEnabled         bool              `json:"sync_enabled"`
	SyncedIssuesCount   int               `json:"synced_issues_count"`
	FailedIssuesCount   int               `json:"failed_issues_count"`
}

// UserBindingView represents a workspace user's bound external PM identity.
type UserBindingView struct {
	ID             string         `json:"id"`
	WorkspaceID    string         `json:"workspace_id"`
	UserID         string         `json:"user_id"`
	Provider       string         `json:"provider"`
	ExternalUserID string         `json:"external_user_id"`
	ExternalMeta   map[string]any `json:"external_meta,omitempty"`
	BindSource     string         `json:"bind_source"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// IssueDetailView returns PM sync metadata and workflow nodes for a single Issue.
type IssueDetailView struct {
	IssueID            string                  `json:"issue_id"`
	Linked             bool                    `json:"linked"`
	Provider           string                  `json:"provider,omitempty"`
	ExternalProjectKey string                  `json:"external_project_key,omitempty"`
	ExternalIssueType  string                  `json:"external_issue_type,omitempty"`
	ExternalIssueID    string                  `json:"external_issue_id,omitempty"`
	ExternalURL        string                  `json:"external_url,omitempty"`
	WorkflowMode       string                  `json:"workflow_mode,omitempty"`
	SyncStatus         string                  `json:"sync_status,omitempty"`
	SyncError          string                  `json:"sync_error,omitempty"`
	RemoteUpdatedAt    *time.Time              `json:"remote_updated_at,omitempty"`
	Nodes              []CanonicalWorkflowNode `json:"nodes"`
	RemoteFields       map[string]any          `json:"remote_fields,omitempty"`
}

// OverviewView summarizes server-level Feishu Project status and available spaces for the UI.
type OverviewView struct {
	ServerConfigured    bool            `json:"server_configured"`
	DefaultConnectionID string          `json:"default_connection_id,omitempty"`
	HasDefaultUserKey   bool            `json:"has_default_user_key"`
	UserBound           bool            `json:"user_bound"`
	UserKey             string          `json:"user_key,omitempty"`
	RemoteProjects      []RemoteProject `json:"remote_projects"`
	SchemaError         string          `json:"schema_error,omitempty"`
}

func marshalJSONString(v any, fallback string) string {
	if v == nil {
		return fallback
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fallback
	}
	return string(b)
}

func errValidation(msg string, fields ...FieldSchema) error {
	return &TransitionValidationError{
		Message:       msg,
		MissingFields: fields,
		Code:          "validation_required",
	}
}

func formatSyncErr(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%v", err)
}
