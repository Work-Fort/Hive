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
ALTER TABLE projects ADD COLUMN revision BIGINT NOT NULL DEFAULT 1;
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
ALTER TABLE agents ADD COLUMN revision BIGINT NOT NULL DEFAULT 1;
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
ALTER TABLE roles ADD COLUMN revision BIGINT NOT NULL DEFAULT 1;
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
    create_revision BIGINT NOT NULL DEFAULT 0,
    plan_id         TEXT NOT NULL DEFAULT '',
    run_id          TEXT NOT NULL DEFAULT '',
    step_id         TEXT NOT NULL DEFAULT '',
    response        TEXT NOT NULL DEFAULT '',
    lease_until     BIGINT NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL,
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
    create_revision BIGINT NOT NULL DEFAULT 0,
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
CREATE FUNCTION prov_bump_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.revision := OLD.revision + 1;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_revision BEFORE UPDATE OF name, team_id, model, runtime, lead_id, nexus_vm_id, tool_set, project, assigned_role, current_workflow_id, lease_expires_at, enabled, switch_step ON agents FOR EACH ROW
WHEN (NEW.name IS DISTINCT FROM OLD.name OR NEW.team_id IS DISTINCT FROM OLD.team_id OR NEW.model IS DISTINCT FROM OLD.model OR NEW.runtime IS DISTINCT FROM OLD.runtime OR NEW.lead_id IS DISTINCT FROM OLD.lead_id OR NEW.nexus_vm_id IS DISTINCT FROM OLD.nexus_vm_id OR NEW.tool_set IS DISTINCT FROM OLD.tool_set OR NEW.project IS DISTINCT FROM OLD.project OR NEW.assigned_role IS DISTINCT FROM OLD.assigned_role OR NEW.current_workflow_id IS DISTINCT FROM OLD.current_workflow_id OR NEW.lease_expires_at IS DISTINCT FROM OLD.lease_expires_at OR NEW.enabled IS DISTINCT FROM OLD.enabled OR NEW.switch_step IS DISTINCT FROM OLD.switch_step)
EXECUTE FUNCTION prov_bump_revision();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_projects_revision BEFORE UPDATE OF name, team_id, memory, sharkfin_handle ON projects FOR EACH ROW
WHEN (NEW.name IS DISTINCT FROM OLD.name OR NEW.team_id IS DISTINCT FROM OLD.team_id OR NEW.memory IS DISTINCT FROM OLD.memory OR NEW.sharkfin_handle IS DISTINCT FROM OLD.sharkfin_handle)
EXECUTE FUNCTION prov_bump_revision();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_roles_revision BEFORE UPDATE OF name, parent_id, owner_team_id, lock_mode ON roles FOR EACH ROW
WHEN (NEW.name IS DISTINCT FROM OLD.name OR NEW.parent_id IS DISTINCT FROM OLD.parent_id OR NEW.owner_team_id IS DISTINCT FROM OLD.owner_team_id OR NEW.lock_mode IS DISTINCT FROM OLD.lock_mode)
EXECUTE FUNCTION prov_bump_revision();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_mark_agent_used(aid TEXT) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    -- The update waits for a cleanup in progress; its fence is visible afterwards.
    UPDATE agents SET ever_used = TRUE WHERE id = aid AND NOT ever_used;
    IF EXISTS (SELECT 1 FROM agents WHERE id = aid AND cleanup_fence <> '') THEN
        RAISE EXCEPTION 'agent is being removed';
    END IF;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_use_agent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM prov_mark_agent_used(NEW.agent_id);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_agent_row_used() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM prov_mark_agent_used(NEW.id);
    UPDATE projects SET ever_used = TRUE WHERE name = NEW.current_project AND NOT ever_used;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_agent_lead() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM agents WHERE id = NEW.lead_id FOR SHARE;
    IF EXISTS (SELECT 1 FROM agents WHERE id = NEW.lead_id AND cleanup_fence <> '') THEN
        RAISE EXCEPTION 'agent is being removed';
    END IF;
    INSERT INTO provisioning_links (target_kind, target_id, agent_id) VALUES ('agent', NEW.lead_id, NEW.id) ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_agent_project() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO provisioning_links (target_kind, target_id, agent_id)
    SELECT 'project', id, NEW.id FROM projects WHERE name = NEW.project ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_document_project() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE projects SET ever_used = TRUE WHERE id = NEW.project_id AND NOT ever_used;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION prov_agent_part_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        UPDATE agents SET revision = revision + 1 WHERE id = OLD.agent_id;
    ELSE
        UPDATE agents SET revision = revision + 1 WHERE id = NEW.agent_id;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_used AFTER INSERT OR UPDATE OF nexus_vm_id, assigned_role, current_workflow_id, lease_expires_at ON agents FOR EACH ROW
