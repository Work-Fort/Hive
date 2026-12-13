-- +goose Up
-- +goose StatementBegin
CREATE TABLE base_prompts (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    provider_pattern TEXT NOT NULL DEFAULT '',
    runtime_pattern  TEXT NOT NULL DEFAULT '',
    model_pattern    TEXT NOT NULL DEFAULT '',
    priority         INTEGER NOT NULL DEFAULT 100,
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    content          TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO base_prompts (id, name, provider_pattern, runtime_pattern, model_pattern, priority, enabled, content, created_at, updated_at) VALUES
    ('bp_global_bounded', 'global-bounded-execution', '', '', '', 0, TRUE, '## Bounded execution (all agents)

- Never run unbounded polling loops (`while true`, `while :`, `until ... sleep`, long `sleep`, or `watch`-style followers) inside a tool call.
- Check external state (CI, deploys, queues, reviews) once, report what you found, and end your turn; you will be re-invoked when something changes.
- Any retry must have an explicit `timeout` or a small finite attempt cap.', NOW(), NOW()),
    ('bp_team_lead_neon', 'team-lead-neon', '', 'agy|antigravity*', '', 10, TRUE, '## team-lead-neon: dispatch through WorkFort only (Antigravity runtime)

- Never invoke Antigravity''s internal subagents (`invoke_subagent`, `swarm`, `run_workflow`).
- Dispatch every coding or CI task to Opus workers through WorkFort: create or advance the Flow work item (`flow`), which schedules the worker via `nexus`.
- Track progress through Flow and Sharkfin, never by spawning local helpers.', NOW(), NOW());
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS base_prompts;
-- +goose StatementEnd
