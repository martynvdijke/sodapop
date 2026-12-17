package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sodapop/ent"
	"sodapop/ent/session"
	"sodapop/ent/user"
	"sodapop/internal/auth"
	"sodapop/internal/db"
)

func makeMobileUser(t *testing.T, h *harness, handle string, status user.Status) *ent.User {
	t.Helper()
	u, err := h.server.DB.Client.User.Create().
		SetHandle(handle).
		SetEmail(handle + "@example.com").
		SetDisplayName("Mobile User").
		SetStatus(status).
		SetEmailVerifiedAt(db.Now()).
		Save(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u
}

func TestMobileAuthExchangeSuccessAndSingleUse(t *testing.T) {
	h := newAuthHarness(t)
	u := makeMobileUser(t, h, "mobile_ok", user.StatusActive)
	code, err := h.server.Auth.CreateMobileAuthCode(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	body, _ := json.Marshal(map[string]string{"code": code})
	rec := h.do(t, http.MethodPost, "/api/v1/auth/mobile/exchange", string(body), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("exchange = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data struct {
			Session   string `json:"session"`
			CSRF      string `json:"csrf"`
			Cookie    string `json:"cookie"`
			ExpiresAt string `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	d := payload.Data
	if d.Session == "" || d.CSRF == "" || d.Cookie != auth.SessionCookie+"="+d.Session {
		t.Fatalf("unexpected exchange payload: %+v", d)
	}
	expires, err := time.Parse(time.RFC3339, d.ExpiresAt)
	if err != nil {
		t.Fatalf("expires_at: %v", err)
	}
	if delta := time.Until(expires); delta < 59*time.Minute || delta > 61*time.Minute {
		t.Fatalf("session lifetime = %v, want ~1h", delta)
	}

	cookies := rec.Result().Cookies()
	var sessionCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == auth.SessionCookie {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("exchange did not set sd_session cookie")
	}
	if sessionCookie.Value != d.Session || sessionCookie.MaxAge != 3600 ||
		!sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode || sessionCookie.Path != "/" {
		t.Fatalf("session cookie = %+v", sessionCookie)
	}

	ctx := context.Background()
	row, err := h.server.DB.Client.Session.Query().
		Where(session.TokenHash(auth.HashToken(d.Session))).
		Only(ctx)
	if err != nil {
		t.Fatalf("session row: %v", err)
	}
	if row.UserID != u.ID || row.CsrfToken != d.CSRF || row.ExpiresAt != d.ExpiresAt {
		t.Fatalf("session row = %+v", row)
	}

	// The returned cookie + CSRF drive the existing device-token exchange.
	tokenReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/mobile-token", nil)
	tokenReq.Header.Set("Cookie", d.Cookie)
	tokenReq.Header.Set("X-CSRF-Token", d.CSRF)
	tokenRec := httptest.NewRecorder()
	h.mux.ServeHTTP(tokenRec, tokenReq)
	if tokenRec.Code != http.StatusCreated || !strings.Contains(tokenRec.Body.String(), `"token":"sd_`) {
		t.Fatalf("mobile-token = %d: %s", tokenRec.Code, tokenRec.Body.String())
	}

	// The one-time code cannot be replayed.
	replay := h.do(t, http.MethodPost, "/api/v1/auth/mobile/exchange", string(body), false)
	if replay.Code != http.StatusBadRequest || !containsCode(replay.Body.Bytes(), "invalid_code") {
		t.Fatalf("replay = %d: %s", replay.Code, replay.Body.String())
	}
	if n, err := h.server.DB.Client.Session.Query().Where(session.UserID(u.ID)).Count(ctx); err != nil || n != 1 {
		t.Fatalf("sessions = %d (err %v), want 1", n, err)
	}
}

func TestMobileAuthExchangeRejectsExpiredCode(t *testing.T) {
	h := newAuthHarness(t)
	u := makeMobileUser(t, h, "mobile_expired", user.StatusActive)
	code, err := h.server.Auth.CreateMobileAuthCode(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	if _, err := h.server.DB.SQL.ExecContext(context.Background(),
		`UPDATE mobile_auth_codes SET expires_at = ? WHERE code_hash = ?`,
		past, auth.HashToken(code)); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": code})
	rec := h.do(t, http.MethodPost, "/api/v1/auth/mobile/exchange", string(body), false)
	if rec.Code != http.StatusBadRequest || !containsCode(rec.Body.Bytes(), "invalid_code") {
		t.Fatalf("expired exchange = %d: %s", rec.Code, rec.Body.String())
	}
	if n, err := h.server.DB.Client.Session.Query().Where(session.UserID(u.ID)).Count(context.Background()); err != nil || n != 0 {
		t.Fatalf("sessions = %d (err %v), want 0", n, err)
	}
}

func TestMobileAuthExchangeRejectsBadAndDisabledCodes(t *testing.T) {
	h := newAuthHarness(t)
	for _, body := range []string{`{"code":"not-a-real-code"}`, `{"code":"   "}`} {
		rec := h.do(t, http.MethodPost, "/api/v1/auth/mobile/exchange", body, false)
		if rec.Code != http.StatusBadRequest || !containsCode(rec.Body.Bytes(), "invalid_code") {
			t.Errorf("%s: got %d %s", body, rec.Code, rec.Body.String())
		}
	}

	u := makeMobileUser(t, h, "mobile_disabled", user.StatusSuspended)
	code, err := h.server.Auth.CreateMobileAuthCode(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	body, _ := json.Marshal(map[string]string{"code": code})
	rec := h.do(t, http.MethodPost, "/api/v1/auth/mobile/exchange", string(body), false)
	if rec.Code != http.StatusForbidden || !containsCode(rec.Body.Bytes(), "account_disabled") {
		t.Fatalf("disabled exchange = %d: %s", rec.Code, rec.Body.String())
	}
	if n, err := h.server.DB.Client.Session.Query().Where(session.UserID(u.ID)).Count(context.Background()); err != nil || n != 0 {
		t.Fatalf("sessions = %d (err %v), want 0", n, err)
	}
}