WHEN (NEW.nexus_vm_id IS NOT NULL OR NEW.assigned_role IS NOT NULL OR NEW.current_workflow_id IS NOT NULL OR NEW.lease_expires_at IS NOT NULL)
EXECUTE FUNCTION prov_agent_row_used();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_lead AFTER INSERT OR UPDATE OF lead_id ON agents FOR EACH ROW
WHEN (NEW.lead_id IS NOT NULL)
EXECUTE FUNCTION prov_agent_lead();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agents_project AFTER INSERT OR UPDATE OF project ON agents FOR EACH ROW
WHEN (NEW.project IS NOT NULL)
EXECUTE FUNCTION prov_agent_project();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_documents_used AFTER INSERT OR UPDATE OF agent_id ON documents FOR EACH ROW
WHEN (NEW.agent_id IS NOT NULL)
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_handoffs_used AFTER INSERT ON agent_handoffs FOR EACH ROW
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_replacements_used AFTER INSERT ON agent_replacements FOR EACH ROW
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_tasks_used AFTER INSERT OR UPDATE OF agent_id ON tasks FOR EACH ROW
WHEN (NEW.agent_id IS NOT NULL)
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_loaded_sets_used AFTER INSERT ON agent_loaded_sets FOR EACH ROW
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profile_revisions_used AFTER INSERT OR UPDATE OF applied_profile_revision, applied_at ON agent_profile_revisions FOR EACH ROW
WHEN (NEW.applied_profile_revision IS NOT NULL OR NEW.applied_at <> '')
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_documents_project AFTER INSERT OR UPDATE OF project_id ON documents FOR EACH ROW
WHEN (NEW.project_id IS NOT NULL)
EXECUTE FUNCTION prov_document_project();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_roles_revision AFTER INSERT OR UPDATE OR DELETE ON agent_roles FOR EACH ROW
EXECUTE FUNCTION prov_agent_part_changed();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_wake_specs_revision AFTER INSERT OR UPDATE OR DELETE ON agent_wake_specs FOR EACH ROW
EXECUTE FUNCTION prov_agent_part_changed();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_profiles_revision AFTER INSERT OR UPDATE OR DELETE ON agent_profiles FOR EACH ROW
EXECUTE FUNCTION prov_agent_part_changed();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_permissions_revision AFTER INSERT OR UPDATE OR DELETE ON agent_permissions FOR EACH ROW
EXECUTE FUNCTION prov_agent_part_changed();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER prov_agents_revision ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_projects_revision ON projects;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_roles_revision ON roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_used ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_lead ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agents_project ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_documents_used ON documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_handoffs_used ON agent_handoffs;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_replacements_used ON agent_replacements;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_tasks_used ON tasks;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_loaded_sets_used ON agent_loaded_sets;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profile_revisions_used ON agent_profile_revisions;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_documents_project ON documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_roles_revision ON agent_roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_wake_specs_revision ON agent_wake_specs;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_profiles_revision ON agent_profiles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_permissions_revision ON agent_permissions;
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_bump_revision();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_mark_agent_used(TEXT);
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_use_agent();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_agent_row_used();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_agent_lead();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_agent_project();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_document_project();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION prov_agent_part_changed();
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
