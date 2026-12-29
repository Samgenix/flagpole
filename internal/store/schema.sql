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
