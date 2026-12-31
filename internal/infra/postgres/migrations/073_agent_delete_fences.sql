-- Deleting an agent also deletes its Nexus VM and retires its credentials. The
-- fence is stored before the first of those calls and keeps their exact targets,
-- so that a retry never looks them up again. It goes with the agent.
--
-- drive_ids are the drives whose credential is retired; no drive is deleted.
-- agents.cleanup_fence (migration 061) is set too and refuses new uses of the
-- agent. The triggers here refuse what would start or stop its VM.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_delete_fences (
    agent_id       TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    node_url       TEXT NOT NULL DEFAULT '',
    nexus_vm_id    TEXT NOT NULL DEFAULT '',
    enrollment_ids TEXT NOT NULL DEFAULT '[]',
    drive_ids      TEXT NOT NULL DEFAULT '[]',
    requested_by   TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION delete_fence_refuse_lock() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- Waits for a fence being set, which is visible afterwards.
    PERFORM 1 FROM agents WHERE id = NEW.agent_id FOR KEY SHARE;
    IF EXISTS (SELECT 1 FROM agent_delete_fences WHERE agent_id = NEW.agent_id) THEN
        RAISE EXCEPTION 'agent is being removed';
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION delete_fence_refuse_switch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_delete_fences WHERE agent_id = NEW.id) THEN
        RAISE EXCEPTION 'agent is being removed';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delete_fence_locks AFTER INSERT OR UPDATE ON agent_replacement_locks
FOR EACH ROW EXECUTE FUNCTION delete_fence_refuse_lock();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delete_fence_switch BEFORE UPDATE OF enabled, switch_step ON agents
FOR EACH ROW EXECUTE FUNCTION delete_fence_refuse_switch();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER delete_fence_switch ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER delete_fence_locks ON agent_replacement_locks;
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION delete_fence_refuse_switch();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION delete_fence_refuse_lock();
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE agents SET cleanup_fence = '' WHERE cleanup_fence LIKE 'delete:%';
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE agent_delete_fences;
-- +goose StatementEnd
