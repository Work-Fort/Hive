-- Model tiers and the scaffold memory load. A model preset may carry a tier (frontier, standard, basic; empty = not set, resolved as
-- standard). Memory documents may have load scaffold. SQLite cannot change a
-- CHECK in place, so documents is rebuilt; nothing references it, and the
-- search triggers are recreated.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE model_presets ADD COLUMN tier TEXT NOT NULL DEFAULT '' CHECK (tier IN ('', 'frontier', 'standard', 'basic'));
-- +goose StatementEnd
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
    load_mode  TEXT NOT NULL DEFAULT 'always' CHECK (load_mode IN ('always', 'reference', 'scaffold')),
    CHECK ((role_id IS NOT NULL) + (agent_id IS NOT NULL) + (team_id IS NOT NULL) + (project_id IS NOT NULL)
        = (CASE WHEN kind = 'org_memory' THEN 0 ELSE 1 END)),
    CHECK ((kind = 'team_memory') = (team_id IS NOT NULL)),
    CHECK ((kind = 'project_memory') = (project_id IS NOT NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO documents_new (id, kind, title, content, role_id, agent_id, team_id, project_id, author_id, updated_by, created_at, updated_at, load_mode)
SELECT id, kind, title, content, role_id, agent_id, team_id, project_id, author_id, updated_by, created_at, updated_at, load_mode FROM documents;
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
-- +goose StatementBegin
CREATE TRIGGER documents_fts_insert AFTER INSERT ON documents BEGIN
    INSERT INTO documents_fts (doc_id, title, content) VALUES (new.id, new.title, new.content);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER documents_fts_update AFTER UPDATE OF id, title, content ON documents BEGIN
    UPDATE documents_fts SET doc_id = new.id, title = new.title, content = new.content WHERE doc_id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER documents_fts_delete AFTER DELETE ON documents BEGIN
    DELETE FROM documents_fts WHERE doc_id = old.id;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE TABLE documents_old (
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
    load_mode  TEXT NOT NULL DEFAULT 'always' CHECK (load_mode IN ('always', 'reference')),
    CHECK ((role_id IS NOT NULL) + (agent_id IS NOT NULL) + (team_id IS NOT NULL) + (project_id IS NOT NULL)
        = (CASE WHEN kind = 'org_memory' THEN 0 ELSE 1 END)),
    CHECK ((kind = 'team_memory') = (team_id IS NOT NULL)),
    CHECK ((kind = 'project_memory') = (project_id IS NOT NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO documents_old (id, kind, title, content, role_id, agent_id, team_id, project_id, author_id, updated_by, created_at, updated_at, load_mode)
SELECT id, kind, title, content, role_id, agent_id, team_id, project_id, author_id, updated_by, created_at, updated_at,
       CASE WHEN load_mode = 'scaffold' THEN 'reference' ELSE load_mode END FROM documents;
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
CREATE INDEX idx_documents_project_id ON documents(project_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_kind ON documents(kind);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER documents_fts_insert AFTER INSERT ON documents BEGIN
    INSERT INTO documents_fts (doc_id, title, content) VALUES (new.id, new.title, new.content);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER documents_fts_update AFTER UPDATE OF id, title, content ON documents BEGIN
    UPDATE documents_fts SET doc_id = new.id, title = new.title, content = new.content WHERE doc_id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER documents_fts_delete AFTER DELETE ON documents BEGIN
    DELETE FROM documents_fts WHERE doc_id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE model_presets DROP COLUMN tier;
-- +goose StatementEnd
