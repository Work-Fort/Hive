-- The runtime → tool set → image map, which was the --runtime-images flag.
-- Names are stored in lower case. An image belongs to one runtime and tool
-- set only, or Hive could not tell which runtime it runs.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE runtime_images (
    runtime    TEXT NOT NULL,
    tool_set   TEXT NOT NULL,
    image      TEXT NOT NULL UNIQUE,
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (runtime, tool_set)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE runtime_images;
-- +goose StatementEnd
