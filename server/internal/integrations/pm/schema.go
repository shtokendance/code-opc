package pm

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

type schemaMigration struct {
	version int
	name    string
	sql     string
}

// pmMigrations uses its own independent pm_schema_migrations table so it never
// collides with upstream CodeOPC migrations in server/internal/migrations/.
var pmMigrations = []schemaMigration{
	{
		version: 1,
		name:    "create_pm_core_tables",
		sql: `
CREATE TABLE IF NOT EXISTS pm_connection (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	provider TEXT NOT NULL,
	name TEXT NOT NULL,
	config_encrypted BYTEA NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_connection_workspace_provider
	ON pm_connection (workspace_id, provider);

CREATE TABLE IF NOT EXISTS pm_project_sync (
	id UUID PRIMARY KEY,
	connection_id UUID NOT NULL,
	workspace_id UUID NOT NULL,
	project_id UUID NOT NULL,
	external_project_key TEXT NOT NULL,
	workflow_mode_by_type JSONB NOT NULL DEFAULT '{}'::jsonb,
	status_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
	field_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
	sync_cursor TEXT NOT NULL DEFAULT '',
	last_synced_at TIMESTAMPTZ,
	sync_enabled BOOLEAN NOT NULL DEFAULT TRUE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_project_sync_conn_ext_key
	ON pm_project_sync (connection_id, external_project_key);
CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_project_sync_project_id
	ON pm_project_sync (project_id);

CREATE TABLE IF NOT EXISTS pm_issue_link (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	issue_id UUID NOT NULL,
	connection_id UUID NOT NULL,
	external_project_key TEXT NOT NULL,
	external_issue_type TEXT NOT NULL,
	external_issue_id TEXT NOT NULL,
	external_url TEXT NOT NULL DEFAULT '',
	remote_updated_at TIMESTAMPTZ,
	last_sync_origin TEXT NOT NULL DEFAULT 'remote',
	last_sync_hash TEXT NOT NULL DEFAULT '',
	sync_status TEXT NOT NULL DEFAULT 'synced',
	sync_error TEXT NOT NULL DEFAULT '',
	remote_fields JSONB NOT NULL DEFAULT '{}'::jsonb,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_issue_link_conn_ext
	ON pm_issue_link (connection_id, external_project_key, external_issue_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_issue_link_issue_id
	ON pm_issue_link (issue_id);

CREATE TABLE IF NOT EXISTS pm_workflow_node (
	id UUID PRIMARY KEY,
	issue_id UUID NOT NULL,
	node_key TEXT NOT NULL,
	name TEXT NOT NULL,
	node_type TEXT NOT NULL DEFAULT 'node',
	status TEXT NOT NULL DEFAULT 'pending',
	depends_on JSONB NOT NULL DEFAULT '[]'::jsonb,
	available_actions JSONB NOT NULL DEFAULT '[]'::jsonb,
	owner_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
	estimate_start_at TIMESTAMPTZ,
	estimate_end_at TIMESTAMPTZ,
	actual_finished_at TIMESTAMPTZ,
	sort_order INTEGER NOT NULL DEFAULT 0,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_workflow_node_issue_sort
	ON pm_workflow_node (issue_id, sort_order);

CREATE TABLE IF NOT EXISTS pm_user_binding (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	user_id UUID NOT NULL,
	provider TEXT NOT NULL,
	external_user_id TEXT NOT NULL,
	external_meta JSONB NOT NULL DEFAULT '{}'::jsonb,
	oauth_token_encrypted BYTEA,
	bind_source TEXT NOT NULL DEFAULT 'manual',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_user_binding_ws_user_provider
	ON pm_user_binding (workspace_id, user_id, provider);
`,
	},
	{
		version: 2,
		name:    "pm_sync_v2_scopes_members_and_import_jobs",
		sql: `
ALTER TABLE pm_project_sync
	ADD COLUMN IF NOT EXISTS external_project_name TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS sync_direction TEXT NOT NULL DEFAULT 'inbound_only',
	ADD COLUMN IF NOT EXISTS work_item_types JSONB NOT NULL DEFAULT '["story","issue"]'::jsonb,
	ADD COLUMN IF NOT EXISTS owner_role_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
	ADD COLUMN IF NOT EXISTS member_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
	ADD COLUMN IF NOT EXISTS scope_filter JSONB NOT NULL DEFAULT '{}'::jsonb,
	ADD COLUMN IF NOT EXISTS sync_options JSONB NOT NULL DEFAULT '{}'::jsonb,
	ADD COLUMN IF NOT EXISTS sync_actor_user_id UUID,
	ADD COLUMN IF NOT EXISTS last_sync_error TEXT NOT NULL DEFAULT '';

DROP INDEX IF EXISTS uq_pm_project_sync_conn_ext_key;
CREATE INDEX IF NOT EXISTS idx_pm_project_sync_conn_ext_key
	ON pm_project_sync (connection_id, external_project_key);

CREATE TABLE IF NOT EXISTS pm_import_job (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	connection_id UUID,
	project_sync_id UUID,
	project_id UUID NOT NULL,
	source_type TEXT NOT NULL,
	actor_user_id UUID NOT NULL,
	filter_config JSONB NOT NULL DEFAULT '{}'::jsonb,
	status TEXT NOT NULL DEFAULT 'pending',
	total_count INTEGER NOT NULL DEFAULT 0,
	processed_count INTEGER NOT NULL DEFAULT 0,
	created_count INTEGER NOT NULL DEFAULT 0,
	updated_count INTEGER NOT NULL DEFAULT 0,
	failed_count INTEGER NOT NULL DEFAULT 0,
	cursor TEXT NOT NULL DEFAULT '1',
	error_summary TEXT NOT NULL DEFAULT '',
	error_samples JSONB NOT NULL DEFAULT '[]'::jsonb,
	started_at TIMESTAMPTZ,
	finished_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_import_job_ws_created
	ON pm_import_job (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_pm_import_job_sync_status
	ON pm_import_job (project_sync_id, status);
`,
	},
	{
		version: 3,
		name:    "pm_account_scope_space_to_workspace_story_to_project",
		sql: `
ALTER TABLE pm_connection ALTER COLUMN workspace_id DROP NOT NULL;
ALTER TABLE pm_connection ADD COLUMN IF NOT EXISTS created_by UUID;
UPDATE pm_connection c SET created_by = (
	SELECT m.user_id FROM member m WHERE m.workspace_id = c.workspace_id AND m.role = 'owner' ORDER BY m.created_at ASC LIMIT 1
) WHERE c.created_by IS NULL AND c.workspace_id IS NOT NULL;

ALTER TABLE pm_user_binding ALTER COLUMN workspace_id DROP NOT NULL;
UPDATE pm_user_binding SET workspace_id = NULL WHERE workspace_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_user_binding_account
	ON pm_user_binding (user_id, provider) WHERE workspace_id IS NULL;

ALTER TABLE pm_project_sync ALTER COLUMN project_id DROP NOT NULL;
ALTER TABLE pm_project_sync ADD COLUMN IF NOT EXISTS target_workspace_id UUID;
ALTER TABLE pm_project_sync ADD COLUMN IF NOT EXISTS created_by UUID;
UPDATE pm_project_sync SET target_workspace_id = workspace_id WHERE target_workspace_id IS NULL;
UPDATE pm_project_sync ps SET created_by = COALESCE(ps.sync_actor_user_id, (
	SELECT m.user_id FROM member m WHERE m.workspace_id = ps.workspace_id AND m.role = 'owner' ORDER BY m.created_at ASC LIMIT 1
)) WHERE ps.created_by IS NULL;
DROP INDEX IF EXISTS uq_pm_project_sync_project_id;
CREATE INDEX IF NOT EXISTS idx_pm_project_sync_target_ws
	ON pm_project_sync (target_workspace_id) WHERE target_workspace_id IS NOT NULL;

ALTER TABLE pm_issue_link ADD COLUMN IF NOT EXISTS external_parent_story_id TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS pm_story_link (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	connection_id UUID NOT NULL,
	external_project_key TEXT NOT NULL,
	external_story_id TEXT NOT NULL,
	project_id UUID NOT NULL,
	remote_updated_at TIMESTAMPTZ,
	last_sync_hash TEXT NOT NULL DEFAULT '',
	sync_status TEXT NOT NULL DEFAULT 'synced',
	sync_error TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_story_link_ext
	ON pm_story_link (connection_id, external_project_key, external_story_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_story_link_project
	ON pm_story_link (project_id);
`,
	},
	{
		version: 4,
		name:    "pm_v31_story_root_issue_subtask_parent_and_sprints",
		sql: `
ALTER TABLE pm_story_link ADD COLUMN IF NOT EXISTS root_issue_id UUID;
ALTER TABLE pm_issue_link ADD COLUMN IF NOT EXISTS external_parent_issue_id TEXT NOT NULL DEFAULT '';
ALTER TABLE pm_issue_link ADD COLUMN IF NOT EXISTS sprint_id UUID;

CREATE TABLE IF NOT EXISTS pm_sprint (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	connection_id UUID NOT NULL,
	external_project_key TEXT NOT NULL,
	external_sprint_id TEXT NOT NULL,
	name TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'planned',
	start_date TIMESTAMPTZ,
	end_date TIMESTAMPTZ,
	issue_count INTEGER NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_sprint_ext
	ON pm_sprint (connection_id, external_project_key, external_sprint_id);
CREATE INDEX IF NOT EXISTS idx_pm_sprint_ws
	ON pm_sprint (workspace_id, status);
`,
	},
	{
		version: 5,
		name:    "pm_bidirectional_sync_comments_subtasks_and_logs",
		sql: `
ALTER TABLE pm_issue_link
	ADD COLUMN IF NOT EXISTS external_node_id TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS external_parent_type TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS last_local_pushed_at TIMESTAMPTZ;

ALTER TABLE pm_story_link
	ADD COLUMN IF NOT EXISTS external_url TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS last_sync_origin TEXT NOT NULL DEFAULT 'remote',
	ADD COLUMN IF NOT EXISTS last_local_pushed_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS pm_comment_link (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	comment_id UUID NOT NULL,
	issue_id UUID NOT NULL,
	source_task_id UUID,
	connection_id UUID NOT NULL,
	external_project_key TEXT NOT NULL,
	external_issue_type TEXT NOT NULL,
	external_issue_id TEXT NOT NULL,
	external_comment_id TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_pm_comment_link_comment_id
	ON pm_comment_link (comment_id);
CREATE INDEX IF NOT EXISTS idx_pm_comment_link_issue_id
	ON pm_comment_link (issue_id);
CREATE INDEX IF NOT EXISTS idx_pm_comment_link_source_task
	ON pm_comment_link (source_task_id) WHERE source_task_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS pm_sync_log (
	id UUID PRIMARY KEY,
	workspace_id UUID NOT NULL,
	project_sync_id UUID,
	direction TEXT NOT NULL DEFAULT 'outbound',
	event_type TEXT NOT NULL,
	entity_type TEXT NOT NULL,
	entity_id TEXT NOT NULL,
	external_id TEXT NOT NULL DEFAULT '',
	actor_user_id UUID,
	status TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_sync_log_sync_created
	ON pm_sync_log (project_sync_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_pm_sync_log_ws_created
	ON pm_sync_log (workspace_id, created_at DESC);
`,
	},
	{
		version: 6,
		name:    "pm_import_job_nullable_project_id",
		sql: `
ALTER TABLE pm_import_job ALTER COLUMN project_id DROP NOT NULL;
`,
	},
}

// EnsureSchema initializes the independent PM tables idempotently using pm_schema_migrations.
func EnsureSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("pm.EnsureSchema: pool is nil")
	}

	const createMetaTable = `
CREATE TABLE IF NOT EXISTS pm_schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);`
	if _, err := pool.Exec(ctx, createMetaTable); err != nil {
		return fmt.Errorf("create pm_schema_migrations: %w", err)
	}

	for _, m := range pmMigrations {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_schema_migrations WHERE version = $1)`, m.version).Scan(&exists); err != nil {
			return fmt.Errorf("check pm migration %d: %w", m.version, err)
		}
		if exists {
			continue
		}
		if _, err := pool.Exec(ctx, m.sql); err != nil {
			return fmt.Errorf("apply pm migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO pm_schema_migrations (version, name) VALUES ($1, $2) ON CONFLICT (version) DO NOTHING`, m.version, m.name); err != nil {
			return fmt.Errorf("record pm migration %d: %w", m.version, err)
		}
	}
	return nil
}
