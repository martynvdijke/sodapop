package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AuditLog is an append-only account and operation audit trail. Rows are
// written best-effort by internal/audit and are never updated or deleted by the
// application. Actor name/role are snapshots so they survive account renames
// and deletion. Metadata is a JSON object containing only allow-listed, secret-
// free detail.
type AuditLog struct {
	ent.Schema
}

func (AuditLog) Fields() []ent.Field {
	return []ent.Field{
		field.Int("id"),
		field.String("created_at").DefaultFunc(now),
		field.String("actor_type").Default("anonymous"),
		field.String("actor_id").Default(""),
		field.String("actor_username").Default(""),
		field.String("actor_role").Default(""),
		field.String("auth_method").Default("none"),
		field.String("ip").Default(""),
		field.String("user_agent").Default(""),
		field.String("action").NotEmpty(),
		field.String("entity_type").Default(""),
		field.String("entity_id").Default(""),
		field.String("summary").Default(""),
		field.String("metadata").Default("{}"),
		field.String("outcome").Default("success"),
		field.Int("http_status").Default(0),
	}
}

func (AuditLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
		index.Fields("actor_username"),
		index.Fields("actor_id"),
		index.Fields("action"),
		index.Fields("entity_type", "entity_id"),
		index.Fields("ip"),
		index.Fields("outcome"),
	}
}
