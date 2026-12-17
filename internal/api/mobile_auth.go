package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"sodapop/internal/auth"
)

// mobileAuthExchange redeems the one-time code issued by the OIDC callback
// for a normal database-backed browser session. The response carries the same
// cookie + CSRF pair the existing /api/v1/auth/mobile-token exchange consumes.
func (s *Server) mobileAuthExchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.authRateLimited(w, r, "auth-mobile-exchange") {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.mapError(w, err)
		return
	}
	code := strings.TrimSpace(in.Code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "invalid_code", "the sign-in code is invalid or expired")
		return
	}
	u, err := s.Auth.ConsumeMobileAuthCode(r.Context(), code)
	switch {
	case errors.Is(err, auth.ErrInvalidMobileAuthCode):
		writeError(w, http.StatusBadRequest, "invalid_code", "the sign-in code is invalid or expired")
		return
	case errors.Is(err, auth.ErrAccountDisabled):
		writeError(w, http.StatusForbidden, "account_disabled", "this account is disabled")
		return
	case err != nil:
		s.internal(w, err)
		return
	}
	res, err := s.Auth.CreateSession(r.Context(), u.ID, s.clientIP(r), r.UserAgent())
	if err != nil {
		s.internal(w, err)
		return
	}
	s.Auth.SetSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"session":    res.Token,
		"csrf":       res.CSRF,
		"cookie":     auth.SessionCookie + "=" + res.Token,
		"expires_at": res.ExpiresAt.UTC().Format(time.RFC3339),
	}})
}
