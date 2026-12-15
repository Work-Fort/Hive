-- +goose Up
-- NULL team_id = system-level prompt.
-- +goose StatementBegin
ALTER TABLE base_prompts ADD COLUMN team_id TEXT REFERENCES teams(id) ON DELETE CASCADE;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_base_prompts_team_id ON base_prompts(team_id);
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE documents
    ADD COLUMN team_id    TEXT REFERENCES teams(id) ON DELETE CASCADE,
    ADD COLUMN author_id  TEXT NOT NULL DEFAULT '',
    ADD COLUMN updated_by TEXT NOT NULL DEFAULT '',
    DROP CONSTRAINT documents_kind_check,
    DROP CONSTRAINT documents_check,
    ADD CONSTRAINT documents_kind_check CHECK (kind IN ('role', 'memory', 'team_memory')),
    ADD CONSTRAINT documents_owner_check CHECK (num_nonnulls(role_id, agent_id, team_id) = 1),
    ADD CONSTRAINT documents_team_check CHECK ((kind = 'team_memory') = (team_id IS NOT NULL));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_team_id ON documents(team_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_documents_team_id;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM documents WHERE kind = 'team_memory';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents
    DROP CONSTRAINT documents_team_check,
    DROP CONSTRAINT documents_owner_check,
    DROP CONSTRAINT documents_kind_check,
    DROP COLUMN updated_by,
    DROP COLUMN author_id,
    DROP COLUMN team_id,
    ADD CONSTRAINT documents_kind_check CHECK (kind IN ('role', 'memory')),
    ADD CONSTRAINT documents_check CHECK ((role_id IS NULL) != (agent_id IS NULL));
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
