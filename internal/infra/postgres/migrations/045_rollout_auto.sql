-- An auto rollout is started by Flow for agents with auto switch on: it never
-- pauses at a failed agent but goes on and ends done. Its scope stays agents.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE account_rollouts ADD COLUMN auto BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE account_rollouts DROP COLUMN auto;
-- +goose StatementEnd
