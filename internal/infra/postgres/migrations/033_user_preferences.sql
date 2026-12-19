-- Per-user namespaced preferences (/v1/me/preferences/{namespace}).
-- principal is the caller's OIDC subject, or its canonical name for API-key
-- and mTLS callers. value is a JSON object of at most 16 KiB. revision starts
-- at 1 and grows by one per write; it is the ETag. A reset (DELETE) keeps the
-- row as a tombstone (deleted, value {}) so the revision never goes back and
-- stale ETags cannot match a later value; tombstones are not listed and do
-- not count towards the 64-namespace limit.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE user_preferences (
    principal  TEXT NOT NULL,
    namespace  TEXT NOT NULL,
    value      TEXT NOT NULL DEFAULT '{}',
    revision   BIGINT NOT NULL,
    deleted    BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (principal, namespace)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE user_preferences;
-- +goose StatementEnd
