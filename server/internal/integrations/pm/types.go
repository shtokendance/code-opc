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
	SupportsDAG                 bool   `json:"supports_dag"`
	SupportsStateMachine        bool   `json:"supports_state_machine"`
	SupportsWebhook             bool   `json:"supports_webhook"`
	RequiresDynamicForm         bool   `json:"requires_dynamic_form"`
	SupportsComments            bool   `json:"supports_comments"`
	SupportsBidirectionalStatus bool   `json:"supports_bidirectional_status"`
	SupportsCreateWorkItem      bool   `json:"supports_create_work_item"`
	SupportsFileImport          bool   `json:"supports_file_import"`
	AuthMode                    string `json:"auth_mode"` // e.g. "plugin_user_key", "oauth_3lo"
}

// CredentialFieldSchema describes one input in the provider's instance-binding dialog.
type CredentialFieldSchema struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Type        string `json:"type"` // text | password | url
	Required    bool   `json:"required"`
	Placeholder string `json:"placeholder,omitempty"`
	Default     string `json:"default,omitempty"`
	Help        string `json:"help,omitempty"`
}

// ProviderDescriptor exposes provider metadata so the catalog, detail page, and wizard stay provider-agnostic.
type ProviderDescriptor struct {
	ID                string                  `json:"id"`
	Name              string                  `json:"name"`
	Description       string                  `json:"description"`
	Category          string                  `json:"category"`
	Status            string                  `json:"status"` // available | coming_soon
	SpaceLabel        string                  `json:"space_label"`
	AuthMode          string                  `json:"auth_mode"`
	SupportsUserOAuth bool                    `json:"supports_user_oauth"`
	CredentialFields  []CredentialFieldSchema `json:"credential_fields"`
	Capabilities      ProviderCapabilities    `json:"capabilities"`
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
	Key   string `json:"key"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// RemoteSchema summarizes metadata fetched from a remote connection/space.
type RemoteSchema struct {
	Projects      []RemoteProject      `json:"projects"`
	WorkItemTypes []RemoteWorkItemType `json:"work_item_types"`
	Statuses      []RemoteStatus       `json:"statuses"`
}

// RemoteSprint is an iteration/sprint option inside a remote space.
type RemoteSprint struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RoleDefinition describes a workflow role on a work item type (e.g. Feishu flow_roles).
type RoleDefinition struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	IsOwner       bool   `json:"is_owner"`
	IsRequired    bool   `json:"is_required"`
	IsMemberMulti bool   `json:"is_member_multi"`
}

// SpaceSchema holds the metadata needed by the sync wizard for one remote space.
type SpaceSchema struct {
	WorkItemTypes     []RemoteWorkItemType         `json:"work_item_types"`
	StatusesByType    map[string][]RemoteStatus    `json:"statuses_by_type"`
	StagesByType      map[string][]RemoteStatus    `json:"stages_by_type"`
	TransitionsByType map[string]map[string]string `json:"transitions_by_type"` // state_key -> transition_id (sampled)
	Sprints           []RemoteSprint               `json:"sprints"`
	RolesByType       map[string][]RoleDefinition  `json:"roles_by_type"`
}

// ExternalUser is a normalized remote user identity.
type ExternalUser struct {
	ExternalUserID string `json:"external_user_id"`
	Name           string `json:"name"`
	Email          string `json:"email"`
	AvatarURL      string `json:"avatar_url,omitempty"`
	Status         string `json:"status,omitempty"`
}

// WorkItemFilter narrows which remote work items are counted or pulled.
type WorkItemFilter struct {
	WorkItemTypes []string   `json:"work_item_types"`
	UpdatedAfter  *time.Time `json:"updated_after,omitempty"`
	OnlyOpen      bool       `json:"only_open"`
	SprintIDs     []string   `json:"sprint_ids,omitempty"`
}

// WorkItemPage is one page of pulled remote work items.
type WorkItemPage struct {
	Items      []CanonicalWorkItemDelta `json:"items"`
	NextCursor string                   `json:"next_cursor"`
	Total      int64                    `json:"total"`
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
	ExternalProjectKey    string                  `json:"external_project_key"`
	ExternalIssueType     string                  `json:"external_issue_type"`
	ExternalIssueID       string                  `json:"external_issue_id"`
	ExternalURL           string                  `json:"external_url"`
	Title                 string                  `json:"title"`
	Description           string                  `json:"description"`
	RemoteStatus          string                  `json:"remote_status"`
	Priority              string                  `json:"priority"`
	Deleted               bool                    `json:"deleted"`
	RemoteUpdatedAt       time.Time               `json:"remote_updated_at"`
	ParentExternalIssueID string                  `json:"parent_external_issue_id,omitempty"`
	ExternalNodeID        string                  `json:"external_node_id,omitempty"`
	ExternalParentType    string                  `json:"external_parent_type,omitempty"`
	SprintExternalID      string                  `json:"sprint_external_id,omitempty"`
	Nodes                 []CanonicalWorkflowNode `json:"nodes"`
	RemoteFields          map[string]any          `json:"remote_fields,omitempty"`
}

// SprintDelta is a normalized external sprint/iteration.
type SprintDelta struct {
	ExternalSprintID string     `json:"external_sprint_id"`
	Name             string     `json:"name"`
	Status           string     `json:"status"` // planned | active | completed
	StartAt          *time.Time `json:"start_at,omitempty"`
	EndAt            *time.Time `json:"end_at,omitempty"`
}

// CreateSprintInput is the payload for creating a sprint locally and in the remote PM system.
type CreateSprintInput struct {
	Name    string `json:"name"`
	StartAt string `json:"start_at"` // YYYY-MM-DD
	EndAt   string `json:"end_at"`   // YYYY-MM-DD
}

// WorkspaceStatusView describes an issue status in the target CodeOPC workspace.
type WorkspaceStatusView struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Color    string `json:"color"`
	IsSystem bool   `json:"is_system"`
}

// SprintView describes a synced sprint in a workspace sidebar.
type SprintView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	StartAt    *time.Time `json:"start_at,omitempty"`
	EndAt      *time.Time `json:"end_at,omitempty"`
	IssueCount int        `json:"issue_count"`
}

// CreateWorkItemInput captures the normalized fields needed to create a remote work item.
type CreateWorkItemInput struct {
	WorkItemTypeKey       string         `json:"work_item_type_key"`
	TemplateID            int64          `json:"template_id,omitempty"`
	Name                  string         `json:"name"`
	Description           string         `json:"description,omitempty"`
	Priority              string         `json:"priority,omitempty"`
	OwnerUserKeys         []string       `json:"owner_user_keys,omitempty"`
	OwnerRoleID           string         `json:"owner_role_id,omitempty"`
	StartMs               int64          `json:"start_ms,omitempty"`
	EndMs                 int64          `json:"end_ms,omitempty"`
	SprintExternalID      string         `json:"sprint_external_id,omitempty"`
	ParentStoryExternalID string         `json:"parent_story_external_id,omitempty"`
	ExtraFields           map[string]any `json:"extra_fields,omitempty"`
}

// CreateWorkItemResult holds the created remote work item ID and canonical URL.
type CreateWorkItemResult struct {
	ExternalID  string `json:"external_id"`
	ExternalURL string `json:"external_url"`
}

// UpdateWorkItemInput describes partial updates pushed to a remote work item.
type UpdateWorkItemInput struct {
	Name                  *string        `json:"name,omitempty"`
	Description           *string        `json:"description,omitempty"`
	Priority              *string        `json:"priority,omitempty"`
	OwnerUserKeys         []string       `json:"owner_user_keys,omitempty"`
	UpdateOwners          bool           `json:"update_owners,omitempty"`
	OwnerRoleID           string         `json:"owner_role_id,omitempty"`
	StartMs               *int64         `json:"start_ms,omitempty"`
	EndMs                 *int64         `json:"end_ms,omitempty"`
	UpdateSchedule        bool           `json:"update_schedule,omitempty"`
	SprintExternalID      *string        `json:"sprint_external_id,omitempty"`
	ParentStoryExternalID *string        `json:"parent_story_external_id,omitempty"`
	ExtraFields           map[string]any `json:"extra_fields,omitempty"`
}

// SubTaskUpdateInput describes partial updates pushed to a workflow-node subtask.
type SubTaskUpdateInput struct {
	Name            *string  `json:"name,omitempty"`
	Note            *string  `json:"note,omitempty"`
	AssigneeKeys    []string `json:"assignee_keys,omitempty"`
	UpdateAssignees bool     `json:"update_assignees,omitempty"`
	StartMs         int64    `json:"start_ms,omitempty"`
	EndMs           int64    `json:"end_ms,omitempty"`
	UpdateSchedule  bool     `json:"update_schedule,omitempty"`
}

// RemoteTransition describes an available state transition edge on a stateflow work item.
type RemoteTransition struct {
	TransitionID    int64  `json:"transition_id"`
	SourceStateKey  string `json:"source_state_key"`
	TargetStateKey  string `json:"target_state_key"`
	TargetStateName string `json:"target_state_name,omitempty"`
}

// WorkflowSnapshot captures the live DAG nodes or stateflow transitions for a work item.
type WorkflowSnapshot struct {
	FlowMode             string                  `json:"flow_mode"`
	CurrentStateKey      string                  `json:"current_state_key,omitempty"`
	CurrentStateName     string                  `json:"current_state_name,omitempty"`
	Nodes                []CanonicalWorkflowNode `json:"nodes"`
	AvailableTransitions []RemoteTransition      `json:"available_transitions"`
	AllConnections       []RemoteTransition      `json:"all_connections,omitempty"`
}

// SyncLogView describes one entry in pm_sync_log.
type SyncLogView struct {
	ID         string    `json:"id"`
	Direction  string    `json:"direction"`
	EventType  string    `json:"event_type"`
	EntityType string    `json:"entity_type"`
	EntityID   string    `json:"entity_id"`
	ExternalID string    `json:"external_id"`
	ActorName  string    `json:"actor_name,omitempty"`
	Status     string    `json:"status"`
	Message    string    `json:"message"`
	DurationMs int       `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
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
	AppID         string            `json:"app_id,omitempty"`
	AppSecret     string            `json:"app_secret,omitempty"`
	WebhookSecret string            `json:"webhook_secret,omitempty"`
	Extra         map[string]string `json:"extra,omitempty"`
}

