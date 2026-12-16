-- Named tool sets for agents and the images reported for them.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE tool_sets (
    name        TEXT PRIMARY KEY,
    description TEXT NOT NULL DEFAULT '',
    content     TEXT NOT NULL,
    revision    BIGINT NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN tool_set TEXT REFERENCES tool_sets(name);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_agents_tool_set ON agents(tool_set);
-- +goose StatementEnd

-- One row per report; id gives their order. failed is empty unless agents could
-- not run the image.
-- +goose StatementBegin
CREATE TABLE tool_set_images (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tool_set     TEXT NOT NULL REFERENCES tool_sets(name) ON DELETE CASCADE,
    set_revision BIGINT NOT NULL,
    runtime      TEXT NOT NULL,
    node_id      TEXT NOT NULL,
    image        TEXT NOT NULL,
    reported_by  TEXT NOT NULL DEFAULT '',
    reported_at  TIMESTAMPTZ NOT NULL,
    failed       TEXT NOT NULL DEFAULT ''
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_tool_set_images_tool_set ON tool_set_images(tool_set);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_tool_set_images_image ON tool_set_images(image);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS tool_set_images;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_agents_tool_set;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN tool_set;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS tool_sets;
-- +goose StatementEnd
