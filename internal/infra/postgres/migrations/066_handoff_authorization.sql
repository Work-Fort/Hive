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
    created_at       TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_handoff_context_refs_agent ON handoff_context_refs(agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE agent_handoffs_unverified (
    agent_id   TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    content    TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE handoff_settings (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    require_proof BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at    TIMESTAMPTZ,
    updated_by    TEXT NOT NULL DEFAULT ''
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO handoff_settings (id) VALUES (1);
-- +goose StatementEnd
-- +goose StatementBegin
LOCK TABLE agent_handoffs IN ACCESS EXCLUSIVE MODE;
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
CREATE FUNCTION handoff_agent_authz() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO agent_authz (agent_id) VALUES (NEW.id) ON CONFLICT (agent_id) DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_agent_authz_ins AFTER INSERT ON agents FOR EACH ROW EXECUTE FUNCTION handoff_agent_authz();
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO agent_authz (agent_id) SELECT id FROM agents;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_authz_monotonic() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'authz_generation only goes up';
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_authz_monotonic BEFORE UPDATE OF authz_generation ON agent_authz FOR EACH ROW
WHEN (NEW.authz_generation <= OLD.authz_generation)
EXECUTE FUNCTION handoff_authz_monotonic();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_authz_advanced() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM agent_handoffs WHERE agent_id = NEW.agent_id;
    DELETE FROM agent_handoffs_unverified WHERE agent_id = NEW.agent_id;
    DELETE FROM handoff_context_refs WHERE agent_id = NEW.agent_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_authz_advanced AFTER UPDATE OF authz_generation ON agent_authz FOR EACH ROW
EXECUTE FUNCTION handoff_authz_advanced();
-- +goose StatementEnd
-- A Hive from before this migration deletes notes without naming a version. The
-- delete of a note must name it in hive.handoff_version, which lasts for one
-- transaction; deletes by triggers and foreign keys (depth > 0) need not.
-- +goose StatementBegin
CREATE FUNCTION handoff_delete_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('hive.handoff_version', TRUE) IS DISTINCT FROM OLD.note_version THEN
        RAISE EXCEPTION 'a verified handoff is only deleted by its exact version';
    END IF;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_delete_guard BEFORE DELETE ON agent_handoffs FOR EACH ROW
WHEN (pg_trigger_depth() = 0)
EXECUTE FUNCTION handoff_delete_guard();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prov_agent_handoffs_unverified_used AFTER INSERT ON agent_handoffs_unverified FOR EACH ROW
EXECUTE FUNCTION prov_use_agent();
-- +goose StatementEnd
-- Rows are locked in one order, so that concurrent changes don't deadlock. A
-- transaction that also locks a row of agents does that first.
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke(ids TEXT[]) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM agent_authz WHERE agent_id = ANY (ids) ORDER BY agent_id FOR UPDATE;
    UPDATE agent_authz SET authz_generation = authz_generation + 1 WHERE agent_id = ANY (ids);
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_agent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT OLD.id));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_agent_id() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT OLD.agent_id));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_member() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT OLD.principal));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_key_principal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT id FROM agents WHERE id = OLD.principal OR name = OLD.principal));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_all() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT agent_id FROM agent_authz));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- For statements that delete many rows: one step for all of them, because each
-- step locks every agent.
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_all_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM gone) THEN
        PERFORM handoff_revoke(ARRAY(SELECT agent_id FROM agent_authz));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_documents() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM gone WHERE kind <> 'memory') THEN
        PERFORM handoff_revoke(ARRAY(SELECT agent_id FROM agent_authz));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_team() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT id FROM agents WHERE team_id = OLD.id));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION handoff_revoke_project() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM handoff_revoke(ARRAY(SELECT id FROM agents WHERE project = OLD.name OR current_project = OLD.name));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agents AFTER UPDATE OF name, team_id, project, assigned_role, current_project, enabled ON agents FOR EACH ROW
WHEN ((OLD.enabled AND NOT NEW.enabled) OR NEW.team_id IS DISTINCT FROM OLD.team_id OR NEW.name IS DISTINCT FROM OLD.name
    OR (OLD.project IS NOT NULL AND NEW.project IS DISTINCT FROM OLD.project)
    OR (OLD.assigned_role IS NOT NULL AND NEW.assigned_role IS DISTINCT FROM OLD.assigned_role)
    OR (OLD.current_project IS NOT NULL AND NEW.current_project IS DISTINCT FROM OLD.current_project))
