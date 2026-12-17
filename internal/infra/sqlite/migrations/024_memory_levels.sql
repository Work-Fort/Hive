-- Organization and project memory, and projects that agents belong to.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE projects (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    team_id    TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    created_at DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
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

-- SQLite cannot change CHECK constraints in place, so rebuild the table.
-- org_memory documents have no owner column set.
-- +goose StatementBegin
CREATE TABLE documents_new (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('role', 'memory', 'team_memory', 'org_memory', 'project_memory')),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL DEFAULT '',
    role_id    TEXT REFERENCES roles(id) ON DELETE CASCADE,
    agent_id   TEXT REFERENCES agents(id) ON DELETE CASCADE,
    team_id    TEXT REFERENCES teams(id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    author_id  TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now')),
    CHECK ((role_id IS NOT NULL) + (agent_id IS NOT NULL) + (team_id IS NOT NULL) + (project_id IS NOT NULL)
        = (CASE WHEN kind = 'org_memory' THEN 0 ELSE 1 END)),
    CHECK ((kind = 'team_memory') = (team_id IS NOT NULL)),
    CHECK ((kind = 'project_memory') = (project_id IS NOT NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO documents_new (id, kind, title, content, role_id, agent_id, team_id, author_id, updated_by, created_at, updated_at)
SELECT id, kind, title, content, role_id, agent_id, team_id, author_id, updated_by, created_at, updated_at FROM documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE documents;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents_new RENAME TO documents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_team_id ON documents(team_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_project_id ON documents(project_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_kind ON documents(kind);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE TABLE documents_old (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('role', 'memory', 'team_memory')),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL DEFAULT '',
    role_id    TEXT REFERENCES roles(id) ON DELETE CASCADE,
    agent_id   TEXT REFERENCES agents(id) ON DELETE CASCADE,
    team_id    TEXT REFERENCES teams(id) ON DELETE CASCADE,
    author_id  TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now')),
    CHECK ((role_id IS NOT NULL) + (agent_id IS NOT NULL) + (team_id IS NOT NULL) = 1),
    CHECK ((kind = 'team_memory') = (team_id IS NOT NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO documents_old (id, kind, title, content, role_id, agent_id, team_id, author_id, updated_by, created_at, updated_at)
SELECT id, kind, title, content, role_id, agent_id, team_id, author_id, updated_by, created_at, updated_at
FROM documents WHERE kind NOT IN ('org_memory', 'project_memory');
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE documents;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents_old RENAME TO documents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_team_id ON documents(team_id);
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
