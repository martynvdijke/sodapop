package auth

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMobileAuthCodeExpiryAndHashAtRest(t *testing.T) {
	s, database := newTestService(t)
	ctx := context.Background()
	u := createUser(t, s, "mobilecode", "mobilecode@example.test", "originalpass")
	code, err := s.CreateMobileAuthCode(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var storedHash string
	var expiresText string
	if err := database.SQL.QueryRowContext(ctx,
		`SELECT code_hash, expires_at FROM mobile_auth_codes WHERE user_id = ?`, u.ID).
		Scan(&storedHash, &expiresText); err != nil {
		t.Fatal(err)
	}
	if storedHash != HashToken(code) || storedHash == code {
		t.Fatalf("stored hash = %q, want SHA-256 digest of code", storedHash)
	}
	expires, err := time.Parse(time.RFC3339, expiresText)
	if err != nil {
		t.Fatal(err)
	}
	if delta := time.Until(expires); delta < time.Minute || delta > 3*time.Minute {
		t.Fatalf("expiry delta = %v, want ~2m", delta)
	}

	past := time.Now().UTC().Add(-time.Second).Format(time.RFC3339)
	if _, err := database.SQL.ExecContext(ctx,
		`UPDATE mobile_auth_codes SET expires_at = ? WHERE code_hash = ?`, past, storedHash); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeMobileAuthCode(ctx, code); err != ErrInvalidMobileAuthCode {
		t.Fatalf("expired consume error = %v, want ErrInvalidMobileAuthCode", err)
	}
}

func TestMobileAuthCodeConcurrentConsumeSingleWinner(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	u := createUser(t, s, "mobile_race", "mobile_race@example.test", "originalpass")
	code, err := s.CreateMobileAuthCode(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 6
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := s.ConsumeMobileAuthCode(ctx, code)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	successes := 0
	for err := range errs {
		if err == nil {
			successes++
		} else if err != ErrInvalidMobileAuthCode {
			t.Errorf("concurrent consume error = %v, want ErrInvalidMobileAuthCode", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful consumptions = %d, want exactly 1", successes)
	}
}
