package api

import (
	"net/http"
	"strings"
	"time"

	"sodapop/ent/user"
	"sodapop/internal/audit"
	"sodapop/internal/auth"
	"sodapop/internal/clientip"
)

// passwordToken is the break-glass mobile sign-in. It accepts an email address
// or handle and returns a fresh personal token. Responses are deliberately
// generic so the endpoint cannot be used to discover accounts.
func (s *Server) passwordToken(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.PasswordFallback {
		writeError(w, http.StatusForbidden, "password_login_disabled", "password sign-in is disabled")
		return
	}
	if !s.Limiter.Allow("mobile-login:"+s.clientIP(r), 5, 15*time.Minute) {
		s.auditAPI(r, nil, audit.Entry{Action: "auth.login.failure", EntityType: "user", AuthMethod: "password", Outcome: "denied", HTTPStatus: http.StatusTooManyRequests, Summary: "password API sign-in rate limited", Metadata: map[string]any{"reason": "rate_limited"}})
		w.Header().Set("Retry-After", "900")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many sign-in attempts; try again later")
		return
	}
	var in struct {
		Login    string `json:"login"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return
	}
	login := strings.TrimSpace(strings.ToLower(in.Login))
	if login == "" || in.Password == "" {
		s.auditAPI(r, nil, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: login, AuthMethod: "password", Outcome: "failure", HTTPStatus: http.StatusUnauthorized, Summary: "API login attempt with missing credentials", Metadata: map[string]any{"reason": "missing_credentials"}})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "email or password is incorrect")
		return
	}
	if s.Auth.LoginLocked(r.Context(), login) {
		s.auditAPI(r, nil, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: login, AuthMethod: "password", Outcome: "denied", HTTPStatus: http.StatusUnauthorized, Summary: "API login attempt for locked account " + login, Metadata: map[string]any{"reason": "locked"}})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "email or password is incorrect")
		return
	}
	u, err := s.Auth.Client.User.Query().
		Where(user.Or(
			user.HandleEQ(login),
			user.EmailEQ(login),
		)).
		Only(r.Context())
	if err != nil || u.Status != user.StatusActive || u.PasswordHash == nil ||
		!auth.CheckPassword(*u.PasswordHash, in.Password) {
		_ = s.Auth.RecordLoginFailure(r.Context(), login)
		s.auditAPI(r, nil, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: login, AuthMethod: "password", Outcome: "failure", HTTPStatus: http.StatusUnauthorized, Summary: "failed password API login for " + login, Metadata: map[string]any{"reason": "invalid_credentials"}})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "email or password is incorrect")
		return
	}
	_ = s.Auth.ClearLoginFailures(r.Context(), login)
	if u.EmailVerifiedAt == nil {
		s.auditAPI(r, nil, audit.Entry{Action: "auth.login.failure", EntityType: "user", EntityID: u.ID, ActorUsername: u.Handle, AuthMethod: "password", Outcome: "denied", HTTPStatus: http.StatusForbidden, Summary: "unverified account " + u.Handle + " attempted API login", Metadata: map[string]any{"reason": "email_not_verified"}})
		writeError(w, http.StatusForbidden, "email_not_verified", "verify your email address first")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 60 {
		name = "Android app"
	}
	token, tokRow, err := s.Auth.CreateAPIToken(r.Context(), u.ID, name, []string{"read", "write", "feed"})
	if err != nil {
		s.internal(w, err)
		return
	}
	tokID := ""
	if tokRow != nil {
		tokID = tokRow.ID
	}
	s.auditAPI(r, nil, audit.Entry{Action: "auth.login.success", EntityType: "user", EntityID: u.ID, ActorType: "user", ActorID: u.ID, ActorUsername: u.Handle, ActorRole: string(u.Role), AuthMethod: "password", HTTPStatus: http.StatusOK, Summary: u.Handle + " signed in via password API and minted token " + name, Metadata: map[string]any{"token_name": name, "token_id": tokID}})
	s.auditAPI(r, nil, audit.Entry{Action: "auth.token.create", EntityType: "token", EntityID: tokID, ActorType: "user", ActorID: u.ID, ActorUsername: u.Handle, ActorRole: string(u.Role), AuthMethod: "password", HTTPStatus: http.StatusOK, Summary: u.Handle + " created API token " + name, Metadata: map[string]any{"name": name, "scopes": []string{"read", "write", "feed"}}})
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"token":  token,
		"handle": u.Handle,
	}})
}

// clientIP derives the rate-limit key, trusting X-Forwarded-For only from a
// configured proxy. It must not be used to derive identity.
func (s *Server) clientIP(r *http.Request) string {
	var trusted []string
	if s != nil && s.Cfg != nil {
		trusted = s.Cfg.TrustedProxies
	}
	return clientip.FromRequest(r, trusted)
}
