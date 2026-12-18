-- How Hive recreates a persistent agent's VM after Nexus reaped it
-- (POST /v1/agents/{id}/wake). There is no image column: the image resolves
-- at wake time from the agent's tool set, its verified state or
-- --runtime-images. env is JSON of non-secret variables only; secrets come
-- from the drives. shares and tags are JSON string arrays.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_wake_specs (
    agent_id                TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    node_url                TEXT NOT NULL,
    node_id                 TEXT NOT NULL DEFAULT '',
    vm_name                 TEXT NOT NULL DEFAULT '',
    state_drive             TEXT NOT NULL DEFAULT '',
    secrets_drive           TEXT NOT NULL DEFAULT '',
    secrets_drive_read_only BOOLEAN NOT NULL DEFAULT TRUE,
    shares                  TEXT NOT NULL DEFAULT '[]',
    network_id              TEXT NOT NULL DEFAULT '',
    cores                   INTEGER NOT NULL,
    memory_gib              INTEGER NOT NULL,
    root_size               TEXT NOT NULL DEFAULT '',
    tags                    TEXT NOT NULL DEFAULT '["agent"]',
    runs_as                 TEXT NOT NULL DEFAULT '',
    env                     TEXT NOT NULL DEFAULT '{}',
    restart_policy          TEXT NOT NULL DEFAULT '',
    max_idle_minutes        INTEGER NOT NULL DEFAULT 0,
    max_duration_minutes    INTEGER NOT NULL DEFAULT 0,
    stopped_ttl_sec         INTEGER NOT NULL DEFAULT 600,
    updated_by              TEXT NOT NULL DEFAULT '',
    created_at              TIMESTAMPTZ NOT NULL,
    updated_at              TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE agent_wake_specs;
-- +goose StatementEnd
