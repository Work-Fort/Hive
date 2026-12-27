-- Delegated, idempotent provisioning of projects, roles, agents and their
-- runtimes, and conditional cleanup of what a run created.
--
-- revision counts changes and ever_used is set by the first use; neither ever
-- goes back. Triggers maintain them so that every write path counts, and refuse
-- a new use of an agent that a cleanup has fenced (cleanup_fence is the ID of
-- the cleanup operation). provisioned_by is the operation that created the row.
-- Whatever existed before this migration counts as used.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE projects ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects ADD COLUMN ever_used BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects ADD COLUMN provisioned_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE projects SET ever_used = TRUE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN ever_used BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN provisioned_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE agents SET ever_used = TRUE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN cleanup_fence TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE roles ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects ADD COLUMN sharkfin_handle TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_projects_sharkfin_handle ON projects(sharkfin_handle) WHERE sharkfin_handle IS NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE project_handle_holders (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    PRIMARY KEY (project_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE provisioning_operations (
    id              TEXT PRIMARY KEY,
    caller          TEXT NOT NULL,
    actor_issuer    TEXT NOT NULL,
    actor_subject   TEXT NOT NULL,
    team_id         TEXT NOT NULL,
    operation       TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    request_hash    TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('running', 'done')),
    resource_id     TEXT NOT NULL,
    create_revision INTEGER NOT NULL DEFAULT 0,
    plan_id         TEXT NOT NULL DEFAULT '',
    run_id          TEXT NOT NULL DEFAULT '',
    step_id         TEXT NOT NULL DEFAULT '',
    response        TEXT NOT NULL DEFAULT '',
    lease_until     INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE (caller, actor_issuer, actor_subject, team_id, operation, idempotency_key)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_provisioning_operations_resource ON provisioning_operations(resource_id, operation);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE provisioning_drives (
    operation_id    TEXT NOT NULL REFERENCES provisioning_operations(id) ON DELETE CASCADE,
    role            TEXT NOT NULL,
    agent_id        TEXT NOT NULL,
    child_key       TEXT NOT NULL,
    node_url        TEXT NOT NULL,
    name            TEXT NOT NULL,
    size            TEXT NOT NULL,
    mount_path      TEXT NOT NULL,
    drive_id        TEXT NOT NULL DEFAULT '',
    create_revision INTEGER NOT NULL DEFAULT 0,
    state           TEXT NOT NULL CHECK (state IN ('reserved', 'created', 'removed', 'retained')),
    retained_reason TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (operation_id, role)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_provisioning_drives_agent ON provisioning_drives(agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
-- Which agents ever belonged to a project or reported to an agent. Only the
-- conditional cleanup of an agent of the same run takes a row back.
CREATE TABLE provisioning_links (
    target_kind TEXT NOT NULL CHECK (target_kind IN ('project', 'agent')),
    target_id   TEXT NOT NULL,
    agent_id    TEXT NOT NULL,
    PRIMARY KEY (target_kind, target_id, agent_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_revision AFTER UPDATE OF name, team_id, model, runtime, lead_id, nexus_vm_id, tool_set, project, assigned_role, current_workflow_id, lease_expires_at, enabled, switch_step ON agents
WHEN NEW.name IS NOT OLD.name OR NEW.team_id IS NOT OLD.team_id OR NEW.model IS NOT OLD.model OR NEW.runtime IS NOT OLD.runtime OR NEW.lead_id IS NOT OLD.lead_id OR NEW.nexus_vm_id IS NOT OLD.nexus_vm_id OR NEW.tool_set IS NOT OLD.tool_set OR NEW.project IS NOT OLD.project OR NEW.assigned_role IS NOT OLD.assigned_role OR NEW.current_workflow_id IS NOT OLD.current_workflow_id OR NEW.lease_expires_at IS NOT OLD.lease_expires_at OR NEW.enabled IS NOT OLD.enabled OR NEW.switch_step IS NOT OLD.switch_step
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_projects_revision AFTER UPDATE OF name, team_id, memory, sharkfin_handle ON projects
WHEN NEW.name IS NOT OLD.name OR NEW.team_id IS NOT OLD.team_id OR NEW.memory IS NOT OLD.memory OR NEW.sharkfin_handle IS NOT OLD.sharkfin_handle
BEGIN
    UPDATE projects SET revision = revision + 1 WHERE id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_roles_revision AFTER UPDATE OF name, parent_id, owner_team_id, lock_mode ON roles
WHEN NEW.name IS NOT OLD.name OR NEW.parent_id IS NOT OLD.parent_id OR NEW.owner_team_id IS NOT OLD.owner_team_id OR NEW.lock_mode IS NOT OLD.lock_mode
BEGIN
    UPDATE roles SET revision = revision + 1 WHERE id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_used_ins AFTER INSERT ON agents
WHEN NEW.nexus_vm_id IS NOT NULL OR NEW.assigned_role IS NOT NULL OR NEW.current_workflow_id IS NOT NULL OR NEW.lease_expires_at IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.id AND NOT ever_used;
    UPDATE projects SET ever_used = TRUE WHERE name = NEW.current_project AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_used_upd AFTER UPDATE OF nexus_vm_id, assigned_role, current_workflow_id, lease_expires_at ON agents
WHEN NEW.nexus_vm_id IS NOT NULL OR NEW.assigned_role IS NOT NULL OR NEW.current_workflow_id IS NOT NULL OR NEW.lease_expires_at IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.id AND NOT ever_used;
    UPDATE projects SET ever_used = TRUE WHERE name = NEW.current_project AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_lead_ins AFTER INSERT ON agents WHEN NEW.lead_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.lead_id AND cleanup_fence <> '');
    INSERT OR IGNORE INTO provisioning_links (target_kind, target_id, agent_id) VALUES ('agent', NEW.lead_id, NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_lead_upd AFTER UPDATE OF lead_id ON agents WHEN NEW.lead_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.lead_id AND cleanup_fence <> '');
    INSERT OR IGNORE INTO provisioning_links (target_kind, target_id, agent_id) VALUES ('agent', NEW.lead_id, NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_project_ins AFTER INSERT ON agents WHEN NEW.project IS NOT NULL
BEGIN
    INSERT OR IGNORE INTO provisioning_links (target_kind, target_id, agent_id) SELECT 'project', id, NEW.id FROM projects WHERE name = NEW.project;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_project_upd AFTER UPDATE OF project ON agents WHEN NEW.project IS NOT NULL
BEGIN
    INSERT OR IGNORE INTO provisioning_links (target_kind, target_id, agent_id) SELECT 'project', id, NEW.id FROM projects WHERE name = NEW.project;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_documents_used_ins AFTER INSERT ON documents WHEN NEW.agent_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_documents_used_upd AFTER UPDATE OF agent_id ON documents WHEN NEW.agent_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_handoffs_used_ins AFTER INSERT ON agent_handoffs WHEN TRUE
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_replacements_used_ins AFTER INSERT ON agent_replacements WHEN TRUE
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_tasks_used_ins AFTER INSERT ON tasks WHEN NEW.agent_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_tasks_used_upd AFTER UPDATE OF agent_id ON tasks WHEN NEW.agent_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_loaded_sets_used_ins AFTER INSERT ON agent_loaded_sets WHEN TRUE
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profile_revisions_used_ins AFTER INSERT ON agent_profile_revisions WHEN NEW.applied_profile_revision IS NOT NULL OR NEW.applied_at <> ''
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profile_revisions_used_upd AFTER UPDATE OF applied_profile_revision, applied_at ON agent_profile_revisions WHEN NEW.applied_profile_revision IS NOT NULL OR NEW.applied_at <> ''
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_documents_project_ins AFTER INSERT ON documents WHEN NEW.project_id IS NOT NULL
BEGIN
    UPDATE projects SET ever_used = TRUE WHERE id = NEW.project_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_documents_project_upd AFTER UPDATE OF project_id ON documents WHEN NEW.project_id IS NOT NULL
BEGIN
    UPDATE projects SET ever_used = TRUE WHERE id = NEW.project_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_roles_revision_ins AFTER INSERT ON agent_roles
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_roles_revision_upd AFTER UPDATE ON agent_roles
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_roles_revision_del AFTER DELETE ON agent_roles
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = OLD.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_wake_specs_revision_ins AFTER INSERT ON agent_wake_specs
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_wake_specs_revision_upd AFTER UPDATE ON agent_wake_specs
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_wake_specs_revision_del AFTER DELETE ON agent_wake_specs
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = OLD.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profiles_revision_ins AFTER INSERT ON agent_profiles
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profiles_revision_upd AFTER UPDATE ON agent_profiles
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profiles_revision_del AFTER DELETE ON agent_profiles
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = OLD.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_permissions_revision_ins AFTER INSERT ON agent_permissions
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_permissions_revision_upd AFTER UPDATE ON agent_permissions
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_permissions_revision_del AFTER DELETE ON agent_permissions
BEGIN
    UPDATE agents SET revision = revision + 1 WHERE id = OLD.agent_id;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER prov_agents_revision;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_projects_revision;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_roles_revision;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_used_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_lead_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_lead_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_project_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_project_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_documents_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_documents_used_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_handoffs_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_replacements_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_tasks_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_tasks_used_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_loaded_sets_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profile_revisions_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profile_revisions_used_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_documents_project_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_documents_project_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_roles_revision_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_roles_revision_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_roles_revision_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_wake_specs_revision_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_wake_specs_revision_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_wake_specs_revision_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profiles_revision_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profiles_revision_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profiles_revision_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_permissions_revision_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_permissions_revision_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_permissions_revision_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE provisioning_links;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE provisioning_drives;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE provisioning_operations;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE project_handle_holders;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX idx_projects_sharkfin_handle;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN sharkfin_handle;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE roles DROP COLUMN revision;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN cleanup_fence;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN provisioned_by;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN ever_used;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN revision;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN provisioned_by;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN ever_used;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN revision;
-- +goose StatementEnd
