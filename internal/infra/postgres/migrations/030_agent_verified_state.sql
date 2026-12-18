-- The last state in which each agent was verified to run: its VM image and a
-- snapshot of its own keyless profile spec. Automatic recovery
-- (POST /v1/agents/{id}/recover) returns a broken agent to it.
-- verified_profile_spec is JSON of the keyless profile spec (NULL: the agent
-- had no own profile); it never holds secrets or VM environment values.
-- last_managed_image is the last image Hive placed on the VM or accepted as
-- verified, so that recovery never clobbers an image swapped from outside.
-- last_recovery_key fingerprints the change a recovery was already tried for.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE agent_verified_states (
    agent_id                     TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    verified_image               TEXT NOT NULL DEFAULT '',
    last_managed_image           TEXT NOT NULL DEFAULT '',
    verified_profile_spec        TEXT,
    verified_profile_saved       BOOLEAN NOT NULL DEFAULT FALSE,
    verified_profile_revision    BIGINT NOT NULL DEFAULT 0,
    verified_profile_hash        TEXT NOT NULL DEFAULT '',
    verified_at                  TIMESTAMPTZ NOT NULL,
    verified_actor               TEXT NOT NULL DEFAULT '',
    verified_source              TEXT NOT NULL DEFAULT '',
    last_recovery_key            TEXT NOT NULL DEFAULT '',
    last_recovery_at             TIMESTAMPTZ,
    last_recovery_replacement_id TEXT NOT NULL DEFAULT '',
    updated_at                   TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE agent_verified_states;
-- +goose StatementEnd
