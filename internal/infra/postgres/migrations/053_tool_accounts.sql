-- Tool accounts: credentials for one tool each (for example a web search
-- provider), separate from model accounts so that profiles, model selection
-- and auto-switch never see them. credential_kind and credential_ref name
-- where the runtime finds the credential; Hive never stores the secret.
-- tool_grants lists the agents explicitly given an account; agents without a
-- grant get no binding.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE tool_accounts (
    id              TEXT PRIMARY KEY,
    tool            TEXT NOT NULL,
    name            TEXT NOT NULL UNIQUE,
    description     TEXT NOT NULL DEFAULT '',
    credential_kind TEXT NOT NULL,
    credential_ref  TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE tool_grants (
    tool_account_id TEXT NOT NULL REFERENCES tool_accounts(id) ON DELETE CASCADE,
    agent_id        TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    granted_by      TEXT NOT NULL DEFAULT '',
    granted_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tool_account_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_tool_grants_agent ON tool_grants(agent_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS tool_grants;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS tool_accounts;
-- +goose StatementEnd
