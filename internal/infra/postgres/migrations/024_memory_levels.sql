-- Organization and project memory, and projects that agents belong to.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE projects (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    team_id    TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_projects_team_id ON projects(team_id);
-- +goose StatementEnd
-- An agent's project, by name. A project cannot be deleted while agents name it.
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN project TEXT REFERENCES projects(name);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_agents_project ON agents(project);
-- +goose StatementEnd

-- org_memory documents have no owner column set.
-- +goose StatementBegin
ALTER TABLE documents
    ADD COLUMN project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    DROP CONSTRAINT documents_kind_check,
    DROP CONSTRAINT documents_owner_check,
    ADD CONSTRAINT documents_kind_check CHECK (kind IN ('role', 'memory', 'team_memory', 'org_memory', 'project_memory')),
    ADD CONSTRAINT documents_owner_check CHECK (num_nonnulls(role_id, agent_id, team_id, project_id)
        = (CASE WHEN kind = 'org_memory' THEN 0 ELSE 1 END)),
    ADD CONSTRAINT documents_project_check CHECK ((kind = 'project_memory') = (project_id IS NOT NULL));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_project_id ON documents(project_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_kind ON documents(kind);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_documents_kind;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_documents_project_id;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM documents WHERE kind IN ('org_memory', 'project_memory');
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents
    DROP CONSTRAINT documents_project_check,
    DROP CONSTRAINT documents_owner_check,
    DROP CONSTRAINT documents_kind_check,
    DROP COLUMN project_id,
    ADD CONSTRAINT documents_kind_check CHECK (kind IN ('role', 'memory', 'team_memory')),
    ADD CONSTRAINT documents_owner_check CHECK (num_nonnulls(role_id, agent_id, team_id) = 1);
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_agents_project;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN project;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS projects;
-- +goose StatementEnd
