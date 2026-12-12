-- Complete schema for an empty ReignHub D1 database.
CREATE TABLE devices (
  id TEXT PRIMARY KEY,
  connection_id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  public_key TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  host INTEGER NOT NULL,
  seen INTEGER NOT NULL,
  relay_pin TEXT NOT NULL DEFAULT '',
  directory_revision INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE device_grants (
  host TEXT NOT NULL,
  client TEXT NOT NULL,
  pairing TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (host, client)
);

CREATE TABLE pairings (
  id TEXT PRIMARY KEY,
  host TEXT NOT NULL,
  client TEXT NOT NULL,
  name TEXT NOT NULL,
  public_key TEXT NOT NULL,
  envelope TEXT NOT NULL,
  reply TEXT,
  state TEXT NOT NULL,
  expires INTEGER NOT NULL
);
CREATE INDEX pairings_host ON pairings(host, state);
CREATE INDEX pairings_expiry ON pairings(expires);

CREATE TRIGGER pairing_request_directory AFTER INSERT ON pairings BEGIN
  UPDATE devices SET directory_revision = directory_revision + 1 WHERE id = NEW.host;
END;

CREATE TABLE metadata (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- Public release metadata is shared across Worker instances and deployments.
-- A short lease prevents concurrent cache misses from exhausting GitHub's quota.
CREATE TABLE release_cache (
  id TEXT PRIMARY KEY,
  body TEXT,
  etag TEXT,
  checked_at INTEGER NOT NULL DEFAULT 0,
  refresh_after INTEGER NOT NULL DEFAULT 0,
  lease_until INTEGER NOT NULL DEFAULT 0,
  lease_token TEXT
);
