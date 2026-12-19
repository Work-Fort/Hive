-- Memory document load (always: provisioned; reference: counted and fetched
-- on demand) and full-text search over documents.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE documents
    ADD COLUMN load_mode TEXT NOT NULL DEFAULT 'always',
    ADD CONSTRAINT documents_load_mode_check CHECK (load_mode IN ('always', 'reference')),
    ADD COLUMN search_vector tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('english'::regconfig, title), 'A') ||
        setweight(to_tsvector('english'::regconfig, content), 'B')
    ) STORED;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_documents_search_vector ON documents USING GIN (search_vector);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_documents_search_vector;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents
    DROP COLUMN search_vector,
    DROP CONSTRAINT documents_load_mode_check,
    DROP COLUMN load_mode;
-- +goose StatementEnd
