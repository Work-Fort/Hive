-- Whether Hive asks Nexus to run the agent's VM from a root (USER 0) image,
-- and the reason it sends with that request. Nexus refuses such an image
-- under vm-root-check=enforce unless both are given.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_wake_specs ADD COLUMN allow_root BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_wake_specs ADD COLUMN allow_root_reason TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_wake_specs DROP COLUMN allow_root_reason;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_wake_specs DROP COLUMN allow_root;
-- +goose StatementEnd
