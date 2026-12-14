-- +goose Up
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN lead_id TEXT REFERENCES agents(id) ON DELETE SET NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX idx_agents_lead_id ON agents(lead_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_agents_lead_id;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN IF EXISTS lead_id;
-- +goose StatementEnd
