-- Audit log lookup indexes. The audit_logs table itself is Ent-managed
-- (ent/schema/audit.go); this migration adds a few composite index shapes that
-- the admin viewer and filters rely on. Idempotent and safe on fresh/upgraded
-- databases because Ent's Schema.Create runs before the migration registry.

CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at);

CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_created
    ON audit_logs(actor_username, created_at);

CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_id_created
    ON audit_logs(actor_id, created_at);

CREATE INDEX IF NOT EXISTS idx_audit_logs_action_created
    ON audit_logs(action, created_at);

CREATE INDEX IF NOT EXISTS idx_audit_logs_entity
    ON audit_logs(entity_type, entity_id, created_at);

CREATE INDEX IF NOT EXISTS idx_audit_logs_ip ON audit_logs(ip);
