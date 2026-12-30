-- Team creation history (workfort.hive.v1 team_directory.proto, "Creation
-- history"): every team gets the next number and a hash that chains it to all
-- teams before it.
--
--   H_0 = sha256("workfort-hive-team-history-v1:" + directory_meta.epoch + ":0")
--   H_n = sha256(H_(n-1) + ":" + n + ":" + teams.id)
--
-- Existing teams, deleted ones included, are numbered by created_at, then ID.
-- Hive registers sha256_hex (sha256_hex.go): SQLite has no SHA-256 of its own.
-- The revision goes up so that no ETag from before still gets a 304.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE directory_meta ADD COLUMN team_creation_seq INTEGER NOT NULL DEFAULT 0;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE directory_meta ADD COLUMN team_creation_digest TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN created_seq INTEGER;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN creation_history_digest TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE teams SET created_seq = ordered.seq
FROM (SELECT id, row_number() OVER (ORDER BY created_at, id) AS seq FROM teams) AS ordered
WHERE ordered.id = teams.id;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_teams_created_seq ON teams(created_seq);
-- +goose StatementEnd
-- +goose StatementBegin
WITH RECURSIVE chain(seq, digest) AS (
    SELECT 0, sha256_hex('workfort-hive-team-history-v1:' || epoch || ':0') FROM directory_meta WHERE id = 1
    UNION ALL
    SELECT t.created_seq, sha256_hex(chain.digest || ':' || t.created_seq || ':' || t.id)
    FROM chain JOIN teams t ON t.created_seq = chain.seq + 1
)
UPDATE teams SET creation_history_digest = chain.digest FROM chain WHERE chain.seq = teams.created_seq;
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE directory_meta SET
    revision = revision + 1,
    team_creation_seq = (SELECT COALESCE(MAX(created_seq), 0) FROM teams),
    team_creation_digest = COALESCE(
        (SELECT creation_history_digest FROM teams ORDER BY created_seq DESC LIMIT 1),
        sha256_hex('workfort-hive-team-history-v1:' || epoch || ':0'))
WHERE id = 1;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
UPDATE directory_meta SET revision = revision + 1 WHERE id = 1;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX idx_teams_created_seq;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN creation_history_digest;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN created_seq;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE directory_meta DROP COLUMN team_creation_digest;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE directory_meta DROP COLUMN team_creation_seq;
-- +goose StatementEnd
