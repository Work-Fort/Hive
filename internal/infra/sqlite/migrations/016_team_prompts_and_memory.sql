-- +goose Up
-- NULL team_id = system-level prompt.
-- +goose StatementBegin
ALTER TABLE base_prompts ADD COLUMN team_id TEXT REFERENCES teams(id) ON DELETE CASCADE;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_base_prompts_team_id ON base_prompts(team_id);
-- +goose StatementEnd

-- SQLite cannot change CHECK constraints in place, so rebuild the table.
-- +goose StatementBegin
CREATE TABLE documents_new (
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
INSERT INTO documents_new (id, kind, title, content, role_id, agent_id, created_at, updated_at)
SELECT id, kind, title, content, role_id, agent_id, created_at, updated_at FROM documents;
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

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_documents_team_id;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE documents_old (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('role', 'memory')),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL DEFAULT '',
    role_id    TEXT REFERENCES roles(id) ON DELETE CASCADE,
    agent_id   TEXT REFERENCES agents(id) ON DELETE CASCADE,
    created_at DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at DATETIME NOT NULL DEFAULT (datetime('now')),
    CHECK ((role_id IS NULL) != (agent_id IS NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO documents_old (id, kind, title, content, role_id, agent_id, created_at, updated_at)
SELECT id, kind, title, content, role_id, agent_id, created_at, updated_at FROM documents WHERE kind <> 'team_memory';
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE documents;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents_old RENAME TO documents;
-- +goose StatementEnd

-- Without team_id a team prompt would come back as a system prompt.
-- +goose StatementBegin
DELETE FROM base_prompts WHERE team_id IS NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_base_prompts_team_id;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE base_prompts DROP COLUMN team_id;
-- +goose StatementEnd
