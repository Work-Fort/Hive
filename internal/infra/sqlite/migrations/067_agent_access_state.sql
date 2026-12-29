-- Whether an agent may act at all (workfort.hive.v1 agent_api.proto, "Agent
-- access"). It is separate from the switch (migration 019), the lease and the
-- scheduling: none of them changes access_state, and it changes none of them.
--
-- Disabling advances the agent's authorization generation in the same
-- transaction, which removes its notes and writer proofs (migration 066). The
-- row of agents is locked before the one of agent_authz, as everywhere.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN access_state TEXT NOT NULL DEFAULT 'active' CHECK (access_state IN ('active', 'disabled'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN access_reason TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN access_changed_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN access_changed_at TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_access AFTER UPDATE OF access_state ON agents
WHEN OLD.access_state = 'active' AND NEW.access_state = 'disabled'
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_access;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN access_changed_at;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN access_changed_by;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN access_reason;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN access_state;
-- +goose StatementEnd