// RoleOwner is a normalized workflow-role assignment on a work item.
type RoleOwner struct {
	Role   string   `json:"role"`
	Owners []string `json:"owners"`
}

// OwnerRoleRule selects which remote role/field supplies the CodeOPC assignee for a work item type.
type OwnerRoleRule struct {
	Mode   string `json:"mode"` // is_owner | role | created_by | current_node
	RoleID string `json:"role_id,omitempty"`
}

// TypeStatusMapping holds inbound and outbound status maps for one work item type.
type TypeStatusMapping struct {
	Inbound  map[string]string `json:"inbound"`
	Outbound map[string]string `json:"outbound"`
}

// MemberMappingConfig holds per-link manual overrides and fallback policy.
type MemberMappingConfig struct {
	Overrides       map[string]string `json:"overrides"`        // external_user_id -> local user UUID
	UnmatchedPolicy string            `json:"unmatched_policy"` // unassigned | default_actor
	EmailResolved   map[string]string `json:"-"`                // ephemeral email-matched external_user_id -> local user UUID
}

// ScopeFilterConfig persists the history-import / sync filter selected in the wizard.
type ScopeFilterConfig struct {
	UpdatedAfter string   `json:"updated_after,omitempty"`
	OnlyOpen     bool     `json:"only_open"`
	SprintIDs    []string `json:"sprint_ids,omitempty"`
}

