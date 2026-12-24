package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sodapop/ent"
	"sodapop/internal/auth"
	"sodapop/internal/db"
)

type deviceWebHarness struct {
	*v12Harness
	handler http.Handler
}

func newDeviceWebHarness(t *testing.T) *deviceWebHarness {
	t.Helper()
	h := newV12Harness(t)
	renderer, err := NewRenderer()
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}
	h.srv.Render = renderer
	mux := http.NewServeMux()
	h.srv.Register(mux)
	return &deviceWebHarness{v12Harness: h, handler: h.srv.Middleware(mux)}
}

func (h *deviceWebHarness) signedInUser(t *testing.T, handle string) (*ent.User, *auth.SessionResult) {
	t.Helper()
	u, err := h.db.Client.User.Create().
		SetHandle(handle).SetEmail(handle + "@example.com").SetDisplayName(handle).
		SetEmailVerifiedAt(db.Now()).Save(context.Background())
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	res, err := h.srv.Auth.CreateSession(context.Background(), u.ID, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	return u, res
}

func (h *deviceWebHarness) get(t *testing.T, target string, sess *auth.SessionResult) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if sess != nil {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: sess.Token})
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *deviceWebHarness) postForm(t *testing.T, target, code, csrf string, sess *auth.SessionResult) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"code": {code}}
	if csrf != "" {
		form.Set("csrf_token", csrf)
	}
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if sess != nil {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: sess.Token})
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func TestDeviceApprovalPageRequiresLogin(t *testing.T) {
	h := newDeviceWebHarness(t)

	rec := h.get(t, "/auth/device?code=K7M4QX", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("GET unauth = %d, want 303", rec.Code)
	}
	want := "/login?next=" + url.QueryEscape("/auth/device?code=K7M4QX")
	if got := rec.Header().Get("Location"); got != want {
		t.Fatalf("redirect = %q, want %q", got, want)
	}

	rec = h.postForm(t, "/auth/device/approve", "K7M4QX", "csrf", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST approve unauth = %d, want 401", rec.Code)
	}
	rec = h.postForm(t, "/auth/device/deny", "K7M4QX", "csrf", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST deny unauth = %d, want 401", rec.Code)
	}
}

func TestDeviceApprovalPageEntryAndPending(t *testing.T) {
	h := newDeviceWebHarness(t)
	u, sess := h.signedInUser(t, "deviceweb")

	rec := h.get(t, "/auth/device", sess)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="code"`) {
		t.Fatalf("entry page = %d: %s", rec.Code, rec.Body.String())
	}

	start, err := h.srv.Auth.StartDeviceAuthorization(context.Background(), "203.0.113.44", "Kitchen TV")
	if err != nil {
		t.Fatal(err)
	}
	rec = h.get(t, "/auth/device?code="+start.UserCode, sess)
	if rec.Code != http.StatusOK {
		t.Fatalf("pending page = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		start.UserCode, "Kitchen TV", "203.0.113.44", u.Email,
		`action="/auth/device/approve"`, `action="/auth/device/deny"`,
		`name="code"`, `maxlength="9"`, `autocomplete="off"`, `placeholder="ABC123"`,
		`name="csrf_token"`, `value="` + sess.CSRF + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pending page missing %q", want)
		}
	}

	bad := h.get(t, "/auth/device?code=K7M4QI", sess)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid code page = %d, want 400", bad.Code)
	}
	missing := h.get(t, "/auth/device?code=ZZZZZZ", sess)
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("unknown code page = %d, want 400", missing.Code)
	}
}

func TestDeviceApproveDenyCSRFAndSingleUser(t *testing.T) {
	h := newDeviceWebHarness(t)
	u, sess := h.signedInUser(t, "approver")
	_, otherSess := h.signedInUser(t, "other")

	start, err := h.srv.Auth.StartDeviceAuthorization(context.Background(), "127.0.0.1", "Living room TV")
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.postForm(t, "/auth/device/approve", start.UserCode, "", sess); rec.Code != http.StatusForbidden {
		t.Fatalf("approve without CSRF = %d, want 403", rec.Code)
	}
	if rec := h.postForm(t, "/auth/device/approve", start.UserCode, "wrong", sess); rec.Code != http.StatusForbidden {
		t.Fatalf("approve with wrong CSRF = %d, want 403", rec.Code)
	}
	rec := h.postForm(t, "/auth/device/approve", start.UserCode, sess.CSRF, sess)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	if loc != "/auth/device?code="+start.UserCode+"&status=approved" {
		t.Fatalf("approve redirect = %q", loc)
	}
	// Idempotent for the same user.
	if rec := h.postForm(t, "/auth/device/approve", start.UserCode, sess.CSRF, sess); rec.Code != http.StatusSeeOther {
		t.Fatalf("repeat approve = %d: %s", rec.Code, rec.Body.String())
	}
	// Another user cannot hijack an approved request.
	if rec := h.postForm(t, "/auth/device/approve", start.UserCode, otherSess.CSRF, otherSess); rec.Code != http.StatusBadRequest {
		t.Fatalf("other user approve = %d: %s", rec.Code, rec.Body.String())
	}
	page := h.get(t, loc, sess)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Device approved") {
		t.Fatalf("approved page = %d: %s", page.Code, page.Body.String())
	}
	tok, err := h.srv.Auth.PollDeviceAuthorization(context.Background(), start.DeviceCode)
	if err != nil || tok.User.ID != u.ID {
		t.Fatalf("poll after approve = %+v, err %v", tok, err)
	}

	start2, err := h.srv.Auth.StartDeviceAuthorization(context.Background(), "127.0.0.1", "Tablet")
	if err != nil {
		t.Fatal(err)
	}
	rec = h.postForm(t, "/auth/device/deny", start2.UserCode, sess.CSRF, sess)
	if rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/auth/device?code="+start2.UserCode+"&status=denied" {
		t.Fatalf("deny = %d loc=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	page = h.get(t, rec.Header().Get("Location"), sess)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Sign-in cancelled") {
		t.Fatalf("denied page = %d: %s", page.Code, page.Body.String())
	}
	if _, err := h.srv.Auth.PollDeviceAuthorization(context.Background(), start2.DeviceCode); err != auth.ErrDeviceDenied {
		t.Fatalf("poll denied = %v, want ErrDeviceDenied", err)
	}
}

func TestDeviceApproveFailedRateLimit(t *testing.T) {
	h := newDeviceWebHarness(t)
	_, sess := h.signedInUser(t, "failer")
	for i := 0; i < 10; i++ {
		rec := h.postForm(t, "/auth/device/approve", "ZZZZZZ", sess.CSRF, sess)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("failure %d = %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := h.postForm(t, "/auth/device/approve", "ZZZZZZ", sess.CSRF, sess)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "900" {
		t.Fatalf("11th failure = %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
}
