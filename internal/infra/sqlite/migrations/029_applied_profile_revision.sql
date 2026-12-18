-- The profile revision an agent's runtime actually runs, with the effective
-- runtime, harness and model it booted or reloaded with. Adjutant reports it
-- (PUT /v1/agents/me/applied-profile); Hive also records it after a verified
-- replacement or switch-on. NULL applied_profile_revision: never reported.
-- applied_at is an RFC 3339 timestamp ('' when never reported).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions ADD COLUMN applied_profile_revision INTEGER;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions ADD COLUMN applied_runtime TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions ADD COLUMN applied_harness TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions ADD COLUMN applied_model TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions ADD COLUMN applied_at TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions DROP COLUMN applied_at;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions DROP COLUMN applied_model;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions DROP COLUMN applied_harness;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions DROP COLUMN applied_runtime;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions DROP COLUMN applied_profile_revision;
-- +goose StatementEnd
