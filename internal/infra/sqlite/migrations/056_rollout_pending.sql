-- An agent without a Nexus VM that is switched on waits as 'pending' for its
-- next turn after a rollout saved its profile: to_revision is the profile
-- revision it must report (PUT /v1/agents/me/applied-profile) and
-- pending_since when it began waiting (NULL: never pending). SQLite cannot
-- change a CHECK constraint, so the table is recreated.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE account_rollout_agents_new (
    rollout_id     TEXT NOT NULL REFERENCES account_rollouts(id) ON DELETE CASCADE,
    agent_id       TEXT NOT NULL,
    position       INTEGER NOT NULL,
    agent_name     TEXT NOT NULL DEFAULT '',
    team_id        TEXT NOT NULL DEFAULT '',
    action         TEXT NOT NULL CHECK (action IN ('switch', 'update', 'skip')),
    status         TEXT NOT NULL CHECK (status IN ('waiting', 'draining', 'restarting', 'switched', 'updated',
                                                   'pending', 'failed', 'skipped', 'cancelled')),
    reason         TEXT NOT NULL DEFAULT '',
    from_account   TEXT NOT NULL DEFAULT '',
    from_model     TEXT NOT NULL DEFAULT '',
    to_model       TEXT NOT NULL DEFAULT '',
    prev_profile   TEXT,
    prev_saved     BOOLEAN NOT NULL DEFAULT FALSE,
    replacement_id TEXT NOT NULL DEFAULT '',
    updated_at     TEXT NOT NULL,
    hold_check     TEXT NOT NULL DEFAULT '',
    hold_id        TEXT NOT NULL DEFAULT '',
    to_revision    INTEGER NOT NULL DEFAULT 0,
    pending_since  TEXT,
    PRIMARY KEY (rollout_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO account_rollout_agents_new (rollout_id, agent_id, position, agent_name, team_id, action, status, reason,
    from_account, from_model, to_model, prev_profile, prev_saved, replacement_id, updated_at, hold_check, hold_id)
SELECT rollout_id, agent_id, position, agent_name, team_id, action, status, reason,
    from_account, from_model, to_model, prev_profile, prev_saved, replacement_id, updated_at, hold_check, hold_id
FROM account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents_new RENAME TO account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_account_rollout_agents_agent_id ON account_rollout_agents(agent_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE TABLE account_rollout_agents_old (
    rollout_id     TEXT NOT NULL REFERENCES account_rollouts(id) ON DELETE CASCADE,
    agent_id       TEXT NOT NULL,
    position       INTEGER NOT NULL,
    agent_name     TEXT NOT NULL DEFAULT '',
    team_id        TEXT NOT NULL DEFAULT '',
    action         TEXT NOT NULL CHECK (action IN ('switch', 'update', 'skip')),
    status         TEXT NOT NULL CHECK (status IN ('waiting', 'draining', 'restarting', 'switched', 'updated',
                                                   'failed', 'skipped', 'cancelled')),
    reason         TEXT NOT NULL DEFAULT '',
    from_account   TEXT NOT NULL DEFAULT '',
    from_model     TEXT NOT NULL DEFAULT '',
    to_model       TEXT NOT NULL DEFAULT '',
    prev_profile   TEXT,
    prev_saved     BOOLEAN NOT NULL DEFAULT FALSE,
    replacement_id TEXT NOT NULL DEFAULT '',
    updated_at     TEXT NOT NULL,
    hold_check     TEXT NOT NULL DEFAULT '',
    hold_id        TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (rollout_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO account_rollout_agents_old (rollout_id, agent_id, position, agent_name, team_id, action, status, reason,
    from_account, from_model, to_model, prev_profile, prev_saved, replacement_id, updated_at, hold_check, hold_id)
SELECT rollout_id, agent_id, position, agent_name, team_id, action,
    CASE status WHEN 'pending' THEN 'updated' ELSE status END, reason,
    from_account, from_model, to_model, prev_profile, prev_saved, replacement_id, updated_at, hold_check, hold_id
FROM account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE account_rollout_agents_old RENAME TO account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_account_rollout_agents_agent_id ON account_rollout_agents(agent_id);
-- +goose StatementEnd
