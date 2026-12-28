-- Roles of people, for other services to read from the team directory. A row in
-- team_roles grants its role to the "user" members of the team, never to its
-- agents. Neither table gives rights in Hive.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE user_roles (
    principal  TEXT NOT NULL,
    role_id    TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL,
    PRIMARY KEY (principal, role_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_user_roles_role ON user_roles(role_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE team_roles (
    team_id    TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    role_id    TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL,
    PRIMARY KEY (team_id, role_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_team_roles_role ON team_roles(role_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE team_roles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE user_roles;
-- +goose StatementEnd
