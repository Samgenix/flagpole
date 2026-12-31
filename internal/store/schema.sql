-- Run by the server at start. Every statement is safe to run again.

CREATE TABLE IF NOT EXISTS tenants (
    name text PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS configs (
    tenant text NOT NULL REFERENCES tenants (name),
    key    text NOT NULL,
    PRIMARY KEY (tenant, key)
);

-- The reason of an emergency override while the config's current value comes
-- from one; '' otherwise. Any later version, and any apply that names the
-- config, sets it back to ''.
ALTER TABLE configs ADD COLUMN IF NOT EXISTS override text NOT NULL DEFAULT '';

-- One counter for every version of every config. Its value is the feed cursor.
CREATE SEQUENCE IF NOT EXISTS version_seq;

-- Rows are only ever inserted, never updated or deleted.
CREATE TABLE IF NOT EXISTS versions (
    seq        bigint PRIMARY KEY DEFAULT nextval('version_seq'),
    tenant     text NOT NULL,
    key        text NOT NULL,
    schema     jsonb NOT NULL,
    value      jsonb NOT NULL,
    author     text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant, key) REFERENCES configs (tenant, key)
);

-- Who may change a tenant's configs. A tenant with no rows here is new.
CREATE TABLE IF NOT EXISTS owners (
    tenant text NOT NULL REFERENCES tenants (name),
    person text NOT NULL,
    PRIMARY KEY (tenant, person)
);

-- One API token per person. Only the SHA-256 hash of the token is kept.
CREATE TABLE IF NOT EXISTS tokens (
    person     text PRIMARY KEY,
    token_hash bytea NOT NULL
);

-- Every accepted and rejected change. Rows are only ever inserted.
CREATE TABLE IF NOT EXISTS audit_log (
    id      bigserial PRIMARY KEY,
    at      timestamptz NOT NULL DEFAULT now(),
    person  text NOT NULL,
    tenant  text NOT NULL,
    path    text NOT NULL, -- how the change arrived: 'apply', 'override', 'advance', 'pause', 'rollback', or 'gate' for the health gate
    outcome text NOT NULL, -- 'accepted' or 'rejected'
    detail  text NOT NULL
);

-- One row per version that goes, or went, to the pods in stages. A version
-- with no row here was delivered to every pod at once.
CREATE TABLE IF NOT EXISTS rollouts (
    seq        bigint PRIMARY KEY REFERENCES versions (seq), -- the version being rolled out
    prev_seq   bigint NOT NULL REFERENCES versions (seq),    -- the version it replaces
    tenant     text NOT NULL,
    key        text NOT NULL,
    percent    int  NOT NULL, -- the stage it is at: 1, 10, 50 or 100
    buckets    int  NOT NULL, -- pods whose bucket (0 to 9999) is below this get the version
    state      text NOT NULL, -- 'active', 'paused', 'done' or 'rolled_back'
    -- Taken from version_seq at every change to this row, so that the feed's
    -- cursor orders rollout steps and versions together.
    step_seq   bigint NOT NULL,
    detail     text NOT NULL, -- the last thing that happened to it, in words
    started_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- At most one rollout in progress per config.
CREATE UNIQUE INDEX IF NOT EXISTS one_rollout_per_config
    ON rollouts (tenant, key) WHERE state IN ('active', 'paused');

-- Who was shown which variant of an experiment: one row per unit (usually a
-- user) per experiment. The primary key is what makes a message that Kafka
-- delivers twice, or a user reported by two pods, count once: the first
-- event to arrive is kept and later ones are ignored. An analysis tool reads
-- this table as it is.
CREATE TABLE IF NOT EXISTS exposures (
    experiment text NOT NULL,        -- '<tenant>/<key>'
    unit_id    text NOT NULL,
    variant    text NOT NULL,
    exposed_at timestamptz NOT NULL, -- when the service made the assignment
    PRIMARY KEY (experiment, unit_id)
);
