-- Account rollouts switch many agents to another account, one at a time.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE account_rollouts (
    id          TEXT PRIMARY KEY,
    state       TEXT NOT NULL CHECK (state IN ('running', 'paused', 'cancelling', 'done', 'cancelled', 'failed')),
    account     TEXT NOT NULL,
    model       TEXT NOT NULL DEFAULT '',
    preset      TEXT NOT NULL DEFAULT '',
    scope       TEXT NOT NULL CHECK (scope IN ('all', 'team', 'agents')),
    team_id     TEXT NOT NULL DEFAULT '',
    actor       TEXT NOT NULL DEFAULT '',
    message     TEXT NOT NULL DEFAULT '',
    confirmed   BOOLEAN NOT NULL DEFAULT FALSE,
    version     BIGINT NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_account_rollouts_created_at ON account_rollouts(created_at);
-- +goose StatementEnd
-- The indexed expression is true for every covered row, so at most one rollout
-- is active.
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_account_rollouts_one_active ON account_rollouts((state IN ('running', 'paused', 'cancelling')))
    WHERE state IN ('running', 'paused', 'cancelling');
-- +goose StatementEnd

-- agent_id has no foreign key, so a deleted agent stays in the rollout's history.
-- prev_profile is the agent's own profile before the switch (JSON, NULL when it
-- had none); prev_saved tells whether it was recorded.
-- +goose StatementBegin
CREATE TABLE account_rollout_agents (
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
    updated_at     TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (rollout_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_account_rollout_agents_agent_id ON account_rollout_agents(agent_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS account_rollout_agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS account_rollouts;
-- +goose StatementEnd
