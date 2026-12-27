-- Explicit project Leads (workfort.hive.v1 project_api.proto). A row is only
-- ever made by an assignment: nothing that existed before is filled in.
--
-- leads_revision counts changes of a project's Leads and moves of the project;
-- it never goes down. It is separate from projects.revision.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE projects ADD COLUMN leads_revision BIGINT NOT NULL DEFAULT 1;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE project_leads (
    project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    assigned_by TEXT NOT NULL,
    assigned_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (project_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_project_leads_agent ON project_leads(agent_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE project_leads;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN leads_revision;
-- +goose StatementEnd
