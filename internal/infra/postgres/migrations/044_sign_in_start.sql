-- Sign-in of the program kinds (claude-acp, agy-acp, github-copilot): the
-- user's click starts the keeper's program. A pending start is an ID and the
-- time of the click, kept next to the account's sign-in.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE account_sign_ins ADD COLUMN start_id TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_sign_ins ADD COLUMN start_requested_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE account_sign_ins DROP COLUMN start_requested_at;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_sign_ins DROP COLUMN start_id;
-- +goose StatementEnd
