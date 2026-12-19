-- Owner-managed device allow-lists (Scope Device Bridge). Devices live in
-- Nexus; Hive keys them on (owner OIDC subject, kind, serial) because Nexus
-- creates a fresh device ID on every tunnel connect. Each row grants use to
-- exactly one agent or one team, on top of the device:use capability.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE device_grants (
    owner_subject TEXT NOT NULL,
    device_kind   TEXT NOT NULL,
    device_serial TEXT NOT NULL,
    agent_id      TEXT REFERENCES agents(id) ON DELETE CASCADE,
    team_id       TEXT REFERENCES teams(id) ON DELETE CASCADE,
    created_by    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL,
    CHECK ((agent_id IS NULL) <> (team_id IS NULL))
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX device_grants_grantee
    ON device_grants (owner_subject, device_kind, device_serial, COALESCE(agent_id, ''), COALESCE(team_id, ''));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX device_grants_agent ON device_grants (agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX device_grants_team ON device_grants (team_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE device_grants;
-- +goose StatementEnd
