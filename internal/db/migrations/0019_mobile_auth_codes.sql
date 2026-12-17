-- Short-lived one-time codes handed from the OIDC callback to the mobile app.
-- Only the SHA-256 hex digest of each code is stored.
CREATE TABLE IF NOT EXISTS mobile_auth_codes (
    code_hash  TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT
);

CREATE INDEX IF NOT EXISTS idx_mobile_auth_codes_expires
    ON mobile_auth_codes(expires_at);

CREATE INDEX IF NOT EXISTS idx_mobile_auth_codes_user
    ON mobile_auth_codes(user_id);
