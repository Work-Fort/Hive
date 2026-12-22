-- Holds (Flow owns them; Hive only looks them up): a replacement that a hold
-- ended without changing the agent further, and a rollout agent skipped
-- because of a hold, record the check outcome (held, nexus_held or
-- unavailable) and the hold's ID when known.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN hold_check TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN hold_id TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents ADD COLUMN hold_check TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents ADD COLUMN hold_id TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE account_rollout_agents DROP COLUMN hold_id;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents DROP COLUMN hold_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN hold_id;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN hold_check;
-- +goose StatementEnd
