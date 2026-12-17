package auth

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"sodapop/ent/session"
)

func TestSessionSlidingExpiration(t *testing.T) {
	s, _ := newTestService(t)
	s.Cfg.SessionTTL = 24 * time.Hour
	ctx := context.Background()
	u := createUser(t, s, "slider", "slider@example.test", "originalpass")

	res, err := s.CreateSession(ctx, u.ID, "192.0.2.1", "agent")
	if err != nil {
		t.Fatal(err)
	}
	expires := res.ExpiresAt
	if delta := time.Until(expires); delta < 23*time.Hour || delta > 25*time.Hour {
		t.Fatalf("new session lifetime = %v, want ~24h", delta)
	}

	// Remaining below half the TTL extends to a full TTL from now.
	short := time.Now().UTC().Add(6 * time.Hour).Format(time.RFC3339)
	if _, err := s.Client.Session.Update().
		Where(session.TokenHash(HashToken(res.Token))).
		SetExpiresAt(short).
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: res.Token})
	sess, gotUser, err := s.CurrentSession(ctx, req)
	if err != nil {
		t.Fatalf("CurrentSession: %v", err)
	}
	if gotUser.ID != u.ID {
		t.Fatalf("user = %q, want %q", gotUser.ID, u.ID)
	}
	extended, err := time.Parse(time.RFC3339, sess.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if delta := time.Until(extended); delta < 23*time.Hour || delta > 25*time.Hour {
		t.Fatalf("slid session lifetime = %v, want ~24h", delta)
	}
	row, err := s.Client.Session.Query().Where(session.TokenHash(HashToken(res.Token))).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := time.Parse(time.RFC3339, row.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if delta := time.Until(persisted); delta < 23*time.Hour || delta > 25*time.Hour {
		t.Fatalf("persisted session lifetime = %v, want ~24h", delta)
	}

	// Remaining above half the TTL is left alone.
	stillFresh := time.Now().UTC().Add(16 * time.Hour).Format(time.RFC3339)
	if _, err := s.Client.Session.UpdateOneID(sess.ID).SetExpiresAt(stillFresh).Save(ctx); err != nil {
		t.Fatal(err)
	}
	sess, _, err = s.CurrentSession(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if sess.ExpiresAt != stillFresh {
		t.Fatalf("fresh session expiry changed to %q, want %q", sess.ExpiresAt, stillFresh)
	}
}

func TestSessionExpiredIsDeleted(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	u := createUser(t, s, "expired", "expired@example.test", "originalpass")
	res, err := s.CreateSession(ctx, u.ID, "192.0.2.1", "agent")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	if _, err := s.Client.Session.Update().
		Where(session.TokenHash(HashToken(res.Token))).
		SetExpiresAt(past).
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: res.Token})
	if _, _, err := s.CurrentSession(ctx, req); err != sql.ErrNoRows {
		t.Fatalf("CurrentSession error = %v, want sql.ErrNoRows", err)
	}
	if n := countSessions(t, s, u.ID); n != 0 {
		t.Fatalf("expired sessions left = %d, want 0", n)
	}
}

func TestSessionCookieUsesConfiguredTTL(t *testing.T) {
	s, _ := newTestService(t)
	s.Cfg.SessionTTL = 90 * 24 * time.Hour
	ctx := context.Background()
	u := createUser(t, s, "cookie", "cookie@example.test", "originalpass")
	res, err := s.CreateSession(ctx, u.ID, "192.0.2.1", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if delta := time.Until(res.ExpiresAt); delta < 89*24*time.Hour || delta > 91*24*time.Hour {
		t.Fatalf("session expiry delta = %v, want ~90d", delta)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	s.SetSessionCookie(rec, req, res.Token, res.ExpiresAt)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != SessionCookie || c.Value != res.Token {
		t.Fatalf("cookie = %s=%s", c.Name, c.Value)
	}
	if c.MaxAge != 90*24*3600 {
		t.Fatalf("MaxAge = %d, want %d", c.MaxAge, 90*24*3600)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("cookie flags = %+v", c)
	}
}
