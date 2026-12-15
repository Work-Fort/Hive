-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_handoffs (
    agent_id   TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    content    TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT OR IGNORE INTO base_prompts (id, name, provider_pattern, runtime_pattern, model_pattern, priority, enabled, content, created_at, updated_at) VALUES
    ('bp_shutdown_handoff', 'shutdown-handoff', '', '', '', 100, 1, '## Restart pending: save your handoff now

You are about to be restarted for a rolling update. Your conversation may not survive it. Do not start new work.

Save a short handoff for your next session with these three things:

- **Active task:** what you are working on, with IDs, branches and file paths.
- **Key decisions:** what was decided and why, including anything still waiting on someone.
- **Exact next steps:** the first commands or actions to take after the restart.

Never include secrets or credentials. Pipe the Markdown to this command, then end your turn:

```sh
hive handoff set --content-file -
```', strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM base_prompts WHERE id = 'bp_shutdown_handoff';
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_handoffs;
-- +goose StatementEnd
