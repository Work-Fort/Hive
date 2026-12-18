-- A replacement remembers the agent's own profile from before the profile
-- change that queued it, so a rollback can restore the profile together with
-- the VM image and environment, also after a Hive restart.
-- prev_profile is JSON of the keyless profile spec (NULL when the agent had no
-- own profile); prev_profile_saved tells whether it was recorded.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN prev_profile TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN prev_profile_saved BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN prev_profile_saved;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN prev_profile;
-- +goose StatementEnd
