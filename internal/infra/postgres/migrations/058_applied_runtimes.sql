-- The runtimes the agent's running image serves, as it last reported them
-- with its applied profile (PUT /v1/agents/me/applied-profile, runtimes):
-- comma-separated runtime names. '' when not reported (older runners): the
-- agent then serves only applied_runtime. Hive uses it to tell whether a
-- profile's runtime change can take effect on an agent without a replacement
-- route.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions ADD COLUMN applied_runtimes TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_profile_revisions DROP COLUMN applied_runtimes;
-- +goose StatementEnd
