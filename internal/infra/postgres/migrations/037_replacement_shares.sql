-- A replacement that moves an agent to another account may attach the account's
-- login folder to the VM. target_share is that share (<parent>/<account>,
-- empty: the shares do not change). prev_shares is a JSON array of the VM's
-- shares of that form from before the change, so a rollback can restore them,
-- also after a Hive restart (NULL until the VM was stopped).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN target_share TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN prev_shares TEXT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN prev_shares;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN target_share;
-- +goose StatementEnd
