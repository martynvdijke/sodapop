package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sodapop/ent/apitoken"
	"sodapop/ent/user"
	"sodapop/internal/auth"
	"sodapop/internal/db"
)

type deviceStartPayload struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type deviceErrorPayload struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type deviceTokenPayload struct {
	Token     string `json:"token"`
	TokenType string `json:"token_type"`
	ExpiresIn int    `json:"expires_in"`
	User      struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
		Email    string `json:"email"`
		Role     string `json:"role"`
	} `json:"user"`
}

func startDeviceRequest(t *testing.T, h *harness, body string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(t, http.MethodPost, "/auth/device/start", body, false)
}

func pollDeviceRequest(t *testing.T, h *harness, deviceCode string) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"device_code": deviceCode})
	return h.do(t, http.MethodPost, "/auth/device/poll", string(raw), false)
}

func decodeStart(t *testing.T, rec *httptest.ResponseRecorder) deviceStartPayload {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body.String())
	}
	var out deviceStartPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	return out
}

func TestDevicePairingStartPendingApprovePollSingleUse(t *testing.T) {
	h := newAuthHarness(t)
	u := makeMobileUser(t, h, "device_ok", user.StatusActive)

	rec := startDeviceRequest(t, h, `{"device_name":"Living room TV"}`)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("start Cache-Control = %q, want no-store", got)
	}
	start := decodeStart(t, rec)
	if len(start.DeviceCode) != 43 {
		t.Errorf("device_code length = %d, want 43", len(start.DeviceCode))
	}
	if len(start.UserCode) != 6 {
		t.Errorf("user_code = %q, want 6 chars", start.UserCode)
	}
	if start.VerificationURI != "http://localhost/auth/device" {
		t.Errorf("verification_uri = %q", start.VerificationURI)
	}
	if start.VerificationURIComplete != "http://localhost/auth/device?code="+start.UserCode {
		t.Errorf("verification_uri_complete = %q", start.VerificationURIComplete)
	}
	if start.ExpiresIn != 600 || start.Interval != 2 {
		t.Errorf("expires_in/interval = %d/%d", start.ExpiresIn, start.Interval)
	}

	ctx := context.Background()
	var deviceHash, userHash, name string
	if err := h.server.DB.SQL.QueryRowContext(ctx,
		`SELECT device_code_hash, user_code_hash, device_name FROM device_authorizations`).
		Scan(&deviceHash, &userHash, &name); err != nil {
		t.Fatalf("row: %v", err)
	}
	if deviceHash != auth.HashToken(start.DeviceCode) || userHash != auth.HashToken(start.UserCode) {
		t.Fatal("codes were not stored hashed")
	}
	if name != "Living room TV" {
		t.Fatalf("device name = %q", name)
	}

	pending := pollDeviceRequest(t, h, start.DeviceCode)
	if pending.Code != http.StatusBadRequest || pending.Header().Get("Retry-After") != "2" ||
		pending.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("pending poll = %d headers=%v body=%s", pending.Code, pending.Header(), pending.Body.String())
	}
	var derr deviceErrorPayload
	if err := json.Unmarshal(pending.Body.Bytes(), &derr); err != nil || derr.Error != "authorization_pending" {
		t.Fatalf("pending payload = %s", pending.Body.String())
	}

	slow := pollDeviceRequest(t, h, start.DeviceCode)
	if slow.Code != http.StatusBadRequest || slow.Header().Get("Retry-After") != "5" {
		t.Fatalf("slow poll = %d headers=%v body=%s", slow.Code, slow.Header(), slow.Body.String())
	}
	if err := json.Unmarshal(slow.Body.Bytes(), &derr); err != nil || derr.Error != "slow_down" {
		t.Fatalf("slow payload = %s", slow.Body.String())
	}

	if err := h.server.Auth.ApproveDeviceAuthorization(ctx, u.ID, start.UserCode); err != nil {
		t.Fatalf("approve: %v", err)
	}
	success := pollDeviceRequest(t, h, start.DeviceCode)
	if success.Code != http.StatusOK || success.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("poll approved = %d: %s", success.Code, success.Body.String())
	}
	var tok deviceTokenPayload
	if err := json.Unmarshal(success.Body.Bytes(), &tok); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok.Token, "sd_") || tok.TokenType != "Bearer" {
		t.Fatalf("token payload = %+v", tok)
	}
	if tok.User.ID != u.ID || tok.User.Username != "device_ok" || tok.User.Email != "device_ok@example.com" ||
		tok.User.Name != "Mobile User" || tok.User.Role != "user" {
		t.Fatalf("user payload = %+v", tok.User)
	}

	tokenRow, err := h.server.DB.Client.APIToken.Query().
		Where(apitoken.TokenHash(auth.HashToken(tok.Token))).Only(ctx)
	if err != nil {
		t.Fatalf("token row: %v", err)
	}
	if tokenRow.Name != "Paired: Living room TV" || tokenRow.Scopes != "read,write,feed" {
		t.Fatalf("token row = %+v", tokenRow)
	}

	// The minted token authenticates the normal API.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	meRec := httptest.NewRecorder()
	h.mux.ServeHTTP(meRec, req)
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), `"handle":"device_ok"`) {
		t.Fatalf("minted token /me = %d: %s", meRec.Code, meRec.Body.String())
	}

	// The approved code can be consumed only once.
	replay := pollDeviceRequest(t, h, start.DeviceCode)
	if replay.Code != http.StatusBadRequest {
		t.Fatalf("replay = %d: %s", replay.Code, replay.Body.String())
	}
	if err := json.Unmarshal(replay.Body.Bytes(), &derr); err != nil || derr.Error != "invalid_grant" {
		t.Fatalf("replay payload = %s", replay.Body.String())
	}
}

