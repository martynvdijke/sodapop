package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"sodapop/ent"
	"sodapop/ent/user"
)

const (
	// MobileAuthCodeTTL is how long the browser callback's one-time handoff
	// code remains redeemable by the app.
	MobileAuthCodeTTL  = 2 * time.Minute
	mobileAuthTableSQL = `CREATE TABLE IF NOT EXISTS mobile_auth_codes (
		code_hash  TEXT PRIMARY KEY,
		user_id    TEXT NOT NULL,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		used_at    TEXT
	)`
)

// ErrInvalidMobileAuthCode is returned for unknown, expired or already-used
// handoff codes. It deliberately does not distinguish between those cases.
var ErrInvalidMobileAuthCode = errors.New("invalid mobile auth code")

func (s *Service) ensureMobileAuthTable(ctx context.Context) error {
	if s.SQL == nil {
		return errors.New("mobile auth codes require a SQL database")
	}
	_, err := s.SQL.ExecContext(ctx, mobileAuthTableSQL)
	return err
}

// CreateMobileAuthCode issues a one-time 32-byte code for userID and stores
// only its SHA-256 hex digest. The raw code is returned to the caller once.
func (s *Service) CreateMobileAuthCode(ctx context.Context, userID string) (string, error) {
	if err := s.ensureMobileAuthTable(ctx); err != nil {
		return "", err
	}
	code := RandomToken(32)
	now := time.Now().UTC().Truncate(time.Second)
	// Opportunistic cleanup; failure must not block a login.
	_, _ = s.SQL.ExecContext(ctx,
		`DELETE FROM mobile_auth_codes WHERE expires_at <= ?`, now.Format(time.RFC3339))
	if _, err := s.SQL.ExecContext(ctx,
		`INSERT INTO mobile_auth_codes (code_hash, user_id, created_at, expires_at)
		 VALUES (?, ?, ?, ?)`,
		HashToken(code),
		userID,
		now.Format(time.RFC3339),
		now.Add(MobileAuthCodeTTL).Format(time.RFC3339),
	); err != nil {
		return "", err
	}
	return code, nil
}

// ConsumeMobileAuthCode atomically marks an unused, unexpired code as used
// and returns its active user. The conditional UPDATE makes a replay or a
// concurrent redemption race lose cleanly.
func (s *Service) ConsumeMobileAuthCode(ctx context.Context, code string) (*ent.User, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, ErrInvalidMobileAuthCode
	}
	if err := s.ensureMobileAuthTable(ctx); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	hash := HashToken(code)
	res, err := s.SQL.ExecContext(ctx,
		`UPDATE mobile_auth_codes
		 SET used_at = ?
		 WHERE code_hash = ? AND used_at IS NULL AND expires_at > ?`,
		now.Format(time.RFC3339), hash, now.Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, ErrInvalidMobileAuthCode
	}
	var userID string
	if err := s.SQL.QueryRowContext(ctx,
		`SELECT user_id FROM mobile_auth_codes WHERE code_hash = ?`, hash).Scan(&userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidMobileAuthCode
		}
		return nil, err
	}
	u, err := s.Client.User.Query().
		Where(user.ID(userID), user.DeletedAtIsNil()).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, ErrInvalidMobileAuthCode
		}
		return nil, err
	}
	if u.Status != "active" {
		return nil, ErrAccountDisabled
	}
	return u, nil
}
