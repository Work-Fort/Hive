-- A role can belong to one team (owner_team_id, NULL = no owner) and can be
-- locked. lock_mode is 'inherit' (follow the owning team), 'locked' or
-- 'unlocked'. A team can lock its roles (roles_locked).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE roles ADD COLUMN owner_team_id TEXT;
ALTER TABLE roles ADD COLUMN lock_mode TEXT NOT NULL DEFAULT 'inherit';
ALTER TABLE teams ADD COLUMN roles_locked BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX idx_roles_owner_team ON roles(owner_team_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX idx_roles_owner_team;
ALTER TABLE teams DROP COLUMN roles_locked;
ALTER TABLE roles DROP COLUMN lock_mode;
ALTER TABLE roles DROP COLUMN owner_team_id;
-- +goose StatementEnd