func TestDevicePairingDenyAndExpiryAndInvalid(t *testing.T) {
	h := newAuthHarness(t)
	u := makeMobileUser(t, h, "device_deny", user.StatusActive)
	ctx := context.Background()

	denied := decodeStart(t, startDeviceRequest(t, h, `{"device_name":"TV"}`))
	if err := h.server.Auth.DenyDeviceAuthorization(ctx, u.ID, denied.UserCode); err != nil {
		t.Fatalf("deny: %v", err)
	}
	rec := pollDeviceRequest(t, h, denied.DeviceCode)
	var derr deviceErrorPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &derr); err != nil || rec.Code != http.StatusBadRequest || derr.Error != "access_denied" {
		t.Fatalf("denied poll = %d %s", rec.Code, rec.Body.String())
	}

	expired := decodeStart(t, startDeviceRequest(t, h, `{"device_name":"TV"}`))
	if _, err := h.server.DB.SQL.ExecContext(ctx,
		`UPDATE device_authorizations SET expires_at = ? WHERE device_code_hash = ?`,
		time.Now().UTC().Unix()-1, auth.HashToken(expired.DeviceCode)); err != nil {
		t.Fatal(err)
	}
	rec = pollDeviceRequest(t, h, expired.DeviceCode)
	if err := json.Unmarshal(rec.Body.Bytes(), &derr); err != nil || rec.Code != http.StatusBadRequest || derr.Error != "expired_token" {
		t.Fatalf("expired poll = %d %s", rec.Code, rec.Body.String())
	}

	for _, code := range []string{"not-a-real-code", ""} {
		rec = pollDeviceRequest(t, h, code)
		if err := json.Unmarshal(rec.Body.Bytes(), &derr); err != nil || rec.Code != http.StatusBadRequest || derr.Error != "invalid_grant" {
			t.Fatalf("bad poll %q = %d %s", code, rec.Code, rec.Body.String())
		}
	}

	// A bad start body is rejected as invalid JSON.
	bad := startDeviceRequest(t, h, `{`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad start body = %d: %s", bad.Code, bad.Body.String())
	}
}

func TestDevicePairingDisabledOrDeletedApprover(t *testing.T) {
	h := newAuthHarness(t)
	ctx := context.Background()
	start := decodeStart(t, startDeviceRequest(t, h, `{}`))

	suspended := makeMobileUser(t, h, "device_suspended", user.StatusSuspended)
	if err := h.server.Auth.ApproveDeviceAuthorization(ctx, suspended.ID, start.UserCode); err != nil {
		t.Fatalf("approve: %v", err)
	}
	rec := pollDeviceRequest(t, h, start.DeviceCode)
	var derr deviceErrorPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &derr); err != nil || derr.Error != "access_denied" {
		t.Fatalf("disabled poll = %d %s", rec.Code, rec.Body.String())
	}
	if n, err := h.server.DB.Client.APIToken.Query().Where(apitoken.UserID(suspended.ID)).Count(ctx); err != nil || n != 0 {
		t.Fatalf("disabled user tokens = %d (err %v), want 0", n, err)
	}

	start2 := decodeStart(t, startDeviceRequest(t, h, `{}`))
	gone := makeMobileUser(t, h, "device_gone", user.StatusActive)
	if err := h.server.Auth.ApproveDeviceAuthorization(ctx, gone.ID, start2.UserCode); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if _, err := h.server.DB.Client.User.UpdateOneID(gone.ID).SetDeletedAt(db.Now()).Save(ctx); err != nil {
		t.Fatal(err)
	}
	rec = pollDeviceRequest(t, h, start2.DeviceCode)
	if err := json.Unmarshal(rec.Body.Bytes(), &derr); err != nil || derr.Error != "access_denied" {
		t.Fatalf("deleted poll = %d %s", rec.Code, rec.Body.String())
	}
}

func TestDevicePairingStartRateLimit(t *testing.T) {
	h := newAuthHarness(t)
	for i := 0; i < 5; i++ {
		rec := startDeviceRequest(t, h, `{"device_name":"TV"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("start %d = %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := startDeviceRequest(t, h, `{"device_name":"TV"}`)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("6th start = %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
}

func TestDevicePairingPollRateLimit(t *testing.T) {
	h := newAuthHarness(t)
	for i := 0; i < 60; i++ {
		rec := pollDeviceRequest(t, h, "missing-code")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("poll %d = %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := pollDeviceRequest(t, h, "missing-code")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("61st poll = %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
}
