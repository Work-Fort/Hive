-- Pausing agents: the whole Fort, teams or single agents (workfort.hive.v1
-- agent_pause.proto). fleet_pause has the one revision, which only goes up, and
-- the pause of the Fort. A scope keeps its row when it is resumed, because
-- last_stop_revision must outlive the pause: it tells a runner that missed a
-- quick stop and resume to cancel the turns it started before. Nothing expires.
-- The rows of a team or an agent go with it.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE fleet_pause (
    id                 INTEGER PRIMARY KEY CHECK (id = 1),
    revision           BIGINT NOT NULL DEFAULT 0,
    paused             BOOLEAN NOT NULL DEFAULT FALSE,
    mode               TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'after_turn', 'immediate')),
    last_stop_revision BIGINT NOT NULL DEFAULT 0,
    reason             TEXT NOT NULL DEFAULT '',
    paused_at          TIMESTAMPTZ,
    updated_by         TEXT NOT NULL DEFAULT ''
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO fleet_pause (id) VALUES (1);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE fleet_pause_scopes (
    scope_kind         TEXT NOT NULL CHECK (scope_kind IN ('team', 'agent')),
    scope_id           TEXT NOT NULL,
    paused             BOOLEAN NOT NULL DEFAULT FALSE,
    mode               TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'after_turn', 'immediate')),
    revision           BIGINT NOT NULL,
    last_stop_revision BIGINT NOT NULL DEFAULT 0,
    reason             TEXT NOT NULL DEFAULT '',
    paused_at          TIMESTAMPTZ,
    updated_by         TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (scope_kind, scope_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION fleet_pause_scope_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM fleet_pause_scopes WHERE scope_kind = TG_ARGV[0] AND scope_id = OLD.id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fleet_pause_team_deleted AFTER DELETE ON teams
FOR EACH ROW EXECUTE FUNCTION fleet_pause_scope_deleted('team');
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fleet_pause_agent_deleted AFTER DELETE ON agents
FOR EACH ROW EXECUTE FUNCTION fleet_pause_scope_deleted('agent');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER fleet_pause_agent_deleted ON agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TRIGGER fleet_pause_team_deleted ON teams;
-- +goose StatementEnd
-- +goose StatementBegin
DROP FUNCTION fleet_pause_scope_deleted();
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE fleet_pause_scopes;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE fleet_pause;
-- +goose StatementEnd
