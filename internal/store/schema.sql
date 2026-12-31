-- Run by the server at start. Every statement is safe to run again.

CREATE TABLE IF NOT EXISTS tenants (
    name text PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS configs (
    tenant text NOT NULL REFERENCES tenants (name),
    key    text NOT NULL,
    PRIMARY KEY (tenant, key)
);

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
    path    text NOT NULL, -- how the change arrived; 'apply' is the only path in V1
    outcome text NOT NULL, -- 'accepted' or 'rejected'
    detail  text NOT NULL
);
