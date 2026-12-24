package auth

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"sodapop/ent/user"
	"sodapop/internal/db"
)

func TestNormalizeDeviceCode(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"K7M4QX", "K7M4QX"},
		{"  k7m-4qx ", "K7M4QX"},
		{"k7m_4_qx", "K7M4QX"},
		{"K7MLQX", "K7MLQX"}, // L is in the alphabet
		{"ABCDEF", "ABCDEF"},
		{"K7M4QI", ""}, // I excluded
		{"K7M4QO", ""}, // O excluded
		{"K7M40X", ""}, // 0 excluded
		{"K7M41X", ""}, // 1 excluded
		{"K7M4Q", ""},
		{"K7M4QX9", ""},
		{"K7M4QX!", ""},
		{"", ""},
		{"ABC-12", ""},
	}
	for _, tt := range tests {
		if got := NormalizeDeviceCode(tt.raw); got != tt.want {
			t.Errorf("NormalizeDeviceCode(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestDeviceStartStoresOnlyHashes(t *testing.T) {
	s, database := newTestService(t)
	ctx := context.Background()
	start, err := s.StartDeviceAuthorization(ctx, "203.0.113.7", strings.Repeat("x", 260))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if len(start.DeviceCode) != 43 {
		t.Fatalf("device code length = %d, want 43", len(start.DeviceCode))
	}
	if len(start.UserCode) != 6 {
		t.Fatalf("user code length = %d, want 6", len(start.UserCode))
	}
	for _, r := range start.UserCode {
		if !strings.ContainsRune(deviceUserCodeAlphabet, r) {
			t.Fatalf("user code %q has disallowed rune %q", start.UserCode, r)
		}
	}
	if start.VerificationURI != "https://sodapop.test/auth/device" {
		t.Errorf("verification_uri = %q", start.VerificationURI)
	}
	if !strings.Contains(start.VerificationURIComplete, "?code="+start.UserCode) {
		t.Errorf("verification_uri_complete = %q", start.VerificationURIComplete)
	}
	if start.ExpiresIn != 600 || start.Interval != 2 {
		t.Errorf("expires_in/interval = %d/%d, want 600/2", start.ExpiresIn, start.Interval)
	}

	var deviceHash, userHash, deviceName, ip string
	var createdAt, expiresAt int64
	if err := database.SQL.QueryRowContext(ctx,
		`SELECT device_code_hash, user_code_hash, device_name, ip, created_at, expires_at
		 FROM device_authorizations`).
		Scan(&deviceHash, &userHash, &deviceName, &ip, &createdAt, &expiresAt); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if deviceHash != HashToken(start.DeviceCode) || deviceHash == start.DeviceCode {
		t.Errorf("device hash not stored hashed")
	}
	if userHash != HashToken(start.UserCode) || userHash == start.UserCode {
		t.Errorf("user hash not stored hashed")
	}
	if len([]rune(deviceName)) != 200 {
		t.Errorf("device name length = %d, want 200", len([]rune(deviceName)))
	}
	if ip != "203.0.113.7" {
		t.Errorf("ip = %q", ip)
	}
	if expiresAt-createdAt != 600 {
		t.Errorf("expiry delta = %d, want 600", expiresAt-createdAt)
	}
}

func TestDeviceAuthorizationLifecycle(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	u := createUser(t, s, "pairer", "pairer@example.test", "originalpass")
	start, err := s.StartDeviceAuthorization(ctx, "127.0.0.1", "Living room TV")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := s.PollDeviceAuthorization(ctx, start.DeviceCode); err != ErrDevicePending {
		t.Fatalf("first poll error = %v, want ErrDevicePending", err)
	}
	// Immediate second poll is slow_down.
	if _, err := s.PollDeviceAuthorization(ctx, start.DeviceCode); err != ErrDeviceSlowDown {
		t.Fatalf("second poll error = %v, want ErrDeviceSlowDown", err)
	}
	if err := s.ApproveDeviceAuthorization(ctx, u.ID, start.UserCode); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Repeating approval for the same user is idempotent.
	if err := s.ApproveDeviceAuthorization(ctx, u.ID, start.UserCode); err != nil {
		t.Fatalf("idempotent approve: %v", err)
	}
	req, err := s.GetDeviceRequest(ctx, start.UserCode)
	if err != nil {
		t.Fatalf("get request: %v", err)
	}
	if req.State != "approved" || req.DeviceName != "Living room TV" || req.IP != "127.0.0.1" {
		t.Fatalf("unexpected request view: %+v", req)
	}
	tok, err := s.PollDeviceAuthorization(ctx, start.DeviceCode)
	if err != nil {
		t.Fatalf("poll approved: %v", err)
	}
	if !strings.HasPrefix(tok.Token, TokenPrefix) || tok.User.ID != u.ID || tok.DeviceName != "Living room TV" {
		t.Fatalf("unexpected token: %+v", tok)
	}
	if _, err := s.PollDeviceAuthorization(ctx, start.DeviceCode); err != ErrDeviceInvalid {
		t.Fatalf("replay poll error = %v, want ErrDeviceInvalid", err)
	}
	row, err := s.Client.APIToken.Query().Where().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(row) != 1 || row[0].Name != "Paired: Living room TV" || row[0].Scopes != "read,write,feed" {
		t.Fatalf("token row = %+v", row)
	}
}

func TestDeviceAuthorizationDenyExpireAndDisabled(t *testing.T) {
	s, database := newTestService(t)
	ctx := context.Background()
	u := createUser(t, s, "denyer", "denyer@example.test", "originalpass")

	denied, err := s.StartDeviceAuthorization(ctx, "127.0.0.1", "Phone")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DenyDeviceAuthorization(ctx, u.ID, denied.UserCode); err != nil {
		t.Fatalf("deny: %v", err)
	}
	if err := s.DenyDeviceAuthorization(ctx, u.ID, denied.UserCode); err != nil {
		t.Fatalf("idempotent deny: %v", err)
	}
	if err := s.ApproveDeviceAuthorization(ctx, u.ID, denied.UserCode); err != ErrDeviceInvalid {
		t.Fatalf("approve after deny = %v, want ErrDeviceInvalid", err)
	}
	if _, err := s.PollDeviceAuthorization(ctx, denied.DeviceCode); err != ErrDeviceDenied {
		t.Fatalf("poll denied = %v, want ErrDeviceDenied", err)
	}

	expired, err := s.StartDeviceAuthorization(ctx, "127.0.0.1", "TV")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx,
		`UPDATE device_authorizations SET expires_at = ? WHERE device_code_hash = ?`,
		time.Now().UTC().Unix()-1, HashToken(expired.DeviceCode)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PollDeviceAuthorization(ctx, expired.DeviceCode); err != ErrDeviceExpired {
		t.Fatalf("poll expired = %v, want ErrDeviceExpired", err)
	}
	if err := s.ApproveDeviceAuthorization(ctx, u.ID, expired.UserCode); err != ErrDeviceInvalid {
		t.Fatalf("approve expired = %v, want ErrDeviceInvalid", err)
	}

	disabledUser, err := s.Client.User.Create().
		SetHandle("disabledpair").SetEmail("disabledpair@example.test").
		SetDisplayName("Disabled").SetStatus(user.StatusSuspended).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := s.StartDeviceAuthorization(ctx, "127.0.0.1", "TV")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveDeviceAuthorization(ctx, disabledUser.ID, disabled.UserCode); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PollDeviceAuthorization(ctx, disabled.DeviceCode); err != ErrDeviceDenied {
		t.Fatalf("poll disabled user = %v, want ErrDeviceDenied", err)
	}

	deletedUser := createUser(t, s, "deletedpair", "deletedpair@example.test", "originalpass")
	deleted, err := s.StartDeviceAuthorization(ctx, "127.0.0.1", "TV")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveDeviceAuthorization(ctx, deletedUser.ID, deleted.UserCode); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Client.User.UpdateOneID(deletedUser.ID).SetDeletedAt(db.Now()).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PollDeviceAuthorization(ctx, deleted.DeviceCode); err != ErrDeviceDenied {
		t.Fatalf("poll deleted user = %v, want ErrDeviceDenied", err)
	}
}

func TestDeviceAuthorizationConcurrentConsumeSingleWinner(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	u := createUser(t, s, "racedevice", "racedevice@example.test", "originalpass")
	start, err := s.StartDeviceAuthorization(ctx, "127.0.0.1", "TV")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ApproveDeviceAuthorization(ctx, u.ID, start.UserCode); err != nil {
		t.Fatal(err)
	}
	const workers = 6
	startCh := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startCh
			_, err := s.PollDeviceAuthorization(ctx, start.DeviceCode)
			errs <- err
		}()
	}
	close(startCh)
	wg.Wait()
	close(errs)
	successes := 0
	for err := range errs {
		if err == nil {
			successes++
		} else if err != ErrDeviceInvalid && err != ErrDevicePending && err != ErrDeviceSlowDown {
			t.Errorf("unexpected concurrent poll error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful polls = %d, want exactly 1", successes)
	}
}
