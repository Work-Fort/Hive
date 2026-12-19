-- Memory document load (always: provisioned; reference: counted and fetched
-- on demand) and full-text search over documents.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE documents ADD COLUMN load_mode TEXT NOT NULL DEFAULT 'always'
    CHECK (load_mode IN ('always', 'reference'));
-- +goose StatementEnd

-- The index keeps its own copy of the text, keyed by document id, rather than
-- using external content on documents.rowid: documents has a TEXT primary
-- key, so its rowids may change on VACUUM. A later migration that rebuilds
-- documents must recreate the triggers below.
-- +goose StatementBegin
CREATE VIRTUAL TABLE documents_fts USING fts5(
    doc_id UNINDEXED, title, content, tokenize = 'porter unicode61'
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO documents_fts (doc_id, title, content) SELECT id, title, content FROM documents;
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
DROP TRIGGER IF EXISTS documents_fts_delete;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER IF EXISTS documents_fts_update;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER IF EXISTS documents_fts_insert;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS documents_fts;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents DROP COLUMN load_mode;
-- +goose StatementEnd
