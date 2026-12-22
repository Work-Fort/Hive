-- Memory review marks: given_by names the person who gave the rule a memory
-- document holds (reviewers never delete such a rule on their own judgment),
-- and promoted_from lists, as JSON, the lower-level documents a promoted rule
-- was made from, so later reviews do not move it back down. Both are kept in
-- every version so that a restore brings them back.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE documents ADD COLUMN given_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents ADD COLUMN promoted_from TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_revisions ADD COLUMN given_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_revisions ADD COLUMN promoted_from TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE document_revisions DROP COLUMN promoted_from;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE document_revisions DROP COLUMN given_by;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents DROP COLUMN promoted_from;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents DROP COLUMN given_by;
-- +goose StatementEnd
