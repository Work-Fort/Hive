-- Handoff notes are bound to what their agent may see (workfort.hive.v1
-- agent_api.proto, "Handoff notes").
--
-- agent_authz.authz_generation counts the changes that take something away
-- from an agent. It only goes up and outlives the notes. Triggers advance it in
-- the transaction of the change, whichever code path or Hive version makes it,
-- and the same step removes the notes and writer proofs of the agent. Where it
-- is not certain whom a change affects, it advances for every agent.
--
-- agent_handoffs holds only verified notes: its CHECKs refuse the writes of a
-- Hive from before this migration, and it never has a row that such a Hive must
-- not serve. Notes without a proof, older ones included, are kept apart in
-- agent_handoffs_unverified. No version of Hive returns those, and nothing
-- marks them as verified later.
--
-- handoff_context_refs holds SHA-256 hashes, never the writer proofs themselves.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_authz (
    agent_id         TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    authz_generation BIGINT NOT NULL DEFAULT 1
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE handoff_context_refs (
    ref_hash         TEXT PRIMARY KEY,
    agent_id         TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    source_session   TEXT NOT NULL,
    authz_generation BIGINT NOT NULL,
    created_at       TEXT NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_handoff_context_refs_agent ON handoff_context_refs(agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE agent_handoffs_unverified (
    agent_id   TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    content    TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE handoff_settings (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    require_proof BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at    TEXT,
    updated_by    TEXT NOT NULL DEFAULT ''
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO handoff_settings (id) VALUES (1);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO agent_handoffs_unverified (agent_id, content, updated_at)
SELECT agent_id, content, updated_at FROM agent_handoffs;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM agent_handoffs;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_handoffs ADD COLUMN verified BOOLEAN NOT NULL DEFAULT FALSE CHECK (verified);
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_handoffs ADD COLUMN verified_generation BIGINT NOT NULL DEFAULT 0 CHECK (verified_generation > 0);
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_handoffs ADD COLUMN note_version TEXT NOT NULL DEFAULT '' CHECK (note_version <> '');
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_agent_authz_ins AFTER INSERT ON agents
BEGIN
    INSERT OR IGNORE INTO agent_authz (agent_id) VALUES (NEW.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO agent_authz (agent_id) SELECT id FROM agents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_authz_monotonic BEFORE UPDATE OF authz_generation ON agent_authz
WHEN NEW.authz_generation <= OLD.authz_generation
BEGIN
    SELECT RAISE(ABORT, 'authz_generation only goes up');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_authz_advanced AFTER UPDATE OF authz_generation ON agent_authz
BEGIN
    DELETE FROM agent_handoffs WHERE agent_id = NEW.agent_id;
    DELETE FROM agent_handoffs_unverified WHERE agent_id = NEW.agent_id;
    DELETE FROM handoff_context_refs WHERE agent_id = NEW.agent_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_handoffs_unverified_used_ins AFTER INSERT ON agent_handoffs_unverified
BEGIN
    SELECT RAISE(ABORT, 'agent is being removed') WHERE EXISTS (SELECT 1 FROM agents WHERE id = NEW.agent_id AND cleanup_fence <> '');
    UPDATE agents SET ever_used = TRUE WHERE id = NEW.agent_id AND NOT ever_used;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agents AFTER UPDATE OF name, team_id, project, assigned_role, current_project, enabled ON agents
WHEN (OLD.enabled AND NOT NEW.enabled) OR NEW.team_id IS NOT OLD.team_id OR NEW.name IS NOT OLD.name
    OR (OLD.project IS NOT NULL AND NEW.project IS NOT OLD.project)
    OR (OLD.assigned_role IS NOT NULL AND NEW.assigned_role IS NOT OLD.assigned_role)
    OR (OLD.current_project IS NOT NULL AND NEW.current_project IS NOT OLD.current_project)
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_roles_del AFTER DELETE ON agent_roles
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.agent_id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_roles_upd AFTER UPDATE OF agent_id, role_id ON agent_roles
WHEN NEW.agent_id IS NOT OLD.agent_id OR NEW.role_id IS NOT OLD.role_id
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.agent_id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_permissions_del AFTER DELETE ON agent_permissions
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.agent_id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_project_leads_del AFTER DELETE ON project_leads
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.agent_id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_team_members_del AFTER DELETE ON team_members
WHEN OLD.kind = 'agent'
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.principal);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_api_keys_upd AFTER UPDATE OF scopes, revoked_at ON api_keys
WHEN NEW.scopes IS NOT OLD.scopes OR (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL)
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT id FROM agents WHERE id = OLD.principal OR name = OLD.principal);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_api_keys_del AFTER DELETE ON api_keys
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT id FROM agents WHERE id = OLD.principal OR name = OLD.principal);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_roles AFTER UPDATE OF name, parent_id ON roles
WHEN NEW.name IS NOT OLD.name OR (OLD.parent_id IS NOT NULL AND NEW.parent_id IS NOT OLD.parent_id)
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_teams AFTER UPDATE OF name, slug, deleted_at ON teams
WHEN NEW.name IS NOT OLD.name OR NEW.slug IS NOT OLD.slug OR (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL)
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_teams_memory AFTER UPDATE OF memory ON teams
WHEN NEW.memory = 'disabled' AND OLD.memory <> 'disabled'
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT id FROM agents WHERE team_id = OLD.id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_projects_team AFTER UPDATE OF team_id ON projects
WHEN NEW.team_id IS NOT OLD.team_id
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_projects_upd AFTER UPDATE OF name, memory ON projects
WHEN NEW.name IS NOT OLD.name OR (NEW.memory = 'disabled' AND OLD.memory <> 'disabled')
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT id FROM agents WHERE project = OLD.name OR current_project = OLD.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_projects_del AFTER DELETE ON projects
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT id FROM agents WHERE project = OLD.name OR current_project = OLD.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_rules_del AFTER DELETE ON policy_rules
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_rules_upd AFTER UPDATE OF team, principals_json, capabilities_json ON policy_rules
WHEN NEW.team IS NOT OLD.team OR NEW.principals_json IS NOT OLD.principals_json OR NEW.capabilities_json IS NOT OLD.capabilities_json
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_group_members_del AFTER DELETE ON policy_group_members
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_bundles_del AFTER DELETE ON policy_bundles
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_bundles_upd AFTER UPDATE OF grants_json ON policy_bundles
WHEN NEW.grants_json IS NOT OLD.grants_json
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_assignments_del AFTER DELETE ON policy_bundle_assignments
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_assignments_upd AFTER UPDATE OF bundle, target, scope_json ON policy_bundle_assignments
WHEN NEW.bundle IS NOT OLD.bundle OR NEW.target IS NOT OLD.target OR NEW.scope_json IS NOT OLD.scope_json
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- An agent's own memory is loaded for that agent only.
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_own_del AFTER DELETE ON documents
WHEN OLD.kind = 'memory'
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id IN (SELECT OLD.agent_id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_shared_del AFTER DELETE ON documents
WHEN OLD.kind <> 'memory'
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_moved AFTER UPDATE OF kind, role_id, agent_id, team_id, project_id ON documents
WHEN NEW.kind IS NOT OLD.kind OR NEW.role_id IS NOT OLD.role_id OR NEW.agent_id IS NOT OLD.agent_id OR NEW.team_id IS NOT OLD.team_id OR NEW.project_id IS NOT OLD.project_id
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_org_upd AFTER UPDATE OF title, content, load_mode ON documents
WHEN OLD.kind = 'org_memory' AND (NEW.title IS NOT OLD.title OR NEW.content IS NOT OLD.content OR NEW.load_mode IS NOT OLD.load_mode)
BEGIN
    UPDATE agent_authz SET authz_generation = authz_generation + 1;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_roles_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_roles_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_permissions_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_project_leads_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_team_members_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_api_keys_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_api_keys_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_teams;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_teams_memory;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_projects_team;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_projects_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_projects_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_rules_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_rules_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_group_members_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_bundles_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_bundles_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_assignments_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_assignments_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_own_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_shared_del;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_moved;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_org_upd;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_agent_authz_ins;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_authz_monotonic;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_authz_advanced;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_handoffs_unverified_used_ins;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_handoffs DROP COLUMN note_version;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_handoffs DROP COLUMN verified_generation;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agent_handoffs DROP COLUMN verified;
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO agent_handoffs (agent_id, content, updated_at)
SELECT agent_id, content, updated_at FROM agent_handoffs_unverified u
WHERE NOT EXISTS (SELECT 1 FROM agent_handoffs h WHERE h.agent_id = u.agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE handoff_settings;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE agent_handoffs_unverified;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE handoff_context_refs;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE agent_authz;
-- +goose StatementEnd