EXECUTE FUNCTION handoff_revoke_agent();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_roles_del AFTER DELETE ON agent_roles FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_agent_id();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_roles_upd AFTER UPDATE OF agent_id, role_id ON agent_roles FOR EACH ROW
WHEN (NEW.agent_id IS DISTINCT FROM OLD.agent_id OR NEW.role_id IS DISTINCT FROM OLD.role_id)
EXECUTE FUNCTION handoff_revoke_agent_id();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_agent_permissions_del AFTER DELETE ON agent_permissions FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_agent_id();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_project_leads_del AFTER DELETE ON project_leads FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_agent_id();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_team_members_del AFTER DELETE ON team_members FOR EACH ROW
WHEN (OLD.kind = 'agent')
EXECUTE FUNCTION handoff_revoke_member();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_api_keys_upd AFTER UPDATE OF scopes, revoked_at ON api_keys FOR EACH ROW
WHEN (NEW.scopes IS DISTINCT FROM OLD.scopes OR (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL))
EXECUTE FUNCTION handoff_revoke_key_principal();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_api_keys_del AFTER DELETE ON api_keys FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_key_principal();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_roles AFTER UPDATE OF name, parent_id ON roles FOR EACH ROW
WHEN (NEW.name IS DISTINCT FROM OLD.name OR (OLD.parent_id IS NOT NULL AND NEW.parent_id IS DISTINCT FROM OLD.parent_id))
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_teams AFTER UPDATE OF name, slug, deleted_at ON teams FOR EACH ROW
WHEN (NEW.name IS DISTINCT FROM OLD.name OR NEW.slug IS DISTINCT FROM OLD.slug OR (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL))
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_teams_memory AFTER UPDATE OF memory ON teams FOR EACH ROW
WHEN (NEW.memory = 'disabled' AND OLD.memory <> 'disabled')
EXECUTE FUNCTION handoff_revoke_team();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_projects_team AFTER UPDATE OF team_id ON projects FOR EACH ROW
WHEN (NEW.team_id IS DISTINCT FROM OLD.team_id)
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_projects_upd AFTER UPDATE OF name, memory ON projects FOR EACH ROW
WHEN (NEW.name IS DISTINCT FROM OLD.name OR (NEW.memory = 'disabled' AND OLD.memory <> 'disabled'))
EXECUTE FUNCTION handoff_revoke_project();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_projects_del AFTER DELETE ON projects FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_project();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_rules_del AFTER DELETE ON policy_rules REFERENCING OLD TABLE AS gone FOR EACH STATEMENT
EXECUTE FUNCTION handoff_revoke_all_once();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_rules_upd AFTER UPDATE OF team, principals_json, capabilities_json ON policy_rules FOR EACH ROW
WHEN (NEW.team IS DISTINCT FROM OLD.team OR NEW.principals_json IS DISTINCT FROM OLD.principals_json OR NEW.capabilities_json IS DISTINCT FROM OLD.capabilities_json)
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_group_members_del AFTER DELETE ON policy_group_members REFERENCING OLD TABLE AS gone FOR EACH STATEMENT
EXECUTE FUNCTION handoff_revoke_all_once();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_bundles_del AFTER DELETE ON policy_bundles FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_bundles_upd AFTER UPDATE OF grants_json ON policy_bundles FOR EACH ROW
WHEN (NEW.grants_json IS DISTINCT FROM OLD.grants_json)
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_assignments_del AFTER DELETE ON policy_bundle_assignments FOR EACH ROW
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_policy_assignments_upd AFTER UPDATE OF bundle, target, scope_json ON policy_bundle_assignments FOR EACH ROW
WHEN (NEW.bundle IS DISTINCT FROM OLD.bundle OR NEW.target IS DISTINCT FROM OLD.target OR NEW.scope_json IS DISTINCT FROM OLD.scope_json)
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- An agent's own memory is loaded for that agent only.
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_own_del AFTER DELETE ON documents FOR EACH ROW
WHEN (OLD.kind = 'memory')
EXECUTE FUNCTION handoff_revoke_agent_id();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_shared_del AFTER DELETE ON documents REFERENCING OLD TABLE AS gone FOR EACH STATEMENT
EXECUTE FUNCTION handoff_revoke_documents();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_moved AFTER UPDATE OF kind, role_id, agent_id, team_id, project_id ON documents FOR EACH ROW
WHEN (NEW.kind IS DISTINCT FROM OLD.kind OR NEW.role_id IS DISTINCT FROM OLD.role_id OR NEW.agent_id IS DISTINCT FROM OLD.agent_id OR NEW.team_id IS DISTINCT FROM OLD.team_id OR NEW.project_id IS DISTINCT FROM OLD.project_id)
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER handoff_revoke_documents_org_upd AFTER UPDATE OF title, content, load_mode ON documents FOR EACH ROW
WHEN (OLD.kind = 'org_memory' AND (NEW.title IS DISTINCT FROM OLD.title OR NEW.content IS DISTINCT FROM OLD.content OR NEW.load_mode IS DISTINCT FROM OLD.load_mode))
EXECUTE FUNCTION handoff_revoke_all();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agents ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_roles_del ON agent_roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_roles_upd ON agent_roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_agent_permissions_del ON agent_permissions;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_project_leads_del ON project_leads;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_team_members_del ON team_members;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_api_keys_upd ON api_keys;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_api_keys_del ON api_keys;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_roles ON roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_teams ON teams;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_teams_memory ON teams;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_projects_team ON projects;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_projects_upd ON projects;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_projects_del ON projects;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_rules_del ON policy_rules;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_rules_upd ON policy_rules;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_group_members_del ON policy_group_members;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_bundles_del ON policy_bundles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_bundles_upd ON policy_bundles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_assignments_del ON policy_bundle_assignments;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_policy_assignments_upd ON policy_bundle_assignments;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_own_del ON documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_shared_del ON documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_moved ON documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_revoke_documents_org_upd ON documents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_agent_authz_ins ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_authz_monotonic ON agent_authz;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_authz_advanced ON agent_authz;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER handoff_delete_guard ON agent_handoffs;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER prov_agent_handoffs_unverified_used ON agent_handoffs_unverified;
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_agent();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_agent_id();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_member();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_key_principal();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_all();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_all_once();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_documents();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_team();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke_project();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_revoke(TEXT[]);
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_delete_guard();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_authz_advanced();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_authz_monotonic();
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION handoff_agent_authz();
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
