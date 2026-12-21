-- +goose Up
ALTER TABLE discovered_models ADD COLUMN context_window_known BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE discovered_models ADD COLUMN max_context_window BIGINT;
ALTER TABLE discovered_models ADD COLUMN auto_compact_token_limit BIGINT;
ALTER TABLE discovered_models ADD COLUMN effective_context_window_percent INTEGER;
UPDATE discovered_models SET context_window_known = TRUE WHERE context_window > 0;

-- +goose Down
ALTER TABLE discovered_models DROP COLUMN effective_context_window_percent;
ALTER TABLE discovered_models DROP COLUMN auto_compact_token_limit;
ALTER TABLE discovered_models DROP COLUMN max_context_window;
ALTER TABLE discovered_models DROP COLUMN context_window_known;
