package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sodapop/internal/audit"
)

const auditPageSize = 50

type auditRowView struct {
	When      string
	Actor     string
	ActorRole string
	Auth      string
	IP        string
	Action    string
	Entity    string
	Summary   string
	Outcome   string
	HTTP      int
	Metadata  string
}

type auditFilterView struct {
	Actor      string
	Action     string
	EntityType string
	EntityID   string
	IP         string
	Outcome    string
	From       string
	To         string
}

// adminAuditPage renders the admin account and operation audit viewer.
// Full admins only: requireAdminStrict guards the route.
func (s *Server) adminAuditPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := auditFilterView{
		Actor:      strings.TrimSpace(q.Get("actor")),
		Action:     strings.TrimSpace(q.Get("action")),
		EntityType: strings.TrimSpace(q.Get("entity_type")),
		EntityID:   strings.TrimSpace(q.Get("entity_id")),
		IP:         strings.TrimSpace(q.Get("ip")),
		Outcome:    strings.TrimSpace(q.Get("outcome")),
		From:       strings.TrimSpace(q.Get("from")),
		To:         strings.TrimSpace(q.Get("to")),
	}
	limit := auditPageSize
	offset := 0
	if n, err := strconv.Atoi(strings.TrimSpace(q.Get("offset"))); err == nil && n > 0 {
		offset = n
	}
	rows, total, err := s.auditor().Query(r.Context(), audit.Filter{
		Actor: f.Actor, Action: f.Action, EntityType: f.EntityType, EntityID: f.EntityID,
		IP: f.IP, Outcome: f.Outcome, From: f.From, To: f.To, Limit: limit, Offset: offset,
	})
	errText := ""
	if err != nil {
		errText = "The audit log could not be loaded right now."
		rows = nil
	}
	views := make([]auditRowView, 0, len(rows))
	for _, row := range rows {
		actor := row.ActorUsername
		if actor == "" {
			actor = row.ActorID
		}
		if actor == "" {
			actor = row.ActorType
		}
		entity := row.EntityType
		if row.EntityID != "" {
			if entity != "" {
				entity += " #" + row.EntityID
			} else {
				entity = "#" + row.EntityID
			}
		}
		views = append(views, auditRowView{
			When: row.CreatedAt, Actor: actor, ActorRole: row.ActorRole,
			Auth: row.AuthMethod, IP: row.IP, Action: row.Action, Entity: entity,
			Summary: row.Summary, Outcome: row.Outcome, HTTP: row.HTTPStatus,
			Metadata: string(row.Metadata),
		})
	}

	pageURL := func(off int) string {
		v := url.Values{}
		if f.Actor != "" {
			v.Set("actor", f.Actor)
		}
		if f.Action != "" {
			v.Set("action", f.Action)
		}
		if f.EntityType != "" {
			v.Set("entity_type", f.EntityType)
		}
		if f.EntityID != "" {
			v.Set("entity_id", f.EntityID)
		}
		if f.IP != "" {
			v.Set("ip", f.IP)
		}
		if f.Outcome != "" {
			v.Set("outcome", f.Outcome)
		}
		if f.From != "" {
			v.Set("from", f.From)
		}
		if f.To != "" {
			v.Set("to", f.To)
		}
		if off > 0 {
			v.Set("offset", strconv.Itoa(off))
		}
		enc := v.Encode()
		if enc == "" {
			return "/admin/audit"
		}
		return "/admin/audit?" + enc
	}
	newerHref, olderHref := "", ""
	if offset > 0 {
		prev := offset - limit
		if prev < 0 {
			prev = 0
		}
		newerHref = pageURL(prev)
	}
	if offset+len(views) < total {
		olderHref = pageURL(offset + limit)
	}
	data := map[string]any{
		"Title":     "Audit log",
		"Rows":      views,
		"Filter":    f,
		"Total":     total,
		"Offset":    offset,
		"Empty":     len(views) == 0,
		"Error":     errText,
		"NewerHref": newerHref,
		"OlderHref": olderHref,
	}
	if u := UserFromContext(r); u != nil {
		data["Role"] = string(u.Role)
	}
	s.render(w, r, http.StatusOK, "admin_audit", data)
}
