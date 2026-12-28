package api

import (
	"net/http"
	"strconv"
	"strings"

	"sodapop/internal/audit"
	"sodapop/internal/auth"
)

// auditAdmin lists audit rows newest first. Admin-only; non-admins get 404 so
// the admin surface stays non-discoverable, matching the other admin routes.
func (s *Server) auditAdmin(w http.ResponseWriter, r *http.Request, tok *auth.APIToken) error {
	if !isAdmin(tok) {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return nil
	}
	q := r.URL.Query()
	limit := queryInt(r, "limit", 50, 200)
	offset := 0
	if n, err := strconv.Atoi(strings.TrimSpace(q.Get("offset"))); err == nil && n > 0 {
		offset = n
	}
	rows, total, err := s.auditor().Query(r.Context(), audit.Filter{
		Actor:      q.Get("actor"),
		Action:     q.Get("action"),
		EntityType: q.Get("entity_type"),
		EntityID:   q.Get("entity_id"),
		IP:         q.Get("ip"),
		Outcome:    q.Get("outcome"),
		From:       q.Get("from"),
		To:         q.Get("to"),
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": rows,
		"meta": map[string]any{
			"total":  total,
			"limit":  limit,
			"offset": offset,
			"count":  len(rows),
		},
	})
	return nil
}

// auditAPI records an explicit API audit entry with the token holder as actor
// when the caller did not already supply one.
func (s *Server) auditAPI(r *http.Request, tok *auth.APIToken, e audit.Entry) {
	if e.ActorType == "" && tok != nil && tok.User != nil {
		e.ActorType = "user"
		e.ActorID = tok.User.ID
		e.ActorUsername = tok.User.Handle
		e.ActorRole = string(tok.User.Role)
		e.AuthMethod = "bearer"
	}
	if e.IP == "" {
		if req := audit.RequestFromContext(r.Context()); req != nil && req.IP != "" {
			e.IP = req.IP
		} else {
			e.IP = s.clientIP(r)
		}
	}
	if e.UserAgent == "" {
		if req := audit.RequestFromContext(r.Context()); req != nil && req.UserAgent != "" {
			e.UserAgent = req.UserAgent
		} else {
			e.UserAgent = r.UserAgent()
		}
	}
	if e.Outcome == "" {
		e.Outcome = "success"
	}
	s.auditor().Record(r.Context(), e)
}
