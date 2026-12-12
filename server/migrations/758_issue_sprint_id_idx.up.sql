CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_sprint_id ON issue (sprint_id) WHERE sprint_id IS NOT NULL;
