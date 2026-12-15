-- enabled is the wanted state, switch_step how far Hive is with it.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT TRUE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_step TEXT NOT NULL DEFAULT 'on' CHECK (switch_step IN ('on', 'queued', 'draining', 'stopping', 'off',
    'resuming', 'updating', 'starting', 'verifying', 'failed'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_now BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_revision BIGINT NOT NULL DEFAULT 0;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_error TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_changed_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_changed_at TIMESTAMPTZ;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN switch_version BIGINT NOT NULL DEFAULT 0;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_version;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_changed_at;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_changed_by;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_error;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_revision;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_now;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN switch_step;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN enabled;
-- +goose StatementEnd
