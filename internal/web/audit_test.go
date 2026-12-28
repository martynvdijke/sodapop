package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sodapop/ent/user"
	"sodapop/internal/audit"
	"sodapop/internal/email"
)

func newAuditHarness(t *testing.T) *v12Harness {
	t.Helper()
	h := newV12Harness(t)
	renderer, err := NewRenderer()
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}
	h.srv.Render = renderer
	return h
}

func webAuditRows(t *testing.T, h *v12Harness, f audit.Filter) []audit.Record {
	t.Helper()
	rows, _, err := audit.New(h.db, nil).Query(context.Background(), f)
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	return rows
}

func TestWebLoginAuditSuccessAndFailure(t *testing.T) {
	h := newAuditHarness(t)
	h.srv.Cfg.PasswordFallback = true
	ctx := context.Background()
	u := h.user(t, "dave")
	hash, err := h.srv.Auth.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := h.db.Client.User.UpdateOneID(u.ID).SetPasswordHash(hash).SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(ctx); err != nil {
		t.Fatalf("update user: %v", err)
	}

	postLogin := func(password string) *httptest.ResponseRecorder {
		form := url.Values{"identifier": {"dave"}, "password": {password}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("User-Agent", "audit-test-agent")
		rec := httptest.NewRecorder()
		h.srv.loginSubmit(rec, req)
		return rec
	}

	if rec := postLogin("wrong-password-value"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad login = %d, want 401", rec.Code)
	}
	fails := webAuditRows(t, h, audit.Filter{Action: "auth.login.failure"})
	if len(fails) != 1 {
		t.Fatalf("failure rows = %d, want 1", len(fails))
	}
	row := fails[0]
	if row.ActorUsername != "dave" || row.Outcome != "failure" || row.AuthMethod != "password" {
		t.Errorf("failure row = %+v", row)
	}
	if row.IP != "198.51.100.7" {
		t.Errorf("ip = %q, want 198.51.100.7 (XFF must not be trusted)", row.IP)
	}
	if strings.Contains(row.Summary+string(row.Metadata), "wrong-password-value") {
		t.Errorf("password leaked into audit: %+v", row)
	}

	if rec := postLogin("correct-horse-battery"); rec.Code != http.StatusFound {
		t.Fatalf("good login = %d, want 302", rec.Code)
	}
	rows := webAuditRows(t, h, audit.Filter{Action: "auth.login.success"})
	if len(rows) != 1 {
		t.Fatalf("success rows = %d, want 1", len(rows))
	}
	if rows[0].ActorUsername != "dave" || rows[0].ActorID != u.ID || rows[0].AuthMethod != "password" {
		t.Errorf("success row = %+v", rows[0])
	}
	if rows[0].IP != "198.51.100.7" || rows[0].UserAgent != "audit-test-agent" {
		t.Errorf("ip/ua = %q/%q", rows[0].IP, rows[0].UserAgent)
	}
}

func TestMiddlewareFallbackAuditAndExplicitMarker(t *testing.T) {
	h := newV12Harness(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mutate/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("POST /explicit/{id}", func(w http.ResponseWriter, r *http.Request) {
		h.srv.audit(r, audit.Entry{
			Action: "test.explicit", EntityType: "thing", EntityID: r.PathValue("id"),
			Summary:  "explicit audit for thing " + r.PathValue("id"),
			Metadata: map[string]any{"thing_id": r.PathValue("id")},
		})
		w.WriteHeader(http.StatusOK)
	})
	wrapped := h.srv.Middleware(mux)

	req := httptest.NewRequest(http.MethodPost, "/mutate/42", nil)
	req.RemoteAddr = "203.0.113.9:5555"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	req.Header.Set("User-Agent", "fallback-agent")
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("mutate = %d, want 201", rec.Code)
	}
	rows := webAuditRows(t, h, audit.Filter{Action: "http.post.*"})
	if len(rows) != 1 {
		t.Fatalf("fallback rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.IP != "203.0.113.9" {
		t.Errorf("fallback ip = %q, want untrusted XFF ignored (203.0.113.9)", row.IP)
	}
	if row.UserAgent != "fallback-agent" || row.Outcome != "success" || row.HTTPStatus != http.StatusCreated {
		t.Errorf("fallback row = %+v", row)
	}
	if !strings.Contains(string(row.Metadata), "/mutate/") {
		t.Errorf("fallback metadata missing route: %s", row.Metadata)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/explicit/7", nil)
	req2.RemoteAddr = "203.0.113.9:5555"
	rec2 := httptest.NewRecorder()
	wrapped.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("explicit = %d", rec2.Code)
	}
	explicit := webAuditRows(t, h, audit.Filter{Action: "test.explicit"})
	if len(explicit) != 1 || explicit[0].EntityID != "7" {
		t.Fatalf("explicit rows = %+v", explicit)
	}
	fallback := webAuditRows(t, h, audit.Filter{Action: "http.post./explicit/*"})
	if len(fallback) != 0 {
		t.Fatalf("explicit request produced a duplicate fallback row: %+v", fallback)
	}
	// Even the http.post.* wildcard filter must not include /explicit.
	allFallback := webAuditRows(t, h, audit.Filter{Action: "http.post.*"})
	for _, r := range allFallback {
		if r.EntityID == "7" {
			t.Errorf("duplicate fallback record for explicitly audited request: %+v", r)
		}
	}
}

func TestAuditAdminViewerRequiresStrictAdminAndFilters(t *testing.T) {
	h := newV12Harness(t)
	renderer, err := NewRenderer()
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}
	h.srv.Render = renderer
	ctx := context.Background()

	writer := audit.New(h.db, nil)
	writer.Record(ctx, audit.Entry{
		Action: "auth.login.failure", ActorUsername: "mallory", IP: "203.0.113.50",
		Outcome: "failure", HTTPStatus: http.StatusUnauthorized,
		Summary: "failed password login for mallory", EntityType: "user",
	})
	writer.Record(ctx, audit.Entry{
		Action: "checkin.create", ActorUsername: "alice", IP: "198.51.100.2",
		Outcome: "success", HTTPStatus: http.StatusCreated,
		Summary: "alice logged check-in #abc", EntityType: "checkin", EntityID: "abc",
	})

	regular := h.user(t, "regular")
	regular, err = h.db.Client.User.UpdateOneID(regular.ID).SetRole(user.RoleUser).Save(ctx)
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	admin := h.user(t, "admin")
	admin, err = h.db.Client.User.UpdateOneID(admin.ID).SetRole(user.RoleAdmin).Save(ctx)
	if err != nil {
		t.Fatalf("admin role: %v", err)
	}

	handler := h.srv.requireAdminStrict(h.srv.adminAuditPage)
	req := h.request(http.MethodGet, "/admin/audit?action=checkin.create&actor=alice&ip=198.51.100.2", regular, nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("regular admin audit = %d, want 403", rec.Code)
	}

	req = h.request(http.MethodGet, "/admin/audit?action=checkin.create&actor=alice&ip=198.51.100.2", admin, nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin audit view = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "alice logged check-in #abc") || !strings.Contains(body, "checkin.create") {
		t.Errorf("viewer missing matching row: %s", body)
	}
	if strings.Contains(body, "failed password login for mallory") {
		t.Errorf("viewer ignored action/actor/ip filter: %s", body)
	}

	// Unfiltered viewer shows both rows, newest first (checkin row was second).
	req = h.request(http.MethodGet, "/admin/audit", admin, nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	body = rec.Body.String()
	if !strings.Contains(body, "failed password login for mallory") || !strings.Contains(body, "alice logged check-in #abc") {
		t.Errorf("unfiltered viewer missing rows")
	}
	if strings.Index(body, "alice logged check-in #abc") > strings.Index(body, "failed password login for mallory") {
		t.Errorf("viewer is not newest first")
	}

	// Redaction: a stored secret value must never reach the rendered page.
	writer.Record(ctx, audit.Entry{
		Action: "test.viewer_redaction", ActorUsername: "admin",
		Summary:  "viewer redaction check",
		Metadata: map[string]any{"password": "topsecret-value", "safe_field": "ok-to-show"},
	})
	req = h.request(http.MethodGet, "/admin/audit?action=test.viewer_redaction", admin, nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	body = rec.Body.String()
	if strings.Contains(body, "topsecret-value") {
		t.Errorf("viewer leaked secret value")
	}
	if !strings.Contains(body, "[redacted]") || !strings.Contains(body, "ok-to-show") {
		t.Errorf("viewer missing redacted/safe metadata")
	}
}

func TestWebExplicitAuditRecordsMetadataAndNoRawBodySecrets(t *testing.T) {
	h := newAuditHarness(t)
	h.srv.Cfg.PasswordFallback = true
	h.srv.Mailer = email.New(h.srv.Cfg, h.db, h.srv.Log)
	// Register endpoint with a password must record the account but never the password.
	form := url.Values{
		"handle": {"erin"}, "email": {"erin@example.com"}, "display_name": {"Erin"},
		"password": {"super-secret-registration-password"},
	}
	req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "198.51.100.30:1111"
	rec := httptest.NewRecorder()
	h.srv.registerSubmit(rec, req)
	if rec.Code != http.StatusOK && rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Fatalf("register = %d body %s", rec.Code, rec.Body.String())
	}
	rows := webAuditRows(t, h, audit.Filter{Action: "auth.register.success"})
	if len(rows) != 1 {
		t.Fatalf("register audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ActorUsername != "erin" || row.IP != "198.51.100.30" {
		t.Errorf("register audit = %+v", row)
	}
	blob := row.Summary + string(row.Metadata)
	if strings.Contains(blob, "super-secret-registration-password") {
		t.Errorf("registration password leaked: %s", blob)
	}
	var meta map[string]any
	if err := json.Unmarshal(row.Metadata, &meta); err != nil {
		t.Fatalf("metadata json: %v", err)
	}
	if meta["handle"] != "erin" {
		t.Errorf("metadata = %v", meta)
	}
	// Session cookie from the response must not appear in the audit row.
	for _, c := range rec.Result().Cookies() {
		if strings.Contains(blob, c.Value) {
			t.Errorf("session cookie %s leaked into audit", c.Name)
		}
	}
}
