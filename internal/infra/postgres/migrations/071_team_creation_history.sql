-- Team creation history (workfort.hive.v1 team_directory.proto, "Creation
-- history"): every team gets the next number and a hash that chains it to all
-- teams before it.
--
--   H_0 = sha256("workfort-hive-team-history-v1:" + directory_meta.epoch + ":0")
--   H_n = sha256(H_(n-1) + ":" + n + ":" + teams.id)
--
-- Existing teams, deleted ones included, are numbered by created_at, then ID.
-- The revision goes up so that no ETag from before still gets a 304.
--
-- The columns are NOT NULL, so an older Hive that still runs during a rolling
-- update can't create a team outside the history: its insert fails.

-- +goose Up
-- directory_meta comes first, as in every directory writer.
-- +goose StatementBegin
ALTER TABLE directory_meta
    ADD COLUMN team_creation_seq BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN team_creation_digest TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams
    ADD COLUMN created_seq BIGINT,
    ADD COLUMN creation_history_digest TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
DECLARE
    team   RECORD;
    seq    BIGINT := 0;
    digest TEXT;
BEGIN
    SELECT encode(sha256(convert_to('workfort-hive-team-history-v1:' || epoch || ':0', 'UTF8')), 'hex')
        INTO STRICT digest FROM directory_meta WHERE id = 1;
    FOR team IN SELECT id FROM teams ORDER BY created_at, id COLLATE "C" LOOP
        seq := seq + 1;
        digest := encode(sha256(convert_to(digest || ':' || seq || ':' || team.id, 'UTF8')), 'hex');
        UPDATE teams SET created_seq = seq, creation_history_digest = digest WHERE id = team.id;
    END LOOP;
    UPDATE directory_meta
        SET revision = revision + 1, team_creation_seq = seq, team_creation_digest = digest WHERE id = 1;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams
    ALTER COLUMN created_seq SET NOT NULL,
    ALTER COLUMN creation_history_digest SET NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_teams_created_seq ON teams(created_seq);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
UPDATE directory_meta SET revision = revision + 1 WHERE id = 1;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX idx_teams_created_seq;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN creation_history_digest, DROP COLUMN created_seq;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE directory_meta DROP COLUMN team_creation_digest, DROP COLUMN team_creation_seq;
-- +goose StatementEnd