// SyncOptionsConfig persists per-link sync toggles.
type SyncOptionsConfig struct {
	SyncComments        bool                      `json:"sync_comments"`
	WorkflowFetchMode   string                    `json:"workflow_fetch_mode"` // lazy | batch
	ConflictPolicy      string                    `json:"conflict_policy"`     // feishu_wins | latest_wins
	AllowDAGTransition  bool                      `json:"allow_dag_transition"`
	SyncAgentRuns       *bool                     `json:"sync_agent_runs,omitempty"`
	SyncCreateRemote    *bool                     `json:"sync_create_remote,omitempty"`
	SyncDeleteRemote    *bool                     `json:"sync_delete_remote,omitempty"`
	SyncMembers         *bool                     `json:"sync_members,omitempty"`
	DefaultCreateFields map[string]map[string]any `json:"default_create_fields,omitempty"`
}

func (c SyncOptionsConfig) ShouldSyncComments() bool {
	return c.SyncComments
}

func (c SyncOptionsConfig) ShouldSyncAgentRuns() bool {
	return c.SyncAgentRuns == nil || *c.SyncAgentRuns
}

func (c SyncOptionsConfig) ShouldSyncCreateRemote() bool {
	return c.SyncCreateRemote == nil || *c.SyncCreateRemote
}

func (c SyncOptionsConfig) ShouldSyncDeleteRemote() bool {
	return c.SyncDeleteRemote == nil || *c.SyncDeleteRemote
}

func (c SyncOptionsConfig) ShouldSyncMembers() bool {
	return c.SyncMembers == nil || *c.SyncMembers
}

// SpaceMemberDirectory returns the external space's member list and whether it is authoritative for removals.
type SpaceMemberDirectory struct {
	Members       []ExternalUser
	Authoritative bool
}

