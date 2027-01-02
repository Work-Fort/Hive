-- Attachments in an object storage (workfort.hive.v1 document_api.proto, "Direct
-- uploads"). The file of an attachment is either in data or, under storage_key, in
-- the object storage.
--
-- pending_document_attachment_uploads has the uploads that are not committed yet,
-- and the committed ones until they expire, for a commit that is sent again. Its
-- document_id is no foreign key: when the document goes, the sweeper still has to
-- remove the uploaded object and give back the quota.
--
-- object_deletions has the objects to delete. The trigger fills it whenever an
-- attachment goes, also through the cascade of its document or of the owner of
-- that. next_attempt_at is when a deletion is due, or due again.
--
-- Down deletes the attachments in the object storage, whose files the older
-- schema can't refer to. Their objects stay there.
--
-- SQLite can only make data nullable in a new table. storage_key is before data,
-- which stays the last column (see 060).

-- +goose Up
-- +goose StatementBegin
CREATE TABLE document_attachments_new (
    id           TEXT PRIMARY KEY,
    document_id  TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    filename     TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes   INTEGER NOT NULL,
    sha256       TEXT NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL,
    storage_key  TEXT,
    data         BLOB,
    CHECK ((data IS NULL) <> (storage_key IS NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO document_attachments_new (id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, data)
SELECT id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, data FROM document_attachments;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE document_attachments;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_attachments_new RENAME TO document_attachments;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_document_attachments_doc ON document_attachments(document_id, created_at, id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE pending_document_attachment_uploads (
    upload_id               TEXT PRIMARY KEY,
    document_id             TEXT NOT NULL,
    owner_actor             TEXT NOT NULL,
    filename                TEXT NOT NULL,
    declared_content_type   TEXT NOT NULL,
    size_bytes              INTEGER NOT NULL,
    sha256                  TEXT NOT NULL DEFAULT '',
    staging_key             TEXT NOT NULL,
    committed_attachment_id TEXT NOT NULL DEFAULT '',
    state                   TEXT NOT NULL CHECK (state IN ('pending', 'committed', 'settled', 'expired')),
    expires_at              DATETIME NOT NULL,
    created_at              DATETIME NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_pending_attachment_uploads_doc ON pending_document_attachment_uploads(document_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_pending_attachment_uploads_expiry ON pending_document_attachment_uploads(expires_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE object_deletions (
    id              TEXT PRIMARY KEY,
    storage_key     TEXT NOT NULL,
    size_bytes      INTEGER NOT NULL,
    created_at      DATETIME NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    next_attempt_at DATETIME NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_object_deletions_due ON object_deletions(next_attempt_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER document_attachments_object_deleted AFTER DELETE ON document_attachments
WHEN OLD.storage_key IS NOT NULL
BEGIN
    INSERT INTO object_deletions (id, storage_key, size_bytes, created_at, next_attempt_at)
    VALUES ('odel_' || OLD.id, OLD.storage_key, OLD.size_bytes,
            strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER document_attachments_object_deleted;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE object_deletions;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE pending_document_attachment_uploads;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE document_attachments_new (
    id           TEXT PRIMARY KEY,
    document_id  TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    filename     TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes   INTEGER NOT NULL,
    sha256       TEXT NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL,
    data         BLOB NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO document_attachments_new (id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, data)
SELECT id, document_id, filename, content_type, size_bytes, sha256, created_by, created_at, data FROM document_attachments WHERE data IS NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE document_attachments;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_attachments_new RENAME TO document_attachments;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_document_attachments_doc ON document_attachments(document_id, created_at, id);
-- +goose StatementEnd
