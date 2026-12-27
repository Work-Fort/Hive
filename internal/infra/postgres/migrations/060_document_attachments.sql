-- Files attached to documents of any kind. They are deleted with their
-- document. data is the last column so that SQLite reads the others without
-- walking through the pages of the file.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE document_attachments (
    id           TEXT PRIMARY KEY,
    document_id  TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    filename     TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL,
    sha256       TEXT NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL,
    data         BYTEA NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_document_attachments_doc ON document_attachments(document_id, created_at, id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE document_attachments;
-- +goose StatementEnd