// PMProvider is the pluggable adapter interface implemented by each third-party PM system.
type PMProvider interface {
	ProviderID() string
	Descriptor() ProviderDescriptor
	Capabilities() ProviderCapabilities
	TestConnection(ctx context.Context, conn ConnectionConfig) error
	ResolveUserIdentity(ctx context.Context, conn ConnectionConfig, projectKey, unionID, email, manualUserKey string) (string, map[string]any, error)
	ListSpaces(ctx context.Context, conn ConnectionConfig, actorExternalID string) ([]RemoteProject, error)
	GetSpaceSchema(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string, workItemTypes []string) (*SpaceSchema, error)
	ListSpaceMembers(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string) ([]ExternalUser, error)
	ListSpaceMemberDirectory(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string) (*SpaceMemberDirectory, error)
	BatchGetUsers(ctx context.Context, conn ConnectionConfig, actorExternalID string, userKeys, emails []string) ([]ExternalUser, error)
	CountWorkItems(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string, filter WorkItemFilter) (int64, map[string]int64, error)
	PullWorkItems(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string, filter WorkItemFilter, cursor string) (*WorkItemPage, error)
	PullWorkItemsByIDs(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, workItemTypeKey string, workItemIDs []string) ([]CanonicalWorkItemDelta, error)
	PullSprints(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string) ([]SprintDelta, error)
	CreateSprint(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string, in CreateSprintInput) (*SprintDelta, error)
	CreateWorkItem(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string, in CreateWorkItemInput) (*CreateWorkItemResult, error)
	UpdateWorkItem(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID string, in UpdateWorkItemInput) error
	DeleteWorkItem(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID string) error
	AbortWorkItem(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID string, aborted bool, reason string) error
	CreateSubTask(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, parentType, parentID, name, note string, assigneeKeys []string, startMs, endMs int64) (taskID string, nodeID string, err error)
	UpdateSubTask(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, parentType, parentID, nodeID, taskID string, in SubTaskUpdateInput) error
	ModifySubTask(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, parentType, parentID, nodeID, taskID, action string) error
	DeleteSubTask(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, parentType, parentID, taskID string) error
	QueryWorkflow(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID, flowMode string) (*WorkflowSnapshot, error)
	ParseWebhook(ctx context.Context, conn ConnectionConfig, r *http.Request) ([]CanonicalWorkItemDelta, error)
	PushTransition(ctx context.Context, conn ConnectionConfig, actorExternalID string, req TransitionRequest) (*TransitionResult, error)
	PushStatus(ctx context.Context, conn ConnectionConfig, actorExternalID string, req TransitionRequest) (*TransitionResult, error)
	PushComment(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID, body string) (string, error)
	UpdateComment(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID, commentID, body string) error
	DeleteComment(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey, issueType, issueID, commentID string) error
}

// StorySubTaskPuller is optionally implemented by providers that can fetch all child
// sub-tasks for a batch of parent story IDs regardless of updated_after window.
type StorySubTaskPuller interface {
	PullSubTasksForStories(ctx context.Context, conn ConnectionConfig, actorExternalID, projectKey string, storyIDs []string) ([]CanonicalWorkItemDelta, error)
}

