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
    created_at     TIMESTAMP NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delete_fence_locks_ins AFTER INSERT ON agent_replacement_locks
WHEN EXISTS (SELECT 1 FROM agent_delete_fences WHERE agent_id = NEW.agent_id)
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delete_fence_locks_upd AFTER UPDATE ON agent_replacement_locks
WHEN EXISTS (SELECT 1 FROM agent_delete_fences WHERE agent_id = NEW.agent_id)
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER delete_fence_switch BEFORE UPDATE OF enabled, switch_step ON agents
WHEN EXISTS (SELECT 1 FROM agent_delete_fences WHERE agent_id = NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed');
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER delete_fence_switch;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER delete_fence_locks_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER delete_fence_locks_ins;
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE agents SET cleanup_fence = '' WHERE cleanup_fence LIKE 'delete:%';
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE agent_delete_fences;
-- +goose StatementEnd
