-- 6-character device pairing login (Device Pairing v1).
-- Only SHA-256 hex digests of the device code and user code are stored.
CREATE TABLE IF NOT EXISTS device_authorizations (
    device_code_hash TEXT PRIMARY KEY,
    user_code_hash   TEXT NOT NULL UNIQUE,
    device_name      TEXT NOT NULL DEFAULT '',
    ip               TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    expires_at       INTEGER NOT NULL,
    user_id          TEXT,
    approved_at      INTEGER,
    denied_at        INTEGER,
    consumed_at      INTEGER
);

CREATE INDEX IF NOT EXISTS idx_device_authorizations_expires_at
    ON device_authorizations(expires_at);
