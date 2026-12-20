-- Every version of every memory and role document. The rows outlive the
-- document and its owner, so nothing here is a foreign key. owner_id is the
-- role, agent, team or project, depending on kind (empty: organization).
-- purged_at and purged_by are set when the title and content were removed.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE document_revisions (
    document_id TEXT NOT NULL,
    number      INTEGER NOT NULL,
    kind        TEXT NOT NULL,
    owner_id    TEXT NOT NULL,
    title       TEXT NOT NULL,
    content     TEXT NOT NULL,
    load_mode   TEXT NOT NULL,
    action      TEXT NOT NULL CHECK (action IN ('create', 'update', 'delete', 'restore', 'import', 'baseline')),
    actor       TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    purged_at   TIMESTAMPTZ,
    purged_by   TEXT,
    PRIMARY KEY (document_id, number)
);
-- +goose StatementEnd
-- Earlier edits were not kept: the current content becomes version 1.
-- +goose StatementBegin
INSERT INTO document_revisions (document_id, number, kind, owner_id, title, content, load_mode, action, actor, created_at)
SELECT id, 1, kind, COALESCE(role_id, agent_id, team_id, project_id, ''), title, content, load_mode, 'baseline',
       COALESCE(NULLIF(updated_by, ''), NULLIF(author_id, ''), 'unknown'), updated_at
FROM documents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_document_revisions_owner ON document_revisions(owner_id, kind);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS document_revisions;
-- +goose StatementEnd
