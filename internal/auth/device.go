package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"
	"net/url"
	"strings"
	"time"

	"sodapop/ent"
	"sodapop/ent/user"
)

const (
	// DeviceCodeTTL is how long a device pairing request stays approvable.
	DeviceCodeTTL = 10 * time.Minute
	// DevicePollInterval is the minimum seconds between pending polls.
	DevicePollInterval = 2
	deviceUserCodeLen  = 6
	devicePruneAge     = 24 * time.Hour
)

const deviceUserCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

var (
	ErrDevicePending  = errors.New("device authorization pending")
	ErrDeviceSlowDown = errors.New("device authorization slow down")
	ErrDeviceDenied   = errors.New("device authorization denied")
	ErrDeviceExpired  = errors.New("device authorization expired")
	ErrDeviceInvalid  = errors.New("device authorization invalid")
)

// DeviceStart is returned once when a device begins pairing.
type DeviceStart struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               int
	Interval                int
}

// DeviceRequest is the browser-facing view of a pairing request.
type DeviceRequest struct {
	UserCode   string
	DeviceName string
	IP         string
	State      string
	CreatedAt  int64
	ExpiresAt  int64
}

// DeviceToken is the personal API token minted for an approved device.
type DeviceToken struct {
	Token      string
	User       *ent.User
	DeviceName string
}

// NormalizeDeviceCode canonicalises a user-entered 6-character code. It
// uppercase-strips whitespace, '-' and '_' and returns "" unless the result is
// exactly six characters from the pairing alphabet.
func NormalizeDeviceCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch r {
		case ' ', '\t', '\r', '\n', '-', '_':
			continue
		}
		if !strings.ContainsRune(deviceUserCodeAlphabet, r) {
			return ""
		}
		b.WriteRune(r)
	}
	code := b.String()
	if len(code) != deviceUserCodeLen {
		return ""
	}
	return code
}

