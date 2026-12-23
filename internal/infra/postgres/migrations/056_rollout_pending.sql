-- An agent without a Nexus VM that is switched on waits as 'pending' for its
-- next turn after a rollout saved its profile: to_revision is the profile
-- revision it must report (PUT /v1/agents/me/applied-profile) and
-- pending_since when it began waiting (NULL: never pending).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE account_rollout_agents DROP CONSTRAINT IF EXISTS account_rollout_agents_status_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents ADD CONSTRAINT account_rollout_agents_status_check
    CHECK (status IN ('waiting', 'draining', 'restarting', 'switched', 'updated', 'pending', 'failed', 'skipped', 'cancelled'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents ADD COLUMN to_revision BIGINT NOT NULL DEFAULT 0;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents ADD COLUMN pending_since TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE account_rollout_agents DROP COLUMN pending_since;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents DROP COLUMN to_revision;
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE account_rollout_agents SET status = 'updated' WHERE status = 'pending';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents DROP CONSTRAINT IF EXISTS account_rollout_agents_status_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents ADD CONSTRAINT account_rollout_agents_status_check
    CHECK (status IN ('waiting', 'draining', 'restarting', 'switched', 'updated', 'failed', 'skipped', 'cancelled'));
-- +goose StatementEnd
