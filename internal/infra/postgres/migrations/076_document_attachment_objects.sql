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

-- +goose Up
-- +goose StatementBegin
ALTER TABLE document_attachments ALTER COLUMN data DROP NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_attachments ADD COLUMN storage_key TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_attachments ADD CONSTRAINT document_attachments_one_place CHECK ((data IS NULL) <> (storage_key IS NULL));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE pending_document_attachment_uploads (
    upload_id               TEXT PRIMARY KEY,
    document_id             TEXT NOT NULL,
    owner_actor             TEXT NOT NULL,
    filename                TEXT NOT NULL,
    declared_content_type   TEXT NOT NULL,
    size_bytes              BIGINT NOT NULL,
    sha256                  TEXT NOT NULL DEFAULT '',
    staging_key             TEXT NOT NULL,
    committed_attachment_id TEXT NOT NULL DEFAULT '',
    state                   TEXT NOT NULL CHECK (state IN ('pending', 'committed', 'settled', 'expired')),
    expires_at              TIMESTAMPTZ NOT NULL,
    created_at              TIMESTAMPTZ NOT NULL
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
    size_bytes      BIGINT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    next_attempt_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_object_deletions_due ON object_deletions(next_attempt_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION document_attachment_object_deleted() RETURNS trigger AS $$
BEGIN
    INSERT INTO object_deletions (id, storage_key, size_bytes, created_at, next_attempt_at)
    VALUES ('odel_' || OLD.id, OLD.storage_key, OLD.size_bytes, date_trunc('second', now()), date_trunc('second', now()));
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER document_attachments_object_deleted AFTER DELETE ON document_attachments
FOR EACH ROW WHEN (OLD.storage_key IS NOT NULL)
EXECUTE FUNCTION document_attachment_object_deleted();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER document_attachments_object_deleted ON document_attachments;
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION document_attachment_object_deleted();
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE object_deletions;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE pending_document_attachment_uploads;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM document_attachments WHERE data IS NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_attachments DROP COLUMN storage_key;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_attachments ALTER COLUMN data SET NOT NULL;
-- +goose StatementEnd
