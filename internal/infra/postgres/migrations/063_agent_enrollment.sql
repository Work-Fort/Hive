-- Credentials of agents (workfort.hive.v1 agent_enrollment.proto).
--
-- Rows outlive the agent on purpose, without foreign keys: a new agent with the
-- same ID must not meet the old one's certificate. No secret is stored:
-- token_hash is the SHA-256 of the unused single-use token, and certificates
-- are public. Times are Unix seconds; 0 is none.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_enrollments (
    id              TEXT PRIMARY KEY,
    agent_id        TEXT NOT NULL,
    team_id         TEXT NOT NULL,
    mode            TEXT NOT NULL CHECK (mode IN ('host_csr', 'local_api_key', 'manual')),
    status          TEXT NOT NULL CHECK (status IN ('pending', 'enrolled', 'unknown_outcome', 'failed', 'revocation_pending', 'revoked', 'waiting_for_user')),
    node_id         TEXT NOT NULL DEFAULT '',
    node_url        TEXT NOT NULL DEFAULT '',
    drive_id        TEXT NOT NULL DEFAULT '',
    common_name     TEXT NOT NULL DEFAULT '',
    dns_name        TEXT NOT NULL DEFAULT '',
    token_hash      TEXT NOT NULL DEFAULT '',
    token_expires   BIGINT NOT NULL DEFAULT 0,
    api_key_id      TEXT NOT NULL DEFAULT '',
    cert_serial     TEXT NOT NULL DEFAULT '',
    cert_sha256     TEXT NOT NULL DEFAULT '',
    cert_not_after  BIGINT NOT NULL DEFAULT 0,
    revision        BIGINT NOT NULL DEFAULT 1,
    detail          TEXT NOT NULL DEFAULT '',
    sessions_closed BIGINT NOT NULL DEFAULT 0,
    node_retired    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_agent_enrollments_agent ON agent_enrollments(agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
-- An agent has at most one enrollment that isn't over.
CREATE UNIQUE INDEX idx_agent_enrollments_open ON agent_enrollments(agent_id)
    WHERE status IN ('pending', 'enrolled', 'unknown_outcome', 'revocation_pending');
-- +goose StatementEnd
-- +goose StatementBegin
-- One row per request to the CA, written before the CA is asked.
CREATE TABLE agent_enrollment_signings (
    operation_id    TEXT PRIMARY KEY,
    enrollment_id   TEXT NOT NULL REFERENCES agent_enrollments(id) ON DELETE CASCADE,
    csr_fingerprint TEXT NOT NULL,
    current_serial  TEXT NOT NULL DEFAULT '',
    state           TEXT NOT NULL CHECK (state IN ('dispatched', 'issued', 'unknown', 'refused', 'lapsed')),
    lease_until     BIGINT NOT NULL DEFAULT 0,
    max_not_after   BIGINT NOT NULL,
    certificate_pem TEXT NOT NULL DEFAULT '',
    ca_pem          TEXT NOT NULL DEFAULT '',
    cert_serial     TEXT NOT NULL DEFAULT '',
    cert_sha256     TEXT NOT NULL DEFAULT '',
    not_before      BIGINT NOT NULL DEFAULT 0,
    not_after       BIGINT NOT NULL DEFAULT 0,
    revoked_at      BIGINT NOT NULL DEFAULT 0,
    created_at      BIGINT NOT NULL,
    UNIQUE (enrollment_id, csr_fingerprint, current_serial)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_agent_enrollment_signings_cert ON agent_enrollment_signings(cert_sha256);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE agent_enrollment_signings;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE agent_enrollments;
-- +goose StatementEnd
