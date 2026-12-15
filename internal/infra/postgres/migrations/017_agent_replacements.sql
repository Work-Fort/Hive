-- +goose Up
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN nexus_vm_id TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_agents_nexus_vm_id ON agents(nexus_vm_id) WHERE nexus_vm_id IS NOT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE agent_replacement_locks (
    agent_id   TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    holder     TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- prev_env may hold secrets, so a finished row cannot keep it.
-- +goose StatementBegin
CREATE TABLE agent_replacements (
    id               TEXT PRIMARY KEY,
    agent_id         TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    nexus_vm_id      TEXT NOT NULL,
    target_revision  BIGINT NOT NULL DEFAULT 0,
    target_runtime   TEXT NOT NULL DEFAULT '',
    state            TEXT NOT NULL CHECK (state IN ('pending', 'draining', 'stopping', 'updating', 'starting',
                                                    'verifying', 'applied', 'rolling_back', 'failed')),
    prev_image       TEXT NOT NULL DEFAULT '',
    prev_env         TEXT,
    target_image     TEXT NOT NULL DEFAULT '',
    error            TEXT NOT NULL DEFAULT '',
    actor            TEXT NOT NULL DEFAULT '',
    source           TEXT NOT NULL DEFAULT '',
    version          BIGINT NOT NULL DEFAULT 1,
    drain_started_at TIMESTAMPTZ,
    drained_at       TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL,
    updated_at       TIMESTAMPTZ NOT NULL,
    CHECK (prev_env IS NULL OR state NOT IN ('applied', 'failed'))
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_agent_replacements_agent_id ON agent_replacements(agent_id, created_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_agent_replacements_one_pending ON agent_replacements(agent_id) WHERE state = 'pending';
-- +goose StatementEnd
-- The indexed expression is false for every covered row, so at most one
-- replacement is in progress across all agents.
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_agent_replacements_one_active ON agent_replacements((state IN ('pending', 'applied', 'failed')))
    WHERE state NOT IN ('pending', 'applied', 'failed');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_replacements;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_replacement_locks;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_agents_nexus_vm_id;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN nexus_vm_id;
-- +goose StatementEnd