func generateDeviceUserCode() (string, error) {
	limit := big.NewInt(int64(len(deviceUserCodeAlphabet)))
	var b strings.Builder
	for i := 0; i < deviceUserCodeLen; i++ {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		b.WriteByte(deviceUserCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func (s *Service) deviceBaseURL() string {
	if s.Settings != nil {
		if snap := s.Settings.Snapshot(); snap != nil {
			if base := strings.TrimRight(snap.BaseURL(), "/"); base != "" {
				return base
			}
		}
	}
	if s.Cfg != nil {
		return strings.TrimRight(s.Cfg.BaseURL, "/")
	}
	return ""
}

func (s *Service) cleanupDeviceAuthorizations(ctx context.Context, now int64, keepHash string) {
	if s.SQL == nil {
		return
	}
	if keepHash == "" {
		_, _ = s.SQL.ExecContext(ctx,
			`DELETE FROM device_authorizations WHERE expires_at <= ?`, now)
	} else {
		_, _ = s.SQL.ExecContext(ctx,
			`DELETE FROM device_authorizations WHERE expires_at <= ? AND device_code_hash <> ?`, now, keepHash)
	}
	// Terminal rows older than 24h are pruned so the table stays bounded even
	// when no new pairings start.
	cutoff := now - int64(devicePruneAge.Seconds())
	_, _ = s.SQL.ExecContext(ctx,
		`DELETE FROM device_authorizations
		 WHERE expires_at <= ?
		   AND (approved_at IS NOT NULL OR denied_at IS NOT NULL OR consumed_at IS NOT NULL)`, cutoff)

	s.devicePollMu.Lock()
	if s.devicePolls != nil {
		for hash, at := range s.devicePolls {
			if at <= cutoff {
				delete(s.devicePolls, hash)
			}
		}
	}
	s.devicePollMu.Unlock()
}

func (s *Service) devicePollTooFast(hash string, now int64) bool {
	s.devicePollMu.Lock()
	defer s.devicePollMu.Unlock()
	if s.devicePolls == nil {
		s.devicePolls = map[string]int64{}
	}
	if last, ok := s.devicePolls[hash]; ok && now-last < DevicePollInterval {
		return true
	}
	s.devicePolls[hash] = now
	return false
}

// StartDeviceAuthorization creates a pending device pairing request. The raw
// device and user codes are returned once; only their SHA-256 hashes are stored.
func (s *Service) StartDeviceAuthorization(ctx context.Context, ip, deviceName string) (*DeviceStart, error) {
	if s.SQL == nil {
		return nil, errors.New("device pairing requires SQL storage")
	}
	now := time.Now().UTC()
	nowUnix := now.Unix()
	s.cleanupDeviceAuthorizations(ctx, nowUnix, "")

	deviceCode := RandomToken(32)
	deviceCodeHash := HashToken(deviceCode)
	deviceName = truncateRunes(strings.TrimSpace(deviceName), 200)
	ip = truncateRunes(strings.TrimSpace(ip), 100)

	var userCode string
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		userCode, err = generateDeviceUserCode()
		if err != nil {
			return nil, err
		}
		_, err = s.SQL.ExecContext(ctx,
			`INSERT INTO device_authorizations
			 (device_code_hash, user_code_hash, device_name, ip, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			deviceCodeHash, HashToken(userCode), deviceName, ip,
			nowUnix, nowUnix+int64(DeviceCodeTTL.Seconds()))
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, err
	}

	verificationURI := s.deviceBaseURL() + "/auth/device"
	return &DeviceStart{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?code=" + url.QueryEscape(userCode),
		ExpiresIn:               int(DeviceCodeTTL.Seconds()),
		Interval:                DevicePollInterval,
	}, nil
}

// GetDeviceRequest looks up a pairing request by its human-readable code.
func (s *Service) GetDeviceRequest(ctx context.Context, userCode string) (*DeviceRequest, error) {
	if s.SQL == nil {
		return nil, errors.New("device pairing requires SQL storage")
	}
	code := NormalizeDeviceCode(userCode)
	if code == "" {
		return nil, ErrDeviceInvalid
	}
	var req DeviceRequest
	req.UserCode = code
	var userID sql.NullString
	var approvedAt, deniedAt, consumedAt sql.NullInt64
	err := s.SQL.QueryRowContext(ctx,
		`SELECT device_name, ip, created_at, expires_at, user_id, approved_at, denied_at, consumed_at
		 FROM device_authorizations WHERE user_code_hash = ?`,
		HashToken(code)).Scan(
		&req.DeviceName, &req.IP, &req.CreatedAt, &req.ExpiresAt,
		&userID, &approvedAt, &deniedAt, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDeviceInvalid
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Unix()
	switch {
	case deniedAt.Valid:
		req.State = "denied"
	case approvedAt.Valid && userID.Valid && userID.String != "":
		req.State = "approved"
	case req.ExpiresAt <= now:
		req.State = "expired"
	default:
		req.State = "pending"
	}
	return &req, nil
}

// ApproveDeviceAuthorization binds a pending request to the signed-in user.
// Repeating the approval as the same user is idempotent.
func (s *Service) ApproveDeviceAuthorization(ctx context.Context, userID, userCode string) error {
	if s.SQL == nil {
		return errors.New("device pairing requires SQL storage")
	}
	code := NormalizeDeviceCode(userCode)
	if code == "" {
		return ErrDeviceInvalid
	}
	now := time.Now().UTC().Unix()
	res, err := s.SQL.ExecContext(ctx,
		`UPDATE device_authorizations SET user_id = ?, approved_at = ?
		 WHERE user_code_hash = ? AND user_id IS NULL AND approved_at IS NULL
		   AND denied_at IS NULL AND consumed_at IS NULL AND expires_at > ?`,
		userID, now, HashToken(code), now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var existingUser sql.NullString
	var approvedAt, deniedAt sql.NullInt64
	err = s.SQL.QueryRowContext(ctx,
		`SELECT user_id, approved_at, denied_at
		 FROM device_authorizations WHERE user_code_hash = ?`, HashToken(code)).
		Scan(&existingUser, &approvedAt, &deniedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDeviceInvalid
	}
	if err != nil {
		return err
	}
	if existingUser.Valid && existingUser.String == userID &&
		approvedAt.Valid && !deniedAt.Valid {
		return nil
	}
	return ErrDeviceInvalid
}

// DenyDeviceAuthorization marks a pending request as denied.
func (s *Service) DenyDeviceAuthorization(ctx context.Context, _ string, userCode string) error {
	if s.SQL == nil {
		return errors.New("device pairing requires SQL storage")
	}
	code := NormalizeDeviceCode(userCode)
	if code == "" {
		return ErrDeviceInvalid
	}
	now := time.Now().UTC().Unix()
	res, err := s.SQL.ExecContext(ctx,
		`UPDATE device_authorizations SET denied_at = ?
		 WHERE user_code_hash = ? AND approved_at IS NULL AND consumed_at IS NULL AND denied_at IS NULL`,
		now, HashToken(code))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var deniedAt sql.NullInt64
	err = s.SQL.QueryRowContext(ctx,
		`SELECT denied_at FROM device_authorizations WHERE user_code_hash = ?`,
		HashToken(code)).Scan(&deniedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDeviceInvalid
	}
	if err != nil {
		return err
	}
	if deniedAt.Valid {
		return nil
	}
	return ErrDeviceInvalid
}

func (s *Service) diagnoseDevicePoll(ctx context.Context, hash string, now int64) error {
	var deniedAt, consumedAt sql.NullInt64
	var approvedAt sql.NullInt64
	var expiresAt int64
	var userID sql.NullString
	err := s.SQL.QueryRowContext(ctx,
		`SELECT user_id, approved_at, denied_at, consumed_at, expires_at
		 FROM device_authorizations WHERE device_code_hash = ?`, hash).
		Scan(&userID, &approvedAt, &deniedAt, &consumedAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDeviceInvalid
	}
	if err != nil {
		return err
	}
	switch {
	case consumedAt.Valid:
		return ErrDeviceInvalid
	case expiresAt <= now:
		return ErrDeviceExpired
	case deniedAt.Valid:
		return ErrDeviceDenied
	case approvedAt.Valid && userID.Valid && userID.String != "":
		return ErrDeviceInvalid
	default:
		return ErrDevicePending
	}
}

// PollDeviceAuthorization exchanges an approved device code for a scoped
// personal API token. The atomic consume guarantees a single winner per code.
func (s *Service) PollDeviceAuthorization(ctx context.Context, deviceCode string) (*DeviceToken, error) {
	if s.SQL == nil {
		return nil, errors.New("device pairing requires SQL storage")
	}
	deviceCode = strings.TrimSpace(deviceCode)
	if deviceCode == "" {
		return nil, ErrDeviceInvalid
	}
	hash := HashToken(deviceCode)
	now := time.Now().UTC().Unix()
	s.cleanupDeviceAuthorizations(ctx, now, hash)

	var userID sql.NullString
	var approvedAt, deniedAt, consumedAt, expiresAt sql.NullInt64
	var deviceName string
	err := s.SQL.QueryRowContext(ctx,
		`SELECT user_id, approved_at, denied_at, consumed_at, expires_at, device_name
		 FROM device_authorizations WHERE device_code_hash = ?`, hash).
		Scan(&userID, &approvedAt, &deniedAt, &consumedAt, &expiresAt, &deviceName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDeviceInvalid
	}
	if err != nil {
		return nil, err
	}
	switch {
	case consumedAt.Valid:
		return nil, ErrDeviceInvalid
	case expiresAt.Valid && expiresAt.Int64 <= now:
		return nil, ErrDeviceExpired
	case deniedAt.Valid:
		return nil, ErrDeviceDenied
	case !approvedAt.Valid || !userID.Valid || userID.String == "":
		if s.devicePollTooFast(hash, now) {
			return nil, ErrDeviceSlowDown
		}
		return nil, ErrDevicePending
	}

	u, err := s.Client.User.Query().
		Where(user.ID(userID.String), user.DeletedAtIsNil()).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, ErrDeviceDenied
		}
		return nil, err
	}
	if u.Status != "active" {
		return nil, ErrDeviceDenied
	}

	res, err := s.SQL.ExecContext(ctx,
		`UPDATE device_authorizations SET consumed_at = ?
		 WHERE device_code_hash = ? AND user_id IS NOT NULL AND approved_at IS NOT NULL
		   AND denied_at IS NULL AND consumed_at IS NULL AND expires_at > ?`,
		now, hash, now)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, s.diagnoseDevicePoll(ctx, hash, now)
	}

	name := "Paired: " + strings.TrimSpace(deviceName)
	if strings.TrimSpace(deviceName) == "" {
		name = "Paired: Device"
	}
	name = truncateRunes(name, 120)
	token, _, err := s.CreateAPIToken(ctx, userID.String, name, []string{"read", "write", "feed"})
	if err != nil {
		return nil, err
	}
	return &DeviceToken{Token: token, User: u, DeviceName: deviceName}, nil
}
