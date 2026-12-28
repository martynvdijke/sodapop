package db

import (
	"context"
	"path/filepath"
	"testing"
)

// TestAuditLogSchemaAndIndexes guards the Ent audit_logs schema and the
// append-only 0021 migration that adds the viewer lookup indexes.
func TestAuditLogSchemaAndIndexes(t *testing.T) {
	database, err := Init(filepath.Join(t.TempDir(), "auditlog.db"))
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	defer database.Close()
	ctx := context.Background()

	var table int
	if err := database.SQL.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'audit_logs'`).Scan(&table); err != nil {
		t.Fatalf("audit_logs table lookup: %v", err)
	}
	if table != 1 {
		t.Fatal("audit_logs table is missing")
	}

	var version int
	if err := database.SQL.QueryRowContext(ctx,
		`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatalf("schema version: %v", err)
	}
	if version < 21 {
		t.Fatalf("schema_migrations max = %d, want at least 21", version)
	}

	for _, idx := range []string{
		"idx_audit_logs_created_at",
		"idx_audit_logs_actor_created",
		"idx_audit_logs_actor_id_created",
		"idx_audit_logs_action_created",
		"idx_audit_logs_entity",
		"idx_audit_logs_ip",
	} {
		var n int
		if err := database.SQL.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'audit_logs' AND name = ?`,
			idx).Scan(&n); err != nil {
			t.Fatalf("index %s lookup: %v", idx, err)
		}
		if n != 1 {
			t.Errorf("index %s is missing", idx)
		}
	}

	// Required columns exist with the expected defaults so raw inserts work.
	for _, col := range []string{
		"created_at", "actor_type", "actor_id", "actor_username", "actor_role",
		"auth_method", "ip", "user_agent", "action", "entity_type", "entity_id",
		"summary", "metadata", "outcome", "http_status",
	} {
		ok, err := columnExists(database.SQL, "audit_logs", col)
		if err != nil {
			t.Fatalf("column %s: %v", col, err)
		}
		if !ok {
			t.Errorf("audit_logs is missing column %s", col)
		}
	}

	// Append-only insert path used by internal/audit works on the migrated DB.
	if _, err := database.SQL.ExecContext(ctx,
		`INSERT INTO audit_logs (created_at, actor_type, actor_id, actor_username, actor_role,
		 auth_method, ip, user_agent, action, entity_type, entity_id, summary, metadata, outcome, http_status)
		 VALUES ('2026-01-01T00:00:00Z','user','u1','alice','user','session','203.0.113.1','ua',
		 'auth.login.success','user','u1','alice signed in','{}','success',200)`); err != nil {
		t.Fatalf("insert audit row: %v", err)
	}
	var actions int
	if err := database.SQL.QueryRowContext(ctx,
		`SELECT count(*) FROM audit_logs WHERE action = 'auth.login.success'`).Scan(&actions); err != nil {
		t.Fatalf("count: %v", err)
	}
	if actions != 1 {
		t.Fatalf("inserted audit rows = %d, want 1", actions)
	}
}
