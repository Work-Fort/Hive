-- Agent members are identified by agents.id (the certificate name) instead of
-- agents.name. One agent's name may equal another agent's ID, so the rows are
-- converted in a side table rather than updated in place. Rows that match no
-- agent are dropped.

-- +goose Up
-- The bump invalidates cached ETags and, coming first, locks out other
-- directory writers.
-- +goose StatementBegin
UPDATE directory_meta SET revision = revision + 1 WHERE id = 1;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE team_members_agents AS
SELECT m.team_id, a.id AS principal, m.can_hold_handle, m.created_at
FROM team_members m JOIN agents a ON a.name = m.principal
WHERE m.kind = 'agent';
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM team_members WHERE kind = 'agent';
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO team_members (team_id, kind, principal, username, can_hold_handle, created_at)
SELECT team_id, 'agent', principal, principal, can_hold_handle, created_at FROM team_members_agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE team_members_agents;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
UPDATE directory_meta SET revision = revision + 1 WHERE id = 1;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE team_members_agents AS
SELECT m.team_id, a.name AS principal, m.can_hold_handle, m.created_at
FROM team_members m JOIN agents a ON a.id = m.principal
WHERE m.kind = 'agent';
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM team_members WHERE kind = 'agent';
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO team_members (team_id, kind, principal, username, can_hold_handle, created_at)
SELECT team_id, 'agent', principal, principal, can_hold_handle, created_at FROM team_members_agents;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE team_members_agents;
-- +goose StatementEnd
