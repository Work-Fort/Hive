-- +goose Up
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN slug TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN display_name TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN sharkfin_handle TEXT;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN deleted_at TIMESTAMPTZ NULL;
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE teams SET display_name = name;
-- +goose StatementEnd

-- Backfill slugs: slugified name, else slugified id, else hex(id) (which always
-- gives a unique, valid slug). The first team by (created_at, id) wins a clash.
-- +goose StatementBegin
WITH slugged AS (
    SELECT id, created_at,
           btrim(regexp_replace(translate(name, 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'),
                                '[^abcdefghijklmnopqrstuvwxyz0123456789]+', '-', 'g'), '-') AS slug
    FROM teams WHERE slug IS NULL
), ranked AS (
    SELECT id, slug, row_number() OVER (PARTITION BY slug ORDER BY created_at, id) AS rn FROM slugged
)
UPDATE teams SET slug = ranked.slug FROM ranked
WHERE teams.id = ranked.id AND ranked.rn = 1 AND ranked.slug <> '';
-- +goose StatementEnd
-- +goose StatementBegin
WITH slugged AS (
    SELECT id, created_at,
           btrim(regexp_replace(translate(id, 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'),
                                '[^abcdefghijklmnopqrstuvwxyz0123456789]+', '-', 'g'), '-') AS slug
    FROM teams WHERE slug IS NULL
), ranked AS (
    SELECT id, slug, row_number() OVER (PARTITION BY slug ORDER BY created_at, id) AS rn FROM slugged
)
UPDATE teams SET slug = ranked.slug FROM ranked
WHERE teams.id = ranked.id AND ranked.rn = 1 AND ranked.slug <> ''
  AND NOT EXISTS (SELECT 1 FROM teams taken WHERE taken.slug = ranked.slug);
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE teams SET slug = 'team-' || encode(convert_to(id, 'UTF8'), 'hex') WHERE slug IS NULL;
-- +goose StatementEnd

-- The slug index covers deleted teams too, so a slug is never reused.
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_teams_slug ON teams(slug);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX idx_teams_sharkfin_handle ON teams(sharkfin_handle)
    WHERE sharkfin_handle IS NOT NULL AND deleted_at IS NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE team_members (
    team_id         TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL CHECK (kind IN ('agent', 'user')),
    principal       TEXT NOT NULL,
    username        TEXT NOT NULL DEFAULT '',
    can_hold_handle BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (team_id, kind, principal)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_team_members_principal ON team_members(kind, principal);
-- +goose StatementEnd

-- epoch is random per database; revision is bumped on every directory change.
-- +goose StatementBegin
CREATE TABLE directory_meta (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    epoch    TEXT NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO directory_meta (id, epoch, revision) VALUES (1, replace(gen_random_uuid()::text, '-', ''), 1);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS directory_meta;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS team_members;
-- +goose StatementEnd
-- Without deleted_at a tombstone would come back as a live team.
-- +goose StatementBegin
DELETE FROM teams WHERE deleted_at IS NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_teams_sharkfin_handle;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_teams_slug;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN deleted_at;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN sharkfin_handle;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN display_name;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE teams DROP COLUMN slug;
-- +goose StatementEnd
