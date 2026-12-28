package web

import (
	"net/http"
	"strconv"

	"sodapop/internal/audit"
	"sodapop/internal/clientip"
)

// audit records one explicit semantic audit entry. Missing actor fields are
// filled from the web session user, IP from the trusted-proxy-aware helper,
// and request fields from the request audit context when present.
func (s *Server) audit(r *http.Request, e audit.Entry) {
	if e.ActorType == "" {
		if u := UserFromContext(r); u != nil {
			e.ActorType = "user"
			e.ActorID = u.ID
			e.ActorUsername = u.Handle
			e.ActorRole = string(u.Role)
			if e.AuthMethod == "" {
				e.AuthMethod = "session"
			}
		}
	}
	if e.IP == "" {
		req := audit.RequestFromContext(r.Context())
		if req != nil && req.IP != "" {
			e.IP = req.IP
		} else {
			var trusted []string
			if s != nil && s.Cfg != nil {
				trusted = s.Cfg.TrustedProxies
			}
			e.IP = clientip.FromRequest(r, trusted)
		}
	}
	if e.UserAgent == "" {
		e.UserAgent = r.UserAgent()
	}
	if e.Outcome == "" {
		e.Outcome = "success"
	}
	s.auditor().Record(r.Context(), e)
}

// auditDenied records an authorization or validation failure on a mutating
// request. It keeps the attempted actor snapshot when one is known.
func (s *Server) auditDenied(r *http.Request, e audit.Entry) {
	e.Outcome = "denied"
	if e.HTTPStatus == 0 {
		e.HTTPStatus = http.StatusForbidden
	}
	s.audit(r, e)
}

// intID formats a numeric entity id for the string audit column.
func intID(v int) string { return strconv.Itoa(v) }
