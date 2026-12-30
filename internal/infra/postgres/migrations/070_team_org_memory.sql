-- Whether the agents of a team get organization memory (workfort.hive.v1
-- team_api.proto, "Organization memory"): 'full' (the default, as before) or
-- 'none'. Any other value counts as 'none'.
--
-- restricted_agent_ids has the IDs of deleted agents whose primary team wasn't
-- 'full'. Credentials of a deleted agent may still work, so creating its ID
-- again in another team would lift the restriction. Creating it removes the row.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN org_memory TEXT NOT NULL DEFAULT 'full';
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE restricted_agent_ids (
    agent_id    TEXT PRIMARY KEY,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- +goose StatementEnd
-- Restricting a team takes organization memory away from its agents, so their
-- handoff notes go too, as for the other changes of migration 066.
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_teams_org_memory AFTER UPDATE OF org_memory ON teams FOR EACH ROW
WHEN (NEW.org_memory <> 'full' AND OLD.org_memory = 'full')
EXECUTE FUNCTION handoff_revoke_team();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_teams_org_memory ON teams;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE restricted_agent_ids;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN org_memory;
-- +goose StatementEnd