// ConnectionView is the API-safe projection of pm_connection (secrets masked).
type ConnectionView struct {
	ID           string    `json:"id"`
	Provider     string    `json:"provider"`
	Name         string    `json:"name"`
	BaseURL      string    `json:"base_url,omitempty"`
	PluginID     string    `json:"plugin_id,omitempty"`
	HasSecret    bool      `json:"has_secret"`
	AppID        string    `json:"app_id,omitempty"`
	HasAppSecret bool      `json:"has_app_secret"`
	Status       string    `json:"status"`
	WebhookURL   string    `json:"webhook_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ProjectSyncView represents a workspace project <-> external project mapping.
type ProjectSyncView struct {
	ID                  string                       `json:"id"`
	ConnectionID        string                       `json:"connection_id"`
	ConnectionName      string                       `json:"connection_name,omitempty"`
	Provider            string                       `json:"provider"`
	TargetWorkspaceID   string                       `json:"target_workspace_id"`
	TargetWorkspaceName string                       `json:"target_workspace_name"`
	TargetWorkspaceSlug string                       `json:"target_workspace_slug"`
	ExternalProjectKey  string                       `json:"external_project_key"`
	ExternalProjectName string                       `json:"external_project_name"`
	SyncDirection       string                       `json:"sync_direction"`
	WorkItemTypes       []string                     `json:"work_item_types"`
	WorkflowModeByType  map[string]string            `json:"workflow_mode_by_type"`
	StatusMapping       map[string]TypeStatusMapping `json:"status_mapping"`
	OwnerRoleMapping    map[string]OwnerRoleRule     `json:"owner_role_mapping"`
	MemberMapping       MemberMappingConfig          `json:"member_mapping"`
	ScopeFilter         ScopeFilterConfig            `json:"scope_filter"`
	SyncOptions         SyncOptionsConfig            `json:"sync_options"`
	FieldMapping        map[string]string            `json:"field_mapping"`
	SyncActorUserID     string                       `json:"sync_actor_user_id,omitempty"`
	SyncActorName       string                       `json:"sync_actor_name,omitempty"`
	SyncCursor          string                       `json:"sync_cursor"`
	LastSyncedAt        *time.Time                   `json:"last_synced_at,omitempty"`
	LastSyncError       string                       `json:"last_sync_error"`
	SyncEnabled         bool                         `json:"sync_enabled"`
	SyncedIssuesCount   int                          `json:"synced_issues_count"`
	FailedIssuesCount   int                          `json:"failed_issues_count"`
}

// ImportJobView represents an asynchronous pm_import_job row.
type ImportJobView struct {
	ID             string         `json:"id"`
	WorkspaceID    string         `json:"workspace_id"`
	ConnectionID   string         `json:"connection_id,omitempty"`
	ProjectSyncID  string         `json:"project_sync_id,omitempty"`
	ProjectID      string         `json:"project_id"`
	SourceType     string         `json:"source_type"`
	Status         string         `json:"status"`
	TotalCount     int            `json:"total_count"`
	ProcessedCount int            `json:"processed_count"`
	CreatedCount   int            `json:"created_count"`
	UpdatedCount   int            `json:"updated_count"`
	FailedCount    int            `json:"failed_count"`
	ErrorSummary   string         `json:"error_summary"`
	ErrorSamples   []string       `json:"error_samples"`
	FilterConfig   map[string]any `json:"filter_config"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	FinishedAt     *time.Time     `json:"finished_at,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// SpaceMemberMatch pairs an external space member with its pre-matched CodeOPC member.
type SpaceMemberMatch struct {
	ExternalUser
	LocalUserID   string `json:"local_user_id,omitempty"`
	LocalUserName string `json:"local_user_name,omitempty"`
	MatchSource   string `json:"match_source"` // bound | email | unmatched
}

// LocalUserOption is a selectable CodeOPC user returned for manual PM member mapping.
type LocalUserOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
}

// UserBindingView represents a workspace user's bound external PM identity.
type UserBindingView struct {
	ID             string         `json:"id"`
	UserID         string         `json:"user_id"`
	Provider       string         `json:"provider"`
	ExternalUserID string         `json:"external_user_id"`
	ExternalMeta   map[string]any `json:"external_meta,omitempty"`
	BindSource     string         `json:"bind_source"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// IssueDetailView returns PM sync metadata and workflow nodes for a single Issue.
type IssueDetailView struct {
	IssueID              string                  `json:"issue_id"`
	Linked               bool                    `json:"linked"`
	Provider             string                  `json:"provider,omitempty"`
	SyncDirection        string                  `json:"sync_direction,omitempty"`
	ExternalProjectKey   string                  `json:"external_project_key,omitempty"`
	ExternalIssueType    string                  `json:"external_issue_type,omitempty"`
	ExternalIssueID      string                  `json:"external_issue_id,omitempty"`
	ExternalNodeID       string                  `json:"external_node_id,omitempty"`
	ExternalURL          string                  `json:"external_url,omitempty"`
	WorkflowMode         string                  `json:"workflow_mode,omitempty"`
	SyncStatus           string                  `json:"sync_status,omitempty"`
	SyncError            string                  `json:"sync_error,omitempty"`
	RemoteUpdatedAt      *time.Time              `json:"remote_updated_at,omitempty"`
	CurrentStateKey      string                  `json:"current_state_key,omitempty"`
	CurrentStateName     string                  `json:"current_state_name,omitempty"`
	Nodes                []CanonicalWorkflowNode `json:"nodes"`
	AvailableTransitions []RemoteTransition      `json:"available_transitions"`
	RemoteFields         map[string]any          `json:"remote_fields,omitempty"`
}

// OverviewView summarizes a provider's workspace connection and current-user identity status.
type OverviewView struct {
	Provider            string          `json:"provider"`
	OAuthConfigured     bool            `json:"oauth_configured"`
	HasConnection       bool            `json:"has_connection"`
	DefaultConnectionID string          `json:"default_connection_id,omitempty"`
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
