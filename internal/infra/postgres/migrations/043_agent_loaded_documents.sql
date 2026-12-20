-- The document versions provisioning served to an agent. One set per change of
-- what the agent was served, not per provisioning call. Only IDs and version
-- numbers are kept, never content, and nothing here is a foreign key: the
-- records outlive the agent, the documents and any purge of their versions.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_loaded_sets (
    agent_id    TEXT NOT NULL,
    seq         INTEGER NOT NULL,
    set_hash    TEXT NOT NULL,
    recorded_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (agent_id, seq)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_agent_loaded_sets_time ON agent_loaded_sets(agent_id, recorded_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE agent_loaded_documents (
    agent_id    TEXT NOT NULL,
    seq         INTEGER NOT NULL,
    document_id TEXT NOT NULL,
    number      INTEGER NOT NULL,
    PRIMARY KEY (agent_id, seq, document_id)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_loaded_documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_loaded_sets;
-- +goose StatementEnd
