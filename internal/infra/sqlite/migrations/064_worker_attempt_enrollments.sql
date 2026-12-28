-- Certificates of ephemeral worker attempts (workfort.hive.v1
-- worker_enrollment.proto). They share nothing with agent_enrollments (063):
-- its limit of one open enrollment per agent stays, while attempts of the same
-- agent run side by side.
--
-- Rows outlive the agent on purpose, without foreign keys, so that they can
-- still be cleaned up. No secret is stored: token_hash is the SHA-256 of the
-- unused single-use token, and certificates are public. lease_generation is a
-- decimal uint64. Times are Unix seconds; 0 is none.

-- +goose Up
-- +goose StatementBegin
-- Only a policy administrator puts an agent in the worker pool.
ALTER TABLE agents ADD COLUMN worker_pool_eligible BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE worker_attempt_enrollments (
    id               TEXT PRIMARY KEY,
    caller           TEXT NOT NULL,
    agent_id         TEXT NOT NULL,
    team_id          TEXT NOT NULL,
    attempt_id       TEXT NOT NULL,
    lease_generation TEXT NOT NULL CHECK (lease_generation <> '' AND lease_generation <> '0'),
    node_id          TEXT NOT NULL,
    node_url         TEXT NOT NULL,
    drive_id         TEXT NOT NULL,
    common_name      TEXT NOT NULL,
    dns_name         TEXT NOT NULL,
    status           TEXT NOT NULL CHECK (status IN ('pending', 'enrolled', 'unknown_outcome', 'failed', 'retirement_pending', 'retired')),
    token_hash       TEXT NOT NULL DEFAULT '',
    token_expires    BIGINT NOT NULL DEFAULT 0,
    cert_serial      TEXT NOT NULL DEFAULT '',
    cert_sha256      TEXT NOT NULL DEFAULT '',
    cert_not_after   BIGINT NOT NULL DEFAULT 0,
    revision         BIGINT NOT NULL DEFAULT 1,
    detail           TEXT NOT NULL DEFAULT '',
    node_retired     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       BIGINT NOT NULL,
    updated_at       BIGINT NOT NULL,
    -- A generation that had an enrollment never gets another.
    UNIQUE (attempt_id, lease_generation)
);
-- +goose StatementEnd
-- +goose StatementBegin
-- An attempt has at most one enrollment that isn't retired.
CREATE UNIQUE INDEX idx_worker_attempt_enrollments_open ON worker_attempt_enrollments(attempt_id)
    WHERE status <> 'retired';
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_worker_attempt_enrollments_agent ON worker_attempt_enrollments(agent_id);
-- +goose StatementEnd
-- +goose StatementBegin
-- The request to the CA, written before the CA is asked. There is no renewal,
-- so an enrollment has one at most.
CREATE TABLE worker_attempt_signings (
    operation_id    TEXT PRIMARY KEY,
    enrollment_id   TEXT NOT NULL UNIQUE REFERENCES worker_attempt_enrollments(id) ON DELETE CASCADE,
    csr_fingerprint TEXT NOT NULL,
    state           TEXT NOT NULL CHECK (state IN ('dispatched', 'issued', 'unknown', 'refused')),
    lease_until     BIGINT NOT NULL DEFAULT 0,
    max_not_after   BIGINT NOT NULL,
    certificate_pem TEXT NOT NULL DEFAULT '',
    ca_pem          TEXT NOT NULL DEFAULT '',
    cert_serial     TEXT NOT NULL DEFAULT '',
    cert_sha256     TEXT NOT NULL DEFAULT '',
    not_before      BIGINT NOT NULL DEFAULT 0,
    not_after       BIGINT NOT NULL DEFAULT 0,
    revoked_at      BIGINT NOT NULL DEFAULT 0,
    created_at      BIGINT NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_worker_attempt_signings_cert ON worker_attempt_signings(cert_sha256);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE worker_attempt_signings;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE worker_attempt_enrollments;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN worker_pool_eligible;
-- +goose StatementEnd
