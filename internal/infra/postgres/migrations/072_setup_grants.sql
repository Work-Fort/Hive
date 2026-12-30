-- Opt-in setup grants for newly created teams (workfort.common.v1
-- delegation_opt_in.proto). Off by default: without a rule nothing is issued.
--
-- setup_grants are the permissions that rules issued, apart from those in
-- policy_rules, which are given by hand. A REVOKED row is a tombstone that stays
-- for good, so there is no foreign key to the rule or the team.
--
-- setup_grants_meta serializes all writers of these tables; its revision counts
-- the changes of rules. setup_grant_requests has the answers for replays.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE setup_grants_meta (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    revision BIGINT NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO setup_grants_meta (id, revision) VALUES (1, 0);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE setup_grant_rules (
    service_principal   TEXT COLLATE "C" NOT NULL,
    operation           TEXT COLLATE "C" NOT NULL,
    state               TEXT NOT NULL CHECK (state IN ('ENABLED', 'DISABLED', 'SUSPENDED')),
    directory_epoch     TEXT NOT NULL,
    opt_in_after_seq    BIGINT NOT NULL CHECK (opt_in_after_seq >= 0),
    cutoff_digest       TEXT NOT NULL,
    suspension_reason   TEXT NOT NULL DEFAULT '',
    revision            BIGINT NOT NULL,
    updated_by_id       TEXT NOT NULL DEFAULT '',
    updated_by_username TEXT NOT NULL DEFAULT '',
    updated_by_kind     TEXT NOT NULL DEFAULT '',
    updated_at          TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (service_principal, operation)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE setup_grants (
    service_principal   TEXT COLLATE "C" NOT NULL,
    operation           TEXT COLLATE "C" NOT NULL,
    team_id             TEXT COLLATE "C" NOT NULL,
    state               TEXT NOT NULL CHECK (state IN ('ACTIVE', 'REVOKED')),
    rule_revision       BIGINT NOT NULL,
    issued_at           TIMESTAMPTZ NOT NULL,
    revoked_at          TIMESTAMPTZ,
    revoked_by_id       TEXT NOT NULL DEFAULT '',
    revoked_by_username TEXT NOT NULL DEFAULT '',
    revoked_by_kind     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (service_principal, operation, team_id)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE setup_grant_requests (
    caller          TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    request_hash    TEXT NOT NULL,
    response        TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (caller, idempotency_key)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE setup_grant_requests;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE setup_grants;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE setup_grant_rules;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE setup_grants_meta;
-- +goose StatementEnd
